package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
)

const (
	// backupChangeReturnsRoot holds one record per interrupted change that a
	// backup took back, or tried to.
	backupChangeReturnsRoot = ".stackkit/advanced/returned-before-backup"
	backupChangeReturnAPI   = "stackkit.backup-change-return/v1"
	// backupChangeReturnAge is how long after its last step a backup still takes
	// a change back. An older one may have been repaired by hand since, and the
	// return would undo that.
	backupChangeReturnAge = 7 * 24 * time.Hour
)

// backupChangeReturn is the one attempt of a backup to take an interrupted
// change back.
type backupChangeReturn struct {
	APIVersion  string    `json:"apiVersion"`
	OperationID string    `json:"operationId"`
	StartedAt   time.Time `json:"startedAt"`
	// TakenBackAt is missing when the attempt failed or was cut off.
	TakenBackAt *time.Time `json:"takenBackAt,omitempty"`
	// KeptInputs is the folder with the StackSpec and Inventory the return
	// replaced; missing when it replaced none.
	KeptInputs string `json:"keptInputs,omitempty"`
}

// settleInterruptedChangeBeforeBackup takes back an Advanced change that nobody
// runs any more, as the next command would. Its open operation refuses every
// snapshot, and a home can go weeks without another command. Services and
// settings return to the checkpoint and the live data stay, so the snapshot holds
// what was written since. Taking it back can stop applications, so a backup does
// it once per change and only soon after it; from then on the run is refused and
// names the way out. An interrupted upgrade is left to the upgrade command,
// because one of its two ends discards data. A change that still runs keeps its
// lock, and the backup waits for that like for any other command.
func settleInterruptedChangeBeforeBackup(ctx context.Context, workspace string) (*backupChangeReturn, error) {
	found, exists, err := lifecyclemutation.InterruptedUpgrade(workspace)
	if err != nil || !exists || !found.AdvancedMutation() {
		return nil, nil //nolint:nilerr // The run reads the same record under its lock and refuses there.
	}
	if ctx == nil {
		ctx = context.Background()
	}
	mutation, record, err := openSettledPublicUpgradeRecovery(ctx, workspace, found.OperationID)
	if errors.Is(err, confinedfs.ErrOutputLockBusy) {
		return nil, nil
	}
	if err != nil {
		return nil, backupChangeRefused(found, "could not be opened", err)
	}
	if record.Status != lifecyclemutation.StatusActive || record.Phase == lifecyclemutation.PhaseCommitSucceeded {
		// It had ended and only lacks its last record.
		_, err := recoverOpenedPublicUpgrade(ctx, workspace, specFile, mutation, record, false, "", false)
		return nil, err
	}
	attempt, err := beginBackupChangeReturn(workspace, record)
	if err != nil {
		return nil, errors.Join(err, mutation.Close())
	}
	if _, err := recoverOpenedPublicUpgrade(ctx, workspace, specFile, mutation, record, false, "", false); err != nil {
		return nil, backupChangeRefused(record, "could not be taken back", err)
	}
	ended := time.Now().UTC()
	attempt.TakenBackAt = &ended
	kept := path.Join(advancedReplacedInputsRoot, record.OperationID)
	if _, err := os.Stat(filepath.Join(workspace, filepath.FromSlash(kept))); err == nil {
		attempt.KeptInputs = kept
	}
	if err := writeBackupChangeReturn(workspace, *attempt); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "the return of the interrupted change is not recorded: %v\n", err)
	}
	// On stderr, because a command with --json prints no other notes.
	_, _ = fmt.Fprintf(os.Stderr, "An earlier change of this homelab was interrupted. It was taken back first, so that the homelab can be backed up; the data of the applications stayed.\n")
	return attempt, nil
}

