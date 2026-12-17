package identity

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Authority verification, bounded/rate-limited challenge & launch-code exchange,
// and separate device-less kombify-account browser sessions (D-2026-12-16-08,
// platform-4693ag Slice 4).
//
// Security invariants enforced here:
//   - Feature-flagged default OFF via STACKKIT_KOMBIFY_SIGNIN_ENABLED=true AND
//     requires explicit Owner passkey approval in kombify-signin-policy.json.
//   - Separate HMAC domain ("stackkit.home-kombify-session/v1\x00") and cookie
//     name ("__Host-stackkit-kombify-session") so a kombify session can never
//     be verified by VerifyHomeBrowserSession or HomeDBSCHandler.
//   - Device-less: carries no Device field and never creates a device registry
//     entry, device credential, app pass, app OIDC session, or step-up token.
//   - Capped at 1 hour on both listeners (never 4 hours, never DBSC).
//   - Enforces typ == "kombify-homelab-signin+jwt", iss, aud, srv, tid, gen,
//     nonce, cnf.jkt == DPoP thumbprint, fresh auth_time <= 300s, iat after
//     process start, single-use jti replay cache, live D10 link.Subjects
//     mapping, unrevoked Pocket ID account, and fresh joined Authority state.
const (
	// HomeKombifySignInFlagEnv gates kombify-account sign-in (default OFF).
	HomeKombifySignInFlagEnv = "STACKKIT_KOMBIFY_SIGNIN_ENABLED"
	// HomeKombifyLaunchPath must match accessgate.KombifyLaunchPath.
	HomeKombifyLaunchPath = "/.well-known/stackkit/kombify-launch"
	// HomeKombifySessionCookie must match accessgate.KombifySessionCookie.
	HomeKombifySessionCookie = "__Host-stackkit-kombify-session"
	// Hub identity API paths for the kombify-account sign-in round-trip.
	HomeKombifySignInStartPath    = "/api/v1/identity/hub/kombify/start"
	HomeKombifySignInCompletePath = "/api/v1/identity/hub/kombify/complete"

	HomeKombifySignInAssertionType = "kombify-homelab-signin+jwt"
	HomeKombifySignInIssuer        = "kombify-gateway"
	HomeKombifySignInMaxAssertionS = 60
	HomeKombifySignInMaxAuthAge    = 300 * time.Second
	HomeKombifySignInChallengeTTL  = 120 * time.Second
	HomeKombifySignInLaunchCodeTTL = 60 * time.Second
	HomeKombifySessionLifetime     = time.Hour

	homeKombifySessionDomain     = "stackkit.home-kombify-session/v1\x00"
	homeKombifyLaunchCodeDomain  = "stackkit.home-kombify-launch-code/v1\x00"
	homeKombifySessionMaxBytes   = 2 << 10
	homeKombifyChallengeCapacity = 1024
	homeKombifyChallengePerKey   = 16
	homeKombifyReplayCapacity    = 1 << 15
	homeKombifyStartWindow       = time.Minute
	homeKombifyStartPerKeyLimit  = 10
	homeKombifyStartGlobalLimit  = 60
)

var (
	// ErrHomeKombifySignInDisabled is returned when the feature flag or Owner
	// custody policy is off.
	ErrHomeKombifySignInDisabled = errors.New("identity: kombify-account sign-in is disabled on this node")
	// ErrHomeKombifySignInRateLimited is returned when the start rate limit or
	// bounded challenge/replay capacity is reached.
	ErrHomeKombifySignInRateLimited = errors.New("identity: kombify-account sign-in rate limit or capacity reached")
	// ErrHomeKombifySignInRefused is the uniform refusal for invalid assertions,
	// proofs, challenges, launch codes, or unmapped/revoked accounts.
	ErrHomeKombifySignInRefused = errors.New("identity: kombify-account sign-in was refused")

	homeKombifySignInStarted = time.Now().UTC()
	homeKombifyStores        sync.Map
)

// HomeKombifySignInFeatureEnabled reports whether the runtime feature flag is
// explicitly enabled (default OFF).
func HomeKombifySignInFeatureEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(HomeKombifySignInFlagEnv)), "true")
}

