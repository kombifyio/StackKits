package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// The verification state of a joined server (homelab identity target §4,
// §12): the Authority signs, with its device credential issuer key, which
// devices and accounts are revoked and the household groups of every
// account; each joined server reads it every homeJoinedStateRefresh (target
// 60 s) with a request signed by the state-read key the Owner approved at
// join. Partition: a joined server that cannot reach the Authority keeps the
// last state it verified, so issued credentials and sessions stay valid
// against it for homeJoinedMaxStateAge; a browser session is opened only while the
// state is at most homeJoinedStateFresh old, so new sign-ins fail closed.
const (
	homeJoinedStateFile    = ".stackkit/custody/home-verifier/joined-state.jws"
	homeJoinedStateType    = "stackkit-verification-state+jwt"
	homeJoinProofType      = "stackkit-join-proof+jwt"
	homeJoinProofHeader    = "Stackkit-Join-Proof"
	homeJoinedStateRefresh = 15 * time.Second
	homeJoinedStateFresh   = HomeRevocationTarget + 30*time.Second
	homeJoinedStateIdle    = 10 * time.Minute
	// homeJoinedMaxStateAge is how old the last verified state may be for a
	// device credential, which itself lives a day, and for an open session: a
	// server that lost its Authority does not learn of a revocation.
	homeJoinedMaxStateAge = time.Hour
	homeJoinedStateMax    = 256 << 10
	homeJoinProofWindow   = 30 * time.Second
	homeJoinProofRefused  = "join_proof_refused"

	// How a Cloud member's server ended its last read of the state, for Verify
	// only: it grants nothing.
	homeJoinedStateReadPath       = ".stackkit/custody/home-verifier/joined-state-read.json"
	homeJoinedStateReadSchema     = "stackkit.joined-state-read/v1"
	homeJoinedStateReadCurrent    = "current"
	homeJoinedStateReadUnreached  = "unreachable"
	homeJoinedStateReadRefused    = "refused"
	homeJoinedStateReadClock      = "clock"
	homeJoinedStateReadUnverified = "unverified"
	// homeJoinedStateReadRecent is how long that outcome explains a missing
	// state: a few reads.
	homeJoinedStateReadRecent = 90 * time.Second
	// homeJoinedStateRelayIdle is the wait of a relay reader without a trust:
	// one look at a local file, so an install shows within seconds.
	homeJoinedStateRelayIdle = 5 * time.Second
)

// homeJoinedStateRead is the outcome of one read under the trust issued at
// TrustIssuedAt.
type homeJoinedStateRead struct {
	Schema        string    `json:"schema"`
	Outcome       string    `json:"outcome"`
	At            time.Time `json:"at"`
	TrustIssuedAt time.Time `json:"trustIssuedAt"`
}

// homeJoinedStateReadError is a failed read with its outcome.
type homeJoinedStateReadError struct {
	outcome string
	err     error
}

func (e *homeJoinedStateReadError) Error() string { return e.err.Error() }
func (e *homeJoinedStateReadError) Unwrap() error { return e.err }

// HomeJoinedStateLaunchAge is the age up to which a joined server opens
// sessions on the Authority's state.
const HomeJoinedStateLaunchAge = homeJoinedStateFresh

type homeJoinedStateClaims struct {
	jwt.Claims
	RevokedDevices    []string            `json:"revokedDevices"`
	RevokedAccounts   []string            `json:"revokedAccounts"`
	Groups            map[string][]string `json:"groups"`
	GroupsRefreshedAt int64               `json:"groupsRefreshedAt,omitempty"`
	// Servers are the homelab's current joined servers (by owner reference)
	// and the names the Owner approved for each: a joined server admits
	// another server's names into its LAN resolver only as listed here.
	Servers map[string]homeJoinedStateServer `json:"servers"`
	// RecoveryRecipient is the Owner-signed public recovery key of the
	// homelab, as the host wrote it. Its reader checks the Owner's signature:
	// the issuer key of this state is not enough to redirect a backup.
	RecoveryRecipient json.RawMessage `json:"recoveryRecipient,omitempty"`
	// AppAddresses are the personal app addresses of the server this state is
	// for, and of no other, as hashes (home_joined_app_address.go).
	AppAddresses []homeJoinedStateAddress `json:"appAddresses,omitempty"`
}

