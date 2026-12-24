// Package accessgatetable is the route table contract between the core
// renderer, which projects the plan's routes into it, and the StackKits Access
// Gate (internal/auth/accessgate), which decides from it (homelab identity
// target §7). It also names the headers the routers' gate middlewares carry.
// Pure route predicates here use no credentials or clock; authentication
// decisions stay in the Gate, so the public CLI renderer can depend on it.
package accessgatetable

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// RoutesSchema identifies the compiler-owned route table the core renderer
// hands to the gate.
const RoutesSchema = "stackkit.access-gate-routes/v1"

// Request headers the gate reads and response headers it owns. Every name in
// ResponseHeaders is listed in the router's authResponseHeaders, so the router
// deletes a client-supplied copy before the backend sees the request and
// copies only the gate's value: the listener class and identity cannot be
// spoofed, and the per-request proof never reaches a backend. The device
// credential travels as "Authorization: DPoP <credential>" with its proof in
// "DPoP" (the carrier of internal/identity, RFC 9449); the gate hands an
// Authorization header of any other scheme back unchanged, so only a DPoP
// credential is removed.
const (
	HeaderListener      = "Stackkit-Access-Listener"
	HeaderSubject       = "Stackkit-Access-Subject"
	HeaderDevice        = "Stackkit-Access-Device"
	HeaderAuthorization = "Authorization"
	HeaderDPoP          = "DPoP"
	HeaderAgentEnvelope = "Stackkit-Agent-Envelope"
	// HeaderGatewayAgentEnvelope is where an agent sends the Gateway-signed
	// envelope (Gateway ADR 0042). The gate reads it and, on allow, hands the
	// verified envelope to the endpoint as HeaderAgentEnvelope, the name the
	// router replaces; the endpoint never reads this one.
	HeaderGatewayAgentEnvelope = "X-Kombify-Agent-Envelope"
	// HeaderAppPass carries a device's app pass (homelab identity target
	// §6.3); the gate never returns it, so the router strips it.
	HeaderAppPass = "Stackkit-App-Pass"
	// HeaderAppOIDC carries a Hub-issued, device-bound Pocket ID app OIDC
	// session credential (homelab identity target §6.3); the gate never
	// returns it, so the router strips it before the backend.
	HeaderAppOIDC = "Stackkit-App-OIDC"
)

// ResponseHeaders is the exact authResponseHeaders list of both gate
// middlewares. The TinyAuth identity headers are included so that on the
// remote listener, where TinyAuth is not consulted, a client cannot inject
// them.
var ResponseHeaders = []string{
	HeaderListener, HeaderSubject, HeaderDevice,
	HeaderAuthorization, HeaderDPoP, HeaderAgentEnvelope, HeaderAppPass, HeaderAppOIDC,
	"Remote-User", "Remote-Sub", "Remote-Name", "Remote-Email", "Remote-Groups",
}

// Listener classes. The class comes from the gate path the router calls.
const (
	ListenerLAN    = "lan"
	ListenerRemote = "remote"
)

// Policy exposures of #AccessPolicyV2.
const (
	ExposureLocalOnly     = "local-only"
	ExposureRemotePrivate = "remote-private"
	ExposurePublic        = "public"
)

// Authentication classes. workload is a machine credential the endpoint
// verifies natively (the node /mcp token); it never admits a person.
const (
	AuthenticationNone        = "none"
	AuthenticationHuman       = "human"
	AuthenticationHumanDevice = "human+device"
	AuthenticationAgent       = "agent"
	AuthenticationWorkload    = "workload"
)

// Privileges. sign-in labels the identity provider and forward-auth login
// surfaces, which sign-in and away enrollment need on every enabled path;
// identity is identity administration and stays on the LAN listener unless
// the Owner opts in.
const (
	PrivilegeUser     = "user"
	PrivilegeSignIn   = "sign-in"
	PrivilegeAdmin    = "admin"
	PrivilegeIdentity = "identity"
	PrivilegeSecrets  = "secrets"
	PrivilegeVault    = "vault"
	PrivilegeRecovery = "recovery"
)

// Ingress authentication of the endpoint behind the route.
const (
	IngressForwardAuth = "forward-auth"
	IngressNative      = "native"
	IngressNone        = "none"
)

// DeviceProofEndpointPath is the one route prefix whose endpoint verifies the
// device credential and proof itself.
const DeviceProofEndpointPath = "/api/v1/identity/"

