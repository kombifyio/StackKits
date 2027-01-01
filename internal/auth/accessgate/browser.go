package accessgate

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
)

// Browser sessions and app passes (homelab identity target §6.3, §12). A
// browser carries no per-request proof: the gate sends a navigation without
// a session to the Hub with a fresh launch state, the Hub signs a 60 second
// launch proof with the device key, and the gate exchanges it at LaunchPath
// on the same host for a host-only session cookie recorded against the
// device. A third-party app sends its per-device app pass in HeaderAppPass on
// the routes the Owner opened to apps away.
const (
	// LaunchPath is reserved on every gated host for the device-bound launch exchange.
	LaunchPath = "/.well-known/stackkit/launch"
	// KombifyLaunchPath is reserved on user-route hosts for the device-less
	// kombify-account browser launch exchange (D-2026-12-16-08). Vault-only and
	// privileged hosts refuse it fail-closed before any launcher runs.
	KombifyLaunchPath = "/.well-known/stackkit/kombify-launch"
	// DBSCRegisterPath and DBSCRefreshPath are the browser-native device-bound
	// session endpoints (identity.HomeDBSCHandler), reserved on every gated host.
	// They answer 2xx bodies a forward-auth call cannot carry, so the gate only
	// lets them through to the Gate listener, which authenticates them itself.
	DBSCRegisterPath = "/.well-known/stackkit/dbsc/register"
	DBSCRefreshPath  = "/.well-known/stackkit/dbsc/refresh"
	// SessionCookie is the gate's per-host device-backed browser session.
	SessionCookie = "__Host-stackkit-session"
	// KombifySessionCookie is the gate's per-host device-less kombify-account
	// browser session (D-2026-12-16-08). Keeping it separate from SessionCookie
	// ensures a kombify launch on a mixed host never overwrites a passkey/Vault
	// session and never presents a kombify token to VerifyBrowserSession or DBSC.
	KombifySessionCookie = "__Host-stackkit-kombify-session"
	// LaunchStateCookie binds a Hub launch round-trip to the browser the gate
	// redirected to the Hub. The gate mints it before the user chooses between
	// homelab passkey and kombify sign-in at the Hub and clears it on exchange.
	LaunchStateCookie = "__Host-stackkit-launch"
	// DeviceLaunchCookie with the value "1" says that the browser belongs to a
	// connected device's app, which answers the Hub launch itself. At home the
	// gate then leads a page load without a session to the Hub instead of to
	// TinyAuth, whose sign-in needs Pocket ID. The app sets it for the host; it
	// chooses the way to sign in and grants nothing.
	DeviceLaunchCookie = "__Host-stackkit-device-launch"

	launchStateLifetime       = 5 * time.Minute
	kombifySessionMaxLifetime = time.Hour

	reopenCookie         = "__Host-stackkit-reopen"
	reopenCookieLifetime = 30 * time.Second
)

// BrowserLauncher is the gate's seam to the Hub launch (internal/identity).
type BrowserLauncher interface {
	// LaunchURL is the Hub page a browser without a session is sent to.
	LaunchURL(target, state string) (string, error)
	// CompleteLaunch admits a launch proof and returns the session value and
	// its lifetime: four hours when the launch came through the LAN
	// listener (Home), one hour otherwise.
	CompleteLaunch(ctx context.Context, launch LaunchRequest) (string, time.Duration, error)
}

// LaunchRequest is one launch exchange as the gate observed it.
type LaunchRequest struct {
	Host       string
	Credential string
	Proof      string
	State      string
	Target     string
	Home       bool
}

// KombifyBrowserLauncher exchanges a device-less kombify-account launch code
// for a host-scoped kombify-account session (capped at 1 h, no DBSC).
type KombifyBrowserLauncher interface {
	CompleteKombifyLaunch(ctx context.Context, launch KombifyLaunchRequest) (string, time.Duration, error)
}

// KombifyLaunchRequest is one device-less kombify-account launch exchange.
type KombifyLaunchRequest struct {
	Host   string
	Code   string
	State  string
	Target string
	Home   bool
}

// SessionRegistrar is an optional seam of the launcher: the browser-native
// device-bound session offer (DBSC, "Secure-Session-Registration") for a
// session value the launch just issued. A browser that supports DBSC registers
// a key and renews a short-lived cookie with it; any other browser ignores the
// header and keeps the launch session.
type SessionRegistrar interface {
	SessionRegistration(session string) string
}

