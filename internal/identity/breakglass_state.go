package identity

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"path"
	"time"

	"filippo.io/age"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

type recoveryCodeRecord struct {
	Verifier   string     `json:"verifier"`
	IssuedAt   time.Time  `json:"issuedAt"`
	ConsumedAt *time.Time `json:"consumedAt,omitempty"`
	// CancelledBy are the devices that cancelled another device's recovery
	// under this code.
	CancelledBy []string `json:"cancelledBy,omitempty"`
}

type recoveryState struct {
	Schema       string    `json:"schema"`
	Recipient    string    `json:"recipient"`
	ConfiguredAt time.Time `json:"configuredAt"`
	// SetAuthKey authenticates the sets this Authority writes. It is derived
	// one-way from the recovery key and cannot decrypt a set (bundle.go).
	SetAuthKey []byte             `json:"setAuthKey"`
	Code       recoveryCodeRecord `json:"code"`
	Pending    *RecoveryRequest   `json:"pending,omitempty"`
	// DeviceFailures is only read, so that the recovery of a home with a wrong
	// code on record survives its update. The notices count them per device now.
	DeviceFailures []time.Time      `json:"deviceFailures,omitempty"`
	Notices        []RecoveryNotice `json:"notices"`
	// LastSet records the last recovery set written (its time and identity
	// origin); it holds no secret.
	LastSet *recoverySetRecord `json:"lastSet,omitempty"`
	// AcknowledgementRequired marks a recovery whose Owner has to confirm that
	// key and code are stored offline; AcknowledgedAt is that confirmation. A
	// state without the mark predates the confirmation.
	AcknowledgementRequired bool       `json:"acknowledgementRequired,omitempty"`
	AcknowledgedAt          *time.Time `json:"acknowledgedAt,omitempty"`
	// ConfirmationDigest is set by a sealed setup: the digest of the token
	// inside its envelope.
	ConfirmationDigest string `json:"confirmationDigest,omitempty"`
}

// awaitsBrowser: a sealed setup the Owner has not confirmed.
func (s *recoveryState) awaitsBrowser() bool {
	return s.ConfirmationDigest != "" && s.AcknowledgedAt == nil
}

type recoverySetRecord struct {
	WrittenAt      time.Time `json:"writtenAt"`
	IdentityOrigin string    `json:"identityOrigin"`
	Verification   string    `json:"verification,omitempty"`
	OffServerCopy  bool      `json:"offServerCopy,omitempty"`
}

// updateRecoveryState runs one read-modify-write of the recovery state under
// a cross-process lock. Without create, a missing state is
// ErrRecoveryNotConfigured. A refusal (ErrRecoveryDenied) still writes what
// the mutation recorded: the device failure count and the rejection notice.
func updateRecoveryState(root string, create bool, mutate func(*recoveryState, bool) error) error {
	release, err := localevidence.AcquireCustodyLock(root, recoveryStatePath, 201)
	if err != nil {
		return err
	}
	defer release()
	state, err := loadRecoveryState(root)
	exists := err == nil
	switch {
	case errors.Is(err, fs.ErrNotExist) && create:
		state = recoveryState{Schema: recoveryStateSchema, Notices: []RecoveryNotice{}}
	case errors.Is(err, fs.ErrNotExist):
		return ErrRecoveryNotConfigured
	case err != nil:
		return err
	}
	before, _ := json.Marshal(state)
	mutateErr := mutate(&state, exists)
	if mutateErr == nil || errors.Is(mutateErr, ErrRecoveryDenied) && recoveryStateChanged(before, state) {
		if writeErr := writeRecoveryState(root, state); writeErr != nil {
			return writeErr
		}
	}
	return mutateErr
}

// recoveryStateChanged reports whether a refused device call recorded a
// rejection (failure count and notice) that must persist.
func recoveryStateChanged(before []byte, state recoveryState) bool {
	after, err := json.Marshal(state)
	return err == nil && !bytes.Equal(before, after)
}

func loadRecoveryState(root string) (recoveryState, error) {
	var state recoveryState
	raw, err := readHomePrivate(root, recoveryStatePath, recoveryStateMaxBytes)
	if err != nil {
		return state, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&state) != nil || decoder.Decode(new(any)) != io.EOF || state.Schema != recoveryStateSchema {
		return state, errors.New("identity: unreadable recovery state")
	}
	if _, err := age.ParseHybridRecipient(state.Recipient); err != nil || state.Code.Verifier == "" || len(state.SetAuthKey) != sha256.Size {
		return state, errors.New("identity: unreadable recovery state")
	}
	return state, nil
}

func writeRecoveryState(root string, state recoveryState) error {
	state.Schema = recoveryStateSchema
	if state.Notices == nil {
		state.Notices = []RecoveryNotice{}
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	// The state file is the only commit. A write that reports an error after it
	// replaced the file did commit, so what is on disk decides: callers undo
	// their part exactly when the old state is still in force.
	if err := writeHomePrivate(root, recoveryStatePath, raw, false); err != nil {
		if stored, readErr := readHomePrivate(root, recoveryStatePath, recoveryStateMaxBytes); readErr != nil || !bytes.Equal(stored, raw) {
			return err
		}
		slog.Warn("the recovery state was committed, but the disk did not confirm the write", "error", err)
	}
	// The notices are a copy for the Hub. Failing to publish them undoes
	// nothing: the status reports it (NoticesUnpublished), and the next recovery
	// change or the identity signer publishes them (keepRecoveryNoticesPublished).
	if err := writeRecoveryNoticeProjection(root, state.Notices); err != nil {
		slog.Warn("the recovery change is committed, but its notices are not published yet", "error", err)
	}
	if err := publishRecoveryRecipient(root, state); err != nil {
		slog.Warn("the recovery change is committed, but joined servers do not learn the key yet", "error", err)
	}
	// The command runs as root, the identity signer that serves a recovery and
	// the server's Hub as the owner of the workspace.
	if err := localevidence.HandCoreCustodyToWorkspaceOwner(root, path.Dir(recoveryStatePath), path.Dir(homeVerifierStatePath)); err != nil {
		return fmt.Errorf("identity: give the recovery state to the owner of the homelab: %w", err)
	}
	return nil
}