// homeJoinedStateServer is one current joined server in the state: its
// Owner-approved names and LAN address.
type homeJoinedStateServer struct {
	Hostnames  []string `json:"hostnames"`
	LANAddress string   `json:"lanAddress,omitempty"`
}

type homeJoinProofClaims struct {
	jwt.Claims
	Method string `json:"htm"`
	Target string `json:"htu"`
	// AppAddresses says that this server's gate verifies personal app addresses.
	// Report is the digest of the homeJoinReportHeader sent along, if any.
	AppAddresses bool   `json:"appAddresses,omitempty"`
	Report       string `json:"report,omitempty"`
}

// homeJoinReplay keeps every state-read proof the Authority accepted until
// it can no longer be fresh, bounded per joined server so one server cannot
// crowd out another's reads.
var homeJoinReplay = struct {
	sync.Mutex
	seen    map[string]time.Time
	perKey  map[string]int
	keyOfID map[string]string
}{seen: map[string]time.Time{}, perKey: map[string]int{}, keyOfID: map[string]string{}}

// homeJoinReplayPerServer bounds one server's remembered proofs: a server
// reads every 15 s and a proof is remembered about 50 s.
const homeJoinReplayPerServer = 64

// rememberHomeJoinProof records one proof of a joined server once.
func rememberHomeJoinProof(key, proofID string, until, now time.Time) bool {
	homeJoinReplay.Lock()
	defer homeJoinReplay.Unlock()
	for seen, expires := range homeJoinReplay.seen {
		if !now.Before(expires) {
			delete(homeJoinReplay.seen, seen)
			owner := homeJoinReplay.keyOfID[seen]
			delete(homeJoinReplay.keyOfID, seen)
			if homeJoinReplay.perKey[owner]--; homeJoinReplay.perKey[owner] <= 0 {
				delete(homeJoinReplay.perKey, owner)
			}
		}
	}
	id := key + "\x00" + proofID
	if _, seen := homeJoinReplay.seen[id]; seen || homeJoinReplay.perKey[key] >= homeJoinReplayPerServer {
		return false
	}
	homeJoinReplay.seen[id], homeJoinReplay.keyOfID[id] = until, key
	homeJoinReplay.perKey[key]++
	return true
}

// registerHomeJoinedStateRoute mounts GET HomeJoinedStatePath on the Hub: a
// joined server's signed proof in Stackkit-Join-Proof answers the current
// verification state, signed by the device credential issuer.
func registerHomeJoinedStateRoute(mux *http.ServeMux, root string) {
	mux.HandleFunc("GET "+HomeJoinedStatePath, func(w http.ResponseWriter, r *http.Request) {
		now := time.Now().UTC()
		server, proof, ok := authenticateHomeJoinProof(root, r, now)
		if !ok {
			denyHomeIdentity(w, http.StatusUnauthorized, homeJoinProofRefused, false)
			return
		}
		takeHomeJoinReport(root, server, proof, r.Header, now)
		addresses := []homeJoinedStateAddress{}
		if proof.AppAddresses && server.MemberKeyID == "" {
			var addressErr error
			if addresses, addressErr = homeJoinedStateAddresses(root, server, now); addressErr != nil {
				slog.Warn("the personal addresses of a joined server are unreadable; its state names none", "error", addressErr)
			}
		}
		state, err := signHomeJoinedState(root, server, now, addresses...)
		if err == nil && len(state) > homeJoinedStateMax && len(addresses) > 0 {
			// The joined server takes no larger state, and it needs the rest.
			slog.Warn("the verification state is too large for the personal addresses of a joined server; it names none")
			state, err = signHomeJoinedState(root, server, now)
		}
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
			return
		}
		w.Header().Set("Content-Type", "application/jwt")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, state)
	})
}

