package user

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/foundation"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/remotereach"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
	"github.com/spf13/cobra"
)

type domainMigrationAPI interface {
	MigrateBasementDomain(ctx context.Context, specPath, to string, quiesceRuntime bool) (localowner.DomainMigration, error)
}
type domainMigrationAbortAPI interface {
	AbortBasementDomainMigration(ctx context.Context, specPath string) (localowner.DomainMigration, error)
}
type domainChangeFinishAPI interface {
	FinishDomainChange() error
}
type householdActivationAPI interface {
	ActivateHouseholdUser(context.Context, string) (localowner.HouseholdUser, error)
}
type householdPasskeyResetAPI interface {
	ResetHouseholdPasskey(context.Context, string) (localowner.HouseholdUser, error)
}

// DomainChange is what the root command package does around a change of the
// domain in a homelab that keeps its sign-in address: it makes sure the new
// address exists, and afterwards rolls it out.
type DomainChange interface {
	// Prepare refuses what cannot work before anything changes and returns the
	// request with its final address and StackSpec.
	Prepare(cmd *cobra.Command, root string, request DomainChangeRequest) (DomainChangeRequest, error)
	// CloseWayIn stops what leads into the homelab from outside. A change to
	// home-only runs it first; it can be repeated.
	CloseWayIn(ctx context.Context, root string) error
	// Finish generates and applies the setup and closes the way in from outside
	// for a home-only one. It can be repeated.
	Finish(cmd *cobra.Command, root string, request DomainChangeRequest, change localowner.DomainMigration) error
	// OpenWayIn opens the way in from outside once the setup runs. mode is the
	// remotereach mode to open it with; with "" it stays as it is, and one that
	// this homelab cannot open itself is named to the person.
	OpenWayIn(cmd *cobra.Command, root string, change localowner.DomainMigration, mode string) error
}

// DomainChangeRequest is the change the person asked for.
type DomainChangeRequest struct {
	To string
	// SpecPath is the StackSpec to change; SpecNamed that the person named it.
	SpecPath  string
	SpecNamed bool
}

