package architecturev2

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kombifyio/stackkits/contracts/runtimeapply"
	"github.com/kombifyio/stackkits/internal/confinedfs"
)

const (
	// lastApplyNotePath has no .json suffix: every .json file beside it is a
	// record of one Apply, also for an older release.
	lastApplyNotePath = productApplyJournalRoot + "/last-apply"
	// lastApplyNoteMaxBytes holds the names of 200,000 records; an Apply leaves
	// two or three.
	lastApplyNoteMaxBytes = 4 << 20
	// applyRecordMaxDepth bounds the way from an Apply to the runtime operations
	// it journaled, which is one or two steps long.
	applyRecordMaxDepth = 8
	// applyUnstated stands for an Apply this note cannot name.
	applyUnstated = "unstated"
)

// lastApplyNote names the Apply that last began to change this server. Only a
// signed result for exactly this Apply states what the server runs. Before is
// the Apply it replaced, and stands again when this one was rolled back.
//
// Known are the short names of the records that were there when the note was
// written. A release
// that keeps no note leaves a record the note does not know, and with it a
// server nobody stated until the next Apply is complete. A record that is gone
// means nothing.
type lastApplyNote struct {
	RequestDigest string   `json:"requestDigest"`
	Before        string   `json:"before,omitempty"`
	Known         []string `json:"known,omitempty"`
}

// nextApplyNote is the note for an Apply that is about to begin. The caller
// asks before it writes a new record, so that the Apply does not find itself
// among the unknown ones, and stores the note inside the reservation, before
// the Apply may change anything. The runtime operations an Apply journals of
// their own keep no request and get no note.
func nextApplyNote(transaction *confinedfs.Transaction, requestDigest string) ([]byte, error) {
	recoveryPath, err := productApplyRecoveryPath(requestDigest)
	if err != nil {
		return nil, err
	}
	if exists, _, err := transaction.Exists(recoveryPath); err != nil || !exists {
		return nil, err
	}
	note := lastApplyNote{RequestDigest: requestDigest}
	if note.Known, err = applyRecordNames(transaction); err != nil {
		return nil, err
	}
	// A damaged note is replaced: it must not stop the Apply that states anew
	// what the server runs.
	last, lastErr := readLastApplyNote(transaction)
	standing, standingErr := last.standing(transaction)
	switch {
	case lastErr != nil || standingErr != nil:
		note.Before = applyUnstated
	case last.RequestDigest == requestDigest && standing != applyUnstated:
		note.Before = last.Before
	default:
		note.Before = standing
	}
	data, err := json.Marshal(note)
	if err == nil && len(data) > lastApplyNoteMaxBytes {
		// Without the list every other record is unknown: the Apply goes on, and
		// nobody takes the server for stated.
		note.Known = nil
		data, err = json.Marshal(note)
	}
	return data, err
}

func (j *ProductApplyFileJournal) writeLastApplyNote(note []byte) error {
	if note == nil {
		return nil
	}
	return j.writeProductApplyCanonical(lastApplyNotePath, note)
}

func readLastApplyNote(transaction *confinedfs.Transaction) (lastApplyNote, error) {
	if exists, _, err := transaction.Exists(lastApplyNotePath); err != nil || !exists {
		return lastApplyNote{}, err
	}
	var note lastApplyNote
	data, _, err := transaction.ReadStableBounded(lastApplyNotePath, lastApplyNoteMaxBytes)
	if err != nil {
		return lastApplyNote{}, fmt.Errorf("read the note of the last Apply: %w", err)
	}
	if json.Unmarshal(data, &note) != nil || !validProductApplyDigest(note.RequestDigest) ||
		note.Before != "" && note.Before != applyUnstated && !validProductApplyDigest(note.Before) {
		return lastApplyNote{}, errors.New("the note of the last Apply is unreadable")
	}
	return note, nil
}

// standing is the Apply whose changes are on this server: the noted one, or the
// one before it after a rollback. It is applyUnstated when a record is there
// that the note does not know, and empty when no Apply was noted.
func (n lastApplyNote) standing(transaction *confinedfs.Transaction) (string, error) {
	if n.RequestDigest == "" {
		return "", nil
	}
	known := map[string]bool{}
	for _, name := range n.Known {
		known[name] = true
	}
	// The noted Apply's own records are the request and, step by step, the
	// runtime operations it journaled.
	var own func(digest string, depth int) (runtimeapply.OperationState, error)
	own = func(digest string, depth int) (runtimeapply.OperationState, error) {
		if depth > applyRecordMaxDepth {
			return "", errors.New("the records of the last Apply name each other without end")
		}
		recordPath, _, err := productApplyJournalPaths(digest)
		if err != nil {
			return "", err
		}
		if exists, _, err := transaction.Exists(recordPath); err != nil || !exists {
			return "", err
		}
		record, err := readProductApplyRecord(transaction, recordPath)
		if err != nil {
			return "", err
		}
		known[applyRecordName(recordPath)] = true
		for _, step := range record.steps {
			if _, err := own(step, depth+1); err != nil {
				return "", err
			}
		}
		return record.state, nil
	}
	state, err := own(n.RequestDigest, 1)
	if err != nil {
		return "", err
	}
	names, err := applyRecordNames(transaction)
	if err != nil {
		return "", err
	}
	for _, name := range names {
		if !known[name] {
			return applyUnstated, nil
		}
	}
	if state == runtimeapply.OperationCompensated {
		return n.Before, nil
	}
	return n.RequestDigest, nil
}