// NewHomeJoinedStateServer is the joined-state listener of a Modern Home
// node: only GET HomeJoinedStatePath, for the Cloud node that reads it over the
// inter-site link. The core publishes it on the node's loopback, where Home's
// relay (internal/federationdataplane) reaches it. Another path answers 404,
// another method, HEAD included, 405. It takes the same one-use proof as the
// Hub's route and shares its replay memory, so a proof used on one listener is
// spent on the other.
func NewHomeJoinedStateServer(root, listen string) (*http.Server, error) {
	if _, _, err := net.SplitHostPort(listen); err != nil {
		return nil, errors.New("identity: the joined-state listener needs host:port")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	registerHomeJoinedStateRoute(mux, absolute)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Before the mux, which would redirect an unclean path and answer HEAD
		// through the GET pattern.
		switch {
		case r.URL.Path != HomeJoinedStatePath:
			http.NotFound(w, r)
		case r.Method != http.MethodGet:
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		default:
			mux.ServeHTTP(w, r)
		}
	})
	return &http.Server{
		Addr: listen, Handler: handler,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second,
		MaxHeaderBytes: 32 << 10,
	}, nil
}

// HomeJoinedStateRefusal reports whether an answer is this route's refusal of a
// read without a proof. Verify of the inter-site link asks without one: the
// refusal shows that the route answers, and reveals nothing.
func HomeJoinedStateRefusal(status int, body []byte) bool {
	var refusal struct {
		Reason string `json:"reason_code"`
	}
	return status == http.StatusUnauthorized && json.Unmarshal(body, &refusal) == nil && refusal.Reason == homeJoinProofRefused
}

// authenticateHomeJoinProof admits a proof signed by the state-read key of a
// current joined server, for GET on exactly the Authority's state route, at
// most homeJoinProofWindow old and used once.
//
//nolint:gocyclo // One ordered list of independent refusals.
func authenticateHomeJoinProof(root string, r *http.Request, now time.Time) (homeJoinedServer, homeJoinProofClaims, bool) {
	values := r.Header.Values(homeJoinProofHeader)
	if len(values) != 1 || len(values[0]) > homeDeviceMaxTokenBytes {
		return homeJoinedServer{}, homeJoinProofClaims{}, false
	}
	token, err := jwt.ParseSigned(values[0], []jose.SignatureAlgorithm{jose.EdDSA})
	if err != nil || len(token.Headers) != 1 || token.Headers[0].JSONWebKey != nil || token.Headers[0].ExtraHeaders[jose.HeaderType] != homeJoinProofType {
		return homeJoinedServer{}, homeJoinProofClaims{}, false
	}
	servers, err := loadHomeJoinedServers(root)
	address, addressErr := homeIdentityAddress(root)
	if err != nil || addressErr != nil {
		return homeJoinedServer{}, homeJoinProofClaims{}, false
	}
	for _, entry := range servers.Servers {
		if !entry.current(now) || entry.ClientKey.KeyID != token.Headers[0].KeyID {
			continue
		}
		var claims homeJoinProofClaims
		if token.Claims(entry.ClientKey.Key, &claims) != nil || claims.Issuer != entry.Server.NodeRef || claims.Method != http.MethodGet ||
			claims.Target != "https://"+address.ServiceHost("base")+HomeJoinedStatePath || claims.IssuedAt == nil || len(claims.ID) < 22 {
			return homeJoinedServer{}, homeJoinProofClaims{}, false
		}
		issued := claims.IssuedAt.Time()
		if issued.After(now.Add(HomeClockLeeway)) || now.Sub(issued) > homeJoinProofWindow+HomeClockLeeway {
			return homeJoinedServer{}, homeJoinProofClaims{}, false
		}
		if !rememberHomeJoinProof(entry.ClientKey.KeyID, claims.ID, issued.Add(homeJoinProofWindow+2*HomeClockLeeway), now) {
			return homeJoinedServer{}, homeJoinProofClaims{}, false
		}
		return entry, claims, true
	}
	return homeJoinedServer{}, homeJoinProofClaims{}, false
}

