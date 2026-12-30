package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/spf13/cobra"
)

const applicationReleaseTimeout = 30 * time.Minute

type useCaseUpgradeOptions struct {
	to, digest, component, rollback, finalize, status, operationID, expectedHash, capability string
	ownerApprove, automatic, acceptUntested, apply, overrides, json                          bool
}

func newUseCasesUpgradeCommand() *cobra.Command {
	o := &useCaseUpgradeOptions{}
	cmd := &cobra.Command{
		Use:   "upgrade [slug]",
		Short: "Move one application to a newer release of its entry image, keeping its prior data for a rollback",
		Long: `Move one selected application to a newer release of its entry image, without
touching unrelated applications or the StackKits release. <slug> is a use case
and means its main application; an application added to a use case has a name
of its own, for example media-music next to media. --to names a tested
release the catalog admits; --to with --digest sha256:... names an untested
stable upstream release of the same image inside the module's release track
(same major; a "patch" track also keeps the minor), which needs
--accept-untested. A major release moves only with a StackKits release. An
untested tag is re-resolved from its registry for this node's platform and
refused when it no longer names that digest. The selection is stored as the
workload's release override {version, ref, digest, tested}. A later StackKits
release whose default is at or above the override supersedes it; a newer
in-track override is kept (--overrides reports which).

The command first generates the target release and downloads its images while
the application runs; whatever is refused there leaves the application as it
is. Then it stops only that application, copies each of its governed volumes
into a retained volume, reads the copy back as a file-tree digest, records an
owner-signed checkpoint and selects the target release. The application stays
stopped until generate and apply start the target release.

--component <id> moves one companion database or cache of the application
instead of its entry image: PostgreSQL, MariaDB, Valkey or Redis from its
official image, to a later stable version of the same image variant. It needs
--digest, is never automatic and is stored in the workload's componentReleases
setting. Another PostgreSQL major or MariaDB series does not open the prior
data, so the command exports it read-only with the prior image, imports it
with the new one into a staging volume and compares every account, row and
object before it replaces the live volume. A difference or a failure keeps the
prior version and data. The retained data stays until --finalize or --rollback.

--apply gives generation, checkpoint, apply and live verify 20 of the command's
30 minutes, or 150 of 180 with --component. It does not stop the application
with less than 8 of them left. On a confirmed failure it brings the prior data
back, starts the prior release, applies again and finalizes that rollback. On
cancellation, or when apply runs out of time, check --status and confirm the
interrupted work has stopped before choosing --rollback <operation-id> --apply
--owner-approve. With --json the result names update_outcome (updated,
rolled_back, rollback_failed or refused), reason_code and the prior and target
version and digest.

--rollback <operation-id> stops the application again, verifies the retained
copy, copies it back, proves the live data equals the checkpoint and selects the
prior release; the next apply starts the prior release on exactly that data, and
data written since the checkpoint is discarded. Rolling back a checkpoint that
never completed releases it and restarts the unchanged application. With
--apply the rollback runs to its end on this node: generate, apply and live
verify start the prior release, and the rollback is finalized; a rollback whose
data is already restored only converges and finalizes. With --json the result
is the same stackkit.application-update-result/v1 (update_outcome rolled_back,
reason_code rollback_requested, or rollback_failed). While an operation is
open, apply starts only the release it expects (or a later StackKits default);
without one, apply refuses every move to an earlier release.
--finalize <operation-id> removes the retained data once the change is
accepted (or after the rollback was applied). A new forward change of the same
application accepts the release it moves from: an open, completed checkpoint
whose target release is applied is finalized under the same lock, after the new
change is admitted and before its own checkpoint starts. --rollback and
--finalize take the same name as an optional expectation and refuse a
record of another application. --status reads a record and says whether the
application runs, which release, and what goes on from here.

On a node Homelab manages, a forward change also needs --capability: the
exact Homelab-signed application-release.update capability for this use
case, release, digest and tested or untested kind, verified offline against
the Owner-approved Advanced trust before the application is stopped. The
record keeps that authority, and the result reports the prior and target
StackSpec hashes so Homelab's desired state follows the override. A
standalone node takes no capability.`,
		Example: `  # Move Vaultwarden to a tested catalog release, then apply it
  stackkit use-cases upgrade vault --to 1.37.5 --owner-approve
  stackkit generate && stackkit apply

  # Move to an untested in-track release in one step, rolling back on failure
  stackkit use-cases upgrade vault --to 1.37.6 --digest sha256:<manifest digest> --accept-untested --owner-approve --apply --json

  # Move the PostgreSQL of Paperclip to another major, rolling back on failure
  stackkit use-cases upgrade paperclip --component paperclip-postgres --to 18.7-alpine --digest sha256:<index digest> --owner-approve --apply --json

  # Return to the prior release and its data, then apply it
  stackkit use-cases upgrade --rollback release.vault.20261101T120000Z --owner-approve
  stackkit generate && stackkit apply

  # Return to the prior release, apply, verify and finalize in one step
  stackkit use-cases upgrade vault --rollback release.vault.20261101T120000Z --apply --owner-approve --json

  # Accept the result and remove the retained data
  stackkit use-cases upgrade --finalize release.vault.20261101T120000Z --owner-approve

  # Report every release override and whether this release keeps it
  stackkit use-cases upgrade --overrides --json`,
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			modes := 0
			for _, set := range []bool{o.to != "", o.rollback != "", o.finalize != "", o.status != "", o.overrides} {
				if set {
					modes++
				}
			}
			switch {
			case modes != 1:
				return errors.New("choose exactly one of <slug> --to, --rollback, --finalize, --status or --overrides")
			case o.component != "" && o.automatic:
				return errors.New("--component moves a database or cache and is never automatic")
			case o.automatic && (o.to == "" || !o.apply || o.digest == "" || strings.TrimSpace(o.capability) == "" ||
				!o.acceptUntested || o.ownerApprove || o.operationID != ""):
				return errors.New("--automatic requires a new --to update with --apply, --digest, --accept-untested and --capability, without --owner-approve or --operation-id")
			case o.component != "" && o.to == "":
				return errors.New("--component belongs to <slug> --to")
			case o.to == "" && (o.digest != "" || o.acceptUntested || o.capability != ""):
				return errors.New("--digest, --accept-untested and --capability belong to <slug> --to")
			case o.apply && o.to == "" && o.rollback == "":
				return errors.New("--apply belongs to <slug> --to or --rollback")
			case o.to != "" && len(args) != 1:
				return errors.New("--to requires the use case slug")
			case (o.status != "" || o.overrides) && len(args) != 0:
				return errors.New("--status and --overrides take no slug")
			case o.status != "":
				return runApplicationReleaseStatus(cmd, *o)
			case o.overrides:
				return runApplicationReleaseOverrides(cmd, *o)
			case !o.ownerApprove && !o.automatic:
				return errors.New("--owner-approve is required: the application is stopped while its data is copied")
			}
			if err := localowner.RequireNoOpenDomainChange(getWorkDir()); err != nil {
				if o.apply {
					return writeApplicationUpdateResult(cmd, *o, applicationUpdateResult{Outcome: updateOutcomeRefused, Reason: updateRefusedDomainChangeOpen, Message: err.Error()}, err)
				}
				return err
			}
			release, err := applicationrelease.Hold(getWorkDir())
			if err != nil {
				if o.apply {
					return writeApplicationUpdateResult(cmd, *o, applicationUpdateResult{Outcome: updateOutcomeRefused, Reason: updateRefusedOperationOpen, Message: err.Error()}, err)
				}
				return err
			}
			defer release()
			switch {
			case o.rollback != "" && o.apply:
				return runApplicationReleaseRollbackApply(cmd, optionalUseCaseSlug(args), *o)
			case o.rollback != "":
				return runApplicationReleaseRollback(cmd, optionalUseCaseSlug(args), *o)
			case o.finalize != "":
				return runApplicationReleaseFinalize(cmd, optionalUseCaseSlug(args), *o)
			}
			return runApplicationReleaseForward(cmd, strings.TrimSpace(args[0]), *o)
		},
	}
	cmd.Flags().StringVar(&o.to, "to", "", "Release (image tag) to move the selected application to")
	cmd.Flags().StringVar(&o.digest, "digest", "", "Exact sha256 manifest digest of the --to release; required for a release outside the catalog")
	cmd.Flags().StringVar(&o.component, "component", "", "Move this companion database or cache of the application instead of its entry image; needs --digest")
	cmd.Flags().BoolVar(&o.acceptUntested, "accept-untested", false, "Accept a release the catalog has not tested (inside the module's release track only)")
	cmd.Flags().BoolVar(&o.apply, "apply", false, "Run checkpoint, generate, apply and live verify, rolling back automatically on failure; with --rollback, run the rollback to its finalized end")
	cmd.Flags().StringVar(&o.rollback, "rollback", "", "Return the application of this release operation to its prior release and data")
	cmd.Flags().StringVar(&o.finalize, "finalize", "", "Remove the retained data of this release operation")
	cmd.Flags().StringVar(&o.status, "status", "", "Read one release operation record")
	cmd.Flags().BoolVar(&o.overrides, "overrides", false, "Report every application release override and whether this release keeps it")
	cmd.Flags().StringVar(&o.operationID, "operation-id", "", "Resume this interrupted release checkpoint instead of starting a new one")
	cmd.Flags().StringVar(&o.expectedHash, "expected-spec-hash", "", "Require the current canonical spec hash")
	cmd.Flags().StringVar(&o.capability, "capability", "", "Homelab application-release.update capability file; required on a Homelab-managed node")
	cmd.Flags().BoolVar(&o.ownerApprove, "owner-approve", false, "Approve stopping the application while its data is copied")
	cmd.Flags().BoolVar(&o.automatic, "automatic", false, "Apply a new in-track update the Owner switched on in Homelab, with a signed deadline and installed manifest digest. Requires --apply, --digest, --accept-untested and --capability. Excludes --owner-approve and --operation-id")
	cmd.Flags().BoolVar(&o.json, "json", false, "Emit the release operation result as JSON")
	return cmd
}

