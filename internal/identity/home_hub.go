package identity

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/clientsetup"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
)

// The Homelab Hub (homelab identity target §6.1, §6.3, D-2026-11-02-10) is
// the device client of everyone without the kombify app: an installable PWA
// on the Hub origin (https://base.<domain>) that holds a WebCrypto
// non-extractable device key, enrolls it with the person's own passkey,
// renews its device credential with DPoP proofs, lists and revokes the
// person's devices, confirms away enrollments and receives notices by Web
// Push. Its routes are a sign-in surface: the shell grants nothing, and every
// identity route authenticates the device proof or the passkey sign-in itself.
const (
	// HomeHubPathPrefix is the Hub's path on the Hub origin. The device
	// sign-in client's redirect (localowner.HomeDeviceCallbackPath) is inside
	// it, so the installed app's scope covers its own sign-in.
	HomeHubPathPrefix = "/device/"
	// The configuration and the code exchange are identity routes, so an
	// installed Hub works away while its shell installs and updates only from
	// the LAN listener.
	homeHubConfigPath = "/api/v1/identity/hub/config"
	homeHubTokenPath  = "/api/v1/identity/hub/token"
	// homeAccessListenerHeader is the listener class the Access Gate sets for
	// the backend (the router removes any client copy).
	homeAccessListenerHeader = "Stackkit-Access-Listener"

	homeHubMaxBodyBytes = 16 << 10
)

//go:embed hub
var homeHubAssets embed.FS

// homeHubConfig is what the Hub needs before the person signs in. It holds no
// secret.
type homeHubConfig struct {
	Issuer         string `json:"issuer"`
	ClientID       string `json:"clientId"`
	RedirectURI    string `json:"redirectUri"`
	HubOrigin      string `json:"hubOrigin"`
	HomeEnrollment string `json:"homeEnrollmentUrl,omitempty"`
	HomeDNS        string `json:"homeDns,omitempty"`
	// HomePresence is what a browser opens at home, with its device ID, to
	// finish an enrollment that waits. It is absent on a home without a LAN.
	HomePresence     string `json:"homePresenceUrl,omitempty"`
	AwayEnrollment   string `json:"awayEnrollmentUrl"`
	VAPIDPublicKey   string `json:"vapidPublicKey,omitempty"`
	CredentialWindow int    `json:"credentialSeconds"`
	// FirstDevice tells the Hub that the Owner's first device needs only the
	// passkey here. It says nothing about the devices that exist.
	FirstDevice bool `json:"firstDevice,omitempty"`
	// OnHomeNetwork tells the Hub that this request arrived on the verified LAN
	// listener. It grants no authorization; enrollment still requires the LAN
	// enrollment listener's own peer attestation and a passkey sign-in.
	OnHomeNetwork bool `json:"onHomeNetwork,omitempty"`
	// ClientSetup tells the Hub that a new device needs the client setup page
	// first: the homelab's names work only at home. No other homelab has the page.
	ClientSetup bool `json:"clientSetup,omitempty"`
	// LaunchHosts are the only hosts the Hub signs a launch proof for.
	LaunchHosts []string `json:"launchHosts"`
	// LaunchDomains are the names of the joined servers. The Hub signs a launch
	// proof for them and for every host below them.
	LaunchDomains []string `json:"launchDomains,omitempty"`
	// KombifyLaunchHosts are the AuthenticationHuman PrivilegeUser hosts that
	// admit kombify-account sessions (never Vault or privileged hosts).
	KombifyLaunchHosts []string `json:"kombifyLaunchHosts,omitempty"`
	// KombifySignInEnabled is true only when BOTH the runtime feature flag and
	// the Owner's custody policy (kombify-signin-policy.json) are enabled.
	KombifySignInEnabled bool   `json:"kombifySignInEnabled,omitempty"`
	KombifySignInNodeID  string `json:"kombifySignInNodeId,omitempty"`
	// AppHosts are the hosts the Owner opened to app passes away.
	AppHosts []string `json:"appHosts"`
	// AppOIDCHosts are the hosts the Hub binds Pocket ID app OIDC sessions for.
	AppOIDCHosts []string `json:"appOidcHosts"`
}

