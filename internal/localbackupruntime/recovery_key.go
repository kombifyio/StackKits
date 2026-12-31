package localbackupruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

const (
	recoveryKeyCheckAPI      = "stackkit.owner-recovery-key-check/v1"
	recoveryKeyCheckFolder   = ".stackkit/backups"
	recoveryKeyCheckPath     = recoveryKeyCheckFolder + "/owner-recovery-key-check.json"
	recoveryKeyCheckMaxBytes = 16 << 10

	// RecoveryKeyEntered: the owner entered the saved key at this server.
	RecoveryKeyEntered = "entered"
	// RecoveryKeyOtherDisk: the key was read from a disk that holds none of the data.
	RecoveryKeyOtherDisk = "other-disk"
)

var (
	// ErrRecoveryKeyWrong is the one answer to a key that does not open the copies.
	ErrRecoveryKeyWrong = errors.New("this recovery key does not open the copies of this server")
	// ErrRecoveryKeyNotIndependent refuses a key that would be lost with the server.
	ErrRecoveryKeyNotIndependent = errors.New("this file is not confirmed to be on another disk than the server's data; enter the key you saved elsewhere instead")
	// ErrRecoveryKeyBesideCopies refuses a key that whoever finds the drive gets too.
	ErrRecoveryKeyBesideCopies = errors.New("this file is not confirmed to be apart from the drive with the backup copies; keep the recovery key somewhere else")
	errRecoveryKeyCheckInvalid = errors.New("the record of the recovery key check is damaged; check the key again")
)

// RecoveryKeyCheck records that the owner re-read the separately saved recovery
// key and that it opened this server's sealed repository key. It holds neither
// key. SetupID names the public half, so a replaced key ends the proof.
type RecoveryKeyCheck struct {
	APIVersion string                                  `json:"apiVersion"`
	SetupID    string                                  `json:"setupId"`
	ReadFrom   string                                  `json:"readFrom"`
	VerifiedAt time.Time                               `json:"verifiedAt"`
	Signature  localevidence.OwnerPolicyStateSignature `json:"signature"`
}

func (check RecoveryKeyCheck) signingBytes() ([]byte, error) {
	check.Signature = localevidence.OwnerPolicyStateSignature{}
	return json.Marshal(check)
}

// RequireIndependentRecoveryKeyFile admits only a file whose disk is known and
// holds none of the server's data. A key below a backup source would also travel
// in the copies it is meant to open.
func RequireIndependentRecoveryKeyFile(workspace string, policy localbackuppolicy.Policy, path string) error {
	file, err := filepath.EvalSymlinks(path)
	if err != nil {
		return errors.New("the recovery key file cannot be read")
	}
	if file, err = filepath.Abs(file); err != nil {
		return err
	}
	places := append([]string{workspace}, sourcePaths(policy, nil)...)
	for _, place := range append(places, policy.SourceProjection().HostPath) {
		if resolved, err := filepath.EvalSymlinks(place); err == nil {
			place = resolved
		}
		if relative, err := filepath.Rel(place, file); err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return ErrRecoveryKeyNotIndependent
		}
	}
	if diskMatch(places, file) != IndependenceConfirmed {
		return ErrRecoveryKeyNotIndependent
	}
	switch selection, err := hostdrive.LoadSelection(workspace); {
	case errors.Is(err, hostdrive.ErrNotSelected):
		return nil
	case err != nil:
		return err
	case driveMatch([]string{file}, selection.UUID) != IndependenceConfirmed:
		return ErrRecoveryKeyBesideCopies
	}
	return nil
}

