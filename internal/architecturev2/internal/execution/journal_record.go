package execution

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// transactionJournal is the complete, non-secret recovery authority for one
// managed-output swap. Every field is emitted in every phase. There are no
// timestamps or process-local identities: the caller-provided transaction ID
// and content digests are the only identities that survive a process crash.
type transactionJournal struct {
	Version            string `json:"version"`
	TransactionID      string `json:"transactionId"`
	OutputRoot         string `json:"outputRoot"`
	StageContainer     string `json:"stageContainer"`
	BackupRoot         string `json:"backupRoot"`
	FailedRoot         string `json:"failedRoot"`
	PlanDigest         string `json:"planDigest"`
	ManifestDigest     string `json:"manifestDigest"`
	ReceiptDigest      string `json:"receiptDigest"`
	PreviousRootDigest string `json:"previousRootDigest"`
	// StagedRootDigest is the identity of the whole tree this generation puts in
	// place. Journals of older versions do not carry it.
	StagedRootDigest string           `json:"stagedRootDigest,omitempty"`
	HadPrevious      bool             `json:"hadPrevious"`
	Phase            transactionPhase `json:"phase"`
}

// transactionJournalBinding is the immutable part of a journal. Keeping it a
// separate type makes caller-supplied expectations mandatory when a persisted
// record is read back; a self-consistent forged journal is not accepted merely
// because its JSON validates in isolation.
type transactionJournalBinding struct {
	TransactionID      string
	OutputRoot         string
	StageContainer     string
	BackupRoot         string
	FailedRoot         string
	PlanDigest         string
	ManifestDigest     string
	ReceiptDigest      string
	PreviousRootDigest string
	StagedRootDigest   string
	HadPrevious        bool
}

type transactionJournalErrorCode string

const (
	transactionJournalInvalid transactionJournalErrorCode = "journal-invalid"
	transactionJournalDrift   transactionJournalErrorCode = "journal-binding-drift"
	transactionJournalIO      transactionJournalErrorCode = "journal-io"
)

type transactionJournalError struct {
	Code  transactionJournalErrorCode
	Path  string
	Field string
	Want  string
	Got   string
	Err   error
}

func (e *transactionJournalError) Error() string {
	if e == nil {
		return ""
	}
	location := e.Path
	if e.Field != "" {
		if location != "" {
			location += "."
		}
		location += e.Field
	}
	message := string(e.Code)
	if location != "" {
		message += " at " + location
	}
	if e.Want != "" || e.Got != "" {
		message += fmt.Sprintf(": want %q, got %q", e.Want, e.Got)
	}
	if e.Err != nil {
		message += ": " + e.Err.Error()
	}
	return message
}