// SessionRegistrationHeader is the DBSC offer header.
const SessionRegistrationHeader = "Secure-Session-Registration"

// AppPassVerifier verifies an app pass for one host.
type AppPassVerifier interface {
	VerifyAppPass(ctx context.Context, host, pass string) (Principal, error)
}

// AppOIDCSessionVerifier verifies a Hub-issued, device-bound Pocket ID app OIDC
// session credential for one host (homelab identity target §6.3).
type AppOIDCSessionVerifier interface {
	VerifyAppOIDCSession(ctx context.Context, host, credential string) (Principal, error)
}

// ApplicationSignIns reads the password this server minted for an application
// tool the gate signs in to (Route.ApplicationSignIn). On an error the request
// goes on without it and the application asks for its password itself.
type ApplicationSignIns interface {
	ApplicationPassword(name string) (string, error)
}

// completeLaunch exchanges the launch at LaunchPath for a session: the
// query's state must equal this browser's launch cookie on this host.
func (g *Gate) completeLaunch(ctx context.Context, request Request, host string, remote bool) Decision {
	if g.launcher == nil {
		return deny(http.StatusForbidden, ReasonBrowserSessionsUnavailable)
	}
	_, rawQuery, _ := strings.Cut(request.URI, "?")
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return deny(http.StatusBadRequest, ReasonLaunchMalformed)
	}
	values := map[string]string{}
	for _, name := range []string{"state", "credential", "proof", "target"} {
		if len(query[name]) != 1 || query[name][0] == "" {
			return deny(http.StatusBadRequest, ReasonLaunchMalformed)
		}
		values[name] = query[name][0]
	}
	if !validLaunchTarget(values["target"], host) {
		return deny(http.StatusBadRequest, ReasonLaunchMalformed)
	}
	state, ok := singleCookie(request.Header, LaunchStateCookie)
	if !ok || subtle.ConstantTimeCompare([]byte(state), []byte(values["state"])) != 1 {
		return deny(http.StatusForbidden, ReasonLaunchStateMismatch)
	}
	session, lifetime, err := g.launcher.CompleteLaunch(ctx, LaunchRequest{
		Host: host, Credential: values["credential"], Proof: values["proof"], State: values["state"], Target: values["target"], Home: !remote,
	})
	if err != nil || session == "" || lifetime <= 0 {
		return deny(http.StatusUnauthorized, ReasonLaunchRefused)
	}
	if g.launchNeedsPasskey(ctx, request, host, values["target"], session) {
		// No session starts that the page would refuse at once.
		target, _ := url.Parse(values["target"])
		again := request
		again.URI = target.RequestURI()
		return g.sendToHubForPasskey(again, host, http.MethodGet)
	}
	decision := Decision{Status: http.StatusFound, Reason: ReasonBrowserSessionStarted, Redirect: values["target"], Cookies: []*http.Cookie{
		hostCookie(SessionCookie, session, lifetime),
		hostCookie(LaunchStateCookie, "", -1),
	}}
	if registrar, ok := g.launcher.(SessionRegistrar); ok {
		if offer := registrar.SessionRegistration(session); offer != "" {
			decision.Response = http.Header{SessionRegistrationHeader: {offer}}
		}
	}
	return decision
}

// launchNeedsPasskey reports that the session just made carries a passkey too
// old for the page it was made for.
func (g *Gate) launchNeedsPasskey(ctx context.Context, request Request, host, target, session string) bool {
	parsed, err := url.Parse(target)
	if err != nil || request.HTTP == nil {
		return false
	}
	path, ok := canonicalPath(parsed.RequestURI())
	if !ok {
		return false
	}
	route, found := g.table.Lookup(host, path)
	if administration, ok := route.IdentityAdministrationRoute(); ok && isPocketIDAdministration(http.MethodGet, path) {
		route = administration
	}
	if !found || route.Privilege == PrivilegeUser || route.Privilege == PrivilegeSignIn {
		return false
	}
	made := request
	made.Method = http.MethodGet
	made.HTTP = &http.Request{Method: http.MethodGet, URL: request.HTTP.URL, Header: http.Header{"Cookie": {SessionCookie + "=" + session}}}
	principal, ok := g.browserSession(ctx, host, made)
	return ok && !g.recentlyVerified(route, path, principal)
}

