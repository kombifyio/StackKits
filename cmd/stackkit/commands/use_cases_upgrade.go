package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path"
	goruntime "runtime"
	"strings"
	"syscall"
	"time"

	"github.com/kombifyio/stackkits/internal/advancedcapability"
	"github.com/kombifyio/stackkits/internal/advancedtrust"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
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
				o.ownerApprove || o.acceptUntested || o.operationID != ""):
				return errors.New("--automatic requires a new tested --to update with --apply, --digest and --capability, without --owner-approve or --accept-untested")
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
	cmd.Flags().BoolVar(&o.automatic, "automatic", false, "Apply a new tested in-track update with a signed Homelab deadline and installed manifest digest. Requires --apply, --digest and --capability. Excludes --owner-approve, --accept-untested and --operation-id")
	cmd.Flags().BoolVar(&o.json, "json", false, "Emit the release operation result as JSON")
	return cmd
}

// releaseWorkload is the one selected application of a use case whose catalog
// admits a release choice, read from the applied plan.
type releaseWorkload struct {
	workload, module, entry string
	current                 architecturev2renderer.WorkloadRelease
	choice                  resolvedplan.ComponentReleaseChoice
}

func selectReleaseWorkload(plan generationartifact.VerifiedPlan, workloads []string) (releaseWorkload, error) {
	var document struct {
		Workloads []struct {
			ID          string `json:"id"`
			Alternative struct {
				ModuleRef string `json:"moduleRef"`
			} `json:"alternative"`
		} `json:"workloads"`
		Modules []struct {
			ID      string `json:"id"`
			Runtime struct {
				EntryComponentRef string `json:"entryComponentRef"`
				Image             struct {
					Ref    string `json:"ref"`
					Digest string `json:"digest"`
				} `json:"image"`
				Components []struct {
					ID    string `json:"id"`
					Image struct {
						Ref    string `json:"ref"`
						Digest string `json:"digest"`
					} `json:"image"`
				} `json:"components"`
			} `json:"runtime"`
		} `json:"modules"`
	}
	if err := json.Unmarshal(plan.Canonical(), &document); err != nil {
		return releaseWorkload{}, err
	}
	var found []releaseWorkload
	for _, workload := range document.Workloads {
		if !containsString(workloads, workload.ID) {
			continue
		}
		choice, ok := architecturev2renderer.WorkloadReleaseChoice(workload.Alternative.ModuleRef)
		if !ok {
			continue
		}
		for _, module := range document.Modules {
			if module.ID != workload.Alternative.ModuleRef {
				continue
			}
			// A native host installation (the Marketplace Coolify) declares no
			// runtime image; its entry component carries the pin.
			image := module.Runtime.Image
			if image.Ref == "" {
				for _, component := range module.Runtime.Components {
					if component.ID == module.Runtime.EntryComponentRef {
						image = component.Image
					}
				}
			}
			release, ok := architecturev2renderer.AdmittedWorkloadReleaseForImage(module.ID, image.Ref, image.Digest)
			if !ok {
				release = imageReleaseTag(image.Ref)
				if !architecturev2renderer.WorkloadReleaseInTrack(module.ID, release) {
					return releaseWorkload{}, fmt.Errorf("%s runs an image outside its admitted releases and track", workload.ID)
				}
			}
			current := architecturev2renderer.WorkloadRelease{Release: release, Ref: image.Ref, Digest: image.Digest}
			found = append(found, releaseWorkload{workload: workload.ID, module: module.ID, entry: module.Runtime.EntryComponentRef, current: current, choice: choice})
		}
	}
	if len(found) != 1 {
		return releaseWorkload{}, errors.New("the use case selects no single application with a release choice")
	}
	return found[0], nil
}

func imageReleaseTag(ref string) string {
	separator := strings.LastIndex(ref, ":")
	if separator <= strings.LastIndex(ref, "/") || strings.Contains(ref, "@") {
		return ""
	}
	return ref[separator+1:]
}

