package accessgatetable

import (
	"path"
	"slices"
	"strings"
)

// AppAddressPrefix starts the personal server address of a phone or desktop
// app: https://<host>/stackkit-app/<credential>. Such an app is given one server
// address and nothing else, so the credential the Hub issued to a person's
// enrolled device is part of it. The gate checks it on every request, at home
// and away, and the router takes it off before the application sees the request.
const AppAddressPrefix = "/stackkit-app/"

// AppAddressSuffix ends the names of the routers of a personal app address.
const AppAddressSuffix = "-app-address"

// AppAddress is what an application's own apps reach through a personal
// address. Everything else of the application stays closed there, above all its
// administration, so whoever holds a leaked address gets no further than the
// app itself would, and still has to sign in to the application.
type AppAddress struct {
	// Name is the app a person looks for in the store.
	Name string
	// service is the application's name in the plan, as Route.Service carries it.
	service string
	// open are the paths the app calls: "/api/" with everything below it, or
	// one exact path without a closing slash.
	open []string
	// closed are administration paths below the open ones, readOnly those of
	// them the app reads. Both hold for the path and everything below it, in
	// any spelling of upper and lower case.
	closed, readOnly []string
	// pages is where the application's web page starts when the app shows that
	// page in its own window.
	pages string
	// answers says that the application names the address in what it answers its
	// apps, because they go on with the address they read there. It is given the
	// address in X-Forwarded-Prefix.
	answers bool
}

// appAddresses are the applications whose apps keep a path in the server
// address, by the name in Route.AppAddress. The paths come from the source of
// the apps and of the servers (docs/IDENTITY-STACKKITS.md, "Phone and desktop
// apps").
var appAddresses = map[string]AppAddress{
	"vaultwarden": {Name: "Bitwarden", service: "vault", open: []string{"/api/", "/identity/", "/icons/", "/notifications/", "/events/"}},
	"immich": {Name: "Immich", service: "photos", open: []string{"/api/", "/.well-known/immich"}, closed: []string{
		"/api/admin", "/api/auth/admin-sign-up", "/api/jobs", "/api/libraries", "/api/queues", "/api/server/license",
		"/api/server/statistics", "/api/system-config", "/api/system-metadata",
	}},
	// Jellyfin's app shows Jellyfin's own page; its programs share the root.
	"jellyfin": {Name: "Jellyfin", service: "media", open: []string{"/"}, pages: "/web/", closed: []string{
		"/Auth/Keys", "/Backup", "/Devices", "/Environment", "/Library/VirtualFolders", "/Packages", "/Plugins",
		"/ScheduledTasks", "/sso", "/Startup", "/System/ActivityLog", "/System/Configuration", "/System/Logs",
		"/System/Restart", "/System/Shutdown", "/Users/New",
	}},
	"audiobookshelf": {Name: "Audiobookshelf", service: "media-audiobooks", open: []string{
		"/api/", "/auth/", "/hls/", "/login", "/logout", "/ping", "/public/", "/socket.io/", "/status",
	}, closed: []string{
		"/api/api-keys", "/api/auth-settings", "/api/backups", "/api/cache", "/api/custom-metadata-providers",
		"/api/emails/settings", "/api/filesystem", "/api/logger-data", "/api/notifications", "/api/settings", "/api/users",
	}},
	// Music apps speak Subsonic, which Navidrome serves below /rest/ alone.
	"navidrome": {Name: "Subsonic", service: "media-music", open: []string{"/rest/"}},
	"nextcloud": {Name: "Nextcloud", service: "files", answers: true, open: []string{
		"/.well-known/", "/apps/", "/avatar/", "/core/", "/index.php/", "/login/v2", "/login/v2/", "/ocs/", "/remote.php/", "/status.php",
	}, closed: []string{
		"/apps/files_external/globalstorages", "/apps/serverinfo", "/apps/settings", "/apps/theming/ajax",
		"/apps/updatenotification", "/apps/workflowengine", "/index.php/apps/files_external/globalstorages",
		"/index.php/apps/serverinfo", "/index.php/apps/settings", "/index.php/apps/theming/ajax",
		"/index.php/apps/updatenotification", "/index.php/apps/workflowengine", "/index.php/settings",
		"/ocs/v1.php/apps/provisioning_api", "/ocs/v2.php/apps/provisioning_api",
		"/ocs/v1.php/apps/serverinfo", "/ocs/v2.php/apps/serverinfo", "/ocs/v1.php/apps/workflowengine", "/ocs/v2.php/apps/workflowengine",
	}, readOnly: []string{
		"/ocs/v1.php/cloud/apps", "/ocs/v2.php/cloud/apps", "/ocs/v1.php/cloud/groups", "/ocs/v2.php/cloud/groups",
		"/ocs/v1.php/cloud/users", "/ocs/v2.php/cloud/users",
	}},
	"paperless": {Name: "Paperless Mobile", service: "documents", open: []string{"/api/"}, closed: []string{
		"/api/logs", "/api/mail_accounts", "/api/mail_rules", "/api/processed_mail", "/api/workflows",
	}, readOnly: []string{"/api/config", "/api/groups", "/api/users"}},
}

