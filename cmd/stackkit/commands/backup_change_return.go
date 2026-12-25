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
	"github.com/kombifyio/stackkits/internal/docker"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
)

const (
	// backupChangeReturnsRoot holds one record per interrupted change that a
	// backup took back or finished, or tried to.
	backupChangeReturnsRoot = ".stackkit/advanced/returned-before-backup"
	backupChangeReturnAPI   = "stackkit.backup-change-return/v1"
	// backupChangeReturnAge is how long after its last step a backup still
	// settles a change. An older one may have been repaired by hand since, and
	// settling it would undo that.
	backupChangeReturnAge = 7 * 24 * time.Hour
	// backupUpgradeForwardLimit ends the attempt to finish an upgrade as early as
	// a return ends, so that it fits into the time of the timer's service too.
	backupUpgradeForwardLimit = publicUpgradeRollbackLimit
	// backupUpgradeForwardRecords is what one run that finishes an upgrade signs
	// at most: Generate, Apply and Verify, each begun and done, the commit begun
	// and done, and the end.
	backupUpgradeForwardRecords = 9
	// backupChangeReplayRecords is what one run that takes a change back signs at
	// most, as requirePublicUpgradeReplayRoom counts it.
	backupChangeReplayRecords = publicUpgradeReturnReplayRecords + 3
)

// errBackupUpgradeReturning is an upgrade whose return to the data from before
// it had begun.
var errBackupUpgradeReturning = errors.New("its return to the data from before the upgrade had begun")

// backupChangeReturn is the one attempt of a backup to settle an interrupted
// change: to take it back, or to finish an upgrade that had begun to install its
// release.
type backupChangeReturn struct {
	APIVersion  string    `json:"apiVersion"`
	OperationID string    `json:"operationId"`
	StartedAt   time.Time `json:"startedAt"`
	// TakenBackAt and FinishedAt are both missing when the attempt failed or was
	// cut off.
	TakenBackAt *time.Time `json:"takenBackAt,omitempty"`
	FinishedAt  *time.Time `json:"finishedAt,omitempty"`
	// FinishedRelease runs since FinishedAt.
	FinishedRelease string `json:"finishedRelease,omitempty"`
	// KeptInputs is the folder with the StackSpec and Inventory the return
	// replaced; missing when it replaced none.
	KeptInputs string `json:"keptInputs,omitempty"`
}

// settleInterruptedChangeBeforeBackup settles a change of the whole home that
// nobody runs any more, as the next command would. Its open operation refuses
// every snapshot, and a home can go weeks without another command.
//
// An Advanced change, and an upgrade that stopped before its Apply, are taken
// back: only the release from before ever ran, so the live data stay. An upgrade
// whose Apply had begun is only finished, with the release the owner approved,
// because going back would discard what was written since. When that release does
// not pass its checks, the home stays where it is until the owner decides.
//
// Either way can stop applications, so a backup does it once per change and only
// soon after it; from then on the run is refused and names the way out. A change
// that still runs keeps its lock, and the backup waits for that like for any
// other command.
func settleInterruptedChangeBeforeBackup(ctx context.Context, workspace string) (*backupChangeReturn, error) {
	found, exists, err := lifecyclemutation.InterruptedUpgrade(workspace)
	if err != nil || !exists {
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
		forward := found.RepeatableUpgrade() && lifecyclemutation.ForwardRecoveryPhase(found.Phase)
		return nil, backupChangeRefused(found, forward, "could not be opened", err)
	}
	if record.Status != lifecyclemutation.StatusActive || record.Phase == lifecyclemutation.PhaseCommitSucceeded {
		// It had ended and only lacks its last record.
		recovery, err := recoverOpenedPublicUpgrade(ctx, workspace, specFile, mutation, record, false, "", false)
		if err != nil {
			return nil, backupChangeRefused(record, false, "could not be ended", err)
		}
		if record.RepeatableUpgrade() {
			followRecoveredUpgrade(ctx, workspace, recovery)
		}
		return nil, nil
	}
	forward, err := admitBackupChangeSettlement(ctx, workspace, record, mutation)
	if err != nil {
		return nil, errors.Join(err, mutation.Close())
	}
	attempt, err := beginBackupChangeReturn(workspace, record, forward)
	if err != nil {
		return nil, errors.Join(err, mutation.Close())
	}
	settleContext := ctx
	if forward {
		var cancel context.CancelFunc
		settleContext, cancel = context.WithTimeout(ctx, backupUpgradeForwardLimit)
		defer cancel()
	}
	recovery, err := recoverOpenedPublicUpgrade(settleContext, workspace, specFile, mutation, record, forward, "", false)
	if err != nil {
		reason := "could not be taken back"
		if forward {
			reason = "could not be finished, so the homelab stays as it is until its owner decides"
		}
		// The attempt may have verified the target and failed only afterwards.
		return nil, backupChangeRefused(mutation.Record(), forward, reason, err)
	}
	ended := time.Now().UTC()
	// On stderr, because a command with --json prints no other notes.
	note := "An earlier change of this homelab was interrupted. It was taken back first, so that the homelab can be backed up; the data of the applications stayed.\n"
	if forward {
		attempt.FinishedAt, attempt.FinishedRelease = &ended, recovery.Target.ReleaseVersion
		note = fmt.Sprintf("The upgrade of this homelab to %s was interrupted. It was finished first, so that the homelab can be backed up; the data of the applications stayed.\n", recovery.Target.ReleaseVersion)
	} else {
		attempt.TakenBackAt = &ended
		kept := path.Join(advancedReplacedInputsRoot, record.OperationID)
		if _, err := os.Stat(filepath.Join(workspace, filepath.FromSlash(kept))); err == nil {
			attempt.KeptInputs = kept
		}
	}
	if err := writeBackupChangeReturn(workspace, *attempt); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "the end of the interrupted change is not recorded: %v\n", err)
	}
	_, _ = fmt.Fprint(os.Stderr, note)
	if record.RepeatableUpgrade() {
		followRecoveredUpgrade(settleContext, workspace, recovery)
	}
	return attempt, nil
}