// Reason codes of a refused application update.
const (
	updateRefusedNoReleaseChoice   = "no_release_choice"
	updateRefusedUntestedNoDigest  = "untested_requires_digest"
	updateRefusedNotAccepted       = "untested_not_accepted"
	updateRefusedInvalidRelease    = "release_invalid"
	updateRefusedOutOfTrack        = "release_outside_track"
	updateRefusedSuperseded        = "release_not_after_default"
	updateRefusedNotNewer          = "release_not_newer"
	updateRefusedDigestMismatch    = "digest_mismatch"
	updateRefusedRegistry          = "registry_unresolved"
	updateRefusedOperationOpen     = "release_operation_open"
	updateRefusedIntent            = "intent_refused"
	updateRefusedDomainChangeOpen  = "domain_change_open"
	updateFailedGenerate           = "generate_failed"
	updateFailedApply              = "apply_failed"
	updateFailedVerify             = "verify_failed"
	updateFailedCheckpoint         = "checkpoint_failed"
	updateFailedRollback           = "rollback_failed"
	updateRefusedRollback          = "rollback_refused"
	updateRollbackRequested        = "rollback_requested"
	updateTestFaultInjected        = "test_fault_injected"
	updateOutcomeUpdated           = "updated"
	updateOutcomeRolledBack        = "rolled_back"
	updateOutcomeRollbackFailed    = "rollback_failed"
	updateOutcomeRefused           = "refused"
	applicationUpdateResultVersion = "stackkit.application-update-result/v1"
)

// applicationUpdateRefusal refuses an update before any runtime change. open
// is the release operation that still governs the application, when that is
// the reason, so the caller can roll it back or finalize it.
type applicationUpdateRefusal struct {
	reason string
	open   *applicationrelease.Record
	err    error
}

func (r *applicationUpdateRefusal) Error() string { return r.err.Error() }
func (r *applicationUpdateRefusal) Unwrap() error { return r.err }

func refuseUpdate(reason string, format string, args ...any) error {
	return &applicationUpdateRefusal{reason: reason, err: fmt.Errorf(format, args...)}
}

// releaseUpdateTarget resolves --to and --digest into the exact override the
// catalog authority admits for this workload.
func releaseUpdateTarget(selected releaseWorkload, o useCaseUpgradeOptions) (resolvedplan.ComponentReleaseOverride, error) {
	var target *resolvedplan.ComponentReleaseOverride
	for _, image := range selected.choice.Admitted {
		if image.Release != o.to {
			continue
		}
		if o.digest != "" && o.digest != image.Digest {
			return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedDigestMismatch, "tested release %s is admitted with digest %s, not %s", o.to, image.Digest, o.digest)
		}
		target = &resolvedplan.ComponentReleaseOverride{Version: image.Release, Ref: image.Ref, Digest: image.Digest, Tested: true}
	}
	if target == nil {
		names := make([]string, len(selected.choice.Admitted))
		for index, image := range selected.choice.Admitted {
			names[index] = image.Release
		}
		if o.digest == "" {
			return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedUntestedNoDigest, "release %q is not a tested release of %s (tested: %s); an untested release needs --digest sha256:... and --accept-untested", o.to, selected.workload, strings.Join(names, ", "))
		}
		if !o.acceptUntested {
			return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedNotAccepted, "release %s of %s is untested (tested: %s); pass --accept-untested to accept it", o.to, selected.workload, strings.Join(names, ", "))
		}
		defaultRef := selected.choice.Admitted[0].Ref
		target = &resolvedplan.ComponentReleaseOverride{Version: o.to, Ref: defaultRef[:strings.LastIndex(defaultRef, ":")] + ":" + o.to, Digest: o.digest}
	}
	state, err := resolvedplan.EvaluateComponentRelease(selected.choice, *target)
	if err != nil {
		reason := updateRefusedInvalidRelease
		if resolvedplan.StableComponentRelease(target.Version) && !resolvedplan.ComponentReleaseInTrack(selected.choice.Track, selected.choice.Admitted[0].Release, target.Version) {
			reason = updateRefusedOutOfTrack
		}
		return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(reason, "%s: %v", selected.workload, err)
	}
	if state != resolvedplan.ComponentReleaseApplied {
		return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedSuperseded, "release %s is not after the StackKits default %s of %s", target.Version, selected.choice.Admitted[0].Release, selected.workload)
	}
	if o.automatic && !resolvedplan.ComponentReleaseInTrack(selected.choice.Track, selected.current.Release, target.Version) {
		return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedOutOfTrack, "automatic update to %s leaves the installed release track of %s", target.Version, selected.current.Release)
	}
	if target.Version == selected.current.Release {
		return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedNotNewer, "%s already runs release %s", selected.workload, target.Version)
	}
	if later, comparable := releaseOrder(target.Version, selected.current.Release); !comparable || !later {
		return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedNotNewer, "%s is earlier than the running %s; return with stackkit use-cases upgrade --rollback <operation-id> of the change that left it", target.Version, selected.current.Release)
	}
	return *target, nil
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

