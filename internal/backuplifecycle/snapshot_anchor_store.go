package backuplifecycle

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// LoadSnapshotAnchor reads and verifies the exact persisted content-addressed
// anchor consumed by restore. It has no repository or restore side effects.
func LoadSnapshotAnchor(workspaceRoot, anchorID string) (SnapshotAnchor, error) {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return SnapshotAnchor{}, fmt.Errorf("backuplifecycle: open snapshot anchor workspace: %w", err)
	}
	absolute := root.Name()
	if err := root.Close(); err != nil {
		return SnapshotAnchor{}, fmt.Errorf("backuplifecycle: close snapshot anchor workspace: %w", err)
	}
	return (&Service{workspaceRoot: absolute}).loadStoredSnapshotAnchor(anchorID)
}

// HasSnapshotAnchor reports whether any snapshot receipt exists in this
// workspace. It reads names only; a caller that relies on a receipt loads and
// verifies it.
func HasSnapshotAnchor(workspaceRoot string) (bool, error) {
	absolute, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return false, err
	}
	ids, err := (&Service{workspaceRoot: absolute}).historyIDs(context.Background(), anchorDirectory)
	return len(ids) != 0, err
}

// SnapshotAnchorEvidenceRef returns the owner-custody path derived solely from
// a verified content address. Callers never supply or redirect the path.
func SnapshotAnchorEvidenceRef(anchorID string) (string, error) {
	if !validDigest(anchorID) {
		return "", errors.New("backuplifecycle: snapshot anchor identity is invalid")
	}
	return filepath.ToSlash(filepath.Join(
		anchorDirectory, strings.TrimPrefix(anchorID, "sha256:")+".json",
	)), nil
}

// RestoreResultEvidenceRef returns the canonical owner-custody path shared by
// CLI, MCP, and the State Console lifecycle projection.
func RestoreResultEvidenceRef(resultID string) (string, error) {
	if !validDigest(resultID) {
		return "", errors.New("backuplifecycle: restore result identity is invalid")
	}
	return filepath.ToSlash(filepath.Join(
		restoreResultDirectory, strings.TrimPrefix(resultID, "sha256:")+".json",
	)), nil
}

// FinishedRun is one backup run of the whole home that ended with a verified
// receipt. A snapshot of any other run holds one application, or is a part of a
// backup that never finished.
type FinishedRun struct {
	OperationID string
	// Sources are the volumes with a snapshot of their own; empty when the run
	// wrote one snapshot.
	Sources []localbackuppolicy.SnapshotSource
	// CreatedAt is the time of the snapshot, Volumes what it covers.
	CreatedAt time.Time
	Volumes   []string
}

// FinishedRuns returns every finished backup run of this workspace.
func FinishedRuns(ctx context.Context, workspaceRoot string) ([]FinishedRun, error) {
	absolute, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return nil, err
	}
	service := &Service{workspaceRoot: absolute}
	ids, err := service.historyIDs(ctx, anchorDirectory)
	if err != nil {
		return nil, err
	}
	runs := make([]FinishedRun, 0, len(ids))
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// One damaged receipt takes back only its own run.
		anchor, err := service.loadStoredSnapshotAnchor(id)
		if err != nil || len(anchor.Workloads) != 0 {
			continue
		}
		request, err := snapshotRequestFromAnchor(anchor)
		if err != nil {
			continue
		}
		runs = append(runs, FinishedRun{OperationID: request.OperationID, Sources: request.Sources,
			CreatedAt: anchor.Snapshot.CreatedAt, Volumes: anchor.Policy.Source.ManagedVolumeNames})
	}
	return runs, nil
}