// signHomeJoinedState signs the current verification state for one joined
// server: revoked registry entries (kept 24 hours, beyond every credential's
// life), removed and revoked accounts, and the household groups while their
// projection is current. addresses are the personal app addresses of this server.
func signHomeJoinedState(root string, server homeJoinedServer, now time.Time, addresses ...homeJoinedStateAddress) (string, error) {
	issuer, err := loadHomeDeviceIssuer(root)
	if err != nil {
		return "", err
	}
	registry, err := loadHomeDeviceRegistry(root)
	if err != nil {
		return "", err
	}
	claims := homeJoinedStateClaims{
		Claims: jwt.Claims{Issuer: issuer.issuer, Audience: jwt.Audience{server.Server.OwnerRef}, Subject: server.Server.SiteRef,
			IssuedAt: jwt.NewNumericDate(now), ID: base64.RawURLEncoding.EncodeToString(randomHomeJoinBytes())},
		RevokedDevices: []string{}, RevokedAccounts: append([]string{}, registry.RemovedAccounts...), Groups: map[string][]string{},
		Servers: map[string]homeJoinedStateServer{}, AppAddresses: addresses,
	}
	// A Cloud member serves no LAN zone, so its state names no other server.
	if joined, joinedErr := loadHomeJoinedServers(root); joinedErr == nil && server.MemberKeyID == "" {
		for _, other := range joined.Servers {
			if !other.Removed && now.Before(other.ExpiresAt) {
				claims.Servers[other.Server.OwnerRef] = homeJoinedStateServer{Hostnames: append([]string(nil), other.Server.Hostnames...), LANAddress: other.Server.LANAddress}
			}
		}
	}
	for _, device := range registry.Devices {
		if device.Revoked {
			claims.RevokedDevices = append(claims.RevokedDevices, device.ID)
		}
	}
	// Compacted tombstones stay revoked: a joined server may still hold an
	// app pass or session of such a device.
	for _, id := range registry.RevokedKeys {
		if !slices.Contains(claims.RevokedDevices, id) {
			claims.RevokedDevices = append(claims.RevokedDevices, id)
		}
	}
	if state, stateErr := loadHomeVerifierState(root); stateErr == nil {
		for _, account := range state.Trust.RevokedSubjects {
			if !slices.Contains(claims.RevokedAccounts, account) {
				claims.RevokedAccounts = append(claims.RevokedAccounts, account)
			}
		}
	}
	if groups, groupsErr := loadHomeAccountGroups(root); groupsErr == nil && now.Sub(groups.RefreshedAt) <= homeAccountGroupsMaxAge {
		claims.Groups, claims.GroupsRefreshedAt = groups.Accounts, groups.RefreshedAt.Unix()
	}
	if raw, readErr := localevidence.ReadHomeRecoveryRecipient(root); readErr == nil {
		if _, parseErr := localevidence.ParseHomeRecoveryRecipient(raw); parseErr == nil {
			claims.RecoveryRecipient = raw
		}
	}
	slices.Sort(claims.RevokedDevices)
	slices.Sort(claims.RevokedAccounts)
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: issuer.private},
		(&jose.SignerOptions{}).WithType(homeJoinedStateType).WithHeader("kid", issuer.keyID))
	if err != nil {
		return "", err
	}
	return jwt.Signed(signer).Claims(claims).Serialize()
}

func randomHomeJoinBytes() []byte {
	raw := make([]byte, 18)
	_, _ = rand.Read(raw)
	return raw
}

// verifyHomeJoinedState verifies a state the Authority signed for this
// joined server with the issuer key of the installed bundle.
func verifyHomeJoinedState(bundle HomeTrustBundle, raw string, now time.Time) (homeJoinedStateClaims, error) {
	var claims homeJoinedStateClaims
	if len(raw) == 0 || len(raw) > homeJoinedStateMax {
		return claims, ErrHomeAccessDenied
	}
	token, err := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.EdDSA})
	if err != nil || len(token.Headers) != 1 || token.Headers[0].JSONWebKey != nil || token.Headers[0].KeyID != bundle.DeviceIssuer.KeyID ||
		token.Headers[0].ExtraHeaders[jose.HeaderType] != homeJoinedStateType {
		return claims, ErrHomeAccessDenied
	}
	public, ok := bundle.DeviceIssuer.Key.Key.(ed25519.PublicKey)
	if !ok || token.Claims(public, &claims) != nil || claims.Issuer != bundle.DeviceIssuer.Issuer || claims.IssuedAt == nil ||
		len(claims.Audience) != 1 || claims.Audience[0] != bundle.Server.OwnerRef || claims.Subject != bundle.Server.SiteRef {
		return claims, ErrHomeAccessDenied
	}
	if claims.IssuedAt.Time().After(now.Add(HomeClockLeeway)) {
		return claims, errors.Join(ErrHomeAccessDenied, errHomeJoinedStateClock)
	}
	return claims, nil
}

