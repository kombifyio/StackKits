package commands

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localbackupschedule"
	"github.com/spf13/cobra"
)

// errBackupAuthorityChanged says that the server was changed between the first
// look of a backup and its lock.
var errBackupAuthorityChanged = errors.New("native v2 backup authority changed while acquiring the output lock")

func runNativeV2BackupRequest(
	cmd *cobra.Command,
	operation nativeV2BackupOperation,
	request nativeV2BackupRequest,
) error {
	if cmd == nil {
		return errors.New("native v2 backup command is required")
	}
	if operation == nativeV2BackupConfigure && cmd.Flags().Lookup("repo") != nil {
		return errors.New("native v2 backup repository paths are CUE-owned; --repo is not accepted")
	}
	if request.Scheduled && (operation != nativeV2BackupRun || request.OperationID != "" || request.SnapshotAnchorID != "") {
		return errors.New("scheduled backup must use the ordinary run operation with a schedule-owned operation ID")
	}
	if !request.Scheduled {
		operationID, err := normalizeNativeV2BackupOperationID(operation, request.OperationID)
		if err != nil {
			return err
		}
		request.OperationID = operationID
	}
	if operation == nativeV2BackupRestore || operation == nativeV2BackupAbandon {
		if !request.OwnerApproved {
			if operation == nativeV2BackupAbandon {
				return errors.New("native v2 restore abandonment requires --owner-approve")
			}
			return errors.New("native v2 restore requires --owner-approve")
		}
		if operation == nativeV2BackupRestore && !nativeV2BackupDigestPattern.MatchString(request.SnapshotAnchorID) {
			return errors.New("native v2 restore requires a sha256 snapshot-anchor ID")
		}
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	// configure, status, run, staged restore and its abandonment are the
	// backup commands a Modern Home runs (brief B1a).
	ctx = admitModernHomeBackup(ctx)
	changeReturn := backupChangeReturnFrom(ctx)
	workspace := getWorkDir()
	inspect := func(ctx context.Context) (nativeV2BackupAuthority, *retainedBackupWarning, error) {
		current, err := inspectHomeBackupAuthorityForRequest(ctx, workspace, specFile)
		return current, current.warning(), err
	}
	initial, initialWarning, err := inspect(ctx)
	if err != nil {
		if operation == nativeV2BackupStatus && errors.Is(err, errBackupSourceAbsent) {
			// On the read only: this server has no backup to check.
			err = &backupSourceUnavailableError{cause: err}
		} else if operation == nativeV2BackupStatus && backupStatusBeforeFirstApply(workspace, specFile, err) {
			err = &backupStackNotAppliedError{cause: err}
		}
		return fmt.Errorf("backup %s authority: %w", operation, err)
	}
	if operation == nativeV2BackupRun && len(initial.Policy.SourceProjection().ManagedVolumeNames) == 0 {
		// The joined Cloud server of a Modern Homelab owns only the volumes of
		// the applications placed on it. Without one its Kopia has no source,
		// so a snapshot could only fail while it holds the lock every change
		// of this server needs.
		if !request.Scheduled {
			return errBackupNothingToProtect
		}
		return emitNativeV2BackupResult(cmd, operation, nativeBackupScheduleNoop{
			APIVersion: "stackkit.local-backup-scheduled-dispatch/v1", State: nativeBackupNothingToProtect, ChangeReturn: changeReturn,
		})
	}
	var (
		result  any
		offsite *offsiteCopyOutcome
		// entered marks that every writer lock was held: from then on a busy
		// error is no longer safe to retry.
		entered bool
	)
	execute := func(ctx context.Context) error {
		var locked nativeV2BackupAuthority
		observe := func(_ *confinedfs.Transaction, _ *confinedfs.OutputLock) (observeErr error) {
			current, warning, inspectErr := inspect(ctx)
			if inspectErr != nil {
				return fmt.Errorf("backup %s locked authority: %w", operation, inspectErr)
			}
			if !sameNativeV2BackupAuthority(initial, current) || !reflect.DeepEqual(initialWarning, warning) {
				return errBackupAuthorityChanged
			}
			entered, locked = true, current
			var interruptedCopy error
			if operation == nativeV2BackupRun {
				// Before the local snapshot: it only quiesces writers that are
				// running, so ones a killed off-site copy left stopped must
				// start first.
				if interruptedCopy = resumeOffsiteWindow(current); interruptedCopy != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "applications stopped by an earlier off-site copy could not be resumed: %v\n", interruptedCopy)
				}
				defer func() {
					// Only the on-demand run copies off site: a plan pays for the
					// copy and Homelab gates its dispatch, while the node's own
					// timer (--scheduled) stays a local-only baseline.
					if _, anchored := result.(backuplifecycle.SnapshotAnchor); anchored && !request.Scheduled && observeErr == nil {
						offsite = copyBackupOffsite(ctx, locked, request.OperationID, interruptedCopy)
					}
				}()
			}
			if operation == nativeV2BackupRun {
				// A killed restore drill leaves its copy, and its open restore
				// would refuse this and every later snapshot.
				if drillErr := settleOpenRestoreDrills(ctx, current); drillErr != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "an interrupted restore drill could not be cleaned up: %v\n", drillErr)
				}
			}
			var scheduleAuthorization localbackupschedule.Authorization
			if request.Scheduled {
				var alreadyHandled bool
				scheduleAuthorization, alreadyHandled, inspectErr = authorizeScheduledNativeBackup(ctx, current)
				if inspectErr != nil {
					return inspectErr
				}
				if alreadyHandled {
					if resumeErr := resumeInterruptedSnapshots(current, ""); resumeErr != nil {
						return fmt.Errorf("resume the applications of an interrupted backup: %w", resumeErr)
					}
					result = nativeBackupScheduleNoop{APIVersion: "stackkit.local-backup-scheduled-dispatch/v1", State: "no-snapshot-due", LastExecution: scheduleAuthorization.Execution, ChangeReturn: changeReturn}
					return nil
				}
				if scheduleAuthorization.Execution == nil || scheduleAuthorization.Execution.OperationID == "" {
					return errors.New("scheduled backup has no admitted pending operation")
				}
				request.OperationID = scheduleAuthorization.Execution.OperationID
				ctx, inspectErr = lifecyclemutation.BindAppGroupScheduledSnapshotContext(ctx, workspace, request.OperationID)
				if inspectErr != nil {
					return inspectErr
				}
			}
			if operation == nativeV2BackupRun {
				if resumeErr := resumeInterruptedSnapshots(current, request.OperationID); resumeErr != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "applications stopped by an earlier interrupted backup could not be resumed: %v\n", resumeErr)
				}
			}
			var (
				lifecycleRuns  []architectureV2ApplicationLifecycleRun
				lifecycleStage string
				lifecycleRef   string
			)
			switch operation {
			case nativeV2BackupRun:
				lifecycleStage, lifecycleRef = "backup", "stackkit.backup"
			}
			startedAt := time.Now().UTC()
			if lifecycleStage != "" && len(current.Plan.Canonical()) != 0 {
				// Only the applications of this node: on a Modern Home an
				// application of the Cloud server is not in this snapshot.
				var include func(string) bool
				if onNode := nativeV2BackupWorkloadsOnNode(current.Plan, current.Policy.Target.SiteRef, current.Policy.Target.NodeRef); onNode != nil {
					include = func(workloadRef string) bool { return onNode[workloadRef] }
				}
				lifecycleRuns, inspectErr = beginArchitectureV2ApplicationLifecyclesMatching(
					workspace, current.Plan, lifecycleStage, lifecycleRef, "", "", include, startedAt, false,
				)
				if inspectErr != nil {
					return inspectErr
				}
			}
			result, inspectErr = continueNativeV2Backup(ctx, operation, current, request)
			if inspectErr == nil && warning != nil && operation == nativeV2BackupStatus {
				status, ok := result.(backuplifecycle.RepositoryStatus)
				if !ok {
					return errors.New("historical backup observation returned no repository status")
				}
				result = retainedBackupStatus{
					RepositoryStatus: status, AppliedPlanHash: current.Lineage.Binding.PlanHash, Warning: *warning,
				}
			}
			if inspectErr == nil && request.Scheduled {
				inspectErr = completeScheduledNativeBackup(current, scheduleAuthorization, result)
			}
			if inspectErr != nil {
				return failArchitectureV2ApplicationLifecycles(
					workspace, lifecycleRuns,
					"native backup lifecycle failed before owner evidence was completed",
					time.Now().UTC(), inspectErr,
				)
			}
			if len(lifecycleRuns) == 0 {
				return nil
			}
			evidence, recoveryRef, evidenceErr := nativeV2BackupApplicationLifecycleEvidence(
				operation, request, result,
			)
			if evidenceErr != nil {
				return requireArchitectureV2ApplicationLifecycleRecovery(
					workspace, lifecycleRuns,
					"native backup lifecycle completed but its owner evidence could not be bound",
					recoveryRef, time.Now().UTC(), evidenceErr,
				)
			}
			return succeedArchitectureV2ApplicationLifecycles(
				workspace, lifecycleRuns, evidence, time.Now().UTC(),
			)
		}
		if operation == nativeV2BackupStatus {
			// Status only reads the repository and authenticated receipts. It must
			// never own the output transaction: periodic observations (Guard) run
			// beside owner-triggered backups and applies and must not make them
			// fail with a busy output.
			return withArchitectureV2ReadOnlyOutput(workspace, initial.OutputRoot, func() error { return observe(nil, nil) })
		}
		return withArchitectureV2OutputLock(workspace, initial.OutputRoot, observe)
	}
	switch operation {
	case nativeV2BackupStatus:
		err = execute(ctx)
	case nativeV2BackupRun:
		join, joinErr := currentLifecycleMutationJoin("backup " + string(operation))
		if joinErr != nil {
			return joinErr
		}
		// The node's timer and a managed dispatch share the nightly slot, so a
		// run waits its turn instead of failing until the next slot.
		wait := backupRunLockWait
		if request.Scheduled {
			wait = backupScheduledLockWait
		}
		err = retryWhileNodeBusy(ctx, wait, backupRunLockPoll, func() (bool, error) {
			runErr := lifecyclemutation.WithLocalBackupMutationContext(ctx, workspace, join, request.OperationID, execute)
			if errors.Is(runErr, errBackupAuthorityChanged) {
				// A change ended while this run waited for it. What stands now is
				// what has to be backed up.
				if initial, initialWarning, runErr = inspect(ctx); runErr != nil {
					return entered, fmt.Errorf("backup %s authority after a change: %w", operation, runErr)
				}
				runErr = lifecyclemutation.WithLocalBackupMutationContext(ctx, workspace, join, request.OperationID, execute)
			}
			return entered, runErr
		})
	default:
		err = withLifecycleMutation(workspace, "backup "+string(operation), func() error { return execute(ctx) })
	}
	if err != nil {
		return err
	}
	anchor, anchored := result.(backuplifecycle.SnapshotAnchor)
	if anchored && initialWarning != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s (%s)\n", initialWarning.Message, initialWarning.ReasonCode)
	}
	if anchored && operation == nativeV2BackupRun && !request.Scheduled && offsite == nil {
		// The copy reads the finished local backup, so nothing is stopped and no
		// lock is held for it.
		offsite = copyToAttachedTargetAfterRun(ctx, initial, request.OperationID)
	}
	if operation == nativeV2BackupStatus {
		switch status := result.(type) {
		case backuplifecycle.RepositoryStatus:
			offsite := inspectAttachedCopy(initial)
			result = backupStatusWithOffsite{RepositoryStatus: status, Offsite: offsite, RecoveryReceipts: inspectRecoveryReceipts(ctx, initial, offsite)}
		case retainedBackupStatus:
			status.Offsite = inspectAttachedCopy(initial)
			status.RecoveryReceipts = inspectRecoveryReceipts(ctx, initial, status.Offsite)
			result = status
		}
	}
	if anchored && offsite != nil {
		if offsite.State == offsiteCopyFailed {
			return &offsiteCopyError{anchor: anchor, outcome: *offsite, changeReturn: changeReturn}
		}
	}
	if anchored && (offsite != nil || initialWarning != nil || changeReturn != nil) {
		result = backupRunResult{SnapshotAnchor: anchor, Offsite: offsite, Warning: initialWarning, ChangeReturn: changeReturn}
	}
	return emitNativeV2BackupResult(cmd, operation, result)
}