func newDomainMigrationCommand(api householdAPI, domain DomainChange) *cobra.Command {
	command := &cobra.Command{
		Use: "migrate-domain", Short: "Change the homelab's address: from home-only to kombify.me or your own domain, and back to home-only", Args: cobra.NoArgs,
		Long: "A homelab set up with a current release has a sign-in address of its own (h<...>.kombifyid.com). It stays the same whatever address the homelab has, so passkeys, members, the recovery set and all application data stay valid. When moving to a new public address, browsers know the homelab by its address: open the new address once in each browser while it is at home, connect it there and sign in with the passkey; until then that browser counts as a new one, and bookmarks of the old address lead nowhere. When returning to home-only (lab.home), browsers that already used the home address keep working with the same passkey; only browsers that have not used the home address yet need to open it once at home.\n\n--to kombify.me gives a home-only homelab its <name>.kombify.me address: kombify Me sends one confirmation mail when this homelab is not registered yet, and the command goes on by itself once its link is opened. --to <domain> gives it your own domain, which works at home first: nothing of the homelab answers there from outside until you connect a Cloudflare tunnel of your own (stackkit reach enable --owner-token-file <file>). --to lab.home makes it home-only again: the way in from outside closes first, and the kombify.me address stays reserved.\n\nThe command checks that the homelab can run at the new address before it changes anything, then changes it, generates, applies and opens or closes the way in itself. The homelab does not answer while it restarts, and a kombify.me address answers a few minutes after the command is done, once its certificate is there. Run the same command again to finish a change that was cut off, or take it back with --abort --owner-approve, which needs no running container and starts the homelab at its address from before.\n\nAn older homelab signs in at id.<domain>, where its passkeys are bound. It cannot go back to home-only, and after a change its people register new passkeys. For the retired domain home: preserve the existing owner, CA, service secrets and users while migrating Basement intent and runtime custody from home to lab.home. Preserve the prior-release CLI, packaged tools and provider mirror before using an isolated target CLI for this command. --quiesce-runtime authorizes the command to capture the exact source Core container identities, converge the identity callback while PocketID is available, then gracefully stop and remove only those containers without deleting volumes, networks or images. Use the prior CLI for generate, apply and verify, then use the target CLI for upgrade --to <exact-release>. The upgrade checkpoint covers the migrated prior release on lab.home; this command creates no original-domain rollback checkpoint. The v0.47.4 bridge awaits real-host qualification. After rollout, enroll client DNS and new passkeys at id.lab.home. While a change is not finished, apply, upgrade and rollback are refused. Repeat this command to finish it, also when the containers or the setup file changed in between, or give it up with --abort, which needs no running container. In such an older homelab a change that is already made cannot be given up.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			approved, _ := cmd.Flags().GetBool("owner-approve")
			if !approved {
				return errors.New("domain migration requires explicit --owner-approve")
			}
			if abort, _ := cmd.Flags().GetBool("abort"); abort {
				return abortDomainMigration(cmd, api, domain)
			}
			quiesceRuntime, _ := cmd.Flags().GetBool("quiesce-runtime")
			if !quiesceRuntime {
				return errors.New("domain migration requires explicit --quiesce-runtime")
			}
			var request DomainChangeRequest
			request.To, _ = cmd.Flags().GetString("to")
			request.To = strings.ToLower(strings.TrimSpace(request.To))
			request.SpecPath, _ = cmd.Flags().GetString("spec")
			request.SpecNamed = cmd.Flags().Changed("spec")
			service, err := resolveHousehold(cmd, api)
			if err != nil {
				return err
			}
			root, err := workspaceRoot(cmd)
			if err != nil {
				return err
			}
			if domain != nil {
				// Custody nobody can read is what the change itself reports.
				host, _ := localevidence.KeptSignInSite(root)
				switch {
				case host == "" && request.To == foundation.ManagedAddressParentDomain:
					return errors.New("name the whole address of this homelab: --to <name>.kombify.me (stackkit reach registration enroll allocates it)")
				case host != "" && !cmd.Flags().Changed("to"):
					return errors.New("name the new address: --to kombify.me, --to <your own domain>, or --to lab.home for home-only")
				case host != "":
					if request, err = domain.Prepare(cmd, root, request); err != nil {
						return err
					}
				}
				if live, ok := service.(liveHousehold); ok {
					live.closeWayIn = func(ctx context.Context) error { return domain.CloseWayIn(ctx, root) }
					service = live
				}
			}
			migrator, ok := service.(domainMigrationAPI)
			if !ok {
				return errors.New("domain migration is unavailable")
			}
			result, err := migrator.MigrateBasementDomain(cmd.Context(), request.SpecPath, request.To, quiesceRuntime)
			if err != nil {
				return err
			}
			if result.SignInHost != "" && domain != nil {
				if err := domain.Finish(cmd, root, request, result); err != nil {
					return fmt.Errorf("%w; this homelab names %s now and is not finished: run the same command again, or take the change back with: stackkit user owner migrate-domain --abort --owner-approve", err, result.To)
				}
				if finisher, ok := service.(domainChangeFinishAPI); ok {
					if err := finisher.FinishDomainChange(); err != nil {
						return err
					}
				}
				// A homelab that has this address already keeps its way in as it is.
				mode := remotereach.ModeKombifyMe
				if result.Status == localowner.DomainUnchanged {
					mode = ""
				}
				if err := domain.OpenWayIn(cmd, root, result, mode); err != nil {
					return fmt.Errorf("%w; this homelab runs at %s, and only the way in from outside is missing: run the same command again", err, result.To)
				}
				return writeFinishedDomainChange(cmd, result)
			}
			if jsonOutput(cmd) {
				return writeJSON(cmd, result)
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Prepared %s -> %s and quiesced the authenticated source Core runtime. Rollout and passkey reenrollment are still required.\n", result.From, result.To); err != nil {
				return err
			}
			for _, step := range result.Next {
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), step); err != nil {
					return err
				}
			}
			return nil
		},
	}
	command.Flags().Bool("owner-approve", false, "Explicitly approve the change of the address; a homelab that signs in at id.<domain> then needs new passkeys")
	command.Flags().Bool("abort", false, "Give up a change that is not finished: the homelab gets its address from before again")
	command.Flags().Bool("quiesce-runtime", false, "Explicitly approve that the homelab stops while it changes; nothing stored is deleted")
	command.Flags().String("spec", "stack-spec.yaml", "Workspace-relative StackSpec to change")
	command.Flags().String("to", "lab.home", "The new address: kombify.me (this homelab's own <name>.kombify.me), your own domain, or lab.home for home-only")
	command.MarkFlagsMutuallyExclusive("abort", "to")
	command.MarkFlagsMutuallyExclusive("abort", "quiesce-runtime")
	return command
}

