package hostdrive

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

const (
	selectionAPIVersion = "stackkit.backup-drive-selection/v1"
	selectionDirectory  = ".stackkit/backup-drive"
	selectionName       = "selection.json"
	requestName         = "copy-requested"
	requestSkipped      = " skipped"
)

// ErrNotSelected reports that the owner chose no drive for the backup yet.
var ErrNotSelected = errors.New("no drive is in use for the backup")

// ErrNotAttached reports that the chosen drive is not connected. That is a
// normal state: people unplug backup drives, and the next run catches up.
var ErrNotAttached = errors.New("the backup drive is not connected")

// ErrCopyRunning reports that another process writes the same copy right now.
var ErrCopyRunning = errors.New("a backup copy is already running")

// Selection is the drive the owner chose for the second copy and what
// happened with it last. It holds no secret.
type Selection struct {
	APIVersion string `json:"apiVersion"`
	UUID       string `json:"uuid"`
	Name       string `json:"name"`
	Label      string `json:"label,omitempty"`
	SizeBytes  int64  `json:"sizeBytes"`
	// BackingID is the disk the drive lies on, empty when that is not proven.
	BackingID     string    `json:"backingId,omitempty"`
	SelectedAt    time.Time `json:"selectedAt"`
	LastCopy      *Copy     `json:"lastCopy,omitempty"`
	LastAttemptAt time.Time `json:"lastAttemptAt,omitzero"`
	// LastError explains the last attempt when it failed.
	LastError string `json:"lastError,omitempty"`
}

// Attached reports whether the drive is connected right now.
func (s Selection) Attached() bool {
	if !safeUUID.MatchString(s.UUID) {
		return false
	}
	_, err := os.Stat("/dev/disk/by-uuid/" + s.UUID)
	return err == nil
}

// LoadSelection returns the chosen drive or ErrNotSelected.
func LoadSelection(workspace string) (Selection, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return Selection{}, err
	}
	defer func() { _ = root.Close() }()
	raw, err := root.ReadFile(path.Join(selectionDirectory, selectionName))
	if errors.Is(err, os.ErrNotExist) {
		return Selection{}, ErrNotSelected
	}
	if err != nil {
		return Selection{}, err
	}
	var selection Selection
	if err := json.Unmarshal(raw, &selection); err != nil || selection.APIVersion != selectionAPIVersion || !safeUUID.MatchString(selection.UUID) {
		return Selection{}, fmt.Errorf("the backup drive record in %s is damaged; choose the drive again", filepath.Join(workspace, filepath.FromSlash(selectionDirectory)))
	}
	return selection, nil
}

// Select makes drive the backup drive. Choosing the same drive again keeps
// what is known about its copy.
func Select(workspace string, drive Drive) (Selection, error) {
	if drive.State != StateReady || !safeUUID.MatchString(drive.UUID) {
		return Selection{}, fmt.Errorf("%s cannot hold the backup: %s", drive.Name, drive.Reason)
	}
	selection := Selection{APIVersion: selectionAPIVersion, UUID: drive.UUID, Name: drive.Name, Label: drive.Label, SizeBytes: drive.SizeBytes, SelectedAt: time.Now().UTC().Truncate(time.Second)}
	if drive.Physical.IndependenceProven {
		selection.BackingID = drive.Physical.ID
	}
	if current, err := LoadSelection(workspace); err == nil && current.UUID == drive.UUID {
		selection.SelectedAt, selection.LastCopy, selection.LastAttemptAt, selection.LastError = current.SelectedAt, current.LastCopy, current.LastAttemptAt, current.LastError
	}
	return selection, saveSelection(workspace, selection)
}

// Deselect stops using the drive. The copy on it stays.
func Deselect(workspace string) error {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.Remove(path.Join(selectionDirectory, selectionName)); errors.Is(err, os.ErrNotExist) {
		return ErrNotSelected
	} else {
		return err
	}
}

// RecordCopy keeps the outcome of one attempt. A failure never replaces the
// last complete copy.
func RecordCopy(workspace string, uuid string, result Copy, copyErr error) (Selection, error) {
	selection, err := LoadSelection(workspace)
	if err != nil {
		return Selection{}, err
	}
	if selection.UUID != uuid {
		return selection, nil // the owner chose another drive meanwhile
	}
	selection.LastAttemptAt = time.Now().UTC().Truncate(time.Second)
	selection.LastError = ""
	if copyErr != nil {
		selection.LastError = copyErr.Error()
	} else {
		selection.LastCopy = &result
	}
	return selection, saveSelection(workspace, selection)
}

// RequestCopy notes that the backup changed. A copy that is already running
// then makes one more pass instead of missing the newest snapshot.
func RequestCopy(workspace string) error { return writeRequest(workspace, "") }

// SkipCopy notes that the backup changed while its drive was not connected, so
// no copy follows until the next run.
func SkipCopy(workspace string) error { return writeRequest(workspace, requestSkipped) }

func writeRequest(workspace, suffix string) error {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	// Renamed into place: a running copy may read it at the same moment.
	target := path.Join(selectionDirectory, requestName)
	if err := root.WriteFile(target+".new", []byte(time.Now().UTC().Format(time.RFC3339Nano)+suffix+"\n"), 0o600); err != nil {
		return err
	}
	return root.Rename(target+".new", target)
}

// CopyRequestedAt returns when the backup last changed, zero when unknown, and
// whether no copy was started for it.
func CopyRequestedAt(workspace string) (requested time.Time, skipped bool) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return time.Time{}, false
	}
	defer func() { _ = root.Close() }()
	raw, err := root.ReadFile(path.Join(selectionDirectory, requestName))
	if err != nil {
		return time.Time{}, false
	}
	stamp, skipped := strings.CutSuffix(strings.TrimSpace(string(raw)), requestSkipped)
	if requested, err = time.Parse(time.RFC3339Nano, stamp); err != nil {
		return time.Time{}, false
	}
	return requested, skipped
}

func saveSelection(workspace string, selection Selection) error {
	raw, err := json.MarshalIndent(selection, "", "  ")
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return writeSmall(root, path.Join(selectionDirectory, selectionName), append(raw, '\n'))
}

// WithLock keeps two processes from writing to the drive at once.
func WithLock(workspace string, execute func() error) error {
	return withLock(workspace, selectionDirectory, execute)
}

// CopyRunning reports whether a copy is being written right now.
func CopyRunning(workspace string) bool {
	return slices.ContainsFunc([]string{selectionDirectory, libraryRecordFolder}, func(directory string) bool {
		if _, err := os.Stat(filepath.Join(workspace, filepath.FromSlash(directory))); err != nil {
			return false // nothing was ever copied, so asking leaves no trace
		}
		return errors.Is(withLock(workspace, directory, func() error { return nil }), ErrCopyRunning)
	})
}

// withLock waits a moment for another holder: asking whether a copy runs holds
// the same lock for an instant.
func withLock(workspace, directory string, execute func() error) error {
	for attempt := 1; ; attempt++ {
		err := tryLock(workspace, directory, execute)
		if attempt == 3 || !errors.Is(err, ErrCopyRunning) {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func tryLock(workspace, directory string, execute func() error) (returnErr error) {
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
	if err := transaction.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	lock, err := transaction.TryAcquireOutputLock(directory)
	if errors.Is(err, confinedfs.ErrOutputLockBusy) {
		return ErrCopyRunning
	}
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, lock.Release()) }()
	return execute()
}
