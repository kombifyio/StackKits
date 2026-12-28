package commands

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/productkits"
)

const (
	reasonRestoreDrillCheckInterrupted = "restore_drill_check_interrupted"
	reasonRestoreDrillNoSpace          = "restore_drill_no_space"
	reasonRestoreDrillSpaceUnknown     = "restore_drill_space_unknown"
	reasonRestoreDrillLeftovers        = "restore_drill_leftovers"

	// The reserve keeps the server running while the copy lies beside its live
	// data: a twentieth of the copy within these bounds, and one block for
	// every restored file and directory, which the size of the files leaves out.
	restoreDrillReserveMinimum  = int64(1) << 30
	restoreDrillReserveMaximum  = int64(10) << 30
	restoreDrillBlockPerEntry   = int64(4096)
	restoreDrillOperationsPerID = 1000
)

var (
	errRestoreDrillCheckInterrupted = errors.New("the snapshot check ended before staging")
	errRestoreDrillNoSpace          = errors.New("the restored copy does not fit on this server")
	errRestoreDrillSpaceUnknown     = errors.New("whether the restored copy fits on this server is not known")
	errRestoreDrillLeftovers        = errors.New("the restore drill could not remove everything it created")
)

// restoreDrillSpace is what the drill measured before it staged anything.
type restoreDrillSpace struct {
	RestoredBytes int64     `json:"restoredBytes"`
	ReserveBytes  int64     `json:"reserveBytes"`
	FreeBytes     int64     `json:"freeBytes"`
	MeasuredAt    time.Time `json:"measuredAt"`
}

func restoreDrillReasonCode(err error) string {
	switch {
	case errors.Is(err, errRestoreDrillCheckInterrupted):
		return reasonRestoreDrillCheckInterrupted
	case errors.Is(err, errRestoreDrillNoSpace):
		return reasonRestoreDrillNoSpace
	case errors.Is(err, errRestoreDrillSpaceUnknown):
		return reasonRestoreDrillSpaceUnknown
	case errors.Is(err, errRestoreDrillLeftovers):
		return reasonRestoreDrillLeftovers
	}
	return ""
}

// checkRestoreDrillSpace refuses a copy that does not fit, and one whose size
// or room is not known: a full disk stops every application of the server.
func checkRestoreDrillSpace(ctx context.Context, authority nativeV2BackupAuthority, anchorID, operationID string, report *restoreDrillReport, approvedUntil time.Time) error {
	// The Guard sets aside time for the answer. Stop the check before
	// that boundary or the approval ends, whichever comes first.
	ctx, stop, err := withAdvancedMutationCommandDeadline(ctx, advancedRestoreDrillDeps.now().UTC())
	if err != nil {
		return fmt.Errorf("%w: %w", errRestoreDrillCheckInterrupted, err)
	}
	defer stop()
	ctx, cancel := context.WithDeadline(ctx, approvedUntil)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", errRestoreDrillCheckInterrupted, err)
	}
	measured, err := advancedRestoreDrillDeps.space(ctx, authority, anchorID, operationID)
	err = snapshotReadError(ctx, err)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fmt.Errorf("%w: %w", errRestoreDrillCheckInterrupted, err)
	}
	if errors.Is(err, backuplifecycle.ErrRestoreSizeUnknown) || errors.Is(err, backuplifecycle.ErrRestoreRoomUnknown) {
		return fmt.Errorf("%w: %w", errRestoreDrillSpaceUnknown, err)
	}
	if err != nil {
		// Measuring checks the snapshot first. One that is lost or differs from
		// its signed anchor is a failed test and not one that waits for room.
		return fmt.Errorf("check the snapshot before the restore: %w", err)
	}
	space := restoreDrillSpace{
		RestoredBytes: measured.Bytes, FreeBytes: measured.FreeBytes, MeasuredAt: measured.MeasuredAt,
		ReserveBytes: min(max(measured.Bytes/20, restoreDrillReserveMinimum), restoreDrillReserveMaximum) + measured.Entries*restoreDrillBlockPerEntry,
	}
	report.Space = &space
	if space.FreeBytes-space.ReserveBytes < space.RestoredBytes {
		return fmt.Errorf("%w: it takes %d bytes and %d more stay free for the server, but only %d are free; nothing was restored",
			errRestoreDrillNoSpace, space.RestoredBytes, space.ReserveBytes, space.FreeBytes)
	}
	return nil
}