// startApplicationReleaseCheckpoint admits and prepares a release change while
// the application runs, and stops it only once nothing but the retained copy,
// Apply and verification can still fail.
func startApplicationReleaseCheckpoint(ctx context.Context, slug string, o useCaseUpgradeOptions) (applicationrelease.Record, *preparedGeneration, error) {
	wd := getWorkDir()
	applied, err := inspectNativeV2AppliedAuthority(ctx, wd, specFile)
	if err != nil {
		return applicationrelease.Record{}, nil, fmt.Errorf("a release change starts from the current applied plan: %w", err)
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	workloads, err := service.SelectedApplicationWorkloads(applied.Plan, slug)
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	selected, err := selectReleaseWorkload(applied.Plan, workloads)
	if err != nil {
		return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedNoReleaseChoice, "%v", err)
	}
	from := selected.current
	var target resolvedplan.ComponentReleaseOverride
	var database databaseRelease
	if o.component == "" {
		target, err = releaseUpdateTarget(selected, o)
	} else if database, err = selectDatabaseRelease(applied.Plan, selected, o.component); err == nil {
		from = database.current
		target, err = databaseUpdateTarget(selected, database, o)
	}
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	replaced, err := replaceableApplicationRelease(wd, selected.workload, o.component)
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	specPath, _, _, err := config.NewLoader(wd).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	raw, err := os.ReadFile(specPath) // #nosec G304 -- This reads the active StackSpec selected by the local CLI workspace loader.
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	current, err := service.ValidateStackSpec(raw)
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	if o.expectedHash != "" && o.expectedHash != current.SpecHash {
		return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedIntent, "expected spec hash does not match current intent; current spec hash: %s", current.SpecHash)
	}
	// The signed intent names a platform manifest, not just an index in
	// the plan. Sample Docker after grant verification and sample it again
	// inside the lifecycle lock. Never reuse the first measurement.
	var prior automaticReleaseBaseline
	resolveInstalled := func() (string, error) {
		authority, err := restoreactivation.DeriveApplicationReleaseAuthority(wd, applied.Plan, applied.Manifest, applied.Lineage, "inspect-update", selected.workload)
		if err != nil || len(authority.ComposeRuntimes) != 1 {
			return "", errors.New("no unique application project")
		}
		planPath, _, _ := applied.Plan.MetadataPaths(wd)
		live, err := installedForAutomaticUpdate(ctx, wd, planPath, applied.Plan, authority.ComposeRuntimes[0].Project, selected)
		if err != nil {
			return "", err
		}
		if prior.project != "" && prior != live {
			return "", errors.New("the running application or owner intent changed during admission")
		}
		prior = live
		return live.runtime.PlatformManifestDigest, nil
	}
	admit := func() (*applicationrelease.ManagedAuthority, error) {
		return admitApplicationReleaseIntent(wd, current.CanonicalStackSpec, applied.Plan, slug, target, o, resolveInstalled)
	}
	managed, err := admit()
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	settings := map[string]any{resolvedplan.ComponentReleaseSetting: target.Setting()}
	if o.component != "" {
		releases, err := componentReleasesWith(current.CanonicalStackSpec, selected.workload, o.component, target)
		if err != nil {
			return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedIntent, "%v", err)
		}
		settings = map[string]any{resolvedplan.ComponentReleasesSetting: releases}
	}
	candidate, err := service.MaterializeUseCaseChange(current.CanonicalStackSpec, selected.workload, architecturev2.UseCaseChange{Settings: settings}, false)
	if err != nil {
		return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedIntent, "%v", err)
	}
	// An untested tag is re-resolved now, for this node's platform: a moved
	// tag or a missing platform refuses before the application is stopped.
	if !target.Tested {
		if err := nativehost.ResolveApplicationReleaseDigest(ctx, target.Ref, target.Digest, goruntime.GOOS, goruntime.GOARCH); err != nil {
			if errors.Is(err, nativehost.ErrApplicationReleaseDigestMismatch) {
				return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedDigestMismatch, "%v", err)
			}
			return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedRegistry, "%v", err)
		}
	}
	imported := false
	if o.component != "" {
		if imported, err = prepareDatabaseRelease(ctx, wd, applied, selected, database, target); err != nil {
			return applicationrelease.Record{}, nil, err
		}
	}
	record := applicationrelease.Record{
		OperationID: "release." + selected.workload + "." + time.Now().UTC().Format("20060102T150405Z"),
		State:       applicationrelease.StateCheckpointStarted, UseCaseRef: slug, WorkloadRef: selected.workload, ModuleRef: selected.module,
		EntryComponent: selected.entry, NodeRef: applied.Owner.Binding.NodeRef,
		ComponentRef: o.component, DatabaseProduct: string(database.product),
		PriorRelease: from.Release, PriorImage: applicationrelease.Image{Ref: from.Ref, Digest: from.Digest},
		TargetRelease: target.Version, TargetImage: applicationrelease.Image{Ref: target.Ref, Digest: target.Digest}, TargetUntested: !target.Tested, Managed: managed,
		PriorSpecHash: current.SpecHash, TargetSpecHash: candidate.SpecHash, PriorSpec: current.CanonicalStackSpec, TargetSpec: candidate.CanonicalStackSpec,
	}
	if o.automatic {
		// The signed target digest identifies the immutable OCI content.
		// Resolve its platform once before taking the mutation lock.
		manifest, err := nativehost.ResolvePlatformManifestDigest(ctx, target.Ref, target.Digest, goruntime.GOOS, goruntime.GOARCH)
		if err != nil {
			return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedRegistry, "cannot verify the target platform manifest: %v", err)
		}
		record.RunningIntent = &applicationrelease.ReleaseIntent{ServiceKey: prior.intent.ServiceKey, Revision: prior.intent.Revision, Digest: prior.intent.Digest}
		record.PriorImage.PlatformManifestDigest = prior.runtime.PlatformManifestDigest
		record.TargetImage.PlatformManifestDigest = manifest
	}
	prepared, err := prepareForwardRelease(ctx, wd, record)
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	record, err = checkpointApplicationRelease(ctx, service, specPath, record, func(record applicationrelease.Record) (applicationrelease.Record, error) {
		open, found, err := applicationrelease.OpenFor(wd, selected.workload)
		if err != nil {
			return record, err
		} else if found && open.OperationID != replaced {
			return record, fmt.Errorf("release operation %s now governs %s", open.OperationID, selected.workload)
		}
		// The intent switch at the end compares the exact prior spec hash, so a
		// concurrent change of intent refuses the checkpoint. Reuse the
		// admitted plan and check its binding again before automatic work.
		authority, err := restoreactivation.DeriveApplicationReleaseAuthority(wd, applied.Plan, applied.Manifest, applied.Lineage, record.OperationID, selected.workload)
		if err != nil {
			return record, err
		}
		record.ComposeProject, record.PlanHash, record.KopiaHelperImage = authority.ComposeRuntimes[0].Project, authority.PlanHash, authority.KopiaHelperImage
		for _, volume := range authority.VolumeDetails {
			record.Volumes = append(record.Volumes, applicationrelease.Volume{ComponentRef: volume.ComponentRef, LogicalName: volume.LogicalName, ComposeProject: volume.ComposeProject, LiveName: volume.LiveName, RollbackName: volume.RollbackName})
		}
		if record.ComponentRef != "" {
			if record, err = databaseReleaseVolumes(record, database.volumes, imported); err != nil {
				return record, err
			}
			// The way back starts the prior version from this file at once.
			compose := path.Join(".stackkit/runtime/applications", record.ComposeProject, "compose.yaml")
			if record.RuntimeFiles, err = applicationrelease.CaptureRuntimeFiles(wd, []string{compose}); err != nil {
				return record, err
			}
		}
		// The Marketplace Coolify keeps APP_KEY, database credentials, its API
		// token and server identity in private runtime files beside its
		// database volume; both move back together on a rollback.
		if selected.module == architecturev2renderer.MarketplaceCoolifyModuleRef {
			if record.RuntimeFiles, err = applicationrelease.CaptureRuntimeFiles(wd, marketplaceReleaseRuntimeFiles()); err != nil {
				return record, err
			}
		}
		if err := requireApplicationReleaseSpecHash(service, specPath, record.PriorSpecHash); err != nil {
			return record, err
		}
		if record.Managed != nil {
			required := applicationReleaseNeedsServer(applied)
			record.RequiresLocalServer = &required
			if err := checkForwardApplicationRelease(ctx, wd, record); err != nil {
				return record, err
			}
		}
		if o.automatic {
			if err := requireNoInterruptedApply(wd); err != nil {
				return record, refuseUpdate(updateRefusedIntent, "%v", err)
			}
			// A registry lookup or lock wait can consume the window. Verify
			// the same grant, current trust and clock at the first mutation,
			// which may be accepting the previous checkpoint.
			planPath, _, _ := applied.Plan.MetadataPaths(wd)
			latest, err := service.ReadCanonicalPlan(planPath)
			if err != nil || latest.Binding() != applied.Plan.Binding() {
				return record, refuseUpdate(updateRefusedIntent, "the applied plan changed or could not be verified before the automatic update")
			}
			confirmed, err := admit()
			if err != nil {
				return record, err
			}
			if confirmed == nil || managed == nil || *confirmed != *managed || prior.project != record.ComposeProject {
				return record, refuseUpdate(updateRefusedIntent, "automatic update authority changed before the checkpoint")
			}
		}
		if found {
			// The admitted forward change accepts the applied release it moves
			// from. Only once everything this checkpoint derives is in hand and
			// the intent is still the one it was admitted on is the replaced
			// operation's retained data removed, before this checkpoint
			// retains the data of the running release.
			if err := acceptReplacedApplicationRelease(ctx, wd, open); err != nil {
				return record, err
			}
		}
		return record, nil
	})
	return record, prepared, err
}

