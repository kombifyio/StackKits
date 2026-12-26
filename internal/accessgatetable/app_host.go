package accessgatetable

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/kombifyio/stackkits/foundation"
)

// A personal app host is the server address of an app that keeps only scheme,
// host and port of the address a person enters: https://<label>.<domain>, one
// random label under the homelab's own domain for one device and one
// application. DNS and TLS show the name to others, so it is an identifier and
// never a credential: the Gate resolves it to its device on every request and
// opens only what AppHostRequest names
// (docs/IDENTITY-STACKKITS.md, "Personal app host").

// AppHostSuffix ends the names of the routers of a personal app host.
const AppHostSuffix = "-app-host"

// appHostLabel is "app-" and 130 random bits in lower case base32.
const appHostLabel = `app-[a-z2-7]{26}`

var appHostLabelPattern = regexp.MustCompile(`^` + appHostLabel + `$`)

// managedZone is the zone every homelab with a managed address shares. A
// name directly below it is no homelab's own. The value is the single CUE
// authority (foundation.ManagedAddressParentDomain), never a local literal.
var managedZone = foundation.ManagedAddressParentDomain

// homeAssistantAppHost is the Route.AppHost of Home Assistant.
const homeAssistantAppHost = "home-assistant"

// AppHostModule is the Route.AppHost of a module, or "" when its apps need no
// address of their own.
func AppHostModule(moduleRef string) string {
	if moduleRef == "stackkits-home-assistant-runtime" {
		return homeAssistantAppHost
	}
	return ""
}

// WithAppHost returns the route with the personal app hosts of its module,
// where the route can carry them.
func (r Route) WithAppHost(moduleRef string) Route {
	next := r
	next.AppHost = AppHostModule(moduleRef)
	if next.AppHost == "" || !next.appHostRoute() {
		return r
	}
	return next
}

func (r Route) appHostRoute() bool {
	return r.AppHost == homeAssistantAppHost && r.AppAddress == "" && r.Path == "/" && !r.ExactPath && !r.LANGateSession &&
		r.Privilege == PrivilegeUser && r.Authentication == AuthenticationHuman && r.IngressAuth == IngressForwardAuth &&
		AppHostParent(r.Host) != ""
}

// AppHostParent is the domain the personal app hosts of a service host live
// in, or "" when that domain is not the homelab's own.
func AppHostParent(serviceHost string) string {
	_, parent, _ := strings.Cut(serviceHost, ".")
	if parent == managedZone || !strings.Contains(parent, ".") {
		return ""
	}
	return parent
}

// AppHostName reports a name in the form of a personal app host and the domain
// it lies in. It says nothing about whether the name was ever given out.
func AppHostName(host string) (parent string, ok bool) {
	label, parent, _ := strings.Cut(host, ".")
	return parent, parent != "" && appHostLabelPattern.MatchString(label)
}

// AppHostName is the app a person enters the route's personal host in, or "".
func (r Route) AppHostName() string {
	if r.AppHost == homeAssistantAppHost {
		return "Home Assistant"
	}
	return ""
}

// AppHostBackend is where the Gate asks the application of the route whose a
// token or a webhook address is, on the core network, or "".
func (r Route) AppHostBackend() string {
	if r.AppHost == homeAssistantAppHost {
		return "http://home-assistant:8123"
	}
	return ""
}

// AppHostClass is what a request to a personal app host needs besides the
// name's active device, account and household groups.
type AppHostClass string

const (
	// AppHostClosed opens never.
	AppHostClosed AppHostClass = ""
	// AppHostShell is the application's public page: the same static files for
	// everybody, which hold nothing of the home.
	AppHostShell AppHostClass = "shell"
	// The five sign-in classes open while the window of the last passkey
	// confirmation in the Hub is open (AppHostClass.SignIn). They differ in what
	// one request costs the application: AppHostSignInCode starts a sign-in and
	// shows its code, AppHostSignInWait holds a stream until the code was
	// entered, AppHostSignInLogin takes a step of the login itself.
	AppHostSignIn      AppHostClass = "sign-in"
	AppHostSignInCode  AppHostClass = "sign-in-code"
	AppHostSignInWait  AppHostClass = "sign-in-wait"
	AppHostSignInLogin AppHostClass = "sign-in-login"
	AppHostSignInFile  AppHostClass = "sign-in-file"
	// AppHostToken is the token endpoint and the revocation.
	AppHostToken AppHostClass = "token"
	// AppHostSocket is the WebSocket upgrade.
	AppHostSocket AppHostClass = "socket"
	// AppHostWebhook is the address the application gave one registered app. It
	// needs the application to say that the app is this person's.
	AppHostWebhook AppHostClass = "webhook"
	// AppHostContent is a picture, stream or tile whose address carries the
	// application's own short-lived key.
	AppHostContent AppHostClass = "content"
	// AppHostAPI needs a bearer token the application confirms as this person's.
	AppHostAPI AppHostClass = "api"
)

// SignIn reports a class of the sign-in pages.
func (c AppHostClass) SignIn() bool { return strings.HasPrefix(string(c), string(AppHostSignIn)) }

