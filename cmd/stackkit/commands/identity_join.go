package commands

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/spf13/cobra"
)

// identity join: one Authority across servers (homelab identity target §4,
// P2). Homelab runs request on the joining server, approve on the
// Authority and install on the joining server again, carrying only the two
// documents between them.
func init() {
	join := &cobra.Command{
		Use:   "join",
		Short: "Join this server to the homelab's Authority, or approve and manage joined servers at the Authority",
		Long: "Several servers of one homelab share one Authority, the server that runs Pocket ID. A further server " +
			"prepares a join request, the Owner approves it with a passkey step-up at the Authority, which signs a trust " +
			"bundle and an intermediate CA for the server's hostnames, and the joining server installs the bundle after " +
			"the Owner confirmed its root fingerprint there. Homelab only carries the request and the bundle.",
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	}
	client := &cobra.Command{
		Use:   "client",
		Short: "Register a joined server's sign-in client at the Authority and bind it on the joined server",
		Long: "A joined server's TinyAuth signs in against the Authority's Pocket ID. The Authority registers its OIDC client " +
			"under an Owner step-up and seals the secret to a key the carrier generated; the secret then reaches the joined " +
			"server only as a Wallet item by host delivery (stackkit wallet-item import), and client bind points TinyAuth at it.",
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	}
	client.AddCommand(newIdentityJoinClientRegisterCommand(), newIdentityJoinClientBindCommand())
	zone := &cobra.Command{
		Use:   "zone",
		Short: "Report this server's place in the homelab DNS zone, or install the zone Homelab assembled",
		Long: "Homelab assembles the homelab zone from every server's zone site and carries it to each server. A server " +
			"installs only what its join trust vouches for: the Authority the names the Owner approved for each joined " +
			"server, a joined server the Authority at its bundle's LAN address and other servers as the Authority's signed " +
			"verification state lists them. DNS answers are never identity: TLS verifies each name under the root.",
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	}
	zone.AddCommand(newIdentityJoinZoneSiteCommand(), newIdentityJoinZoneInstallCommand())
	join.AddCommand(newIdentityJoinRequestCommand(), newIdentityJoinApproveCommand(), newIdentityJoinInstallCommand(),
		newIdentityJoinRenewCommand(), newIdentityJoinInstallRenewalCommand(),
		newIdentityJoinStatusCommand(), newIdentityJoinRemoveCommand(), newIdentityJoinLeaveCommand(), client, newIdentityJoinAppCommand(), zone)
	identityCmd.AddCommand(join)
}

func newIdentityJoinRequestCommand() *cobra.Command {
	var hostnames []string
	var out, authorityRoot string
	var member bool
	command := &cobra.Command{
		Use:   "request",
		Short: "On the joining server: pin the Authority's root and create the join request (public keys only)",
		Long: "Enter the Authority's root fingerprint as the Authority shows it (stackkit device bootstrap there, or the Hub): " +
			"only a trust bundle under that root ever installs here. Generate this server's intermediate CA key (kept in host " +
			"custody) and its verification-state key, and write the join request: this server's owner, site and node " +
			"references, the hostnames it serves, the pinned root and the two public keys. The request holds no secret. " +
			"The request code it prints is the one the Owner sees again in the Hub before approving.\n\n" +
			"With --member this server is a certified Modern Homelab Cloud member: the request (" + identity.HomeMemberJoinRequestSchema +
			") names the member and its new state-read key and is signed with its member key; Home derives the hostnames from its " +
			"own plan and its key is the one pinned at fleet join, so neither flag is given. Running it again returns the same " +
			"request and code while Home still accepts it.",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if member {
				if len(hostnames) > 0 || authorityRoot != "" {
					return errors.New("--hostname and --authority-root do not apply with --member: Home derives the names from its plan, and its key was pinned at fleet join")
				}
				return runIdentityJoinRequestMember(cmd, out)
			}
			if err := requireIdentityJoinFlags(cmd, "authority-root", "hostname"); err != nil {
				return err
			}
			request, err := identity.PrepareHomeJoin(getWorkDir(), hostnames, authorityRoot, time.Now())
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Join request %s for %s. Approve it at the Authority only when the Hub shows this same code.\n",
				identity.HomeJoinRequestCode(request), strings.Join(request.Server.Hostnames, ", "))
			return writeIdentityJoinDocument(cmd, out, request)
		},
	}
	command.Flags().StringSliceVar(&hostnames, "hostname", nil, "A hostname this server serves inside the homelab domain (repeatable); its intermediate CA may name only these DNS subtrees")
	command.Flags().StringVar(&authorityRoot, "authority-root", "", "The Authority's root fingerprint (SHA-256, hex) the Owner read at the Authority")
	command.Flags().StringVar(&out, "out", "", "Write the request to this file instead of standard output")
	command.Flags().BoolVar(&member, "member", false, "This server is a certified Modern Homelab Cloud member")
	return command
}

