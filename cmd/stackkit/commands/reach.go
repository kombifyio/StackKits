package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/hostcustody"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/installer"
	"github.com/kombifyio/stackkits/internal/lancert"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/mereach"
	"github.com/kombifyio/stackkits/internal/remotereach"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/spf13/cobra"
)

// stackkit reach is the Owner's console of the remote reach paths of a home
// server (homelab identity target §8): kombify.me tunnel mode with the
// homelab's own Me registration, a Cloudflare Tunnel in the Owner's own
// account (a token delivered from the kombify Vault, or one the Owner
// supplies in Standard Mode), and the LAN-name certificate. A local-only
// homelab has no reach path.
func newReachCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "reach",
		Short: "Remote reach of this home server: kombify.me tunnel mode, the Owner's own Cloudflare Tunnel and the LAN-name certificate",
		Long: "Runs the Cloudflare Tunnel connector of this home server in its own network, which reaches only the remote " +
			"listener (stackkit-remote-listener.internal:8000): every request through it passes the Access Gate's remote " +
			"checks and is never home. TLS ends at the Cloudflare edge, which can read the traffic; device proof and " +
			"session are verified here. A local-only homelab (lab.home) has no reach path.",
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	}
	command.AddCommand(newReachRegistrationCommand(), newReachEnableCommand(), newReachDisableCommand(), newReachStatusCommand(), newReachLANCertificateCommand(), newReachPublicCertificateCommand())
	return command
}