// NewHomeHubServer is the Hub listener of the Authority: the Hub PWA and the
// device-facing identity routes, behind the core routers on the Hub host. It
// carries no node API key, MCP or lifecycle route.
func NewHomeHubServer(ctx context.Context, root, listen string, options HomeHubOptions) (*http.Server, error) {
	if _, _, err := net.SplitHostPort(listen); err != nil {
		return nil, errors.New("identity: the Hub listener needs host:port")
	}
	if err := validHomeHubLANCredential(options.LANCredential); err != nil {
		return nil, err
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	RegisterHomeHubRoutes(mux, absolute, options)
	go deliverHomePushNotices(ctx, absolute)
	return &http.Server{
		Addr: listen, Handler: homeHubHost(absolute, options.LANCredential, mux),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second,
		MaxHeaderBytes: 32 << 10,
	}, nil
}

// HomeHubOptions wire the Hub to what its process does not hold itself.
type HomeHubOptions struct {
	// Signer is the host-side identity signer. Without it the recovery routes
	// answer recovery_unavailable.
	Signer HomeAuthoritySigner
	// AppHosts are the hosts with a route the Owner opened to app passes away
	// (the Access Gate's table); the Hub issues app passes for these only.
	AppHosts []string
	// AppOIDCHosts are the hosts that accept Hub-issued, device-bound Pocket ID
	// app OIDC sessions; the Hub issues app OIDC sessions for these only.
	AppOIDCHosts []string
	// AppAddressHosts are those of them whose phone and desktop apps open the
	// service with one personal server address, which the Hub then answers.
	AppAddressHosts []string
	// AppHostServices are the routes of the services whose apps get a personal
	// app host.
	AppHostServices []accessgatetable.Route
	// LaunchHosts are the hosts a browser session opens (personal user/Vault routes of the
	// Access Gate's table); the Hub signs launch proofs for these only.
	LaunchHosts []string
	// KombifyLaunchHosts are the AuthenticationHuman PrivilegeUser hosts that
	// admit kombify-account sessions (excludes Vault and privileged hosts).
	KombifyLaunchHosts []string
	// AdditionalLaunchHosts supplies signed local application routes at request time.
	AdditionalLaunchHosts func() ([]string, error)
	// AdditionalKombifyLaunchHosts supplies signed local user-only hosts at request time.
	AdditionalKombifyLaunchHosts func() ([]string, error)
	// ServiceRoutes loads the same signed local route table used by the Gate.
	ServiceRoutes func() (accessgatetable.Table, error)
	// Arrivals is what the Gate of this process admitted per route and listener.
	Arrivals *accessgatetable.Arrivals
	// LANCredential is the per-install Hub LAN credential
	// (LoadHomeHubLANCredential). Without it no request counts as LAN-gated,
	// so the client setup and the reach view know no request from home.
	LANCredential []byte
}

// RegisterHomeHubRoutes mounts the Hub shell, its configuration and code
// exchange, and every device-facing identity route on mux.
func RegisterHomeHubRoutes(mux *http.ServeMux, root string, options HomeHubOptions) {
	assets, _ := fs.Sub(homeHubAssets, "hub")
	look := new(homeHubLook)
	registerHomeHubServices(mux, root, options)
	registerHomeJoinedStateRoute(mux, root)
	mux.HandleFunc("GET "+homeHubConfigPath, func(w http.ResponseWriter, r *http.Request) {
		config, err := loadHomeHubConfig(root, options)
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "hub_unavailable", true)
			return
		}
		config.OnHomeNetwork = homeHubLANGated(r, options.LANCredential)
		writeHomeIdentityJSON(w, http.StatusOK, config)
	})
	mux.HandleFunc("POST "+homeHubTokenPath, func(w http.ResponseWriter, r *http.Request) {
		hub, ok := homeHubOrigin(root)
		if !ok || r.Header.Get("Origin") != hub {
			denyHomeIdentity(w, http.StatusForbidden, "origin_refused", false)
			return
		}
		var body struct {
			Code     string `json:"code"`
			Verifier string `json:"verifier"`
		}
		if !decodeHomeJSON(r.Body, homeHubMaxBodyBytes, &body, false) {
			denyHomeIdentity(w, http.StatusBadRequest, "invalid_request", false)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		token, err := localowner.ExchangeHomeDeviceCode(ctx, root, body.Code, body.Verifier)
		if err != nil {
			denyHomeIdentity(w, http.StatusUnauthorized, "sign_in_failed", false)
			return
		}
		writeHomeIdentityJSON(w, http.StatusOK, map[string]string{"idToken": token})
	})
	registerHomeKombifySignInRoutes(mux, root, options)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, HomeHubPathPrefix, http.StatusFound)
	})
	mux.HandleFunc("GET "+HomeHubPathPrefix+"{file...}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("file")
		if name == "" || name == "launch" || name == "kombify/callback" || name == strings.TrimPrefix(localowner.HomeDeviceCallbackPath, HomeHubPathPrefix) {
			name = "index.html"
		}
		raw, err := fs.ReadFile(assets, path.Clean(name))
		if err != nil || strings.Contains(name, "..") {
			http.NotFound(w, r)
			return
		}
		writeHomeHubAsset(w, root, name, look.asset(root, name, raw))
	})
	RegisterHomeIdentityRoutes(mux, root)
	mux.Handle("POST "+HomeEnrollmentPath, HomeEnrollmentHandler(root))
	mux.Handle("POST "+HomeDeviceRenewalPath, HomeDeviceRenewalHandler(root))
	// Recovery and the Owner's approvals answer at home and away alike
	// (D-2026-12-24-13): each asks for the proof of an Owner device. An edge that
	// reads a remote path sees a recovery code, worth nothing there without the
	// device key, and the passkey registration link only sealed to the browser
	// that asked (sealRecoveryLink). The recovery state and the Pocket ID admin
	// key are the host's, so the host-side signer answers the recovery routes.
	var recovery http.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		denyHomeIdentity(w, http.StatusServiceUnavailable, "recovery_unavailable", true)
	})
	if options.Signer != nil {
		recovery = options.Signer.RecoveryHandler()
	}
	for _, route := range []string{RecoveryRequestPath, RecoveryCompletePath, RecoveryCancelPath, RecoveryOwnerDevicePath} {
		mux.Handle("POST "+route, recovery)
	}
	mux.Handle("GET "+RecoveryDeviceNoticesPath, recovery)
	registerHomePushRoutes(mux, root)
	registerHomeAppPassRoutes(mux, root, options.AppHosts)
	registerHomeAppOIDCSessionRoutes(mux, root, options.AppOIDCHosts, options.AppAddressHosts)
	registerHomeAppHostRoutes(mux, root, options.AppHostServices)
	registerHomeStepUpRequestRoutes(mux, root)
	registerHomeVaultAdminLoginRoute(mux, root, options.Signer)
}

