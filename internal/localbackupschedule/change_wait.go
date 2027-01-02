package localbackupschedule

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

const (
	changeWaitPath = ".stackkit/backups/schedule/change-wait.json"
	// changeWaitTries is how often a due backup waits in vain for the end of a
	// running change. systemd does not count that: its limit is per hour, and one
	// such try takes longer.
	changeWaitTries = 3
	// changeWaitGap separates two series of tries. Those of one series follow
	// each other within minutes, the wait of the next one not included.
	changeWaitGap = 3 * time.Hour
)

// ChangeWait counts the runs of the timer that waited in vain for the end of a
// running change. It is a file of its own, because the change holds the lock of
// the signed schedule. It decides nothing about a backup.
type ChangeWait struct {
	// Slot is the backup that was due when the last try began.
	Slot    time.Time `json:"slot"`
	Tries   int       `json:"tries"`
	TriedAt time.Time `json:"triedAt"`
	// GaveUpAt is when the tries last ended without a backup.
	GaveUpAt *time.Time `json:"gaveUpAt,omitempty"`
}

// GaveUp says that the backup that is due now was already tried as often as it
// is while one change runs. The next slot begins anew.
func (w ChangeWait) GaveUp(workspace string) bool {
	return w.Tries >= changeWaitTries && !DueSlot(workspace).After(w.Slot)
}

// LoadChangeWait returns the zero value when no run waited in vain, or when that
// cannot be read.
func LoadChangeWait(workspace string) ChangeWait {
	raw, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(changeWaitPath)))
	var wait ChangeWait
	if err != nil || json.Unmarshal(raw, &wait) != nil {
		return ChangeWait{}
	}
	return wait
}

// WaitedInVain records one more try for slot, the backup that was due when it
// began, and says whether it was the last one. A backup that became due during
// the wait has tries of its own.
func WaitedInVain(workspace string, slot time.Time) (gaveUp bool, err error) {
	wait, now := LoadChangeWait(workspace), time.Now().UTC()
	if wait.Tries >= changeWaitTries && slot.After(wait.Slot) || now.Sub(wait.TriedAt) > changeWaitGap {
		wait.Tries = 0
	}
	wait.Slot, wait.TriedAt, wait.Tries = slot, now, wait.Tries+1
	if gaveUp = wait.Tries >= changeWaitTries; gaveUp {
		wait.GaveUpAt = &now
	}
	return gaveUp, storeChangeWait(workspace, wait)
}

// forgetChangeWait lets the next run wait anew. That a backup was given up stays
// on record until one succeeds.
func forgetChangeWait(workspace string) {
	if wait := LoadChangeWait(workspace); wait.Tries > 0 {
		wait.Tries = 0
		_ = storeChangeWait(workspace, wait)
	}
}

// DueSlot is the backup that is due now, the zero time when the schedule cannot
// be read.
func DueSlot(workspace string) time.Time {
	record, err := LoadAuthorization(workspace)
	if err != nil {
		return time.Time{}
	}
	slot, _ := LatestSlot(record.Binding.Schedule, time.Now().UTC())
	return slot
}

func storeChangeWait(workspace string, wait ChangeWait) error {
	raw, err := json.MarshalIndent(wait, "", "  ")
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	view, err := root.View(path.Dir(changeWaitPath))
	if err != nil {
		return err
	}
	_, err = view.WriteAtomic0600(path.Base(changeWaitPath), append(raw, '\n'))
	return err
}

func removeChangeWait(workspace string) error {
	err := os.Remove(filepath.Join(workspace, filepath.FromSlash(changeWaitPath)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