// completeKombifyLaunch exchanges a device-less kombify-account launch code on
// an admitted AuthenticationHuman user route. Vault and privileged hosts are
// refused before this runs, and mixed hosts refuse any target path outside
// KombifySessionAllowed. Sessions are capped at 1 hour and never offer DBSC.
func (g *Gate) completeKombifyLaunch(ctx context.Context, request Request, host string, remote bool) Decision {
	if g.kombifyLauncher == nil {
		return deny(http.StatusForbidden, ReasonBrowserSessionsUnavailable)
	}
	_, rawQuery, _ := strings.Cut(request.URI, "?")
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return deny(http.StatusBadRequest, ReasonLaunchMalformed)
	}
	values := map[string]string{}
	for _, name := range []string{"state", "code", "target"} {
		if len(query[name]) != 1 || query[name][0] == "" {
			return deny(http.StatusBadRequest, ReasonLaunchMalformed)
		}
		values[name] = query[name][0]
	}
	if !validLaunchTarget(values["target"], host) {
		return deny(http.StatusBadRequest, ReasonLaunchMalformed)
	}
	parsedTarget, err := url.Parse(values["target"])
	if err != nil {
		return deny(http.StatusBadRequest, ReasonLaunchMalformed)
	}
	targetPath := parsedTarget.Path
	if targetPath == "" {
		targetPath = "/"
	}
	targetRoute, found := g.table.Lookup(host, targetPath)
	if !found || !targetRoute.KombifySessionAllowed(targetPath) || (remote && targetRoute.Exposure == ExposureLocalOnly) {
		return deny(http.StatusForbidden, ReasonLaunchHostRefused)
	}
	state, ok := singleCookie(request.Header, LaunchStateCookie)
	if !ok || subtle.ConstantTimeCompare([]byte(state), []byte(values["state"])) != 1 {
		return deny(http.StatusForbidden, ReasonLaunchStateMismatch)
	}
	session, lifetime, err := g.kombifyLauncher.CompleteKombifyLaunch(ctx, KombifyLaunchRequest{
		Host: host, Code: values["code"], State: values["state"], Target: values["target"], Home: !remote,
	})
	if err != nil || session == "" || lifetime <= 0 {
		return deny(http.StatusUnauthorized, ReasonLaunchRefused)
	}
	if lifetime > kombifySessionMaxLifetime {
		lifetime = kombifySessionMaxLifetime
	}
	return Decision{Status: http.StatusFound, Reason: ReasonBrowserSessionStarted, Redirect: values["target"], Cookies: []*http.Cookie{
		hostCookie(KombifySessionCookie, session, lifetime),
		hostCookie(LaunchStateCookie, "", -1),
	}}
}

// validLaunchTarget admits only an absolute https URL on exactly host with no
// userinfo, fragment, backslashes, control characters or non-canonical path.
func validLaunchTarget(target, host string) bool {
	if target == "" || len(target) > 4<<10 || strings.ContainsAny(target, "#\\\r\n\x00") {
		return false
	}
	parsed, err := url.Parse(target)
	if err != nil || parsed.Scheme != "https" || parsed.Opaque != "" || parsed.User != nil || parsed.Host != host || parsed.Fragment != "" {
		return false
	}
	if rawPath := parsed.EscapedPath(); rawPath != "" {
		if _, ok := canonicalPath(rawPath); !ok {
			return false
		}
	}
	return true
}

// validLaunchURL admits only an absolute https URL returned by the configured
// Hub launcher with no userinfo, fragment, backslashes or control characters.
func validLaunchURL(location string) bool {
	if location == "" || len(location) > 8<<10 || strings.ContainsAny(location, "#\\\r\n\x00") {
		return false
	}
	parsed, err := url.Parse(location)
	if err != nil || parsed.Scheme != "https" || parsed.Opaque != "" || parsed.User != nil || parsed.Host == "" || parsed.Fragment != "" {
		return false
	}
	if rawPath := parsed.EscapedPath(); rawPath != "" {
		if _, ok := canonicalPath(rawPath); !ok {
			return false
		}
	}
	return true
}