// IdentityAdministrationPocketID marks the sign-in route whose host also
// serves the Pocket ID administration surface.
const IdentityAdministrationPocketID = "pocketid"

// LANBoundPrivileges stay on the LAN listener (or the VPN add-on) unless the
// Owner opts in (#AccessLANBoundPrivilegesV2).
var LANBoundPrivileges = []string{PrivilegeAdmin, PrivilegeIdentity, PrivilegeSecrets, PrivilegeVault, PrivilegeRecovery}

// RateLimit is the anonymous request budget of a public route without login.
type RateLimit struct {
	Requests      int `json:"requests"`
	WindowSeconds int `json:"windowSeconds"`
}

// Route is one compiler-owned route the gate decides for. Host and Path
// mirror the router rule: an exact host and a Traefik PathPrefix (plain
// string prefix) or, with ExactPath, a Path rule.
type Route struct {
	ID                        string     `json:"id"`
	Host                      string     `json:"host"`
	Path                      string     `json:"path"`
	ExactPath                 bool       `json:"exactPath,omitempty"`
	Exposure                  string     `json:"exposure"`
	Privilege                 string     `json:"privilege"`
	Authentication            string     `json:"authentication"`
	IngressAuth               string     `json:"ingressAuth"`
	OwnerRemoteOptIn          bool       `json:"ownerRemoteOptIn,omitempty"`
	Groups                    []string   `json:"groups,omitempty"`
	AllowedMethods            []string   `json:"allowedMethods,omitempty"`
	IdentityAdministration    string     `json:"identityAdministration,omitempty"`
	AdministrationRemoteOptIn bool       `json:"administrationRemoteOptIn,omitempty"`
	AnonymousRateLimit        *RateLimit `json:"anonymousRateLimit,omitempty"`
	// AppAccessAway is the Owner's decision that the service's third-party
	// apps reach this route on the remote listener with a per-device app pass
	// issued by the Hub (homelab identity target §6.3); only a user route a
	// person signs in to, reachable away from home, carries it.
	AppAccessAway bool `json:"appAccessAway,omitempty"`
	// AppAccessHome marks a user route whose own mobile app reaches it on the
	// LAN listener with a credential the Hub issued to an enrolled device. The
	// app keeps no TinyAuth browser cookie, so the compiler renders a LAN
	// router for that credential next to the forward-auth one. It opens
	// nothing on the remote listener.
	AppAccessHome bool `json:"appAccessHome,omitempty"`
	// DeviceProofEndpoint marks the Authority's own device identity routes
	// (the Hub host's /api/v1/identity/): their endpoint verifies the device
	// credential and DPoP proof itself, so the gate hands both through. Every
	// other backend never sees them.
	DeviceProofEndpoint bool `json:"deviceProofEndpoint,omitempty"`
	// LANGateSession marks a forward-auth host no TinyAuth zone covers (a
	// flat kombify.me name, an apex or single host, a foreign parent or a
	// single-label zone; platform-ko3uj5 slice 3). On the LAN listener the
	// gate then requires its own __Host-stackkit-session or device proof and
	// enforces the route's groups itself instead of deferring to TinyAuth,
	// which is not chained for that host.
	LANGateSession bool `json:"lanGateSession,omitempty"`
	// ApplicationTool marks the page of an application only administrators
	// reach (OpenCode, Pi-hole, a test machine). A person opens it in a
	// browser, whose page load carries no device proof, so it takes the Hub's
	// device-bound browser session like a user route. Everything else about the
	// privilege stays: the route's groups, the LAN listener without the Owner's
	// opt-in, no kombify-account session. The homelab's own administration
	// (the Hub host, the identity provider) never carries it.
	ApplicationTool bool `json:"applicationTool,omitempty"`
	// ApplicationSignIn names the sign-in the gate presents to an application
	// tool whose own password nobody is given (ApplicationToolSignIn). The
	// password is minted on the server and never part of this table.
	ApplicationSignIn string `json:"applicationSignIn,omitempty"`
}

// Table is the complete route table of one server.
type Table struct {
	Schema string `json:"schema"`
	// LANListener is true only on a server with a LAN listener (a Home
	// core). A Cloud core's only listener is public, so its gate refuses
	// the LAN path whoever calls it.
	LANListener bool    `json:"lanListener"`
	Routes      []Route `json:"routes"`
}