// AppHostCall is one request to a personal app host. RawPath is the path as it
// was sent and Path the same one decoded.
type AppHostCall struct {
	Method, RawPath, Path, Query string
	// Bearer says that the request carries a bearer token, WebSocket that it
	// asks for a WebSocket. MapToken is the X-Map-Tiles-Token header.
	Bearer, WebSocket bool
	MapToken          string
}

// The addresses below come from the source of Home Assistant 2026.12.3
// (github.com/home-assistant/core), its frontend 20261125.7 and the packaged
// sign-in (internal/hassoidc).
var (
	// The pages of the frontend: its built-in panels and the dashboards, whose
	// names carry a hyphen (components/lovelace/const.py). IndexView answers all
	// of them with one and the same page.
	homeAssistantPanel = regexp.MustCompile(`^/(?:calendar|climate|config|energy|history|home|light|logbook|lovelace|maintenance|map|media-browser|notfound|profile|security|todo|[a-z0-9_]+(?:-[a-z0-9_]+)+)(?:/|$)`)
	// components/frontend/__init__.py, static_paths_configs.
	homeAssistantAsset = regexp.MustCompile(`^/(?:(?:static|frontend_latest|frontend_es5)/[A-Za-z0-9_./-]+|manifest\.json|service_worker\.js|sw-modern\.js|sw-legacy\.js)$`)
	// components/auth/login_flow.py and internal/hassoidc.
	homeAssistantLoginFlow = regexp.MustCompile(`^/auth/login_flow/[0-9A-Za-z]{26,32}$`)
	homeAssistantOIDCAsset = regexp.MustCompile(`^/auth/oidc/static/(?:injection\.js|style\.css|icon\.png)$`)
	// secrets.token_hex() (components/mobile_app/http_api.py).
	homeAssistantWebhook = regexp.MustCompile(`^/api/webhook/([0-9a-f]{64})$`)

	// Addresses that carry their key in the path.
	homeAssistantKeyedPath = regexp.MustCompile(`^/api/(?:` +
		// components/stream/hls.py: a camera's stream.
		`hls/[0-9a-f]{64}/(?:master_playlist\.m3u8|playlist\.m3u8|init\.mp4|segment/[0-9]{1,10}(?:\.[0-9]{1,10})?\.m4s)|` +
		// components/tts: the spoken answer of Assist.
		`tts_proxy/[A-Za-z0-9_-]{22}\.[a-z0-9]{1,8}|` +
		// components/image_upload: pictures of people and areas.
		`image/serve/[0-9a-f]{32}/(?:original|[0-9]{1,5}x[0-9]{1,5}))$`)
	// Addresses Home Assistant answers only with "token" or "authSig".
	homeAssistantTokenPath = regexp.MustCompile(`^/api/(?:` +
		// components/camera, components/image, components/media_player.
		`(?:camera_proxy|camera_proxy_stream|image_proxy|media_player_proxy)/[a-z0-9_]+\.[a-z0-9_]+|` +
		// components/brands: logos.
		`brands/(?:integration|marketplace|hardware)/[A-Za-z0-9_-]+/[A-Za-z0-9_@.-]+)$`)
	homeAssistantMediaArt = regexp.MustCompile(`^/api/media_player_proxy/[a-z0-9_]+\.[a-z0-9_]+/browse_media/`)
	// components/map_tiles/views.py.
	homeAssistantMapTile = regexp.MustCompile(`^/api/map_tiles/`)
	// Addresses Home Assistant answers only with "authSig" (requires_auth).
	homeAssistantSignedPath = regexp.MustCompile(`^(?:/api/image_proxy_stream/[a-z0-9_]+\.[a-z0-9_]+$|/media/)`)

	homeAssistantKey       = regexp.MustCompile(`^[0-9a-f]{32,64}$`)
	homeAssistantSignature = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$`)
)

// homeAssistantClosed stay closed with a valid token too. No app calls them:
// the personal path addresses of other applications, the first setup, the
// binding of the owner's account, the Supervisor and the
// interface of agents, which has its own way in.
var homeAssistantClosed = []string{"/stackkit-app", "/api/hassio", "/api/hassio_ingress", "/api/mcp", "/api/onboarding", "/api/stackkit"}

// AppHostRequest classifies a request to a personal app host of the route.
// Everything it does not name is closed.
func (r Route) AppHostRequest(call AppHostCall) AppHostClass {
	if r.AppHost != homeAssistantAppHost {
		return AppHostClosed
	}
	return homeAssistantRequest(call)
}

//nolint:gocyclo // One ordered table; what it does not name is closed.
func homeAssistantRequest(call AppHostCall) AppHostClass {
	path, read := call.Path, call.Method == "GET" || call.Method == "HEAD"
	// Two readings of one path are none. The router and the Gate refuse encoded
	// separators and dot segments before.
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "//") || strings.ContainsAny(path, ";\x7f") {
		return AppHostClosed
	}
	if call.WebSocket || path == "/api/websocket" {
		if call.WebSocket && call.Method == "GET" && call.RawPath == "/api/websocket" {
			return AppHostSocket
		}
		return AppHostClosed
	}
	for _, closed := range homeAssistantClosed {
		if pathBelow(path, closed) {
			return AppHostClosed
		}
	}
	plain := call.RawPath == path
	switch {
	case plain && call.Method == "POST" && (path == "/auth/token" || path == "/auth/revoke"):
		return AppHostToken
	case plain && call.Method == "POST" && homeAssistantWebhook.MatchString(path):
		return AppHostWebhook
	case strings.HasPrefix(path, "/auth/"):
		if plain {
			return homeAssistantSignIn(call.Method, path)
		}
		return AppHostClosed
	case pathBelow(path, "/api/webhook"), path == "/api", path == "/media":
		return AppHostClosed
	case call.Bearer && (strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/media/")):
		return AppHostAPI
	case read && homeAssistantContent(call, plain):
		return AppHostContent
	case strings.HasPrefix(path, "/api/"):
		// Without a token: the caller learns that one is missing.
		return AppHostAPI
	case read && (call.RawPath == "/" || plain && homeAssistantAsset.MatchString(path) || homeAssistantPanel.MatchString(call.RawPath)):
		return AppHostShell
	}
	return AppHostClosed
}

// homeAssistantSignIn names what the sign-in in the app's own window loads. The
// person confirms the code it shows on the application's normal address, so the
// way through the identity provider (redirect and callback) is not part of it.
func homeAssistantSignIn(method, path string) AppHostClass {
	switch method + " " + path {
	case "GET /auth/authorize", "GET /auth/providers", "POST /auth/oidc/finish":
		return AppHostSignIn
	case "GET /auth/oidc/welcome":
		return AppHostSignInCode
	case "GET /auth/oidc/device-sse":
		return AppHostSignInWait
	case "POST /auth/login_flow":
		return AppHostSignInLogin
	}
	switch {
	case (method == "POST" || method == "DELETE") && homeAssistantLoginFlow.MatchString(path):
		return AppHostSignInLogin
	case method == "GET" && homeAssistantOIDCAsset.MatchString(path):
		return AppHostSignInFile
	}
	return AppHostClosed
}

func homeAssistantContent(call AppHostCall, plain bool) bool {
	if plain && homeAssistantKeyedPath.MatchString(call.Path) {
		return true
	}
	query, err := url.ParseQuery(call.Query)
	if err != nil {
		return false
	}
	one := func(name string, form *regexp.Regexp) bool {
		return len(query[name]) == 1 && form.MatchString(query[name][0])
	}
	token, signed := one("token", homeAssistantKey), one("authSig", homeAssistantSignature)
	switch {
	case homeAssistantMapTile.MatchString(call.Path):
		return token || homeAssistantKey.MatchString(call.MapToken)
	case plain && homeAssistantTokenPath.MatchString(call.Path), homeAssistantMediaArt.MatchString(call.Path):
		return token || signed
	}
	return signed && homeAssistantSignedPath.MatchString(call.Path)
}

// AppHostWebhookID is the secret part of a webhook address, or "".
func AppHostWebhookID(path string) string {
	if match := homeAssistantWebhook.FindStringSubmatch(path); match != nil {
		return match[1]
	}
	return ""
}

// AddAppHostRouters gives the router of an application with personal app hosts
// a second one for them on each listener of a Home core. It matches only names
// of that form in the homelab's own domains. The Gate stands alone in front, on
// the path that opens nothing without a check of its own, and refuses a name it
// did not give out, so no such name reaches another route. The certificate is
// the homelab's wildcard one: a single name is never ordered. No space follows
// a comma, so the labels read back byte for byte.
func AddAppHostRouters(labels map[string]string, moduleRef, router string, hosts []string) {
	base := "traefik.http.routers." + router
	first, rest, _ := strings.Cut(labels[base+".middlewares"], ",")
	// Without a sign-in service behind the gate the host has no domain of the
	// homelab's own (Route.LANGateSession).
	if AppHostModule(moduleRef) == "" || first != "stackkit-access-gate-lan@docker" || rest == "" {
		return
	}
	var rules []string
	for _, host := range hosts {
		if parent := AppHostParent(host); parent != "" {
			rule := "HostRegexp(`^" + appHostLabel + `\.` + strings.ReplaceAll(parent, ".", `\.`) + "\\z`)"
			if !strings.Contains(strings.Join(rules, " "), rule) {
				rules = append(rules, rule)
			}
		}
	}
	if len(rules) == 0 {
		return
	}
	rule := strings.Join(rules, " || ")
	add := func(source, target, middlewares string) {
		labels[target+".rule"] = rule
		labels[target+".priority"] = "1500"
		labels[target+".service"] = router
		if middlewares != "" {
			labels[target+".middlewares"] = middlewares
		}
		for _, setting := range []string{".entrypoints", ".tls"} {
			if value, set := labels[source+setting]; set {
				labels[target+setting] = value
			}
		}
	}
	add(base, base+AppHostSuffix, "stackkit-access-gate-lan-session@docker")
	if labels[base+"-remote.rule"] != "" {
		add(base+"-remote", base+AppHostSuffix+"-remote", "")
	}
}
