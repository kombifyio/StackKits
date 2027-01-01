package nativehost

import (
	"github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/enteorigins"
	"github.com/kombifyio/stackkits/internal/originca"
	"reflect"
	"strconv"
	"strings"
)

// Values in the governed bundle belong to the container, not the Compose host.
// Only the generated secret environment references intentionally interpolate.
func standaloneComposeLiteralArguments(values []string) []string {
	result := make([]string, len(values))
	for i, value := range values {
		result[i] = strings.ReplaceAll(value, "$", "$$")
	}
	return result
}

func standaloneComposeVolumeOwnsPath(volumes []architecturev2renderer.ApplicationDeliveryVolumeDescriptor, path string) bool {
	for _, volume := range volumes {
		prefix := strings.TrimSuffix(volume.Target, "/")
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

func standaloneComposeKombifySessionEligible(moduleRef string) bool {
	switch moduleRef {
	case "",
		"stackkits-vaultwarden-runtime",
		"stackkits-passbolt-runtime",
		"stackkits-coolify-runtime",
		"stackkits-redroid-runtime",
		"stackkits-ntfy-live-runtime":
		return false
	default:
		return true
	}
}

func standaloneComposeHostRule(hosts []string, path string) string {
	if len(hosts) == 0 {
		return "PathPrefix(`" + path + "`)"
	}
	rule := "Host(`" + hosts[0] + "`)"
	if len(hosts) > 1 {
		// Every address of the service (#ServiceRouteAddressV1) is grouped so a
		// further condition binds to all of them.
		for _, host := range hosts[1:] {
			rule += " || Host(`" + host + "`)"
		}
		rule = "(" + rule + ")"
	}
	if path != "" && path != "/" {
		rule += " && PathPrefix(`" + path + "`)"
	}
	return rule
}

func standaloneComposeRouteLabels(route architecturev2renderer.ApplicationDeliveryRouteDescriptor, originServed bool) map[string]string {
	routingNetwork, _ := standaloneComposeCoreNetwork(route.CoreModuleRef) // validated before render or readback
	router := "stackkit-" + route.ServiceRef
	var primaryHosts, acmeAdditionalHosts []string
	if route.Host != "" {
		primaryHosts = append(primaryHosts, route.Host)
		splitACME := !standaloneComposeHomeCore(route.CoreModuleRef) && route.TLSRequired && route.TLSIssuerRef != "" &&
			originServed && originca.ManagedHost(route.Host)
		for _, host := range route.AdditionalHosts {
			if splitACME && !originca.ManagedHost(host) {
				acmeAdditionalHosts = append(acmeAdditionalHosts, host)
				continue
			}
			primaryHosts = append(primaryHosts, host)
		}
	}
	rule := standaloneComposeHostRule(primaryHosts, route.Path)
	entrypoint := "web"
	if route.TLSRequired {
		entrypoint = "websecure"
	}
	labels := map[string]string{
		"traefik.enable":                                                  "true",
		"traefik.docker.network":                                          routingNetwork,
		"traefik.http.routers." + router + ".entrypoints":                 entrypoint,
		"traefik.http.routers." + router + ".rule":                        rule,
		"traefik.http.services." + router + ".loadbalancer.server.port":   strconv.Itoa(route.TargetPort),
		"traefik.http.services." + router + ".loadbalancer.server.scheme": route.UpstreamProtocol,
		"io.stackkit.route.id":                                            route.ID,
		"io.stackkit.route.core-module-ref":                               route.CoreModuleRef,
		"io.stackkit.route.exposure":                                      route.Exposure,
		"io.stackkit.route.protocol":                                      route.Protocol,
		"io.stackkit.route.upstream-protocol":                             route.UpstreamProtocol,
		"io.stackkit.route.health-gate-ref":                               route.HealthGateRef,
		"io.stackkit.route.backend-pool-ref":                              route.BackendPoolRef,
		"io.stackkit.route.path":                                          route.Path,
		"io.stackkit.route.port":                                          strconv.Itoa(route.Port),
		"io.stackkit.route.target-port":                                   strconv.Itoa(route.TargetPort),
		"io.stackkit.route.tls.required":                                  strconv.FormatBool(route.TLSRequired),
		"io.stackkit.route.tls.mode":                                      route.TLSMode,
		"io.stackkit.route.tls.min-version":                               route.TLSMinVersion,
		"io.stackkit.route.tls.profile-ref":                               route.TLSProfileRef,
		"io.stackkit.route.tls.issuer-ref":                                route.TLSIssuerRef,
		"io.stackkit.route.tls.owner-capability-ref":                      route.TLSOwnerCapabilityRef,
	}
	if route.TLSRequired {
		labels["traefik.http.routers."+router+".tls"] = "true"
		// A managed kombify.me route served by the delivered Origin CA
		// certificate (ADR-0047), or a Home route the serving public-names
		// certificate covers, requests no ACME certificate.
		if route.TLSIssuerRef != "" && !originServed {
			// The plan carries provider-neutral issuer/profile identities. All
			// supported Compose core owners expose that authority to Traefik
			// through their installed resolver named "stackkits".
			labels["traefik.http.routers."+router+".tls.certresolver"] = "stackkits"
		}
	}
	if !standaloneComposeHomeCore(route.CoreModuleRef) {
		// A Cloud core has no LAN listener: its public listener is the remote
		// one, so the remote Access Gate is in front of every route and
		// TinyAuth's parent-domain cookie is never consulted.
		labels["traefik.http.routers."+router+".middlewares"] = "stackkit-access-gate-remote@docker"
		if len(acmeAdditionalHosts) != 0 {
			// Additional custom-domain hosts on a managed kombify.me home are not
			// covered by the delivered Origin CA certificate; give them their own
			// ACME router behind the same remote Access Gate and backend service.
			acmeRouter := router + "-acme"
			labels["traefik.http.routers."+acmeRouter+".entrypoints"] = entrypoint
			labels["traefik.http.routers."+acmeRouter+".rule"] = standaloneComposeHostRule(acmeAdditionalHosts, route.Path)
			labels["traefik.http.routers."+acmeRouter+".tls"] = "true"
			labels["traefik.http.routers."+acmeRouter+".tls.certresolver"] = "stackkits"
			labels["traefik.http.routers."+acmeRouter+".middlewares"] = "stackkit-access-gate-remote@docker"
			labels["traefik.http.routers."+acmeRouter+".service"] = router
		}
	} else {
		// LAN listener: the Access Gate decides first, then TinyAuth checks the
		// session and the route's groups. A native endpoint authenticates itself.
		if route.IngressAuth == "forward-auth" && route.LANGateSession {
			// No TinyAuth zone serves this host (a flat kombify.me name, an
			// apex or a foreign parent): the Access Gate alone decides it with
			// its own per-host session. Binding the core TinyAuth would loop
			// between sign-in domains (#1507).
			labels["traefik.http.routers."+router+".middlewares"] = "stackkit-access-gate-lan@docker"
		} else if route.IngressAuth == "forward-auth" {
			// A host on an owned zone signs in at that zone's own TinyAuth
			// (auth.<zone>), whose cookie parent is the host's own parent;
			// the primary TinyAuth would loop between sign-in domains (#1507).
			// Every auxiliary router below applies to both alike.
			forwardAuth := "stackkit-forward-auth@docker"
			if route.LANForwardAuthMiddleware != "" {
				forwardAuth = route.LANForwardAuthMiddleware
			}
			labels["traefik.http.routers."+router+".middlewares"] = "stackkit-access-gate-lan@docker," + forwardAuth
			if route.Host != "" && standaloneComposeKombifySessionEligible(route.ModuleRef) {
				// Optional kombify-account sessions (__Host-stackkit-kombify-session)
				// on LAN forward-auth user routes go to the dedicated fail-closed
				// /v1/gate/lan-session middleware (never /v1/gate/lan, never TinyAuth
				// fallthrough). Priority 1400 sits below gate-launch (2000) and
				// app-oidc/forge-api (1500) and above the default TinyAuth router.
				// \x3d avoids an '=' after the comma so standaloneComposeCSVMap
				// preserves the rule byte-for-byte.
				kombifyRouter := router + "-kombify-session"
				labels["traefik.http.routers."+kombifyRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+kombifyRouter+".rule"] = rule + " && HeaderRegexp(`Cookie`,`(?:^|;\\s*)__Host-stackkit-kombify-session\\x3d`)"
				labels["traefik.http.routers."+kombifyRouter+".priority"] = "1400"
				labels["traefik.http.routers."+kombifyRouter+".middlewares"] = "stackkit-access-gate-lan-session@docker"
				labels["traefik.http.routers."+kombifyRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+kombifyRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+kombifyRouter+".tls.certresolver"] = "stackkits"
					}
				}
			}
			// Native Vault clients carry a device-bound Hub OIDC session in
			// Stackkit-App-OIDC instead of a TinyAuth browser cookie. Route those
			// requests through the LAN Access Gate directly (priority 1500: above
			// the default host router, below the 2000 gate-launch routers); the
			// gate strips the header, refuses /admin, and enforces household
			// group membership fail-closed. No space after the comma so
			// standaloneComposeCSVMap reads the rule back byte-for-byte.
			if route.Host != "" && route.ModuleRef == "stackkits-vaultwarden-runtime" {
				appOIDCRouter := router + "-app-oidc"
				labels["traefik.http.routers."+appOIDCRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+appOIDCRouter+".rule"] = rule + " && HeaderRegexp(`Stackkit-App-OIDC`,`.+`)"
				labels["traefik.http.routers."+appOIDCRouter+".priority"] = "1500"
				labels["traefik.http.routers."+appOIDCRouter+".middlewares"] = "stackkit-access-gate-lan@docker"
				labels["traefik.http.routers."+appOIDCRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+appOIDCRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+appOIDCRouter+".tls.certresolver"] = "stackkits"
					}
				}
			}
			// Self-hosted CI (Woodpecker) performs server-to-server OAuth token
			// exchange (POST /login/oauth/access_token), token-authenticated
			// forge API calls (/api/v1/*), and authenticated Git smart HTTP
			// checkout (/*/info/refs, /*/git-upload-pack) against Gitea/Forgejo,
			// and receives cryptographically signed forge webhooks at
			// POST /api/hook. Route only those machine-authenticated endpoints
			// through the LAN Access Gate without interactive forward-auth while
			// keeping browser UIs behind TinyAuth. No spaces after commas so
			// standaloneComposeCSVMap reads the rule back byte-for-byte.
			if route.Host != "" && (route.ModuleRef == "stackkits-gitea-runtime" || route.ModuleRef == "stackkits-forgejo-runtime") {
				forgeAPIRouter := router + "-forge-api"
				labels["traefik.http.routers."+forgeAPIRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+forgeAPIRouter+".rule"] = rule + " && ((Method(`POST`) && Path(`/login/oauth/access_token`)) || (HeaderRegexp(`Authorization`,`.+`) && (PathPrefix(`/api/v1/`) || PathRegexp(`/info/refs$`) || PathRegexp(`/git-upload-pack$`))))"
				labels["traefik.http.routers."+forgeAPIRouter+".priority"] = "1500"
				labels["traefik.http.routers."+forgeAPIRouter+".middlewares"] = "stackkit-access-gate-lan@docker"
				labels["traefik.http.routers."+forgeAPIRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+forgeAPIRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+forgeAPIRouter+".tls.certresolver"] = "stackkits"
					}
				}
			}
			if route.Host != "" && route.ModuleRef == "stackkits-woodpecker-runtime" {
				webhookRouter := router + "-webhook"
				labels["traefik.http.routers."+webhookRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+webhookRouter+".rule"] = rule + " && Method(`POST`) && Path(`/api/hook`)"
				labels["traefik.http.routers."+webhookRouter+".priority"] = "1500"
				labels["traefik.http.routers."+webhookRouter+".middlewares"] = "stackkit-access-gate-lan@docker"
				labels["traefik.http.routers."+webhookRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+webhookRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+webhookRouter+".tls.certresolver"] = "stackkits"
					}
				}
			}
		}
		// Remote listener: the remote router binds the Access Gate to its only
		// entrypoint for every route, native endpoints included. Only a host
		// rule is published there: a host-less path rule could outrank another
		// host's router. The remote router reads only labelled containers.
		if route.Host != "" && (route.Exposure == "remote-private" || route.Exposure == "public") {
			remote := router + "-remote"
			labels[standaloneComposeRemoteListenerLabel] = "true"
			labels["traefik.http.routers."+remote+".entrypoints"] = "remote"
			labels["traefik.http.routers."+remote+".rule"] = rule
			labels["traefik.http.routers."+remote+".service"] = router
		}
	}
	if route.ModuleRef == ownapplication.ModuleRef {
		for key, value := range ownApplicationRouteLabels(route, originServed) {
			labels[key] = value
		}
	}
	accessgatetable.AddAppAddressRouters(labels, route.ModuleRef, router)
	accessgatetable.AddAppHostRouters(labels, route.ModuleRef, router, primaryHosts)
	if route.ModuleRef == enteorigins.ModuleRef {
		if origins, err := enteorigins.ValidateRoute(enteorigins.RouteInput{
			Host:        route.Host,
			Path:        route.Path,
			Port:        route.Port,
			Protocol:    route.Protocol,
			Exposure:    route.Exposure,
			IngressAuth: route.IngressAuth,
			TLSRequired: route.TLSRequired,
			TLSMode:     route.TLSMode,
		}); err == nil {
			primaryRule := "Host(`" + origins.PhotosHost + "`)"
			labels["traefik.http.routers."+router+".rule"] = primaryRule
			if _, hasRemote := labels["traefik.http.routers."+router+"-remote.rule"]; hasRemote {
				labels["traefik.http.routers."+router+"-remote.rule"] = primaryRule
			}
			for _, companion := range origins.Siblings() {
				subRouter := router + "-" + companion.Suffix
				subRule := "Host(`" + companion.Host + "`)"
				labels["traefik.http.routers."+subRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+subRouter+".rule"] = subRule
				labels["traefik.http.routers."+subRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+subRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+subRouter+".tls.certresolver"] = "stackkits"
					}
				}
				if !standaloneComposeHomeCore(route.CoreModuleRef) {
					labels["traefik.http.routers."+subRouter+".middlewares"] = "stackkit-access-gate-remote@docker"
				} else if route.Exposure == "remote-private" {
					subRemote := subRouter + "-remote"
					labels["traefik.http.routers."+subRemote+".entrypoints"] = "remote"
					labels["traefik.http.routers."+subRemote+".rule"] = subRule
					labels["traefik.http.routers."+subRemote+".service"] = router
				}
			}
		}
	}
	accessgatetable.AddFirstPageRouters(labels, route.ModuleRef)
	if accessgatetable.ApplicationToolPage(route.ModuleRef) {
		// A tool that runs commands on the server is never framed, whatever
		// its presentation says.
		standaloneComposeResponseHeaderLabels(labels, router, "tool-frame", map[string]string{
			"X-Frame-Options": accessgatetable.ApplicationToolFrameOptions,
		})
	} else if route.Embed {
		// An application whose catalog presentation allows it is framed by
		// kombify.io dashboards: the policy names the application itself and
		// kombify.io, and an empty value removes the application's own
		// X-Frame-Options.
		standaloneComposeResponseHeaderLabels(labels, router, "embed", map[string]string{
			"Content-Security-Policy": architecturev2renderer.ApplicationEmbedFrameAncestors, "X-Frame-Options": "",
		})
	}
	return labels
}