// RefreshHomeJoinedState reads the Authority's verification state once and
// keeps it when it verifies and is not older than the one held. It writes the
// household groups of the state into the projection the Access Gate reads.
func RefreshHomeJoinedState(ctx context.Context, root string, now time.Time) error {
	bundle, err := LoadHomeJoinedTrust(root)
	if err != nil {
		return err
	}
	return readHomeJoinedState(ctx, root, bundle, homeJoinedStateClient(bundle), "", nil, now)
}

// reportHomeJoinedState is one read with this server's report.
func reportHomeJoinedState(ctx context.Context, root string, table []accessgatetable.Route, now time.Time) error {
	bundle, err := LoadHomeJoinedTrust(root)
	if err != nil {
		return err
	}
	report := newHomeJoinReport(root, table)
	return readHomeJoinedState(ctx, root, bundle, homeJoinedStateClient(bundle), "", &report, now)
}

// readHomeJoinedState is one read over client. With relay (host:port) the
// request goes to that relay in plain HTTP; the proof still names the
// Authority's own route, and only the Authority's signature on the answer
// counts. report, if any, goes along. A failed read is a homeJoinedStateReadError.
func readHomeJoinedState(ctx context.Context, root string, bundle HomeTrustBundle, client *http.Client, relay string, report *homeJoinReport, now time.Time) error {
	failed := func(outcome string, err error) error {
		return &homeJoinedStateReadError{outcome: outcome, err: err}
	}
	request, err := newHomeJoinedStateRequest(ctx, root, bundle, now, report)
	if err != nil {
		return failed(homeJoinedStateReadUnverified, err)
	}
	if relay != "" {
		request.URL.Scheme, request.URL.Host = "http", relay
	}
	response, err := client.Do(request)
	if err != nil {
		return failed(homeJoinedStateReadUnreached, err)
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(response.Body, homeJoinedStateMax+1))
	if err != nil || response.StatusCode != http.StatusOK {
		outcome := homeJoinedStateReadUnreached
		if err == nil && HomeJoinedStateRefusal(response.StatusCode, raw) {
			outcome = homeJoinedStateReadRefused
			if date, dateErr := http.ParseTime(response.Header.Get("Date")); dateErr == nil && homeJoinProofClockOff(now.Sub(date)) {
				outcome = homeJoinedStateReadClock
			}
		}
		return failed(outcome, errors.New("identity: the Authority refused or did not answer the verification state read"))
	}
	if err := acceptHomeJoinedState(root, bundle, raw); err != nil {
		outcome := homeJoinedStateReadUnverified
		if errors.Is(err, errHomeJoinedStateClock) {
			outcome = homeJoinedStateReadClock
		}
		return failed(outcome, err)
	}
	if report != nil {
		homeJoinedAppUses.reported(root, report.Used)
	}
	return nil
}

// homeJoinProofClockOff reports that the reader's clock, ahead by ahead of the
// Authority's, is a reason for the Authority to refuse its proof.
func homeJoinProofClockOff(ahead time.Duration) bool {
	return ahead > HomeClockLeeway || ahead < -homeJoinProofWindow
}

// errHomeJoinedStateClock is a state the Authority signed later than this
// server's clock says it is, or earlier than the one it signed before.
var errHomeJoinedStateClock = errors.New("identity: the clocks of the Authority and this server differ")

// newHomeJoinedStateRequest is one state read, signed by the state-read key
// for GET on exactly the bundle's state route. A report travels in a header of
// its own, which an earlier release ignores, and the proof names its digest.
func newHomeJoinedStateRequest(ctx context.Context, root string, bundle HomeTrustBundle, now time.Time, reports ...*homeJoinReport) (*http.Request, error) {
	key, err := loadHomeJoinKey(root, homeJoinClientKeyPath, "state-read")
	if err != nil {
		return nil, err
	}
	private, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("identity: unreadable state-read key")
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: private},
		(&jose.SignerOptions{}).WithType(homeJoinProofType).WithHeader("kid", bundle.ClientKeyThumbprint))
	if err != nil {
		return nil, err
	}
	report, digest := "", ""
	if len(reports) == 1 && reports[0] != nil {
		if report, err = reports[0].encode(); err != nil {
			return nil, err
		}
		digest = homeTokenHash(report)
	}
	proof, err := jwt.Signed(signer).Claims(homeJoinProofClaims{
		Claims: jwt.Claims{Issuer: bundle.Server.NodeRef, IssuedAt: jwt.NewNumericDate(now), ID: base64.RawURLEncoding.EncodeToString(randomHomeJoinBytes())},
		Method: http.MethodGet, Target: bundle.VerificationState, AppAddresses: bundle.takesAppAddresses(), Report: digest,
	}).Serialize()
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, bundle.VerificationState, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set(homeJoinProofHeader, proof)
	if report != "" {
		request.Header.Set(homeJoinReportHeader, report)
	}
	return request, nil
}