// requireIdentityJoinFlags is cobra's own refusal of missing required flags,
// for flags that are required only without --member.
func requireIdentityJoinFlags(cmd *cobra.Command, names ...string) error {
	var missing []string
	for _, name := range names {
		if !cmd.Flags().Changed(name) {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf(`required flag(s) "%s" not set`, strings.Join(missing, `", "`))
}

// runIdentityJoinRequestMember writes a Cloud member's pending request, byte
// for byte as it was made: the code the person compares covers these bytes.
func runIdentityJoinRequestMember(cmd *cobra.Command, out string) error {
	root := getWorkDir()
	var prepared identity.HomeMemberJoinPrepared
	if err := withLifecycleMutation(root, "identity join request", func() error {
		var prepareErr error
		prepared, prepareErr = identity.PrepareHomeMemberJoin(root, time.Now())
		return prepareErr
	}); err != nil {
		return err
	}
	again := ""
	if prepared.Repeated {
		again = " It is the request this server already made at " + prepared.Request.RequestedAt.Format(time.RFC3339) + "."
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Join request %s for %s. Approve it at Home only when the Hub shows this same code.%s\n",
		prepared.Code, prepared.Request.OwnerRef(), again)
	if out == "" {
		_, err := cmd.OutOrStdout().Write(prepared.Raw)
		return err
	}
	return os.WriteFile(out, prepared.Raw, 0o644) // #nosec G306 -- An explicitly exported public identity document, not secret custody.
}

func newIdentityJoinApproveCommand() *cobra.Command {
	var requestFile, out, inventory string
	var member bool
	command := &cobra.Command{
		Use:   "approve",
		Short: "At the Authority: approve a join request with the Owner's passkey and write the trust bundle",
		Long: "Raise an Owner step-up of class join for exactly this request; the Hub shows the server, every hostname and " +
			"the request code the joining server printed, and the Owner approves it there with a passkey on an enrolled Owner " +
			"device within five minutes. Then the root signs the server's intermediate CA (its hostnames only, server " +
			"authentication only, every IP range and the identity names excluded, path length 0, 90 days) and the Owner key " +
			"signs the trust bundle the joining server installs.\n\n" +
			"With --member the request is a Modern Homelab Cloud member's (" + identity.HomeMemberJoinRequestSchema + "): it is " +
			"approved only when this Home pins and certified exactly the member key that signed it, checked again after the " +
			"passkey; the hostnames are those this Home's plan routes from the member, and the bundle carries no intermediate " +
			"CA and lasts 90 days.",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, err := readIdentityJoinFile(requestFile)
			if err != nil {
				return err
			}
			if member {
				return runIdentityJoinApproveMember(cmd, raw, inventory, out)
			}
			if inventory != "" {
				return errors.New("--inventory applies only with --member")
			}
			request, err := identity.ParseHomeJoinRequest(raw)
			if err != nil {
				return err
			}
			root := getWorkDir()
			bundle, err := identity.ApproveHomeJoin(commandContext(cmd), root, request, func(ctx context.Context, action identity.HomeStepUpAction, summary string) error {
				return awaitIdentityOwnerStepUp(ctx, cmd, root, action, summary)
			}, time.Now())
			if err != nil {
				return err
			}
			return writeIdentityJoinDocument(cmd, out, bundle)
		},
	}
	command.Flags().StringVar(&requestFile, "request", "", "The join request file the joining server (or, with --member, the Cloud member) wrote")
	command.Flags().StringVar(&out, "out", "", "Write the trust bundle to this file instead of standard output")
	command.Flags().BoolVar(&member, "member", false, "The request is a Modern Homelab Cloud member's identity join request")
	command.Flags().StringVar(&inventory, "inventory", "", "With --member: the Inventory of this Home's plan (otherwise one conventional inventory file is selected)")
	_ = command.MarkFlagRequired("request")
	return command
}

// runIdentityJoinApproveMember approves a Cloud member's identity join on
// Home. The plan is compiled under the workspace lock, which is released
// before the Owner's step-up wait.
func runIdentityJoinApproveMember(cmd *cobra.Command, raw []byte, inventory, out string) error {
	request, err := identity.ParseHomeMemberJoinRequest(raw)
	if err != nil {
		return err
	}
	root := getWorkDir()
	// A Home that never pinned this member (every Home that is not a Modern
	// Home) is refused before the plan is compiled.
	if _, err := fleetmember.ReadMemberKeyPin(root, request.Member.NodeRef); err != nil {
		return err
	}
	var hostnames []string
	if err := withLifecycleMutation(root, "identity join approve", func() error {
		var hostsErr error
		hostnames, hostsErr = identityJoinMemberHosts(root, inventory, request.Member.NodeRef, "identity join approve")
		return hostsErr
	}); err != nil {
		return err
	}
	issuer, err := identityJoinMemberIssuer(root)
	if err != nil {
		return err
	}
	bundle, err := identity.ApproveHomeMemberJoin(commandContext(cmd), root, raw, issuer, hostnames, func(ctx context.Context, action identity.HomeStepUpAction, summary string) error {
		return awaitIdentityOwnerStepUp(ctx, cmd, root, action, summary)
	}, time.Now)
	if err != nil {
		return err
	}
	return writeIdentityJoinDocument(cmd, out, bundle)
}

func newIdentityJoinRenewCommand() *cobra.Command {
	var server, out, inventory string
	command := &cobra.Command{
		Use:   "renew",
		Short: "At Home: renew a Cloud member's identity bundle for its approved client key, without a passkey",
		Long: "Re-sign the member's trust bundle for the client key the Owner approved at join, for the hostnames this Home's " +
			"plan now routes from the member, valid for 90 days. Refused unless the member's joined-server entry is current, " +
			"its key pin is Owner-confirmed for the key the join was approved under, and this Home's certificate for that key " +
			"is valid. The member installs it with identity join install-renewal. A member Home has not joined yet gets, " +
			"instead of a bundle, the document {schema: " + identity.MemberRenewalOutcomeSchema + ", outcome: " +
			identity.MemberRenewalNotIdentityJoined + ", server}.",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ref := strings.TrimSpace(server)
			cut := strings.LastIndex(ref, "/")
			if cut <= 0 || !fleetmember.ValidMemberRef(ref[cut+1:]) {
				return errors.New("--server must be <stackId>/<nodeRef> of a Cloud member")
			}
			node := ref[cut+1:]
			root := getWorkDir()
			if _, err := fleetmember.ReadMemberKeyPin(root, node); err != nil {
				return err
			}
			issuer, err := identityJoinMemberIssuer(root)
			if err != nil {
				return err
			}
			var bundle identity.HomeTrustBundle
			if err := withLifecycleMutation(root, "identity join renew", func() error {
				hostnames, err := identityJoinMemberHosts(root, inventory, node, "identity join renew")
				if err != nil {
					return err
				}
				bundle, err = identity.RenewHomeMemberJoin(root, ref, issuer, hostnames, time.Now())
				return err
			}); errors.Is(err, identity.ErrMemberNotIdentityJoined) {
				// Nothing to renew yet: say so in a document, not an error.
				return writeIdentityJoinDocument(cmd, out, map[string]string{
					"schema": identity.MemberRenewalOutcomeSchema, "outcome": identity.MemberRenewalNotIdentityJoined, "server": ref,
				})
			} else if err != nil {
				return err
			}
			return writeIdentityJoinDocument(cmd, out, bundle)
		},
	}
	command.Flags().StringVar(&server, "server", "", "The member's joined-server reference <stackId>/<nodeRef>")
	command.Flags().StringVar(&out, "out", "", "Write the renewed trust bundle to this file instead of standard output")
	command.Flags().StringVar(&inventory, "inventory", "", "The Inventory of this Home's plan (otherwise one conventional inventory file is selected)")
	_ = command.MarkFlagRequired("server")
	return command
}

