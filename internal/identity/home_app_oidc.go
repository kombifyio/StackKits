package identity

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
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

// Device-bound Pocket ID app OIDC sessions (homelab identity target §6.3, §12):
// for native clients whose backend authenticates through Pocket ID OIDC and
// owns its own Authorization: Bearer token (such as Bitwarden clients against
// Vaultwarden), the Hub binds a per-device credential to an active enrolled
// device and a fresh Pocket ID passkey OIDC assertion (single-use nonce over
// device thumbprint, host and jti). The credential is part of the app's personal
// server address (accessgatetable.AppAddressPrefix) or travels in
// HomeAppOIDCHeader; the router strips either before the backend. The Access
// Gate admits it only on admitted personal routes (never Vault /admin) while
// the session and its device remain active, so revoking the device ends native
// app access. An app in use keeps its address: use extends the session. The
// Authority keeps only a hash of each credential.
const (
	HomeAppOIDCHeader = "Stackkit-App-OIDC"
	// HomeAppOIDCSessionLifetime is how long a session outlives its last use.
	HomeAppOIDCSessionLifetime = 30 * 24 * time.Hour
	// HomeAppOIDCSessionsPath lists (GET) and issues (POST) the caller's
	// device-bound app OIDC sessions; POST HomeAppOIDCSessionsPath/{id}/revoke
	// revokes one.
	HomeAppOIDCSessionsPath = "/api/v1/identity/home/app-oidc-sessions"

	homeAppOIDCPrefix           = "skao1_"
	homeAppOIDCSessionsFile     = ".stackkit/custody/home-verifier/app-oidc-sessions.json"
	homeAppOIDCSessionsSchema   = "stackkit.home-app-oidc-sessions/v1"
	homeAppOIDCSessionsMaxSize  = 256 << 10
	homeAppOIDCSessionsPerDev   = 16
	homeAppOIDCSessionsCap      = 256
	homeAppOIDCSessionsCacheTTL = 2 * time.Second
	homeAppOIDCRetentionRevoke  = 7 * 24 * time.Hour
	homeAppOIDCReplayRetention  = HomeUserVerificationFreshness + HomeClockLeeway + time.Second
	// Use is recorded about once a day; a write that failed is tried again
	// after a minute, never on every request.
	homeAppOIDCRenewAfter = 24 * time.Hour
	homeAppOIDCRenewRetry = time.Minute
)

// ErrHomeAppOIDCAssertionInvalid reports that issuing a device-bound app OIDC
// session lacked a fresh Pocket ID passkey assertion bound to the device, host
// and single-use jti.
var ErrHomeAppOIDCAssertionInvalid = errors.New("identity: issuing an app OIDC session needs a fresh passkey sign-in bound to this device and host")

// HomeAppOIDCSession is one device-bound Pocket ID app OIDC session, without
// its credential secret.
type HomeAppOIDCSession struct {
	ID           string     `json:"id"`
	Host         string     `json:"host"`
	Name         string     `json:"name"`
	Account      string     `json:"account"`
	Device       string     `json:"device"`
	OIDCIssuer   string     `json:"oidcIssuer"`
	OIDCClientID string     `json:"oidcClientId"`
	OIDCAuthTime time.Time  `json:"oidcAuthTime"`
	CreatedAt    time.Time  `json:"createdAt"`
	ExpiresAt    time.Time  `json:"expiresAt"`
	RevokedAt    *time.Time `json:"revokedAt,omitempty"`
}

// HomeAppOIDCSessionRequest is the Hub request to bind a native app OIDC
// session to the calling enrolled device.
type HomeAppOIDCSessionRequest struct {
	Host    string `json:"host"`
	Name    string `json:"name"`
	IDToken string `json:"idToken"`
	JTI     string `json:"jti"`
}

type homeAppOIDCSessionRecord struct {
	HomeAppOIDCSession
	Hash string `json:"hash"`
}

