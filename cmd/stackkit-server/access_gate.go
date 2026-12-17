package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/ownapplication"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/auth/accessgate"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/stackkitmcp"
)

// accessGateRoutesEnvironment is the compiler-owned route table the core
// Compose artifact gives this process.
const accessGateRoutesEnvironment = "STACKKIT_ACCESS_GATE_ROUTES"

func init() {
	if accessgate.DBSCRegisterPath != identity.HomeDBSCRegisterPath || accessgate.DBSCRefreshPath != identity.HomeDBSCRefreshPath {
		panic("stackkit-server: the Access Gate and the identity verifier must agree on the DBSC paths")
	}
	if accessgate.LaunchPath != identity.HomeLaunchPath || accessgate.HeaderAppPass != identity.HomeAppPassHeader || accessgate.HeaderAppOIDC != identity.HomeAppOIDCHeader {
		panic("stackkit-server: the Access Gate and the identity verifier must agree on the launch path and app credential headers")
	}
	if accessgate.KombifyLaunchPath != identity.HomeKombifyLaunchPath || accessgate.KombifySessionCookie != identity.HomeKombifySessionCookie {
		panic("stackkit-server: the Access Gate and the identity verifier must agree on the kombify launch path and session cookie")
	}
}

// loadAccessGateTable reads and validates the route table. A missing or
// invalid table fails closed: the process does not start, so every
// forward-auth call fails and every gated route stays closed.
func loadAccessGateTable() (accessgate.Table, error) {
	raw := os.Getenv(accessGateRoutesEnvironment)
	if strings.TrimSpace(raw) == "" {
		return accessgate.Table{}, fmt.Errorf("%s is required with --access-gate-listen", accessGateRoutesEnvironment)
	}
	return accessgate.ParseTable([]byte(raw))
}

// accessGateAppHosts are the hosts with a route the Owner opened to app
// passes away; the Hub issues passes for these only.
func accessGateAppHosts(table accessgate.Table) []string {
	hosts := []string{}
	for _, route := range table.Routes {
		if route.AppAccessAway && !slices.Contains(hosts, route.Host) {
			hosts = append(hosts, route.Host)
		}
	}
	slices.Sort(hosts)
	return hosts
}

// accessGateAppOIDCHosts are the hosts with a route that admits Hub-issued,
// device-bound Pocket ID app OIDC sessions (personal Vault routes and
// Owner-opened away user apps); the Hub issues app OIDC sessions for these only.
func accessGateAppOIDCHosts(table accessgate.Table) []string {
	hosts := []string{}
	for _, route := range table.Routes {
		if route.AppOIDCSessionAllowed(route.Path) && !slices.Contains(hosts, route.Host) {
			hosts = append(hosts, route.Host)
		}
	}
	slices.Sort(hosts)
	return hosts
}

// accessGateLaunchHosts are the hosts with a personal user/Vault route a browser session
// opens; the Hub signs launch proofs for these only.
func accessGateLaunchHosts(table accessgate.Table) []string {
	hosts := []string{}
	for _, route := range table.Routes {
		if route.BrowserSessionAllowed(route.Path) && !slices.Contains(hosts, route.Host) {
			hosts = append(hosts, route.Host)
		}
	}
	slices.Sort(hosts)
	return hosts
}

// accessGateKombifyLaunchHosts are the hosts with an AuthenticationHuman
// PrivilegeUser route that admits kombify-account sessions (excludes Vault and
// every privileged route).
func accessGateKombifyLaunchHosts(table accessgate.Table) []string {
	hosts := []string{}
	for _, route := range table.Routes {
		if route.KombifySessionAllowed(route.Path) && !slices.Contains(hosts, route.Host) {
			hosts = append(hosts, route.Host)
		}
	}
	slices.Sort(hosts)
	return hosts
}

// newAccessGateServer is the Access Gate listener. It answers the routers'
// forward-auth calls only and carries no API key, CORS or other route: the
// router reaches it inside the core network, and no host port publishes it.
func newAccessGateServer(baseDir, listen string, table accessgate.Table) (*http.Server, error) {
	options := accessgate.Options{
		Devices: identityDeviceVerifier{root: baseDir}, Browsers: identityBrowserSessions{root: baseDir},
		Launcher: identityLauncher{root: baseDir}, AppPasses: identityAppPasses{root: baseDir},
		AppOIDC: identityAppOIDCSessions{root: baseDir}, Agents: identityAgentEnvelopes{root: baseDir},
	}
	if identity.HomeKombifySignInFeatureEnabled() {
		options.KombifySessions = identityKombifySessions{root: baseDir}
		options.KombifyLauncher = identityKombifyLauncher{root: baseDir}
	}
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
		if _, known := catalogHosts[host]; known {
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
	return &http.Server{
		Addr: listen, Handler: mux,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second,
		MaxHeaderBytes: 256 << 10,
	}, nil
}

func serveAccessGate(server *http.Server) {
	servePlainListener("access gate", server)
}

// servePlainListener serves a core-network listener the routers call; a
// failure stops the process, so the service restarts instead of half-running.
func servePlainListener(name string, server *http.Server) {
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error(name+" listener failed", "error", err)
			os.Exit(1)
		}
	}()
	slog.Info(name+" listening", "addr", server.Addr)
}

// withHouseholdGroups adds the account's household groups from the
// Authority's projection; unknown groups stay unknown, and the gate refuses
// a grouped route away for them.
func withHouseholdGroups(root string, principal accessgate.Principal) accessgate.Principal {
	principal.Groups, principal.GroupsKnown = identity.HomeAccountGroups(root, principal.Subject, time.Now())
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

// identityMCPAgentEnvelopes is the /mcp side of the agent class: it verifies
// the envelope the gate admitted with the exact body and spends the gate's
// admission (identity.ConsumeHomeAgentEnvelope).
type identityMCPAgentEnvelopes struct{ root string }

func (a identityMCPAgentEnvelopes) ConsumeAgentEnvelope(envelope, method, path string, body []byte) (stackkitmcp.AgentEnvelopePrincipal, error) {
	principal, err := identity.ConsumeHomeAgentEnvelope(a.root, envelope, method, path, body, time.Now())
	if err != nil {
		return stackkitmcp.AgentEnvelopePrincipal{}, err
	}
	slog.Info("agent call reached /mcp", "sub", principal.CloudSubject, "act", principal.AgentInstance, "lid", principal.LeaseID, "jti", principal.JTI)
	return stackkitmcp.AgentEnvelopePrincipal{
		Account: principal.Account, AgentInstance: principal.AgentInstance, LeaseID: principal.LeaseID, Capability: principal.Capability,
		LinkRef: principal.LinkRef,
	}, nil
}

// accessGateHosts are every host of the route table.
func accessGateHosts(table accessgate.Table) []string {
	hosts := []string{}
	for _, route := range table.Routes {
		if !slices.Contains(hosts, route.Host) {
			hosts = append(hosts, route.Host)
		}
	}
	return hosts
}