// writeFinishedDomainChange tells the person where the homelab answers now and
// what stays as it was, and what is left to do on each device.
func writeFinishedDomainChange(cmd *cobra.Command, result localowner.DomainMigration) error {
	unchanged := result.Status == localowner.DomainUnchanged
	if !unchanged {
		result.Status = "changed"
	}
	if jsonOutput(cmd) {
		return writeJSON(cmd, result)
	}
	if unchanged {
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "This homelab is at https://base.%s and was rolled out again.\n", result.To)
		return err
	}
	if !resolvedplan.PublicIdentityDomain(result.To) {
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "This homelab is at https://base.%s now.\n"+
			"Signing in stays at https://%s: the same passkeys work, and members, the recovery set and all data are unchanged.\n"+
			"Browsers that already used the home address keep working with the same passkey. Only a browser that has not used https://base.%s yet needs to open it once at home. Bookmarks of the old address lead nowhere now.\n",
			result.To, result.SignInHost, result.To)
		return err
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "This homelab is at https://base.%s now.\n%s"+
		"Signing in stays at https://%s: the same passkeys work, and members, the recovery set and all data are unchanged.\n"+
		"Browsers know the homelab by its address, so each one has to be connected again: open the new address in it once while it is at home, connect it there and sign in with the passkey. "+
		"At home that needs no other device. Bookmarks of the old address lead nowhere now.\n", result.To, certificateNote(result.To), result.SignInHost)
	return err
}

// certificateNote says that a kombify.me address gets its certificate only once
// the way in is open, minutes after the command is done.
func certificateNote(address string) string {
	if !strings.HasSuffix(address, "."+foundation.ManagedAddressParentDomain) {
		return ""
	}
	return "The certificate of this address takes a few minutes. Until it is there, a browser cannot open the address.\n"
}

func abortDomainMigration(cmd *cobra.Command, api householdAPI, domain DomainChange) error {
	service, err := resolveHousehold(cmd, api)
	if err != nil {
		return err
	}
	aborter, ok := service.(domainMigrationAbortAPI)
	if !ok {
		return errors.New("domain migration is unavailable")
	}
	specPath, _ := cmd.Flags().GetString("spec")
	result, err := aborter.AbortBasementDomainMigration(cmd.Context(), specPath)
	if err != nil {
		return err
	}
	if result.SignInHost != "" && domain != nil {
		root, err := workspaceRoot(cmd)
		if err != nil {
			return err
		}
		back := localowner.DomainMigration{From: result.To, To: result.From, SignInHost: result.SignInHost}
		if err := domain.Finish(cmd, root, DomainChangeRequest{To: back.To, SpecPath: result.SpecPath}, back); err != nil {
			return fmt.Errorf("%w; the change is given up and this homelab names %s again, but it is not rolled out: stackkit user owner migrate-domain --to %s --spec %s --owner-approve --quiesce-runtime does that again", err, back.To, back.To, result.SpecPath)
		}
		if err := domain.OpenWayIn(cmd, root, back, result.ReachMode); err != nil {
			return fmt.Errorf("%w; the change is given up and this homelab runs at %s again, and only the way in from outside is missing: stackkit reach enable --kombify-me opens it", err, back.To)
		}
	}
	if jsonOutput(cmd) {
		return writeJSON(cmd, result)
	}
	note := ""
	if result.ReachMode == remotereach.ModeKombifyMe {
		note = certificateNote(result.From)
	}
	if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Gave up the change of the homelab's address. This homelab is %s again.\n%s", result.From, note); err != nil {
		return err
	}
	for _, step := range result.Next {
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), step); err != nil {
			return err
		}
	}
	return nil
}

