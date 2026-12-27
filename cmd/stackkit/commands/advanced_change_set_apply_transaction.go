package commands

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kombifyio/stackkits/internal/advancedrollback"
	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
)

func executeAdvancedMutation(
	ctx context.Context,
	workspace string,
	release *lifecycleReleaseAuthority,
	checkpoint publicUpgradeCheckpoint,
	mutation publicUpgradeLifecycleSession,
	request advancedMutationRequest,
	initial advancedMutationFingerprint,
	capabilityPath, candidatePath string,
	now time.Time,
	orchestration *advancedTerramateOrchestration,
) (result publicUpgradeTransaction, err error) {
	result = publicUpgradeTransaction{
		APIVersion:  publicUpgradeTransactionAPIVersion,
		OperationID: checkpoint.OperationID,
		Status:      "pending",
		Target:      publicUpgradeExecution{ReleaseVersion: release.version()},
		Rollback: publicUpgradeRollback{
			Status: "not-started", RecoverySnapshotID: checkpoint.ExecutorStateSnapshotID,
		},
	}
	operationCtx, cancel, err := advancedTargetContext(ctx, time.Now())
	if err != nil {
		result.Status = "failed"
		return result, err
	}
	defer cancel()
	err = withPublicUpgradeTransactionLock(workspace, func(control *confinedfs.Transaction) error {
		snapshot, loadErr := loadPublicUpgradeRecoveryCheckpoint(
			workspace, checkpoint.ExecutorStateSnapshotID,
		)
		if loadErr != nil {
			return loadErr
		}
		result.Rollback.PriorReleaseVersion = snapshot.Release.Version
		advancedMutationStage("stage-rollback", "started")
		stageCtx, cancelStage := publicUpgradeDataContext(operationCtx)
		staged, stageErr := stagePublicUpgradeRollbackData(
			stageCtx, workspace, specFile, checkpoint, snapshot,
		)
		cancelStage()
		if stageErr != nil {
			return stageErr
		}
		advancedMutationStage("stage-rollback", "completed")
		result.Rollback.DataStaged = true
		result.Rollback.StagedRestoreResultID = staged.ID
		result.Rollback.Status = publicUpgradeRollbackNotRequired
		checkCtx, cancelCheck := context.WithTimeout(operationCtx, publicUpgradeCheckLimit)
		defer cancelCheck()
		if authorityErr := revalidatePublicUpgradeCurrentAuthority(
			checkCtx, workspace, specFile, snapshot,
		); authorityErr != nil {
			return authorityErr
		}

		// Offline capability, current Owner custody, candidate, signed record,
		// exact record bytes, and fresh renderer output are all revalidated
		// while the lifecycle lock is held and before target mutation.
		advancedMutationStage("revalidation", "started")
		revalidated, verifyErr := verifyAdvancedMutation(
			checkCtx, workspace, capabilityPath, candidatePath,
			request.ChangeSetID, request.ChangeSetSHA, request.Operation, now,
		)
		if verifyErr != nil {
			return verifyErr
		}
		advancedMutationStage("revalidation", "completed")
		if revalidated.fingerprint() != initial {
			return errors.New("Advanced authority changed after pre-side-effect admission")
		}

		advancedMutationStage("target", "started")
		restoreBackupBinding := func() error { return nil }
		targetErr := release.withExecutable(
			operationCtx, func(binary string) error {
				// A reconcile first forces its drifted stacks back to the
				// applied payload; promoting intent is then the first target
				// side effect. The exact prior StackSpec and every stack root
				// are already sealed in the rollback checkpoint.
				if forceErr := orchestration.forceConverge(operationCtx, workspace, revalidated); forceErr != nil {
					return forceErr
				}
				// Baseline-only stacks have no candidate graph entry. Remove
				// their exact applied local workloads through the existing native
				// owner before adopting intent; the checkpoint already seals the
				// prior runtime and data for coordinated recovery.
				if removeErr := orchestration.removeRetiredWorkloads(operationCtx, workspace, revalidated); removeErr != nil {
					return removeErr
				}
				if writeErr := writeAdvancedCandidateIntent(
					workspace, specFile, revalidated.admission.candidateRaw,
				); writeErr != nil {
					return writeErr
				}
				noteHomeOpened(workspace, revalidated.admission.baselineRaw, revalidated.admission.candidateRaw)
				// Workloads the candidate adds need their governed secret
				// custody before the target generate and apply resolve them
				// (bootstrap parity: a change set must come up configured).
				if _, secretErr := materializeAdvancedCandidateSecrets(
					workspace, revalidated.admission.candidateRaw,
				); secretErr != nil {
					return fmt.Errorf("materialize Advanced candidate secret custody: %w", secretErr)
				}
				// The candidate's backup target binding is the node's own and
				// becomes the applied one before the target resolves the
				// candidate; the checkpoint restores the Inventory if the
				// target fails.
				if externalErr := adoptAdvancedCandidateExternalBindings(workspace, revalidated); externalErr != nil {
					return fmt.Errorf("adopt the candidate Home or federation bindings: %w", externalErr)
				}
				restore, adoptErr := adoptAdvancedCandidateBackupBinding(workspace, revalidated)
				if adoptErr != nil {
					return fmt.Errorf("adopt the candidate backup target binding: %w", adoptErr)
				}
				restoreBackupBinding = restore
				return executeAdvancedTarget(
					operationCtx, binary, workspace, release, snapshot,
					revalidated.admission.candidate,
					mutation, checkpoint.OperationID, &result.Target,
					orchestration.step(workspace, revalidated),
				)
			},
		)
		if targetErr != nil {
			// Custody follows the prior baseline again before the rollback
			// regenerates and applies it.
			if restoreErr := restoreBackupBinding(); restoreErr != nil {
				targetErr = errors.Join(targetErr, fmt.Errorf("restore the backup target custody: %w", restoreErr))
			}
		}
		// A checkpoint of a Terramate-target install rolls back per stack
		// (coordinated rollback); every other checkpoint keeps the existing
		// upgrade rollback.
		rollback := selectAdvancedChangeSetRollback(snapshot, func() error {
			return rollbackPublicUpgrade(
				operationCtx, workspace, specFile, checkpoint, snapshot,
				mutation, control, false, &result,
			)
		}, orchestration.coordinatedRollback(func() (*advancedrollback.Report, error) {
			return rollbackAdvancedChangeSetCoordinated(
				operationCtx, workspace, release, checkpoint, mutation, control,
				revalidated, orchestration.tools, &result,
			)
		}))
		if targetErr != nil {
			advancedMutationStage("rollback", "started")
		}
		if settled := settleAdvancedTarget(&result, targetErr, rollback); settled != nil {
			return settled
		}
		advancedMutationStage("target", "completed")
		if transitionErr := mutation.Transition(
			lifecyclemutation.PhaseTargetVerifySucceeded,
			lifecyclemutation.PhaseCommitStarted,
		); transitionErr != nil {
			return transitionErr
		}
		if transitionErr := mutation.Transition(
			lifecyclemutation.PhaseCommitStarted,
			lifecyclemutation.PhaseCommitSucceeded,
		); transitionErr != nil {
			return transitionErr
		}
		// The candidate backup authority is now the committed baseline.
		if commitErr := backupcustody.CommitS3TargetMove(workspace); commitErr != nil {
			return fmt.Errorf("commit the backup target custody move: %w", commitErr)
		}
		if completeErr := mutation.Complete(lifecyclemutation.StatusSucceeded); completeErr != nil {
			return completeErr
		}
		result.Status = "succeeded"
		committed := time.Now().UTC()
		result.CommittedAt = &committed
		return nil
	})
	if err != nil && result.Status != "rolled-back" {
		result.Status = "failed"
		err = errors.Join(err, releaseFailedAdvancedPreparation(workspace, mutation, &result))
	}
	return result, err
}

// releaseFailedAdvancedPreparation ends an operation whose preparation failed
// before it changed the home, so the failure blocks nothing.
func releaseFailedAdvancedPreparation(
	workspace string, mutation publicUpgradeLifecycleSession, result *publicUpgradeTransaction,
) error {
	record := mutation.Record()
	if record.Status != lifecyclemutation.StatusActive || record.Phase != lifecyclemutation.PhasePrepared {
		return nil
	}
	snapshot, err := loadPublicUpgradeRecoveryCheckpoint(workspace, record.Checkpoint.ExecutorStateSnapshotID)
	if err != nil {
		return err
	}
	released, err := releaseUnstartedAdvancedMutation(workspace, record, snapshot, mutation)
	if released {
		result.Rollback.Status = publicUpgradeRollbackReleasedBeforeTarget
	}
	return err
}