// acceptHomeJoinedState keeps a state that verifies under the bundle's issuer
// key, was signed within homeJoinedStateFresh and is not older than the one
// held. The Authority signs a state when it answers, so an older one is a
// recorded answer: without the age limit a server that holds no state yet, as
// after joining again, would take one from before a revocation.
func acceptHomeJoinedState(root string, bundle HomeTrustBundle, raw []byte) error {
	now := time.Now()
	claims, err := verifyHomeJoinedState(bundle, string(raw), now)
	if err != nil {
		return err
	}
	if now.Sub(claims.IssuedAt.Time()) > homeJoinedStateFresh {
		return fmt.Errorf("%w: the answered verification state is too old", errHomeJoinedStateClock)
	}
	if prior, priorErr := loadHomeJoinedState(root, bundle); priorErr == nil && claims.IssuedAt.Time().Before(prior.IssuedAt.Time()) {
		return fmt.Errorf("%w: the Authority answered an older verification state", errHomeJoinedStateClock)
	}
	if err := writeHomeJoinedState(root, bundle, claims, raw, now); err != nil {
		return err
	}
	if claims.GroupsRefreshedAt > 0 {
		groups, _ := json.Marshal(homeAccountGroupsRecord{Schema: homeAccountGroupsSchema, RefreshedAt: time.Unix(claims.GroupsRefreshedAt, 0).UTC(), Accounts: claims.Groups})
		if err := replaceHomeServed(root, homeAccountGroupsPath, groups); err != nil {
			return err
		}
		invalidateHomeAccountGroups(root)
	}
	invalidateHomeVerifier(root)
	return nil
}

// writeHomeJoinedState keeps the state and notes its age. The running verifier
// waits for both, so it sees no state without its note. A note that cannot be
// written costs only the personal app addresses. A state that names none needs no
// note; the one of an earlier state goes first, so that state, put back, opens
// nothing.
func writeHomeJoinedState(root string, bundle HomeTrustBundle, claims homeJoinedStateClaims, raw []byte, now time.Time) error {
	verifier, err := HomeVerifierFor(root)
	if err != nil {
		return err
	}
	verifier.mu.Lock()
	defer verifier.mu.Unlock()
	named := bundle.takesAppAddresses() && len(claims.AppAddresses) != 0
	if !named {
		removeHomeJoinedStateAge(verifier.root)
	}
	if err := replaceHomeServed(root, homeJoinedStateFile, raw); err != nil {
		return err
	}
	if named {
		_ = writeHomeJoinedStateAge(verifier.root, claims.IssuedAt.Time(), now.Sub(claims.IssuedAt.Time()))
	}
	return nil
}

// takesAppAddresses reports a joined Basement server's bundle. A Modern Homelab
// Cloud member gets no intermediate and takes no personal app address.
func (b HomeTrustBundle) takesAppAddresses() bool { return b.IntermediateCertificatePEM != "" }