func newReachRegistrationCommand() *cobra.Command {
	command := &cobra.Command{Use: "registration", Short: "The homelab's own kombify Me registration (no kombify account needed)"}
	var base, keyFile, api string
	set := &cobra.Command{
		Use:   "set",
		Short: "Store the Me registration key of this homelab's base in Owner custody",
		Long: "Reads the kbi_ registration key Me answered once from a file (never an argument) and keeps it 0600 in Owner " +
			"custody. The base is the label of this homelab's name <base>.kombify.me.",
		Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, err := os.ReadFile(keyFile) // #nosec G304 -- The operator explicitly selects the local Origin CA key file.
			if err != nil {
				return fmt.Errorf("reach: read the registration key file: %w", err)
			}
			key := strings.TrimSpace(string(raw))
			clear(raw)
			if err := mereach.SaveRegistration(getWorkDir(), mereach.Registration{Base: strings.ToLower(strings.TrimSpace(base)), API: api, APIKey: key}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Me registration of %s.%s stored in Owner custody.\n", base, mereach.Zone)
			return nil
		},
	}
	set.Flags().StringVar(&base, "base", "", "the base label of <base>.kombify.me")
	set.Flags().StringVar(&keyFile, "key-file", "", "file holding the kbi_ registration key")
	set.Flags().StringVar(&api, "api", mereach.DefaultAPI, "kombify Me API root")
	_ = set.MarkFlagRequired("base")
	_ = set.MarkFlagRequired("key-file")
	var removeLocalOnly bool
	var removeEnrollmentID, removeAPI string
	remove := &cobra.Command{
		Use: "remove", Short: "Revoke the Me enrollment at kombify Me and delete the registration and Ed25519 key from Owner custody", Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if removeLocalOnly {
				if err := mereach.RemoveRegistration(getWorkDir()); err != nil {
					return err
				}
				opened, err := mereach.ForgetUnusedAccountKey(getWorkDir())
				if err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), "Me registration removed locally from Owner custody (remote enrollment untouched).")
				if opened != "" {
					fmt.Fprintf(cmd.OutOrStdout(), "The address is still held under the kombify account. Release it when online with 'stackkit reach registration remove --enrollment-id %s'.\n", opened)
				}
				return nil
			}
			ctx, cancel := context.WithTimeout(commandContext(cmd), 20*time.Second)
			defer cancel()
			if removeEnrollmentID != "" {
				res, err := mereach.ReleaseConfirmed(ctx, getWorkDir(), removeAPI, removeEnrollmentID, nil)
				if err != nil {
					return fmt.Errorf("reach: could not revoke enrollment %s at kombify Me: %w", removeEnrollmentID, err)
				}
				if res.AlreadyAbsent {
					fmt.Fprintf(cmd.OutOrStdout(), "kombify Me holds no active enrollment %s with this homelab's key; nothing was left to revoke.\n", removeEnrollmentID)
					return nil
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Me enrollment %s revoked at kombify Me.\n", res.EnrollmentID)
				return nil
			}
			res, err := mereach.RevokeAndRemoveRegistration(ctx, getWorkDir(), nil)
			if err != nil {
				return fmt.Errorf("reach: could not revoke enrollment at kombify Me (rerun when online, or pass --local-only to clear only local files): %w", err)
			}
			if res.AccountKeyKept {
				fmt.Fprintln(cmd.OutOrStdout(), "This homelab was also prepared for an enrollment under a kombify account. If that was confirmed, release it with 'stackkit reach registration remove --enrollment-id <id>'.")
			}
			switch {
			case res.Legacy:
				fmt.Fprintln(cmd.OutOrStdout(), "Legacy Me registration removed from Owner custody.")
			case res.AlreadyAbsent:
				fmt.Fprintln(cmd.OutOrStdout(), "Me registration was already absent or revoked at kombify Me and was removed from Owner custody.")
			case res.BaseDeleted:
				fmt.Fprintf(cmd.OutOrStdout(), "Me enrollment %s revoked at kombify Me (base deleted) and removed from Owner custody.\n", res.EnrollmentID)
			default:
				fmt.Fprintf(cmd.OutOrStdout(), "Me enrollment %s revoked at kombify Me and removed from Owner custody.\n", res.EnrollmentID)
			}
			return nil
		},
	}
	remove.Flags().BoolVar(&removeLocalOnly, "local-only", false, "Delete only local custody files without revoking the enrollment at kombify Me")
	remove.Flags().StringVar(&removeEnrollmentID, "enrollment-id", "", "Revoke this enrollment with the enrollment key alone, without a stored registration")
	remove.Flags().StringVar(&removeAPI, "api", mereach.DefaultAPI, "kombify Me API root for --enrollment-id")
	remove.MarkFlagsMutuallyExclusive("local-only", "enrollment-id")
	domain := &cobra.Command{
		Use: "domain", Short: "Print the verified registration domain, or nothing if not registered", Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			registration, err := mereach.LoadStoredRegistration(getWorkDir())
			if errors.Is(err, mereach.ErrNoRegistration) {
				return nil
			}
			if err != nil {
				return err
			}
			if registration.Status == mereach.StatusPendingVerification || registration.Base == "" {
				lang := installer.ResolveLanguage("")
				return mereach.Decision4GuidancePendingLang(
					lang,
					mereach.ErrRegistrationPending,
					installer.Msg(lang, "me_verification_pending"),
				)
			}
			if strings.TrimRight(registration.API, "/") != strings.TrimRight(mereach.DefaultAPI, "/") {
				return errors.New("reach: the install domain requires a registration issued by kombify Me")
			}
			ctx, cancel := context.WithTimeout(commandContext(cmd), 20*time.Second)
			defer cancel()
			view, err := (mereach.Client{Registration: registration}).Tunnel(ctx)
			var apiErr *mereach.APIError
			switch {
			case errors.As(err, &apiErr):
				return fmt.Errorf("reach: kombify Me did not verify the saved registration (HTTP %d); check the base and key", apiErr.Status)
			case err != nil:
				return errors.New("reach: could not read kombify Me registration status; check the network and retry")
			case view.Base != registration.Base:
				return errors.New("reach: kombify Me returned a different base than the saved registration")
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), registration.Base+"."+mereach.Zone)
			return err
		},
	}
	var enrollEmail, enrollName, enrollAPI, enrollmentID string
	var enrollWait, enrollNonInteractive, enrollJSON bool
	var enrollTimeout time.Duration
	enroll := &cobra.Command{
		Use:   "enroll",
		Short: "Register this homelab at kombify Me, wait for email verification and allocate <base>.kombify.me",
		Long: "Starts or resumes self-hosted kombify Me enrollment with Ed25519 proof of possession and the owner email " +
			"(no kombify account needed), stores the Ed25519 enrollment key and kbi_ key 0600 in Owner custody after " +
			"registration succeeds, polls until the emailed verification link activates the enrollment, allocates " +
			"<base>.kombify.me, and prints the verified install domain.",
		Args: cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root := getWorkDir()
			options := homelabEnrollOptions(cmd, root)
			if email := strings.TrimSpace(enrollEmail); email != "" {
				options.Email = email
			}
			if name := strings.TrimSpace(enrollName); name != "" {
				options.HomelabName = name
			}
			options.API = strings.TrimSpace(enrollAPI)
			if cmd.Flags().Changed("timeout") {
				options.Timeout = enrollTimeout
			}
			options.NonInteractive = enrollNonInteractive
			options.Wait = enrollWait && !enrollNonInteractive
			run := func(ctx context.Context, root string, opts mereach.EnrollOptions) (mereach.EnrollResult, error) {
				if strings.TrimSpace(enrollmentID) != "" {
					return mereach.EnrollConfirmed(ctx, root, enrollmentID, opts)
				}
				return mereach.Enroll(ctx, root, opts)
			}
			result, err := run(commandContext(cmd), root, options)
			if err != nil {
				return err
			}
			if enrollJSON {
				return writeCommandResultStatus(cmd, cmd.CommandPath(), "success", map[string]any{
					"domain": result.Domain,
					"base":   result.Registration.Base,
					"status": result.Registration.Status,
					"reused": result.Reused,
				})
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), result.Domain)
			return err
		},
	}
	enroll.Flags().StringVar(&enrollEmail, "email", "", "Owner email address for kombify Me verification")
	enroll.Flags().StringVar(&enrollName, "name", "", "Homelab label used to allocate <base>.kombify.me")
	enroll.Flags().StringVar(&enrollAPI, "api", mereach.DefaultAPI, "kombify Me API root")
	enroll.Flags().BoolVar(&enrollWait, "wait", true, "Wait for email verification and continue automatically once verified")
	enroll.Flags().DurationVar(&enrollTimeout, "timeout", 10*time.Minute, "Maximum time to wait for email verification")
	enroll.Flags().BoolVar(&enrollNonInteractive, "non-interactive", false, "Fail closed if no verified registration is staged")
	enroll.Flags().BoolVar(&enrollJSON, "json", false, "Emit JSON")
	enroll.Flags().StringVar(&enrollmentID, "enrollment-id", "", "Finish the enrollment a signed-in kombify account confirmed (see 'reach registration request'); no mail is sent")
	var requestEmail, requestAPI string
	request := &cobra.Command{
		Use:   "request",
		Short: "Print a signed enrollment proof for a signed-in kombify account to confirm",
		Long: "Creates this homelab's Ed25519 enrollment key in Owner custody when it does not exist yet and prints a " +
			"single-use proof as JSON. A client signed in to the kombify account with the same verified email posts it " +
			"unchanged to /v1/subdomains/auth/register; 'reach registration enroll --enrollment-id <id>' then finishes " +
			"on this homelab. The proof holds no secret.",
		Args: cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			proof, err := mereach.RequestAccountEnrollment(commandContext(cmd), getWorkDir(), requestAPI, requestEmail, nil)
			if err != nil {
				return err
			}
			return writeCommandResultStatus(cmd, cmd.CommandPath(), "success", map[string]any{
				"email": proof.Email, "public_key": proof.PublicKey, "nonce": proof.Nonce, "signature": proof.Signature,
			})
		},
	}
	request.Flags().StringVar(&requestEmail, "email", "", "Verified email address of the kombify account")
	request.Flags().StringVar(&requestAPI, "api", mereach.DefaultAPI, "kombify Me API root")
	var defaultsField string
	var defaultsJSON bool
	defaults := &cobra.Command{
		Use:   "defaults",
		Short: "Print the compiled managed address parent, sign-in parent and Me API base",
		Args:  cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			values := map[string]any{
				"addressParent": mereach.Zone,
				"signInParent":  mereach.SignInParentDomain,
				"meApiBase":     mereach.DefaultAPI,
			}
			if defaultsJSON {
				return writeCommandResultStatus(cmd, cmd.CommandPath(), "success", values)
			}
			switch strings.TrimSpace(defaultsField) {
			case "", "address-parent":
				_, err := fmt.Fprintln(cmd.OutOrStdout(), mereach.Zone)
				return err
			case "sign-in-parent":
				_, err := fmt.Fprintln(cmd.OutOrStdout(), mereach.SignInParentDomain)
				return err
			case "me-api":
				_, err := fmt.Fprintln(cmd.OutOrStdout(), mereach.DefaultAPI)
				return err
			default:
				return fmt.Errorf("reach: unknown defaults field %q (expected address-parent, sign-in-parent or me-api)", defaultsField)
			}
		},
	}
	defaults.Flags().StringVar(&defaultsField, "field", "address-parent", "Field to print: address-parent, sign-in-parent or me-api")
	defaults.Flags().BoolVar(&defaultsJSON, "json", false, "Emit JSON")
	command.AddCommand(set, remove, domain, enroll, request, defaults)
	return command
}