// CheckOwnerRecoveryKey challenges the saved key locally: this server's
// repository key is sealed exactly as for the copies, and the saved key has to
// open it again. Nothing leaves the server and the key is never written.
func CheckOwnerRecoveryKey(workspace string, saved age.Identity, readFrom string, now time.Time) (RecoveryKeyCheck, error) {
	if saved == nil || (readFrom != RecoveryKeyEntered && readFrom != RecoveryKeyOtherDisk) {
		return RecoveryKeyCheck{}, errors.New("the saved recovery key is required")
	}
	recipient, err := identity.RecoveryRecipient(workspace)
	if err != nil {
		return RecoveryKeyCheck{}, err
	}
	_, passphrase, err := backupcustody.Load(workspace)
	if err != nil {
		return RecoveryKeyCheck{}, fmt.Errorf("read the backup key of this server: %w", err)
	}
	defer backupcustody.Clear(passphrase)
	sealed, err := hostdrive.SealKey(recipient, passphrase)
	if err != nil {
		return RecoveryKeyCheck{}, err
	}
	opened, err := hostdrive.OpenSealedKey(sealed, saved)
	defer backupcustody.Clear(opened)
	if err != nil || !bytes.Equal(opened, passphrase) {
		return RecoveryKeyCheck{}, ErrRecoveryKeyWrong
	}
	check := RecoveryKeyCheck{APIVersion: recoveryKeyCheckAPI, SetupID: identity.RecoverySetupID(recipient.String()), ReadFrom: readFrom, VerifiedAt: now.UTC().Truncate(time.Second)}
	raw, err := check.signingBytes()
	if err != nil {
		return RecoveryKeyCheck{}, err
	}
	if check.Signature, err = localevidence.SignLocalPolicyState(workspace, raw); err != nil {
		return RecoveryKeyCheck{}, err
	}
	return check, writeRecoveryKeyCheck(workspace, check)
}

func writeRecoveryKeyCheck(workspace string, check RecoveryKeyCheck) error {
	raw, err := json.Marshal(check)
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	err = transaction.MkdirAll(recoveryKeyCheckFolder, 0o700)
	if err = errors.Join(err, transaction.Close()); err != nil {
		return err
	}
	view, err := root.View(".")
	if err != nil {
		return err
	}
	result, err := view.WriteAtomic0600(recoveryKeyCheckPath, raw)
	if err != nil {
		return err
	}
	if !result.Installed || !result.FileSynced {
		return errors.New("the recovery key check was not stored durably")
	}
	return nil
}

func loadRecoveryKeyCheck(workspace string) (RecoveryKeyCheck, error) {
	raw, err := readWorkspaceFile(workspace, recoveryKeyCheckPath, recoveryKeyCheckMaxBytes)
	if err != nil {
		return RecoveryKeyCheck{}, err
	}
	var check RecoveryKeyCheck
	if json.Unmarshal(raw, &check) != nil || check.APIVersion != recoveryKeyCheckAPI || check.VerifiedAt.IsZero() {
		return RecoveryKeyCheck{}, errRecoveryKeyCheckInvalid
	}
	signed, err := check.signingBytes()
	if err != nil || localevidence.VerifyLocalPolicyState(workspace, signed, check.Signature) != nil {
		return RecoveryKeyCheck{}, errRecoveryKeyCheckInvalid
	}
	return check, nil
}

func readWorkspaceFile(workspace, relative string, limit int64) ([]byte, error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer func() { _ = transaction.Close() }()
	raw, _, err := transaction.ReadStableBounded(relative, limit)
	return raw, err
}

// OwnerKeyState is what is proven about the owner's recovery key.
type OwnerKeyState struct {
	// State: verified, not-verified, replaced, not-configured or unreadable.
	State      string     `json:"state"`
	VerifiedAt *time.Time `json:"verifiedAt,omitempty"`
	ReadFrom   string     `json:"readFrom,omitempty"`
	Next       string     `json:"next,omitempty"`

	setupID string
}

func readOwnerKeyState(workspace string, now time.Time) OwnerKeyState {
	const check = "stackkit backup recovery-key verify --owner-approve"
	recipient, err := identity.RecoveryRecipient(workspace)
	if errors.Is(err, identity.ErrRecoveryNotConfigured) {
		return OwnerKeyState{State: "not-configured", Next: "stackkit break-glass setup --owner-approve"}
	}
	if err != nil {
		return OwnerKeyState{State: "unreadable"}
	}
	state := OwnerKeyState{State: "not-verified", Next: check, setupID: identity.RecoverySetupID(recipient.String())}
	record, err := loadRecoveryKeyCheck(workspace)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return state
	case err != nil || record.VerifiedAt.After(now):
		state.State = "unreadable"
		return state
	case record.SetupID != state.setupID:
		state.State = "replaced"
		return state
	}
	state.State, state.Next, state.VerifiedAt, state.ReadFrom = "verified", "", &record.VerifiedAt, record.ReadFrom
	return state
}
