package identity

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// Personal app hosts (accessgatetable.AppHostRequest): the server address of an
// app that keeps nothing of an address but its host. The Hub gives one random
// name per device and service after a fresh passkey sign-in bound to both. The
// name is an identifier others can read, never a credential, so it is kept in
// plain and the Hub shows it again. The passkey opens the application's sign-in
// pages under it for HomeAppHostSignInWindow; asking again opens them anew
// under the same name. The name ends with its device, with the account, when
// the person takes it back, and HomeAppHostLifetime after the app last used it.
const (
	// HomeAppHostsPath lists (GET) the caller's personal app hosts and gives
	// one or opens its sign-in again (POST); POST HomeAppHostsPath/{id}/revoke
	// takes one back.
	HomeAppHostsPath        = "/api/v1/identity/home/app-hosts"
	HomeAppHostSignInWindow = 15 * time.Minute
	HomeAppHostLifetime     = HomeAppOIDCSessionLifetime

	// The records have a file of their own: a release that does not know them
	// reads every other file as before and refuses the names.
	homeAppHostsFile    = ".stackkit/custody/home-verifier/app-hosts.json"
	homeAppHostsSchema  = "stackkit.home-app-hosts/v1"
	homeAppHostsMaxSize = 256 << 10
	// One account holds an eighth of all active hosts at most, and only its last
	// ended ones are kept for the list, so nobody can use up the space of others.
	homeAppHostsPerAccount = 32
	homeAppHostsEnded      = 8
	homeAppHostsCap        = 256
	homeAppHostsCacheTTL   = 2 * time.Second
)

// HomeAppHost is one personal app host.
type HomeAppHost struct {
	ID          string     `json:"id"`
	Host        string     `json:"host"`
	ServiceHost string     `json:"serviceHost"`
	Name        string     `json:"name"`
	Account     string     `json:"account"`
	Device      string     `json:"device"`
	CreatedAt   time.Time  `json:"createdAt"`
	SignInUntil time.Time  `json:"signInUntil"`
	ExpiresAt   time.Time  `json:"expiresAt"`
	RevokedAt   *time.Time `json:"revokedAt,omitempty"`
}

func (h HomeAppHost) active(now time.Time) bool { return h.RevokedAt == nil && now.Before(h.ExpiresAt) }

type homeAppHosts struct {
	Schema string        `json:"schema"`
	Hosts  []HomeAppHost `json:"hosts"`
}

// HomeAppHostNonce binds a fresh passkey sign-in to exactly one enrolled
// device, one service and one single-use jti.
func HomeAppHostNonce(thumbprint, serviceHost, jti string) string {
	return homeTokenHash("stackkit-app-host/v1\x00" + thumbprint + "\x00" + serviceHost + "\x00" + jti)
}

func newHomeAppHostName(serviceHost string) (string, error) {
	parent := accessgatetable.AppHostParent(serviceHost)
	raw := make([]byte, 17)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	host := "app-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw))[:26] + "." + parent
	if _, ok := accessgatetable.AppHostName(host); parent == "" || !ok || len(host) > 253 || !accessgatetable.HostPattern.MatchString(host) {
		return "", ErrHomeNoticeNotFound
	}
	return host, nil
}

