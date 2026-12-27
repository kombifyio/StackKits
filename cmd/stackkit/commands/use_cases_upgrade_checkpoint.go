package commands

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
	"github.com/spf13/cobra"
)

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
