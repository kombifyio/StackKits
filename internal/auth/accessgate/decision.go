package accessgate

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
)

// AuthMethod names how the verifier authenticated Principal. Every verifier
// adapter sets it explicitly; admit refuses an empty or unknown method
// fail-closed and applies a per-route allowlist (D-2026-12-16-08).
type AuthMethod string

const (
	AuthMethodHomelabPasskey AuthMethod = "homelab_passkey"
	AuthMethodDeviceProof    AuthMethod = "device_proof"
	AuthMethodAppOIDC        AuthMethod = "app_oidc"
	AuthMethodAppAddress     AuthMethod = "app_address"
	AuthMethodAppHost        AuthMethod = "app_host"
	AuthMethodAppPass        AuthMethod = "app_pass"
	AuthMethodAgentEnvelope  AuthMethod = "agent_envelope"
	AuthMethodKombifyAccount AuthMethod = "kombify_account"
)

// Principal is a verified Homelab account, with its enrolled device where
// one was proven. Groups are the account's household groups when the verifier
// knows them (GroupsKnown); a device credential carries none. AuthMethod is
// set by the verifier adapter and enforced fail-closed by admit.
type Principal struct {
	Subject     string
	Device      string
	AuthMethod  AuthMethod
	Groups      []string
	GroupsKnown bool
	// ToActivate are the apps (Route.Service) that open on this device once it
	// was connected in the home network.
	ToActivate []string
	ExpiresAt  time.Time
	// CustodyFrom is when the device may first open a page that decides who
	// belongs to the homelab or holds its secrets; zero for now.
	CustodyFrom time.Time
	// UserVerifiedAt is when the person last confirmed with a passkey on this
	// device.
	UserVerifiedAt time.Time
}

// DeviceProof is the per-request proof a kombify client carries, as the
// router observed the request: RouteOrigin is the https origin of the matched
// route from the gate's own route table, never a request header; Path is the
// request target in origin form (the verifier drops the query); Header holds
// "Authorization: DPoP <credential>" and the "DPoP" proof.
type DeviceProof struct {
	Method      string
	RouteOrigin string
	Path        string
	Header      http.Header
}

// DeviceProofVerifier is the seam to the device verifier (internal/identity,
// reworked by igti.2). It returns the account, the device and the account's
// groups, or an error; the gate never inspects the credential itself.
type DeviceProofVerifier interface {
	VerifyDeviceProof(ctx context.Context, proof DeviceProof) (Principal, error)
}

// BrowserSessionVerifier verifies the per-host __Host- session the gate sets
// after a Hub launch proof (homelab identity target §6.3, igti.10). Until it
// exists a browser carries no accepted remote session.
type BrowserSessionVerifier interface {
	VerifyBrowserSession(ctx context.Context, host string, request *http.Request) (Principal, error)
}

// KombifySessionVerifier verifies a device-less browser session minted after a
// Gateway-signed kombify-account sign-in assertion (D-2026-12-16-08). It must
// never set Principal.Device and is never consulted on human+device or
// privileged routes (including personal Vault).
type KombifySessionVerifier interface {
	VerifyKombifySession(ctx context.Context, host string, request *http.Request) (Principal, error)
}

// AgentRequest is what the gate can bind an agent envelope to: the method and
// the target from the route origin of the gate's own table and the request
// path. Forward-auth carries no body, so the body hash is verified by the
// endpoint.
type AgentRequest struct {
	Method   string
	Target   string
	Envelope string
}

// AgentEnvelopeVerifier verifies a Gateway-signed envelope (subject, agent
// instance, lease, body hash) against the Gateway key pinned at linking and
// maps it to the Homelab account it acts for (igti.12).
type AgentEnvelopeVerifier interface {
	VerifyAgentEnvelope(ctx context.Context, request AgentRequest) (Principal, error)
}

// ErrNoPinnedGatewayKey is the agent class's fail-closed state: no linking
// step pins a Gateway key on this server yet.
var ErrNoPinnedGatewayKey = errors.New("accessgate: no Gateway key is pinned at linking")

// PinnedGatewayKeyMissing denies every agent request.
type PinnedGatewayKeyMissing struct{}

// VerifyAgentEnvelope always fails closed.
func (PinnedGatewayKeyMissing) VerifyAgentEnvelope(context.Context, AgentRequest) (Principal, error) {
	return Principal{}, ErrNoPinnedGatewayKey
}