// AppAddressModule is the Route.AppAddress of a module, or "" when its apps
// cannot use a personal address.
func AppAddressModule(moduleRef string) string {
	switch moduleRef {
	case "stackkits-vaultwarden-runtime":
		return "vaultwarden"
	case "stackkits-immich-runtime", "stackkits-immich-lite-runtime":
		return "immich"
	case "stackkits-jellyfin-runtime":
		return "jellyfin"
	case "stackkits-audiobookshelf-runtime":
		return "audiobookshelf"
	case "stackkits-navidrome-runtime":
		return "navidrome"
	case "stackkits-nextcloud-runtime":
		return "nextcloud"
	case "stackkits-paperless-runtime":
		return "paperless"
	}
	return ""
}

// AppAddressService is the service of a Route.AppAddress as the Hub names it, or
// "" for an unknown one.
func AppAddressService(app string) string { return appAddresses[app].service }

// WithAppAddress returns the route with the personal app address of its
// module, where the route can carry one.
func (r Route) WithAppAddress(moduleRef string) Route {
	next := r
	next.AppAddress = AppAddressModule(moduleRef)
	if next.AppAddress == "" || !next.appAddressRoute() {
		return r
	}
	return next
}

func (r Route) appAddressRoute() bool {
	_, known := appAddresses[r.AppAddress]
	return known && r.Path == "/" && !r.ExactPath && (r.Privilege == PrivilegeUser || r.Privilege == PrivilegeVault) &&
		(r.Authentication == AuthenticationHuman || r.Authentication == AuthenticationHumanDevice)
}

// AppAddressName is the app a person enters the route's address in, or "".
func (r Route) AppAddressName() string { return appAddresses[r.AppAddress].Name }

// AppAddressOpen reports a request an app may make through its personal
// address.
func (r Route) AppAddressOpen(method, requestPath string) bool {
	address, known := appAddresses[r.AppAddress]
	if !known {
		return false
	}
	below := func(name string) bool { return pathBelow(requestPath, name) }
	if slices.ContainsFunc(address.closed, below) || method != "GET" && method != "HEAD" && slices.ContainsFunc(address.readOnly, below) {
		return false
	}
	return slices.ContainsFunc(address.open, func(open string) bool {
		return requestPath == open || strings.HasSuffix(open, "/") && strings.HasPrefix(requestPath, open)
	})
}

// AppAddressPage reports a page the app itself shows through its address.
func (r Route) AppAddressPage(requestPath string) bool {
	pages := appAddresses[r.AppAddress].pages
	return pages != "" && strings.HasPrefix(requestPath, pages)
}

// AppAddressStart is where the app's page starts for an app that opens the bare
// address, or "".
func (r Route) AppAddressStart() string { return appAddresses[r.AppAddress].pages }

// pathBelow reports name and everything below it, however the request spells
// upper and lower case, repeated slashes and a closing one.
func pathBelow(requestPath, name string) bool {
	cleaned, name := strings.ToLower(path.Clean(requestPath)), strings.ToLower(name)
	return cleaned == name || strings.HasPrefix(cleaned, name+"/")
}

// AddAppAddressRouters gives the router of an application with personal app
// addresses a second one for them. The gate decides on the full address first;
// the address part is taken off afterwards, and only an application that has to
// answer with it is told. On the LAN listener the gate stands alone in front (an app has no
// TinyAuth cookie), on the path that opens nothing without a credential it
// verified itself. On the remote listener the gate already stands before every
// router; a Cloud home's only router carries the remote gate. No space follows a
// comma, so the labels read back byte for byte.
func AddAppAddressRouters(labels map[string]string, moduleRef, router string) {
	base := "traefik.http.routers." + router
	hostRule := strings.HasPrefix(strings.TrimPrefix(labels[base+".rule"], "("), "Host(")
	if AppAddressModule(moduleRef) == "" || !hostRule {
		return
	}
	gate := "stackkit-access-gate-lan-session@docker"
	if first, _, _ := strings.Cut(labels[base+".middlewares"], ","); first == "stackkit-access-gate-remote@docker" {
		gate = first
	}
	name := router + AppAddressSuffix
	strip := name + "-strip@docker"
	labels["traefik.http.middlewares."+name+"-strip.stripprefixregex.regex"] = "^" + AppAddressPrefix + "[^/]+"
	if !appAddresses[AppAddressModule(moduleRef)].answers {
		strip += "," + name + "-clean@docker"
		labels["traefik.http.middlewares."+name+"-clean.headers.customrequestheaders.X-Forwarded-Prefix"] = ""
	}
	add := func(source, target, middlewares string) {
		labels[target+".rule"] = labels[source+".rule"] + " && PathPrefix(`" + AppAddressPrefix + "`)"
		labels[target+".priority"] = "1500"
		labels[target+".middlewares"] = middlewares
		labels[target+".service"] = router
		for _, setting := range []string{".entrypoints", ".tls", ".tls.certresolver"} {
			if value, set := labels[source+setting]; set {
				labels[target+setting] = value
			}
		}
	}
	add(base, "traefik.http.routers."+name, gate+","+strip)
	if labels[base+"-acme.rule"] != "" {
		add(base+"-acme", "traefik.http.routers."+name+"-acme", gate+","+strip)
	}
	if labels[base+"-remote.rule"] != "" {
		add(base+"-remote", "traefik.http.routers."+name+"-remote", strip)
	}
}