// homelabEnrollOptions registers this homelab at kombify Me with what it knows
// about itself, its Owner's address and its name, and waits for the click in the
// confirmation mail.
func homelabEnrollOptions(cmd *cobra.Command, root string) mereach.EnrollOptions {
	lang := installer.ResolveLanguage("")
	options := mereach.EnrollOptions{
		API: mereach.DefaultAPI, AcceptLanguage: lang, Wait: true, PollInterval: 3 * time.Second, Timeout: 10 * time.Minute,
		OnPending: func(email string) {
			fmt.Fprintln(cmd.ErrOrStderr(), installer.Msg(lang, "me_verify_click", email))
		},
	}
	if owner, err := localevidence.LoadOwnerCustody(root); err == nil {
		options.Email = strings.TrimSpace(owner.PocketID.Email)
	}
	if options.Email == "" {
		options.Email = strings.TrimSpace(os.Getenv("STACKKIT_ADMIN_EMAIL"))
	}
	options.HomelabName, _ = architectureV2InitName(root)
	if parsed, err := time.ParseDuration(strings.TrimSpace(os.Getenv("STACKKIT_ME_VERIFY_TIMEOUT"))); err == nil && parsed > 0 {
		options.Timeout = parsed
	}
	if parsed, err := time.ParseDuration(strings.TrimSpace(os.Getenv("STACKKIT_ME_VERIFY_POLL_INTERVAL"))); err == nil && parsed > 0 {
		options.PollInterval = parsed
	}
	return options
}

