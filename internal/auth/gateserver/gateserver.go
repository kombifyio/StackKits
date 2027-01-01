// Package gateserver is the Access Gate listener of stackkit-server: the
// gate bound to the identity seams of internal/identity, the own-application
// route expansion and the DBSC endpoints. stackkit-server serves it as it
// is, so a test of this listener runs the production wiring.
package gateserver

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/auth/accessgate"
	"github.com/kombifyio/stackkits/internal/auth/passkeyguard"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/ownapplication"
)

func init() {
	if accessgate.DBSCRegisterPath != identity.HomeDBSCRegisterPath || accessgate.DBSCRefreshPath != identity.HomeDBSCRefreshPath {
		panic("gateserver: the Access Gate and the identity verifier must agree on the DBSC paths")
	}
	if accessgate.LaunchPath != identity.HomeLaunchPath || accessgate.HeaderAppPass != identity.HomeAppPassHeader || accessgate.HeaderAppOIDC != identity.HomeAppOIDCHeader {
		panic("gateserver: the Access Gate and the identity verifier must agree on the launch path and app credential headers")
	}
	if accessgate.KombifyLaunchPath != identity.HomeKombifyLaunchPath || accessgate.KombifySessionCookie != identity.HomeKombifySessionCookie {
		panic("gateserver: the Access Gate and the identity verifier must agree on the kombify launch path and session cookie")
	}
}

// New is the Access Gate listener of stackkit-server. It answers the routers'
// forward-auth calls and the few requests they route here, and carries no API
// key, CORS or other route: the
// router reaches it inside the core network, and no host port publishes it.
// arrivals receives which listener each admitted request used.
func New(baseDir, listen string, table accessgate.Table, arrivals *accessgatetable.Arrivals) (*http.Server, error) {
	options := Options(baseDir)
	options.Arrivals = arrivals
	handler, err := Handler(baseDir, table, options)
	if err != nil {
		return nil, err
	}
	return &http.Server{
		Addr: listen, Handler: handler,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second,
		MaxHeaderBytes: 256 << 10,
	}, nil
}

// Options binds every gate seam to the identity root; the kombify-account
// seams only while their feature flag is on.
func Options(baseDir string) accessgate.Options {
	options := accessgate.Options{
		Devices: identityDeviceVerifier{root: baseDir}, Browsers: identityBrowserSessions{root: baseDir},
		Frames:   identityFrameSessions{root: baseDir},
		Launcher: identityLauncher{root: baseDir}, AppPasses: identityAppPasses{root: baseDir},
		AppOIDC: identityAppOIDCSessions{root: baseDir}, Agents: identityAgentEnvelopes{root: baseDir},
		AppSignIns: custodyAppSignIns{directory: applicationSignInDir},
		AppHosts:   identityAppHosts{root: baseDir}, AppAccess: newApplicationAccess(),
	}
	if identity.HomeKombifySignInFeatureEnabled() {
		options.KombifySessions = identityKombifySessions{root: baseDir}
		options.KombifyLauncher = identityKombifyLauncher{root: baseDir}
	}
	return options
}