// requireApplicationReleaseSpecHash refuses when the StackSpec no longer has
// the canonical hash a release change was admitted on.
func requireApplicationReleaseSpecHash(service *architecturev2.Service, specPath, hash string) error {
	raw, err := os.ReadFile(specPath) // #nosec G304 -- This reads the active StackSpec selected by the local CLI workspace loader.
	if err != nil {
		return err
	}
	current, err := service.ValidateStackSpec(raw)
	if err != nil {
		return err
	}
	if current.SpecHash != hash {
		return fmt.Errorf("intent changed after the release change was admitted (spec hash %s); nothing was accepted", current.SpecHash)
	}
	return nil
}

// replaceableApplicationRelease returns the open release operation of the
// workload that a new forward change accepts: a completed checkpoint whose
// target release is applied. Any other open operation refuses the change and
// is named in the refusal. A moved database is accepted only by its owner or by
// a further move of that same component: neither an update of the application,
// which may run on its own, nor a move of another component removes the prior
// database.
func replaceableApplicationRelease(wd, workload, component string) (string, error) {
	open, found, err := applicationrelease.OpenFor(wd, workload)
	if err != nil || !found {
		return "", err
	}
	applied, err := applicationReleaseTargetApplied(wd, open)
	if err != nil {
		return "", err
	}
	if !applied || open.ComponentRef != "" && component != open.ComponentRef {
		return "", &applicationUpdateRefusal{reason: updateRefusedOperationOpen, open: &open, err: fmt.Errorf("release operation %s still governs %s (%s); roll it back or finalize it first", open.OperationID, workload, open.State)}
	}
	return open.OperationID, nil
}