type reachEnableOptions struct {
	kombifyMe      bool
	walletItem     string
	ownerTokenFile string
}

func newReachEnableCommand() *cobra.Command {
	options := reachEnableOptions{}
	command := &cobra.Command{
		Use:   "enable",
		Short: "Start the reach connector (requires root on the home server)",
		Long: "Exactly one source of the tunnel token:\n" +
			"  --kombify-me                  tunnel mode of this homelab's kombify.me base with its Me registration; the token is\n" +
			"                                rotated and sealed to a fresh key of this node's local custody\n" +
			"  --wallet-item <tenant>/<item> a token the kombify Vault delivered to this node (kombify-account tunnel mode, or a\n" +
			"                                tunnel Homelab provisioned in the Owner's Cloudflare account)\n" +
			"  --owner-token-file <file>     a tunnel token of the Owner's own Cloudflare account (Standard Mode); its ingress stays\n" +
			"                                in the Owner's dashboard and must lead every public hostname to " + remotereach.ListenerService,
		Args: cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runReachEnable(commandContext(cmd), cmd, getWorkDir(), options)
		},
	}
	command.Flags().BoolVar(&options.kombifyMe, "kombify-me", false, "kombify.me tunnel mode with this homelab's Me registration")
	command.Flags().StringVar(&options.walletItem, "wallet-item", "", "kombify Vault item in this node's custody holding the tunnel token, as <tenant-ref>/<item-ref>")
	command.Flags().StringVar(&options.ownerTokenFile, "owner-token-file", "", "file holding a tunnel token of the Owner's own Cloudflare account")
	return command
}

func reachHost(root string) remotereach.Host {
	return remotereach.Host{Workspace: root, Image: architecturev2renderer.RemoteReachConnectorImage(), Run: homeOverlayRun}
}

// reachDomain is the homelab's public name, or an error for a local-only one.
func reachDomain(root string) (string, error) {
	address, err := localevidence.LocalIdentityRuntimeAddress(root)
	if err != nil {
		return "", fmt.Errorf("reach: no identity runtime in this workspace (apply the StackKit first): %w", err)
	}
	if _, err := localevidence.LoadBasementRuntimeCustody(root); err != nil {
		return "", errors.New("reach: remote reach runs on a home server's Basement core; a Cloud Kit is served by its public edge")
	}
	domain := strings.ToLower(address.Domain)
	if address.SubdomainPrefix != "" || reservedHomelabName(domain) {
		return "", fmt.Errorf("reach: %s is local-only and has no remote reach path; switch it to remote access with `stackkit user owner migrate-domain --to kombify.me --owner-approve --quiesce-runtime`, or use the VPN add-on", domain)
	}
	return domain, nil
}

// reservedHomelabName is a special-use name no public DNS, certificate or
// reach path carries (lab.home included).
func reservedHomelabName(name string) bool {
	_, source := resolvedplan.ResolveIdentityOrigin(name, "")
	return source == "local-only" || source == "reserved-name"
}