func runApplicationReleaseForward(cmd *cobra.Command, slug string, o useCaseUpgradeOptions) error {
	timeout, recovery := applicationReleaseTimeout, lifecyclemutation.RecoveryBudget
	if o.component != "" {
		timeout, recovery = databaseMoveTimeout, databaseMoveRecovery
	}
	command, cancel := context.WithTimeout(cmd.Context(), timeout)
	defer cancel()
	ctx := command
	if o.apply {
		// The managed caller bounds the entire command, including rollback.
		// Reserve recovery time inside the earlier of its deadline and ours.
		deadline, _ := command.Deadline()
		var stop context.CancelFunc
		ctx, stop = context.WithDeadline(command, deadline.Add(-recovery))
		defer stop()
		// A signal ends the update as its deadline does: a stopped application
		// still comes back. A second interrupt ends the command at once. A second
		// SIGTERM does not: systemd and the Guard each send one when they stop.
		signaled, release := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer release()
		context.AfterFunc(signaled, func() { signal.Reset(os.Interrupt) })
		ctx = signaled
		if err := ctx.Err(); err != nil {
			return finishApplicationReleaseForward(ctx, command, cmd, o, applicationrelease.Record{}, nil, fmt.Errorf("cannot start the update with time for rollback: %w", err))
		}
	}
	var record applicationrelease.Record
	var prepared *preparedGeneration
	var err error
	if o.operationID != "" {
		record, prepared, err = resumeApplicationReleaseCheckpoint(ctx, slug, o)
	} else {
		record, prepared, err = startApplicationReleaseCheckpoint(ctx, slug, o)
	}
	return finishApplicationReleaseForward(ctx, command, cmd, o, record, prepared, err)
}