// hostTakesBrowserSessions keeps Hub launch on the hosts a browser session
// opens (Route.LaunchHostRoute), with local-only exposure still enforced on the remote listener.
func (g *Gate) hostTakesBrowserSessions(host string, remote bool) bool {
	for _, route := range g.table.Routes {
		if route.Host != host || !route.LaunchHostRoute() {
			continue
		}
		if !remote || route.Exposure != ExposureLocalOnly {
			return true
		}
	}
	return false
}

// hostTakesKombifySessions admits hosts that serve a reachable
// AuthenticationHuman PrivilegeUser route on this listener; personal Vault,
// privileged hosts, local-only hosts on the remote listener, and LAN calls on
// a Cloud core without a LAN listener always return false.
func (g *Gate) hostTakesKombifySessions(host string, remote bool) bool {
	if !remote && !g.table.LANListener {
		return false
	}
	for _, route := range g.table.Routes {
		if route.Host != host || !route.KombifySessionAllowed(route.Path) {
			continue
		}
		if !remote || route.Exposure != ExposureLocalOnly {
			return true
		}
	}
	return false
}

// sendToHub answers a navigation without a session: to the Hub's launch page
// for this exact URL, with a fresh launch state cookie on this host. Any other
// request gets the plain denial.
func (g *Gate) sendToHub(request Request, host, method string, reason Reason) Decision {
	reason = refusedSessionReason(request, method, reason)
	if g.launcher == nil || !isNavigation(request.Header, method) {
		return deny(http.StatusUnauthorized, reason)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return deny(http.StatusUnauthorized, reason)
	}
	state := base64.RawURLEncoding.EncodeToString(raw)
	location, err := g.launcher.LaunchURL("https://"+host+request.URI, state)
	if err != nil || !validLaunchURL(location) {
		return deny(http.StatusUnauthorized, reason)
	}
	return Decision{Status: http.StatusFound, Reason: ReasonBrowserLaunchRequired, Redirect: location,
		Cookies: []*http.Cookie{hostCookie(LaunchStateCookie, state, launchStateLifetime)}}
}

// sendToHubForPasskey is sendToHub for a session whose last passkey is too long
// ago for this route: the Hub asks for one before it launches again.
func (g *Gate) sendToHubForPasskey(request Request, host, method string) Decision {
	decision := g.sendToHub(request, host, method, ReasonPasskeyRequired)
	if decision.Redirect == "" {
		return deny(http.StatusUnauthorized, ReasonPasskeyRequired)
	}
	decision.Redirect += "&passkey=1"
	return decision
}

// pocketIDVersionPath is what Pocket ID's page reads when a page change inside
// it fails: an answer other than its own version makes it load the page
// through the browser instead.
const pocketIDVersionPath = "/_app/version.json"

// reopenAdministration brings a person without a session here from Pocket ID's
// account page to its administration. That click changes the page without a
// page load, so the refused data request could not lead to the Hub. Pocket ID
// then asks for its version; it gets another document of this host, loads the
// page anew, and the gate sends that load through the Hub. The cookie allows
// this once at a time, so a page that keeps failing shows its error.
func (g *Gate) reopenAdministration(ctx context.Context, request Request, route Route, host, method, path string) (Decision, bool) {
	if route.Privilege != PrivilegeSignIn || route.IdentityAdministration != accessgatetable.IdentityAdministrationPocketID ||
		path != pocketIDVersionPath || method != http.MethodGet || hasCookie(request.Header, reopenCookie) {
		return Decision{}, false
	}
	administration, _ := route.IdentityAdministrationRoute()
	if session, ok := g.browserSession(ctx, host, request); ok && g.recentlyVerified(administration, path, session) {
		return Decision{}, false
	}
	return Decision{Status: http.StatusFound, Reason: ReasonPageReopened, Redirect: "https://" + route.Host + "/.well-known/openid-configuration",
		Cookies: []*http.Cookie{hostCookie(reopenCookie, "1", reopenCookieLifetime)}}, true
}

