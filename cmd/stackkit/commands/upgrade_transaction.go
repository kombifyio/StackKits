package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

const (
	publicUpgradeTransactionAPIVersion = "stackkit.upgrade-transaction/v1"
	publicUpgradeEventAPIVersion       = "stackkit.upgrade-event/v1"
	publicUpgradeTransactionRoot       = ".stackkit/upgrades/transactions"

	publicUpgradeRollbackNotRequired = "not-required,dataStaged"
	publicUpgradeRollbackRestored    = "runtime-restored,dataStaged"
	// publicUpgradeRollbackDataRestored reports a return after target Apply: the
	// prior data was copied back and read back before the prior release started.
	publicUpgradeRollbackDataRestored   = "runtime-restored,data-restored"
	publicUpgradeRollbackFailed         = "rollback-failed,dataStaged"
	publicUpgradeRollbackDataRequired   = "data-activation-required,dataStaged"
	publicUpgradeRollbackCommitRequired = "commit-finalization-required"
	// publicUpgradeRollbackReleasedBeforeTarget reports an upgrade that stopped
	// at the prepared phase and was released without replaying the prior
	// release: nothing of the target ran, so nothing was restored or verified.
	publicUpgradeRollbackReleasedBeforeTarget = "released-before-target"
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

type publicUpgradeTransaction struct {
	APIVersion   string                         `json:"apiVersion"`
	OperationID  string                         `json:"operationId"`
	Status       string                         `json:"status"`
	FailedPhase  string                         `json:"failedPhase,omitempty"`
	Target       publicUpgradeExecution         `json:"target"`
	Rollback     publicUpgradeRollback          `json:"rollback"`
	CommittedAt  *time.Time                     `json:"committedAt,omitempty"`
	SuccessProof *publicUpgradeSuccessAuthority `json:"successProof,omitempty"`
}

type publicUpgradeExecution struct {
	ReleaseVersion     string `json:"releaseVersion"`
	PlanHash           string `json:"planHash,omitempty"`
	ManifestHash       string `json:"manifestHash,omitempty"`
	ApplyResultHash    string `json:"applyResultHash,omitempty"`
	EvidenceBundleHash string `json:"evidenceBundleHash,omitempty"`
	OwnerRef           string `json:"ownerRef,omitempty"`
	OwnerBindingHash   string `json:"ownerBindingHash,omitempty"`
	GenerateInvoked    bool   `json:"generateInvoked"`
	PlanVerified       bool   `json:"planVerified"`
	ApplyInvoked       bool   `json:"applyInvoked"`
	VerifyInvoked      bool   `json:"verifyInvoked"`
	Verified           bool   `json:"verified"`
}

type publicUpgradeRollback struct {
	Status     string `json:"status"`
	DataStaged bool   `json:"dataStaged"`
	// DataRestored is true once every volume of the restore point was copied
	// back and read back equal to it.
	DataRestored bool `json:"dataRestored,omitempty"`
	// ContainersNotRestarted names containers outside StackKits that the return
	// stopped, because they use the returned data, and that do not run again.
	ContainersNotRestarted []string `json:"containersNotRestarted,omitempty"`
	// RestorePointAt is when the data a return puts back was saved.
	RestorePointAt string `json:"restorePointAt,omitempty"`
	// begun is true once a return has written its first step.
	begun                 bool
	StagedRestoreResultID string `json:"stagedRestoreResultId,omitempty"`
	RecoverySnapshotID    string `json:"recoverySnapshotId"`
	PriorReleaseVersion   string `json:"priorReleaseVersion,omitempty"`
	PlanHash              string `json:"planHash,omitempty"`
	ApplyResultHash       string `json:"applyResultHash,omitempty"`
	Verified              bool   `json:"verified"`
}

type publicUpgradeSuccessAuthority struct {
	APIVersion         string    `json:"apiVersion"`
	OperationID        string    `json:"operationId"`
	TargetVersion      string    `json:"targetVersion"`
	TargetArchiveHash  string    `json:"targetArchiveHash"`
	PlanHash           string    `json:"planHash"`
	ManifestHash       string    `json:"manifestHash"`
	ApplyResultHash    string    `json:"applyResultHash"`
	EvidenceBundleHash string    `json:"evidenceBundleHash"`
	OwnerRef           string    `json:"ownerRef"`
	OwnerBindingHash   string    `json:"ownerBindingHash"`
	VerifiedAt         time.Time `json:"verifiedAt"`
}

type publicUpgradeEvent struct {
	SchemaVersion string    `json:"schemaVersion"`
	Time          time.Time `json:"time"`
	OperationID   string    `json:"operationId"`
	Phase         string    `json:"phase"`
	Status        string    `json:"status"`
}

type publicUpgradeRawCommandResult struct {
	SchemaVersion string          `json:"schemaVersion"`
	Command       string          `json:"command"`
	Status        string          `json:"status"`
	Data          json.RawMessage `json:"data"`
}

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

func executePublicUpgradeRelease(
	ctx context.Context,
	runner upgradelifecycle.Runner,
	binary, workspace, requestedSpec string,
	inspection upgradelifecycle.Inspection,
	targetReceipt releaseindex.Receipt,
	mutation publicUpgradeLifecycleSession,
	expectedOwnerRef, expectedOwnerBindingHash string,
	inventoryPath string,
	result *publicUpgradeExecution,
	operationID string,
) error {
	if runner == nil || result == nil {
		return errors.New("target execution runner and result are required")
	}
	executableDigest, err := hashPublicUpgradeExecutable(binary)
	if err != nil {
		return &publicUpgradePhaseError{
			phase: "target-executable", cause: err,
		}
	}
	common := publicUpgradeCommandPrefix(workspace, requestedSpec)
	result.GenerateInvoked = true
	emitPublicUpgradeTransactionEvent(operationID, "target-generate", "started")
	reportUpgradeStep("Generating the target release.")
	generateNonce, err := mutation.BeginJoin(
		lifecyclemutation.PhasePrepared,
		lifecyclemutation.PhaseTargetGenerateStarted,
		"generate", architectureV2ComponentVersion(targetReceipt.Version),
		executableDigest,
	)
	if err != nil {
		return &publicUpgradePhaseError{phase: "target-generate-journal", cause: err}
	}
	generateArgs := append(
		append(common, lifecycleChildFlags(
			operationID, lifecyclemutation.PhaseTargetGenerateStarted, generateNonce,
		)...),
		"generate",
	)
	if inventoryPath != "" {
		generateArgs = append(generateArgs, "--inventory", inventoryPath)
	}
	if _, err := runPublicUpgradeStep(ctx, runner, publicUpgradeCheckLimit, binary, generateArgs, workspace); err != nil {
		emitPublicUpgradeTransactionEvent(operationID, "target-generate", "failed")
		return &publicUpgradePhaseError{phase: "target-generate", cause: err}
	}
	if err := mutation.Transition(
		lifecyclemutation.PhaseTargetGenerateStarted,
		lifecyclemutation.PhaseTargetGenerateSucceeded,
	); err != nil {
		return &publicUpgradePhaseError{phase: "target-generate-journal", cause: err}
	}
	emitPublicUpgradeTransactionEvent(operationID, "target-generate", "succeeded")

	reportUpgradeStep("Checking the target plan.")
	planArgs := append(common, "plan", "--json")
	if inventoryPath != "" {
		planArgs = append(planArgs, "--inventory", inventoryPath)
	}
	rawPlan, err := runPublicUpgradeStep(ctx, runner, publicUpgradeCheckLimit, binary, planArgs, workspace)
	if err != nil {
		return &publicUpgradePhaseError{phase: "target-plan", cause: err}
	}
	var plan generationartifact.PlanInspection
	if err := decodeUpgradeExactJSON(rawPlan, &plan); err != nil {
		return &publicUpgradePhaseError{phase: "target-plan", cause: fmt.Errorf("decode exact target plan: %w", err)}
	}
	if err := validateExecutedUpgradePlan(plan, inspection); err != nil {
		return &publicUpgradePhaseError{phase: "target-plan", cause: err}
	}
	result.PlanHash = plan.Binding.PlanHash
	result.ManifestHash = plan.Manifest.Hash
	result.PlanVerified = true
	emitPublicUpgradeTransactionEvent(operationID, "target-plan", "succeeded")

	result.ApplyInvoked = true
	emitPublicUpgradeTransactionEvent(operationID, "target-apply", "started")
	reportUpgradeStep("Applying the target release. Applications restart one after another.")
	applyNonce, err := mutation.BeginJoin(
		lifecyclemutation.PhaseTargetGenerateSucceeded,
		lifecyclemutation.PhaseTargetApplyStarted,
		"apply", architectureV2ComponentVersion(targetReceipt.Version),
		executableDigest,
	)
	if err != nil {
		return &publicUpgradePhaseError{phase: "target-apply-journal", cause: err}
	}
	applyArgs := append(
		append(common, lifecycleChildFlags(
			operationID, lifecyclemutation.PhaseTargetApplyStarted, applyNonce,
		)...),
		"apply", "--auto-approve",
	)
	if inventoryPath != "" {
		applyArgs = append(applyArgs, "--inventory", inventoryPath)
	}
	if _, err := runPublicUpgradeStep(ctx, runner, publicUpgradeApplyLimit, binary, applyArgs, workspace); err != nil {
		emitPublicUpgradeTransactionEvent(operationID, "target-apply", "failed")
		return &publicUpgradePhaseError{phase: "target-apply", cause: err}
	}
	if err := mutation.Transition(
		lifecyclemutation.PhaseTargetApplyStarted,
		lifecyclemutation.PhaseTargetApplySucceeded,
	); err != nil {
		return &publicUpgradePhaseError{phase: "target-apply-journal", cause: err}
	}
	emitPublicUpgradeTransactionEvent(operationID, "target-apply", "succeeded")

	result.VerifyInvoked = true
	emitPublicUpgradeTransactionEvent(operationID, "target-verify", "started")
	reportUpgradeStep("Checking the upgraded release.")
	verifyNonce, err := mutation.BeginJoin(
		lifecyclemutation.PhaseTargetApplySucceeded,
		lifecyclemutation.PhaseTargetVerifyStarted,
		"verify", architectureV2ComponentVersion(targetReceipt.Version),
		executableDigest,
	)
	if err != nil {
		return &publicUpgradePhaseError{phase: "target-verify-journal", cause: err}
	}
	verifyArgs := append(
		append(common, lifecycleChildFlags(
			operationID, lifecyclemutation.PhaseTargetVerifyStarted, verifyNonce,
		)...),
		"verify", "--json",
	)
	if inventoryPath != "" {
		verifyArgs = append(verifyArgs, "--inventory", inventoryPath)
	}
	rawVerify, err := runPublicUpgradeStep(ctx, runner, publicUpgradeCheckLimit, binary, verifyArgs, workspace)
	if err != nil {
		emitPublicUpgradeTransactionEvent(operationID, "target-verify", "failed")
		return &publicUpgradePhaseError{phase: "target-verify", cause: err}
	}
	report, err := decodeAndValidateUpgradeVerify(
		rawVerify, plan.Binding.PlanHash, targetReceipt,
		expectedOwnerRef, expectedOwnerBindingHash,
	)
	if err != nil {
		emitPublicUpgradeTransactionEvent(operationID, "target-verify", "failed")
		return &publicUpgradePhaseError{phase: "target-verify", cause: err}
	}
	result.ApplyResultHash = report.Apply.ResultHash
	result.EvidenceBundleHash = report.Apply.EvidenceBundleHash
	result.OwnerRef = report.Owner.OwnerRef
	result.OwnerBindingHash = report.Owner.OwnerBindingDigest
	result.Verified = true
	if err := mutation.Transition(
		lifecyclemutation.PhaseTargetVerifyStarted,
		lifecyclemutation.PhaseTargetVerifySucceeded,
	); err != nil {
		return &publicUpgradePhaseError{phase: "target-verify-journal", cause: err}
	}
	emitPublicUpgradeTransactionEvent(operationID, "target-verify", "succeeded")
	return nil
}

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

func stagePublicUpgradeData(
	ctx context.Context,
	workspace, requestedSpec string,
	checkpoint publicUpgradeCheckpoint,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
) (backuplifecycle.RestoreResult, error) {
	authority, err := inspectPublicUpgradeSnapshotAuthority(
		ctx, workspace, requestedSpec, snapshot,
	)
	if err != nil {
		return backuplifecycle.RestoreResult{}, err
	}
	if err := validatePublicUpgradeCurrentAuthority(authority, snapshot); err != nil {
		return backuplifecycle.RestoreResult{}, err
	}
	if snapshot.KopiaSnapshotAnchor.ID != checkpoint.KopiaAnchorID {
		return backuplifecycle.RestoreResult{}, errors.New(
			"current Kopia anchor differs from the upgrade checkpoint",
		)
	}
	raw, err := continueNativeV2BackupProduction(
		ctx,
		nativeV2BackupRestore,
		authority,
		nativeV2BackupRequest{
			OperationID:      "restore-" + checkpoint.OperationID,
			SnapshotAnchorID: checkpoint.KopiaAnchorID,
			OwnerApproved:    true,
		},
	)
	if err != nil {
		return backuplifecycle.RestoreResult{}, err
	}
	result, ok := raw.(backuplifecycle.RestoreResult)
	if !ok ||
		result.SnapshotAnchorID != checkpoint.KopiaAnchorID ||
		result.RecoveryAnchor.Mode != "verified-staging-only" ||
		!result.Receipt.RepositoryContentVerified ||
		!result.Verification.ServicesVerified {
		return backuplifecycle.RestoreResult{}, errors.New(
			"rollback data staging did not return the exact verified staging-only result",
		)
	}
	return result, nil
}

func revalidatePublicUpgradeAuthority(
	ctx context.Context,
	workspace, requestedSpec string,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
) error {
	authority, err := inspectPublicUpgradeSnapshotAuthority(
		ctx, workspace, requestedSpec, snapshot,
	)
	if err != nil {
		return err
	}
	return validatePublicUpgradeCurrentAuthority(authority, snapshot)
}

func validatePublicUpgradeCurrentAuthority(
	authority nativeV2BackupAuthority,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
) error {
	if authority.Lineage != snapshot.Lineage ||
		authority.OwnerRef != snapshot.OwnerRef {
		return errors.New(
			"current backup authority differs from the verified rollback checkpoint",
		)
	}
	return nil
}

func withVerifiedPublicUpgradeExecutable(
	ctx context.Context,
	receipt releaseindex.Receipt,
	invoke func(string) error,
) error {
	if invoke == nil {
		return errors.New("verified target executable callback is required")
	}
	return (releaseindex.Installer{
		Attestations: newPublicAttestationVerifier(),
	}).InspectInstalled(ctx, receipt.InstallDir, func(proof releaseindex.VerifiedInstallation) error {
		var verifiedReceipt releaseindex.Receipt
		if err := proof.Inspect(func(
			current releaseindex.Receipt,
			_ releaseindex.Asset,
			_ io.Reader,
		) error {
			verifiedReceipt = current
			return nil
		}); err != nil {
			return err
		}
		if !reflect.DeepEqual(verifiedReceipt, receipt) {
			return errors.New("verified installed target receipt changed before execution")
		}
		tempRoot, err := os.MkdirTemp("", "stackkit-upgrade-target-")
		if err != nil {
			return fmt.Errorf("create private target executable directory: %w", err)
		}
		defer os.RemoveAll(tempRoot)
		// The target Apply stages the v2 Core's stackkit-server from beside
		// its own executable, and every OpenTofu step of the release runs
		// the tofu beside it, so the same verified release supplies all
		// three. Its provider mirror is the installation's when that
		// carries the release's own manifest, else the release's kept
		// verified mirror; ExecRunner rebinds the roots to it.
		executable, server, err := upgradelifecycle.ReleaseExecutablesWithOpenTofu(proof, tempRoot)
		if err != nil {
			return err
		}
		binary := filepath.Join(tempRoot, executorRecoveryBinaryPath(receipt.Platform))
		if err := os.WriteFile(binary, executable, 0o700); err != nil { // #nosec G306 -- These digest-verified release binaries require owner execute permission and grant no group/world access.
			return fmt.Errorf("materialize exact verified target executable: %w", err)
		}
		if runtime.GOOS != "windows" {
			if err := os.Chmod(binary, 0o700); err != nil { // #nosec G302 -- Mode 0700 gives access only to the owner; directories and verified binaries require execute permission.
				return fmt.Errorf("make exact verified target executable private: %w", err)
			}
		}
		if err := requireUpgradeTargetBinary(binary); err != nil {
			return err
		}
		if len(server) > 0 {
			serverName := "stackkit-server"
			if receipt.Platform.OS == "windows" {
				serverName += ".exe"
			}
			if err := os.WriteFile(filepath.Join(tempRoot, serverName), server, 0o700); err != nil { // #nosec G306 -- These digest-verified release binaries require owner execute permission and grant no group/world access.
				return fmt.Errorf("materialize the verified target stackkit-server: %w", err)
			}
		}
		return invoke(binary)
	})
}

func verifyInstalledPublicUpgradeReceipt(
	ctx context.Context,
	receipt releaseindex.Receipt,
) error {
	return (releaseindex.Installer{
		Attestations: newPublicAttestationVerifier(),
	}).InspectInstalled(ctx, receipt.InstallDir, func(proof releaseindex.VerifiedInstallation) error {
		return proof.Inspect(func(
			current releaseindex.Receipt,
			_ releaseindex.Asset,
			_ io.Reader,
		) error {
			if !reflect.DeepEqual(current, receipt) {
				return errors.New(
					"verified installed target receipt changed after execution",
				)
			}
			return nil
		})
	})
}

func validateExecutedUpgradePlan(
	plan generationartifact.PlanInspection,
	shadow upgradelifecycle.Inspection,
) error {
	if err := validateUpgradePlanInspection(plan, "executed target"); err != nil {
		return err
	}
	if plan.Binding.PlanHash != shadow.Plan.TargetPlanHash ||
		plan.Manifest.Hash != shadow.Plan.TargetManifestHash {
		return errors.New(
			"executed target plan or manifest differs from the exact verified shadow inspection",
		)
	}
	return nil
}

func validateUpgradePlanInspection(
	inspection generationartifact.PlanInspection,
	label string,
) error {
	if inspection.APIVersion != generationartifact.PlanInspectionAPIVersion ||
		inspection.Kind != generationartifact.PlanInspectionKind ||
		inspection.VerifiedPhase != generationartifact.ExecutionPhaseGeneration ||
		inspection.ExecutorInvoked ||
		inspection.InfrastructureDiff != generationartifact.InfrastructureDiffNotAvailable ||
		inspection.Renderer != inspection.Binding.Renderer ||
		inspection.Manifest.Hash == "" ||
		inspection.Readiness.Generation.Status != "ready" ||
		len(inspection.Readiness.Generation.Blockers) != 0 ||
		inspection.Readiness.Apply.Status != "ready" ||
		len(inspection.Readiness.Apply.Blockers) != 0 {
		return fmt.Errorf("%s plan inspection is invalid or not generation/apply ready", label)
	}
	manifest := generationartifact.ArtifactManifest{
		APIVersion: generationartifact.ArtifactManifestAPIVersion,
		Kind:       generationartifact.ArtifactManifestKind,
		Binding:    inspection.Binding,
		Artifacts:  inspection.Manifest.Artifacts,
	}
	hash, err := manifest.Hash()
	if err != nil || hash != inspection.Manifest.Hash {
		return fmt.Errorf("%s plan inspection has an invalid manifest projection", label)
	}
	return nil
}

func validateRecoveredUpgradePlan(
	plan generationartifact.PlanInspection,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
) error {
	if err := validateUpgradePlanInspection(plan, "recovered prior target"); err != nil {
		return err
	}
	if plan.Binding.PlanHash != snapshot.Lineage.Binding.PlanHash ||
		plan.Manifest.Hash != snapshot.Lineage.ManifestHash {
		return errors.New(
			"recovered prior plan or manifest differs from the captured current-state authority",
		)
	}
	return nil
}

func decodeAndValidateUpgradeVerify(
	raw []byte,
	planHash string,
	receipt releaseindex.Receipt,
	expectedOwnerRef, expectedOwnerBindingHash string,
) (architectureV2VerifyReport, error) {
	return decodeAndValidateVerifyReport(raw, planHash, &receipt, expectedOwnerRef, expectedOwnerBindingHash)
}

// decodeAndValidateVerifyReport validates a joined target verify. A nil
// receipt is a running-executable target: no release cache receipt exists,
// and the lifecycle join already bound the verifying executable's digest.
func decodeAndValidateVerifyReport(
	raw []byte,
	planHash string,
	receipt *releaseindex.Receipt,
	expectedOwnerRef, expectedOwnerBindingHash string,
) (architectureV2VerifyReport, error) {
	var envelope publicUpgradeRawCommandResult
	if err := decodeUpgradeExactJSON(raw, &envelope); err != nil {
		return architectureV2VerifyReport{}, fmt.Errorf("decode command result: %w", err)
	}
	if envelope.SchemaVersion != commandResultSchemaVersion ||
		envelope.Status != "success" ||
		envelope.Command != "stackkit verify" {
		return architectureV2VerifyReport{}, errors.New(
			"target verify did not return a successful stackkit.command-result/v1",
		)
	}
	var report architectureV2VerifyReport
	if err := decodeUpgradeExactJSON(envelope.Data, &report); err != nil {
		return architectureV2VerifyReport{}, fmt.Errorf("decode verify authority: %w", err)
	}
	if report.SchemaVersion != "stackkit.verify-result/v1" ||
		report.Offline ||
		report.PlanHash != planHash ||
		!nativeV2BackupDigestPattern.MatchString(report.Apply.ResultHash) ||
		!nativeV2BackupDigestPattern.MatchString(report.Apply.EvidenceBundleHash) ||
		report.Apply.AppliedAt.IsZero() ||
		report.Apply.RuntimeCount == 0 ||
		report.Apply.HealthCount == 0 ||
		strings.TrimSpace(report.Owner.OwnerRef) == "" ||
		report.Owner.OwnerRef != expectedOwnerRef ||
		strings.TrimSpace(report.Owner.PocketIDSubject) == "" ||
		!nativeV2BackupDigestPattern.MatchString(report.Owner.OwnerBindingDigest) ||
		report.Owner.OwnerBindingDigest != expectedOwnerBindingHash ||
		report.Runtime == nil ||
		report.Runtime.Status != "ready" ||
		report.Runtime.ServiceCount == 0 ||
		report.Runtime.ProbeCount == 0 {
		return architectureV2VerifyReport{}, errors.New(
			"target verify result does not prove the exact live Plan, Apply, Owner, and runtime closure",
		)
	}
	if receipt == nil {
		return report, nil
	}
	releaseMatched := false
	for _, candidate := range report.Releases {
		if candidate.Kit == receipt.Kit &&
			candidate.Version == receipt.Version &&
			candidate.Channel == receipt.Channel &&
			candidate.Platform == receipt.Platform &&
			candidate.ArchiveSHA256 == receipt.ArchiveSHA256 {
			releaseMatched = true
		}
	}
	if !releaseMatched {
		return architectureV2VerifyReport{}, errors.New(
			"target verify result does not include the exact applied release receipt",
		)
	}
	return report, nil
}

func decodeUpgradeExactJSON(data []byte, target any) error {
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return err
	}
	return nil
}

