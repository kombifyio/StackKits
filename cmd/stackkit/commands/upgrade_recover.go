package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

var openPublicUpgradeRecovery = func(
	workspace, operationID string,
) (publicUpgradeLifecycleSession, lifecyclemutation.Record, error) {
	return lifecyclemutation.OpenUpgradeRecovery(workspace, operationID)
}

func recoverPublicUpgradeOperation(
	ctx context.Context,
	workspace, requestedSpec, operationID string,
	forward bool,
	retargetTo string,
	ownerApproved bool,
) (publicUpgradeTransaction, error) {
	mutation, record, err := openSettledPublicUpgradeRecovery(ctx, workspace, operationID)
	if err != nil {
		result := newPublicUpgradeRecovery(operationID)
		result.Status = "failed"
		return result, err
	}
	return recoverOpenedPublicUpgrade(ctx, workspace, requestedSpec, mutation, record, forward, retargetTo, ownerApproved)
}

func newPublicUpgradeRecovery(operationID string) publicUpgradeTransaction {
	return publicUpgradeTransaction{
		APIVersion:  publicUpgradeTransactionAPIVersion,
		OperationID: operationID,
		Status:      "recovering",
		FailedPhase: "explicit-recovery",
		Rollback: publicUpgradeRollback{
			Status: publicUpgradeRollbackFailed,
		},
	}
}