var (
	// HostPattern is a lowercase DNS name with at least two labels.
	HostPattern   = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	groupPattern  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	routeIDFormat = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,127}$`)
	// HTTPMethods are the request methods a route can serve, WebDAV, CalDAV
	// and CardDAV included.
	HTTPMethods = []string{
		"CONNECT", "COPY", "DELETE", "GET", "HEAD", "LOCK", "MKCALENDAR", "MKCOL", "MOVE", "OPTIONS",
		"PATCH", "POST", "PROPFIND", "PROPPATCH", "PUT", "REPORT", "SEARCH", "TRACE", "UNLOCK",
	}
)

// ErrInvalidTable rejects a route table the gate cannot enforce exactly.
var ErrInvalidTable = errors.New("accessgate: invalid route table")

// ParseTable decodes and validates a route table strictly. A table the gate
// cannot enforce exactly is refused as a whole, so the router's forward-auth
// call fails and every route stays closed.
func ParseTable(raw []byte) (Table, error) {
	var table Table
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&table); err != nil {
		return Table{}, fmt.Errorf("%w: %v", ErrInvalidTable, err)
	}
	if decoder.More() {
		return Table{}, fmt.Errorf("%w: trailing data", ErrInvalidTable)
	}
	if err := table.Validate(); err != nil {
		return Table{}, err
	}
	return table, nil
}

// Validate enforces the #AccessPolicyV2 invariants on every route, so a
// stale or hand-edited table cannot widen access.
func (t Table) Validate() error {
	if t.Schema != RoutesSchema {
		return fmt.Errorf("%w: schema %q", ErrInvalidTable, t.Schema)
	}
	seen := map[string]bool{}
	for index, route := range t.Routes {
		if err := route.validate(); err != nil {
			return fmt.Errorf("%w: routes[%d] %q: %v", ErrInvalidTable, index, route.ID, err)
		}
		if route.AppAccessHome && !t.LANListener {
			return fmt.Errorf("%w: routes[%d] %q: app access at home needs the LAN listener", ErrInvalidTable, index, route.ID)
		}
		key := route.Host + "\x00" + route.Path + "\x00" + fmt.Sprint(route.ExactPath)
		if seen[key] {
			return fmt.Errorf("%w: routes[%d] duplicates host %q path %q", ErrInvalidTable, index, route.Host, route.Path)
		}
		seen[key] = true
	}
	return nil
}

func (r Route) validate() error {
	if !routeIDFormat.MatchString(r.ID) {
		return errors.New("route id is not a contract id")
	}
	if !HostPattern.MatchString(r.Host) {
		return errors.New("host is not a lowercase DNS name")
	}
	// "$" would be interpolated by Compose inside the environment value.
	if !strings.HasPrefix(r.Path, "/") || strings.ContainsAny(r.Path, "?#\\$") || HasDotSegment(r.Path) {
		return errors.New("path is not a canonical absolute path")
	}
	if !slices.Contains([]string{ExposureLocalOnly, ExposureRemotePrivate, ExposurePublic}, r.Exposure) {
		return errors.New("unknown exposure")
	}
	if !slices.Contains([]string{PrivilegeUser, PrivilegeSignIn, PrivilegeAdmin, PrivilegeIdentity, PrivilegeSecrets, PrivilegeVault, PrivilegeRecovery}, r.Privilege) {
		return errors.New("unknown privilege")
	}
	if !slices.Contains([]string{AuthenticationNone, AuthenticationHuman, AuthenticationHumanDevice, AuthenticationAgent, AuthenticationWorkload}, r.Authentication) {
		return errors.New("unknown authentication")
	}
	if !slices.Contains([]string{IngressForwardAuth, IngressNative, IngressNone}, r.IngressAuth) {
		return errors.New("unknown ingress authentication")
	}
	for _, group := range r.Groups {
		if !groupPattern.MatchString(group) {
			return errors.New("group is not a group name")
		}
	}
	for _, method := range r.AllowedMethods {
		if !slices.Contains(HTTPMethods, method) {
			return errors.New("unknown HTTP method")
		}
	}
	lanBound := slices.Contains(LANBoundPrivileges, r.Privilege)
	switch {
	case lanBound && !r.OwnerRemoteOptIn && r.Exposure != ExposureLocalOnly:
		return errors.New("a LAN-bound privilege is local-only without the Owner's opt-in")
	case !lanBound && r.OwnerRemoteOptIn:
		return errors.New("only a LAN-bound privilege carries the Owner's remote opt-in")
	case r.Authentication == AuthenticationNone && r.Privilege != PrivilegeUser:
		return errors.New("a route without login serves anonymous user content only")
	case r.Exposure == ExposureRemotePrivate && r.Authentication == AuthenticationNone:
		return errors.New("private remote access is for Homelab accounts only")
	case r.Authentication == AuthenticationNone && r.Exposure == ExposurePublic && !r.AnonymousRateLimit.Valid():
		return errors.New("a public route without login needs its anonymous rate limit")
	case r.AnonymousRateLimit != nil && (r.Authentication != AuthenticationNone || r.Exposure != ExposurePublic):
		return errors.New("only a public route without login carries an anonymous rate limit")
	case r.AppAccessAway && (r.Privilege != PrivilegeUser || r.Authentication != AuthenticationHuman ||
		(r.Exposure != ExposureRemotePrivate && r.Exposure != ExposurePublic) || r.DeviceProofEndpoint || r.IdentityAdministration != ""):
		return errors.New("app access away exists only on a user route a person signs in to away from home")
	case r.AppAccessHome && (r.Privilege != PrivilegeUser || r.IngressAuth != IngressForwardAuth ||
		(r.Authentication != AuthenticationHuman && r.Authentication != AuthenticationHumanDevice)):
		return errors.New("app access at home exists only on a forward-auth user route a person signs in to")
	case r.Privilege == PrivilegeSignIn && (r.Authentication != AuthenticationHuman || r.IngressAuth == IngressForwardAuth):
		return errors.New("a sign-in surface authenticates natively")
	case r.Privilege != PrivilegeUser && r.Privilege != PrivilegeSignIn &&
		r.Authentication != AuthenticationHumanDevice && r.Authentication != AuthenticationAgent && r.Authentication != AuthenticationWorkload:
		return errors.New("a privileged route needs human+device or agent")
	case r.Authentication == AuthenticationWorkload && r.IngressAuth != IngressNative:
		return errors.New("a workload credential is verified natively by its endpoint")
	case r.Privilege != PrivilegeUser && r.Privilege != PrivilegeSignIn &&
		(r.Authentication == AuthenticationHumanDevice || r.Authentication == AuthenticationAgent) && len(r.Groups) == 0:
		return errors.New("a privileged route a person or an agent reaches needs its group ceiling")
	case r.IdentityAdministration != "" && (r.IdentityAdministration != IdentityAdministrationPocketID || r.Privilege != PrivilegeSignIn):
		return errors.New("identity administration is classified only on the Pocket ID sign-in surface")
	case r.AdministrationRemoteOptIn && r.IdentityAdministration == "":
		return errors.New("identity administration opt-in needs the identity administration surface")
	case r.LANGateSession && (r.IngressAuth != IngressForwardAuth ||
		(r.Authentication != AuthenticationHuman && r.Authentication != AuthenticationHumanDevice)):
		return errors.New("only a forward-auth route a person signs in to takes the gate's LAN session")
	case r.ApplicationTool && (r.Privilege != PrivilegeAdmin || r.Authentication != AuthenticationHumanDevice || r.IngressAuth != IngressForwardAuth):
		return errors.New("only a forward-auth administrator route with device proof is an application tool")
	case r.ApplicationSignIn != "" && (!r.ApplicationTool || r.ApplicationSignIn != OpenCodeSignIn):
		return errors.New("only a known application tool takes a sign-in from the gate")
	case r.DeviceProofEndpoint && (r.Privilege != PrivilegeSignIn || r.IngressAuth != IngressNative || r.IdentityAdministration != "" ||
		r.ExactPath || r.Path != DeviceProofEndpointPath):
		return errors.New("only the Authority's device identity routes verify device proofs at their endpoint")
	}
	return nil
}

func (l *RateLimit) Valid() bool {
	return l != nil && l.Requests >= 1 && l.WindowSeconds >= 1
}

// lookup returns the route the router selected for host and path: an exact
// host, then the longest matching Path or PathPrefix rule.
func (t Table) Lookup(host, path string) (Route, bool) {
	var best Route
	found := false
	for _, route := range t.Routes {
		if route.Host != host {
			continue
		}
		if route.ExactPath {
			if path != route.Path {
				continue
			}
		} else if !strings.HasPrefix(path, route.Path) {
			continue
		}
		if !found || ruleLength(route) > ruleLength(best) {
			best, found = route, true
		}
	}
	return best, found
}

// ruleLength mirrors the router priority: a longer rule wins and an exact
// Path rule wins over a prefix of the same length.
func ruleLength(route Route) int {
	length := len(route.Path) * 2
	if route.ExactPath {
		length++
	}
	return length
}

func HasDotSegment(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}

func isVaultAdminPath(requestPath string) bool {
	cleaned := strings.ToLower(path.Clean(requestPath))
	return cleaned == "/admin" || strings.HasPrefix(cleaned, "/admin/")
}

// BrowserSessionAllowed is the §6.3 browser path for personal services and
// application tools. Vault administration remains a device-proof/Owner step-up
// surface, and so does every other privileged route.
func (r Route) BrowserSessionAllowed(requestPath string) bool {
	if r.Authentication != AuthenticationHuman && r.Authentication != AuthenticationHumanDevice {
		return false
	}
	if r.Privilege == PrivilegeUser || (r.Privilege == PrivilegeAdmin && r.ApplicationTool) {
		return true
	}
	return r.Privilege == PrivilegeVault && !isVaultAdminPath(requestPath)
}

// KombifySessionAllowed reports whether a device-less kombify-account browser
// session (D-2026-12-16-08) may reach this route. Only AuthenticationHuman
// user routes are admitted; administration, identity, secrets, recovery and
// personal Vault always require the Homelab passkey.
func (r Route) KombifySessionAllowed(_ string) bool {
	return r.Authentication == AuthenticationHuman && r.Privilege == PrivilegeUser
}

// AppOIDCSessionAllowed is the §6.3 device-bound Pocket ID app OIDC session
// path for native clients (such as Bitwarden clients against Vaultwarden),
// Owner-opened away user apps and mobile apps at home. Vault administration
// (/admin) remains a per-request device-proof/Owner step-up surface.
func (r Route) AppOIDCSessionAllowed(requestPath string) bool {
	if r.Authentication != AuthenticationHuman && r.Authentication != AuthenticationHumanDevice {
		return false
	}
	if r.Privilege == PrivilegeVault {
		return !isVaultAdminPath(requestPath)
	}
	return r.Privilege == PrivilegeUser && (r.AppAccessAway || r.AppAccessHome)
}

// AppCredentialRouter reports whether the module's own mobile app can send a
// custom request header and therefore gets a LAN router for the Hub's app
// credentials (Immich: Settings, Advanced, custom proxy headers).
func AppCredentialRouter(moduleRef string) bool {
	return moduleRef == "stackkits-immich-runtime" || moduleRef == "stackkits-immich-lite-runtime"
}

// AppCredentialRule narrows a host rule to requests that carry one of the
// Hub's app credentials. No space follows a comma, so the rule reads back
// byte for byte.
func AppCredentialRule(rule string) string {
	return rule + " && (HeaderRegexp(`" + HeaderAppOIDC + "`,`.+`) || HeaderRegexp(`" + HeaderAppPass + "`,`.+`))"
}

// ApplicationToolPage names the modules whose administrator route is a page a
// person opens in a browser. The list is closed: another http route only
// administrators reach (the Forgejo runner answers a health check there) keeps
// the per-request device proof and gets no link in the Hub until it is added.
func ApplicationToolPage(moduleRef string) bool {
	switch moduleRef {
	case "stackkits-opencode-runtime", "stackkits-workbench-host-runtime", "stackkits-dockur-windows-runtime",
		"stackkits-pihole-runtime", "stackkits-ntfy-live-runtime", "stackkits-marketplace-coolify-runtime":
		return true
	}
	return false
}

// ApplicationToolFrameOptions is the X-Frame-Options every answer of an
// application tool carries. The gate refuses a frame at the page load, but it
// does not see a page a service worker takes from its cache; the header stays
// on that copy. Only the tool itself may frame its pages: OpenCode's own policy
// shows frames of its origin (frame-src 'self'). It is no Content-Security-Policy,
// because that would replace the one the tool sends.
const ApplicationToolFrameOptions = "SAMEORIGIN"

// OpenCodeSignIn is the HTTP Basic user name OpenCode expects, and the name of
// its password file in the stackkit-server custody.
const OpenCodeSignIn = "opencode"

// ApplicationToolSignIn is the sign-in the gate presents to a module's page, or
// "". OpenCode always wants a password and has no other sign-in; without one of
// ours it makes a new one at every start and prints it only in its log.
func ApplicationToolSignIn(moduleRef string) string {
	if moduleRef == "stackkits-opencode-runtime" {
		return OpenCodeSignIn
	}
	return ""
}