// standaloneComposeResponseHeaderLabels sets response headers on every router
// of the route. The headers middleware runs after the Access Gate and TinyAuth,
// so it changes no admission decision. Every other route keeps its headers
// untouched.
func standaloneComposeResponseHeaderLabels(labels map[string]string, router, name string, headers map[string]string) {
	middleware := router + "-" + name
	for header, value := range headers {
		labels["traefik.http.middlewares."+middleware+".headers.customresponseheaders."+header] = value
	}
	routers := make([]string, 0, 4)
	for key := range labels {
		if name, found := strings.CutPrefix(key, "traefik.http.routers."); found {
			if name, found = strings.CutSuffix(name, ".rule"); found {
				routers = append(routers, name)
			}
		}
	}
	for _, name := range routers {
		// The gate's own first page sets its framing policy itself; a header of
		// the router would replace the whole of it.
		if strings.HasSuffix(name, "-first") && middleware == router+"-embed" {
			continue
		}
		key := "traefik.http.routers." + name + ".middlewares"
		if chain := labels[key]; chain != "" {
			labels[key] = chain + "," + middleware + "@docker"
		} else {
			labels[key] = middleware + "@docker"
		}
	}
}

func normalizeApplicationDeliveryRoute(route architecturev2renderer.ApplicationDeliveryRouteDescriptor) architecturev2renderer.ApplicationDeliveryRouteDescriptor {
	if route.IngressAuth == "" {
		route.IngressAuth = "native"
	}
	return route
}

// sameApplicationDeliveryRoute compares two routes after normalization,
// including every additional address.
func sameApplicationDeliveryRoute(a, b architecturev2renderer.ApplicationDeliveryRouteDescriptor) bool {
	return reflect.DeepEqual(normalizeApplicationDeliveryRoute(a), normalizeApplicationDeliveryRoute(b))
}

func standaloneComposeSecretVariable(componentID, environmentName string) string {
	value := strings.ToUpper(componentID + "_" + environmentName)
	replacer := strings.NewReplacer("-", "_", ".", "_")
	return "STACKKIT_SECRET_" + replacer.Replace(value)
}
