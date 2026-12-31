package identity

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

// A removed device loses its credential, sessions and addresses at once, but
// Pocket ID knows nothing of devices: the browser on it stays signed in there
// for up to 30 days. The host-side signer, which holds the Pocket ID admin key,
// therefore ends every Pocket ID session of a person within seconds of a
// removal. Their other devices keep their enrollment and confirm with the
// passkey once.
//
// Pocket ID ends the person's unused one-time links with the sessions. A link
// that was open when the device was removed is therefore gone too, and whoever
// issues a new one calls EndLostHomeSignIns first, or the signer would end it
// seconds later.
const (
	homeEndedSignInsPath     = ".stackkit/custody/home-verifier/ended-sign-ins.json"
	homeEndedSignInsSchema   = "stackkit.home-ended-sign-ins/v1"
	homeEndedSignInsMaxBytes = 256 << 10
	// One pass asks Pocket ID once per person; wait for it this long at most.
	homeEndedSignInsLockWait = 30 * time.Second
)

// homeEndedSignIns lists the removed devices whose person was signed out.
type homeEndedSignIns struct {
	Schema  string   `json:"schema"`
	Devices []string `json:"devices"`
}

func loadHomeEndedSignIns(root string) (homeEndedSignIns, error) {
	var record homeEndedSignIns
	raw, err := readHomePrivate(root, homeEndedSignInsPath, homeEndedSignInsMaxBytes)
	if err != nil {
		return record, err
	}
	if json.Unmarshal(raw, &record) != nil || record.Schema != homeEndedSignInsSchema {
		// Unreadable: every removed device counts as open again, which only
		// signs its person out once more.
		return homeEndedSignIns{}, nil
	}
	return record, nil
}

// lostHomeSignIns returns the removed devices and the ones not handled yet. A
// server without the record starts with it and signs nobody out for removals of
// an earlier release.
func lostHomeSignIns(root string) (removed []string, open []HomeDevice, known []string, err error) {
	registry, err := loadHomeDeviceRegistry(root)
	if err != nil {
		return nil, nil, nil, err
	}
	record, err := loadHomeEndedSignIns(root)
	first := errors.Is(err, fs.ErrNotExist)
	if err != nil && !first {
		return nil, nil, nil, err
	}
	for _, device := range registry.Devices {
		if !device.Revoked {
			continue
		}
		removed = append(removed, device.ID)
		if !first && !slices.Contains(record.Devices, device.ID) {
			open = append(open, device)
		}
	}
	return removed, open, record.Devices, nil
}

// startHomeEndedSignIns writes the first record before a device is removed, so
// that this removal already counts as open.
func startHomeEndedSignIns(ctx context.Context, root string) {
	if homeJoined(root) {
		return
	}
	if _, err := loadHomeEndedSignIns(root); !errors.Is(err, fs.ErrNotExist) {
		return
	}
	// Without a record nobody is signed out, so Pocket ID is not needed.
	if err := endLostHomeSignInsWith(ctx, root, func(string) error { return errors.New("identity: the first record signs nobody out") }); err != nil {
		slog.Warn("the record of ended sign-ins could not be started; a removed device may stay signed in to Pocket ID", "error", err)
	}
}

func homeSignInsToEnd(root string) bool {
	if homeJoined(root) {
		return false
	}
	_, open, _, err := lostHomeSignIns(root)
	return err == nil && len(open) != 0
}

// EndLostHomeSignIns signs out the people whose device was removed since the
// last pass. The signer and a link issuer never overlap: when it returns nil,
// no earlier removal can end a link issued from here on.
func EndLostHomeSignIns(ctx context.Context, root string) error {
	// A joined server has no Pocket ID; the Authority ends the sessions.
	if homeJoined(root) {
		return nil
	}
	return endLostHomeSignInsWith(ctx, root, func(account string) error {
		key, err := localevidence.ReadBasementRuntimePocketIDAdminKey(root)
		if err != nil {
			return err
		}
		return pocketid.NewClient(localowner.PocketIDLocalAPI(), key).RevokeUserSessions(ctx, account)
	})
}

func endLostHomeSignInsWith(ctx context.Context, root string, end func(account string) error) error {
	release, err := lockHomeEndedSignIns(ctx, root)
	if err != nil {
		return err
	}
	defer release()
	removed, open, known, err := lostHomeSignIns(root)
	if err != nil {
		return err
	}
	outcome := map[string]error{}
	for _, device := range open {
		account := device.AccountSubject
		if _, done := outcome[account]; !done && account != "" {
			if outcome[account] = end(account); errors.Is(outcome[account], pocketid.ErrNotFound) {
				outcome[account] = nil
			}
		}
	}
	record, failed := homeEndedSignIns{Schema: homeEndedSignInsSchema, Devices: []string{}}, []error{}
	for _, id := range removed {
		index := slices.IndexFunc(open, func(device HomeDevice) bool { return device.ID == id })
		if index >= 0 && outcome[open[index].AccountSubject] != nil {
			continue
		}
		record.Devices = append(record.Devices, id)
	}
	for _, err := range outcome {
		if err != nil {
			failed = append(failed, err)
		}
	}
	if _, err := loadHomeEndedSignIns(root); err != nil || !slices.Equal(record.Devices, known) {
		raw, err := json.Marshal(record)
		if err != nil {
			return err
		}
		if err := replaceHomeServed(root, homeEndedSignInsPath, raw); err != nil {
			return err
		}
	}
	return errors.Join(failed...)
}

func lockHomeEndedSignIns(ctx context.Context, root string) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, homeEndedSignInsLockWait)
	defer cancel()
	for {
		release, err := localevidence.AcquireCustodyLock(root, homeEndedSignInsPath, 1)
		var busy *confinedfs.OutputLockBusyError
		if !errors.As(err, &busy) {
			return release, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(20 * time.Millisecond):
		}
	}
}