// OpenHomeAppHost gives the calling enrolled device its personal host for the
// service, or finds the one it has, and opens the sign-in pages under it. It
// needs a fresh, single-use passkey sign-in bound to this device and service, and
// an account the service's household groups admit.
func (v *HomeVerifier) OpenHomeAppHost(caller HomeAuthentication, req HomeAppOIDCSessionRequest, services []accessgatetable.Route) (HomeAppHost, error) {
	now := v.now().UTC()
	service := slices.IndexFunc(services, func(route accessgatetable.Route) bool { return route.AppHost != "" && route.Host == req.Host })
	if homeJoined(v.root) || service < 0 || !ValidHomeDeviceName(req.Name) {
		return HomeAppHost{}, ErrHomeNoticeNotFound
	}
	if admitted := services[service].Groups; len(admitted) != 0 {
		groups, known := HomeAccountGroups(v.root, caller.Subject, now)
		if !known || !slices.ContainsFunc(groups, func(group string) bool { return slices.Contains(admitted, group) }) {
			return HomeAppHost{}, ErrHomeNoticeNotFound
		}
	}
	if homeAppToActivate(v.root, services[service].Service, caller, now) {
		return HomeAppHost{}, ErrHomeNoticeNotFound
	}
	if _, _, err := v.verifyAppAssertion(caller, req, HomeAppHostNonce(caller.Device, req.Host, req.JTI), now); err != nil {
		return HomeAppHost{}, err
	}
	id, err := homeRandomID()
	if err != nil {
		return HomeAppHost{}, err
	}
	name, err := newHomeAppHostName(req.Host)
	if err != nil {
		return HomeAppHost{}, err
	}
	at := now.Truncate(time.Second)
	given := HomeAppHost{
		ID: id, Host: name, ServiceHost: req.Host, Name: req.Name, Account: caller.Subject, Device: caller.Device,
		CreatedAt: at, SignInUntil: at.Add(HomeAppHostSignInWindow), ExpiresAt: at.Add(HomeAppHostLifetime),
	}
	err = updateHomeAppHosts(v.root, func(hosts *homeAppHosts) error { return hosts.open(&given, now) })
	return given, err
}

// open finds the device's active host for the service or adds given.
func (h *homeAppHosts) open(given *HomeAppHost, now time.Time) error {
	h.trim(now)
	active, own := 0, 0
	for index := range h.Hosts {
		existing := &h.Hosts[index]
		if !existing.active(now) {
			continue
		}
		active++
		if existing.Account != given.Account {
			continue
		}
		own++
		if existing.Device == given.Device && existing.ServiceHost == given.ServiceHost {
			existing.SignInUntil, existing.ExpiresAt = given.SignInUntil, given.ExpiresAt
			*given = *existing
			return nil
		}
	}
	if own >= homeAppHostsPerAccount || active >= homeAppHostsCap {
		return ErrHomeEnrollmentRateLimited
	}
	h.Hosts = append(h.Hosts, *given)
	return nil
}

// trim drops ended hosts after a week and all but the last few of an account.
// The newest are at the end.
func (h *homeAppHosts) trim(now time.Time) {
	h.Hosts = trimEndedAppAddresses(h.Hosts, now, func(host HomeAppHost) (string, time.Time, *time.Time) {
		return host.Account, host.ExpiresAt, host.RevokedAt
	})
}

func trimEndedAppAddresses[T any](records []T, now time.Time, of func(T) (account string, expires time.Time, revoked *time.Time)) []T {
	ended, kept := map[string]int{}, []T{}
	for _, record := range slices.Backward(records) {
		account, at, revoked := of(record)
		if revoked != nil || !now.Before(at) {
			if revoked != nil && revoked.Before(at) {
				at = *revoked
			}
			if ended[account]++; ended[account] > homeAppHostsEnded || now.Sub(at) > homeAppOIDCRetentionRevoke {
				continue
			}
		}
		kept = append(kept, record)
	}
	slices.Reverse(kept)
	return kept
}

// ListHomeAppHosts returns the actor's personal app hosts (Owner: all).
func ListHomeAppHosts(root string, actor HomeActor) ([]HomeAppHost, error) {
	hosts, err := loadHomeAppHosts(root)
	if err != nil {
		return nil, err
	}
	result := []HomeAppHost{}
	for _, record := range hosts.Hosts {
		if actor.Owner || record.Account == actor.Account {
			result = append(result, record)
		}
	}
	return result, nil
}

// RevokeHomeAppHost takes back one personal app host of the actor's account
// (Owner: any).
func RevokeHomeAppHost(root, id string, actor HomeActor, now time.Time) error {
	return updateHomeAppHosts(root, func(hosts *homeAppHosts) error {
		for index := range hosts.Hosts {
			record := &hosts.Hosts[index]
			if record.ID != id || !actor.Owner && record.Account != actor.Account {
				continue
			}
			if record.RevokedAt == nil {
				at := now.UTC()
				record.RevokedAt = &at
			}
			return nil
		}
		return ErrHomeNoticeNotFound
	})
}