// Request is one forward-auth call: the listener class the router bound, and
// the method, host and request URI the router derived from the request.
// RequireKombifySession is set only by PathLANSession: it requires a verified
// kombify-account session on an admitted AuthenticationHuman PrivilegeUser
// route, enforces groups in the Gate, and never falls through to TinyAuth.
type Request struct {
	Listener              string
	RequireKombifySession bool
	Method                string
	Host                  string
	URI                   string
	Header                http.Header
	HTTP                  *http.Request
}

// Decision is the gate's answer. Headers are set only on allow; Redirect and
// Cookies only on the browser launch answers (a 302 the router relays).
type Decision struct {
	Allow  bool
	Status int
	// Reason is the decision's stable classification from the allowlist in
	// reason.go; it never carries a value from the request.
	Reason   Reason
	Headers  http.Header
	Redirect string
	Cookies  []*http.Cookie
	// Response are extra headers of the launch answer (the DBSC registration
	// offer).
	Response http.Header
	// Reopen asks the refusal page to load its own address again.
	Reopen bool
	// Page is a page of the gate that answers in place of the refusal page.
	Page *denialPage
}

// Gate decides per route from the compiler-owned table.
type Gate struct {
	table           Table
	devices         DeviceProofVerifier
	browsers        BrowserSessionVerifier
	kombifySessions KombifySessionVerifier
	launcher        BrowserLauncher
	kombifyLauncher KombifyBrowserLauncher
	appPasses       AppPassVerifier
	appOIDC         AppOIDCSessionVerifier
	agents          AgentEnvelopeVerifier
	appSignIns      ApplicationSignIns
	appHosts        AppHostVerifier
	appAccess       AppAccessChecker
	appHostDoor     *appHostDoor
	frames          FrameSessions
	pairings        framePairings
	arrivals        *accessgatetable.Arrivals
	limiter         *anonymousLimiter
	now             func() time.Time
}

// Options are the gate's verifier seams. A nil seam denies its class.
type Options struct {
	Devices         DeviceProofVerifier
	Browsers        BrowserSessionVerifier
	KombifySessions KombifySessionVerifier
	Launcher        BrowserLauncher
	KombifyLauncher KombifyBrowserLauncher
	AppPasses       AppPassVerifier
	AppOIDC         AppOIDCSessionVerifier
	Agents          AgentEnvelopeVerifier
	AppSignIns      ApplicationSignIns
	AppHosts        AppHostVerifier
	AppAccess       AppAccessChecker
	Frames          FrameSessions
	// Arrivals, when set, records which listener an admitted request to a
	// service used.
	Arrivals *accessgatetable.Arrivals
	Now      func() time.Time
}