// homeJoinedStateClient trusts the bundle's root beside the system roots and
// dials the Authority's LAN address for its Hub host when the bundle names
// one, so the read needs no zone; it falls back to DNS.
func homeJoinedStateClient(bundle HomeTrustBundle) *http.Client {
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	pool.AppendCertsFromPEM([]byte(bundle.RootCertificatePEM))
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if bundle.AuthorityLANAddress != "" {
				_, port, _ := net.SplitHostPort(address)
				if conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(bundle.AuthorityLANAddress, port)); err == nil {
					return conn, nil
				}
			}
			return dialer.DialContext(ctx, network, address)
		},
		ResponseHeaderTimeout: 10 * time.Second, MaxIdleConns: 2,
	}
	return &http.Client{Timeout: 15 * time.Second, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func loadHomeJoinedState(root string, bundle HomeTrustBundle) (homeJoinedStateClaims, error) {
	raw, err := readHomePrivate(root, homeJoinedStateFile, homeJoinedStateMax)
	if err != nil {
		return homeJoinedStateClaims{}, err
	}
	return verifyHomeJoinedState(bundle, string(raw), time.Now())
}

// loadHomeJoinedSnapshot is a joined server's verification snapshot: the
// Authority's device credential issuer from the bundle and the last state it
// verified. Without a state it fails, so nothing verifies before the first
// read.
func loadHomeJoinedSnapshot(root string, bundle HomeTrustBundle) (homeDeviceSnapshot, error) {
	// The issuer key is trusted to the bundle's expiry and not after it.
	if !time.Now().Before(bundle.ExpiresAt) {
		return homeDeviceSnapshot{}, ErrHomeJoinRefused
	}
	claims, err := loadHomeJoinedState(root, bundle)
	if err != nil {
		return homeDeviceSnapshot{}, err
	}
	public, _ := bundle.DeviceIssuer.Key.Key.(ed25519.PublicKey)
	snapshot := homeDeviceSnapshot{
		issuer: homeDeviceIssuerPublic{issuer: bundle.DeviceIssuer.Issuer, audience: bundle.DeviceIssuer.Audience, keyID: bundle.DeviceIssuer.KeyID, key: public},
		joined: true, stateAt: claims.IssuedAt.Time().UTC(),
		revokedDevices: map[string]bool{}, revokedAccounts: map[string]bool{}, appAddresses: map[string]homeJoinedStateAddress{},
	}
	if bundle.takesAppAddresses() {
		snapshot.note = readHomeJoinedStateAge(root)
		for _, address := range claims.AppAddresses {
			snapshot.appAddresses[address.Hash] = address
		}
	}
	for _, id := range claims.RevokedDevices {
		snapshot.revokedDevices[id] = true
	}
	for _, account := range append(claims.RevokedAccounts, bundle.RevokedSubjects...) {
		snapshot.revokedAccounts[account] = true
	}
	return snapshot, nil
}

// KeepHomeJoinedStateCurrent reads the Authority's verification state every
// homeJoinedStateRefresh on a joined server until ctx ends. A server that has
// not joined is checked again every homeJoinedStateIdle without a warning.
//
// relay (host:port, validated by ValidateHomeJoinedStateRelay) is set only on
// a Modern Homelab Cloud member: it reads through its own node's relay of the
// inter-site link and over no other path, looks for a trust every
// homeJoinedStateRelayIdle, and notes how each read ended for Verify.
//
// table is the Access Gate's route table of this server. A joined Basement
// server reports from it which applications take a personal address.
func KeepHomeJoinedStateCurrent(ctx context.Context, root, relay string, table []accessgatetable.Route) {
	delay, failing, started := time.Duration(0), false, false
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if !homeJoined(root) {
			delay = homeJoinedStateIdle
			if relay != "" {
				delay = homeJoinedStateRelayIdle
			}
			continue
		}
		read, cancel := context.WithTimeout(ctx, 20*time.Second)
		var err error
		if relay == "" {
			if !started {
				keepHomeJoinedStateAge(root, true)
			}
			started = true
			err = reportHomeJoinedState(read, root, table, time.Now())
			keepHomeJoinedStateAge(root, false)
		} else {
			err = refreshHomeJoinedStateByRelay(read, root, relay)
		}
		cancel()
		switch {
		case err != nil && !failing:
			slog.Warn("the Authority's verification state was not read; new browser sessions fail closed; issued credentials, open sessions and personal app addresses end within the hour", "error", err)
			failing = true
		case err == nil && failing:
			slog.Info("the Authority's verification state is current again")
			failing = false
		}
		delay = homeJoinedStateRefresh
	}
}

// ValidateHomeJoinedStateRelay admits only host:port.
func ValidateHomeJoinedStateRelay(relay string) error {
	host, port, err := net.SplitHostPort(relay)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || number == 0 || host == "" || strings.ContainsAny(host, "/@?# ") {
		return errors.New("identity: the joined-state relay must be host:port")
	}
	return nil
}