// refusedSessionReason names a denied browser request more precisely than the
// missing-proof reason when the browser did present this gate's session cookie:
// the session was refused (expired, revoked device, wrong host or key,
// unbound DBSC key) or a state-changing request came from another origin. The
// answer stays the same 401; only the stable reason code differs, so a routed
// denial is never mistaken for a browser that carried no session at all.
func refusedSessionReason(request Request, method string, reason Reason) Reason {
	if !hasCookie(request.Header, SessionCookie) && !hasCookie(request.Header, KombifySessionCookie) {
		return reason
	}
	switch strings.ToUpper(method) {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
	default:
		if site := request.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
			return ReasonBrowserSessionCrossSite
		}
	}
	return ReasonBrowserSessionUnverified
}

func hasCookie(header http.Header, name string) bool {
	for _, cookie := range (&http.Request{Header: header}).Cookies() {
		if cookie.Name == name {
			return true
		}
	}
	return false
}

// browserSession returns the principal of this host's session, if any.
//
// The session cookie is SameSite=Lax, and until kombify.me is a public suffix
// another homelab's host counts as the same site: a state-changing request
// whose fetch metadata names any other origin is never admitted by session.
func (g *Gate) browserSession(ctx context.Context, host string, request Request) (Principal, bool) {
	if g.browsers == nil || request.HTTP == nil {
		return Principal{}, false
	}
	switch strings.ToUpper(request.Method) {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
	default:
		if site := request.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
			return Principal{}, false
		}
	}
	principal, err := g.browsers.VerifyBrowserSession(ctx, host, request.HTTP)
	return principal, err == nil && principal.Subject != "" && principal.Device != ""
}

// HomeSession admits a request on the LAN listener by the gate's own device
// session on a host whose browser sign-in is TinyAuth's. The session and the
// household groups are checked here, so the answer needs neither TinyAuth nor
// Pocket ID. False means that TinyAuth decides, not that nobody may enter.
func (g *Gate) HomeSession(ctx context.Context, request Request) (Decision, bool) {
	host, hostOK := canonicalHost(request.Host)
	path, pathOK := canonicalPath(request.URI)
	method := strings.ToUpper(strings.TrimSpace(request.Method))
	if !hostOK || !pathOK || !g.table.LANListener || request.HTTP == nil {
		return Decision{}, false
	}
	route, found := g.table.Lookup(host, path)
	if !found {
		return Decision{}, false
	}
	return g.homeSession(ctx, route, host, path, method, request, http.Header{HeaderListener: {ListenerLAN}})
}

func (g *Gate) homeSession(ctx context.Context, route Route, host, path, method string, request Request, headers http.Header) (Decision, bool) {
	if route.IngressAuth != IngressForwardAuth || !route.BrowserSessionAllowed(path) ||
		len(route.AllowedMethods) != 0 && !slices.Contains(route.AllowedMethods, method) {
		return Decision{}, false
	}
	// The verifier reads the listener class from the gate path.
	call := request.HTTP.Clone(ctx)
	call.URL = &url.URL{Path: PathLAN}
	request.Method, request.HTTP = method, call
	principal, ok := g.frameSession(ctx, route, host, method, request)
	if !ok {
		principal, ok = g.browserSession(ctx, host, request)
	}
	if !ok || route.AdministrationPage(path) && !ownPageRequest(request.Header, method, "https://"+route.Host) {
		return Decision{}, false
	}
	if route.Privilege == PrivilegeVault && accessgatetable.IsVaultAdminPath(path) {
		route.Groups = accessgatetable.AdministratorGroups()
	}
	// Nothing after this checks the groups, so a route without any is TinyAuth's.
	if len(route.Groups) == 0 {
		return Decision{}, false
	}
	decision := g.admit(route, path, principal, headers, false)
	return decision, decision.Allow
}

// ownPageRequest reports a request a browser sends for the application's own
// page: from that page itself, or a person opening it in a tab. An application
// tool runs commands on the server and the identity administration decides who
// belongs to the homelab, so no other page of the homelab (all of
// them are the same site to a browser) may load it in a frame, read from it or
// open its WebSocket with the person's session. A browser that sends no fetch
// metadata names the calling page in Origin.
func ownPageRequest(header http.Header, method, routeOrigin string) bool {
	switch header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "":
		origins := header.Values("Origin")
		return len(origins) == 0 || (len(origins) == 1 && origins[0] == routeOrigin)
	}
	return method == http.MethodGet && header.Get("Sec-Fetch-Mode") == "navigate" && header.Get("Sec-Fetch-Dest") == "document"
}