// recoverOpenedPublicUpgrade settles the operation the caller opened and closes
// it.
//
//nolint:gocyclo // One dispatch over how far the operation got; every end keeps its own evidence order.
func recoverOpenedPublicUpgrade(
	ctx context.Context,
	workspace, requestedSpec string,
	mutation publicUpgradeLifecycleSession,
	record lifecyclemutation.Record,
	forward bool,
	retargetTo string,
	ownerApproved bool,
) (result publicUpgradeTransaction, returnErr error) {
	var err error
	operationID := record.OperationID
	result = newPublicUpgradeRecovery(operationID)
	defer func() { returnErr = errors.Join(returnErr, mutation.Close()) }()
	result.Rollback.RecoverySnapshotID = record.Checkpoint.ExecutorStateSnapshotID
	result.Rollback.PriorReleaseVersion = record.Prior.Version
	result.Target.ReleaseVersion = record.Target.Version

	switch record.Status {
	case lifecyclemutation.StatusRecovered:
		result.Status = "recovered"
		if record.Phase == lifecyclemutation.PhasePrepared {
			result.Rollback.Status = publicUpgradeRollbackReleasedBeforeTarget
			return result, nil
		}
		if result.Rollback.DataRestored, err = priorDataReturned(mutation); err != nil {
			result.Status = "failed"
			return result, err
		}
		result.Rollback.returned()
		if result.Rollback.DataRestored {
			if result.Rollback.ContainersNotRestarted, err = restartHeldContainers(ctx, workspace, operationID); err != nil {
				result.Status = "failed"
				return result, err
			}
		}
		return result, nil
	case lifecyclemutation.StatusSucceeded:
		result.Status = "succeeded"
		result.Rollback.Status = publicUpgradeRollbackNotRequired
		return result, nil
	}
	if record.Phase == lifecyclemutation.PhaseCommitSucceeded {
		if err := backupcustody.CommitS3TargetMove(workspace); err != nil {
			result.Status = "failed"
			return result, fmt.Errorf("commit the backup target custody move: %w", err)
		}
		if err := mutation.Complete(lifecyclemutation.StatusSucceeded); err != nil {
			result.Status = "failed"
			return result, fmt.Errorf("complete already committed lifecycle operation: %w", err)
		}
		result.Status = "succeeded"
		result.Rollback.Status = publicUpgradeRollbackNotRequired
		return result, nil
	}
	if record.AdvancedMutation() && record.Phase != lifecyclemutation.PhaseRollbackSucceeded {
		// Forward completion repeats neither the Terramate convergence nor the
		// forced stacks of such an operation, so it could only claim success.
		if forward {
			result.Status = "failed"
			return result, fmt.Errorf(
				"lifecycle operation %s installs no other release, so there is nothing to finish forward; take it back with stackkit upgrade --recover %s, then run the change again",
				operationID, operationID,
			)
		}
		if err := takeBackAdvancedMutation(ctx, workspace, requestedSpec, record, mutation, &result); err != nil {
			result.Status = "failed"
			return result, err
		}
		result.Status = "recovered"
		return result, nil
	}
	if record.RepeatableUpgrade() && retargetTo == "" {
		done, err := finishVerifiedPublicUpgrade(ctx, workspace, requestedSpec, record, mutation, forward, &result)
		if err != nil {
			result.Status = "failed"
			return result, err
		}
		if done {
			return result, nil
		}
		record = mutation.Record()
	}
	if forward {
		admission, ok := mutation.(interface{ ForwardRecoveryAdmitted() (bool, error) })
		if !ok {
			result.Status = "failed"
			return result, errors.New("forward recovery requires an explicit lifecycle recovery session")
		}
		if admitted, err := admission.ForwardRecoveryAdmitted(); err != nil || !admitted {
			result.Status = "failed"
			if err == nil && strings.HasPrefix(record.Phase, "rollback-") {
				return result, fmt.Errorf(
					"lifecycle operation %s is on its way back to %s (phase %s) and cannot go forward any more; finish the return with stackkit upgrade --recover %s",
					operationID, record.Prior.Version, record.Phase, operationID,
				)
			}
			return result, errors.Join(fmt.Errorf(
				"lifecycle operation %s stopped at phase %s and its signed history never admitted target Apply; recover it without --forward",
				operationID, record.Phase,
			), err)
		}
		if err := servicecontrol.RequireUpgradeStartAllowed(workspace); err != nil {
			result.Status = "failed"
			return result, err
		}
		reportUpgradeStep("Finishing the upgrade forward to the approved target release.")
		if err := completePublicUpgradeForward(
			ctx, workspace, requestedSpec, record, mutation, retargetTo, false, &result,
		); err != nil {
			result.Status = "failed"
			if record.RepeatableUpgrade() && result.Target.Verified {
				result.Rollback.Status = publicUpgradeRollbackCommitRequired
			}
			return result, err
		}
		result.Status = "succeeded"
		result.FailedPhase = ""
		result.Rollback.Status = publicUpgradeRollbackNotRequired
		return result, nil
	}
	if !forward {
		released, err := releasePreparedPublicUpgrade(
			workspace, operationID, record, mutation, &result,
		)
		if err != nil {
			result.Status = "failed"
			return result, err
		}
		if released {
			return result, nil
		}
	}
	if record.Phase == lifecyclemutation.PhaseRollbackSucceeded {
		// The prior release runs again and is verified; only the end of the
		// operation was not signed.
		if err := backupcustody.SettleS3TargetMove(workspace); err != nil {
			result.Status = "failed"
			return result, fmt.Errorf("restore the backup target custody: %w", err)
		}
		if err := mutation.Complete(lifecyclemutation.StatusRecovered); err != nil {
			result.Status = "failed"
			return result, fmt.Errorf("complete already restored lifecycle operation: %w", err)
		}
		result.Status = "recovered"
		if result.Rollback.DataRestored, err = priorDataReturned(mutation); err != nil {
			result.Status = "failed"
			return result, err
		}
		result.Rollback.returned()
		if result.Rollback.DataRestored {
			if result.Rollback.ContainersNotRestarted, err = restartHeldContainers(ctx, workspace, operationID); err != nil {
				result.Status = "failed"
				return result, err
			}
		}
		return result, nil
	}
	if !explicitRollbackStartPhase(record.Phase) {
		result.Status = "failed"
		return result, fmt.Errorf(
			"lifecycle operation %s stopped at ambiguous phase %s; refusing to replay a child command",
			operationID, record.Phase,
		)
	}

	checkpoint := publicUpgradeCheckpoint{
		OperationID:             operationID,
		KopiaAnchorID:           record.Checkpoint.KopiaAnchorID,
		ExecutorStateSnapshotID: record.Checkpoint.ExecutorStateSnapshotID,
	}
	if err := checkpoint.validate(); err != nil {
		result.Status = "failed"
		return result, fmt.Errorf("validate explicit recovery checkpoint: %w", err)
	}
	err = withPublicUpgradeTransactionLock(
		workspace,
		func(controlTransaction *confinedfs.Transaction) error {
			snapshot, loadErr := loadPublicUpgradeRecoveryCheckpoint(
				workspace, checkpoint.ExecutorStateSnapshotID,
			)
			if loadErr != nil {
				return loadErr
			}
			if err := validateExplicitRecoveryAuthority(record, snapshot); err != nil {
				return err
			}
			if err := servicecontrol.RequireUpgradeStartAllowed(workspace); err != nil {
				return err
			}
			// A change set that died after moving custody to its candidate
			// authority returns custody to the authority it recorded.
			if err := backupcustody.SettleS3TargetMove(workspace); err != nil {
				return fmt.Errorf("restore the backup target custody: %w", err)
			}
			if record.Phase != lifecyclemutation.PhasePrepared {
				result.Rollback.DataStaged = true
			}
			return rollbackPublicUpgrade(
				ctx, workspace, requestedSpec, checkpoint, snapshot, mutation,
				controlTransaction, ownerApproved, &result,
			)
		},
	)
	if err != nil {
		result.Status = "failed"
		return result, err
	}
	result.Status = "recovered"
	result.Rollback.returned()
	return result, nil
}

