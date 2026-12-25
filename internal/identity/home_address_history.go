package identity

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
)

// homeAddressHistoryPath is which address this home had since when, as Apply
// recorded it for the core server. The server cannot read the change record of
// the host, and a browser keeps its device key under the address it was used at.
const (
	homeAddressHistoryPath   = ".stackkit/custody/home-verifier/address-history.json"
	homeAddressHistoryLength = 16
)

// homeAddressSince is one address of this home. The first one has no time.
type homeAddressSince struct {
	Address string    `json:"address"`
	Since   time.Time `json:"since,omitzero"`
}

// RecordHomeAddressHistory follows a change of the address, one that was given
// up included. A home that never moved gets no file. It runs on the host.
func RecordHomeAddressHistory(root string) error {
	history, err := readHomeAddressHistory(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		history = nil // The change record of the host makes it again.
	}
	from, to, movedAt, err := localowner.LastAddressChange(root)
	if err != nil || movedAt.IsZero() && len(history) == 0 {
		return err
	}
	custody, err := localevidence.LoadBasementRuntimeCustody(root)
	if err != nil {
		return err
	}
	next := nextHomeAddressHistory(history, custody.Domain, from, to, movedAt)
	if slices.Equal(next, history) {
		return nil
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	return writeHomePrivate(root, homeAddressHistoryPath, raw, false)
}

func nextHomeAddressHistory(history []homeAddressSince, address, from, to string, movedAt time.Time) []homeAddressSince {
	last := func() string {
		if len(history) == 0 {
			return ""
		}
		return history[len(history)-1].Address
	}
	if movedAt.IsZero() || address != to {
		// No change is on record. One that was given up left its address here.
		if len(history) > 1 && last() != address && history[len(history)-2].Address == address {
			history = history[:len(history)-1]
		}
		return history
	}
	if last() != to {
		if last() != from {
			history = []homeAddressSince{{Address: from}}
		}
		history = append(slices.Clone(history), homeAddressSince{Address: to, Since: movedAt})
	}
	return history[max(0, len(history)-homeAddressHistoryLength):]
}

func readHomeAddressHistory(root string) ([]homeAddressSince, error) {
	raw, err := readHomePrivate(root, homeAddressHistoryPath, 64<<10)
	if err != nil {
		return nil, err
	}
	var history []homeAddressSince
	return history, json.Unmarshal(raw, &history)
}

// usedAtAnotherAddress reports whether a device was last used while the home
// had an address it does not have now. Without a history nothing says so.
func usedAtAnotherAddress(history []homeAddressSince, device HomeDevice) bool {
	if len(history) == 0 {
		return false
	}
	at := history[0].Address
	for _, entry := range history[1:] {
		if !device.LastUsedAt.Before(entry.Since) {
			at = entry.Address
		}
	}
	return at != history[len(history)-1].Address
}
