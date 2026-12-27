package commands

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

var (
	newPublicUpgradeTransactionRunner = func() upgradelifecycle.Runner {
		return upgradelifecycle.ExecRunner{}
	}
	loadPublicUpgradeRecoveryCheckpoint = func(
		workspace, snapshotID string,
	) (upgradelifecycle.ExecutorStateSnapshot, error) {
		return (upgradelifecycle.ExecutorStateStore{}).Load(workspace, snapshotID)
	}
	stagePublicUpgradeRollbackData          = stagePublicUpgradeData
	revalidatePublicUpgradeCurrentAuthority = revalidatePublicUpgradeAuthority
	recoverPublicUpgradeExecutor            = func(
		ctx context.Context,
		workspace, snapshotID string,
		options upgradelifecycle.RecoveryOptions,
		invoke upgradelifecycle.RecoveryCommand,
	) (upgradelifecycle.ExecutorStateRecoveryResult, error) {
		options.Attestations = newPublicAttestationVerifier()
		return (upgradelifecycle.ExecutorStateStore{}).RecoverWith(
			ctx, workspace, snapshotID, options, invoke,
		)
	}
	withPublicUpgradeInstalledExecutable  = withVerifiedPublicUpgradeExecutable
	reverifyPublicUpgradeInstalledReceipt = verifyInstalledPublicUpgradeReceipt
	withPublicUpgradeTransactionLock      = withUpgradeTransactionLock
	hashPublicUpgradeExecutable           = executableFileSHA256
	removePublicUpgradeCommittedSuccess   = removePublicUpgradeSuccess
)