func loadHomeHubConfig(root string, options HomeHubOptions) (homeHubConfig, error) {
	// The Hub lives on the Authority; a joined server serves none.
	if homeJoined(root) {
		return homeHubConfig{}, errors.New("identity: this server joined an Authority; its Hub is the Authority's")
	}
	address, err := homeIdentityAddress(root)
	if err != nil {
		return homeHubConfig{}, err
	}
	hub, ok := homeHubOrigin(root)
	if !ok {
		return homeHubConfig{}, errors.New("identity: no Hub origin")
	}
	redirect, err := localowner.HomeDeviceCallbackURL(root)
	if err != nil {
		return homeHubConfig{}, err
	}
	config := homeHubConfig{
		Issuer: address.PocketIDOrigin(), ClientID: HomeDeviceClientID, RedirectURI: redirect, HubOrigin: hub,
		AwayEnrollment: hub + HomeEnrollmentPath, CredentialWindow: int(HomeDeviceCredentialLifetime / time.Second),
	}
	if bootstrap, bootstrapErr := LoadHomeEnrollmentBootstrap(root); bootstrapErr == nil {
		config.HomeEnrollment = bootstrap.HubEnrollmentURL
		config.HomeDNS = localevidence.ForwardingLANDNSAddress(root)
	}
	config.HomePresence = homePresenceURL(root)
	if policy, policyErr := LoadHomeEnrollmentPolicy(root); policyErr == nil {
		config.FirstDevice = policy.FirstDevice
	}
	config.ClientSetup = clientsetup.Offered(root)
	config.LaunchHosts, config.AppHosts, config.AppOIDCHosts = append([]string{}, options.LaunchHosts...), append([]string{}, options.AppHosts...), append([]string{}, options.AppOIDCHosts...)
	if options.AdditionalLaunchHosts != nil {
		hosts, err := options.AdditionalLaunchHosts()
		if err != nil {
			return config, err
		}
		config.LaunchHosts = append(config.LaunchHosts, hosts...)
	}
	// A joined server's hosts open browser sessions from this Hub too.
	config.LaunchDomains = homeJoinedLaunchHosts(root, time.Now())
	for _, host := range config.LaunchDomains {
		if !slices.Contains(config.LaunchHosts, host) {
			config.LaunchHosts = append(config.LaunchHosts, host)
		}
	}
	if key, keyErr := loadHomePushVAPIDPublicKey(root); keyErr == nil {
		config.VAPIDPublicKey = key
	}
	if HomeKombifySignInFeatureEnabled() {
		if active, ok := HomeKombifySignInActive(root); ok {
			allowed, err := resolvedKombifyLaunchHosts(options)
			if err == nil && len(allowed) > 0 {
				config.KombifySignInEnabled = true
				config.KombifySignInNodeID = active.Link.Key.Aud
				config.KombifyLaunchHosts = allowed
			}
		}
	}
	return config, nil
}