// applicationReleaseTargetApplied reports whether a completed checkpoint's
// target release is the one this node's runtime custody starts.
func applicationReleaseTargetApplied(wd string, record applicationrelease.Record) (bool, error) {
	if record.State != applicationrelease.StateCheckpointed {
		return false, nil
	}
	image, applied, err := nativehost.PersistedApplicationEntryImage(wd, record.ComposeProject, record.ReleasedComponent())
	if err != nil {
		return false, err
	}
	return applied && image == record.TargetImage.Ref+"@"+record.TargetImage.Digest, nil
}

// acceptReplacedApplicationRelease finalizes the open operation a new forward
// change replaces. The caller holds the lifecycle lock; the operation is
// checked again under it.
func acceptReplacedApplicationRelease(ctx context.Context, wd string, open applicationrelease.Record) error {
	applied, err := applicationReleaseTargetApplied(wd, open)
	if err != nil {
		return err
	}
	if !applied {
		return fmt.Errorf("release operation %s changed to %s before it was accepted", open.OperationID, open.State)
	}
	runtime, err := restoreactivation.NewDockerRuntime(wd)
	if err != nil {
		return err
	}
	_, _, err = finalizeApplicationReleaseLocked(ctx, wd, runtime, open.OperationID)
	return err
}

// resumeApplicationReleaseCheckpoint continues an interrupted checkpoint from
// its signed record alone: live data was not changed, and the intent may
// already name the target release.
func resumeApplicationReleaseCheckpoint(ctx context.Context, slug string, o useCaseUpgradeOptions) (applicationrelease.Record, *preparedGeneration, error) {
	wd := getWorkDir()
	record, err := applicationrelease.Read(wd, strings.TrimSpace(o.operationID))
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	if record.State != applicationrelease.StateCheckpointStarted || record.UseCaseRef != slug || record.TargetRelease != o.to || record.ComponentRef != o.component {
		return applicationrelease.Record{}, nil, fmt.Errorf("%s is no interrupted checkpoint of %s to %s", record.OperationID, slug, o.to)
	}
	if record.ComponentRef != "" && o.digest != record.TargetImage.Digest {
		return applicationrelease.Record{}, nil, fmt.Errorf("%s moves %s to %s, not to %s", record.OperationID, record.ComponentRef, record.TargetImage.Digest, o.digest)
	}
	if record.LiveDataChanging {
		return applicationrelease.Record{}, nil, fmt.Errorf("%s stopped while it replaced the live database; roll it back with --rollback %s", record.OperationID, record.OperationID)
	}
	// A managed checkpoint resumes only under the authority it started with.
	if managed, err := applicationReleaseIntentManaged(wd, record.PriorSpec); err != nil {
		return applicationrelease.Record{}, nil, err
	} else if managed && record.Managed == nil {
		return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedIntent, "%s started without the Homelab authority this managed node requires", record.OperationID)
	}
	service, specPath, err := applicationReleaseIntentAuthority(wd)
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	// The interrupted attempt may have left the application stopped.
	prepared, err := prepareForwardRelease(ctx, wd, record)
	if err != nil {
		return applicationrelease.Record{}, nil, fmt.Errorf("%s did not continue; start the unchanged application with %s: %w", record.OperationID, applicationReleaseReturnCommand(record), err)
	}
	record, err = checkpointApplicationRelease(ctx, service, specPath, record, nil)
	return record, prepared, err
}