// admitBackupChangeSettlement decides from the complete signed history whether
// the change is finished (true) or taken back, and refuses whatever could only
// fail now. It changes nothing, so a refusal does not use up the one attempt.
func admitBackupChangeSettlement(
	ctx context.Context,
	workspace string,
	record lifecyclemutation.Record,
	mutation publicUpgradeLifecycleSession,
) (forward bool, err error) {
	if record.RepeatableUpgrade() {
		if forward, err = backupUpgradeGoesForward(mutation); err != nil {
			return forward, backupChangeRefused(record, forward, "is not settled by a backup", err)
		}
	}
	if err := localowner.RequireNoOpenDomainChange(workspace); err != nil {
		return forward, backupChangeRefused(record, forward, "cannot be settled now", err)
	}
	// Nothing starts for a change that only prepared or whose rollback ended. A
	// prepared one that does need a start asks again itself.
	if record.Phase != lifecyclemutation.PhasePrepared && record.Phase != lifecyclemutation.PhaseRollbackSucceeded {
		if err := servicecontrol.RequireUpgradeStartAllowed(workspace); err != nil {
			return forward, backupChangeRefused(record, forward, "cannot be settled now", err)
		}
		snapshot, err := loadPublicUpgradeRecoveryCheckpoint(workspace, record.Checkpoint.ExecutorStateSnapshotID)
		if err != nil {
			return forward, backupChangeRefused(record, forward, "cannot be settled now", err)
		}
		requireOperations := requireRecoveredOperationsExecutables
		if forward {
			requireOperations = requireForwardOperationsExecutables
		}
		if err := requireOperations(workspace, snapshot); err != nil {
			return forward, backupChangeRefused(record, forward, "cannot be settled now", err)
		}
		if err := requireBackupSettlementRoom(mutation, forward); err != nil {
			return forward, backupChangeRefused(record, forward, "is not settled by a backup", err)
		}
	}
	// A power cut ends the change, and the timer catches up on the missed backup
	// while Docker may still be starting.
	if _, err := queryPublicUpgradeDocker(ctx, docker.NewLocalClient(docker.WithTimeout(publicUpgradeImageQuery)), "ps", "--quiet"); err != nil {
		return forward, backupChangeRefused(record, forward, "cannot be settled while Docker does not answer", err)
	}
	return forward, nil
}

// backupUpgradeGoesForward reports whether the target Apply of the interrupted
// upgrade had begun. An upgrade retargeted after that stands at a target Generate
// again, so the phase alone does not say it. It refuses an upgrade whose return
// had begun: that one discards data, and its owner has to learn of it.
func backupUpgradeGoesForward(mutation publicUpgradeLifecycleSession) (bool, error) {
	session, ok := mutation.(interface {
		ForwardRecoveryAdmitted() (bool, error)
		TargetApplyAdmitted() (bool, error)
		PriorDataReturned() (bool, error)
	})
	if !ok {
		return false, errors.New("an interrupted upgrade requires an explicit lifecycle recovery session")
	}
	if forward, err := session.ForwardRecoveryAdmitted(); err != nil || forward {
		return forward, err
	}
	applied, err := session.TargetApplyAdmitted()
	if err != nil {
		return false, err
	}
	returned, err := session.PriorDataReturned()
	if err != nil {
		return false, err
	}
	if applied || returned {
		return false, errBackupUpgradeReturning
	}
	return false, nil
}