func runPublicUpgradeTransaction(
	ctx context.Context,
	workspace string,
	requestedSpec string,
	targetReceipt releaseindex.Receipt,
	inspection upgradelifecycle.Inspection,
	checkpoint publicUpgradeCheckpoint,
	mutation publicUpgradeLifecycleSession,
) (result publicUpgradeTransaction, err error) {
	result = publicUpgradeTransaction{
		APIVersion:  publicUpgradeTransactionAPIVersion,
		OperationID: checkpoint.OperationID,
		Status:      "pending",
		Target: publicUpgradeExecution{
			ReleaseVersion: targetReceipt.Version,
		},
		Rollback: publicUpgradeRollback{
			Status:             "not-started",
			RecoverySnapshotID: checkpoint.ExecutorStateSnapshotID,
		},
	}
	defer func() {
		if err == nil {
			return
		}
		if result.Status != "rolled-back" {
			result.Status = "failed"
		}
		if result.FailedPhase == "" {
			result.FailedPhase = "transaction"
		}
	}()
	if err := validatePublicUpgradeTargetReceipt(targetReceipt, inspection); err != nil {
		result.FailedPhase = "target-authority"
		return result, err
	}
	if mutation == nil ||
		mutation.Record().OperationID != checkpoint.OperationID ||
		mutation.Record().Checkpoint.ExecutorStateSnapshotID != checkpoint.ExecutorStateSnapshotID ||
		mutation.Record().Checkpoint.KopiaAnchorID != checkpoint.KopiaAnchorID {
		result.FailedPhase = "lifecycle-authority"
		return result, errors.New(
			"upgrade transaction requires the exact held lifecycle mutation authority",
		)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	err = withPublicUpgradeTransactionLock(
		workspace,
		func(transaction *confinedfs.Transaction) error {
			snapshot, loadErr := loadPublicUpgradeRecoveryCheckpoint(
				workspace, checkpoint.ExecutorStateSnapshotID,
			)
			if loadErr != nil {
				result.FailedPhase = "checkpoint-verify"
				return fmt.Errorf("verify rollback checkpoint before target side effects: %w", loadErr)
			}
			if snapshot.ID != checkpoint.ExecutorStateSnapshotID ||
				snapshot.OperationID != checkpoint.OperationID ||
				snapshot.KopiaSnapshotAnchor.ID != checkpoint.KopiaAnchorID {
				result.FailedPhase = "checkpoint-verify"
				return errors.New("rollback checkpoint differs from the exact upgrade operation")
			}
			result.Rollback.PriorReleaseVersion = snapshot.Release.Version
			emitPublicUpgradeTransactionEvent(checkpoint.OperationID, "rollback-data-stage", "started")
			reportUpgradeStep("Staging and verifying the rollback data copy.")

			return withPublicUpgradeInstalledExecutable(
				ctx,
				targetReceipt,
				func(targetBinary string) error {
					stageContext, cancelStage := publicUpgradeDataContext(ctx)
					staged, stageErr := stagePublicUpgradeRollbackData(
						stageContext, workspace, requestedSpec, checkpoint, snapshot,
					)
					cancelStage()
					if stageErr != nil {
						result.FailedPhase = "rollback-data-stage"
						emitPublicUpgradeTransactionEvent(checkpoint.OperationID, "rollback-data-stage", "failed")
						return fmt.Errorf("stage verified rollback data before target side effects: %w", stageErr)
					}
					result.Rollback.DataStaged = true
					result.Rollback.StagedRestoreResultID = staged.ID
					result.Rollback.Status = publicUpgradeRollbackNotRequired
					emitPublicUpgradeTransactionEvent(checkpoint.OperationID, "rollback-data-stage", "succeeded")
					checkContext, cancelCheck := context.WithTimeout(ctx, publicUpgradeCheckLimit)
					authorityErr := revalidatePublicUpgradeCurrentAuthority(
						checkContext, workspace, requestedSpec, snapshot,
					)
					cancelCheck()
					if authorityErr != nil {
						result.FailedPhase = "current-authority-reverify"
						return fmt.Errorf(
							"reverify exact current authority before target generate: %w",
							authorityErr,
						)
					}

					// The target resolves exactly the Inventory the verified
					// shadow resolved: the document the current plan was
					// generated from. The checkpoint blob is the current
					// release's projection of the re-attested workspace file
					// and may carry facts only a newer release reads.
					var targetInventoryPath string
					if len(inspection.PinnedInventory) > 0 {
						pinnedPath, cleanupPinned, pinErr := writePrivateInventoryDocument(inspection.PinnedInventory)
						if pinErr != nil {
							return fmt.Errorf("materialize the shadow-verified Inventory: %w", pinErr)
						}
						defer cleanupPinned()
						targetInventoryPath = pinnedPath
					} else {
						inventoryRelative, inventoryErr := upgradelifecycle.SnapshotInventoryBlobPath(snapshot)
						if inventoryErr != nil {
							return inventoryErr
						}
						if inventoryRelative != "" {
							targetInventoryPath = filepath.Join(workspace, filepath.FromSlash(inventoryRelative))
						}
					}
					targetErr := executePublicUpgradeRelease(
						ctx,
						newPublicUpgradeTransactionRunner(),
						targetBinary,
						workspace,
						requestedSpec,
						inspection,
						targetReceipt,
						mutation,
						snapshot.OwnerRef,
						snapshot.Lineage.OwnerBindingDigest,
						targetInventoryPath,
						&result.Target,
						checkpoint.OperationID,
					)
					if targetErr == nil {
						if transitionErr := mutation.Transition(
							lifecyclemutation.PhaseTargetVerifySucceeded,
							lifecyclemutation.PhaseCommitStarted,
						); transitionErr != nil {
							targetErr = &publicUpgradePhaseError{
								phase: "commit-start",
								cause: transitionErr,
							}
						}
					}
					if targetErr == nil {
						if verifyErr := reverifyPublicUpgradeInstalledReceipt(
							ctx, targetReceipt,
						); verifyErr != nil {
							targetErr = &publicUpgradePhaseError{
								phase: "target-release-reverify",
								cause: fmt.Errorf(
									"reverify exact installed target after live verification: %w",
									verifyErr,
								),
							}
						}
					}
					if targetErr == nil {
						now := time.Now().UTC()
						proof := newPublicUpgradeSuccessProof(checkpoint.OperationID, targetReceipt, result.Target, now)
						if commitErr := commitPublicUpgradeSuccess(transaction, proof); commitErr != nil {
							result.FailedPhase = "commit"
							targetErr = fmt.Errorf("commit verified upgrade authority: %w", commitErr)
						} else {
							if transitionErr := mutation.Transition(
								lifecyclemutation.PhaseCommitStarted,
								lifecyclemutation.PhaseCommitSucceeded,
							); transitionErr != nil {
								result.FailedPhase = "commit-journal"
								targetErr = transitionErr
							} else if completeErr := mutation.Complete(
								lifecyclemutation.StatusSucceeded,
							); completeErr != nil {
								result.FailedPhase = "commit-journal"
								targetErr = completeErr
							}
						}
						if targetErr == nil {
							result.Status = "succeeded"
							result.CommittedAt = &now
							result.SuccessProof = &proof
							emitPublicUpgradeTransactionEvent(checkpoint.OperationID, "upgrade", "succeeded")
							return nil
						}
					}

					var phaseErr *publicUpgradePhaseError
					if errors.As(targetErr, &phaseErr) {
						result.FailedPhase = phaseErr.phase
					} else if result.FailedPhase == "" {
						result.FailedPhase = "target"
					}
					if result.Target.Verified && mutation.Record().RepeatableUpgrade() {
						// The new release works and may already hold new data. Only
						// the end of the operation is missing, and recovery adds it.
						result.Rollback.Status = publicUpgradeRollbackCommitRequired
						return fmt.Errorf(
							"%s runs and is verified, but the upgrade could not be completed: %w; %s",
							targetReceipt.Version, targetErr, publicUpgradeRepeatHint,
						)
					}
					result.Rollback.Status = publicUpgradeRollbackFailed
					reportUpgradeStep("The target release did not pass its checks. Returning to the previous release.")
					rollbackErr := rollbackPublicUpgrade(
						ctx,
						workspace,
						requestedSpec,
						checkpoint,
						snapshot,
						mutation,
						transaction,
						true, // the running upgrade was approved, and its return with it
						&result,
					)
					if rollbackErr != nil {
						emitPublicUpgradeTransactionEvent(checkpoint.OperationID, "rollback", "failed")
						return errors.Join(targetErr, fmt.Errorf("automatic runtime rollback failed: %w", rollbackErr))
					}
					result.Status = "rolled-back"
					result.Rollback.returned()
					emitPublicUpgradeTransactionEvent(checkpoint.OperationID, "rollback", "succeeded")
					return &publicUpgradeRolledBackError{
						phase:   result.FailedPhase,
						cause:   targetErr,
						data:    result.Rollback.DataRestored,
						stopped: result.Rollback.ContainersNotRestarted,
					}
				},
			)
		},
	)
	return result, err
}