// finishApplicationReleaseForward reports a checkpoint, or with --apply runs
// the update to its outcome.
func finishApplicationReleaseForward(ctx, command context.Context, cmd *cobra.Command, o useCaseUpgradeOptions, record applicationrelease.Record, prepared *preparedGeneration, err error) error {
	if o.apply {
		// Only a checkpoint admitted and persisted by this attempt may be
		// released automatically. Reading an operation to resume it is not enough.
		if err != nil && record.OperationID == "" {
			var refusal *applicationUpdateRefusal
			result := applicationUpdateResult{Outcome: updateOutcomeRefused, Reason: updateFailedCheckpoint, Message: err.Error()}
			if errors.As(err, &refusal) {
				result.Reason = refusal.reason
			}
			var serviceErr *servicecontrol.Error
			if errors.As(err, &serviceErr) && serviceErr.ReasonCode == servicecontrol.ReasonServiceStopped {
				result.Reason = serviceErr.ReasonCode
			}
			if refusal != nil && refusal.open != nil {
				result.OpenOperationID, result.OpenOperationState = refusal.open.OperationID, refusal.open.State
			}
			return writeApplicationUpdateResult(cmd, o, result, err)
		}
		return applyApplicationRelease(ctx, command, cmd, o, record, prepared, err)
	}
	if err != nil {
		return err
	}
	return writeApplicationReleaseResult(cmd, o, record, "Checkpointed "+record.WorkloadRef+" "+record.PriorRelease+"; selected "+record.TargetRelease,
		[]string{"stackkit generate", "stackkit apply", "stackkit use-cases upgrade --rollback " + record.OperationID + " --owner-approve (return to " + record.PriorRelease + " with its data)", "stackkit use-cases upgrade --finalize " + record.OperationID + " --owner-approve (accept and remove the retained data)"})
}

// checkpointApplicationRelease holds the application, retains and reads back
// each governed volume and switches the intent, all under the lifecycle lock.
func checkpointApplicationRelease(ctx context.Context, service *architecturev2.Service, specPath string, record applicationrelease.Record, bind func(applicationrelease.Record) (applicationrelease.Record, error)) (applicationrelease.Record, error) {
	wd := getWorkDir()
	var started applicationrelease.Record
	err := withLifecycleMutation(wd, "use-cases upgrade", func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := servicecontrol.RequireUpgradeStartAllowed(wd); err != nil {
			return err
		}
		// An adoption in progress refuses generate and apply.
		if err := (applicationlifecycle.Store{Workspace: wd}).RequireNoAdoption(); err != nil {
			return err
		}
		var err error
		if bind != nil {
			if record, err = bind(record); err != nil {
				return err
			}
		} else if record, err = applicationrelease.Read(wd, record.OperationID); err != nil {
			return err
		} else if record.State != applicationrelease.StateCheckpointStarted {
			return fmt.Errorf("release operation %s is %s, not an interrupted checkpoint", record.OperationID, record.State)
		} else if err := checkForwardApplicationRelease(ctx, wd, record); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if record, err = applicationrelease.Persist(wd, record); err != nil {
			return err
		}
		started = record
		authority := applicationReleaseAuthority(record)
		if err := restoreactivation.HoldApplicationProject(ctx, wd, authority, record.ComposeProject); err != nil {
			return err
		}
		if err := applicationrelease.RetainRuntimeFiles(wd, record); err != nil {
			return err
		}
		runtime, err := restoreactivation.NewDockerRuntime(wd)
		if err != nil {
			return err
		}
		for index, volume := range authority.VolumeDetails {
			// A volume read back before an interruption stays complete: Apply
			// starts nothing of this application while the checkpoint is open.
			if record.Volumes[index].Checkpoint != nil {
				continue
			}
			if err := runtime.PrepareRollback(ctx, authority, volume); err != nil {
				return err
			}
			live, err := runtime.DigestVolume(ctx, authority, volume, false)
			if err != nil {
				return err
			}
			retained, err := restoreactivation.DigestRetainedVolume(ctx, wd, authority, volume)
			if err != nil {
				return err
			}
			if retained != live {
				return fmt.Errorf("the retained copy of %s differs from its live data", volume.LiveName)
			}
			record.Volumes[index].Checkpoint = &applicationrelease.Readback{Files: retained.Files, Bytes: retained.Bytes, Digest: retained.Digest}
			if record, err = applicationrelease.Persist(wd, record); err != nil {
				return err
			}
		}
		record, err = migrateDatabaseRelease(ctx, wd, record)
		return err
	})
	replacing := record.LiveDataChanging
	// The intent writer takes the lifecycle lock itself. Until the record
	// completes, Apply starts nothing of this application.
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = persistApplicationReleaseIntent(wd, service, specPath, record.PriorSpecHash, record.TargetSpec)
	}
	if err == nil {
		record.State = applicationrelease.StateCheckpointed
		record, err = applicationrelease.Persist(wd, record)
	}
	if err != nil {
		if started.OperationID == "" {
			return applicationrelease.Record{}, err
		}
		// Once the live database is being replaced the checkpoint does not
		// resume. The signed record says so whichever step failed.
		if signed, readErr := applicationrelease.Read(wd, started.OperationID); replacing || readErr == nil && signed.LiveDataChanging {
			return started, fmt.Errorf("release checkpoint %s did not complete after it began to replace the live database; return to the prior data with stackkit use-cases upgrade --rollback %s --owner-approve: %w", started.OperationID, started.OperationID, err)
		}
		return started, fmt.Errorf("release checkpoint %s did not complete; resume with --operation-id %s or release it with --rollback %s: %w", started.OperationID, started.OperationID, started.OperationID, err)
	}
	return record, nil
}