func requireReachHost() error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("reach: the connector runs on a Linux home server (this is %s)", runtime.GOOS)
	}
	if os.Geteuid() != 0 {
		return errors.New("reach: the connector is a container with a custody file owned by its account; rerun with sudo")
	}
	if _, err := homeOverlayLookPath("docker"); err != nil {
		return errors.New("reach: docker is required and was not found")
	}
	return nil
}

func runReachEnable(ctx context.Context, cmd *cobra.Command, root string, options reachEnableOptions) error {
	sources := 0
	for _, set := range []bool{options.kombifyMe, options.walletItem != "", options.ownerTokenFile != ""} {
		if set {
			sources++
		}
	}
	if sources != 1 {
		return errors.New("reach: name exactly one of --kombify-me, --wallet-item or --owner-token-file")
	}
	domain, err := reachDomain(root)
	if err != nil {
		return err
	}
	if err := requireReachHost(); err != nil {
		return err
	}
	host := reachHost(root)
	if options.kombifyMe {
		host.Reconsider()
	}
	if err := host.RequireConnectorNetwork(ctx); err != nil {
		return err
	}
	var token []byte
	defer func() { clear(token) }()
	state := remotereach.State{}
	var me mereach.Client
	switch {
	case options.kombifyMe:
		base, ok := mereach.BaseOf(domain)
		if !ok {
			return fmt.Errorf("reach: %s is not a kombify.me name; --kombify-me needs the homelab domain <base>.kombify.me", domain)
		}
		registration, err := mereach.LoadRegistration(root)
		if err != nil {
			return err
		}
		if registration.Base != base {
			return fmt.Errorf("reach: the Me registration is for %s.%s, this homelab is %s", registration.Base, mereach.Zone, domain)
		}
		client := mereach.Client{Registration: registration}
		me = client
		if err := identity.ReleaseForeignSignInName(ctx, root, client); err != nil {
			return fmt.Errorf("reach: release the earlier sign-in name of %s at kombify Me: %w", domain, err)
		}
		if _, err := client.EnableTunnel(ctx); err != nil {
			var apiErr *mereach.APIError
			if errors.As(err, &apiErr) && apiErr.IsPlanEntitlementRefusal() {
				return fmt.Errorf("reach: kombify Me refused tunnel ingress (me_ingress_plan_required): %s", apiErr.PlanEntitlementGuidance())
			}
			return fmt.Errorf("reach: enable tunnel mode at kombify Me: %w", err)
		}
		view, delivered, err := client.DeliverToken(ctx, time.Now)
		if err != nil {
			return fmt.Errorf("reach: receive the connector token: %w", err)
		}
		token, state = delivered, remotereach.State{Mode: remotereach.ModeKombifyMe, Base: base, TunnelID: view.TunnelID}
	case options.walletItem != "":
		tenant, item, ok := strings.Cut(options.walletItem, "/")
		if !ok || tenant == "" || item == "" {
			return errors.New("reach: --wallet-item is <tenant-ref>/<item-ref>")
		}
		_, value, err := hostcustody.LoadWalletItem(backupcustody.HostStore(root), tenant, item)
		if err != nil {
			return fmt.Errorf("reach: the kombify Vault item is not in this node's custody (deliver it with 'stackkit wallet-item import'): %w", err)
		}
		token, state = []byte(strings.TrimSpace(string(value))), remotereach.State{Mode: remotereach.ModeWalletItem, WalletTenant: tenant, WalletItem: item}
		clear(value)
	default:
		raw, err := os.ReadFile(options.ownerTokenFile)
		if err != nil {
			return fmt.Errorf("reach: read the tunnel token file: %w", err)
		}
		token, state = []byte(strings.TrimSpace(string(raw))), remotereach.State{Mode: remotereach.ModeOwnerToken}
		clear(raw)
	}
	if err := host.Install(ctx, state, token); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Reach connector %s is running (%s) on %s, reaching only %s.\n",
		remotereach.ConnectorContainer, state.Mode, remotereach.ConnectorNetwork, remotereach.ListenerService)
	if state.Mode != remotereach.ModeKombifyMe {
		fmt.Fprintf(cmd.OutOrStdout(), "The tunnel's ingress must lead every public hostname of %s to %s.\n", domain, remotereach.ListenerService)
		return nil
	}
	if site, err := identity.ClaimHomeSignInName(ctx, root, me); err != nil {
		next := "; the identity signer retries within minutes"
		if !identity.SignInNameClaimRetryable(err) {
			next = ""
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "Signing in from outside the home does not work yet%s: %v\n", next, err)
	} else if site != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "kombify Me serves the sign-in of this homelab at https://%s.\n", site)
	}
	republishLANAddress(ctx, cmd, root, domain, me)
	republishCloudServerNames(ctx, cmd, root, me)
	return nil
}

