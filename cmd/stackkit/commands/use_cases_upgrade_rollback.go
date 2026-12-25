package commands

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/spf13/cobra"
)

// runApplicationReleaseRollback returns the application to its prior release
// and the data retained at the checkpoint. A checkpoint that never completed
// is released instead: Apply starts nothing of the application while it is
// open, so live data is unchanged and the unchanged application restarts.
// Every precondition is checked under the lifecycle lock before live data is
// touched, and the retained copy is read back before it overwrites live data.
func runApplicationReleaseRollback(cmd *cobra.Command, slug string, o useCaseUpgradeOptions) error {
	ctx, cancel := context.WithTimeout(cmd.Context(), applicationReleaseTimeout)
	defer cancel()
	expected, err := expectApplicationReleaseUseCase(getWorkDir(), strings.TrimSpace(o.rollback), slug)
	if err != nil {
		return err
	}
	record, abandoned, err := rollbackApplicationRelease(ctx, getWorkDir(), expected.OperationID, expected.State, false)
	if err != nil {
		return err
	}
	if abandoned {
		return writeApplicationReleaseResult(cmd, o, record, "Released the incomplete checkpoint; "+record.WorkloadRef+" keeps "+record.PriorRelease, nil)
	}
	return writeApplicationReleaseResult(cmd, o, record, "Restored "+record.WorkloadRef+" data to its "+record.PriorRelease+" checkpoint; selected "+record.PriorRelease+" (data written since the checkpoint is discarded)",
		[]string{"stackkit generate", "stackkit apply", "stackkit use-cases upgrade --finalize " + record.OperationID + " --owner-approve (after the apply)"})
}

