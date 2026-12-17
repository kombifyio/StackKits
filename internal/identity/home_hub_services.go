package identity

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
)

const homeHubServicesPath = "/api/v1/identity/home/service-routes"

// A route observation is not permission to open an app. The Gate and the app
// still authenticate each request. No server or browser probe is sent to a
// service, and the caller cannot supply a destination.
type homeHubService struct {
	Host       string    `json:"host"`
	ExpiresAt  time.Time `json:"expiresAt"`
	Configured bool      `json:"configured"`
}

// Only the Gate classifies a request. Unstamped, conflicting and unsupported
// listeners cannot establish LAN or offsite access.
func homeHubListener(r *http.Request, table accessgatetable.Table) string {
	values := r.Header.Values(homeAccessListenerHeader)
	if len(values) == 1 && (values[0] == accessgatetable.ListenerRemote ||
		(values[0] == accessgatetable.ListenerLAN && table.LANListener)) {
		return values[0]
	}
	return "unknown"
}

func registerHomeHubServices(mux *http.ServeMux, root string, options HomeHubOptions) {
	mux.Handle("GET "+homeHubServicesPath, homeDeviceAuthenticated(root, func(w http.ResponseWriter, r *http.Request, _ *HomeVerifier, caller HomeAuthentication, _ HomeActor) {
		if options.ServiceRoutes == nil {
			// A Hub without a Gate has no native service routes to offer.
			writeHomeIdentityJSON(w, http.StatusOK, map[string]any{"hubListener": "unknown", "services": []homeHubService{}})
			return
		}
		table, err := options.ServiceRoutes()
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "routes_unavailable", true)
			return
		}
		// Owner management lists can include other accounts. This view never does.
		actor := HomeActor{Account: caller.Subject, Device: caller.Device}
		passes, err := ListHomeAppPasses(root, actor)
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
			return
		}
		sessions, err := ListHomeAppOIDCSessions(root, actor)
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
			return
		}
		listener := homeHubListener(r, table)
		services := homeHubServices(table, listener, caller, passes, sessions, time.Now())
		writeHomeIdentityJSON(w, http.StatusOK, map[string]any{"hubListener": listener, "services": services})
	}))
}

// Match the exact GET / handoff, not another path on the same host. A
// replacement grant or an OIDC session can outlive an earlier app pass.
func homeHubServices(table accessgatetable.Table, listener string, caller HomeAuthentication,
	passes []HomeAppPass, sessions []HomeAppOIDCSession, now time.Time) []homeHubService {
	byHost := make(map[string]homeHubService)
	add := func(host, account, device string, expires time.Time, revoked *time.Time, oidc bool) {
		if account != caller.Subject || device != caller.Device || revoked != nil || !expires.After(now) ||
			!expires.After(byHost[host].ExpiresAt) || len(host) > 253 || !accessgatetable.HostPattern.MatchString(host) {
			return
		}
		// Do not permit a numeric final label to be reinterpreted as an IPv4 address by a browser.
		dot := strings.LastIndexByte(host, '.')
		if dot <= 0 || dot+1 >= len(host) || host[dot+1] < 'a' || host[dot+1] > 'z' {
			return
		}
		route, ok := table.Lookup(host, "/")
		if !ok || !route.BrowserSessionAllowed("/") ||
			(len(route.AllowedMethods) != 0 && !slices.Contains(route.AllowedMethods, http.MethodGet)) {
			return
		}
		// Native grants are issued separately. Recheck their applicability
		// on the current signed route, including dynamic route changes.
		if (oidc && !route.AppOIDCSessionAllowed("/")) || (!oidc && !route.AppAccessAway) {
			return
		}
		configured := listener == accessgatetable.ListenerLAN && table.LANListener
		if listener == accessgatetable.ListenerRemote {
			configured = (route.Exposure == accessgatetable.ExposureRemotePrivate || route.Exposure == accessgatetable.ExposurePublic) &&
				(!slices.Contains(accessgatetable.LANBoundPrivileges, route.Privilege) || route.OwnerRemoteOptIn)
		}
		byHost[host] = homeHubService{Host: host, ExpiresAt: expires, Configured: configured}
	}
	for _, pass := range passes {
		add(pass.Host, pass.Account, pass.Device, pass.ExpiresAt, pass.RevokedAt, false)
	}
	for _, session := range sessions {
		add(session.Host, session.Account, session.Device, session.ExpiresAt, session.RevokedAt, true)
	}
	result := make([]homeHubService, 0, len(byHost))
	for _, service := range byHost {
		result = append(result, service)
	}
	slices.SortFunc(result, func(a, b homeHubService) int { return strings.Compare(a.Host, b.Host) })
	return result
}