// beginBackupChangeReturn admits and records the one attempt before it starts:
// a power cut may end it.
func beginBackupChangeReturn(workspace string, record lifecyclemutation.Record) (*backupChangeReturn, error) {
	if time.Since(record.UpdatedAt) > backupChangeReturnAge {
		return nil, backupChangeRefused(record, "stopped on "+record.UpdatedAt.UTC().Format(time.DateOnly)+
			" and may have been repaired by hand since, so a backup does not take it back by itself", nil)
	}
	name := filepath.Join(workspace, filepath.FromSlash(backupChangeReturnsRoot), record.OperationID+".json")
	if _, err := os.Lstat(name); err == nil {
		return nil, backupChangeRefused(record, "was not taken back by an earlier backup run, and a backup tries that only once", nil)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	attempt := &backupChangeReturn{APIVersion: backupChangeReturnAPI, OperationID: record.OperationID, StartedAt: time.Now().UTC()}
	if err := writeBackupChangeReturn(workspace, *attempt); err != nil {
		return nil, fmt.Errorf("record the return of the interrupted change %s before it starts: %w", record.OperationID, err)
	}
	return attempt, nil
}

// backupChangeRefused names the way out. No backup runs before it.
func backupChangeRefused(record lifecyclemutation.Record, reason string, cause error) error {
	err := fmt.Errorf(
		"no backup is possible yet: the interrupted change %s of this homelab %s. Take it back with stackkit upgrade --recover %s; the data of the applications stay, and the next backup runs again",
		record.OperationID, reason, record.OperationID,
	)
	if cause != nil {
		return fmt.Errorf("%w: %w", err, cause)
	}
	return err
}

func writeBackupChangeReturn(workspace string, attempt backupChangeReturn) (returnErr error) {
	raw, err := json.MarshalIndent(attempt, "", "  ")
	if err != nil {
		return err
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
	if err := transaction.MkdirAll(backupChangeReturnsRoot, 0o700); err != nil {
		return err
	}
	view, err := root.View(backupChangeReturnsRoot)
	if err != nil {
		return err
	}
	name := attempt.OperationID + ".json"
	if _, err := view.WriteAtomic0600(name, append(raw, '\n')); err != nil {
		return err
	}
	return backupcustody.ProtectPrivatePath(filepath.Join(workspace, filepath.FromSlash(backupChangeReturnsRoot), name), false)
}

// lastBackupChangeReturn is the newest attempt of this home; nil without one, and
// for one that failed once its change was settled another way.
func lastBackupChangeReturn(workspace string) *backupChangeReturn {
	directory := filepath.Join(workspace, filepath.FromSlash(backupChangeReturnsRoot))
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil
	}
	var last *backupChangeReturn
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(directory, entry.Name())) // #nosec G304 -- entries of the fixed private folder of this workspace.
		var attempt backupChangeReturn
		if err != nil || json.Unmarshal(raw, &attempt) != nil || attempt.APIVersion != backupChangeReturnAPI {
			continue
		}
		if last == nil || attempt.StartedAt.After(last.StartedAt) {
			last = &attempt
		}
	}
	if last != nil && last.TakenBackAt == nil {
		open, found, err := lifecyclemutation.InterruptedUpgrade(workspace)
		if err == nil && (!found || open.OperationID != last.OperationID) {
			return nil
		}
	}
	return last
}

func (r *backupChangeReturn) describe() string {
	switch {
	case r.TakenBackAt == nil:
		return "a backup run could not take it back"
	case r.KeptInputs == "":
		return "taken back before the backup of " + r.TakenBackAt.Format(time.RFC3339)
	}
	return "taken back before the backup of " + r.TakenBackAt.Format(time.RFC3339) + "; the replaced settings are kept in " + r.KeptInputs
}

type backupChangeReturnKey struct{}

// withBackupChangeReturn lets the result of the run name what it took back.
func withBackupChangeReturn(ctx context.Context, returned *backupChangeReturn) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, backupChangeReturnKey{}, returned)
}

func backupChangeReturnFrom(ctx context.Context) *backupChangeReturn {
	returned, _ := ctx.Value(backupChangeReturnKey{}).(*backupChangeReturn)
	return returned
}