func newIdentityJoinInstallRenewalCommand() *cobra.Command {
	var bundleFile string
	command := &cobra.Command{
		Use:   "install-renewal",
		Short: "On a Cloud member: install Home's renewed identity bundle, signed by the Home key the fleet custody pinned",
		Long: "Install the renewal only when the Home key this member pinned at fleet join signed it, it names the same " +
			"Authority, member and client key as the installed bundle, carries no intermediate CA, is newer in both times, " +
			"valid now and at most 90 days long. Only the times, the hostnames and the issuer keys and revocations change. " +
			"An expired installed bundle is renewed. Installing the installed bundle again succeeds (outcome " + identityJoinAlreadyInstalled + ").",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, err := readIdentityJoinFile(bundleFile)
			if err != nil {
				return err
			}
			bundle, err := identity.ParseHomeTrustBundle(raw)
			if err != nil {
				return err
			}
			root := getWorkDir()
			outcome := identityJoinInstalled
			if err := withLifecycleMutation(root, "identity join install-renewal", func() error {
				already, installErr := identity.InstallHomeJoinRenewal(root, bundle, time.Now())
				if already {
					outcome = identityJoinAlreadyInstalled
				}
				return installErr
			}); err != nil {
				return err
			}
			return writeDeviceJSON(cmd.OutOrStdout(), map[string]any{
				"renewed": true, "outcome": outcome, "authoritySiteRef": bundle.AuthoritySiteRef, "hostnames": bundle.Server.Hostnames,
				"issuedAt": bundle.IssuedAt, "expiresAt": bundle.ExpiresAt,
			})
		},
	}
	command.Flags().StringVar(&bundleFile, "bundle", "", "The renewed trust bundle file Home wrote")
	_ = command.MarkFlagRequired("bundle")
	return command
}