// revokeHomeAppHostsOfDevices ends every personal app host of the given
// devices; the check of the active device at every request refuses them too.
func revokeHomeAppHostsOfDevices(root string, devices []string, now time.Time) (int, error) {
	hosts, err := loadHomeAppHosts(root)
	if err == nil && !slices.ContainsFunc(hosts.Hosts, func(record HomeAppHost) bool {
		return record.RevokedAt == nil && slices.Contains(devices, record.Device)
	}) {
		return 0, nil
	}
	revoked := 0
	err = updateHomeAppHosts(root, func(hosts *homeAppHosts) error {
		for index := range hosts.Hosts {
			record := &hosts.Hosts[index]
			if record.RevokedAt == nil && slices.Contains(devices, record.Device) {
				at := now.UTC()
				record.RevokedAt, revoked = &at, revoked+1
			}
		}
		return nil
	})
	return revoked, err
}

// ResolveHomeAppHost returns the record of a name that is given out, not taken
// back or ended, and whose device is active for its account.
func (v *HomeVerifier) ResolveHomeAppHost(host string) (HomeAppHost, error) {
	if homeJoined(v.root) {
		return HomeAppHost{}, ErrHomeAccessDenied
	}
	now := v.now().UTC()
	hosts, err := cachedHomeAppHosts(v.root, now)
	if err != nil {
		return HomeAppHost{}, ErrHomeAccessDenied
	}
	for _, record := range hosts.Hosts {
		if record.Host != host {
			continue
		}
		if !record.active(now) || !v.activeDevice(record.Device, record.Account, now) {
			return HomeAppHost{}, ErrHomeAccessDenied
		}
		return record, nil
	}
	return HomeAppHost{}, ErrHomeAccessDenied
}

var homeAppHostUses sync.Map

// HomeAppHostUsed records that the app of a personal host was used, about once a
// day. Both the name and its device's entry last longer with it. The Gate calls
// it only for a key the application confirmed as this person's.
func (v *HomeVerifier) HomeAppHostUsed(used HomeAppHost) {
	now := v.now().UTC()
	if used.ExpiresAt.Sub(now) > HomeAppHostLifetime-homeAppOIDCRenewAfter {
		return
	}
	key := v.root + "\x00" + used.ID
	if tried, ok := homeAppHostUses.Swap(key, now); ok && now.Sub(tried.(time.Time)).Abs() < homeAppOIDCRenewRetry {
		homeAppHostUses.Store(key, tried)
		return
	}
	err := touchHomeDevice(v.root, used.Device, used.Account, now)
	if err == nil {
		err = updateHomeAppHosts(v.root, func(hosts *homeAppHosts) error {
			for index := range hosts.Hosts {
				if record := &hosts.Hosts[index]; record.ID == used.ID && record.active(now) {
					record.ExpiresAt = now.Truncate(time.Second).Add(HomeAppHostLifetime)
					return nil
				}
			}
			return ErrHomeAccessDenied
		})
	}
	if err != nil {
		slog.Warn("the use of a personal app host was not recorded; it is tried again", "error", err)
	}
}

