package identity

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/engine"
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

// homeHubApp is one application this person may open from the Hub. Open is
// false only where the Gate would refuse it on the way this request came: an
// app whose person kept it at home. The application still asks for its own sign-in.
type homeHubApp struct {
	Service string `json:"service"`
	// Name is the application's own name, as its declaration gives it. It is
	// absent where more than one application stands behind the service.
	Name string `json:"name,omitempty"`
	Host string `json:"host"`
	Path string `json:"path"`
	Open bool   `json:"open"`
	// PhoneApp is the app this person can open the application with, given the
	// one address the Hub makes for it.
	PhoneApp string `json:"phoneApp,omitempty"`
	// PhoneHost says that this address is a host name of its own
	// (HomeAppHostsPath) and not one with a key in its path.
	PhoneHost bool `json:"phoneHost,omitempty"`
	// Logins are the passwords and keys of this application the Hub can show the
	// Owner (home_app_login.go). LoginsWait marks a device in its first 24 hours,
	// which is refused.
	Logins     []homeAppLogin `json:"logins,omitempty"`
	LoginsWait bool           `json:"loginsWait,omitempty"`
	// ActivateAtHome marks an application that opens on this device once it was
	// connected in the home network.
	ActivateAtHome bool `json:"activateAtHome,omitempty"`
	// Joined marks an application a joined server reported. The Hub always shows
	// its host name, so it cannot pass for one of the home server.
	Joined bool `json:"joined,omitempty"`
}

// homeHubApps lists each application once, at an address that opens on this
// listener if it has one. Joined Cloud applications from the same homelab's
// applied plan are appended without entering the Home Access Gate table. A
// person sees what their household groups admit; unknown membership offers
// only applications without a group ceiling.
func homeHubApps(table accessgatetable.Table, joinedApps []homeJoinedHubApp, listener string, owner bool, groups []string) []homeHubApp {
	result := []homeHubApp{}
	for _, route := range table.ServiceEntries() {
		if route.Service == "" || (route.Authentication != accessgatetable.AuthenticationNone && !route.BrowserSessionAllowed(route.Path)) {
			continue
		}
		if !owner && len(route.Groups) != 0 && !slices.ContainsFunc(groups, func(group string) bool { return slices.Contains(route.Groups, group) }) {
			continue
		}
		app := homeHubApp{Service: route.Service, Host: route.Host, Path: route.Path, Open: listener == homeHubListenerUnknown || table.OpensOn(route, listener),
			PhoneApp: route.AppAddressName()}
		if name := route.AppHostName(); name != "" {
			app.PhoneApp, app.PhoneHost = name, true
		}
		index := slices.IndexFunc(result, func(known homeHubApp) bool { return known.Service == app.Service })
		switch {
		case index < 0:
			result = append(result, app)
		case app.Open && !result[index].Open:
			result[index] = app
		}
	}
	for _, joined := range joinedApps {
		if joined.Service == "" || joined.Host == "" {
			continue
		}
		if !owner && len(joined.Groups) != 0 && !slices.ContainsFunc(groups, func(group string) bool { return slices.Contains(joined.Groups, group) }) {
			continue
		}
		if slices.ContainsFunc(result, func(known homeHubApp) bool { return known.Service == joined.Service }) {
			continue
		}
		routePath := joined.Path
		if routePath == "" {
			routePath = "/"
		}
		result = append(result, homeHubApp{
			Service: joined.Service,
			Host:    joined.Host,
			Path:    routePath,
			Open:    true,
		})
	}
	return result
}

// homeHubReach is the Owner's view of the ways to each service address: what the route
// table allows and when the Gate last let a request through that way. It never
// sends a probe. A VPN device arrives on the home listener, so the add-on is
// one state for the homelab and no per-service evidence.
type homeHubReach struct {
	Since    time.Time            `json:"since"`
	VPN      string               `json:"vpn"`
	Services []homeHubServiceWays `json:"services"`
}

type homeHubServiceWays struct {
	Service string     `json:"service,omitempty"`
	Host    string     `json:"host"`
	Path    string     `json:"path"`
	Home    homeHubWay `json:"home"`
	Away    homeHubWay `json:"away"`
}

type homeHubWay struct {
	Allowed bool       `json:"allowed"`
	LastAt  *time.Time `json:"lastAt,omitempty"`
}

func homeHubServiceReach(table accessgatetable.Table, arrivals *accessgatetable.Arrivals) []homeHubServiceWays {
	way := func(route accessgatetable.Route, listener string) homeHubWay {
		result := homeHubWay{Allowed: table.OpensOn(route, listener)}
		// A way that is closed now shows no earlier request.
		if at, ok := arrivals.Last(route, listener); ok && result.Allowed {
			result.LastAt = &at
		}
		return result
	}
	result := []homeHubServiceWays{}
	for _, route := range table.ServiceEntries() {
		result = append(result, homeHubServiceWays{
			Service: route.Service, Host: route.Host, Path: route.Path,
			Home: way(route, accessgatetable.ListenerLAN), Away: way(route, accessgatetable.ListenerRemote),
		})
	}
	return result
}

const homeHubListenerUnknown = "unknown"