// identityJoinMemberHosts compiles this Home's current plan and returns the
// hostnames it routes from the member node. The caller holds the workspace
// lock.
func identityJoinMemberHosts(root, inventory, node, operation string) ([]string, error) {
	_, _, _, resolved, err := compileFleetPlan(root, inventory, operation)
	if err != nil {
		return nil, err
	}
	return fleetmember.MemberRouteHosts(resolved.Plan, node)
}

// identityJoinMemberIssuer is this Home's Owner key, which signed the member
// certificates a member join and renewal check.
func identityJoinMemberIssuer(root string) (fleetmember.HomeVerifier, error) {
	ownerRef, keyID, public, err := localevidence.OwnerVerificationKey(root)
	if err != nil {
		return fleetmember.HomeVerifier{}, fmt.Errorf("a member join runs on Home with the Owner custody: %w", err)
	}
	return fleetmember.HomeVerifier{OwnerRef: ownerRef, KeyID: keyID, PublicKey: base64.RawStdEncoding.EncodeToString(public)}, nil
}

func newIdentityJoinInstallCommand() *cobra.Command {
	var bundleFile string
	var member bool
	command := &cobra.Command{
		Use:   "install",
		Short: "On the joining server: install the Authority's trust bundle under the root pinned at request",
		Long: "Install the bundle only when it answers this server's pending request, carries the root the Owner pinned " +
			"with join request, is signed by the Owner of that root and its intermediate CA has exactly the requested scope. " +
			"Then read the Authority's verification state once.\n\n" +
			"With --member this server is a Modern Homelab Cloud member: the bundle must be signed by the Home key pinned at " +
			"fleet join and answer exactly this server's pending request. The trust replaces an earlier one, needs no new " +
			"apply, and the running core reads Home's state through the inter-site link. Installing the installed bundle " +
			"again succeeds (outcome " + identityJoinAlreadyInstalled + ").",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, err := readIdentityJoinFile(bundleFile)
			if err != nil {
				return err
			}
			bundle, err := identity.ParseHomeTrustBundle(raw)
			if err != nil {
				return err
			}
			if member {
				return runIdentityJoinInstallMember(cmd, bundle)
			}
			root, now := getWorkDir(), time.Now()
			if err := identity.InstallHomeJoin(root, bundle, now); err != nil {
				return err
			}
			shown, _ := identity.HomeTrustBundleRootFingerprint(bundle)
			state := "current"
			read, cancel := context.WithTimeout(commandContext(cmd), 20*time.Second)
			defer cancel()
			if err := identity.RefreshHomeJoinedState(read, root, now); err != nil {
				state = "not read yet: " + err.Error()
			}
			return writeDeviceJSON(cmd.OutOrStdout(), map[string]any{
				"joined": true, "authoritySiteRef": bundle.AuthoritySiteRef, "rootFingerprint": shown,
				"hostnames": bundle.Server.Hostnames, "expiresAt": bundle.ExpiresAt, "verificationState": state,
			})
		},
	}
	command.Flags().StringVar(&bundleFile, "bundle", "", "The trust bundle file the Authority wrote")
	command.Flags().BoolVar(&member, "member", false, "This server is a Modern Homelab Cloud member")
	_ = command.MarkFlagRequired("bundle")
	return command
}