func requireUpgradeTargetBinary(binary string) error {
	info, err := os.Lstat(binary)
	if err != nil {
		return fmt.Errorf("exact target binary is missing: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("exact target binary must be a regular non-symlink file")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return errors.New("exact target binary is not executable")
	}
	return nil
}

func validatePublicUpgradeTargetReceipt(
	receipt releaseindex.Receipt,
	inspection upgradelifecycle.Inspection,
) error {
	if receipt.SchemaVersion != releaseindex.ReceiptSchemaVersion ||
		receipt.Kit != inspection.Target.Kit ||
		receipt.Version != inspection.Target.Version ||
		receipt.Channel != inspection.Target.Channel ||
		receipt.Platform != inspection.Target.Platform ||
		receipt.ArchiveSHA256 != inspection.Target.ArchiveSHA256 ||
		strings.TrimSpace(receipt.InstallDir) == "" {
		return errors.New(
			"installed target receipt differs from the exact verified upgrade inspection",
		)
	}
	return nil
}

func publicUpgradeCommandPrefix(workspace, requestedSpec string) []string {
	if strings.TrimSpace(requestedSpec) == "" {
		requestedSpec = "stack-spec.yaml"
	}
	return []string{
		"--chdir", workspace,
		"--spec", requestedSpec,
		"--no-log",
	}
}

func withUpgradeTransactionLock(
	workspace string,
	execute func(*confinedfs.Transaction) error,
) (returnErr error) {
	if execute == nil {
		return errors.New("upgrade transaction callback is required")
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	if err := transaction.MkdirAll(publicUpgradeTransactionRoot, 0o700); err != nil {
		return err
	}
	lock, err := transaction.TryAcquireOutputLock(publicUpgradeTransactionRoot)
	if err != nil {
		return fmt.Errorf("acquire exclusive standard upgrade transaction lock: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, lock.Release()) }()
	return execute(transaction)
}

func commitPublicUpgradeSuccess(
	transaction *confinedfs.Transaction,
	proof publicUpgradeSuccessAuthority,
) error {
	if transaction == nil || !validPublicUpgradeSuccessProof(proof) {
		return errors.New("verified upgrade success authority is incomplete")
	}
	canonical, err := resolvedplan.CanonicalJSON(proof)
	if err != nil {
		return err
	}
	return transaction.WriteFileExclusive(
		publicUpgradeTransactionRoot+"/"+proof.OperationID+".json",
		canonical,
		0o600,
	)
}

func newPublicUpgradeSuccessProof(
	operationID string, receipt releaseindex.Receipt, target publicUpgradeExecution, verifiedAt time.Time,
) publicUpgradeSuccessAuthority {
	return publicUpgradeSuccessAuthority{
		APIVersion:         publicUpgradeTransactionAPIVersion,
		OperationID:        operationID,
		TargetVersion:      receipt.Version,
		TargetArchiveHash:  "sha256:" + receipt.ArchiveSHA256,
		PlanHash:           target.PlanHash,
		ManifestHash:       target.ManifestHash,
		ApplyResultHash:    target.ApplyResultHash,
		EvidenceBundleHash: target.EvidenceBundleHash,
		OwnerRef:           target.OwnerRef,
		OwnerBindingHash:   target.OwnerBindingHash,
		VerifiedAt:         verifiedAt,
	}
}

func persistPublicUpgradeApplicationLifecycleResult(
	workspace string,
	result publicUpgradeTransaction,
) (string, string, error) {
	canonical, err := resolvedplan.CanonicalJSON(result)
	if err != nil {
		return "", "", fmt.Errorf("canonicalize upgrade lifecycle result: %w", err)
	}
	digest := architectureV2ApplicationLifecycleDigest(canonical)
	path := filepath.ToSlash(filepath.Join(
		".stackkit", "upgrades", "results",
		strings.TrimPrefix(digest, "sha256:")+".json",
	))
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return "", "", fmt.Errorf("open upgrade lifecycle result workspace: %w", err)
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return "", "", fmt.Errorf("begin upgrade lifecycle result transaction: %w", err)
	}
	defer func() { _ = transaction.Close() }()
	if err := transaction.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", "", fmt.Errorf("create upgrade lifecycle result directory: %w", err)
	}
	if err := transaction.WriteFileExclusive(path, canonical, 0o600); err != nil {
		existing, info, readErr := transaction.ReadStable(path)
		if readErr != nil || !info.Mode().IsRegular() || !bytes.Equal(existing, canonical) {
			return "", "", fmt.Errorf("persist content-addressed upgrade lifecycle result: %w", err)
		}
	}
	absoluteRoot := filepath.Join(root.Name(), ".stackkit", "upgrades")
	if err := backupcustody.ProtectPrivatePath(absoluteRoot, true); err != nil {
		return "", "", fmt.Errorf("protect upgrade lifecycle evidence root: %w", err)
	}
	if err := backupcustody.ProtectPrivatePath(
		filepath.Join(root.Name(), filepath.FromSlash(path)), false,
	); err != nil {
		return "", "", fmt.Errorf("protect upgrade lifecycle result: %w", err)
	}
	return path, digest, nil
}

func validPublicUpgradeSuccessProof(proof publicUpgradeSuccessAuthority) bool {
	return publicUpgradeOperationIDPattern.MatchString(proof.OperationID) &&
		nativeV2BackupDigestPattern.MatchString(proof.TargetArchiveHash) &&
		nativeV2BackupDigestPattern.MatchString(proof.PlanHash) &&
		nativeV2BackupDigestPattern.MatchString(proof.ManifestHash) &&
		nativeV2BackupDigestPattern.MatchString(proof.ApplyResultHash) &&
		nativeV2BackupDigestPattern.MatchString(proof.EvidenceBundleHash) &&
		nativeV2BackupDigestPattern.MatchString(proof.OwnerBindingHash) &&
		strings.TrimSpace(proof.OwnerRef) != "" &&
		!proof.VerifiedAt.IsZero()
}

func removePublicUpgradeSuccess(
	transaction *confinedfs.Transaction,
	operationID string,
) error {
	if transaction == nil ||
		!publicUpgradeOperationIDPattern.MatchString(operationID) {
		return errors.New("remove upgrade success authority requires exact operation")
	}
	path := publicUpgradeTransactionRoot + "/" + operationID + ".json"
	exists, info, err := transaction.Exists(path)
	if err != nil || !exists {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("upgrade success authority is not a regular file")
	}
	raw, _, err := transaction.ReadStable(path)
	if err != nil {
		return err
	}
	var proof publicUpgradeSuccessAuthority
	if err := decodeUpgradeExactJSON(raw, &proof); err != nil {
		return fmt.Errorf("decode upgrade success authority before rollback: %w", err)
	}
	canonical, err := resolvedplan.CanonicalJSON(proof)
	if proof.OperationID != operationID ||
		!validPublicUpgradeSuccessProof(proof) ||
		err != nil || !bytes.Equal(raw, canonical) {
		return errors.New(
			"upgrade success authority differs from rollback operation",
		)
	}
	if err := transaction.RemoveTree(path); err != nil {
		return err
	}
	exists, _, err = transaction.Exists(path)
	if err != nil {
		return err
	}
	if exists {
		return errors.New("upgrade success authority remained after rollback cleanup")
	}
	return nil
}

func emitPublicUpgradeTransactionEvent(operationID, phase, status string) {
	target := strings.TrimSpace(progressJSONL)
	if target == "" {
		return
	}
	event := publicUpgradeEvent{
		SchemaVersion: publicUpgradeEventAPIVersion,
		Time:          time.Now().UTC(),
		OperationID:   operationID,
		Phase:         phase,
		Status:        status,
	}
	data, err := json.Marshal(event)
	if err != nil {
		return
	}
	data = append(data, '\n')
	if target == "-" {
		_, _ = os.Stdout.Write(data)
		return
	}
	file, err := os.OpenFile(
		filepath.Clean(target),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND,
		0o600,
	)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	_, _ = file.Write(data)
}

func publicUpgradeFailurePhase(current string) string {
	if current != "" {
		return current
	}
	return "target"
}

type publicUpgradePhaseError struct {
	phase string
	cause error
}

func (err *publicUpgradePhaseError) Error() string {
	return fmt.Sprintf("%s failed: %v", err.phase, err.cause)
}

func (err *publicUpgradePhaseError) Unwrap() error {
	return err.cause
}

// dataUntouched records a return that ended before it changed anything of the
// home, so the target can still be finished. A return that already started to
// copy keeps its failed status: only the return itself can be finished then.
func (rollback *publicUpgradeRollback) dataUntouched(record lifecyclemutation.Record) {
	if record.UpgradeDataActivation == nil {
		rollback.Status = publicUpgradeRollbackDataRequired
	}
}

// returned records a verified return to the prior release.
func (rollback *publicUpgradeRollback) returned() {
	rollback.Status = publicUpgradeRollbackRestored
	if rollback.DataRestored {
		rollback.Status = publicUpgradeRollbackDataRestored
	}
	rollback.Verified = true
}

type publicUpgradeRolledBackError struct {
	phase   string
	cause   error
	data    bool
	stopped []string
}

func (err *publicUpgradeRolledBackError) Error() string {
	outcome := "prior runtime was restored and verified while data remains staged"
	if err.data {
		outcome = "the previous release runs again and the data saved before the update was put back and checked"
	}
	if len(err.stopped) != 0 {
		outcome += "; " + notRestartedText(err.stopped)
	}
	return fmt.Sprintf("upgrade failed during %s; %s: %v", err.phase, outcome, err.cause)
}

func (err *publicUpgradeRolledBackError) Unwrap() error {
	return err.cause
}

// writePrivateInventoryDocument writes an Inventory document to a private
// temporary file for a child command's --inventory.
func writePrivateInventoryDocument(document []byte) (path string, cleanup func(), err error) {
	directory, err := os.MkdirTemp("", "stackkit-upgrade-inventory-*")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { _ = os.RemoveAll(directory) }
	path = filepath.Join(directory, "inventory.json")
	if err := os.WriteFile(path, document, 0o600); err != nil { // #nosec G703 -- path is inventory.json inside the private directory os.MkdirTemp created a few lines above
		cleanup()
		return "", nil, err
	}
	return path, cleanup, nil
}
