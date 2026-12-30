package identity

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"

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
const (
	homeEndedSignInsPath     = ".stackkit/custody/home-verifier/ended-sign-ins.json"
	homeEndedSignInsSchema   = "stackkit.home-ended-sign-ins/v1"
	homeEndedSignInsMaxBytes = 256 << 10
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

func homeSignInsToEnd(root string) bool {
	if homeJoined(root) {
		return false
	}
	_, open, _, err := lostHomeSignIns(root)
	return err == nil && len(open) != 0
}

func endLostHomeSignIns(ctx context.Context, root string) error {
	// A joined server has no Pocket ID; the Authority ends the sessions.
	if homeJoined(root) {
		return nil
	}
	return endLostHomeSignInsWith(root, func(account string) error {
		key, err := localevidence.ReadBasementRuntimePocketIDAdminKey(root)
		if err != nil {
			return err
		}
		return pocketid.NewClient(localowner.PocketIDLocalAPI(), key).RevokeUserSessions(ctx, account)
	})
}

func endLostHomeSignInsWith(root string, end func(account string) error) error {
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