const (
	identityJoinInstalled        = "installed"
	identityJoinAlreadyInstalled = "already-installed"

	// identityJoinMemberReadWait covers the core's look for a trust (5 s) and
	// two reads of Home's state (15 s apart).
	identityJoinMemberReadWait = 45 * time.Second
)

// runIdentityJoinInstallMember installs Home's answer on the Cloud member and
// waits for the first read of Home's state by the running core. This host
// itself reaches Home's state by no path; before the first Apply nothing runs
// that could read it.
func runIdentityJoinInstallMember(cmd *cobra.Command, bundle identity.HomeTrustBundle) error {
	root, outcome := getWorkDir(), identityJoinInstalled
	if err := withLifecycleMutation(root, "identity join install", func() error {
		already, installErr := identity.InstallHomeMemberJoin(root, bundle, time.Now())
		if already {
			outcome = identityJoinAlreadyInstalled
		}
		return installErr
	}); err != nil {
		return err
	}
	return writeDeviceJSON(cmd.OutOrStdout(), map[string]any{
		"joined": true, "outcome": outcome, "authoritySiteRef": bundle.AuthoritySiteRef, "hostnames": bundle.Server.Hostnames,
		"expiresAt": bundle.ExpiresAt, "verificationState": awaitIdentityJoinMemberRead(commandContext(cmd), root, bundle.IssuedAt),
	})
}

func awaitIdentityJoinMemberRead(ctx context.Context, root string, issuedAt time.Time) string {
	if _, err := os.Stat(filepath.Join(root, ".stackkit", "runtime", "cloud-core-joined", "compose.yaml")); err != nil {
		return "not read yet: this server's core is not applied"
	}
	wait, cancel := context.WithTimeout(ctx, identityJoinMemberReadWait)
	defer cancel()
	for {
		current, last := identity.HomeMemberStateRead(root, issuedAt)
		if current {
			return "current"
		}
		select {
		case <-wait.Done():
			if last == "" {
				last = "no answer from this server's core"
			}
			return "not read yet: " + last
		case <-time.After(time.Second):
		}
	}
}

func newIdentityJoinStatusCommand() *cobra.Command {
	return &cobra.Command{
		Use:          "status",
		Short:        "Show the joined Authority (on a joined server or Cloud member) or the joined servers (at the Authority)",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root := getWorkDir()
			custody, err := fleetmember.LoadCustody(root)
			if err == nil {
				return writeDeviceJSON(cmd.OutOrStdout(), map[string]any{"member": identity.LoadHomeMemberIdentity(root, custody, time.Now())})
			}
			if !fleetmember.IsNotMember(err) {
				return err
			}
			if status, err := identity.LoadHomeJoinedStatus(root, time.Now()); err == nil {
				return writeDeviceJSON(cmd.OutOrStdout(), map[string]any{"joined": status})
			}
			servers, err := identity.ListHomeJoinedServers(root)
			if err != nil {
				return err
			}
			return writeDeviceJSON(cmd.OutOrStdout(), map[string]any{"joinedServers": servers})
		},
	}
}

func newIdentityJoinRemoveCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <server-ref>",
		Short: "At the Authority: end a joined server's trust and its sign-in clients",
		Long: "Refuse the server's verification-state reads at once: it opens no new browser session, and " +
			"one hour after the last state it verified it accepts no device credential any more. The sign-in clients of the " +
			"server and of its applications are deleted in the Authority's Pocket ID, so nobody signs in there again. " +
			"If Pocket ID does not confirm that, the command fails and the server stays removed; run it again to finish.",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clients, err := identity.EndHomeJoinedServer(commandContext(cmd), getWorkDir(), strings.TrimSpace(args[0]), time.Now())
			if err != nil {
				return err
			}
			return writeDeviceJSON(cmd.OutOrStdout(), map[string]any{"removed": strings.TrimSpace(args[0]), "signInClients": clients})
		},
	}
}

