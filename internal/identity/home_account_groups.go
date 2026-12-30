package identity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

// The household groups of every account with a device (homelab identity
// target §7: the route's groups are the ceiling). A device credential, a
// browser session and an app pass carry no groups; Pocket ID, where the
// household membership is projected, is their authority. The host-side signer
// reads them with the Pocket ID admin key every minute and writes this
// secret-free projection into the verification custody; the Access Gate
// knows an account's groups only while the projection is at most
// homeAccountGroupsMaxAge old, and otherwise refuses a grouped route away.
const (
	homeAccountGroupsPath     = ".stackkit/custody/home-verifier/account-groups.json"
	homeAccountGroupsSchema   = "stackkit.home-account-groups/v1"
	homeAccountGroupsRefresh  = time.Minute
	homeAccountGroupsNewCheck = 3 * time.Second
	homeAccountGroupsMaxAge   = time.Hour
	homeAccountGroupsMaxBytes = 256 << 10
	homeAccountGroupsCacheTTL = 5 * time.Second
	homeAccountGroupsMissTTL  = 500 * time.Millisecond
)

var homeGroupName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

type homeAccountGroupsRecord struct {
	Schema      string              `json:"schema"`
	RefreshedAt time.Time           `json:"refreshedAt"`
	Accounts    map[string][]string `json:"accounts"`
}