// Handler is the listener's routing: the remote and both LAN gate paths, with
// the own-application route expansion, the DBSC endpoints, and the guard of
// Pocket ID's passkey registration.
func Handler(baseDir string, table accessgate.Table, options accessgate.Options) (http.Handler, error) {
	baseGate, err := accessgate.New(table, options)
	if err != nil {
		return nil, err
	}
	catalogHosts := make(map[string]struct{}, len(table.Routes))
	for _, route := range table.Routes {
		catalogHosts[route.Host] = struct{}{}
	}
	// Catalog requests never read own custody. File identity, size and mtime
	// invalidate the own-only cache, including atomic replacement and deletion.
	var mu sync.Mutex
	var previous []os.FileInfo
	var encoded string
	var gate *accessgate.Gate
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Header.Get("X-Forwarded-Host")
		if _, known := catalogHosts[host]; known || baseGate.AppHostName(host) {
			baseGate.ServeHTTP(w, r)
			return
		}
		mu.Lock()
		currentInfo := []os.FileInfo{nil, nil}
		for n, name := range []string{".stackkit/own-applications/state.json", localevidence.HomeAuthorityPublicRelPath} {
			currentInfo[n], _ = os.Lstat(filepath.Join(baseDir, name))
		}
		same := len(previous) == len(currentInfo)
		if same {
			for n, info := range currentInfo {
				old := previous[n]
				if (old == nil) != (info == nil) || old != nil && (!os.SameFile(old, info) || old.Size() != info.Size() || !old.ModTime().Equal(info.ModTime())) {
					same = false
					break
				}
			}
		}
		if !same || gate == nil {
			expanded, e := ownapplication.AccessTable(baseDir, table)
			if e != nil {
				expanded = table
				slog.Warn("own application route custody unavailable; own routes closed")
			}
			raw, _ := json.Marshal(expanded)
			if gate == nil || encoded != string(raw) {
				candidate, e := accessgate.New(expanded, options)
				if e == nil {
					gate = candidate
					encoded = string(raw)
				} else {
					gate = baseGate
					encoded = ""
				}
			}
			previous = currentInfo
		}
		current := gate
		mu.Unlock()
		current.ServeHTTP(w, r)
	})
	mux := http.NewServeMux()
	mux.Handle(accessgate.PathLAN, handler)
	mux.Handle(accessgate.PathLANSession, handler)
	mux.Handle(accessgate.PathRemote, handler)
	// The DBSC endpoints answer 2xx bodies, which a forward-auth call cannot
	// carry; a router per gated host sends them here (identity.HomeDBSCHandler).
	mux.Handle(identity.HomeDBSCRegisterPath, identity.HomeDBSCHandler(baseDir))
	mux.Handle(identity.HomeDBSCRefreshPath, identity.HomeDBSCHandler(baseDir))
	firstPages{
		table: table, gate: baseGate, lanCredential: serverCustodyDir + "/" + localevidence.StackKitServerHubLANCredentialFile,
	}.register(mux)
	newHomeSignIn(baseGate).register(mux)
	sessions := applicationSessions{gate: baseGate, table: table, accounts: applicationSignInDir}
	mux.HandleFunc(accessgate.ApplicationSessionPath, sessions.serveSession)
	mux.HandleFunc(accessgatetable.ApplicationServiceWorkerPath, sessions.serveWorker)
	passkeyguard.New(baseDir, localowner.PocketIDLocalAPI()).
		WithHub(func() (string, error) { return identity.HomeHubURL(baseDir) }).
		Register(mux)
	return mux, nil
}

// withHouseholdGroups adds the account's household groups from the
// Authority's projection and the apps this device has to activate at home;
// unknown groups stay unknown, and the gate refuses a grouped route away for
// them.
func withHouseholdGroups(root string, principal accessgate.Principal) accessgate.Principal {
	now := time.Now()
	principal.Groups, principal.GroupsKnown = identity.HomeAccountGroups(root, principal.Subject, now)
	principal.ToActivate = identity.HomeAppsToActivate(root, principal.Subject, principal.Device, now)
	return principal
}

// identityDeviceVerifier is the gate's device-proof seam bound to the
// verifier export of internal/identity: one process-wide HomeVerifier, the
// route origin from the gate's own route table, the credential and proof from
// the request's "Authorization: DPoP" and "DPoP" headers.
type identityDeviceVerifier struct{ root string }

func (v identityDeviceVerifier) VerifyDeviceProof(_ context.Context, proof accessgate.DeviceProof) (accessgate.Principal, error) {
	verifier, err := identity.HomeVerifierFor(v.root)
	if err != nil {
		return accessgate.Principal{}, err
	}
	credential, dpop, err := identity.ParseHomeDeviceAuthorization(proof.Header)
	if err != nil {
		return accessgate.Principal{}, err
	}
	result, err := verifier.Authenticate(identity.HomeDeviceRequest{
		Method: proof.Method, RouteOrigin: proof.RouteOrigin, Path: proof.Path,
		Credential: credential, Proof: dpop,
	})
	if err != nil {
		return accessgate.Principal{}, err
	}
	return withHouseholdGroups(v.root, accessgate.Principal{
		Subject: result.Subject, Device: result.Device, AuthMethod: accessgate.AuthMethodDeviceProof, ExpiresAt: result.ExpiresAt,
		CustodyFrom: verifier.CustodyFrom(result.Device), UserVerifiedAt: result.UserVerifiedAt,
	}), nil
}

// identityBrowserSessions verifies the gate's per-host session cookie. The
// listener class is the gate path the router called.
type identityBrowserSessions struct{ root string }

func (s identityBrowserSessions) VerifyBrowserSession(_ context.Context, host string, request *http.Request) (accessgate.Principal, error) {
	var value string
	count := 0
	for _, cookie := range request.Cookies() {
		if cookie.Name == accessgate.SessionCookie {
			value, count = cookie.Value, count+1
		}
	}
	if count != 1 {
		return accessgate.Principal{}, identity.ErrHomeAccessDenied
	}
	verifier, err := identity.HomeVerifierFor(s.root)
	if err != nil {
		return accessgate.Principal{}, err
	}
	session, err := verifier.VerifyHomeBrowserSession(value, host, request.URL.Path != accessgate.PathLAN)
	if err != nil {
		return accessgate.Principal{}, err
	}
	return withHouseholdGroups(s.root, accessgate.Principal{
		Subject: session.Account, Device: session.Device, AuthMethod: accessgate.AuthMethodHomelabPasskey, ExpiresAt: session.ExpiresAt,
		CustodyFrom: verifier.CustodyFrom(session.Device), UserVerifiedAt: session.UserVerifiedAt,
	}), nil
}