// republishLANAddress publishes the LAN name's private address again after a
// tunnel change: Me removes that record with every tunnel teardown, and the
// LAN name serves home enrollment, not remote reach. Only a node that serves
// the LAN name publishes it; a failure leaves the Hub on the away flow until
// the identity signer's next attempt, never the command failed.
func republishLANAddress(ctx context.Context, cmd *cobra.Command, root, domain string, me mereach.Client) {
	if !lancert.Covers(root, lancert.LANName(domain), time.Now()) {
		return
	}
	if address, err := lancert.PublishAddress(ctx, root, domain, me); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "The LAN name was not published again; the identity signer retries within minutes: %v\n", err)
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "kombify Me publishes %s as %s (DNS-only) for home enrollment.\n", lancert.LANName(domain), address)
	}
}

func newReachDisableCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "disable",
		Short: "Stop the reach connector and, in kombify.me tunnel mode, remove the tunnel and its DNS records at Me",
		Args:  cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireReachHost(); err != nil {
				return err
			}
			ctx, root := commandContext(cmd), getWorkDir()
			host := reachHost(root)
			state, loadErr := host.Load()
			if loadErr != nil && !errors.Is(loadErr, os.ErrNotExist) {
				return loadErr
			}
			if err := host.SwitchOff(ctx); err != nil {
				return err
			}
			if loadErr == nil && state.Mode == remotereach.ModeKombifyMe {
				registration, err := mereach.LoadRegistration(root)
				if err != nil {
					return err
				}
				me := mereach.Client{Registration: registration}
				receipt, err := me.DisableTunnel(ctx)
				if err != nil {
					return fmt.Errorf("reach: the connector is stopped, but kombify Me did not remove the tunnel; rerun disable: %w", err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "kombify Me removed tunnel %s and its DNS records (read back absent).\n", receipt.TunnelID)
				if domain, err := reachDomain(root); err == nil {
					if base, ok := mereach.BaseOf(domain); ok && base == registration.Base {
						republishLANAddress(ctx, cmd, root, domain, me)
						republishCloudServerNames(ctx, cmd, root, me)
					}
				}
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Reach connector stopped; its token is deleted from custody.")
			return nil
		},
	}
}

func newReachStatusCommand() *cobra.Command {
	var asJSON bool
	command := &cobra.Command{
		Use: "status", Short: "Show the reach connector and, in kombify.me tunnel mode, Me's Cloudflare read-back", Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, root := commandContext(cmd), getWorkDir()
			host := reachHost(root)
			report := map[string]any{"enabled": false}
			state, err := host.Load()
			if err == nil {
				report = map[string]any{"enabled": true, "mode": state.Mode, "base": state.Base, "tunnelId": state.TunnelID, "enabledAt": state.EnabledAt, "connector": host.Health(ctx)}
				if state.Mode == remotereach.ModeKombifyMe {
					if registration, regErr := mereach.LoadRegistration(root); regErr == nil {
						if view, viewErr := (mereach.Client{Registration: registration}).Tunnel(ctx); viewErr == nil {
							report["kombifyMe"] = view
						} else {
							report["kombifyMeError"] = viewErr.Error()
						}
					}
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			} else if report["switchedOff"], err = host.SwitchedOff(); err != nil {
				return err
			}
			if asJSON {
				return writeCommandResultStatus(cmd, cmd.CommandPath(), "success", report)
			}
			if report["enabled"] != true {
				fmt.Fprintln(cmd.OutOrStdout(), "Reach connector: off.")
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Reach connector: %s (%s), since %s.\n", report["connector"], state.Mode, state.EnabledAt)
			if view, ok := report["kombifyMe"].(mereach.TunnelView); ok {
				fmt.Fprintf(cmd.OutOrStdout(), "kombify Me: tunnel %s %s, ingress %s, hostnames %s.\n", view.TunnelID, view.TunnelStatus, view.IngressService, strings.Join(view.Hostnames, ", "))
			}
			return nil
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "Emit JSON")
	return command
}