// marketplaceReleaseRuntimeFiles is the private Marketplace runtime closure a
// release checkpoint retains (localbackuppolicy.MarketplaceRuntimeFiles).
func marketplaceReleaseRuntimeFiles() []string {
	names := localbackuppolicy.MarketplaceRuntimeFiles()
	paths := make([]string, len(names))
	for index, name := range names {
		paths[index] = path.Join(localbackuppolicy.MarketplaceRuntimeDirectory, name)
	}
	return paths
}

// persistApplicationReleaseIntent switches the StackSpec from one exact
// release intent to the other; an already switched spec is left as it is.
func persistApplicationReleaseIntent(wd string, service *architecturev2.Service, specPath, fromHash string, to []byte) error {
	raw, err := os.ReadFile(specPath) // #nosec G304 -- This reads the active StackSpec selected by the local CLI workspace loader.
	if err != nil {
		return err
	}
	current, err := service.ValidateStackSpec(raw)
	if err != nil {
		return err
	}
	candidate, err := service.ValidateStackSpec(to)
	if err != nil {
		return err
	}
	if current.SpecHash == candidate.SpecHash {
		return nil
	}
	if current.SpecHash != fromHash {
		return fmt.Errorf("intent changed after the release checkpoint (spec hash %s); restore it before continuing", current.SpecHash)
	}
	_, err = stackspecintent.Persist(stackspecintent.Request{WorkspaceRoot: wd, SpecPath: specPath, Candidate: candidate.CanonicalStackSpec, ExpectedSpecHash: fromHash, BuildVersion: version, Authority: service})
	return err
}