func (e *transactionJournalError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func newTransactionJournal(binding transactionJournalBinding, phase transactionPhase) (transactionJournal, error) {
	journal := transactionJournal{
		Version:            transactionJournalVersion,
		TransactionID:      binding.TransactionID,
		OutputRoot:         binding.OutputRoot,
		StageContainer:     binding.StageContainer,
		BackupRoot:         binding.BackupRoot,
		FailedRoot:         binding.FailedRoot,
		PlanDigest:         binding.PlanDigest,
		ManifestDigest:     binding.ManifestDigest,
		ReceiptDigest:      binding.ReceiptDigest,
		PreviousRootDigest: binding.PreviousRootDigest,
		StagedRootDigest:   binding.StagedRootDigest,
		HadPrevious:        binding.HadPrevious,
		Phase:              phase,
	}
	if err := validateTransactionJournal(journal); err != nil {
		return transactionJournal{}, err
	}
	return journal, nil
}

// transactionBindingForStage derives every transaction-owned name from the
// random transaction ID already contained in CreatePrivateDirectory's stage
// name. Callers cannot independently choose backup or failed-output paths.
func transactionBindingForStage(stageContainer, outputRoot, planDigest, manifestDigest, receiptDigest, previousRootDigest string, hadPrevious bool) (transactionJournalBinding, error) {
	transactionID, err := transactionIDFromStageContainer(stageContainer)
	if err != nil {
		return transactionJournalBinding{}, err
	}
	binding := transactionJournalBinding{
		TransactionID:      transactionID,
		OutputRoot:         outputRoot,
		StageContainer:     stageContainer,
		BackupRoot:         path.Join(stageContainer, transactionBackupPrefix+transactionID),
		FailedRoot:         path.Join(stageContainer, transactionFailedPrefix+transactionID),
		PlanDigest:         planDigest,
		ManifestDigest:     manifestDigest,
		ReceiptDigest:      receiptDigest,
		PreviousRootDigest: previousRootDigest,
		HadPrevious:        hadPrevious,
	}
	journal, err := newTransactionJournal(binding, transactionPhaseStaged)
	if err != nil {
		return transactionJournalBinding{}, err
	}
	return journal.binding(), nil
}

func transactionIDFromStageContainer(stageContainer string) (string, error) {
	if _, err := validatePortablePath(stageContainer); err != nil {
		return "", journalInvalid("stageContainer", stageContainer, "canonical transaction stage container", err)
	}
	if path.Dir(stageContainer) != "." || !strings.HasPrefix(stageContainer, transactionStagePrefix) {
		return "", journalInvalid("stageContainer", stageContainer, transactionStagePrefix+"<transaction-id>", nil)
	}
	transactionID := strings.TrimPrefix(stageContainer, transactionStagePrefix)
	if !validTransactionID(transactionID) {
		return "", journalInvalid("transactionId", transactionID, "32 lowercase hexadecimal characters", nil)
	}
	return transactionID, nil
}

func (j transactionJournal) binding() transactionJournalBinding {
	return transactionJournalBinding{
		TransactionID:      j.TransactionID,
		OutputRoot:         j.OutputRoot,
		StageContainer:     j.StageContainer,
		BackupRoot:         j.BackupRoot,
		FailedRoot:         j.FailedRoot,
		PlanDigest:         j.PlanDigest,
		ManifestDigest:     j.ManifestDigest,
		ReceiptDigest:      j.ReceiptDigest,
		PreviousRootDigest: j.PreviousRootDigest,
		StagedRootDigest:   j.StagedRootDigest,
		HadPrevious:        j.HadPrevious,
	}
}

func (j transactionJournal) marshalCanonical() ([]byte, error) {
	if err := validateTransactionJournal(j); err != nil {
		return nil, err
	}
	data, err := resolvedplan.CanonicalJSON(j)
	if err != nil {
		return nil, &transactionJournalError{Code: transactionJournalInvalid, Path: "journal", Err: err}
	}
	return data, nil
}

func parseTransactionJournal(data []byte) (transactionJournal, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var journal transactionJournal
	if err := decoder.Decode(&journal); err != nil {
		return transactionJournal{}, &transactionJournalError{Code: transactionJournalInvalid, Path: "journal", Err: err}
	}
	if err := requireJSONEOF(decoder); err != nil {
		return transactionJournal{}, &transactionJournalError{Code: transactionJournalInvalid, Path: "journal", Err: err}
	}
	canonical, err := journal.marshalCanonical()
	if err != nil {
		return transactionJournal{}, err
	}
	if !bytes.Equal(data, canonical) {
		return transactionJournal{}, &transactionJournalError{Code: transactionJournalInvalid, Path: "journal", Err: errors.New("journal is not byte-for-byte canonical JSON")}
	}
	return journal, nil
}

func requireJSONEOF(decoder *json.Decoder) error {
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("journal contains more than one JSON value")
		}
		return fmt.Errorf("decode trailing journal data: %w", err)
	}
	return nil
}

func validateTransactionJournalBinding(j transactionJournal, expected transactionJournalBinding) error {
	if err := validateTransactionJournal(j); err != nil {
		return err
	}
	actual := j.binding()
	checks := []struct {
		field string
		want  string
		got   string
	}{
		{"transactionId", expected.TransactionID, actual.TransactionID},
		{"outputRoot", expected.OutputRoot, actual.OutputRoot},
		{"stageContainer", expected.StageContainer, actual.StageContainer},
		{"backupRoot", expected.BackupRoot, actual.BackupRoot},
		{"failedRoot", expected.FailedRoot, actual.FailedRoot},
		{"planDigest", expected.PlanDigest, actual.PlanDigest},
		{"manifestDigest", expected.ManifestDigest, actual.ManifestDigest},
		{"receiptDigest", expected.ReceiptDigest, actual.ReceiptDigest},
		{"previousRootDigest", expected.PreviousRootDigest, actual.PreviousRootDigest},
		{"stagedRootDigest", expected.StagedRootDigest, actual.StagedRootDigest},
	}
	for _, check := range checks {
		if check.want != check.got {
			return &transactionJournalError{Code: transactionJournalDrift, Path: "journal", Field: check.field, Want: check.want, Got: check.got}
		}
	}
	if expected.HadPrevious != actual.HadPrevious {
		return &transactionJournalError{Code: transactionJournalDrift, Path: "journal", Field: "hadPrevious", Want: fmt.Sprint(expected.HadPrevious), Got: fmt.Sprint(actual.HadPrevious)}
	}
	return nil
}

func validTransactionID(value string) bool {
	if len(value) != transactionIDHexLength {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == transactionIDHexLength/2 && value == strings.ToLower(value)
}

func validJournalDigest(value string) bool {
	if len(value) != len("sha256:")+sha256.Size*2 || !strings.HasPrefix(value, "sha256:") || value != strings.ToLower(value) {
		return false
	}
	decoded, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil && len(decoded) == sha256.Size
}

func journalInvalid(field, got, want string, err error) error {
	return &transactionJournalError{Code: transactionJournalInvalid, Path: "journal", Field: field, Want: want, Got: got, Err: err}
}