// requireBackupSettlementRoom keeps room in the operation's journal for the
// owner's own attempt after this one: a full journal opens for no command any
// more.
func requireBackupSettlementRoom(mutation publicUpgradeLifecycleSession, forward bool) error {
	session, ok := mutation.(interface{ RecordRoom() (int, error) })
	if !ok {
		return errors.New("an interrupted change requires an explicit lifecycle recovery session")
	}
	room, err := session.RecordRoom()
	if err != nil {
		return err
	}
	needed := 2 * backupChangeReplayRecords
	if forward {
		needed = 2 * backupUpgradeForwardRecords
	}
	if room < needed {
		return fmt.Errorf("settling it needs room for %d journal records and the operation has %d left", needed, room)
	}
	return nil
}

// beginBackupChangeReturn admits and records the one attempt before it starts:
// a power cut may end it.
func beginBackupChangeReturn(workspace string, record lifecyclemutation.Record, forward bool) (*backupChangeReturn, error) {
	if time.Since(record.UpdatedAt) > backupChangeReturnAge {
		return nil, backupChangeRefused(record, forward, "stopped on "+record.UpdatedAt.UTC().Format(time.DateOnly)+
			" and may have been repaired by hand since, so a backup does not settle it by itself", nil)
	}
	name := filepath.Join(workspace, filepath.FromSlash(backupChangeReturnsRoot), record.OperationID+".json")
	if _, err := os.Lstat(name); err == nil {
		return nil, backupChangeRefused(record, forward, "was not settled by an earlier backup run, and a backup tries that only once", nil)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	attempt := &backupChangeReturn{APIVersion: backupChangeReturnAPI, OperationID: record.OperationID, StartedAt: time.Now().UTC()}
	if err := writeBackupChangeReturn(workspace, *attempt); err != nil {
		return nil, fmt.Errorf("record the attempt to settle the interrupted change %s before it starts: %w", record.OperationID, err)
	}
	return attempt, nil
}

// backupChangeRefused names the way out. No backup runs before it. forward says
// that the Apply of an upgrade had begun.
func backupChangeRefused(record lifecyclemutation.Record, forward bool, reason string, cause error) error {
	kind, wayOut := "change", fmt.Sprintf("Settle it with stackkit upgrade --recover %s", record.OperationID)
	if record.RepeatableUpgrade() {
		kind = "upgrade"
	} else {
		wayOut += "; the data of the applications stay"
	}
	if forward {
		wayOut = fmt.Sprintf(
			"Finish %s with stackkit upgrade --recover %s --forward, which keeps the data of the applications",
			record.Target.Version, record.OperationID,
		)
		// A target that passed its checks is never returned.
		if record.Phase != lifecyclemutation.PhaseTargetVerifySucceeded && record.Phase != lifecyclemutation.PhaseCommitStarted {
			wayOut += fmt.Sprintf(
				", or go back to %s and its data with stackkit upgrade --recover %s --owner-approve, which discards what was written since the upgrade began",
				record.Prior.Version, record.OperationID,
			)
		}
	}
	refused := fmt.Sprintf("no backup is possible yet: the interrupted %s %s of this homelab %s", kind, record.OperationID, reason)
	wayOut += ". The next backup runs again after that"
	if cause != nil {
		return fmt.Errorf("%s: %w. %s", refused, cause, wayOut)
	}
	return fmt.Errorf("%s. %s", refused, wayOut)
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
	if last != nil && last.TakenBackAt == nil && last.FinishedAt == nil {
		open, found, err := lifecyclemutation.InterruptedUpgrade(workspace)
		if err == nil && (!found || open.OperationID != last.OperationID) {
			return nil
		}
	}
	return last
}

func (r *backupChangeReturn) describe() string {
	switch {
	case r.FinishedAt != nil:
		return "finished with " + r.FinishedRelease + " before the backup of " + r.FinishedAt.Format(time.RFC3339)
	case r.TakenBackAt == nil:
		return "a backup run could not settle it"
	case r.KeptInputs == "":
		return "taken back before the backup of " + r.TakenBackAt.Format(time.RFC3339)
	}
	return "taken back before the backup of " + r.TakenBackAt.Format(time.RFC3339) + "; the replaced settings are kept in " + r.KeptInputs
}

type backupChangeReturnKey struct{}

// withBackupChangeReturn lets the result of the run name what it settled.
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
