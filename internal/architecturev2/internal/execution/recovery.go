package execution

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

// RecoverInterruptedOutputs ends every generation that was cut off, for example
// by a power cut, between moving the old output away and verifying the new one.
// Nobody may be there to do it by hand. The old output goes back to its place,
// compared with the digest recorded before it was moved; a generation that was
// already verified keeps its new output. A file that fits neither is left where
// it is, and the admission check refuses as before.
func RecoverInterruptedOutputs(workspace *confinedfs.Transaction) error {
	ids, err := interruptedTransactions(workspace)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := recoverInterruptedOutput(workspace, id); err != nil {
			return wrap(ErrTransactionRecovery, displayPath(workspace, transactionJournalRoot+"/"+id), "restore the output of an interrupted generation", err)
		}
	}
	return nil
}

func interruptedTransactions(workspace *confinedfs.Transaction) ([]string, error) {
	exists, _, err := workspace.Exists(transactionJournalRoot)
	if err != nil || !exists {
		return nil, err
	}
	entries, err := workspace.Walk(transactionJournalRoot)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		if id := path.Base(entry.Path); entry.Info.IsDir() && path.Dir(entry.Path) == transactionJournalRoot && validTransactionID(id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func recoverInterruptedOutput(workspace *confinedfs.Transaction, id string) (returnErr error) {
	stagedPath, err := transactionJournalRecordPath(id, transactionPhaseStaged)
	if err != nil {
		return err
	}
	stagedExists, _, err := workspace.Exists(stagedPath)
	if err != nil {
		return err
	}
	if !stagedExists {
		return dropUnstartedTransaction(workspace, id)
	}
	data, err := readJournalRecord0600(workspace, stagedPath)
	if err != nil {
		return err
	}
	staged, err := parseTransactionJournal(data)
	if err != nil {
		return err
	}
	if staged.TransactionID != id || staged.Phase != transactionPhaseStaged {
		return &transactionRecoveryAmbiguityError{TransactionID: id, Reason: "staged journal identity does not match its control directory"}
	}
	lock, err := workspace.TryAcquireOutputLock(staged.OutputRoot)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, lock.Release()) }()
	if err := dropPendingRecords(workspace, id); err != nil {
		return err
	}
	journal, err := readLatestTransactionJournal(workspace, staged.binding())
	if err != nil {
		return err
	}
	switch journal.Phase {
	case transactionPhaseComplete:
		return removeTransactionJournal(workspace, journal.binding())
	case transactionPhaseCommitCleanupIntent, transactionPhaseRollbackCleanupIntent:
		return finishManagedOutputTransaction(workspace, journal.StageContainer, &journal, removeSafeTree)
	case transactionPhaseRollbackIntent, transactionPhaseRollbackComplete:
	default:
		if err := advanceAndWriteTransactionJournal(workspace, &journal, transactionPhaseRollbackIntent); err != nil {
			return err
		}
	}
	if journal.Phase == transactionPhaseRollbackIntent {
		if err := restorePreviousOutput(workspace, journal); err != nil {
			return err
		}
		if err := advanceAndWriteTransactionJournal(workspace, &journal, transactionPhaseRollbackComplete); err != nil {
			return err
		}
	}
	if err := advanceAndWriteTransactionJournal(workspace, &journal, transactionPhaseRollbackCleanupIntent); err != nil {
		return err
	}
	return finishManagedOutputTransaction(workspace, journal.StageContainer, &journal, removeSafeTree)
}