// serviceWorkerNavigation reports a navigation the application's own service
// worker passes on. The browser then names no destination, so a tab the person
// opened from the Hub and a frame of another page look the same. The refusal
// page tells them apart: it never renders in a frame, and in a tab it loads its
// address again, now as a request of the application's own origin.
func serviceWorkerNavigation(header http.Header, method string) bool {
	return method == http.MethodGet && header.Get("Sec-Fetch-Mode") == "navigate" && header.Get("Sec-Fetch-Dest") == "empty"
}

// kombifySession returns the device-less principal of a kombify-account
// browser session on an admitted AuthenticationHuman user route. It enforces
// the same cross-origin state-change guard as browserSession and refuses any
// principal that claims a device or another auth method.
func (g *Gate) kombifySession(ctx context.Context, route Route, host, path string, request Request) (Principal, bool) {
	if !route.KombifySessionAllowed(path) || g.kombifySessions == nil || request.HTTP == nil {
		return Principal{}, false
	}
	switch strings.ToUpper(request.Method) {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
	default:
		if site := request.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
			return Principal{}, false
		}
	}
	principal, err := g.kombifySessions.VerifyKombifySession(ctx, host, request.HTTP)
	if err != nil || principal.Subject == "" || principal.Device != "" || principal.AuthMethod != AuthMethodKombifyAccount {
		return Principal{}, false
	}
	now := g.now()
	if principal.ExpiresAt.IsZero() || !now.Before(principal.ExpiresAt) || principal.ExpiresAt.After(now.Add(kombifySessionMaxLifetime)) {
		return Principal{}, false
	}
	return principal, true
}

// appPass returns the principal of the request's app pass on a route the
// Owner opened to apps away.
func (g *Gate) appPass(ctx context.Context, route Route, host string, header http.Header) (Principal, bool) {
	values := header.Values(HeaderAppPass)
	if !route.AppAccessAway || g.appPasses == nil || len(values) != 1 {
		return Principal{}, false
	}
	principal, err := g.appPasses.VerifyAppPass(ctx, host, values[0])
	return principal, err == nil && principal.Subject != "" && principal.Device != ""
}

// appOIDCSession returns the principal of the request's device-bound Pocket ID
// app OIDC session on an admitted route (personal Vault routes excluding /admin
// or user routes opened to apps away).
func (g *Gate) appOIDCSession(ctx context.Context, route Route, host, path string, header http.Header) (Principal, bool) {
	values := header.Values(HeaderAppOIDC)
	if !route.AppOIDCSessionAllowed(path) || g.appOIDC == nil || len(values) != 1 {
		return Principal{}, false
	}
	principal, err := g.appOIDC.VerifyAppOIDCSession(ctx, host, values[0])
	return principal, err == nil && principal.Subject != "" && principal.Device != ""
}

// appAddress decides a request to a personal app address: the credential in it,
// the application's paths an app may call and the household groups, on either
// listener alike. route is the one that serves the address; the application
// behind it must be the one the address was made for.
func (g *Gate) appAddress(ctx context.Context, request Request, route Route, method string, remote bool) Decision {
	refused := deny(http.StatusUnauthorized, ReasonAppOIDCSessionRefused)
	if route.AppAddress == "" {
		return refused
	}
	if remote && route.Exposure == ExposureLocalOnly {
		return deny(http.StatusForbidden, ReasonRouteLocalOnly)
	}
	secret, uri, path, ok := splitAppAddress(request.URI)
	principal, admitted := Principal{}, false
	if ok && g.appOIDC != nil && !hasAppCredential(request.Header) && !hasDPoPAuthorization(request.Header) {
		verified, err := g.appOIDC.VerifyAppOIDCSession(ctx, route.Host, secret)
		principal, admitted = verified, err == nil && verified.Subject != "" && verified.Device != ""
		principal.AuthMethod = AuthMethodAppAddress
	}
	if isNavigation(request.Header, method) && !(admitted && route.AppAddressPage(path)) {
		if start := route.AppAddressStart(); admitted && start != "" && path == "/" {
			return Decision{Status: http.StatusFound, Reason: ReasonAppAddressOpened, Redirect: "https://" + route.Host + accessgatetable.AppAddressPrefix + secret + start}
		}
		// A person opened the address, or an app its page, in a browser: the same
		// page with its own sign-in, and the credential stays out of it.
		if !ok {
			uri = "/"
		}
		return Decision{Status: http.StatusFound, Reason: ReasonAppAddressOpened, Redirect: "https://" + route.Host + uri}
	}
	if !admitted || !route.AppAddressOpen(method, path) {
		return refused
	}
	if behind, found := g.table.Lookup(route.Host, path); !found || behind.ID != route.ID {
		return deny(http.StatusForbidden, ReasonRouteUnknown)
	}
	if len(route.AllowedMethods) != 0 && !slices.Contains(route.AllowedMethods, method) {
		return deny(http.StatusForbidden, ReasonMethodNotAllowed)
	}
	headers := http.Header{}
	headers.Set(HeaderListener, request.Listener)
	if authorization := request.Header.Values(HeaderAuthorization); len(authorization) != 0 {
		headers[HeaderAuthorization] = append([]string(nil), authorization...)
	}
	return g.admit(route, path, principal, headers, false)
}