type homeAppOIDCSessions struct {
	Schema   string                     `json:"schema"`
	Sessions []homeAppOIDCSessionRecord `json:"sessions"`
}

// HomeAppOIDCSessionNonce is the domain-separated Pocket ID OIDC nonce binding
// a fresh passkey sign-in to exactly one enrolled device key thumbprint, target
// host and single-use jti.
func HomeAppOIDCSessionNonce(thumbprint, host, jti string) string {
	return homeTokenHash("stackkit-app-oidc-session/v1\x00" + thumbprint + "\x00" + host + "\x00" + jti)
}

func validHomeAppOIDCJTI(value string) bool {
	if len(value) < 22 || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// newHomeAppOIDCSecret makes the credential of a session. An app sends
// it in the address, which passes Cloudflare on the way to the home. Cloudflare
// masks a long value in its request logs only when it holds at least two upper
// case letters, two lower case letters and two digits; the rare value without
// them is drawn again.
func newHomeAppOIDCSecret() (string, error) {
	for {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		value := base64.RawURLEncoding.EncodeToString(raw)
		upper, lower, digits := 0, 0, 0
		for _, char := range value {
			switch {
			case 'A' <= char && char <= 'Z':
				upper++
			case 'a' <= char && char <= 'z':
				lower++
			case '0' <= char && char <= '9':
				digits++
			}
		}
		if upper >= 2 && lower >= 2 && digits >= 2 {
			return homeAppOIDCPrefix + value, nil
		}
	}
}

// IssueHomeAppOIDCSession issues a device-bound Pocket ID app OIDC session for
// host to the calling enrolled device. Issuing requires an active enrolled
// device, an admitted host from the Access Gate route table, and a fresh
// single-use Pocket ID passkey ID token whose nonce binds device, host and jti.
// The credential secret is returned once and only its SHA-256 hash is stored.
func (v *HomeVerifier) IssueHomeAppOIDCSession(caller HomeAuthentication, req HomeAppOIDCSessionRequest, appOIDCHosts []string) (string, HomeAppOIDCSession, error) {
	now := v.now().UTC()
	if homeJoined(v.root) || !slices.Contains(appOIDCHosts, req.Host) || !ValidHomeDeviceName(req.Name) {
		return "", HomeAppOIDCSession{}, ErrHomeNoticeNotFound
	}
	secret, session, err := v.newHomeAppOIDCSession(caller, req, now)
	if err != nil {
		return "", HomeAppOIDCSession{}, err
	}
	err = updateHomeAppOIDCSessions(v.root, func(sessions *homeAppOIDCSessions) error {
		kept, perDevice := sessions.Sessions[:0], 0
		for _, existing := range sessions.Sessions {
			if existing.RevokedAt != nil && now.Sub(*existing.RevokedAt) > homeAppOIDCRetentionRevoke || now.Sub(existing.ExpiresAt) > homeAppOIDCRetentionRevoke {
				continue
			}
			if existing.Device == caller.Device && existing.RevokedAt == nil && now.Before(existing.ExpiresAt) {
				perDevice++
			}
			kept = append(kept, existing)
		}
		if perDevice >= homeAppOIDCSessionsPerDev || len(kept) >= homeAppOIDCSessionsCap {
			return ErrHomeEnrollmentRateLimited
		}
		sessions.Sessions = append(kept, homeAppOIDCSessionRecord{HomeAppOIDCSession: session, Hash: homeTokenHash(secret)})
		return nil
	})
	if err != nil {
		return "", HomeAppOIDCSession{}, err
	}
	return secret, session, nil
}

// newHomeAppOIDCSession makes a session for a fresh passkey sign-in bound to
// the caller's device and the host. The caller of it records the session.
func (v *HomeVerifier) newHomeAppOIDCSession(caller HomeAuthentication, req HomeAppOIDCSessionRequest, now time.Time) (string, HomeAppOIDCSession, error) {
	issuer, verified, err := v.verifyAppAssertion(caller, req, HomeAppOIDCSessionNonce(caller.Device, req.Host, req.JTI), now)
	if err != nil {
		return "", HomeAppOIDCSession{}, err
	}
	secret, err := newHomeAppOIDCSecret()
	if err != nil {
		return "", HomeAppOIDCSession{}, err
	}
	id, err := homeRandomID()
	if err != nil {
		return "", HomeAppOIDCSession{}, err
	}
	created := now.Truncate(time.Second)
	return secret, HomeAppOIDCSession{
		ID:           id,
		Host:         req.Host,
		Name:         req.Name,
		Account:      caller.Subject,
		Device:       caller.Device,
		OIDCIssuer:   issuer,
		OIDCClientID: HomeDeviceClientID,
		OIDCAuthTime: verified.Truncate(time.Second),
		CreatedAt:    created,
		ExpiresAt:    created.Add(HomeAppOIDCSessionLifetime),
	}, nil
}

// verifyAppAssertion admits the passkey sign-in of req once: fresh, by the
// caller, on an active device and with the nonce of what it was asked for.
func (v *HomeVerifier) verifyAppAssertion(caller HomeAuthentication, req HomeAppOIDCSessionRequest, nonce string, now time.Time) (string, time.Time, error) {
	if caller.Subject == "" || caller.Device == "" || !validHomeAppOIDCJTI(req.JTI) || strings.TrimSpace(req.IDToken) == "" {
		return "", time.Time{}, ErrHomeAppOIDCAssertionInvalid
	}
	trust, err := loadCurrentHomeTrust(v.root, now)
	if err != nil {
		return "", time.Time{}, ErrHomeAppOIDCAssertionInvalid
	}
	authority, err := homeAuthority(v.root)
	if err != nil || authority.SiteRef != trust.HomeSiteRef {
		return "", time.Time{}, ErrHomeAppOIDCAssertionInvalid
	}
	claims, err := verifyHomePasskeyIDToken(req.IDToken, trust, HomeDeviceClientID, nonce, now)
	if err != nil || claims.Subject != caller.Subject || claims.IssuedAt == nil {
		return "", time.Time{}, ErrHomeAppOIDCAssertionInvalid
	}
	verified := claims.IssuedAt.Time().UTC()
	if age := now.Sub(verified); age < -HomeClockLeeway || age > HomeUserVerificationFreshness || !v.afterStart(verified) {
		return "", time.Time{}, ErrHomeAppOIDCAssertionInvalid
	}
	if verified.After(now) {
		verified = now
	}
	if !v.activeDevice(caller.Device, caller.Subject, now) {
		return "", time.Time{}, ErrHomeAccessDenied
	}
	v.mu.Lock()
	fresh := v.rememberLocked(caller.Device, "app-oidc\x00"+req.JTI, now.Add(homeAppOIDCReplayRetention), now)
	v.mu.Unlock()
	if !fresh {
		return "", time.Time{}, ErrHomeAppOIDCAssertionInvalid
	}
	return trust.PocketID.Issuer, verified, nil
}

// ListHomeAppOIDCSessions returns the actor's device-bound app OIDC sessions
// (the Owner's devices see all), those for applications on joined servers
// included.
func ListHomeAppOIDCSessions(root string, actor HomeActor) ([]HomeAppOIDCSession, error) {
	sessions, err := loadHomeAppOIDCSessions(root)
	if err != nil {
		return nil, err
	}
	result := []HomeAppOIDCSession{}
	for _, record := range sessions.Sessions {
		if actor.Owner || record.Account == actor.Account {
			result = append(result, record.HomeAppOIDCSession)
		}
	}
	joined, err := loadHomeJoinedAppAddresses(root)
	if err != nil {
		slog.Warn("the personal addresses on joined servers are unreadable and not listed", "error", err)
	}
	for _, record := range joined.Addresses {
		if actor.Owner || record.Account == actor.Account {
			result = append(result, record.HomeAppOIDCSession)
		}
	}
	return result, nil
}

// RevokeHomeAppOIDCSession revokes one app OIDC session of the actor's account
// (Owner: any).
func RevokeHomeAppOIDCSession(root, id string, actor HomeActor, now time.Time) error {
	mine := func(record homeJoinedAppAddress) bool {
		return record.ID == id && (actor.Owner || record.Account == actor.Account)
	}
	if joined, err := loadHomeJoinedAppAddresses(root); err == nil && slices.ContainsFunc(joined.Addresses, mine) {
		_, err := endHomeJoinedAppAddresses(root, now, mine)
		return err
	}
	return updateHomeAppOIDCSessions(root, func(sessions *homeAppOIDCSessions) error {
		for index := range sessions.Sessions {
			record := &sessions.Sessions[index]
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

// revokeHomeAppOIDCSessionsOfDevices ends every app OIDC session of the given
// devices; the live active-device check at every verification also refuses them.
func revokeHomeAppOIDCSessionsOfDevices(root string, devices []string, now time.Time) (int, error) {
	revoked := 0
	err := updateHomeAppOIDCSessions(root, func(sessions *homeAppOIDCSessions) error {
		for index := range sessions.Sessions {
			record := &sessions.Sessions[index]
			if record.RevokedAt == nil && slices.Contains(devices, record.Device) {
				at := now.UTC()
				record.RevokedAt, revoked = &at, revoked+1
			}
		}
		return nil
	})
	joined, joinedErr := endHomeJoinedAppAddresses(root, now, func(record homeJoinedAppAddress) bool { return slices.Contains(devices, record.Device) })
	return revoked + joined, errors.Join(err, joinedErr)
}

// VerifyHomeAppOIDCSession admits a credential only for its bound host, before
// expiry, unrevoked, and while its enrolled device remains active for its
// Homelab account. The use renews both the session and its device's entry. A
// joined server knows only the addresses of its own applications.
func (v *HomeVerifier) VerifyHomeAppOIDCSession(secret, host string) (HomeAppOIDCSession, error) {
	if !strings.HasPrefix(secret, homeAppOIDCPrefix) || len(secret) > 128 {
		return HomeAppOIDCSession{}, ErrHomeAccessDenied
	}
	if v.answersAsJoined() {
		return v.verifyHomeJoinedAppAddress(secret, host)
	}
	now := v.now().UTC()
	sessions, err := cachedHomeAppOIDCSessions(v.root, now)
	if err != nil {
		return HomeAppOIDCSession{}, ErrHomeAccessDenied
	}
	hash := homeTokenHash(secret)
	for _, record := range sessions.Sessions {
		if subtle.ConstantTimeCompare([]byte(record.Hash), []byte(hash)) != 1 {
			continue
		}
		if record.Host != host || record.RevokedAt != nil || !now.Before(record.ExpiresAt) || !v.activeDevice(record.Device, record.Account, now) {
			return HomeAppOIDCSession{}, ErrHomeAccessDenied
		}
		v.renewHomeAppOIDCSession(record.HomeAppOIDCSession, now)
		return record.HomeAppOIDCSession, nil
	}
	return HomeAppOIDCSession{}, ErrHomeAccessDenied
}

var homeAppOIDCRenewals sync.Map

// renewHomeAppOIDCSession lets a used session last another lifetime. The phone
// may never open the Hub again, so the use also keeps its device's entry from
// lapsing. Both only ever extend what is still active; when a write fails, the
// session stays valid until its present end.
func (v *HomeVerifier) renewHomeAppOIDCSession(session HomeAppOIDCSession, now time.Time) {
	if session.ExpiresAt.Sub(now) > HomeAppOIDCSessionLifetime-homeAppOIDCRenewAfter {
		return
	}
	key := v.root + "\x00" + session.ID
	if tried, ok := homeAppOIDCRenewals.Swap(key, now); ok && now.Sub(tried.(time.Time)).Abs() < homeAppOIDCRenewRetry {
		homeAppOIDCRenewals.Store(key, tried)
		return
	}
	err := touchHomeDevice(v.root, session.Device, session.Account, now)
	if err == nil {
		err = updateHomeAppOIDCSessions(v.root, func(sessions *homeAppOIDCSessions) error {
			for index := range sessions.Sessions {
				if record := &sessions.Sessions[index]; record.ID == session.ID && record.RevokedAt == nil && now.Before(record.ExpiresAt) {
					record.ExpiresAt = now.Truncate(time.Second).Add(HomeAppOIDCSessionLifetime)
					return nil
				}
			}
			return ErrHomeAccessDenied
		})
	}
	if err != nil {
		slog.Warn("the use of an app's personal address was not recorded; it is tried again", "error", err)
	}
}

// touchHomeDevice records a use of an active device, which keeps its entry from
// lapsing.
func touchHomeDevice(root, id, account string, now time.Time) error {
	return updateHomeDeviceRegistry(root, func(registry *homeDeviceRegistry) error {
		for index := range registry.Devices {
			if device := &registry.Devices[index]; device.ID == id && device.AccountSubject == account && device.Active(now) {
				device.LastUsedAt = now
				return nil
			}
		}
		return ErrHomeAccessDenied
	})
}

// registerHomeAppOIDCSessionRoutes mounts the device-authenticated app OIDC
// session routes on the Hub.
func registerHomeAppOIDCSessionRoutes(mux *http.ServeMux, root string, appOIDCHosts, appAddressHosts []string) {
	hosts := append([]string{}, appOIDCHosts...)
	mux.Handle("GET "+HomeAppOIDCSessionsPath, homeDeviceAuthenticated(root, func(w http.ResponseWriter, _ *http.Request, _ *HomeVerifier, _ HomeAuthentication, actor HomeActor) {
		sessions, err := ListHomeAppOIDCSessions(root, actor)
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
			return
		}
		answer := map[string]any{"sessions": sessions, "hosts": hosts}
		// The Hub shows the host of an application on another server.
		if joined := homeJoinedAppAddressIDs(root, actor); len(joined) != 0 {
			answer["joined"] = joined
		}
		writeHomeIdentityJSON(w, http.StatusOK, answer)
	}))
	mux.Handle("POST "+HomeAppOIDCSessionsPath, homeDeviceAuthenticated(root, func(w http.ResponseWriter, r *http.Request, verifier *HomeVerifier, caller HomeAuthentication, _ HomeActor) {
		var body HomeAppOIDCSessionRequest
		if !decodeHomeJSON(r.Body, homeIdentityMaxBodyBytes, &body, false) {
			denyHomeIdentity(w, http.StatusBadRequest, "invalid_request", false)
			return
		}
		issue := func() (string, HomeAppOIDCSession, error) {
			return verifier.IssueHomeAppOIDCSession(caller, body, hosts)
		}
		joined := !slices.Contains(hosts, body.Host)
		if joined {
			issue = func() (string, HomeAppOIDCSession, error) { return verifier.issueHomeJoinedAppAddress(caller, body) }
		}
		secret, session, err := issue()
		switch {
		case errors.Is(err, ErrHomeAppOIDCAssertionInvalid):
			denyHomeIdentity(w, http.StatusUnauthorized, "user_verification_required", false)
		case errors.Is(err, ErrHomeNoticeNotFound):
			denyHomeIdentity(w, http.StatusForbidden, "app_oidc_not_allowed", false)
		case errors.Is(err, ErrHomeAccessDenied):
			denyHomeIdentity(w, http.StatusUnauthorized, "current_device_proof_unavailable", false)
		case errors.Is(err, ErrHomeEnrollmentRateLimited), errors.Is(err, ErrHomeRegistryFull):
			denyHomeIdentity(w, http.StatusTooManyRequests, "rate_limited", true)
		case err != nil:
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
		default:
			answer := map[string]any{"session": session, "secret": secret, "header": HomeAppOIDCHeader}
			if joined || slices.Contains(appAddressHosts, session.Host) {
				answer["address"] = "https://" + session.Host + accessgatetable.AppAddressPrefix + secret
			}
			if joined {
				answer["startsWithinSeconds"] = int(homeJoinedAppAddressStart / time.Second)
			}
			writeHomeIdentityJSON(w, http.StatusCreated, answer)
		}
	}))
	mux.Handle("POST "+HomeAppOIDCSessionsPath+"/{id}/revoke", homeDeviceAuthenticated(root, func(w http.ResponseWriter, r *http.Request, _ *HomeVerifier, _ HomeAuthentication, actor HomeActor) {
		err := RevokeHomeAppOIDCSession(root, r.PathValue("id"), actor, time.Now())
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

func updateHomeAppOIDCSessions(root string, mutate func(*homeAppOIDCSessions) error) error {
	release, err := localevidence.AcquireCustodyLock(root, homeAppOIDCSessionsFile, 101)
	if err != nil {
		return err
	}
	defer release()
	sessions, err := loadHomeAppOIDCSessions(root)
	if err != nil {
		return err
	}
	if err := mutate(&sessions); err != nil {
		return err
	}
	raw, err := json.Marshal(sessions)
	if err != nil {
		return err
	}
	if len(raw) > homeAppOIDCSessionsMaxSize {
		return ErrHomeRegistryFull
	}
	if err := writeHomePrivate(root, homeAppOIDCSessionsFile, raw, false); err != nil {
		return err
	}
	invalidateHomeAppOIDCSessions(root)
	return nil
}

func loadHomeAppOIDCSessions(root string) (homeAppOIDCSessions, error) {
	sessions := homeAppOIDCSessions{Schema: homeAppOIDCSessionsSchema, Sessions: []homeAppOIDCSessionRecord{}}
	err := readHomeRecords(root, homeAppOIDCSessionsFile, homeAppOIDCSessionsMaxSize, &sessions)
	if err == nil && sessions.Schema != homeAppOIDCSessionsSchema {
		err = errors.New("identity: unreadable app OIDC sessions")
	}
	return sessions, err
}

// readHomeRecords decodes one custody file strictly into records, which stay as
// they are when there is no such file yet.
func readHomeRecords(root, file string, limit int64, records any) error {
	raw, err := readHomePrivate(root, file, limit)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(records) != nil || decoder.Decode(new(any)) != io.EOF {
		return fmt.Errorf("identity: unreadable %s", filepath.Base(file))
	}
	return nil
}

type homeAppOIDCSessionsCache struct {
	mu       sync.Mutex
	read     time.Time
	sessions *homeAppOIDCSessions
}

var homeAppOIDCSessionsCaches sync.Map

func cachedHomeAppOIDCSessions(root string, now time.Time) (homeAppOIDCSessions, error) {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return homeAppOIDCSessions{}, err
	}
	value, _ := homeAppOIDCSessionsCaches.LoadOrStore(absolute, &homeAppOIDCSessionsCache{})
	cache := value.(*homeAppOIDCSessionsCache)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.sessions == nil || now.Sub(cache.read) >= homeAppOIDCSessionsCacheTTL || now.Before(cache.read) {
		sessions, loadErr := loadHomeAppOIDCSessions(absolute)
		if loadErr != nil {
			cache.sessions = nil
			return homeAppOIDCSessions{}, loadErr
		}
		cache.read, cache.sessions = now, &sessions
	}
	return *cache.sessions, nil
}

func invalidateHomeAppOIDCSessions(root string) {
	if absolute, err := filepath.Abs(root); err == nil {
		if value, ok := homeAppOIDCSessionsCaches.Load(absolute); ok {
			cache := value.(*homeAppOIDCSessionsCache)
			cache.mu.Lock()
			cache.sessions = nil
			cache.mu.Unlock()
		}
	}
}
