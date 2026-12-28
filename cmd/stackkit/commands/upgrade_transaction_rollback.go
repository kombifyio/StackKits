package commands

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

func rollbackPublicUpgrade(
	ctx context.Context,
	workspace, requestedSpec string,
	checkpoint publicUpgradeCheckpoint,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
	mutation publicUpgradeLifecycleSession,
	controlTransaction *confinedfs.Transaction,
	dataReturnApproved bool,
	transaction *publicUpgradeTransaction,
) error {
	transaction.FailedPhase = publicUpgradeFailurePhase(transaction.FailedPhase)
	emitPublicUpgradeTransactionEvent(checkpoint.OperationID, "rollback", "started")
	if mutation == nil {
		return errors.New("rollback requires held lifecycle mutation authority")
	}
	defer func() {
		record := mutation.Record()
		transaction.Rollback.begun = record.UpgradeDataActivation != nil || strings.HasPrefix(record.Phase, "rollback-")
	}()
	ctx, cancel := publicUpgradeRollbackContext(ctx)
	defer cancel()
	record := mutation.Record()
	if record.Phase == lifecyclemutation.PhaseCommitSucceeded {
		transaction.Rollback.Status = publicUpgradeRollbackCommitRequired
		return fmt.Errorf("target commit succeeded; retain its success proof and finalize operation %s with explicit upgrade recovery", checkpoint.OperationID)
	}
	// Data goes back only when this operation changes the release, and never
	// under a release that was verified: what was written since is the owner's.
	changesRelease := record.RepeatableUpgrade()
	if changesRelease {
		verified, err := publicUpgradeVerifiedTarget(mutation)
		if err != nil {
			return err
		}
		if verified != "" {
			transaction.Rollback.Status = publicUpgradeRollbackCommitRequired
			return errPublicUpgradeTargetVerified(verified, record)
		}
	}
	if err := removePublicUpgradeCommittedSuccess(
		controlTransaction, checkpoint.OperationID,
	); err != nil {
		return fmt.Errorf(
			"remove stale upgrade success authority before rollback: %w", err,
		)
	}
	rollbackAdmission := record.RequirePreApplyUpgradeRollback()
	if recovery, ok := mutation.(interface{ RequirePreApplyUpgradeRollback() error }); ok {
		rollbackAdmission = recovery.RequirePreApplyUpgradeRollback()
	}
	returned, err := priorDataReturned(mutation)
	if err != nil {
		return err
	}
	options := upgradelifecycle.RecoveryOptions{
		KeepOpenTofuState: returned,
		WrittenByTarget: func(current, captured []byte) bool {
			return servedAwayFrom(workspace, captured, current)
		},
		// A change set adopts its candidate StackSpec before its target runs.
		ReplaceAuthority: record.AdvancedMutation(),
	}
	if err := requireRecoveredOperationsExecutables(workspace, snapshot); err != nil {
		// The prior release's Apply would be refused, after its applications
		// were stopped for it.
		if rollbackAdmission != nil {
			transaction.Rollback.dataUntouched(record)
		}
		return fmt.Errorf("operation %s retains its recovery checkpoint; nothing was changed: %w", checkpoint.OperationID, err)
	}
	if rollbackAdmission != nil && !changesRelease {
		transaction.Rollback.Status = publicUpgradeRollbackDataRequired
		return fmt.Errorf("operation %s retains its recovery checkpoint; prior-runtime restart is blocked: %w", checkpoint.OperationID, rollbackAdmission)
	}
	if rollbackAdmission != nil {
		// The target may have changed the live data. The prior release starts
		// only after the restore point's data is back. A return that has begun
		// is finished; starting one later discards what the home wrote since.
		restorePoint := snapshot.CapturedAt.UTC().Format(time.RFC3339)
		transaction.Rollback.RestorePointAt = restorePoint
		if record.UpgradeDataActivation == nil && !dataReturnApproved {
			transaction.Rollback.Status = publicUpgradeRollbackDataRequired
			return fmt.Errorf(
				"returning to %s puts the data from %s back and discards everything written since; nothing was changed. Approve that with stackkit upgrade --recover %s --owner-approve, or finish %s instead with --forward",
				snapshot.Release.Version, restorePoint, checkpoint.OperationID, record.Target.Version,
			)
		}
		reportUpgradeStep("Returning to %s with the data from %s.", snapshot.Release.Version, restorePoint)
		back, err := admitPublicUpgradeDataReturn(ctx, workspace, checkpoint, snapshot, mutation)
		if err != nil {
			transaction.Rollback.dataUntouched(record)
			return fmt.Errorf("operation %s retains its recovery checkpoint; the prior data cannot be returned: %w", checkpoint.OperationID, errors.Join(err, rollbackAdmission))
		}
		options.KeepOpenTofuState = true
		options.BeforeRestore = func(ctx context.Context) error {
			dataContext, cancelData := context.WithTimeout(ctx, publicUpgradeDataLimit)
			defer cancelData()
			emitPublicUpgradeTransactionEvent(checkpoint.OperationID, "rollback-data-return", "started")
			reportUpgradeStep("Stopping the applications and restoring the data from before the update.")
			if err := back.run(dataContext); err != nil {
				emitPublicUpgradeTransactionEvent(checkpoint.OperationID, "rollback-data-return", "failed")
				return fmt.Errorf("return the data from before the update: %w", err)
			}
			returned = true
			emitPublicUpgradeTransactionEvent(checkpoint.OperationID, "rollback-data-return", "succeeded")
			return nil
		}
	} else if mutation.Record().Phase != lifecyclemutation.PhaseRollbackStarted {
		if err := (upgradelifecycle.ExecutorStateStore{
			Attestations: newPublicAttestationVerifier(),
		}).VerifyRollbackProviderAvailability(ctx, workspace, checkpoint.ExecutorStateSnapshotID); err != nil {
			return err
		}
		if err := requirePublicUpgradeReplayRoom(mutation); err != nil {
			return err
		}
		if err := mutation.Transition(
			mutation.Record().Phase, lifecyclemutation.PhaseRollbackStarted,
		); err != nil {
			return fmt.Errorf("start durable lifecycle rollback: %w", err)
		}
	}
	recovered, err := recoverPublicUpgradeExecutor(
		ctx,
		workspace,
		checkpoint.ExecutorStateSnapshotID,
		options,
		func(
			recoveryContext context.Context,
			priorBinary string,
			recoveredSnapshot upgradelifecycle.ExecutorStateSnapshot,
		) error {
			if recoveredSnapshot.ID != snapshot.ID ||
				!reflect.DeepEqual(recoveredSnapshot.Release, snapshot.Release) {
				return errors.New("recovered executor snapshot differs from the pre-target authority")
			}
			transaction.Rollback.DataRestored = returned
			if returned {
				if err := startPriorRuntimes(recoveryContext, workspace, snapshot); err != nil {
					return err
				}
			}
			runner := newPublicUpgradeTransactionRunner()
			common := publicUpgradeCommandPrefix(workspace, requestedSpec)
			executableDigest, runErr := hashPublicUpgradeExecutable(priorBinary)
			if runErr != nil {
				return fmt.Errorf("hash recovered prior executable: %w", runErr)
			}
			priorVersion := architectureV2ComponentVersion(snapshot.Release.Version)
			recoveredInventory, runErr := materializeRecoveredUpgradeInventory(workspace, snapshot)
			if runErr != nil {
				return runErr
			}
			defer recoveredInventory.cleanup()
			withInventory := func(args []string) []string {
				if recoveredInventory.path != "" {
					return append(args, "--inventory", recoveredInventory.path)
				}
				return args
			}
			generateNonce, runErr := mutation.BeginJoin(
				lifecyclemutation.PhaseRollbackStarted,
				lifecyclemutation.PhaseRollbackGenerateStarted,
				"generate", priorVersion, executableDigest,
			)
			if runErr != nil {
				return fmt.Errorf("authorize prior release generate: %w", runErr)
			}
			generateArgs := append(
				append(common, lifecycleChildFlags(
					checkpoint.OperationID,
					lifecyclemutation.PhaseRollbackGenerateStarted,
					generateNonce,
				)...),
				"generate",
			)
			// The prior release regenerates from the checkpoint's sealed
			// Inventory, which the checkpoint verified resolves to the
			// captured plan, with the digest of the operations executable that is
			// installed now. A plain generate would re-measure free disk
			// (staged restore data changes it) and never match.
			if recoveredInventory.path != "" {
				generateArgs = withInventory(generateArgs)
			} else if blob, inventoryErr := upgradelifecycle.SnapshotInventoryBlobPath(snapshot); inventoryErr != nil {
				return inventoryErr
			} else if blob != "" {
				generateArgs = append(generateArgs, "--inventory",
					filepath.Join(workspace, filepath.FromSlash(blob)))
			}
			if _, runErr := runPublicUpgradeStep(
				recoveryContext, runner, publicUpgradeCheckLimit, priorBinary, generateArgs, workspace,
			); runErr != nil {
				return fmt.Errorf("prior release generate: %w", runErr)
			}
			if runErr := mutation.Transition(
				lifecyclemutation.PhaseRollbackGenerateStarted,
				lifecyclemutation.PhaseRollbackGenerateDone,
			); runErr != nil {
				return fmt.Errorf("commit prior release generate phase: %w", runErr)
			}
			rawPlan, runErr := runPublicUpgradeStep(
				recoveryContext, runner, publicUpgradeCheckLimit, priorBinary, withInventory(append(common, "plan", "--json")), workspace,
			)
			if runErr != nil {
				return fmt.Errorf("prior release plan: %w", runErr)
			}
			var plan generationartifact.PlanInspection
			if runErr := decodeUpgradeExactJSON(rawPlan, &plan); runErr != nil {
				return fmt.Errorf("decode prior release plan: %w", runErr)
			}
			if runErr := recoveredInventory.validatePlan(workspace, plan, snapshot); runErr != nil {
				return runErr
			}
			applyNonce, runErr := mutation.BeginJoin(
				lifecyclemutation.PhaseRollbackGenerateDone,
				lifecyclemutation.PhaseRollbackApplyStarted,
				"apply", priorVersion, executableDigest,
			)
			if runErr != nil {
				return fmt.Errorf("authorize prior release apply: %w", runErr)
			}
			applyArgs := append(
				append(common, lifecycleChildFlags(
					checkpoint.OperationID,
					lifecyclemutation.PhaseRollbackApplyStarted,
					applyNonce,
				)...),
				"apply", "--auto-approve",
			)
			if _, runErr := runPublicUpgradeStep(
				recoveryContext, runner, publicUpgradeApplyLimit, priorBinary, withInventory(applyArgs), workspace,
			); runErr != nil {
				return fmt.Errorf("prior release apply: %w", runErr)
			}
			if runErr := mutation.Transition(
				lifecyclemutation.PhaseRollbackApplyStarted,
				lifecyclemutation.PhaseRollbackApplyDone,
			); runErr != nil {
				return fmt.Errorf("commit prior release apply phase: %w", runErr)
			}
			verifyNonce, runErr := mutation.BeginJoin(
				lifecyclemutation.PhaseRollbackApplyDone,
				lifecyclemutation.PhaseRollbackVerifyStarted,
				"verify", priorVersion, executableDigest,
			)
			if runErr != nil {
				return fmt.Errorf("authorize prior release verify: %w", runErr)
			}
			verifyArgs := append(
				append(common, lifecycleChildFlags(
					checkpoint.OperationID,
					lifecyclemutation.PhaseRollbackVerifyStarted,
					verifyNonce,
				)...),
				"verify", "--json",
			)
			rawVerify, runErr := runPublicUpgradeStep(
				recoveryContext, runner, publicUpgradeCheckLimit, priorBinary, withInventory(verifyArgs), workspace,
			)
			if runErr != nil {
				return fmt.Errorf("prior release verify: %w", runErr)
			}
			report, runErr := decodeAndValidateVerifyReport(
				rawVerify, plan.Binding.PlanHash, snapshotVerifyReceipt(snapshot),
				snapshot.OwnerRef, snapshot.Lineage.OwnerBindingDigest,
			)
			if runErr != nil {
				return fmt.Errorf("validate prior release verification: %w", runErr)
			}
			transaction.Rollback.PlanHash = report.PlanHash
			transaction.Rollback.ApplyResultHash = report.Apply.ResultHash
			if runErr := mutation.Transition(
				lifecyclemutation.PhaseRollbackVerifyStarted,
				lifecyclemutation.PhaseRollbackVerifyDone,
			); runErr != nil {
				return fmt.Errorf("commit prior release verify phase: %w", runErr)
			}
			return nil
		},
	)
	if err != nil {
		if options.BeforeRestore != nil && mutation.Record().UpgradeDataActivation == nil && !returned {
			transaction.Rollback.dataUntouched(record)
		}
		return err
	}
	if recovered.SnapshotID != checkpoint.ExecutorStateSnapshotID ||
		recovered.KopiaSnapshotAnchor.ID != checkpoint.KopiaAnchorID {
		return errors.New("completed executor recovery differs from the exact rollback checkpoint")
	}
	transaction.Rollback.PriorReleaseVersion = recovered.Release.Version
	if returned {
		transaction.Rollback.ContainersNotRestarted, err = restartHeldContainers(ctx, workspace, checkpoint.OperationID)
		if err != nil {
			return err
		}
	}
	if err := mutation.Transition(
		lifecyclemutation.PhaseRollbackVerifyDone,
		lifecyclemutation.PhaseRollbackSucceeded,
	); err != nil {
		return fmt.Errorf("commit durable rollback completion: %w", err)
	}
	if err := mutation.Complete(lifecyclemutation.StatusRecovered); err != nil {
		return fmt.Errorf("complete recovered lifecycle mutation: %w", err)
	}
	return nil
}
