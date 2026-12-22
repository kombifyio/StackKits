package backuplifecycle

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

// RequireSettledRuntimeControls reads existing authenticated snapshot journals.
// The shared lifecycle gate calls it before Plan/generation/ordinary mutation;
// a new operation ID cannot evade an older pending manager dispatch. Only the
// exact original snapshot may enter its observation/recovery path.
func RequireSettledRuntimeControls(workspace, resumeOperation string) error {
	return eachSnapshotOperation(workspace, func(op snapshotOperation) error {
		if op.Quiescence == nil || op.Input.OperationID == resumeOperation || transferSettled(op) {
			return nil
		}
		if op.Quiescence.TransferHoldID != "" {
			return fmt.Errorf("application transfer %s retains an exclusive source/target hold; ordinary lifecycle mutation is denied", op.Quiescence.TransferHoldID)
		}
		if runtimeControlsPending(op) {
			return fmt.Errorf("backuplifecycle: original snapshot %s retains runtime control/recovery obligations; new mutation is denied", op.Input.OperationID)
		}
		return nil
	})
}

// RetainedStoppedContainers returns the exact container IDs that a snapshot
// journal keeps stopped on purpose: the source or target of an application
// move, also after transfer-finish or transfer-abort retired it with its data,
// and the containers of a snapshot whose runtime controls are still pending.
// Resuming a move clears its hold; a recreated container has a new ID.
func RetainedStoppedContainers(workspace string) (map[string]struct{}, error) {
	retained := map[string]struct{}{}
	err := eachSnapshotOperation(workspace, func(op snapshotOperation) error {
		if op.Quiescence == nil || op.Quiescence.TransferHoldID == "" && !runtimeControlsPending(op) {
			return nil
		}
		for _, container := range op.Quiescence.Containers {
			retained[container.ID] = struct{}{}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return retained, nil
}

func transferSettled(op snapshotOperation) bool {
	return op.State == "transferred" && (op.Quiescence.Phase == "transfer-retired" || op.Quiescence.Phase == "transfer-aborted")
}

func runtimeControlsPending(op snapshotOperation) bool {
	q := op.Quiescence
	if q.ControlVersion != 1 && q.ControlVersion != 2 || q.Phase == "restored" && (q.ControlVersion != 2 || len(op.AppGroupClosures) == len(q.AppGroups)) {
		return false
	}
	if len(q.AppGroups) > 0 {
		return true
	}
	for _, control := range q.Controls {
		if control.Stop.State != "" || control.Start.State != "" {
			return true
		}
	}
	return false
}

// eachSnapshotOperation visits every authenticated snapshot journal.
func eachSnapshotOperation(workspace string, visit func(snapshotOperation) error) error {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	entries, err := tx.Walk(operationDirectory)
	if closeErr := tx.Close(); closeErr != nil {
		return closeErr
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	service := &Service{workspaceRoot: workspace}
	for _, entry := range entries {
		if entry.Info.IsDir() {
			continue
		}
		if !strings.HasSuffix(entry.Path, ".json") {
			return errors.New("backuplifecycle: unexpected snapshot journal entry")
		}
		op, err := service.loadOperation(entry.Path)
		if err != nil {
			return err
		}
		if err := visit(op); err != nil {
			return err
		}
	}
	return nil
}