// RefreshHomeAccountGroups reads the groups of every account that holds a
// device entry from the Authority's Pocket ID (host only: it needs the admin
// key) and writes the projection. A removed or disabled account has none.
func RefreshHomeAccountGroups(ctx context.Context, root string, now time.Time) error {
	// A joined server takes the groups from the Authority's verification state.
	if homeJoined(root) {
		return nil
	}
	key, err := localevidence.ReadBasementRuntimePocketIDAdminKey(root)
	if err != nil {
		return err
	}
	registry, err := loadHomeDeviceRegistry(root)
	if err != nil {
		return err
	}
	client := pocketid.NewClient(localowner.PocketIDLocalAPI(), key)
	record := homeAccountGroupsRecord{Schema: homeAccountGroupsSchema, RefreshedAt: now.UTC().Truncate(time.Second), Accounts: map[string][]string{}}
	// Accounts an agent acts for through the agent link need their groups as
	// well: they are the ceiling of every agent call.
	accounts := []string{}
	for _, device := range registry.Devices {
		if !device.Revoked && device.AccountSubject != "" {
			accounts = append(accounts, device.AccountSubject)
		}
	}
	accounts = append(accounts, HomeAgentLinkAccounts(root)...)
	// The Owner's groups are known before the Owner's first device, so the app
	// that device was connected for opens at once.
	if trust, trustErr := loadCurrentHomeTrust(root, now); trustErr == nil && trust.PocketID.Subject != "" {
		accounts = append(accounts, trust.PocketID.Subject)
	}
	for _, account := range accounts {
		if _, done := record.Accounts[account]; done {
			continue
		}
		groups := []string{}
		user, userErr := client.GetUser(ctx, account)
		switch {
		case errors.Is(userErr, pocketid.ErrNotFound):
		case userErr != nil:
			return userErr
		case user != nil && user.ID == account && !user.Disabled:
			for _, group := range user.UserGroups {
				if homeGroupName.MatchString(group.Name) && !slices.Contains(groups, group.Name) {
					groups = append(groups, group.Name)
				}
			}
		}
		slices.Sort(groups)
		record.Accounts[account] = groups
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return replaceHomeServed(root, homeAccountGroupsPath, raw)
}

// keepHomeAccountGroupsCurrent refreshes the projection every minute, and
// within seconds of a person's first enrolled device: that person opens an app
// next, and an account the projection does not know yet is refused. The same
// pass ends the Pocket ID sessions a removed device may hold.
func keepHomeAccountGroupsCurrent(ctx context.Context, root string) {
	for {
		refresh, cancel := context.WithTimeout(ctx, 30*time.Second)
		ended := endLostHomeSignIns(refresh, root)
		if ended != nil {
			slog.Warn("Pocket ID sessions of the people whose device was removed were not ended; retrying", "error", ended)
		}
		if err := RefreshHomeAccountGroups(refresh, root, time.Now()); err != nil {
			slog.Warn("household groups were not refreshed; grouped routes away fail closed once the projection is an hour old", "error", err)
		}
		cancel()
		for due := time.Now().Add(homeAccountGroupsRefresh); time.Now().Before(due); {
			select {
			case <-ctx.Done():
				return
			case <-time.After(homeAccountGroupsNewCheck):
			}
			if homeAccountGroupsMissing(root) || ended == nil && homeSignInsToEnd(root) {
				break
			}
		}
	}
}

// homeAccountGroupsMissing reports an account with an active device that the
// projection does not list yet.
func homeAccountGroupsMissing(root string) bool {
	if homeJoined(root) {
		return false
	}
	record, err := loadHomeAccountGroups(root)
	if err != nil {
		return false
	}
	registry, err := loadHomeDeviceRegistry(root)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(registry.Devices, func(device HomeDevice) bool {
		_, known := record.Accounts[device.AccountSubject]
		return !device.Revoked && device.AccountSubject != "" && !known
	})
}

type homeAccountGroupsCache struct {
	mu     sync.Mutex
	read   time.Time
	record *homeAccountGroupsRecord
}

var homeAccountGroupsCaches sync.Map

// HomeAccountGroups returns the household groups of account and whether they
// are known: the projection is readable, at most homeAccountGroupsMaxAge old,
// and lists the account.
func HomeAccountGroups(root, account string, now time.Time) ([]string, bool) {
	absolute, err := filepath.Abs(root)
	if err != nil || account == "" {
		return nil, false
	}
	value, _ := homeAccountGroupsCaches.LoadOrStore(absolute, &homeAccountGroupsCache{})
	cache := value.(*homeAccountGroupsCache)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	age := now.Sub(cache.read)
	stale := cache.record == nil || age >= homeAccountGroupsCacheTTL || age < 0
	if !stale && age >= homeAccountGroupsMissTTL {
		// A person who just connected their first device waits for this answer.
		_, listed := cache.record.Accounts[account]
		stale = !listed
	}
	if stale {
		cache.read, cache.record = now, nil
		if record, loadErr := loadHomeAccountGroups(absolute); loadErr == nil {
			cache.record = &record
		}
	}
	if cache.record == nil || now.Sub(cache.record.RefreshedAt) > homeAccountGroupsMaxAge || cache.record.RefreshedAt.After(now.Add(HomeClockLeeway)) {
		return nil, false
	}
	groups, ok := cache.record.Accounts[account]
	return slices.Clone(groups), ok
}

// invalidateHomeAccountGroups makes the next question read the projection again.
func invalidateHomeAccountGroups(root string) {
	if absolute, err := filepath.Abs(root); err == nil {
		if value, ok := homeAccountGroupsCaches.Load(absolute); ok {
			cache := value.(*homeAccountGroupsCache)
			cache.mu.Lock()
			cache.record = nil
			cache.mu.Unlock()
		}
	}
}

// RefreshHomeAccountGroupsNow brings a group change made on this host into the
// projection at once instead of with the signer's next refresh. The signer makes
// the first projection; this only replaces one, so it keeps its owner.
func RefreshHomeAccountGroupsNow(ctx context.Context, root string) error {
	if _, err := loadHomeAccountGroups(root); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	refresh, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return RefreshHomeAccountGroups(refresh, root, time.Now())
}

func loadHomeAccountGroups(root string) (homeAccountGroupsRecord, error) {
	var record homeAccountGroupsRecord
	raw, err := readHomePrivate(root, homeAccountGroupsPath, homeAccountGroupsMaxBytes)
	if err != nil {
		return record, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&record) != nil || decoder.Decode(new(any)) != io.EOF || record.Schema != homeAccountGroupsSchema || record.Accounts == nil {
		return homeAccountGroupsRecord{}, errors.New("identity: unreadable household groups")
	}
	return record, nil
}