func resolvedKombifyLaunchHosts(options HomeHubOptions) ([]string, error) {
	hosts := append([]string{}, options.KombifyLaunchHosts...)
	if options.AdditionalKombifyLaunchHosts != nil {
		extra, err := options.AdditionalKombifyLaunchHosts()
		if err != nil {
			return nil, err
		}
		for _, h := range extra {
			if !slices.Contains(hosts, h) {
				hosts = append(hosts, h)
			}
		}
	}
	slices.Sort(hosts)
	return hosts, nil
}

func registerHomeKombifySignInRoutes(mux *http.ServeMux, root string, options HomeHubOptions) {
	mux.HandleFunc("POST "+HomeKombifySignInStartPath, func(w http.ResponseWriter, r *http.Request) {
		if !HomeKombifySignInFeatureEnabled() {
			denyHomeIdentity(w, http.StatusForbidden, "kombify_signin_disabled", false)
			return
		}
		hub, ok := homeHubOrigin(root)
		if !ok || r.Header.Get("Origin") != hub {
			denyHomeIdentity(w, http.StatusForbidden, "origin_refused", false)
			return
		}
		var body struct {
			Host   string `json:"host"`
			Target string `json:"target"`
			State  string `json:"state"`
		}
		if !decodeHomeJSON(r.Body, homeHubMaxBodyBytes, &body, false) {
			denyHomeIdentity(w, http.StatusBadRequest, "invalid_request", false)
			return
		}
		allowed, err := resolvedKombifyLaunchHosts(options)
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "routes_unavailable", true)
			return
		}
		challenge, err := StartHomeKombifySignIn(root, HomeKombifySignInStartRequest{
			Host:         body.Host,
			Target:       body.Target,
			State:        body.State,
			Proof:        r.Header.Get("DPoP"),
			AllowedHosts: allowed,
		}, time.Now())
		switch {
		case errors.Is(err, ErrHomeKombifySignInDisabled):
			denyHomeIdentity(w, http.StatusForbidden, "kombify_signin_disabled", false)
		case errors.Is(err, ErrHomeKombifySignInRateLimited):
			denyHomeIdentity(w, http.StatusTooManyRequests, "rate_limited", true)
		case err != nil:
			denyHomeIdentity(w, http.StatusUnauthorized, "kombify_signin_refused", false)
		default:
			writeHomeIdentityJSON(w, http.StatusOK, challenge)
		}
	})
	mux.HandleFunc("POST "+HomeKombifySignInCompletePath, func(w http.ResponseWriter, r *http.Request) {
		if !HomeKombifySignInFeatureEnabled() {
			denyHomeIdentity(w, http.StatusForbidden, "kombify_signin_disabled", false)
			return
		}
		hub, ok := homeHubOrigin(root)
		if !ok || r.Header.Get("Origin") != hub {
			denyHomeIdentity(w, http.StatusForbidden, "origin_refused", false)
			return
		}
		var body struct {
			Nonce     string `json:"nonce"`
			Assertion string `json:"assertion"`
		}
		if !decodeHomeJSON(r.Body, homeHubMaxBodyBytes, &body, false) {
			denyHomeIdentity(w, http.StatusBadRequest, "invalid_request", false)
			return
		}
		redirect, err := CompleteHomeKombifySignIn(root, HomeKombifySignInCompleteRequest{
			Nonce:     body.Nonce,
			Assertion: body.Assertion,
			Proof:     r.Header.Get("DPoP"),
		}, time.Now())
		switch {
		case errors.Is(err, ErrHomeKombifySignInDisabled):
			denyHomeIdentity(w, http.StatusForbidden, "kombify_signin_disabled", false)
		case errors.Is(err, ErrHomeKombifySignInRateLimited):
			denyHomeIdentity(w, http.StatusTooManyRequests, "rate_limited", true)
		case err != nil:
			denyHomeIdentity(w, http.StatusUnauthorized, "kombify_signin_refused", false)
		default:
			writeHomeIdentityJSON(w, http.StatusOK, redirect)
		}
	})
}

