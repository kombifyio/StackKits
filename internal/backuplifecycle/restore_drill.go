package backuplifecycle

import (
	"errors"
	"os"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

// A restore drill owns its staged copy and its restore operation: both end with
// the drill. An operator's own staged restore does not, and looks the same in
// the journal. This record, written before the drill stages anything and
// removed after it cleaned up, is what tells them apart after a drill was
// killed. It authorizes nothing.
const (
	openRestoreDrillAPI       = "stackkit.local-backup-open-restore-drill/v1"
	openRestoreDrillDirectory = ".stackkit/backups/open-restore-drills"
)

type openRestoreDrill struct {
	APIVersion  string    `json:"apiVersion"`
	OperationID string    `json:"operationId"`
	OpenedAt    time.Time `json:"openedAt"`
}

func openRestoreDrillPath(operationID string) string {
	return openRestoreDrillDirectory + "/" + operationKey(operationID) + ".json"
}

// OpenRestoreDrill records that a drill is about to stage this operation.
func OpenRestoreDrill(workspace, operationID string) error {
	if !validOperationID(operationID) {
		return errors.New("backuplifecycle: a restore drill requires a valid operation ID")
	}
	service := &Service{workspaceRoot: workspace}
	return service.writeJSON(openRestoreDrillPath(operationID), openRestoreDrill{
		APIVersion: openRestoreDrillAPI, OperationID: operationID, OpenedAt: time.Now().UTC(),
	})
}

// CloseRestoreDrill forgets a drill that left nothing behind.
func CloseRestoreDrill(workspace, operationID string) error {
	transaction, done, err := openWorkspaceTransaction(workspace)
	if err != nil {
		return err
	}
	defer done()
	path := openRestoreDrillPath(operationID)
	exists, info, err := transaction.Exists(path)
	if err != nil || !exists {
		return err
	}
	return transaction.RemoveRegularFile(path, info)
}

// OpenRestoreDrills returns the restore operations of drills that did not end
// by themselves. The caller holds the output lock, so no drill is running.
func OpenRestoreDrills(workspace string) ([]string, error) {
	transaction, done, err := openWorkspaceTransaction(workspace)
	if err != nil {
		return nil, err
	}
	entries, err := transaction.Walk(openRestoreDrillDirectory)
	done()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	service := &Service{workspaceRoot: workspace}
	var operations []string
	for _, entry := range entries {
		if entry.Info.IsDir() || !strings.HasSuffix(entry.Path, ".json") {
			continue
		}
		var drill openRestoreDrill
		if err := service.readJSON(entry.Path, &drill); err != nil {
			return nil, err
		}
		if drill.APIVersion != openRestoreDrillAPI || !validOperationID(drill.OperationID) || entry.Path != openRestoreDrillPath(drill.OperationID) {
			return nil, errors.New("backuplifecycle: open restore drill record is malformed")
		}
		operations = append(operations, drill.OperationID)
	}
	return operations, nil
}

// RestoreOperationState returns the journal state of one restore operation,
// empty when there is none. One that ended without a copy counts as abandoned:
// its number is used up.
func RestoreOperationState(workspace, operationID string) (string, error) {
	service := &Service{workspaceRoot: workspace}
	operation, err := service.loadRestoreOperation(restoreOperationDirectory + "/" + operationKey(operationID) + ".json")
	if errors.Is(err, os.ErrNotExist) {
		closed, err := service.restoreClosed(operationID)
		if closed {
			return "abandoned", nil
		}
		return "", err
	}
	return operation.State, err
}

// RestoreOperationOpen reports a restore operation that still keeps its
// snapshot from expiring, and with it every new backup from being taken.
func RestoreOperationOpen(state string) bool { return state == "pending" || state == "staged" }

func openWorkspaceTransaction(workspace string) (*confinedfs.Transaction, func(), error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return nil, nil, err
	}
	transaction, err := root.BeginTransaction()
	if err != nil {
		_ = root.Close()
		return nil, nil, err
	}
	return transaction, func() { _ = transaction.Close(); _ = root.Close() }, nil
}