// restorePreviousOutput brings the output back that stood before the cut-off
// generation, wherever that left it.
func restorePreviousOutput(workspace *confinedfs.Transaction, journal transactionJournal) error {
	standing, _, err := workspace.Exists(journal.OutputRoot)
	if err != nil {
		return err
	}
	if !journal.HadPrevious {
		return discardUnverifiedOutput(workspace, journal, standing)
	}
	saved, _, err := workspace.Exists(journal.BackupRoot)
	if err != nil {
		return err
	}
	if !saved {
		// It was not moved yet, or an earlier restore already put it back.
		return requireManagedTreeDigest(workspace, journal.OutputRoot, journal.PreviousRootDigest)
	}
	if err := requireManagedTreeDigest(workspace, journal.BackupRoot, journal.PreviousRootDigest); err != nil {
		return err
	}
	if standing {
		digest, err := managedTreeDigest(workspace, journal.OutputRoot)
		if err != nil {
			return err
		}
		if digest == journal.PreviousRootDigest {
			return nil // the output is back already; only the saved copy is left
		}
		if err := takeStagedOutputAway(workspace, journal, digest); err != nil {
			return err
		}
	}
	if err := moveOutput(workspace, journal.BackupRoot, journal.OutputRoot); err != nil {
		return err
	}
	return requireManagedTreeDigest(workspace, journal.OutputRoot, journal.PreviousRootDigest)
}

// takeStagedOutputAway moves the standing output aside, where the cleanup
// deletes it, only if it is exactly the tree this generation put there.
func takeStagedOutputAway(workspace *confinedfs.Transaction, journal transactionJournal, digest string) error {
	if digest != journal.StagedRootDigest {
		return &transactionRecoveryAmbiguityError{TransactionID: journal.TransactionID, Phase: journal.Phase, Reason: "the standing output is neither the previous one nor the one this generation put there"}
	}
	return moveOutput(workspace, journal.OutputRoot, journal.FailedRoot)
}

// discardUnverifiedOutput takes a first output away only if this generation put
// it there, which its empty place in the staging tree and its content show.
func discardUnverifiedOutput(workspace *confinedfs.Transaction, journal transactionJournal, standing bool) error {
	waiting, _, err := workspace.Exists(path.Join(journal.StageContainer, journal.OutputRoot))
	if err != nil || waiting || !standing {
		return err
	}
	digest, err := managedTreeDigest(workspace, journal.OutputRoot)
	if err != nil {
		return err
	}
	return takeStagedOutputAway(workspace, journal, digest)
}

func moveOutput(workspace *confinedfs.Transaction, from, to string) error {
	if err := inspectManagedTree(workspace, from); err != nil {
		return err
	}
	moved, err := workspace.RenameHeld(from, to)
	if moved {
		err = errors.Join(err, syncRenameParents(workspace, from, to))
	}
	if err == nil && !moved {
		err = errors.New("the held rename moved nothing")
	}
	if err != nil {
		return fmt.Errorf("move %s: %w", displayPath(workspace, from), err)
	}
	return nil
}

// dropUnstartedTransaction removes a journal without its first record. Either
// that record was never finished, so nothing was moved, or the removal of a
// finished journal was cut off. Saved output means neither.
func dropUnstartedTransaction(workspace *confinedfs.Transaction, id string) error {
	container := transactionStagePrefix + id
	for _, prefix := range []string{transactionBackupPrefix, transactionFailedPrefix} {
		if exists, _, err := workspace.Exists(path.Join(container, prefix+id)); err != nil || exists {
			return errors.Join(err, &transactionRecoveryAmbiguityError{TransactionID: id, Reason: "saved output has no journal"})
		}
	}
	if err := removeSafeTree(workspace, container); err != nil {
		return err
	}
	directory, err := transactionJournalDirectory(id)
	if err != nil {
		return err
	}
	if err := workspace.RemoveTree(directory); err != nil {
		return err
	}
	_, err = workspace.SyncDirectory(transactionJournalRoot)
	return err
}

// dropPendingRecords removes phase records that were cut off while they were
// written. The phase they name was never reached.
func dropPendingRecords(workspace *confinedfs.Transaction, id string) error {
	directory, err := transactionJournalDirectory(id)
	if err != nil {
		return err
	}
	entries, err := workspace.Walk(directory)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.Info.IsDir() && path.Dir(entry.Path) == directory && strings.HasSuffix(entry.Path, ".pending") {
			if err := workspace.RemoveRegularFile(entry.Path, entry.Info); err != nil {
				return err
			}
		}
	}
	return nil
}