func newHouseholdActivateCommand(api householdAPI) *cobra.Command {
	command := &cobra.Command{
		Use: "activate <username>", Short: "Reissue passkey enrollment or re-admit a suspended household member", Args: cobra.ExactArgs(1),
		Long: "Reissue a one-time passkey registration link for a household member who has no passkey yet. A member a recovery restore suspended (stackkit break-glass restore) is re-admitted and keeps their account, apps and passkey. With --reset the Owner resets the passkey of a member who lost every usable passkey: the link is issued although Pocket ID still lists the lost ones, which the member then removes in their account settings. The Owner recovers their own account with the recovery code (stackkit break-glass redeem).",
		Example: `  # Reset the passkey of a member who lost their phone
  stackkit user activate alex --reset --owner-approve`,
		RunE: func(cmd *cobra.Command, args []string) error {
			approved, _ := cmd.Flags().GetBool("owner-approve")
			if !approved {
				return errors.New("household activation requires explicit --owner-approve")
			}
			service, err := resolveHousehold(cmd, api)
			if err != nil {
				return err
			}
			var user localowner.HouseholdUser
			if reset, _ := cmd.Flags().GetBool("reset"); reset {
				resetter, ok := service.(householdPasskeyResetAPI)
				if !ok {
					return errors.New("household passkey reset is unavailable")
				}
				user, err = resetter.ResetHouseholdPasskey(cmd.Context(), args[0])
			} else {
				activator, ok := service.(householdActivationAPI)
				if !ok {
					return errors.New("household activation is unavailable")
				}
				user, err = activator.ActivateHouseholdUser(cmd.Context(), args[0])
			}
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return writeJSON(cmd, map[string]any{"username": user.Username, "status": user.Status, "setupURL": user.SetupURL, "expiresAt": user.ExpiresAt})
			}
			text := user.Username + ": " + user.Status + "\n"
			if user.SetupURL != "" {
				text += user.SetupURL + "\n"
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), text)
			return err
		},
	}
	command.Flags().Bool("owner-approve", false, "Explicitly approve reissuing household passkey enrollment")
	command.Flags().Bool("reset", false, "Reset the passkey of a member who lost every usable passkey")
	return command
}

// homeDomainIntent is the StackSpec side of a change of this home's domain,
// with what a home that becomes home-only does before its setup closes.
type homeDomainIntent struct {
	stackspecintent.BasementDomainMigrator
	closeWayIn func(context.Context) error
}

func goesHomeOnly(from, to string) bool {
	return to == stackspecintent.LocalOnlyCanonicalZone && resolvedplan.PublicIdentityDomain(from)
}

// Leave closes the way in from outside while the home still names the address
// it led to, so nothing answers there while the home changes.
func (i homeDomainIntent) Leave(ctx context.Context, from, to string) error {
	if !goesHomeOnly(from, to) || i.closeWayIn == nil {
		return nil
	}
	return i.closeWayIn(ctx)
}

// Persist records what somebody kept at home, right before the setup closes
// everything and no longer tells. A later way out does not open that.
func (i homeDomainIntent) Persist(workspace, specPath, from, to string, before, after []byte) error {
	if goesHomeOnly(from, to) {
		if err := notePoliciesServedAtHome(workspace, before); err != nil {
			return err
		}
	}
	return i.BasementDomainMigrator.Persist(workspace, specPath, from, to, before, after)
}

func notePoliciesServedAtHome(workspace string, spec []byte) error {
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract("dev"))
	if err != nil {
		return err
	}
	kept, err := service.PoliciesServedAtHome(spec)
	if err != nil {
		return fmt.Errorf("read which applications stay at home: %w", err)
	}
	return identity.NoteHomeClosed(workspace, kept)
}

func (h liveHousehold) FinishDomainChange() error {
	return lifecyclemutation.WithIdleMutation(h.workspace, lifecyclemutation.JoinRequest{Command: "user owner migrate-domain"}, func() error {
		service, err := localowner.NewService(h.workspace)
		if err != nil {
			return err
		}
		return service.FinishDomainChange()
	})
}