// publicUpgradeVerifiedTarget returns the target version the signed history
// proves to have passed its live verification, or "".
func publicUpgradeVerifiedTarget(mutation publicUpgradeLifecycleSession) (string, error) {
	session, ok := mutation.(interface{ VerifiedTarget() (string, error) })
	if !ok {
		return "", nil
	}
	return session.VerifiedTarget()
}

func errPublicUpgradeTargetVerified(verified string, record lifecyclemutation.Record) error {
	return fmt.Errorf(
		"%s was verified on this homelab, so operation %s keeps the data written since; %s",
		verified, record.OperationID, publicUpgradeRepeatHint,
	)
}

// publicUpgradeVerdictPatience is how long recovery asks a target again that
// does not pass: after a restart its applications may still be starting.
const (
	publicUpgradeVerdictPatience = 10 * time.Minute
	publicUpgradeVerdictInterval = 20 * time.Second
)

// publicUpgradeTargetRefused reports whether err is the verdict of the target's
// own Verify: it ran to its end and said no. Everything else, such as a missing
// release, a plan or lock error, a limit or a cancelled command, says nothing
// about the target.
func publicUpgradeTargetRefused(ctx context.Context, err error) bool {
	var phase *publicUpgradePhaseError
	var child *exec.ExitError
	return ctx.Err() == nil && errors.As(err, &phase) && phase.phase == "target-verify" &&
		errors.As(err, &child) && child.Exited()
}

// finishVerifiedPublicUpgrade completes an upgrade whose target runs and only
// lacks its signed end. It applies nothing: the live verification runs again and
// the commit is written. An operation that stopped inside the target's Verify
// may have died right after it passed, and the home may have been used since, so
// the target is asked first there too. Only its own refusal lets the caller go
// on, forward with another Apply or back; any other error ends the recovery and
// changes nothing.
func finishVerifiedPublicUpgrade(
	ctx context.Context,
	workspace, requestedSpec string,
	record lifecyclemutation.Record,
	mutation publicUpgradeLifecycleSession,
	forward bool,
	result *publicUpgradeTransaction,
) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	verified, err := publicUpgradeVerifiedTarget(mutation)
	if err != nil {
		return false, err
	}
	switch record.Phase {
	case lifecyclemutation.PhaseTargetVerifyStarted,
		lifecyclemutation.PhaseTargetVerifySucceeded, lifecyclemutation.PhaseCommitStarted:
	default:
		if verified == "" || forward {
			return false, nil
		}
		result.Rollback.Status = publicUpgradeRollbackCommitRequired
		return false, errPublicUpgradeTargetVerified(verified, record)
	}
	if err := servicecontrol.RequireUpgradeStartAllowed(workspace); err != nil {
		return false, err
	}
	for patience := time.Now().Add(publicUpgradeVerdictPatience); ; {
		err = completePublicUpgradeForward(ctx, workspace, requestedSpec, record, mutation, "", true, result)
		if err == nil {
			result.Status = "succeeded"
			result.FailedPhase = ""
			result.Rollback.Status = publicUpgradeRollbackNotRequired
			return true, nil
		}
		// Forward applies the target again anyway; that needs no patience.
		if forward || !publicUpgradeTargetRefused(ctx, err) || time.Now().After(patience) {
			break
		}
		printInfo("%s does not pass its checks yet. Asking again.", record.Target.Version)
		select {
		case <-ctx.Done():
		case <-time.After(publicUpgradeVerdictInterval):
		}
	}
	// Forward applies the target again whatever the reason was; that opens the
	// data with the same release only.
	if ctx.Err() == nil && !result.Target.Verified && (forward || verified == "" && publicUpgradeTargetRefused(ctx, err)) {
		printInfo("%s did not pass its checks: %v", record.Target.Version, err)
		result.Target = publicUpgradeExecution{}
		result.FailedPhase = "explicit-recovery"
		return false, nil
	}
	if verified == "" && !result.Target.Verified {
		// Nothing is known about the target, so nothing is decided.
		result.Rollback.Status = publicUpgradeRollbackDataRequired
		return false, fmt.Errorf("%s could not be asked whether it works, so nothing was changed: %w", record.Target.Version, err)
	}
	if verified == "" {
		verified = record.Target.Version
	}
	result.Rollback.Status = publicUpgradeRollbackCommitRequired
	return false, errors.Join(errPublicUpgradeTargetVerified(verified, record), err)
}