// splitAppAddress takes a personal app address apart: the credential, and the
// request behind it as the application sees it.
func splitAppAddress(address string) (secret, uri, path string, ok bool) {
	rest, found := strings.CutPrefix(address, accessgatetable.AppAddressPrefix)
	end := strings.IndexAny(rest, "/?")
	if end < 0 {
		end = len(rest)
	}
	secret, uri = rest[:end], rest[end:]
	if !strings.HasPrefix(uri, "/") {
		uri = "/" + uri
	}
	path, ok = canonicalPath(uri)
	return secret, uri, path, ok && found && secret != "" && !strings.ContainsAny(secret, "%,")
}

// hasAppCredential reports a request that carries a Hub-issued app credential,
// valid or not.
func hasAppCredential(header http.Header) bool {
	return len(header.Values(HeaderAppOIDC)) != 0 || len(header.Values(HeaderAppPass)) != 0
}

// appCredential returns the principal of the request's app credential. An app
// OIDC session takes precedence; a refused one is never retried as a pass.
func (g *Gate) appCredential(ctx context.Context, route Route, host, path string, header http.Header) (Principal, Reason) {
	if len(header.Values(HeaderAppOIDC)) != 0 {
		if principal, ok := g.appOIDCSession(ctx, route, host, path, header); ok {
			return principal, ""
		}
		return Principal{}, ReasonAppOIDCSessionRefused
	}
	if principal, ok := g.appPass(ctx, route, host, header); ok {
		return principal, ""
	}
	return Principal{}, ReasonAppPassRefused
}

// isNavigation reports a top-level browser navigation: a GET whose fetch
// metadata says navigate, or, from a browser without fetch metadata, a GET
// that accepts HTML.
func isNavigation(header http.Header, method string) bool {
	if method != http.MethodGet {
		return false
	}
	if mode := header.Get("Sec-Fetch-Mode"); mode != "" {
		return mode == "navigate"
	}
	return strings.Contains(header.Get("Accept"), "text/html")
}

// carriesProgramCredential reports a caller without fetch metadata that sends
// a credential no browser navigation carries, so its generic Accept header
// does not make it a browser.
func carriesProgramCredential(header http.Header) bool {
	if header.Get("Sec-Fetch-Mode") != "" {
		return false
	}
	for _, name := range []string{HeaderAuthorization, HeaderDPoP, HeaderAppPass, HeaderAppOIDC, HeaderGatewayAgentEnvelope} {
		if header.Get(name) != "" {
			return true
		}
	}
	return false
}

func singleCookie(header http.Header, name string) (string, bool) {
	found := ""
	count := 0
	for _, cookie := range (&http.Request{Header: header}).Cookies() {
		if cookie.Name == name {
			found, count = cookie.Value, count+1
		}
	}
	return found, count == 1
}

// hostCookie is a "__Host-" cookie: Secure, path /, no Domain, HttpOnly, Lax.
// A negative lifetime clears it.
func hostCookie(name, value string, lifetime time.Duration) *http.Cookie {
	cookie := &http.Cookie{Name: name, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode}
	if lifetime < 0 {
		cookie.MaxAge = -1
	} else {
		cookie.MaxAge = int(lifetime / time.Second)
	}
	return cookie
}