// identityFrameSessions mints and verifies the session of a page kombify shows
// in a frame.
type identityFrameSessions struct{ root string }

func (s identityFrameSessions) IssueFrameSession(_ context.Context, host string, principal accessgate.Principal, home bool) (string, time.Duration, error) {
	return identity.IssueHomeFrameSession(s.root, principal.Subject, principal.Device, host, home, time.Now())
}

func (s identityFrameSessions) VerifyFrameSession(_ context.Context, host string, request *http.Request) (accessgate.Principal, error) {
	var value string
	count := 0
	for _, cookie := range request.Cookies() {
		if cookie.Name == accessgate.FrameSessionCookie {
			value, count = cookie.Value, count+1
		}
	}
	if count != 1 {
		return accessgate.Principal{}, identity.ErrHomeAccessDenied
	}
	verifier, err := identity.HomeVerifierFor(s.root)
	if err != nil {
		return accessgate.Principal{}, err
	}
	session, err := verifier.VerifyHomeFrameSession(value, host, request.URL.Path != accessgate.PathLAN)
	if err != nil {
		return accessgate.Principal{}, err
	}
	return withHouseholdGroups(s.root, accessgate.Principal{
		Subject: session.Account, Device: session.Device, AuthMethod: accessgate.AuthMethodHomelabPasskey, ExpiresAt: session.ExpiresAt,
		CustodyFrom: verifier.CustodyFrom(session.Device),
	}), nil
}

// identityKombifySessions verifies the gate's separate device-less kombify
// session cookie. It never sets Principal.Device.
type identityKombifySessions struct{ root string }

func (s identityKombifySessions) VerifyKombifySession(_ context.Context, host string, request *http.Request) (accessgate.Principal, error) {
	var value string
	count := 0
	for _, cookie := range request.Cookies() {
		if cookie.Name == accessgate.KombifySessionCookie {
			value, count = cookie.Value, count+1
		}
	}
	if count != 1 {
		return accessgate.Principal{}, identity.ErrHomeAccessDenied
	}
	verifier, err := identity.HomeVerifierFor(s.root)
	if err != nil {
		return accessgate.Principal{}, err
	}
	session, err := verifier.VerifyHomeKombifySession(value, host)
	if err != nil {
		return accessgate.Principal{}, err
	}
	return withHouseholdGroups(s.root, accessgate.Principal{
		Subject: session.Account, AuthMethod: accessgate.AuthMethodKombifyAccount, ExpiresAt: session.ExpiresAt,
	}), nil
}

// identityKombifyLauncher exchanges single-use kombify launch codes for 1-hour
// device-less sessions without DBSC.
type identityKombifyLauncher struct{ root string }

func (l identityKombifyLauncher) CompleteKombifyLaunch(_ context.Context, launch accessgate.KombifyLaunchRequest) (string, time.Duration, error) {
	verifier, err := identity.HomeVerifierFor(l.root)
	if err != nil {
		return "", 0, err
	}
	value, session, err := verifier.ExchangeHomeKombifyLaunch(identity.HomeKombifyLaunchExchange{
		Host: launch.Host, Code: launch.Code, State: launch.State, Target: launch.Target,
	})
	if err != nil {
		return "", 0, err
	}
	slog.Info("kombify browser session started", "host", launch.Host, "expiresAt", session.ExpiresAt)
	return value, session.ExpiresAt.Sub(session.IssuedAt), nil
}

// identityLauncher sends browsers to the Hub and exchanges its launch proofs.
type identityLauncher struct{ root string }

func (l identityLauncher) LaunchURL(target, state string) (string, error) {
	return identity.HomeLaunchURL(l.root, target, state)
}

// HubURL is the Hub page a refused browser is led to.
func (l identityLauncher) HubURL() (string, error) { return identity.HomeHubURL(l.root) }