// Only the Gate classifies a request. Unstamped, conflicting and unsupported
// listeners cannot establish LAN or offsite access, and a LAN claim counts
// only with the router's Hub LAN credential (homeHubLANGated).
func homeHubListener(r *http.Request, table accessgatetable.Table, credential []byte) string {
	values := r.Header.Values(homeAccessListenerHeader)
	switch {
	case len(values) == 1 && values[0] == accessgatetable.ListenerRemote:
		return values[0]
	case table.LANListener && homeHubLANGated(r, credential):
		return accessgatetable.ListenerLAN
	}
	return homeHubListenerUnknown
}

func registerHomeHubServices(mux *http.ServeMux, root string, options HomeHubOptions) {
	mux.Handle("GET "+homeHubServicesPath, homeDeviceAuthenticated(root, func(w http.ResponseWriter, r *http.Request, _ *HomeVerifier, caller HomeAuthentication, person HomeActor) {
		if options.ServiceRoutes == nil {
			// A Hub without a Gate has no native service routes to offer.
			writeHomeIdentityJSON(w, http.StatusOK, map[string]any{"hubListener": homeHubListenerUnknown, "services": []homeHubService{}})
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
		listener := homeHubListener(r, table, options.LANCredential)
		now := time.Now()
		services := homeHubServices(table, listener, caller, passes, sessions, now)
		groups, _ := HomeAccountGroups(root, caller.Subject, now)
		apps := homeHubApps(table, readHomeJoinedHubApps(root), listener, person.Owner, groups)
		if person.Owner && options.Signer != nil {
			offerAppLogins(r.Context(), root, options.Signer, table, apps, person, now)
		}
		// Only the home server's own applications offer their logins.
		apps = append(apps, homeHubJoinedServerApps(root, listener, person.Owner, groups, now)...)
		nameHomeHubApps(root, apps)
		holdAppsToActivate(apps, HomeAppsToActivate(root, caller.Subject, caller.Device, now))
		answer := map[string]any{"hubListener": listener, "services": services, "apps": apps}
		if person.Owner && options.Arrivals != nil {
			answer["reach"] = homeHubReach{
				Since: options.Arrivals.Since(), VPN: homeVPNState(root), Services: homeHubServiceReach(table, options.Arrivals),
			}
		}
		writeHomeIdentityJSON(w, http.StatusOK, answer)
	}))
}

// nameHomeHubApps adds the name of the application behind each address: a person
// looks for Gitea, not for "Dev". The applied plan says which application it is
// and the application's declaration what it is called. Without an answer the
// address keeps the name of its area.
func nameHomeHubApps(root string, apps []homeHubApp) {
	raw, err := readHomePrivate(root, homeResolvedPlanPath, homeResolvedPlanMaxBytes)
	if err != nil {
		return
	}
	var plan appliedHomeJoinedAppsPlan
	if json.Unmarshal(raw, &plan) != nil {
		return
	}
	for index := range apps {
		app := &apps[index]
		if app.Name != "" {
			continue
		}
		names, here := map[string]bool{}, map[string]bool{}
		for _, route := range plan.Network.Routes {
			if name := applicationName(route.ModuleRef); route.ServiceRef == app.Service && name != "" {
				names[name] = true
				if strings.EqualFold(route.Host, app.Host) {
					here[name] = true
				}
			}
		}
		// The same area can be served by another application on a joined server.
		if len(here) != 0 {
			names = here
		}
		if len(names) == 1 {
			for name := range names {
				app.Name = name
			}
		}
	}
}

func applicationName(moduleRef string) string {
	module, ok, err := engine.EmbeddedAppModuleV3(moduleRef)
	if !ok || err != nil || module.Catalog == nil {
		return ""
	}
	return module.Catalog.DisplayName
}

// holdAppsToActivate closes what the Gate holds back until this device was
// connected at home; the Hub offers that step there.
func holdAppsToActivate(apps []homeHubApp, held []string) {
	for index := range apps {
		if slices.Contains(held, apps[index].Service) {
			apps[index].Open, apps[index].ActivateAtHome = false, true
			apps[index].PhoneApp, apps[index].PhoneHost = "", false
		}
	}
}

// offerAppLogins adds the logins the signer can show to the applications of this
// server, which the Gate's own table names. Without the signer there are none.
func offerAppLogins(ctx context.Context, root string, signer HomeAuthoritySigner, table accessgatetable.Table, apps []homeHubApp, person HomeActor, now time.Time) {
	logins, err := signer.AppLogins(ctx)
	if err != nil {
		slog.Warn("the Hub offers no application logins", "error", err)
		return
	}
	registry, err := loadHomeDeviceRegistry(root)
	wait := err != nil || homeActorWaitsForAppLogin(registry, person, now)
	for index := range apps {
		if route, ok := table.Lookup(apps[index].Host, apps[index].Path); !ok || route.Service != apps[index].Service {
			continue
		}
		for _, login := range logins {
			if login.Service == apps[index].Service {
				apps[index].Logins, apps[index].LoginsWait = append(apps[index].Logins, login), wait
			}
		}
	}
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
		// The Hub lists a personal app address on its own.
		if (oidc && (route.AppAddress != "" || !route.AppOIDCSessionAllowed("/"))) || (!oidc && !route.AppAccessAway) {
			return
		}
		known := listener == accessgatetable.ListenerLAN || listener == accessgatetable.ListenerRemote
		configured := known && table.OpensOn(route, listener)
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