func explicitRollbackStartPhase(phase string) bool {
	switch phase {
	case lifecyclemutation.PhasePrepared,
		lifecyclemutation.PhaseTargetGenerateStarted,
		lifecyclemutation.PhaseTargetGenerateSucceeded,
		lifecyclemutation.PhaseTargetApplyStarted,
		lifecyclemutation.PhaseTargetApplySucceeded,
		lifecyclemutation.PhaseTargetVerifyStarted,
		lifecyclemutation.PhaseTargetVerifySucceeded,
		lifecyclemutation.PhaseCommitStarted,
		lifecyclemutation.PhaseRollbackStarted,
		lifecyclemutation.PhaseRollbackGenerateStarted,
		lifecyclemutation.PhaseRollbackGenerateDone,
		lifecyclemutation.PhaseRollbackApplyStarted,
		lifecyclemutation.PhaseRollbackApplyDone,
		lifecyclemutation.PhaseRollbackVerifyStarted,
		lifecyclemutation.PhaseRollbackVerifyDone,
		lifecyclemutation.PhaseRollbackDataQuiesceStarted,
		lifecyclemutation.PhaseRollbackDataQuiesced,
		lifecyclemutation.PhaseRollbackDataCopyStarted,
		lifecyclemutation.PhaseRollbackDataCopySucceeded,
		lifecyclemutation.PhaseRollbackDataActivationSucceeded:
		return true
	default:
		return false
	}
}

func validateExplicitRecoveryAuthority(
	record lifecyclemutation.Record,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
) error {
	if snapshot.ID != record.Checkpoint.ExecutorStateSnapshotID ||
		(snapshot.OperationID != record.OperationID && !record.CoordinatedRollback()) ||
		snapshot.KopiaSnapshotAnchor.ID != record.Checkpoint.KopiaAnchorID ||
		snapshot.OwnerRef != record.OwnerRef ||
		architectureV2ComponentVersion(snapshot.Release.Version) != record.Prior.Version ||
		priorReleaseAuthority(snapshot) != record.Prior {
		return errors.New(
			"explicit recovery checkpoint or prior executor differs from the signed lifecycle journal",
		)
	}
	return nil
}

// releasePreparedPublicUpgrade settles an upgrade whose signed history is
// exactly the prepared phase: no target Generate, Apply or Verify and no
// rollback phase was ever recorded, so the prior release has nothing to be
// restored to and its Generate, Plan, Apply and Verify must not be replayed.
// It returns false, leaving today's rollback path in force, whenever the
// history is not exactly prepared; it refuses when the checkpoint differs
// from the signed prior authority or the workspace shows a target Apply. The
// recovering CLI may be any release that carries this code.
func releasePreparedPublicUpgrade(
	workspace, operationID string,
	record lifecyclemutation.Record,
	mutation publicUpgradeLifecycleSession,
	result *publicUpgradeTransaction,
) (bool, error) {
	if record.Phase != lifecyclemutation.PhasePrepared {
		return false, nil
	}
	release, ok := mutation.(interface {
		PreparedReleaseAdmitted() (bool, error)
		CompletePreparedRelease() error
	})
	if !ok {
		return false, nil
	}
	admitted, err := release.PreparedReleaseAdmitted()
	if err != nil {
		return false, fmt.Errorf("inspect prepared lifecycle history: %w", err)
	}
	if !admitted {
		return false, nil
	}
	checkpoint := publicUpgradeCheckpoint{
		OperationID:             operationID,
		KopiaAnchorID:           record.Checkpoint.KopiaAnchorID,
		ExecutorStateSnapshotID: record.Checkpoint.ExecutorStateSnapshotID,
	}
	if err := checkpoint.validate(); err != nil {
		return false, fmt.Errorf("validate explicit recovery checkpoint: %w", err)
	}
	err = withPublicUpgradeTransactionLock(
		workspace,
		func(_ *confinedfs.Transaction) error {
			snapshot, loadErr := loadPublicUpgradeRecoveryCheckpoint(
				workspace, checkpoint.ExecutorStateSnapshotID,
			)
			if loadErr != nil {
				return loadErr
			}
			if err := validateExplicitRecoveryAuthority(record, snapshot); err != nil {
				return err
			}
			// Nothing of the target may be applied; any doubt
			// refuses and never replays the prior release.
			if err := requirePreparedTargetNeverApplied(workspace, record, snapshot); err != nil {
				return err
			}
			if err := backupcustody.SettleS3TargetMove(workspace); err != nil {
				return fmt.Errorf("restore the backup target custody: %w", err)
			}
			if err := release.CompletePreparedRelease(); err != nil {
				return fmt.Errorf("release the prepared lifecycle operation: %w", err)
			}
			return nil
		},
	)
	if err != nil {
		return false, err
	}
	result.Status = "recovered"
	result.Rollback.Status = publicUpgradeRollbackReleasedBeforeTarget
	result.Rollback.Verified = false
	return true, nil
}