// New returns a gate for a validated table.
func New(table Table, options Options) (*Gate, error) {
	if err := table.Validate(); err != nil {
		return nil, err
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	agents := options.Agents
	if agents == nil {
		agents = PinnedGatewayKeyMissing{}
	}
	return &Gate{
		table: table, devices: options.Devices, browsers: options.Browsers,
		kombifySessions: options.KombifySessions, launcher: options.Launcher,
		kombifyLauncher: options.KombifyLauncher, appPasses: options.AppPasses,
		appOIDC: options.AppOIDC, agents: agents, appSignIns: options.AppSignIns, arrivals: options.Arrivals, limiter: newAnonymousLimiter(), now: now,
		appHosts: options.AppHosts, appAccess: options.AppAccess, appHostDoor: newAppHostDoor(), frames: options.Frames,
	}, nil
}

// deny is the only refusal constructor: a Reason from the allowlist, never a
// formatted value.
func deny(status int, reason Reason) Decision {
	return Decision{Status: status, Reason: reason}
}

// Decide is the decision table of homelab identity target §7 and §8.
//
//nolint:gocyclo // One ordered decision table; each step is a guard.
func (g *Gate) Decide(ctx context.Context, request Request) Decision {
	if request.Listener != ListenerLAN && request.Listener != ListenerRemote {
		return deny(http.StatusForbidden, ReasonListenerUnknown)
	}
	if request.RequireKombifySession && request.Listener != ListenerLAN {
		return deny(http.StatusForbidden, ReasonListenerUnknown)
	}
	if request.Listener == ListenerLAN && !g.table.LANListener {
		return deny(http.StatusForbidden, ReasonLANListenerAbsent)
	}
	// The listener class is the gate's own answer. A request that already
	// carries one was either spoofed or passed another gate first.
	if len(request.Header.Values(HeaderListener)) != 0 {
		return deny(http.StatusForbidden, ReasonListenerHeaderPresent)
	}
	// The router strips the canonical names only; an underscore spelling
	// reaches backends that read headers CGI-style as the same variable.
	for name := range request.Header {
		alias := http.CanonicalHeaderKey(strings.ReplaceAll(name, "_", "-"))
		if strings.Contains(name, "_") && slices.ContainsFunc(ResponseHeaders, func(owned string) bool { return http.CanonicalHeaderKey(owned) == alias }) {
			return deny(http.StatusForbidden, ReasonHeaderAliasRefused)
		}
	}
	// On the remote listener the router overwrites the forwarding headers it
	// manages from an untrusted peer (X-Forwarded-For and -Proto among them,
	// which a Cloudflare edge always adds) and passes every other one; those
	// are refused. Cloudflare's own CF-* headers are not forwarding claims the
	// gate reads: the remote router strips them before any backend.
	if request.Listener == ListenerRemote && refusedForwardingHeader(request.Header) {
		return deny(http.StatusForbidden, ReasonForwardedHeaderRefused)
	}
	host, ok := canonicalHost(request.Host)
	if !ok {
		return deny(http.StatusForbidden, ReasonHostInvalid)
	}
	method := strings.ToUpper(strings.TrimSpace(request.Method))
	if !slices.Contains(httpMethods, method) {
		return deny(http.StatusForbidden, ReasonMethodInvalid)
	}
	path, ok := canonicalPath(request.URI)
	if !ok {
		return deny(http.StatusForbidden, ReasonPathNotCanonical)
	}
	remote := request.Listener == ListenerRemote
	// A name in the form of a personal app host is decided here alone, so an
	// unknown one never reaches another route or the gate's own paths.
	if g.appHostName(host) {
		return g.appHost(ctx, request, host, method, path, remote)
	}
	// The launch exchange is the gate's own route, decided by the host's
	// routes as a whole: only a host with a user route a browser session can
	// open on this listener takes one, whatever route covers the path.
	if request.RequireKombifySession && strings.HasPrefix(path, "/.well-known/stackkit/") {
		return deny(http.StatusForbidden, ReasonLaunchHostRefused)
	}
	if (path == DBSCRegisterPath || path == DBSCRefreshPath) && method == http.MethodPost {
		if !g.hostTakesBrowserSessions(host, remote) {
			return deny(http.StatusForbidden, ReasonLaunchHostRefused)
		}
		return Decision{Allow: true, Reason: ReasonDBSCEndpoint, Headers: http.Header{HeaderListener: {request.Listener}}}
	}
	if path == LaunchPath && method == http.MethodGet {
		if !g.hostTakesBrowserSessions(host, remote) {
			return deny(http.StatusForbidden, ReasonLaunchHostRefused)
		}
		return g.completeLaunch(ctx, request, host, remote)
	}
	if path == FrameOpenPath || path == FrameClaimPath {
		return g.frameEndpoint(ctx, request, host, method, path, remote)
	}
	if path == KombifyLaunchPath && method == http.MethodGet {
		if !g.hostTakesKombifySessions(host, remote) {
			return deny(http.StatusForbidden, ReasonLaunchHostRefused)
		}
		return g.completeKombifyLaunch(ctx, request, host, remote)
	}
	route, found := g.table.Lookup(host, path)
	if !found {
		return deny(http.StatusForbidden, ReasonRouteUnknown)
	}
	// The router sends everything below AppAddressPrefix past TinyAuth and takes
	// the address off, so nothing there is decided without the credential in it.
	if strings.HasPrefix(path, accessgatetable.AppAddressPrefix) {
		return g.appAddress(ctx, request, route, method, remote)
	}

	// Identity administration on the sign-in host is its own privileged route.
	if administration, ok := route.IdentityAdministrationRoute(); ok && isPocketIDAdministration(method, path) {
		route = administration
	}
	privilege, authentication := route.Privilege, route.Authentication
	if remote {
		if route.Exposure == ExposureLocalOnly {
			return deny(http.StatusForbidden, ReasonRouteLocalOnly)
		}
		if reopen, ok := g.reopenAdministration(ctx, request, route, host, method, path); ok {
			return reopen
		}
	}
	if len(route.AllowedMethods) != 0 && !slices.Contains(route.AllowedMethods, method) {
		return deny(http.StatusForbidden, ReasonMethodNotAllowed)
	}
	headers := http.Header{}
	headers.Set(HeaderListener, request.Listener)
	if route.ApplicationPageSignIn() && path == accessgatetable.ApplicationServiceWorkerPath && method == http.MethodGet {
		// The router sends this path to the gate's own script. A browser whose
		// session ended needs it most: the application's worker hides the way
		// back to the Hub.
		return Decision{Allow: true, Status: http.StatusOK, Reason: ReasonApplicationSignIn, Headers: headers}
	}
	// The router strips Authorization before the backend sees the request. A
	// credential of another scheme belongs to the endpoint, so the gate hands
	// it back; a DPoP device credential is the gate's own and never reaches a
	// backend.
	if authorization := request.Header.Values(HeaderAuthorization); len(authorization) != 0 && !hasDPoPAuthorization(request.Header) {
		headers[HeaderAuthorization] = append([]string(nil), authorization...)
	}
	// The proof binds the route origin from the gate's own table, never a
	// request header; the target URI excludes query and fragment (RFC 9449).
	routeOrigin := "https://" + route.Host
	target := (&url.URL{Scheme: "https", Host: route.Host, Path: path}).String()

	if request.RequireKombifySession {
		if !route.KombifySessionAllowed(path) {
			return deny(http.StatusForbidden, ReasonAuthMethodRefused)
		}
		principal, ok := g.kombifySession(ctx, route, host, path, request)
		if !ok {
			return deny(http.StatusUnauthorized, refusedSessionReason(request, method, ReasonBrowserSessionUnverified))
		}
		return g.admit(route, path, principal, headers, false)
	}
	if privilege == PrivilegeSignIn {
		// The sign-in surface performs the authentication itself. The
		// Authority's device identity routes verify the device credential and
		// proof at the endpoint, so the gate hands both back to them only.
		if route.DeviceProofEndpoint {
			if values := request.Header.Values(HeaderAuthorization); len(values) != 0 {
				headers[HeaderAuthorization] = append([]string(nil), values...)
			}
			for _, value := range request.Header.Values(HeaderDPoP) {
				headers.Add(HeaderDPoP, value)
			}
		}
		return Decision{Allow: true, Status: http.StatusOK, Headers: headers}
	}
	// The Owner reviewed these paths of an own application: it signs its phone
	// apps and webhooks in itself, and only the home network reaches them so. A
	// request that names another URL in a header an application may obey keeps
	// the sign-in.
	if !remote && route.SignInExcepted(path) && !refusedForwardingHeader(request.Header) {
		return Decision{Allow: true, Status: http.StatusOK, Reason: ReasonSignInExcepted, Headers: headers}
	}
	marker, _ := singleCookie(request.Header, DeviceLaunchCookie)
	launches := marker == "1" && route.IngressAuth == IngressForwardAuth
	// Inside a kombify frame the browser holds none of the sessions below: the
	// frame's own one admits it, and without one the load shows how to get it.
	if principal, ok := g.frameSession(ctx, route, host, method, request); ok {
		return g.admit(route, path, principal, headers, false)
	}
	if g.frames != nil && frameRoute(route) && route.BrowserSessionAllowed(path) && kombifyFrame(request.Header, method) &&
		request.Header.Get("Sec-Fetch-Site") != "same-site" {
		return g.framePage(request, route, host, remote)
	}
	switch authentication {
	case AuthenticationNone:
		if privilege != PrivilegeUser {
			return deny(http.StatusForbidden, ReasonAnonymousPrivileged)
		}
		if remote {
			if route.Exposure != ExposurePublic || !route.AnonymousRateLimit.Valid() {
				return deny(http.StatusForbidden, ReasonAnonymousRouteClosed)
			}
			if !g.limiter.allow(route.ID, *route.AnonymousRateLimit, g.now()) {
				return deny(http.StatusTooManyRequests, ReasonAnonymousRateLimited)
			}
		}
		return Decision{Allow: true, Status: http.StatusOK, Headers: headers}
	case AuthenticationWorkload:
		// The endpoint verifies its machine credential natively.
		if route.IngressAuth != IngressNative {
			return deny(http.StatusForbidden, ReasonWorkloadRouteNotNative)
		}
		return Decision{Allow: true, Status: http.StatusOK, Headers: headers}
	case AuthenticationAgent:
		return g.agent(ctx, route, path, method, target, remote, request.Header, headers)
	case AuthenticationHuman:
		if !remote && !route.LANGateSession && !launches {
			// On the LAN listener the next forward-auth in the chain checks the
			// session and the route's groups: the gate's own device session
			// (PathHomeSignIn), else TinyAuth's. A native endpoint
			// authenticates itself. A host no TinyAuth zone covers
			// (LANGateSession) and a connected device's app
			// (DeviceLaunchCookie) take the gate's own session below instead.
			if request.HTTP != nil {
				if admitted, ok := g.homeSession(ctx, route, host, path, method, request, headers); ok {
					return admitted
				}
			}
			if route.IngressAuth == IngressForwardAuth || route.IngressAuth == IngressNative {
				return Decision{Allow: true, Status: http.StatusOK, Headers: headers}
			}
			return deny(http.StatusForbidden, ReasonHumanRouteWithoutLogin)
		}
		principal, reason := g.remoteHuman(ctx, route, host, path, method, routeOrigin, request)
		if reason == ReasonRemoteProofRequired {
			return g.sendToHub(request, host, method, reason)
		}
		if reason != "" {
			return deny(http.StatusUnauthorized, reason)
		}
		return g.admit(route, path, principal, headers, false)
	case AuthenticationHumanDevice:
		principal, reason := g.deviceProof(ctx, method, routeOrigin, request)
		hasAppOIDCHeader := len(request.Header.Values(HeaderAppOIDC)) != 0
		// A Hub-issued Pocket ID app OIDC session or browser launch session
		// stands for the device proof on admitted routes, never masking a
		// present DPoP proof. The app session opens no administration, and
		// device-less kombify-account sessions are never consulted here.
		if reason == ReasonDeviceProofRequired && !hasDPoPAuthorization(request.Header) {
			if hasAppOIDCHeader {
				session, ok := g.appOIDCSession(ctx, route, host, path, request.Header)
				if !ok {
					return deny(http.StatusUnauthorized, ReasonAppOIDCSessionRefused)
				}
				principal, reason = session, ""
			} else if route.BrowserSessionAllowed(path) {
				session, ok := g.browserSession(ctx, host, request)
				if !ok {
					return g.sendToHub(request, host, method, reason)
				}
				if route.AdministrationPage(path) && !ownPageRequest(request.Header, method, routeOrigin) {
					refused := deny(http.StatusUnauthorized, ReasonBrowserSessionCrossSite)
					refused.Reopen = serviceWorkerNavigation(request.Header, method)
					return refused
				}
				if !g.recentlyVerified(route, path, session) {
					return g.sendToHubForPasskey(request, host, method)
				}
				principal, reason = session, ""
			}
		}
		if reason != "" {
			return deny(http.StatusUnauthorized, reason)
		}
		if principal.Device == "" {
			return deny(http.StatusUnauthorized, ReasonDeviceProofRequired)
		}
		// On the LAN listener TinyAuth checks the route's groups next for
		// forward-auth traffic, except when Stackkit-App-OIDC is present: the
		// Vault LAN app-OIDC router matches any non-empty Stackkit-App-OIDC
		// header and skips TinyAuth even if DPoP authenticated the request, so
		// group membership must be enforced fail-closed here whenever that
		// header is present.
		// A LANGateSession host has no TinyAuth next in the chain, and a
		// connected device's app cannot use its answer, so the gate enforces the
		// groups itself.
		// The vault's own administration is narrower than the route TinyAuth
		// checks, so the gate checks its groups as well.
		vaultAdministration := route.Privilege == PrivilegeVault && accessgatetable.IsVaultAdminPath(path)
		if vaultAdministration {
			route.Groups = accessgatetable.AdministratorGroups()
		}
		decision := g.admit(route, path, principal, headers, !hasAppOIDCHeader && !vaultAdministration && !remote && route.IngressAuth == IngressForwardAuth && !route.LANGateSession && !launches)
		if decision.Allow && route.ApplicationSignIn != "" && g.appSignIns != nil {
			// The person proved who they are; the application's own password is
			// the gate's to present and replaces whatever the page sent.
			if password, err := g.appSignIns.ApplicationPassword(route.ApplicationSignIn); err == nil {
				decision.Headers.Set(HeaderAuthorization, "Basic "+base64.StdEncoding.EncodeToString([]byte(route.ApplicationSignIn+":"+password)))
			}
		}
		return decision
	}
	return deny(http.StatusForbidden, ReasonAuthenticationUnknown)
}

// agent decides an agent route (homelab identity target §7). The envelope
// is verified against the Gateway key pinned at linking and mapped to the
// Homelab account it acts for; that account's groups are the ceiling. On
// allow the verified envelope goes to the endpoint, which checks the body
// hash and consumes the gate's admission. On the LAN listener a request
// without an envelope reaches an endpoint with native authentication (the
// node /mcp token of the Owner's local agents); on the remote listener an
// agent route needs the envelope.
func (g *Gate) agent(ctx context.Context, route Route, path, method, target string, remote bool, request, headers http.Header) Decision {
	envelopes := request.Values(HeaderGatewayAgentEnvelope)
	if len(envelopes) == 0 && !remote && route.IngressAuth == IngressNative {
		return Decision{Allow: true, Status: http.StatusOK, Headers: headers}
	}
	if len(envelopes) != 1 {
		return deny(http.StatusUnauthorized, ReasonAgentEnvelopeUnverified)
	}
	principal, err := g.agents.VerifyAgentEnvelope(ctx, AgentRequest{Method: method, Target: target, Envelope: envelopes[0]})
	if err != nil || principal.Device != "" {
		return deny(http.StatusUnauthorized, ReasonAgentEnvelopeUnverified)
	}
	decision := g.admit(route, path, principal, headers, false)
	if decision.Allow {
		decision.Headers.Set(HeaderAgentEnvelope, envelopes[0])
	}
	return decision
}

// remoteHuman accepts only a per-request device proof, a device-bound app OIDC
// session or an app pass on a route the Owner opened to apps away, the gate's
// own per-host browser session, or (on AuthenticationHuman user routes only) a
// device-less kombify-account session; TinyAuth's parent-domain cookie is not a
// remote credential.
func (g *Gate) remoteHuman(ctx context.Context, route Route, host, path, method, routeOrigin string, request Request) (Principal, Reason) {
	if hasDPoPAuthorization(request.Header) {
		return g.deviceProof(ctx, method, routeOrigin, request)
	}
	if hasAppCredential(request.Header) {
		return g.appCredential(ctx, route, host, path, request.Header)
	}
	if principal, ok := g.browserSession(ctx, host, request); ok {
		return principal, ""
	}
	if principal, ok := g.kombifySession(ctx, route, host, path, request); ok {
		return principal, ""
	}
	return Principal{}, ReasonRemoteProofRequired
}

func (g *Gate) deviceProof(ctx context.Context, method, routeOrigin string, request Request) (Principal, Reason) {
	header := request.Header
	if !hasDPoPAuthorization(header) || len(header.Values(HeaderAuthorization)) != 1 || len(header.Values(HeaderDPoP)) != 1 {
		return Principal{}, ReasonDeviceProofRequired
	}
	if g.devices == nil {
		return Principal{}, ReasonDeviceVerifierUnavailable
	}
	principal, err := g.devices.VerifyDeviceProof(ctx, DeviceProof{Method: method, RouteOrigin: routeOrigin, Path: request.URI, Header: header.Clone()})
	if err != nil || principal.Subject == "" {
		return Principal{}, ReasonDeviceProofUnverified
	}
	return principal, ""
}

// hasDPoPAuthorization reports an Authorization header of the DPoP scheme.
func hasDPoPAuthorization(header http.Header) bool {
	return slices.ContainsFunc(header.Values(HeaderAuthorization), func(value string) bool {
		scheme, _, _ := strings.Cut(strings.TrimSpace(value), " ")
		return strings.EqualFold(scheme, "DPoP")
	})
}

// admit applies the auth-method allowlist, the route's group ceiling and
// projects the verified identity. A device credential carries no groups: on
// the LAN listener TinyAuth enforces a forward-auth route's groups next in the
// chain (groupsCheckedNext); anywhere else unknown membership is refused.
func (g *Gate) admit(route Route, path string, principal Principal, headers http.Header, groupsCheckedNext bool) Decision {
	if principal.Subject == "" || strings.ContainsAny(principal.Subject, "\r\n") || strings.ContainsAny(principal.Device, "\r\n") {
		return deny(http.StatusUnauthorized, ReasonPrincipalInvalid)
	}
	if !principal.ExpiresAt.IsZero() && !g.now().Before(principal.ExpiresAt) {
		return deny(http.StatusUnauthorized, ReasonPrincipalExpired)
	}
	if !authMethodAllowed(route, path, principal) {
		return deny(http.StatusForbidden, ReasonAuthMethodRefused)
	}
	if !g.recentlyVerified(route, path, principal) {
		return deny(http.StatusUnauthorized, ReasonPasskeyRequired)
	}
	if route.CustodyPage(path) && g.now().Before(principal.CustodyFrom) {
		return deny(http.StatusForbidden, ReasonDeviceWaits)
	}
	if len(route.Groups) != 0 {
		switch {
		case principal.GroupsKnown:
			if !slices.ContainsFunc(principal.Groups, func(group string) bool { return slices.Contains(route.Groups, group) }) {
				return deny(http.StatusForbidden, ReasonGroupDenied)
			}
		case groupsCheckedNext:
		default:
			return deny(http.StatusForbidden, ReasonGroupMembershipUnverified)
		}
	}
	if route.Service != "" && slices.Contains(principal.ToActivate, route.Service) {
		return deny(http.StatusForbidden, ReasonHomeActivation)
	}
	headers.Set(HeaderSubject, principal.Subject)
	if principal.Device != "" {
		headers.Set(HeaderDevice, principal.Device)
	}
	return Decision{Allow: true, Status: http.StatusOK, Headers: headers}
}

// privilegedVerificationAge is identity.HomePrivilegedVerificationAge.
const privilegedVerificationAge = 24 * time.Hour

// recentlyVerified reports whether the person confirmed with a passkey within a
// day before a route that administers the homelab or holds its secrets. The
// household's own applications, the personal vault among them, open for as long
// as the device is connected; the vault's own administration does not.
func (g *Gate) recentlyVerified(route Route, path string, principal Principal) bool {
	if route.Privilege == PrivilegeUser || route.Privilege == PrivilegeVault && !accessgatetable.IsVaultAdminPath(path) || principal.AuthMethod != AuthMethodDeviceProof && principal.AuthMethod != AuthMethodHomelabPasskey {
		return true
	}
	return g.now().Sub(principal.UserVerifiedAt) < privilegedVerificationAge
}

// authMethodAllowed is the fail-closed allowlist of authentication methods for
// one effective route (D-2026-12-16-08). An empty or unknown method is always
// refused. A kombify-account session is admitted only on AuthenticationHuman
// PrivilegeUser routes and never carries a device.
func authMethodAllowed(route Route, path string, principal Principal) bool {
	if principal.AuthMethod == AuthMethodAppAddress {
		// Only Gate.appAddress sets it, after it checked the path.
		return principal.Device != "" && route.AppAddress != ""
	}
	if principal.AuthMethod == AuthMethodAppHost {
		// Only Gate.appHost sets it.
		return principal.Device != "" && route.AppHost != ""
	}
	switch route.Authentication {
	case AuthenticationAgent:
		return principal.AuthMethod == AuthMethodAgentEnvelope && principal.Device == ""
	case AuthenticationHumanDevice:
		if principal.Device == "" {
			return false
		}
		switch principal.AuthMethod {
		case AuthMethodDeviceProof:
			return true
		case AuthMethodAppOIDC:
			return route.AppOIDCSessionAllowed(path)
		case AuthMethodHomelabPasskey:
			return route.BrowserSessionAllowed(path)
		default:
			return false
		}
	case AuthenticationHuman:
		if route.Privilege != PrivilegeUser {
			return false
		}
		switch principal.AuthMethod {
		case AuthMethodDeviceProof, AuthMethodHomelabPasskey:
			return principal.Device != ""
		case AuthMethodAppOIDC:
			return principal.Device != "" && route.AppOIDCSessionAllowed(path)
		case AuthMethodAppPass:
			return principal.Device != "" && route.AppAccessAway
		case AuthMethodKombifyAccount:
			return route.KombifySessionAllowed(path) && principal.Device == ""
		default:
			return false
		}
	default:
		return false
	}
}

func canonicalHost(raw string) (string, bool) {
	host := strings.ToLower(strings.TrimSpace(raw))
	if strings.Contains(host, "[") {
		return "", false
	}
	if name, port, found := strings.Cut(host, ":"); found {
		if port == "" || strings.Trim(port, "0123456789") != "" {
			return "", false
		}
		host = name
	}
	host = strings.TrimSuffix(host, ".")
	return host, accessgatetable.HostPattern.MatchString(host)
}

// canonicalPath decodes the request URI the way the backend will and refuses
// any form a router and a backend could read differently, including leading
// protocol-relative double slashes, backslashes and control characters.
func canonicalPath(uri string) (string, bool) {
	if uri == "" || uri[0] != '/' || (len(uri) > 1 && (uri[1] == '/' || uri[1] == '\\')) || strings.ContainsAny(uri, "#\\\r\n\x00") {
		return "", false
	}
	rawPath, _, _ := strings.Cut(uri, "?")
	lower := strings.ToLower(rawPath)
	if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") || strings.Contains(lower, "%00") || strings.Contains(lower, "%25") {
		return "", false
	}
	path, err := url.PathUnescape(rawPath)
	if err != nil || hasDotSegment(path) || strings.ContainsAny(path, "\x00\\") {
		return "", false
	}
	return path, true
}