// homeHubHost serves only the Hub host. The routers send nothing else here; a
// request naming another host never reaches the identity routes.
func homeHubHost(root string, credential []byte, next http.Handler) http.Handler {
	setup := clientsetup.Handler(root, func(r *http.Request) bool { return homeHubLANGated(r, credential) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == clientsetup.Path || strings.HasPrefix(r.URL.Path, clientsetup.Path+"/") {
			setup.ServeHTTP(w, r)
			return
		}
		hub, ok := homeHubOrigin(root)
		host := strings.ToLower(r.Host)
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		if !ok || "https://"+host != hub {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

var homeHubContentTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8",
	".webmanifest": "application/manifest+json", ".png": "image/png", ".svg": "image/svg+xml",
}

func writeHomeHubAsset(w http.ResponseWriter, root, name string, raw []byte) {
	contentType, ok := homeHubContentTypes[path.Ext(name)]
	if !ok {
		contentType = "application/octet-stream"
	}
	connect := "'self'"
	if bootstrap, err := LoadHomeEnrollmentBootstrap(root); err == nil && bootstrap.HubEnrollmentURL != "" {
		if origin, originErr := homeOriginOf(bootstrap.HubEnrollmentURL); originErr == nil {
			connect += " " + origin
		}
	}
	header := w.Header()
	header.Set("Content-Type", contentType)
	header.Set("Cache-Control", "no-cache")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Cross-Origin-Opener-Policy", "same-origin")
	header.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src "+connect+
		"; manifest-src 'self'; worker-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func homeOriginOf(raw string) (string, error) {
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok || scheme != "https" {
		return "", errors.New("identity: not an https URL")
	}
	host, _, _ := strings.Cut(rest, "/")
	if host == "" {
		return "", errors.New("identity: no host")
	}
	return "https://" + host, nil
}