// requirePreparedTargetNeverApplied proves from workspace state, not from the
// running process, that the target of a prepared-only upgrade was never
// applied: (1) the content-addressed Apply result the checkpoint sealed still
// exists and was produced by the signed prior release, and (2) no Apply result
// at all was recorded after the checkpoint was captured (the latest applied
// executor identity is therefore still the prior release). Unreadable or
// ambiguous state is a refusal. The target in the workspace release cache
// proves nothing: every upgrade downloads it there before the operation
// starts, and only an Apply makes it the running release.
func requirePreparedTargetNeverApplied(
	workspace string,
	record lifecyclemutation.Record,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
) (returnErr error) {
	sealed := strings.TrimPrefix(snapshot.Lineage.ApplyResultHash, "sha256:")
	if sealed == "" {
		return errors.New("the checkpoint does not name its sealed Apply result; refusing to release the prepared operation")
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return fmt.Errorf("open workspace to prove the target was never applied: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return fmt.Errorf("begin target-never-applied proof: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	directory := path.Join(architectureV2ApplyEvidenceRoot, "results")
	entries, err := transaction.Walk(directory)
	if err != nil {
		return fmt.Errorf("read the Apply results to prove the target was never applied: %w", err)
	}
	sealedFound := false
	for _, entry := range entries {
		if entry.Info.IsDir() {
			continue
		}
		if !entry.Info.Mode().IsRegular() || path.Dir(entry.Path) != directory ||
			!strings.HasSuffix(path.Base(entry.Path), ".json") {
			return fmt.Errorf("Apply result directory contains an unsupported entry %q", entry.Path)
		}
		raw, _, err := transaction.ReadStable(entry.Path)
		if err != nil {
			return err
		}
		var probe struct {
			Executor  generationartifact.ApplyExecutorIdentity `json:"executor"`
			AppliedAt string                                   `json:"appliedAt"`
		}
		if err := json.Unmarshal(raw, &probe); err != nil {
			return fmt.Errorf("decode Apply result %q: %w", entry.Path, err)
		}
		appliedAt, err := time.Parse(time.RFC3339Nano, probe.AppliedAt)
		if err != nil {
			return fmt.Errorf("Apply result %q has no readable Apply time: %w", entry.Path, err)
		}
		if appliedAt.After(snapshot.CapturedAt) {
			return fmt.Errorf(
				"Apply result %q was recorded after the checkpoint; the target may have been applied, refusing to release operation %s",
				entry.Path, record.OperationID,
			)
		}
		if path.Base(entry.Path) == sealed+".json" {
			sealedFound = true
			if architectureV2ComponentVersion(probe.Executor.Version) != record.Prior.Version {
				return fmt.Errorf(
					"the sealed Apply result was produced by %s, not the signed prior release %s",
					probe.Executor.Version, record.Prior.Version,
				)
			}
		}
	}
	if !sealedFound {
		return errors.New("the checkpoint's sealed Apply result is missing; refusing to release the prepared operation")
	}
	return nil
}