// admitApplicationReleaseIntent admits the intent change of one scoped release
// change. A Standard single-node installation needs only the Owner's approval.
// A node Homelab manages changes its intent only under the exact
// application-release.update capability Homelab issued for this use case,
// release, digest and release kind, verified offline against the
// Owner-approved trust, as the managed transfer steps are; the returned
// authority is kept in the owner-signed record. Both modes run on one node of
// one site: a multi-node intent changes through Advanced change sets.
func admitApplicationReleaseIntent(workspace string, canonical []byte, plan generationartifact.VerifiedPlan, slug string, target resolvedplan.ComponentReleaseOverride, o useCaseUpgradeOptions, resolveInstalled func() (string, error)) (*applicationrelease.ManagedAuthority, error) {
	var document struct {
		Nodes []json.RawMessage `json:"nodes"`
		Sites []json.RawMessage `json:"sites"`
	}
	if err := json.Unmarshal(canonical, &document); err != nil {
		return nil, err
	}
	managed, err := applicationReleaseIntentManaged(workspace, canonical)
	if err != nil {
		return nil, refuseUpdate(updateRefusedIntent, "%v", err)
	}
	if len(document.Nodes) != 1 || len(document.Sites) != 1 {
		return nil, refuseUpdate(updateRefusedIntent, "a scoped release change runs on a single-node installation; a multi-node intent changes through Homelab Advanced change sets")
	}
	if !managed {
		if o.automatic || strings.TrimSpace(o.capability) != "" {
			return nil, refuseUpdate(updateRefusedIntent, "a standalone installation updates without a Homelab capability; this node holds no Advanced trust")
		}
		return nil, nil
	}
	refuse := func(err error) error {
		if reason, ok := advancedcapability.Reason(err); ok {
			if o.automatic && reason == advancedcapability.ReasonCapabilityScopeMismatch {
				return refuseUpdate(string(reason), "%v. Check the current image and owner intent with stackkit use-cases inspect-update %s --json before requesting another grant", err, slug)
			}
			return refuseUpdate(string(reason), "%v", err)
		}
		return refuseUpdate(updateRefusedIntent, "%v", err)
	}
	if strings.TrimSpace(o.capability) == "" {
		return nil, refuse(&advancedcapability.Denial{Code: advancedcapability.ReasonCapabilityRequired, Field: "capability", Detail: "a release change on a Homelab-managed node requires its exact application-release.update capability; nothing was stopped"})
	}
	raw, err := readAdvancedRegular(resolvePathFromWorkDir(workspace, o.capability), maxAdvancedTrustBundleBytes, "Advanced capability")
	if err != nil {
		return nil, refuse(err)
	}
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return nil, refuse(&advancedcapability.Denial{Code: advancedcapability.ReasonCapabilityScopeMismatch, Field: "ownerRef", Detail: "verified local Owner custody is required"})
	}
	trusted, err := advancedtrust.Load(workspace)
	if err != nil {
		return nil, refuse(&advancedcapability.Denial{Code: advancedcapability.ReasonTrustBundleUnavailable, Field: "trustBundle", Detail: "verified Owner-approved local trust is required"})
	}
	var local struct {
		StackID string `json:"stackId"`
	}
	if err := json.Unmarshal(plan.Canonical(), &local); err != nil {
		return nil, refuse(err)
	}
	kind := "tested"
	if !target.Tested {
		kind = "untested"
	}
	trust := trusted.TrustBundle()
	grant, err := advancedcapability.Verify(raw, advancedcapability.Request{
		Now: time.Now().UTC(), TrustBundle: &trust, StackID: local.StackID, OwnerRef: owner.OwnerRef,
		Operation:                              advancedcapability.OperationApplicationReleaseUpdate,
		ApplicationRelease:                     &advancedcapability.ApplicationRelease{ComponentRef: o.component, ReleaseKind: kind, TargetDigest: target.Digest, TargetRelease: target.Version, UseCaseRef: slug},
		AutomaticApplicationUpdate:             o.automatic,
		ResolveInstalledPlatformManifestDigest: resolveInstalled,
	})
	if err != nil {
		return nil, refuse(err)
	}
	if o.automatic {
		// Docker inspection runs after Verify takes its clock sample.
		// An expired grant cannot start a checkpoint after a slow read.
		now := time.Now().UTC()
		deadline, err := time.Parse(time.RFC3339, grant.ApplicationRelease.ExecuteBefore)
		if err != nil || !now.Before(deadline) || !now.Before(grant.ExpiresAt) {
			return nil, refuseUpdate(string(advancedcapability.ReasonCapabilityExpired), "automatic application update authorization expired during inspection")
		}
	}
	digest := sha256.Sum256(raw)
	authority := &applicationrelease.ManagedAuthority{CapabilityID: grant.CapabilityID, CapabilitySHA256: "sha256:" + hex.EncodeToString(digest[:]), IssuerID: grant.IssuerID, KeyID: grant.KeyID}
	// A fixture capability's forced failure is the issuer's signed choice; the
	// owner-signed record keeps it so a resumed update fails the same way.
	if grant.ApplicationRelease != nil && grant.ApplicationRelease.TestFault != nil {
		authority.TestFault = grant.ApplicationRelease.TestFault.Stage
	}
	return authority, nil
}

// applicationReleaseIntentManaged reports whether the intent is Homelab
// managed (Advanced): install.mode advanced or an imported Advanced trust.
func applicationReleaseIntentManaged(workspace string, canonical []byte) (bool, error) {
	var document struct {
		Install struct {
			Mode string `json:"mode"`
		} `json:"install"`
	}
	if err := json.Unmarshal(canonical, &document); err != nil {
		return false, err
	}
	return advancedManagedIntent(workspace, document.Install.Mode)
}
