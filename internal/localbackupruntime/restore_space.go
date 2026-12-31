package localbackupruntime

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
)

var (
	_ backuplifecycle.RestoreSizeRuntime   = (*Runtime)(nil)
	_ backuplifecycle.RestoreSourceRuntime = (*Runtime)(nil)
	_ backuplifecycle.HeldSnapshotsRuntime = (*Runtime)(nil)
)

func restoredSize(snapshot backupexec.Snapshot) *backuplifecycle.RestoredSize {
	if snapshot.Restored == nil {
		return nil
	}
	return &backuplifecycle.RestoredSize{Bytes: snapshot.Restored.Bytes, Entries: snapshot.Restored.Entries}
}

// RestoreSpace reads what a staged restore of exactly this request writes and
// what the staging volume can take. It writes nothing.
func (r *Runtime) RestoreSpace(ctx context.Context, request backuplifecycle.RepositoryRestoreRequest) (backuplifecycle.RestoreSpace, error) {
	snapshot, err := r.observeRestoreSnapshot(ctx, request)
	if err != nil {
		return backuplifecycle.RestoreSpace{}, err
	}
	size := restoredSize(snapshot)
	if size == nil {
		return backuplifecycle.RestoreSpace{}, backuplifecycle.ErrRestoreSizeUnknown
	}
	if r.policy == nil {
		return backuplifecycle.RestoreSpace{}, errors.New("localbackupruntime: measuring a restore requires the held policy")
	}
	free, err := backupexec.RestoreStagingFreeBytes(ctx, *r.policy)
	if err != nil {
		return backuplifecycle.RestoreSpace{}, fmt.Errorf("%w: %w", backuplifecycle.ErrRestoreRoomUnknown, err)
	}
	return backuplifecycle.RestoreSpace{RestoredSize: *size, FreeBytes: free, MeasuredAt: time.Now().UTC()}, nil
}

// DiscardStagedRestore ends what still writes the staged copy of one restore
// operation and removes that copy.
func (r *Runtime) DiscardStagedRestore(ctx context.Context, operationID string) error {
	if err := r.ready(ctx); err != nil {
		return err
	}
	if r.policy == nil {
		return errors.New("localbackupruntime: discarding a staged restore requires the held policy")
	}
	return backupexec.DiscardStagedRestore(ctx, *r.policy, operationID)
}