// HomeKombifySession is a verified device-less kombify-account session on one
// host. It intentionally carries no Device field.
type HomeKombifySession struct {
	ID           string
	Account      string
	CloudSubject string
	Host         string
	LinkKeyRef   string
	IssuedAt     time.Time
	ExpiresAt    time.Time
}

type homeKombifySessionClaims struct {
	Version      int    `json:"v"`
	ID           string `json:"sid"`
	Host         string `json:"host"`
	Account      string `json:"acct"`
	CloudSubject string `json:"csub"`
	LinkKeyRef   string `json:"lkr"`
	IssuedAt     int64  `json:"iat"`
	Expires      int64  `json:"exp"`
}

// HomeKombifySignInStartRequest starts a browser-bound kombify sign-in attempt.
type HomeKombifySignInStartRequest struct {
	Host         string
	Target       string
	State        string
	Proof        string
	AllowedHosts []string
}

// HomeKombifySignInChallenge is returned by StartHomeKombifySignIn.
type HomeKombifySignInChallenge struct {
	Nonce     string    `json:"nonce"`
	NodeID    string    `json:"nodeId"`
	DKT       string    `json:"dkt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// HomeKombifySignInCompleteRequest submits the Gateway-signed assertion and
// fresh browser DPoP proof back to the Authority.
type HomeKombifySignInCompleteRequest struct {
	Nonce     string
	Assertion string
	Proof     string
}

// HomeKombifyLaunchRedirect is the single-use launch exchange URL on the target
// user-service host.
type HomeKombifyLaunchRedirect struct {
	LaunchURL string    `json:"launchUrl"`
	Host      string    `json:"host"`
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// HomeKombifyLaunchExchange is presented by the Access Gate at KombifyLaunchPath.
type HomeKombifyLaunchExchange struct {
	Host   string
	Code   string
	State  string
	Target string
}

type homeKombifyChallengeRecord struct {
	Nonce      string
	DKT        string
	Host       string
	Target     string
	State      string
	LinkKeyRef string
	ExpiresAt  time.Time
}

type homeKombifyLaunchCodeClaims struct {
	Version      int    `json:"v"`
	ID           string `json:"jti"`
	Host         string `json:"host"`
	Target       string `json:"target"`
	StateHash    string `json:"sh"`
	Account      string `json:"acct"`
	CloudSubject string `json:"csub"`
	LinkKeyRef   string `json:"lkr"`
	IssuedAt     int64  `json:"iat"`
	Expires      int64  `json:"exp"`
}

type homeKombifyRateWindow struct {
	start time.Time
	count int
}

type homeKombifyStore struct {
	mu            sync.Mutex
	challenges    map[string]homeKombifyChallengeRecord
	perKeyPending map[string]int
	replays       map[string]time.Time
	perKeyRate    map[string]homeKombifyRateWindow
	globalRate    homeKombifyRateWindow
}

func homeKombifyStoreFor(root string) *homeKombifyStore {
	absolute, err := filepath.Abs(root)
	if err != nil {
		absolute = root
	}
	if existing, ok := homeKombifyStores.Load(absolute); ok {
		return existing.(*homeKombifyStore)
	}
	created := &homeKombifyStore{
		challenges:    map[string]homeKombifyChallengeRecord{},
		perKeyPending: map[string]int{},
		replays:       map[string]time.Time{},
		perKeyRate:    map[string]homeKombifyRateWindow{},
	}
	actual, _ := homeKombifyStores.LoadOrStore(absolute, created)
	return actual.(*homeKombifyStore)
}

func (s *homeKombifyStore) pruneLocked(now time.Time) {
	for nonce, rec := range s.challenges {
		if !now.Before(rec.ExpiresAt) {
			delete(s.challenges, nonce)
			if s.perKeyPending[rec.DKT] <= 1 {
				delete(s.perKeyPending, rec.DKT)
			} else {
				s.perKeyPending[rec.DKT]--
			}
		}
	}
	for jti, exp := range s.replays {
		if !now.Before(exp) {
			delete(s.replays, jti)
		}
	}
	for dkt, win := range s.perKeyRate {
		if now.Sub(win.start) >= homeKombifyStartWindow || now.Before(win.start) {
			delete(s.perKeyRate, dkt)
		}
	}
}

func (s *homeKombifyStore) allowStartLocked(dkt string, now time.Time) bool {
	if now.Sub(s.globalRate.start) >= homeKombifyStartWindow || now.Before(s.globalRate.start) {
		s.globalRate = homeKombifyRateWindow{start: now}
	}
	if s.globalRate.count >= homeKombifyStartGlobalLimit {
		return false
	}
	win := s.perKeyRate[dkt]
	if now.Sub(win.start) >= homeKombifyStartWindow || now.Before(win.start) {
		win = homeKombifyRateWindow{start: now}
	}
	if win.count >= homeKombifyStartPerKeyLimit {
		return false
	}
	if len(s.challenges) >= homeKombifyChallengeCapacity || s.perKeyPending[dkt] >= homeKombifyChallengePerKey {
		return false
	}
	s.globalRate.count++
	win.count++
	s.perKeyRate[dkt] = win
	return true
}

func homeKombifyRandomToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// StartHomeKombifySignIn mints a single-use, DPoP-key-bound challenge for an
// active Owner-approved kombify sign-in link on an allowed user-service host.
func StartHomeKombifySignIn(root string, req HomeKombifySignInStartRequest, now time.Time) (HomeKombifySignInChallenge, error) {
	if !HomeKombifySignInFeatureEnabled() {
		return HomeKombifySignInChallenge{}, ErrHomeKombifySignInDisabled
	}
	now = now.UTC()
	active, ok := HomeKombifySignInActive(root)
	if !ok {
		return HomeKombifySignInChallenge{}, ErrHomeKombifySignInDisabled
	}
	if req.Host == "" || req.State == "" || len(req.State) > 128 || !homeLaunchTargetOnHost(req.Target, req.Host) ||
		!slices.Contains(req.AllowedHosts, req.Host) {
		return HomeKombifySignInChallenge{}, ErrHomeKombifySignInRefused
	}
	proof, err := parseHomeKeyProof(req.Proof, HomeDeviceProofType, HomeDeviceProofWindow, now)
	if err != nil || proof.ID == "" || proof.Method != http.MethodPost || proof.Target != active.Policy.SignInOrigin+HomeKombifySignInStartPath {
		return HomeKombifySignInChallenge{}, ErrHomeKombifySignInRefused
	}
	store := homeKombifyStoreFor(root)
	store.mu.Lock()
	defer store.mu.Unlock()
	store.pruneLocked(now)
	dpopKey := "dpop:" + proof.Thumbprint + "\x00" + proof.ID
	if _, seen := store.replays[dpopKey]; seen {
		return HomeKombifySignInChallenge{}, ErrHomeKombifySignInRefused
	}
	if len(store.replays) >= homeKombifyReplayCapacity || !store.allowStartLocked(proof.Thumbprint, now) {
		return HomeKombifySignInChallenge{}, ErrHomeKombifySignInRateLimited
	}
	nonce, err := homeKombifyRandomToken()
	if err != nil {
		return HomeKombifySignInChallenge{}, err
	}
	store.replays[dpopKey] = proof.IssuedAt.Add(HomeDeviceProofWindow + HomeClockLeeway + time.Second)
	expiresAt := now.Add(HomeKombifySignInChallengeTTL)
	store.challenges[nonce] = homeKombifyChallengeRecord{
		Nonce:      nonce,
		DKT:        proof.Thumbprint,
		Host:       req.Host,
		Target:     req.Target,
		State:      req.State,
		LinkKeyRef: active.Policy.LinkKeyRef,
		ExpiresAt:  expiresAt,
	}
	store.perKeyPending[proof.Thumbprint]++
	return HomeKombifySignInChallenge{
		Nonce:     nonce,
		NodeID:    active.Link.Key.Aud,
		DKT:       proof.Thumbprint,
		ExpiresAt: expiresAt,
	}, nil
}

type homeKombifyAssertionClaims struct {
	Iss   string      `json:"iss"`
	Aud   string      `json:"aud"`
	Sub   string      `json:"sub"`
	Tid   string      `json:"tid"`
	Srv   string      `json:"srv"`
	Gen   json.Number `json:"gen"`
	Nonce string      `json:"nonce"`
	Cnf   struct {
		JKT string `json:"jkt"`
	} `json:"cnf"`
	AuthTime json.Number `json:"auth_time"`
	AMR      []string    `json:"amr,omitempty"`
	Jti      string      `json:"jti"`
	Iat      json.Number `json:"iat"`
	Exp      json.Number `json:"exp"`
}

// CompleteHomeKombifySignIn verifies a Gateway-signed kombify-homelab-signin+jwt
// assertion against the pinned node key, consumes the single-use browser
// challenge, DPoP proof jti, and assertion jti, maps the CloudSubject via D10
// link.Subjects, verifies the local account is not revoked, and mints a
// single-use 60s MAC-authenticated launch code usable across processes.
//
//nolint:gocyclo // Single ordered fail-closed verification sequence.
func CompleteHomeKombifySignIn(root string, req HomeKombifySignInCompleteRequest, now time.Time) (HomeKombifyLaunchRedirect, error) {
	if !HomeKombifySignInFeatureEnabled() {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInDisabled
	}
	now = now.UTC()
	active, ok := HomeKombifySignInActive(root)
	if !ok {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInDisabled
	}
	if req.Nonce == "" || len(req.Nonce) > 128 || req.Assertion == "" {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInRefused
	}
	proof, err := parseHomeKeyProof(req.Proof, HomeDeviceProofType, HomeDeviceProofWindow, now)
	if err != nil || proof.ID == "" || proof.Method != http.MethodPost || proof.Target != active.Policy.SignInOrigin+HomeKombifySignInCompletePath {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInRefused
	}
	link, payload, _, err := verifyPinnedHomeSignature(root, req.Assertion, HomeKombifySignInAssertionType)
	if err != nil || homeAgentLinkKeyRef(link) != active.Policy.LinkKeyRef {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInRefused
	}
	var claims homeKombifyAssertionClaims
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if decoder.Decode(&claims) != nil || decoder.Decode(new(any)) != io.EOF {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInRefused
	}
	gen, genErr := claims.Gen.Int64()
	issued, iatErr := claims.Iat.Int64()
	expires, expErr := claims.Exp.Int64()
	authTime, authErr := claims.AuthTime.Int64()
	if genErr != nil || iatErr != nil || expErr != nil || authErr != nil {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInRefused
	}
	if claims.Iss != HomeKombifySignInIssuer || claims.Aud != link.Key.Aud || gen != link.Key.BindingGeneration ||
		claims.Srv != link.ServerID || claims.Tid != link.TenantID || !homeAgentJTI.MatchString(claims.Jti) {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInRefused
	}
	if subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(req.Nonce)) != 1 ||
		subtle.ConstantTimeCompare([]byte(claims.Cnf.JKT), []byte(proof.Thumbprint)) != 1 {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInRefused
	}
	leeway := int64(HomeClockLeeway / time.Second)
	if issued > now.Unix()+leeway || expires <= now.Unix()-leeway || expires-issued < 1 || expires-issued > HomeKombifySignInMaxAssertionS ||
		!time.Unix(issued, 0).Add(-HomeClockLeeway).After(homeKombifySignInStarted.Truncate(time.Second)) {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInRefused
	}
	authAge := now.Sub(time.Unix(authTime, 0).UTC())
	if authAge < -2*HomeClockLeeway || authAge > HomeKombifySignInMaxAuthAge {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInRefused
	}
	account, mapped := mappedHomeKombifyAccount(link, claims.Sub)
	if !mapped || !homeKombifyAccountAllowedAtRoot(root, account, now) {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInRefused
	}

	store := homeKombifyStoreFor(root)
	store.mu.Lock()
	defer store.mu.Unlock()
	store.pruneLocked(now)
	challenge, exists := store.challenges[req.Nonce]
	if !exists || !now.Before(challenge.ExpiresAt) ||
		subtle.ConstantTimeCompare([]byte(challenge.DKT), []byte(proof.Thumbprint)) != 1 ||
		challenge.LinkKeyRef != active.Policy.LinkKeyRef {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInRefused
	}
	dpopKey := "dpop:" + proof.Thumbprint + "\x00" + proof.ID
	assertionKey := "jti:" + claims.Jti
	if _, seen := store.replays[dpopKey]; seen {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInRefused
	}
	if _, seen := store.replays[assertionKey]; seen {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInRefused
	}
	if len(store.replays)+2 > homeKombifyReplayCapacity {
		return HomeKombifyLaunchRedirect{}, ErrHomeKombifySignInRateLimited
	}
	codeID, err := homeRandomID()
	if err != nil {
		return HomeKombifyLaunchRedirect{}, err
	}
	issuedAt := now.Truncate(time.Second)
	launchExp := issuedAt.Add(HomeKombifySignInLaunchCodeTTL)
	code, err := signHomeKombifyLaunchCode(root, homeKombifyLaunchCodeClaims{
		Version:      1,
		ID:           codeID,
		Host:         challenge.Host,
		Target:       challenge.Target,
		StateHash:    homeTokenHash(challenge.State),
		Account:      account,
		CloudSubject: claims.Sub,
		LinkKeyRef:   active.Policy.LinkKeyRef,
		IssuedAt:     issuedAt.Unix(),
		Expires:      launchExp.Unix(),
	})
	if err != nil {
		return HomeKombifyLaunchRedirect{}, err
	}
	// Consume the challenge and replay keys only after all checks and signing succeed.
	delete(store.challenges, req.Nonce)
	if store.perKeyPending[challenge.DKT] <= 1 {
		delete(store.perKeyPending, challenge.DKT)
	} else {
		store.perKeyPending[challenge.DKT]--
	}
	store.replays[dpopKey] = proof.IssuedAt.Add(HomeDeviceProofWindow + HomeClockLeeway + time.Second)
	store.replays[assertionKey] = time.Unix(expires, 0).UTC().Add(HomeClockLeeway + time.Second)
	launchURL := "https://" + challenge.Host + HomeKombifyLaunchPath + "?" + url.Values{
		"state":  {challenge.State},
		"code":   {code},
		"target": {challenge.Target},
	}.Encode()
	return HomeKombifyLaunchRedirect{
		LaunchURL: launchURL,
		Host:      challenge.Host,
		Code:      code,
		ExpiresAt: launchExp,
	}, nil
}

// ExchangeHomeKombifyLaunch verifies and consumes a single-use MAC-signed
// launch code and mints a device-less, host-scoped kombify-account session
// (capped at 1 h, no DBSC). Because launch codes are MAC-authenticated under
// the shared browser-session key, Authority and Access Gate processes exchange
// them without shared process memory.
func (v *HomeVerifier) ExchangeHomeKombifyLaunch(launch HomeKombifyLaunchExchange) (string, HomeKombifySession, error) {
	deny := func() (string, HomeKombifySession, error) {
		return "", HomeKombifySession{}, ErrHomeAccessDenied
	}
	if !HomeKombifySignInFeatureEnabled() {
		return deny()
	}
	now := v.now().UTC().Truncate(time.Second)
	if launch.Code == "" || launch.Host == "" || launch.State == "" || !homeLaunchTargetOnHost(launch.Target, launch.Host) {
		return deny()
	}
	active, ok := HomeKombifySignInActive(v.root)
	if !ok {
		return deny()
	}
	codeClaims, err := parseHomeKombifyLaunchCode(v.root, launch.Code)
	if err != nil {
		return deny()
	}
	codeIssued := time.Unix(codeClaims.IssuedAt, 0).UTC()
	codeExpires := time.Unix(codeClaims.Expires, 0).UTC()
	if !now.Before(codeExpires) || codeIssued.After(now.Add(HomeClockLeeway)) ||
		codeExpires.Sub(codeIssued) < time.Second || codeExpires.Sub(codeIssued) > HomeKombifySignInLaunchCodeTTL ||
		!v.afterStart(codeIssued) ||
		codeClaims.Host != launch.Host || codeClaims.Target != launch.Target ||
		subtle.ConstantTimeCompare([]byte(codeClaims.StateHash), []byte(homeTokenHash(launch.State))) != 1 ||
		codeClaims.LinkKeyRef != active.Policy.LinkKeyRef {
		return deny()
	}
	if mapped, ok := mappedHomeKombifyAccount(active.Link, codeClaims.CloudSubject); !ok || mapped != codeClaims.Account {
		return deny()
	}
	if !v.accountAllowed(codeClaims.Account, now) {
		return deny()
	}
	store := homeKombifyStoreFor(v.root)
	store.mu.Lock()
	store.pruneLocked(now)
	replayKey := "launch:" + codeClaims.ID
	if _, seen := store.replays[replayKey]; seen || len(store.replays) >= homeKombifyReplayCapacity {
		store.mu.Unlock()
		return deny()
	}
	store.replays[replayKey] = codeExpires.Add(HomeClockLeeway + time.Second)
	store.mu.Unlock()

	id, err := homeRandomID()
	if err != nil {
		return deny()
	}
	expiresAt := now.Add(HomeKombifySessionLifetime)
	claims := homeKombifySessionClaims{
		Version:      1,
		ID:           id,
		Host:         launch.Host,
		Account:      codeClaims.Account,
		CloudSubject: codeClaims.CloudSubject,
		LinkKeyRef:   active.Policy.LinkKeyRef,
		IssuedAt:     now.Unix(),
		Expires:      expiresAt.Unix(),
	}
	value, err := signHomeKombifySession(v.root, claims)
	if err != nil {
		return deny()
	}
	return value, HomeKombifySession{
		ID:           id,
		Account:      codeClaims.Account,
		CloudSubject: codeClaims.CloudSubject,
		Host:         launch.Host,
		LinkKeyRef:   active.Policy.LinkKeyRef,
		IssuedAt:     now,
		ExpiresAt:    expiresAt,
	}, nil
}

// VerifyHomeKombifySession verifies a device-less kombify-account session cookie
// under its dedicated HMAC domain and re-checks the feature flag, Owner policy,
// pinned link, D10 subject mapping, account revocation, joined Authority
// freshness, and the 1h lifetime ceiling.
func (v *HomeVerifier) VerifyHomeKombifySession(value, host string) (HomeKombifySession, error) {
	deny := func() (HomeKombifySession, error) { return HomeKombifySession{}, ErrHomeAccessDenied }
	if !HomeKombifySignInFeatureEnabled() {
		return deny()
	}
	claims, err := parseHomeKombifySessionClaims(v.root, value)
	if err != nil || claims.Host != host {
		return deny()
	}
	now := v.now().UTC()
	issued, expires := time.Unix(claims.IssuedAt, 0).UTC(), time.Unix(claims.Expires, 0).UTC()
	if !now.Before(expires) || issued.After(now.Add(HomeClockLeeway)) || expires.After(issued.Add(HomeKombifySessionLifetime)) {
		return deny()
	}
	active, ok := HomeKombifySignInActive(v.root)
	if !ok || active.Policy.LinkKeyRef != claims.LinkKeyRef {
		return deny()
	}
	if mapped, ok := mappedHomeKombifyAccount(active.Link, claims.CloudSubject); !ok || mapped != claims.Account {
		return deny()
	}
	if !v.accountAllowed(claims.Account, now) {
		return deny()
	}
	return HomeKombifySession{
		ID:           claims.ID,
		Account:      claims.Account,
		CloudSubject: claims.CloudSubject,
		Host:         claims.Host,
		LinkKeyRef:   claims.LinkKeyRef,
		IssuedAt:     issued,
		ExpiresAt:    expires,
	}, nil
}

// accountAllowed enforces freshness and account revocation from the right
// source on both roles: a joined server checks its signed Authority snapshot
// (stateAt freshness and revokedAccounts); the Authority itself checks its
// current Owner-signed trust state (RevokedSubjects).
func (v *HomeVerifier) accountAllowed(account string, now time.Time) bool {
	if account == "" {
		return false
	}
	if homeJoined(v.root) {
		v.mu.Lock()
		defer v.mu.Unlock()
		v.refreshLocked(now, now.Sub(v.attempted) >= homeRevocationRefresh)
		if v.snapshot == nil || !v.snapshot.joined || now.Sub(v.snapshot.stateAt) > homeJoinedStateFresh {
			return false
		}
		return !v.snapshot.revokedAccounts[account]
	}
	trust, err := loadCurrentHomeTrust(v.root, now)
	if err != nil {
		return false
	}
	return !slices.Contains(trust.RevokedSubjects, account)
}

func homeKombifyAccountAllowedAtRoot(root, account string, now time.Time) bool {
	if account == "" {
		return false
	}
	if homeJoined(root) {
		verifier, err := HomeVerifierFor(root)
		if err != nil {
			return false
		}
		return verifier.accountAllowed(account, now)
	}
	trust, err := loadCurrentHomeTrust(root, now)
	if err != nil {
		return false
	}
	return !slices.Contains(trust.RevokedSubjects, account)
}

func mappedHomeKombifyAccount(link HomeAgentLink, cloudSubject string) (string, bool) {
	if cloudSubject == "" {
		return "", false
	}
	index := slices.IndexFunc(link.Subjects, func(subject HomeAgentSubject) bool {
		return subject.CloudSubject == cloudSubject
	})
	if index < 0 || link.Subjects[index].Account == "" {
		return "", false
	}
	return link.Subjects[index].Account, true
}

func parseHomeKombifyLaunchCode(root, value string) (homeKombifyLaunchCodeClaims, error) {
	var claims homeKombifyLaunchCodeClaims
	encoded, mac, ok := strings.Cut(value, ".")
	if !ok || len(value) > homeKombifySessionMaxBytes || encoded == "" {
		return claims, ErrHomeAccessDenied
	}
	key, err := homeBrowserSessionKey(root, false)
	if err != nil {
		return claims, ErrHomeAccessDenied
	}
	got, err := base64.RawURLEncoding.DecodeString(mac)
	if err != nil || !hmac.Equal(got, homeKombifyDomainMAC(key, homeKombifyLaunchCodeDomain, encoded)) {
		return claims, ErrHomeAccessDenied
	}
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return homeKombifyLaunchCodeClaims{}, ErrHomeAccessDenied
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&claims) != nil || decoder.Decode(new(any)) != io.EOF ||
		claims.Version != 1 || claims.ID == "" || claims.Host == "" || claims.Target == "" ||
		claims.StateHash == "" || claims.Account == "" || claims.CloudSubject == "" || claims.LinkKeyRef == "" {
		return homeKombifyLaunchCodeClaims{}, ErrHomeAccessDenied
	}
	return claims, nil
}

func signHomeKombifyLaunchCode(root string, claims homeKombifyLaunchCodeClaims) (string, error) {
	key, err := homeBrowserSessionKey(root, true)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	return encoded + "." + base64.RawURLEncoding.EncodeToString(homeKombifyDomainMAC(key, homeKombifyLaunchCodeDomain, encoded)), nil
}

func parseHomeKombifySessionClaims(root, value string) (homeKombifySessionClaims, error) {
	var claims homeKombifySessionClaims
	encoded, mac, ok := strings.Cut(value, ".")
	if !ok || len(value) > homeKombifySessionMaxBytes || encoded == "" {
		return claims, ErrHomeAccessDenied
	}
	key, err := homeBrowserSessionKey(root, false)
	if err != nil {
		return claims, ErrHomeAccessDenied
	}
	got, err := base64.RawURLEncoding.DecodeString(mac)
	if err != nil || !hmac.Equal(got, homeKombifyDomainMAC(key, homeKombifySessionDomain, encoded)) {
		return claims, ErrHomeAccessDenied
	}
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return homeKombifySessionClaims{}, ErrHomeAccessDenied
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&claims) != nil || decoder.Decode(new(any)) != io.EOF ||
		claims.Version != 1 || claims.Host == "" || claims.Account == "" || claims.CloudSubject == "" ||
		claims.LinkKeyRef == "" || claims.ID == "" {
		return homeKombifySessionClaims{}, ErrHomeAccessDenied
	}
	return claims, nil
}

func signHomeKombifySession(root string, claims homeKombifySessionClaims) (string, error) {
	key, err := homeBrowserSessionKey(root, true)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	return encoded + "." + base64.RawURLEncoding.EncodeToString(homeKombifyDomainMAC(key, homeKombifySessionDomain, encoded)), nil
}

func homeKombifyDomainMAC(key []byte, domain, encoded string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(domain + encoded))
	return mac.Sum(nil)
}
