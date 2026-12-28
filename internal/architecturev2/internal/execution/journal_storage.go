package execution

import (
	"errors"
	"fmt"
	"os"
	"path"
	"runtime"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

func transactionJournalDirectory(transactionID string) (string, error) {
	return transactionJournalDirectoryAt(transactionJournalRoot, transactionID)
}

func transactionJournalDirectoryAt(root, transactionID string) (string, error) {
	if root == "" {
		return "", journalInvalid("journalRoot", root, "non-empty portable control path", nil)
	}
	if !validTransactionID(transactionID) {
		return "", journalInvalid("transactionId", transactionID, "32 lowercase hexadecimal characters", nil)
	}
	return path.Join(root, transactionID), nil
}

func transactionJournalRecordPath(transactionID string, phase transactionPhase) (string, error) {
	return transactionJournalRecordPathAt(transactionJournalRoot, transactionID, phase)
}

func transactionJournalRecordPathAt(root, transactionID string, phase transactionPhase) (string, error) {
	directory, err := transactionJournalDirectoryAt(root, transactionID)
	if err != nil {
		return "", err
	}
	rank, ok := transactionPhaseRanks[phase]
	if !ok {
		return "", journalInvalid("phase", string(phase), "known ordered transaction phase", nil)
	}
	return path.Join(directory, fmt.Sprintf("%03d-%s.json", rank, phase)), nil
}

func readLatestTransactionJournal(workspace *confinedfs.Transaction, expected transactionJournalBinding) (transactionJournal, error) {
	return readLatestTransactionJournalAt(workspace, transactionJournalRoot, expected)
}

func readLatestTransactionJournalAt(workspace *confinedfs.Transaction, journalRoot string, expected transactionJournalBinding) (transactionJournal, error) {
	if workspace == nil {
		return transactionJournal{}, &transactionJournalError{Code: transactionJournalIO, Path: journalRoot, Err: errors.New("held workspace transaction is required")}
	}
	directory, err := transactionJournalDirectoryAt(journalRoot, expected.TransactionID)
	if err != nil {
		return transactionJournal{}, err
	}
	entries, err := workspace.Walk(directory)
	if err != nil {
		return transactionJournal{}, &transactionJournalError{Code: transactionJournalIO, Path: directory, Err: err}
	}
	records := make([]transactionJournal, 0, len(entries))
	for _, entry := range entries {
		if entry.Path == directory {
			if !entry.Info.IsDir() {
				return transactionJournal{}, &transactionRecoveryAmbiguityError{TransactionID: expected.TransactionID, Reason: "journal transaction path is not a directory"}
			}
			continue
		}
		if entry.Info.IsDir() || path.Dir(entry.Path) != directory {
			return transactionJournal{}, &transactionRecoveryAmbiguityError{TransactionID: expected.TransactionID, Reason: "journal transaction directory contains an unexpected nested entry"}
		}
		if strings.HasSuffix(entry.Path, ".pending") {
			return transactionJournal{}, &transactionRecoveryAmbiguityError{TransactionID: expected.TransactionID, Reason: "journal contains an interrupted pending phase record"}
		}
		data, readErr := readJournalRecord0600(workspace, entry.Path)
		if readErr != nil {
			return transactionJournal{}, readErr
		}
		journal, parseErr := parseTransactionJournal(data)
		if parseErr != nil {
			return transactionJournal{}, parseErr
		}
		wantPath, pathErr := transactionJournalRecordPathAt(journalRoot, journal.TransactionID, journal.Phase)
		if pathErr != nil || wantPath != entry.Path {
			return transactionJournal{}, &transactionRecoveryAmbiguityError{TransactionID: expected.TransactionID, Phase: journal.Phase, Reason: "journal phase record name does not match canonical content"}
		}
		if bindingErr := validateTransactionJournalBinding(journal, expected); bindingErr != nil {
			return transactionJournal{}, bindingErr
		}
		records = append(records, journal)
	}
	if len(records) == 0 {
		return transactionJournal{}, &transactionRecoveryAmbiguityError{TransactionID: expected.TransactionID, Reason: "journal contains no completed phase record"}
	}
	sort.Slice(records, func(i, j int) bool {
		return transactionPhaseRanks[records[i].Phase] < transactionPhaseRanks[records[j].Phase]
	})
	if records[0].Phase != transactionPhaseStaged {
		return transactionJournal{}, &transactionRecoveryAmbiguityError{TransactionID: expected.TransactionID, Phase: records[0].Phase, Reason: "journal does not begin at staged"}
	}
	for i := 1; i < len(records); i++ {
		if !validTransactionPhaseTransition(records[i-1].Phase, records[i].Phase, expected.HadPrevious) {
			return transactionJournal{}, &transactionRecoveryAmbiguityError{TransactionID: expected.TransactionID, Phase: records[i].Phase, Reason: "journal phase series contains an invalid transition"}
		}
	}
	return records[len(records)-1], nil
}

func advanceAndWriteTransactionJournal(workspace *confinedfs.Transaction, current *transactionJournal, next transactionPhase) error {
	if current == nil {
		return &transactionJournalError{Code: transactionJournalInvalid, Path: "journal", Err: errors.New("current transaction journal is required")}
	}
	advanced, err := advanceTransactionJournal(*current, next)
	if err != nil {
		return err
	}
	if err := writeTransactionJournal(workspace, current, advanced); err != nil {
		return err
	}
	*current = advanced
	return nil
}

func removeTransactionJournal(workspace *confinedfs.Transaction, binding transactionJournalBinding) error {
	directory, err := transactionJournalDirectory(binding.TransactionID)
	if err != nil {
		return err
	}
	if err := workspace.RemoveTree(directory); err != nil {
		return &transactionJournalError{Code: transactionJournalIO, Path: directory, Err: err}
	}
	if _, err := workspace.SyncDirectory(transactionJournalRoot); err != nil {
		return &transactionJournalError{Code: transactionJournalIO, Path: transactionJournalRoot, Err: fmt.Errorf("sync removed transaction journal metadata: %w", err)}
	}
	return nil
}

func readJournalRecord0600(workspace *confinedfs.Transaction, relative string) ([]byte, error) {
	data, info, err := workspace.ReadStable(relative)
	if err != nil {
		return nil, &transactionJournalError{Code: transactionJournalIO, Path: relative, Err: err}
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != os.FileMode(0o600) {
		return nil, &transactionJournalError{Code: transactionJournalInvalid, Path: relative, Field: "mode", Want: "0600", Got: fmt.Sprintf("%04o", info.Mode().Perm())}
	}
	return data, nil
}
