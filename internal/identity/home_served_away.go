package identity

import (
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
)

// What this home remembers about its applications away from home. Every way a
// home changes (the command line, an upgrade, Homelab) ends in Apply, and
// nobody reads the output of an unattended one, so the command that opens the
// applications notes it, Apply records the moment and the Hub tells it once on
// every device that was registered before.
const (
	homeServedAwayDir    = ".stackkit/custody/home-verifier"
	homeServedAwayPath   = homeServedAwayDir + "/served-away.json"
	homeServedAwaySchema = "stackkit.home-served-away/v1"
)

type homeServedAwayRecord struct {
	Schema string `json:"schema"`
	// KeptHome are the access policies the Owner decided to keep at home before
	// the applications opened. Afterwards the setup itself says so.
	KeptHome []string `json:"keptHome,omitempty"`
	// Opened is set when the setup opened applications that ran at home only.
	Opened bool `json:"opened,omitempty"`
	// Since is the first successful Apply after that.
	Since *time.Time `json:"since,omitempty"`
}

func readHomeServedAway(root string) (homeServedAwayRecord, error) {
	raw, err := readHomePrivate(root, homeServedAwayPath, 64<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return homeServedAwayRecord{Schema: homeServedAwaySchema}, nil
	}
	var record homeServedAwayRecord
	if err == nil && (!strictHomeJSON(raw, &record) || record.Schema != homeServedAwaySchema) {
		err = errors.New("the record of the applications away from home is not readable")
	}
	return record, err
}

func changeHomeServedAway(root string, change func(*homeServedAwayRecord) bool) error {
	record, err := readHomeServedAway(root)
	if err != nil || !change(&record) {
		return err
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := writeHomePrivate(root, homeServedAwayPath, raw, false); err != nil {
		return err
	}
	// The core reads it as the workspace owner.
	return localevidence.HandCoreCustodyToWorkspaceOwner(root, homeServedAwayDir)
}

// PoliciesKeptHome are the access policies the Owner decided to keep at home.
func PoliciesKeptHome(root string) ([]string, error) {
	record, err := readHomeServedAway(root)
	return record.KeptHome, err
}

// KeepPoliciesHome records the Owner's decision for these access policies.
func KeepPoliciesHome(root string, refs []string) error {
	return changeHomeServedAway(root, func(record *homeServedAwayRecord) bool {
		kept := slices.Compact(slices.Sorted(slices.Values(slices.Concat(record.KeptHome, refs))))
		changed := len(kept) != len(record.KeptHome)
		record.KeptHome = kept
		return changed
	})
}

// NoteHomeClosed notes that the whole home goes back to its home network, and
// which access policies stayed there before that. They are what stays closed if
// it opens again, whatever was decided earlier, and that opening is news again.
func NoteHomeClosed(root string, keptHome []string) error {
	return changeHomeServedAway(root, func(record *homeServedAwayRecord) bool {
		*record = homeServedAwayRecord{
			Schema: homeServedAwaySchema, KeptHome: slices.Compact(slices.Sorted(slices.Values(keptHome))),
		}
		return true
	})
}

// NoteHomeOpened notes that the setup opened applications that ran at home
// only. RecordHomeServedAway tells it once they answer away from home.
func NoteHomeOpened(root string) error {
	return changeHomeServedAway(root, func(record *homeServedAwayRecord) bool {
		changed := !record.Opened
		record.Opened = true
		return changed
	})
}

// RecordHomeServedAway records the first Apply after the applications opened.
// Later ones change nothing, and neither does one of a home whose applications
// always answered away from home.
func RecordHomeServedAway(root string, now time.Time) error {
	return changeHomeServedAway(root, func(record *homeServedAwayRecord) bool {
		if !record.Opened || record.Since != nil {
			return false
		}
		since := now.UTC()
		record.Since = &since
		return true
	})
}

// homeServedAwayNewsFor is when the applications opened away from home, for a
// device that was registered before that; nil when there is nothing to tell it.
func homeServedAwayNewsFor(root, deviceID string) *time.Time {
	record, err := readHomeServedAway(root)
	if err != nil || record.Since == nil {
		return nil
	}
	registry, err := loadHomeDeviceRegistry(root)
	if err != nil {
		return nil
	}
	if device, found := findHomeDevice(registry.Devices, deviceID); !found || !device.EnrolledAt.Before(*record.Since) {
		return nil
	}
	return record.Since
}