// rollbackApplicationRelease runs the rollback of one operation and reports
// whether it only released an incomplete checkpoint.
func rollbackApplicationRelease(ctx context.Context, wd, operation string, expected applicationrelease.State, interrupted bool) (applicationrelease.Record, bool, error) {
	var record applicationrelease.Record
	service, specPath, err := applicationReleaseIntentAuthority(wd)
	if err != nil {
		return record, false, err
	}
	runtime, err := restoreactivation.NewDockerRuntime(wd)
	if err != nil {
		return record, false, err
	}
	abandoned := false
	err = withLifecycleMutation(wd, "use-cases upgrade", func() error {
		var err error
		if record, err = applicationrelease.Read(wd, operation); err != nil {
			return err
		}
		// Releasing an interrupted checkpoint must never turn into a restore
		// if another process completed it before we took the lifecycle lock.
		if record.State != expected {
			return fmt.Errorf("release operation %s changed from %s to %s, check --status before continuing", operation, expected, record.State)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := requireApplicationReleaseIntent(service, specPath, record); err != nil {
			return err
		}
		// An interrupted database import may still read the live volume.
		if err := discardDatabaseMove(ctx, record); err != nil {
			return err
		}
		authority := applicationReleaseAuthority(record)
		// A checkpoint that began to put a new database in place holds the only
		// prior data in its retained copies. It is restored, never released.
		if record.State == applicationrelease.StateCheckpointStarted && !record.LiveDataChanging {
			// Cancellation only restarts the existing project. It restores no
			// volumes and stages neither Core nor the Marketplace scrubber
			// from the CLI package.
			abandoned = true
			if err := restoreactivation.HoldApplicationProject(ctx, wd, authority, record.ComposeProject); err != nil {
				return err
			}
			for _, volume := range authority.VolumeDetails {
				if err := runtime.CleanupRollback(ctx, authority, volume); err != nil {
					return err
				}
			}
			// Live runtime files never change while the checkpoint is open.
			return applicationrelease.RemoveRetainedRuntimeFiles(wd, record)
		}
		switch record.State {
		case applicationrelease.StateCheckpointStarted, applicationrelease.StateCheckpointed, applicationrelease.StateRollbackStarted:
		default:
			return fmt.Errorf("release operation %s is %s and has nothing to roll back", record.OperationID, record.State)
		}
		// Check the package of this process before archiving or retiring
		// progress, changing release state, stopping the project or restoring data.
		if err := checkApplicationReleasePackage(ctx, wd, record); err != nil {
			return err
		}
		for index, volume := range authority.VolumeDetails {
			retained, err := restoreactivation.DigestRetainedVolume(ctx, wd, authority, volume)
			if err != nil {
				return err
			}
			if !sameReadback(retained, record.Volumes[index].Checkpoint) {
				return fmt.Errorf("the retained copy of %s differs from its checkpoint; live data was not changed", volume.LiveName)
			}
		}
		// Runtime files restore after the volumes, so their retained copies
		// are checked before any live data changes.
		if err := applicationrelease.VerifyRetainedRuntimeFiles(wd, record); err != nil {
			return err
		}
		if err := prepareFailedReleaseApply(ctx, wd, service, specPath, record, interrupted); err != nil {
			return fmt.Errorf("%w %s: %w", errReleaseRecoveryHeld, record.OperationID, err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if record.State != applicationrelease.StateRollbackStarted {
			record.State = applicationrelease.StateRollbackStarted
			if record, err = applicationrelease.Persist(wd, record); err != nil {
				return err
			}
		}
		if err := retireFailedReleaseApply(wd, record); err != nil {
			return err
		}
		if err := restoreactivation.HoldApplicationProject(ctx, wd, authority, record.ComposeProject); err != nil {
			return err
		}
		if err := dropMovedDatabaseContainer(ctx, wd, record); err != nil {
			return err
		}
		for index, volume := range authority.VolumeDetails {
			if err := runtime.RestoreVolume(ctx, authority, volume); err != nil {
				return err
			}
			live, err := runtime.DigestVolume(ctx, authority, volume, false)
			if err != nil {
				return err
			}
			if !sameReadback(live, record.Volumes[index].Checkpoint) {
				return fmt.Errorf("restored %s differs from its checkpoint; the application stays stopped", volume.LiveName)
			}
		}
		// A native installation's private runtime files (the Marketplace's
		// APP_KEY, credentials and API token custody) return with the data
		// they belong to.
		return applicationrelease.RestoreRuntimeFiles(wd, record)
	})
	// The intent writer takes the lifecycle lock itself; while the record is
	// incomplete, Apply starts nothing of this application.
	if err == nil {
		err = persistApplicationReleaseIntent(wd, service, specPath, record.TargetSpecHash, record.PriorSpec)
	}
	if err == nil && abandoned {
		if err = restoreactivation.ResumeApplicationProject(ctx, wd, record.ComposeProject); err == nil {
			record.State = applicationrelease.StateAbandoned
			record, err = applicationrelease.Persist(wd, record)
		}
	} else if err == nil {
		record.State = applicationrelease.StateRolledBack
		record, err = applicationrelease.Persist(wd, record)
	}
	if err != nil {
		return record, abandoned, fmt.Errorf("rollback of %s did not complete; repeat the command: %w", operation, err)
	}
	return record, abandoned, nil
}

// runApplicationReleaseFinalize removes the retained data. After a rollback
// it first requires the prior release to be applied, because the open
// rolled-back record is what admits that earlier release.
func runApplicationReleaseFinalize(cmd *cobra.Command, slug string, o useCaseUpgradeOptions) error {
	ctx, cancel := context.WithTimeout(cmd.Context(), applicationReleaseTimeout)
	defer cancel()
	if _, err := expectApplicationReleaseUseCase(getWorkDir(), strings.TrimSpace(o.finalize), slug); err != nil {
		return err
	}
	record, _, err := finalizeApplicationRelease(ctx, getWorkDir(), strings.TrimSpace(o.finalize))
	if err != nil {
		return err
	}
	return writeApplicationReleaseResult(cmd, o, record, "Removed the retained data of "+record.OperationID, nil)
}

func finalizeApplicationRelease(ctx context.Context, wd, operation string) (applicationrelease.Record, *verifiedApplicationRuntime, error) {
	var record applicationrelease.Record
	var proof *verifiedApplicationRuntime
	runtime, err := restoreactivation.NewDockerRuntime(wd)
	if err != nil {
		return record, nil, err
	}
	err = withLifecycleMutation(wd, "use-cases upgrade", func() error {
		var err error
		record, proof, err = finalizeApplicationReleaseLocked(ctx, wd, runtime, operation)
		return err
	})
	return record, proof, err
}

// finalizeApplicationReleaseLocked removes the retained data of one completed
// checkpoint or applied rollback; the caller holds the lifecycle lock.
func finalizeApplicationReleaseLocked(ctx context.Context, wd string, runtime restoreactivation.Runtime, operation string) (applicationrelease.Record, *verifiedApplicationRuntime, error) {
	record, err := applicationrelease.Read(wd, operation)
	if err != nil {
		return record, nil, err
	}
	if record.State == applicationrelease.StateFinalized {
		// A repeated finalize (a lost answer) reads back the closed record
		// and changes nothing.
		return record, nil, nil
	}
	if record.State != applicationrelease.StateCheckpointed && record.State != applicationrelease.StateRolledBack {
		return record, nil, fmt.Errorf("release operation %s is %s; only a completed checkpoint or rollback is finalized", record.OperationID, record.State)
	}
	if record.State == applicationrelease.StateCheckpointed {
		// Accepting a change removes the only way back to the prior data, so
		// the target release must be the one the node's runtime starts.
		applied, err := applicationReleaseTargetApplied(wd, record)
		if err != nil {
			return record, nil, err
		}
		if !applied {
			return record, nil, fmt.Errorf("apply %s %s before accepting it; the retained data of %s stays", record.WorkloadRef, record.TargetRelease, record.PriorRelease)
		}
	}
	superseded := false
	if record.State == applicationrelease.StateRolledBack {
		image, applied, err := nativehost.PersistedApplicationEntryImage(wd, record.ComposeProject, record.ReleasedComponent())
		if err != nil {
			return record, nil, err
		}
		if !applied || image != record.PriorImage.Ref+"@"+record.PriorImage.Digest {
			// A later StackKits default moved the restored data forward, which
			// Apply admits (requireApplicationReleaseTransition).
			ref, digest, _ := strings.Cut(image, "@")
			if later, comparable := releaseOrder(imageReleaseTag(ref), record.PriorRelease); !applied || record.ComponentRef != "" || !comparable || !later {
				return record, nil, fmt.Errorf("apply %s %s before finalizing its rollback", record.WorkloadRef, record.PriorRelease)
			}
			if _, err := measureApplicationImage(ctx, wd, record.ComposeProject, record.EntryComponent, applicationrelease.Image{Ref: ref, Digest: digest}); err != nil {
				return record, nil, err
			}
			superseded = true
		}
	}
	// Never discard recovery data after an automatic release until the
	// expected healthy platform image is actually running under this lock.
	image := record.TargetImage
	if record.State == applicationrelease.StateRolledBack {
		image = record.PriorImage
	}
	if superseded {
		image.PlatformManifestDigest = "" // Measured above.
	}
	proof, err := verifyAutomaticRuntimeLocked(ctx, wd, record, image)
	if err != nil {
		return record, nil, err
	}
	if err := discardDatabaseMove(ctx, record); err != nil {
		return record, nil, err
	}
	authority := applicationReleaseAuthority(record)
	for _, volume := range authority.VolumeDetails {
		if err := runtime.CleanupRollback(ctx, authority, volume); err != nil {
			return record, nil, err
		}
	}
	if err := applicationrelease.RemoveRetainedRuntimeFiles(wd, record); err != nil {
		return record, nil, err
	}
	record.State = applicationrelease.StateFinalized
	record, err = applicationrelease.Persist(wd, record)
	if err == nil && record.TargetImage.PlatformManifestDigest != "" {
		pruneFailedReleaseApplies(wd, record)
	}
	return record, proof, err
}

// optionalUseCaseSlug is the use case slug --rollback and --finalize may name.
func optionalUseCaseSlug(args []string) string {
	if len(args) == 1 {
		return strings.TrimSpace(args[0])
	}
	return ""
}

// expectApplicationReleaseUseCase reads one release operation and, when the
// caller named a use case or application, refuses a record of another one
// before anything changes.
func expectApplicationReleaseUseCase(wd, operation, slug string) (applicationrelease.Record, error) {
	record, err := applicationrelease.Read(wd, operation)
	if err != nil {
		return record, err
	}
	if slug != "" && record.UseCaseRef != slug && record.WorkloadRef != slug {
		return record, fmt.Errorf("release operation %s belongs to use case %s, not %s; nothing was changed", record.OperationID, record.UseCaseRef, slug)
	}
	return record, nil
}

// requireApplicationReleaseIntent refuses before any runtime change when the
// StackSpec names neither side of the release operation.
func requireApplicationReleaseIntent(service *architecturev2.Service, specPath string, record applicationrelease.Record) error {
	raw, err := os.ReadFile(specPath) // #nosec G304 -- This reads the active StackSpec selected by the local CLI workspace loader.
	if err != nil {
		return err
	}
	current, err := service.ValidateStackSpec(raw)
	if err != nil {
		return err
	}
	if current.SpecHash != record.TargetSpecHash && current.SpecHash != record.PriorSpecHash {
		return fmt.Errorf("intent changed after release operation %s (spec hash %s); restore it before rolling back", record.OperationID, current.SpecHash)
	}
	return nil
}

func sameReadback(observed backuplifecycle.VolumeReadback, checkpoint *applicationrelease.Readback) bool {
	return checkpoint != nil && observed.Files == checkpoint.Files && observed.Bytes == checkpoint.Bytes && observed.Digest == checkpoint.Digest
}

// applicationReleaseAuthority rebuilds the narrowed restore authority from the
// signed record alone, so retained data stays reachable whatever the current
// generated plan is.
func applicationReleaseAuthority(record applicationrelease.Record) restoreactivation.Authority {
	authority := restoreactivation.Authority{OperationID: record.OperationID, PlanHash: record.PlanHash, KopiaHelperImage: record.KopiaHelperImage}
	for _, volume := range record.Volumes {
		authority.Volumes = append(authority.Volumes, volume.LiveName)
		authority.VolumeDetails = append(authority.VolumeDetails, restoreactivation.Volume{ComponentRef: volume.ComponentRef, LogicalName: volume.LogicalName, ComposeProject: volume.ComposeProject, LiveName: volume.LiveName, RollbackName: volume.RollbackName})
	}
	return authority
}

func applicationReleaseIntentAuthority(wd string) (*architecturev2.Service, string, error) {
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return nil, "", err
	}
	specPath, _, _, err := config.NewLoader(wd).ResolveStackSpecPathForRead(specFile)
	return service, specPath, err
}

// releaseOrder orders two release tags on one release line
// (resolvedplan.ComponentReleaseLater).
func releaseOrder(candidate, current string) (later, comparable bool) {
	return resolvedplan.ComponentReleaseLater(candidate, current)
}

func writeApplicationReleaseResult(cmd *cobra.Command, o useCaseUpgradeOptions, record applicationrelease.Record, summary string, next []string) error {
	volumes := make([]map[string]any, len(record.Volumes))
	for index, volume := range record.Volumes {
		volumes[index] = map[string]any{"liveName": volume.LiveName, "retainedName": volume.RollbackName, "checkpoint": volume.Checkpoint}
	}
	result := map[string]any{
		"apiVersion": "stackkit.application-release-result/v1", "operationId": record.OperationID, "state": record.State,
		"workloadRef": record.WorkloadRef, "composeProject": record.ComposeProject,
		"priorRelease": record.PriorRelease, "targetRelease": record.TargetRelease, "targetTested": !record.TargetUntested,
		"priorSpecHash": record.PriorSpecHash, "targetSpecHash": record.TargetSpecHash,
		"volumes": volumes,
	}
	standing := applicationReleaseStandingOf(cmd.Context(), record)
	if next == nil {
		next = standing.Next
	}
	result["message"], result["runtimeApplied"], result["nextSteps"] = standing.Message, standing.applied(record), next
	if standing.Running != nil {
		result["applicationRunning"] = *standing.Running
		if *standing.Running {
			result["runningRelease"] = standing.Release
		}
	}
	if record.ComponentRef != "" {
		result["componentRef"], result["databaseProduct"] = record.ComponentRef, record.DatabaseProduct
		if record.DatabaseVerification != nil {
			result["databaseVerification"] = record.DatabaseVerification
		}
	}
	if o.json {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	if o.status != "" {
		printInfo("%s", summary) // A read says nothing about success.
	} else {
		printSuccess("%s", summary)
		printInfo("Operation: %s (%s)", record.OperationID, record.State)
	}
	printInfo("%s", standing.Message)
	for _, step := range next {
		printInfo("Next: %s", step)
	}
	return nil
}