func (l identityLauncher) CompleteLaunch(_ context.Context, launch accessgate.LaunchRequest) (string, time.Duration, error) {
	verifier, err := identity.HomeVerifierFor(l.root)
	if err != nil {
		return "", 0, err
	}
	caller, err := verifier.AuthenticateLaunch(identity.HomeLaunch{
		Host: launch.Host, Credential: launch.Credential, Proof: launch.Proof, State: launch.State, Target: launch.Target,
	})
	if err != nil {
		return "", 0, err
	}
	now := time.Now()
	value, session, err := identity.IssueHomeBrowserSession(l.root, caller, launch.Host, launch.Home, now)
	if err != nil {
		return "", 0, err
	}
	slog.Info("browser session started", "host", launch.Host, "device", caller.Device, "home", launch.Home, "expiresAt", session.ExpiresAt)
	return value, session.ExpiresAt.Sub(now), nil
}

// SessionRegistration offers a browser-native device-bound session for the
// launch cookie just issued (DBSC); the browser may ignore it.
func (l identityLauncher) SessionRegistration(session string) string {
	return identity.HomeDBSCRegistration(l.root, session, time.Now())
}

// identityAppPasses verifies app passes against the Authority's records.
type identityAppPasses struct{ root string }

func (a identityAppPasses) VerifyAppPass(_ context.Context, host, pass string) (accessgate.Principal, error) {
	verifier, err := identity.HomeVerifierFor(a.root)
	if err != nil {
		return accessgate.Principal{}, err
	}
	record, err := verifier.VerifyHomeAppPass(pass, host)
	if err != nil {
		return accessgate.Principal{}, err
	}
	return withHouseholdGroups(a.root, accessgate.Principal{
		Subject: record.Account, Device: record.Device, AuthMethod: accessgate.AuthMethodAppPass, ExpiresAt: record.ExpiresAt,
	}), nil
}

// identityAppOIDCSessions verifies Hub-issued, device-bound Pocket ID app OIDC
// sessions against the Authority's records.
type identityAppOIDCSessions struct{ root string }

func (a identityAppOIDCSessions) VerifyAppOIDCSession(_ context.Context, host, credential string) (accessgate.Principal, error) {
	verifier, err := identity.HomeVerifierFor(a.root)
	if err != nil {
		return accessgate.Principal{}, err
	}
	record, err := verifier.VerifyHomeAppOIDCSession(credential, host)
	if err != nil {
		return accessgate.Principal{}, err
	}
	return withHouseholdGroups(a.root, accessgate.Principal{
		Subject: record.Account, Device: record.Device, AuthMethod: accessgate.AuthMethodAppOIDC, ExpiresAt: record.ExpiresAt,
	}), nil
}

// identityAgentEnvelopes verifies a Gateway-signed agent envelope against the
// key pinned at linking (identity.VerifyHomeAgentEnvelope) and maps it to the
// Homelab account it acts for, whose household groups are its ceiling. The
// envelope is never logged; its subject, agent instance, lease and jti are.
type identityAgentEnvelopes struct{ root string }

func (a identityAgentEnvelopes) VerifyAgentEnvelope(_ context.Context, request accessgate.AgentRequest) (accessgate.Principal, error) {
	principal, err := identity.VerifyHomeAgentEnvelope(a.root, identity.HomeAgentRequest{
		Method: request.Method, Target: request.Target, Envelope: request.Envelope,
	}, time.Now())
	if err != nil {
		slog.Info("agent envelope refused", "reason_code", string(accessgate.ReasonAgentEnvelopeUnverified))
		return accessgate.Principal{}, err
	}
	slog.Info("agent envelope admitted", "sub", principal.CloudSubject, "act", principal.AgentInstance, "lid", principal.LeaseID,
		"jti", principal.JTI, "cap", principal.Capability, "target", request.Target)
	// The verifier accepts an envelope until exp plus the leeway; the gate's
	// admission uses the same limit, so an ID is never spent and then refused.
	return withHouseholdGroups(a.root, accessgate.Principal{
		Subject: principal.Account, AuthMethod: accessgate.AuthMethodAgentEnvelope, ExpiresAt: principal.ExpiresAt.Add(identity.HomeAgentEnvelopeLeeway),
	}), nil
}

// applicationSignInDir is where the core mounts the application passwords
// Apply mints (localevidence.EnsureApplicationSignIn), read-only.
const applicationSignInDir = serverCustodyDir + "/" + localevidence.ApplicationSignInDir

// serverCustodyDir is the stackkit-server custody as the core mounts it.
const serverCustodyDir = "/run/stackkit-server"

// custodyAppSignIns reads an application's password at each use, so a password
// Apply minted after this server started counts without a restart.
type custodyAppSignIns struct{ directory string }

func (a custodyAppSignIns) ApplicationPassword(name string) (string, error) {
	password, err := localevidence.ReadApplicationSignIn(a.directory, name)
	if err != nil {
		slog.Warn("the application's own password is not available; it will ask for one", "application", name)
	}
	return password, err
}