func restoreDrillSpaceFromRuntime(ctx context.Context, authority nativeV2BackupAuthority, anchorID, operationID string) (backuplifecycle.RestoreSpace, error) {
	runtime, err := newNativeV2BackupRuntime(authority)
	if err != nil {
		return backuplifecycle.RestoreSpace{}, err
	}
	service, err := backuplifecycle.NewCreator().Create(authority.WorkspaceRoot, runtime)
	if err != nil {
		return backuplifecycle.RestoreSpace{}, err
	}
	ctx, cancel := nativeV2BackupOperationContext(ctx, backupSnapshotReadTimeout)
	defer cancel()
	measured, err := service.RestoreSpace(ctx, backuplifecycle.StatusInput{
		OwnerRef: authority.OwnerRef, AuthorityRef: authority.AuthorityRef,
		Lineage: authority.Lineage, PolicyArtifact: append([]byte(nil), authority.PolicyArtifact...),
	}, anchorID, operationID)
	if err = snapshotReadError(ctx, err); err != nil {
		return backuplifecycle.RestoreSpace{}, err
	}
	return measured, nil
}

func discardRestoreDrillStaging(ctx context.Context, authority nativeV2BackupAuthority, operationID string) error {
	runtime, err := newNativeV2BackupRuntime(authority)
	if err != nil {
		return err
	}
	return runtime.DiscardStagedRestore(ctx, operationID)
}

// nextRestoreDrillOperation is the restore operation of this run. A drill ID
// that is used again gets a new one. An operation that is still open here is an
// operator's own, because what earlier drills left is settled before.
func nextRestoreDrillOperation(workspace, drillID string) (string, error) {
	operationID := drillID + "-restore"
	for attempt := 2; attempt <= restoreDrillOperationsPerID; attempt++ {
		state, err := backuplifecycle.RestoreOperationState(workspace, operationID)
		if err != nil {
			return "", err
		}
		if state == "" {
			return operationID, nil
		}
		operationID = drillID + "-restore-" + strconv.Itoa(attempt)
	}
	return "", errors.New("this restore drill ID was used too often; use a new --operation-id")
}

// settleRestoreDrill ends one drill that did not finish: it stops the restore
// that may still run inside the backup container, removes the staged copy and
// abandons the restore operation, which would refuse every later snapshot. The
// Owner approved these side effects with the drill. The operation is abandoned
// even when the copy could not be removed, so that backups go on; the record of
// the drill then stays and the next run tries again.
func settleRestoreDrill(ctx context.Context, authority nativeV2BackupAuthority, operationID string) error {
	workspace := authority.WorkspaceRoot
	failed := advancedRestoreDrillDeps.discard(ctx, authority, operationID)
	state, err := backuplifecycle.RestoreOperationState(workspace, operationID)
	if err == nil && backuplifecycle.RestoreOperationOpen(state) {
		// Its own time: a removal that hung must not keep the operation open.
		abandonCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), restoreDrillCleanupTimeout)
		defer cancel()
		_, err = continueNativeV2Backup(abandonCtx, nativeV2BackupAbandon, authority, nativeV2BackupRequest{OperationID: operationID, OwnerApproved: true})
	}
	if failed = errors.Join(failed, err); failed != nil {
		return fmt.Errorf("%w: %w", errRestoreDrillLeftovers, failed)
	}
	return backuplifecycle.CloseRestoreDrill(workspace, operationID)
}

// settleOpenRestoreDrills cleans up after drills that were killed. The caller
// holds the output lock, so none of them is still running. A staged restore an
// operator started is no drill and stays, and so do the operations in keep.
func settleOpenRestoreDrills(ctx context.Context, authority nativeV2BackupAuthority, keep ...string) error {
	operations, err := backuplifecycle.OpenRestoreDrills(authority.WorkspaceRoot)
	if err != nil {
		return err
	}
	var failed error
	for _, operationID := range operations {
		if slices.Contains(keep, operationID) {
			continue
		}
		settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), restoreDrillCleanupTimeout)
		failed = errors.Join(failed, settleRestoreDrill(settleCtx, authority, operationID))
		cancel()
	}
	return failed
}

// snapshotAfterRestoreDrills takes a snapshot outside `backup run`, such as the
// one before an upgrade. What a killed drill left would refuse it as well. The
// caller holds the output lock.
func snapshotAfterRestoreDrills(
	ctx context.Context, authority nativeV2BackupAuthority,
	snapshot func() (backuplifecycle.SnapshotAnchor, error), keep ...string,
) (backuplifecycle.SnapshotAnchor, error) {
	settled := settleOpenRestoreDrills(ctx, authority, keep...)
	anchor, err := snapshot()
	if err != nil && settled != nil {
		return anchor, fmt.Errorf("%w (an interrupted restore drill could not be cleaned up: %v)", err, settled)
	}
	return anchor, err
}

func restoreDrillOnModernHomelab(workspace string) bool {
	kit, err := workspaceKitForSpec(workspace, specFile)
	return err == nil && kit == productkits.Modern
}