// restoreHomeSpec gives the setup its address from before the change back.
func restoreHomeSpec(kept []string) localowner.RestoreDomainMigrationSpec {
	return func(workspace, specPath, from, to string, before, after []byte) (string, error) {
		// A change that is made goes back from the setup as it is now (after).
		if len(before) == 0 && len(after) != 0 && goesHomeOnly(to, from) {
			if err := notePoliciesServedAtHome(workspace, after); err != nil {
				return "", err
			}
		}
		return stackspecintent.BasementDomainMigrator{KeptHome: kept}.RestoreBefore(workspace, specPath, from, to, before, after)
	}
}

func (h liveHousehold) MigrateBasementDomain(ctx context.Context, specPath, to string, quiesceRuntime bool) (localowner.DomainMigration, error) {
	var result localowner.DomainMigration
	err := stackspecintent.WithBasementDomainMigrator(h.workspace, lifecyclemutation.JoinRequest{Command: "user owner migrate-domain"}, func(intent stackspecintent.BasementDomainMigrator) error {
		service, err := localowner.NewService(h.workspace)
		if err != nil {
			return err
		}
		// Relocating the identity origin re-binds every Owner passkey; without
		// a recovery set of the current origin a failed move is unrecoverable.
		// A homelab that keeps its sign-in address keeps its passkeys too.
		// A change that is open already passed this when it started; half made,
		// it may name the new origin, for which no set can exist yet.
		signInSite, siteErr := localevidence.KeptSignInSite(h.workspace)
		if keepsSignIn := siteErr == nil && signInSite != ""; !keepsSignIn && localowner.RequireNoOpenDomainChange(h.workspace) == nil {
			if err := identity.RequireRecoverySetWritten(h.workspace, "user owner migrate-domain"); err != nil {
				return err
			}
		}
		if intent.KeptHome, err = identity.PoliciesKeptHome(h.workspace); err != nil {
			return err
		}
		result, err = service.MigrateBasementDomain(ctx, specPath, to, homeDomainIntent{BasementDomainMigrator: intent, closeWayIn: h.closeWayIn}, quiesceRuntime)
		return err
	})
	return result, err
}

func (h liveHousehold) AbortBasementDomainMigration(ctx context.Context, specPath string) (result localowner.DomainMigration, err error) {
	abort := func() error {
		service, err := localowner.NewService(h.workspace)
		if err != nil {
			return err
		}
		kept, err := identity.PoliciesKeptHome(h.workspace)
		if err != nil {
			return err
		}
		result, err = service.AbortBasementDomainMigration(ctx, specPath, restoreHomeSpec(kept))
		return err
	}
	// An upgrade that was cut off waits for the change to end before it can be
	// recovered, so it must not hold up giving the change up. Its session holds
	// the same lock and proves that no step of it still runs.
	record, active, err := lifecyclemutation.ActiveRecord(h.workspace)
	if err != nil {
		return result, err
	}
	if !active || record.Kind != lifecyclemutation.KindUpgrade {
		err = lifecyclemutation.WithIdleMutation(h.workspace, lifecyclemutation.JoinRequest{Command: "user owner migrate-domain"}, abort)
		return result, err
	}
	session, _, err := lifecyclemutation.OpenUpgradeRecovery(h.workspace, record.OperationID)
	if err != nil {
		return result, err
	}
	err = errors.Join(abort(), session.Close())
	return result, err
}

func (h liveHousehold) ActivateHouseholdUser(ctx context.Context, username string) (localowner.HouseholdUser, error) {
	var result localowner.HouseholdUser
	err := lifecyclemutation.WithIdleMutation(h.workspace, lifecyclemutation.JoinRequest{Command: "user activate"}, func() error {
		service, err := localowner.NewService(h.workspace)
		if err != nil {
			return err
		}
		result, err = service.ActivateHouseholdUser(ctx, username)
		return err
	})
	return result, err
}

func (h liveHousehold) ResetHouseholdPasskey(ctx context.Context, username string) (localowner.HouseholdUser, error) {
	var result localowner.HouseholdUser
	err := lifecyclemutation.WithIdleMutation(h.workspace, lifecyclemutation.JoinRequest{Command: "user activate --reset"}, func() error {
		service, err := localowner.NewService(h.workspace)
		if err != nil {
			return err
		}
		result, err = service.ResetHouseholdPasskey(ctx, username)
		return err
	})
	return result, err
}