// refreshHomeJoinedStateByRelay is one read of a Cloud member and the note of
// its outcome.
func refreshHomeJoinedStateByRelay(ctx context.Context, root, relay string) error {
	bundle, err := LoadHomeJoinedTrust(root)
	if err != nil {
		return err
	}
	err = readHomeJoinedState(ctx, root, bundle, homeJoinedStateRelayClient, relay, nil, time.Now())
	if ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
		return err
	}
	outcome := homeJoinedStateReadCurrent
	var failed *homeJoinedStateReadError
	if errors.As(err, &failed) {
		outcome = failed.outcome
	}
	raw, marshalErr := json.Marshal(homeJoinedStateRead{Schema: homeJoinedStateReadSchema, Outcome: outcome, At: time.Now().UTC(), TrustIssuedAt: bundle.IssuedAt.UTC()})
	if marshalErr != nil {
		return errors.Join(err, marshalErr)
	}
	return errors.Join(err, writeHomePrivate(root, homeJoinedStateReadPath, raw, false))
}

// homeJoinedStateRelayClient dials exactly the relay: no proxy, no redirect.
var homeJoinedStateRelayClient = &http.Client{
	Timeout: 15 * time.Second,
	Transport: &http.Transport{
		Proxy: nil, DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		ResponseHeaderTimeout: 10 * time.Second, DisableKeepAlives: true,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func readHomeJoinedStateRead(root string) (homeJoinedStateRead, error) {
	var read homeJoinedStateRead
	raw, err := readHomePrivate(root, homeJoinedStateReadPath, 4<<10)
	if err != nil {
		return read, err
	}
	if decodeHomeJoinStrict(raw, &read) != nil || read.Schema != homeJoinedStateReadSchema {
		return homeJoinedStateRead{}, ErrHomeJoinRefused
	}
	return read, nil
}

// loadHomeJoinedStateRead is the outcome of a recent read under exactly this
// trust, or "" when there is none.
func loadHomeJoinedStateRead(root string, bundle HomeTrustBundle, now time.Time) string {
	read, err := readHomeJoinedStateRead(root)
	if err != nil || !read.TrustIssuedAt.Equal(bundle.IssuedAt) || now.Sub(read.At).Abs() > homeJoinedStateReadRecent {
		return ""
	}
	return read.Outcome
}

func removeHomePrivate(root, path string) error {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	return os.Remove(filepath.Join(absolute, filepath.FromSlash(path)))
}

// HomeJoinedStatus is a joined server's view of its Authority.
type HomeJoinedStatus struct {
	AuthoritySiteRef  string     `json:"authoritySiteRef"`
	RootFingerprint   string     `json:"rootFingerprint"`
	Hostnames         []string   `json:"hostnames"`
	ExpiresAt         time.Time  `json:"expiresAt"`
	VerificationState string     `json:"verificationState"`
	StateAt           *time.Time `json:"stateAt,omitempty"`
	// Current is true while new browser sessions open here.
	Current bool `json:"current"`
}

// LoadHomeJoinedStatus reports the installed trust and the age of the last
// verified state.
func LoadHomeJoinedStatus(root string, now time.Time) (HomeJoinedStatus, error) {
	bundle, err := LoadHomeJoinedTrust(root)
	if err != nil {
		return HomeJoinedStatus{}, err
	}
	return homeJoinedStatus(root, bundle, now), nil
}

func homeJoinedStatus(root string, bundle HomeTrustBundle, now time.Time) HomeJoinedStatus {
	fingerprint, _ := HomeTrustBundleRootFingerprint(bundle)
	status := HomeJoinedStatus{AuthoritySiteRef: bundle.AuthoritySiteRef, RootFingerprint: fingerprint, Hostnames: bundle.Server.Hostnames,
		ExpiresAt: bundle.ExpiresAt, VerificationState: bundle.VerificationState}
	if claims, stateErr := loadHomeJoinedState(root, bundle); stateErr == nil {
		at := claims.IssuedAt.Time().UTC()
		status.StateAt, status.Current = &at, now.Sub(at) <= homeJoinedStateFresh && !at.After(now.Add(HomeClockLeeway))
	}
	return status
}