func newIdentityJoinLeaveCommand() *cobra.Command {
	return &cobra.Command{
		Use:          "leave",
		Short:        "On a joined server or Cloud member: remove the Authority's trust; nobody signs in here from it within seconds",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root := getWorkDir()
			leave := func() error { return identity.LeaveHomeJoin(root) }
			if architectureV2WorkspaceIsMember(root) {
				change := leave
				leave = func() error { return withLifecycleMutation(root, "identity join leave", change) }
			}
			if err := leave(); err != nil {
				return err
			}
			return writeDeviceJSON(cmd.OutOrStdout(), map[string]any{"joined": false})
		},
	}
}

func newIdentityJoinClientRegisterCommand() *cobra.Command {
	var requestFile, out string
	command := &cobra.Command{
		Use:   "register",
		Short: "At the Authority: register a joined server's TinyAuth client with the Owner's passkey; the secret leaves sealed only",
		Long: "Raise an Owner step-up of class client-registration for exactly this server, TinyAuth host and carrier key. " +
			"After the Owner approved it in the Hub, the Authority's Pocket ID registers (or converges) the server's " +
			"confidential PKCE client, restricted to the household groups, sets a fresh secret and writes it sealed with " +
			"HPKE to the carrier key. The document holds no readable secret.",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, err := readIdentityJoinFile(requestFile)
			if err != nil {
				return err
			}
			root := getWorkDir()
			client, err := identity.RegisterHomeJoinedClient(commandContext(cmd), root, raw, func(ctx context.Context, action identity.HomeStepUpAction, summary string) error {
				return awaitIdentityOwnerStepUp(ctx, cmd, root, action, summary)
			}, time.Now())
			if err != nil {
				return err
			}
			return writeIdentityJoinDocument(cmd, out, client)
		},
	}
	command.Flags().StringVar(&requestFile, "request", "", "The client request ("+identity.HomeJoinClientRequestSchema+") the carrier wrote")
	command.Flags().StringVar(&out, "out", "", "Write the sealed client to this file instead of standard output")
	_ = command.MarkFlagRequired("request")
	return command
}

func newIdentityJoinClientBindCommand() *cobra.Command {
	var bindingFile string
	command := &cobra.Command{
		Use:   "bind",
		Short: "On a joined server: bind TinyAuth to the Authority's client with the secret of an imported Wallet item",
		Long: "The binding names the client, the Authority's Pocket ID issuer and the Wallet item this server imported " +
			"(stackkit wallet-item import). TinyAuth's private environment is written from the item in encrypted custody; " +
			"the record keeps only an Owner-signed reference.",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, err := readIdentityJoinFile(bindingFile)
			if err != nil {
				return err
			}
			binding, err := identity.ParseHomeJoinClientBinding(raw)
			if err != nil {
				return err
			}
			bound, err := identity.BindHomeJoinedClient(getWorkDir(), binding)
			if err != nil {
				return err
			}
			return writeDeviceJSON(cmd.OutOrStdout(), map[string]any{
				"bound": true, "clientId": bound.ClientID, "issuer": bound.Issuer, "itemRef": bound.ItemRef, "boundAt": bound.BoundAt,
			})
		},
	}
	command.Flags().StringVar(&bindingFile, "binding", "", "The client binding ("+identity.HomeJoinClientBindingSchema+")")
	_ = command.MarkFlagRequired("binding")
	return command
}

func newIdentityJoinZoneSiteCommand() *cobra.Command {
	return &cobra.Command{
		Use:          "site",
		Short:        "Show this server's role, domain and LAN address for the homelab zone",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root := getWorkDir()
			site, err := identity.LoadHomeDNSZoneSite(root)
			if errors.Is(err, localevidence.ErrBasementRuntimeCustodyMissing) && localevidence.IdentityRuntimeUninitialized(root) {
				// A failed command, including an older CLI's missing-file
				// diagnostic, can never authorize automatic initialization.
				return writeDeviceJSON(cmd.OutOrStdout(), map[string]any{"role": "uninitialized", "localChildZones": true})
			}
			if err != nil {
				return err
			}
			return writeDeviceJSON(cmd.OutOrStdout(), struct {
				identity.HomeDNSZoneSite
				LocalChildZones bool `json:"localChildZones"`
			}{site, true})
		},
	}
}