type anonymousWindow struct {
	start time.Time
	count int
}

// managedForwardingHeaders are the forwarding headers the router itself
// writes on the remote entrypoint: it drops a peer's copies (no trusted
// proxy) and sets its own values from the connection, so the gate sees only
// the router's.
var managedForwardingHeaders = map[string]bool{
	"X-Forwarded-For": true, "X-Forwarded-Proto": true, "X-Forwarded-Host": true, "X-Forwarded-Port": true,
	"X-Forwarded-Server": true, "X-Forwarded-Uri": true, "X-Forwarded-Method": true, "X-Forwarded-Prefix": true,
	"X-Forwarded-Tls-Client-Cert": true, "X-Forwarded-Tls-Client-Cert-Info": true, "X-Real-Ip": true,
}

// refusedForwardingNames claim a client address, host or URL on behalf of an
// intermediary. None of them reaches the remote listener legitimately: kombify
// Me removes the visitor's copies before the tunnel and a Cloudflare edge adds
// none of them.
var refusedForwardingNames = map[string]bool{
	"Forwarded": true, "X-Forwarded": true, "X-Original-Url": true, "X-Rewrite-Url": true, "X-Original-Host": true,
	"X-Host": true, "X-Client-Ip": true, "Client-Ip": true, "X-Cluster-Client-Ip": true, "X-Proxyuser-Ip": true,
}