// registerHomeAppHostRoutes mounts the device-authenticated routes of personal
// app hosts on the Hub.
func registerHomeAppHostRoutes(mux *http.ServeMux, root string, services []accessgatetable.Route) {
	services = slices.Clone(services)
	mux.Handle("GET "+HomeAppHostsPath, homeDeviceAuthenticated(root, func(w http.ResponseWriter, _ *http.Request, _ *HomeVerifier, _ HomeAuthentication, actor HomeActor) {
		hosts, err := ListHomeAppHosts(root, actor)
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
			return
		}
		writeHomeIdentityJSON(w, http.StatusOK, map[string]any{"hosts": hosts})
	}))
	mux.Handle("POST "+HomeAppHostsPath, homeDeviceAuthenticated(root, func(w http.ResponseWriter, r *http.Request, verifier *HomeVerifier, caller HomeAuthentication, _ HomeActor) {
		var body HomeAppOIDCSessionRequest
		if !decodeHomeJSON(r.Body, homeIdentityMaxBodyBytes, &body, false) {
			denyHomeIdentity(w, http.StatusBadRequest, "invalid_request", false)
			return
		}
		host, err := verifier.OpenHomeAppHost(caller, body, services)
		switch {
		case errors.Is(err, ErrHomeAppOIDCAssertionInvalid):
			denyHomeIdentity(w, http.StatusUnauthorized, "user_verification_required", false)
		case errors.Is(err, ErrHomeNoticeNotFound):
			denyHomeIdentity(w, http.StatusForbidden, "app_host_not_allowed", false)
		case errors.Is(err, ErrHomeAccessDenied):
			denyHomeIdentity(w, http.StatusUnauthorized, "current_device_proof_unavailable", false)
		case errors.Is(err, ErrHomeEnrollmentRateLimited), errors.Is(err, ErrHomeRegistryFull):
			denyHomeIdentity(w, http.StatusTooManyRequests, "rate_limited", true)
		case err != nil:
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
		default:
			writeHomeIdentityJSON(w, http.StatusCreated, map[string]any{"host": host, "address": "https://" + host.Host})
		}
	}))
	mux.Handle("POST "+HomeAppHostsPath+"/{id}/revoke", homeDeviceAuthenticated(root, func(w http.ResponseWriter, r *http.Request, _ *HomeVerifier, _ HomeAuthentication, actor HomeActor) {
		err := RevokeHomeAppHost(root, r.PathValue("id"), actor, time.Now())
		switch {
		case errors.Is(err, ErrHomeNoticeNotFound):
			denyHomeIdentity(w, http.StatusNotFound, "not_found", false)
		case err != nil:
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
		default:
			writeHomeIdentityJSON(w, http.StatusOK, map[string]any{"revoked": true})
		}
	}))
}

func updateHomeAppHosts(root string, mutate func(*homeAppHosts) error) error {
	release, err := localevidence.AcquireCustodyLock(root, homeAppHostsFile, 101)
	if err != nil {
		return err
	}
	defer release()
	hosts, err := loadHomeAppHosts(root)
	if err != nil {
		return err
	}
	if err := mutate(&hosts); err != nil {
		return err
	}
	raw, err := json.Marshal(hosts)
	if err != nil {
		return err
	}
	if len(raw) > homeAppHostsMaxSize {
		return ErrHomeRegistryFull
	}
	if err := writeHomePrivate(root, homeAppHostsFile, raw, false); err != nil {
		return err
	}
	if cache := homeAppHostsCacheOf(root); cache != nil {
		cache.mu.Lock()
		cache.hosts = nil
		cache.mu.Unlock()
	}
	return nil
}

func loadHomeAppHosts(root string) (homeAppHosts, error) {
	hosts := homeAppHosts{Schema: homeAppHostsSchema, Hosts: []HomeAppHost{}}
	err := readHomeRecords(root, homeAppHostsFile, homeAppHostsMaxSize, &hosts)
	if err == nil && hosts.Schema != homeAppHostsSchema {
		err = errors.New("identity: unreadable personal app hosts")
	}
	return hosts, err
}

type homeAppHostsCache struct {
	mu    sync.Mutex
	read  time.Time
	hosts *homeAppHosts
}

var homeAppHostsCaches sync.Map

func homeAppHostsCacheOf(root string) *homeAppHostsCache {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil
	}
	value, _ := homeAppHostsCaches.LoadOrStore(absolute, &homeAppHostsCache{})
	return value.(*homeAppHostsCache)
}

func cachedHomeAppHosts(root string, now time.Time) (homeAppHosts, error) {
	cache := homeAppHostsCacheOf(root)
	if cache == nil {
		return homeAppHosts{}, ErrHomeAccessDenied
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.hosts == nil || now.Sub(cache.read) >= homeAppHostsCacheTTL || now.Before(cache.read) {
		cache.hosts = nil
		hosts, err := loadHomeAppHosts(root)
		if err != nil {
			return homeAppHosts{}, err
		}
		cache.read, cache.hosts = now, &hosts
	}
	return *cache.hosts, nil
}