func newIdentityJoinZoneInstallCommand() *cobra.Command {
	var zoneFile string
	command := &cobra.Command{
		Use:   "install",
		Short: "Install the homelab zone into this server's LAN resolver, as far as its join trust vouches for it",
		Long: "Refuses a zone that names another homelab domain or Authority address, names for a server the Owner did not " +
			"approve, or an identity name. The LAN resolver restarts when it already runs.",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, err := readIdentityJoinFile(zoneFile)
			if err != nil {
				return err
			}
			root := getWorkDir()
			var installed identity.HomeDNSZoneInstalled
			if err := withLifecycleMutation(root, "identity join zone install", func() error {
				var installErr error
				installed, installErr = identity.InstallHomeDNSZone(commandContext(cmd), root, raw)
				return installErr
			}); err != nil {
				return err
			}
			restarted := false
			if installed.Changed {
				restarted = restartBasementLANDNS(commandContext(cmd), root)
			}
			return writeDeviceJSON(cmd.OutOrStdout(), map[string]any{
				"role": installed.Role, "records": installed.Records, "skipped": installed.Skipped, "changed": installed.Changed, "resolverRestarted": restarted,
			})
		},
	}
	command.Flags().StringVar(&zoneFile, "zone", "", "The homelab zone ("+identity.HomeDNSZoneSchema+") Homelab assembled")
	_ = command.MarkFlagRequired("zone")
	return command
}

// restartBasementLANDNS restarts a running Basement core LAN resolver so it
// reads the new zone; before the first apply there is nothing to restart.
func restartBasementLANDNS(ctx context.Context, root string) bool {
	compose := filepath.Join(root, ".stackkit", "runtime", "basement-core", "compose.yaml")
	if _, err := os.Stat(compose); err != nil {
		return false
	}
	environment, err := localevidence.ComposeInterpolationEnvironment(root)
	if err != nil {
		return false
	}
	restart := exec.CommandContext(ctx, "docker", "compose", "--project-name", "stackkit-basement-core", "-f", compose, "restart", "lan-dns") // #nosec G204 -- Docker receives the fixed restart action and the admitted local Compose path as separate arguments.
	restart.Dir, restart.Env = filepath.Dir(compose), append(os.Environ(), environment...)
	return restart.Run() == nil
}

// awaitIdentityOwnerStepUp raises an Owner step-up request for action and
// waits until the Owner approved it in the Hub; the console verifies the
// step-up itself.
func awaitIdentityOwnerStepUp(ctx context.Context, cmd *cobra.Command, root string, action identity.HomeStepUpAction, summary string) error {
	request, err := identity.RequestHomeOwnerStepUp(root, action, summary, time.Now())
	if err != nil {
		return err
	}
	hub := "the Hub"
	if address, addressErr := localevidence.LocalIdentityRuntimeAddress(root); addressErr == nil {
		hub = "https://" + address.ServiceHost("base") + identity.HomeHubPathPrefix
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Approve \"%s\" with your passkey on an enrolled Owner device: open %s and choose Approve (request %s, valid for 5 minutes).\n", summary, hub, request.ID)
	if _, err := identity.AwaitHomeOwnerStepUp(ctx, root, request, time.Second); err != nil {
		return fmt.Errorf("the Owner step-up for %q was not accepted: %w", summary, err)
	}
	return nil
}

func readIdentityJoinFile(path string) ([]byte, error) {
	file, err := os.Open(path) // #nosec G304 -- The operator explicitly selects local public identity documents for import or export.
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, 64<<10+1))
	if err != nil || len(raw) > 64<<10 {
		return nil, errors.New("the join document is unreadable or larger than 64 KiB")
	}
	return raw, nil
}

func writeIdentityJoinDocument(cmd *cobra.Command, out string, document any) error {
	if out == "" {
		return writeDeviceJSON(cmd.OutOrStdout(), document)
	}
	file, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644) // #nosec G302 G304 -- The operator explicitly selects local public identity documents for import or export. This is an explicitly exported public identity document, not secret custody.
	if err != nil {
		return err
	}
	if err := writeDeviceJSON(file, document); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}