// refusedForwardingHeader reports a forwarding header on the remote listener
// that the router does not overwrite: an RFC 7239 Forwarded header, any other
// X-Forwarded-* name, another client-address or URL-override claim, and an
// underscore spelling of any forwarding name (the router overwrites only the
// canonical one, and a backend that reads headers CGI-style treats both alike).
func refusedForwardingHeader(header http.Header) bool {
	for name := range header {
		canonical := http.CanonicalHeaderKey(strings.ReplaceAll(name, "_", "-"))
		forwarding := refusedForwardingNames[canonical] || managedForwardingHeaders[canonical] || strings.HasPrefix(canonical, "X-Forwarded-")
		if strings.Contains(name, "_") && forwarding {
			return true
		}
		if refusedForwardingNames[canonical] || strings.HasPrefix(canonical, "X-Forwarded-") && !managedForwardingHeaders[canonical] {
			return true
		}
	}
	return false
}

// anonymousLimiter is one fixed window per route. Behind a relay every
// request shares the connector's address, so the budget is per route, never
// per client address.
type anonymousLimiter struct {
	mu      sync.Mutex
	windows map[string]anonymousWindow
}

func newAnonymousLimiter() *anonymousLimiter {
	return &anonymousLimiter{windows: map[string]anonymousWindow{}}
}

func (l *anonymousLimiter) allow(routeID string, limit RateLimit, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	window := l.windows[routeID]
	if now.Sub(window.start) >= time.Duration(limit.WindowSeconds)*time.Second || now.Before(window.start) {
		window = anonymousWindow{start: now}
	}
	if window.count >= limit.Requests {
		l.windows[routeID] = window
		return false
	}
	window.count++
	l.windows[routeID] = window
	return true
}
