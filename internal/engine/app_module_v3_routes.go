package engine

import (
	"fmt"
	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/enteorigins"
	"github.com/kombifyio/stackkits/internal/originca"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// AppModuleRouteValue derives a route-bound variable value. A source is
// "https-root-url" (origin, path and a trailing slash), "https-base-url" (the
// same without that slash), "https-base-url-list" (the base URL as a JSON
// list), "https-origin" and "https-authority" (host and
// non-default port), "https-trusted-origins" (the base URL, then the origin of
// every additional address, comma-separated), "https-trusted-authorities" (the
// authority of every address, then the internal companion hosts,
// space-separated), "route-host", or "https-companion-origin/<subdomain>" and
// "companion-host/<subdomain>" of a declared companion subdomain.
func AppModuleRouteValue(source string, route AppModuleRoute, companionHosts ...string) (string, error) {
	kind, subdomain, _ := strings.Cut(source, "/")
	switch kind {
	case "https-base-url-list":
		value, err := AppModuleRouteValue("https-base-url", route)
		if err != nil {
			return "", err
		}
		return `["` + value + `"]`, nil
	case "https-trusted-origins", "https-trusted-authorities":
		primary := "https-base-url"
		if kind == "https-trusted-authorities" {
			primary = "https-authority"
		}
		value, err := AppModuleRouteValue(primary, route)
		if err != nil {
			return "", err
		}
		values := []string{value}
		for _, host := range route.AdditionalHosts {
			address := route
			address.Host, address.Path = host, ""
			if value, err = AppModuleRouteValue(primary, address); err != nil {
				return "", err
			}
			values = append(values, value)
		}
		if kind == "https-trusted-authorities" {
			return strings.Join(append(values, companionHosts...), " "), nil
		}
		return strings.Join(values, ","), nil
	case "https-companion-origin", "companion-host":
		origins, err := enteorigins.DeriveHosts(route.Host)
		if err != nil {
			return "", err
		}
		for _, sibling := range origins.Siblings() {
			if sibling.Suffix != subdomain {
				continue
			}
			if kind == "companion-host" {
				return sibling.Host, nil
			}
			return "https://" + sibling.Host, nil
		}
		return "", fmt.Errorf("companion subdomain %q is not governed", subdomain)
	case "https-root-url", "https-base-url", "https-origin", "https-authority":
		if route.Host == "" || route.Protocol != "https" || !route.TLSRequired {
			return "", fmt.Errorf("%s requires a declared HTTPS route", source)
		}
		host := route.Host
		if route.Port != 0 && route.Port != 443 {
			host = net.JoinHostPort(host, strconv.Itoa(route.Port))
		}
		if source == "https-authority" {
			return host, nil
		}
		u := url.URL{Scheme: "https", Host: host}
		if source == "https-root-url" {
			u.Path = strings.TrimRight(route.Path, "/") + "/"
		}
		if source == "https-base-url" {
			u.Path = strings.TrimRight(route.Path, "/")
		}
		return u.String(), nil
	case "route-host":
		if route.Host == "" {
			return "", fmt.Errorf("route has no host")
		}
		return route.Host, nil
	default:
		return "", fmt.Errorf("route value source %q is not governed", source)
	}
}

func appModuleKombifySessionEligible(moduleRef string) bool {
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

// appModuleRouteLabels renders the Traefik and StackKits route labels of the
// entry component. It covers the generic application route; the own
// application and multi-host companion routes stay with the standalone
// Compose owner until they migrate.
func appModuleHostRule(hosts []string, path string) string {
	if len(hosts) == 0 {
		return "PathPrefix(`" + path + "`)"
	}
	rule := "Host(`" + hosts[0] + "`)"
	if len(hosts) > 1 {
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

func appModuleRouteLabels(module AppModuleV3, route AppModuleRoute, routingNetwork string, originServed bool) (map[string]string, error) {
	endpoint := module.Route
	router := "stackkit-" + endpoint.ServiceRef
	var primaryHosts, acmeAdditionalHosts []string
	if route.Host != "" {
		primaryHosts = append(primaryHosts, route.Host)
		splitACME := !HomeCore(route.CoreModuleRef) && route.TLSRequired && route.TLSIssuerRef != "" &&
			originServed && originca.ManagedHost(route.Host)
		for _, host := range route.AdditionalHosts {
			if splitACME && !originca.ManagedHost(host) {
				acmeAdditionalHosts = append(acmeAdditionalHosts, host)
				continue
			}
			primaryHosts = append(primaryHosts, host)
		}
	}
	rule := appModuleHostRule(primaryHosts, route.Path)
	entrypoint := "web"
	if route.TLSRequired {
		entrypoint = "websecure"
	}
	labels := map[string]string{
		"traefik.enable":                                                  "true",
		"traefik.docker.network":                                          routingNetwork,
		"traefik.http.routers." + router + ".entrypoints":                 entrypoint,
		"traefik.http.routers." + router + ".rule":                        rule,
		"traefik.http.services." + router + ".loadbalancer.server.port":   strconv.Itoa(endpoint.TargetPort),
		"traefik.http.services." + router + ".loadbalancer.server.scheme": endpoint.UpstreamProtocol,
		"io.stackkit.route.id":                                            route.ID,
		"io.stackkit.route.core-module-ref":                               route.CoreModuleRef,
		"io.stackkit.route.exposure":                                      route.Exposure,
		"io.stackkit.route.protocol":                                      route.Protocol,
		"io.stackkit.route.upstream-protocol":                             endpoint.UpstreamProtocol,
		"io.stackkit.route.health-gate-ref":                               route.HealthGateRef,
		"io.stackkit.route.backend-pool-ref":                              route.BackendPoolRef,
		"io.stackkit.route.path":                                          route.Path,
		"io.stackkit.route.port":                                          strconv.Itoa(route.Port),
		"io.stackkit.route.target-port":                                   strconv.Itoa(endpoint.TargetPort),
		"io.stackkit.route.tls.required":                                  strconv.FormatBool(route.TLSRequired),
		"io.stackkit.route.tls.mode":                                      route.TLSMode,
		"io.stackkit.route.tls.min-version":                               route.TLSMinVersion,
		"io.stackkit.route.tls.profile-ref":                               route.TLSProfileRef,
		"io.stackkit.route.tls.issuer-ref":                                route.TLSIssuerRef,
		"io.stackkit.route.tls.owner-capability-ref":                      route.TLSOwnerCapabilityRef,
	}
	if route.TLSRequired {
		labels["traefik.http.routers."+router+".tls"] = "true"
		if route.TLSIssuerRef != "" && !originServed {
			labels["traefik.http.routers."+router+".tls.certresolver"] = "stackkits"
		}
	}
	if !HomeCore(route.CoreModuleRef) {
		labels["traefik.http.routers."+router+".middlewares"] = "stackkit-access-gate-remote@docker"
		if len(acmeAdditionalHosts) != 0 {
			acmeRouter := router + "-acme"
			labels["traefik.http.routers."+acmeRouter+".entrypoints"] = entrypoint
			labels["traefik.http.routers."+acmeRouter+".rule"] = appModuleHostRule(acmeAdditionalHosts, route.Path)
			labels["traefik.http.routers."+acmeRouter+".tls"] = "true"
			labels["traefik.http.routers."+acmeRouter+".tls.certresolver"] = "stackkits"
			labels["traefik.http.routers."+acmeRouter+".middlewares"] = "stackkit-access-gate-remote@docker"
			labels["traefik.http.routers."+acmeRouter+".service"] = router
		}
	} else {
		if endpoint.IngressAuth == "forward-auth" && route.LANGateSession {
			labels["traefik.http.routers."+router+".middlewares"] = "stackkit-access-gate-lan@docker"
		} else if endpoint.IngressAuth == "forward-auth" {
			forwardAuth := "stackkit-forward-auth@docker"
			if route.LANForwardAuthMiddleware != "" {
				forwardAuth = route.LANForwardAuthMiddleware
			}
			labels["traefik.http.routers."+router+".middlewares"] = "stackkit-access-gate-lan@docker," + forwardAuth
			// The gate behind this router admits user routes only, so the
			// router renders for every privilege, as production does.
			if route.Host != "" && appModuleKombifySessionEligible(module.ModuleRef) {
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
			if route.Host != "" && module.ModuleRef == "stackkits-vaultwarden-runtime" {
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
			// CI token exchange, token-authenticated API and Git smart HTTP
			// reach the forge through the LAN Access Gate without the
			// interactive sign-in.
			if route.Host != "" && (module.ModuleRef == "stackkits-gitea-runtime" || module.ModuleRef == "stackkits-forgejo-runtime") {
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
			// Signed forge webhooks reach the CI server the same way.
			if route.Host != "" && module.ModuleRef == "stackkits-woodpecker-runtime" {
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
		if route.Host != "" && (route.Exposure == "remote-private" || route.Exposure == "public") {
			remote := router + "-remote"
			labels[appModuleRemoteListener] = "true"
			labels["traefik.http.routers."+remote+".entrypoints"] = "remote"
			labels["traefik.http.routers."+remote+".rule"] = rule
			labels["traefik.http.routers."+remote+".service"] = router
		}
	}
	accessgatetable.AddAppAddressRouters(labels, module.ModuleRef, router)
	accessgatetable.AddAppHostRouters(labels, module.ModuleRef, router, primaryHosts)
	if module.ModuleRef == EntePhotosModuleRef {
		origins, err := enteorigins.ValidateRoute(enteorigins.RouteInput{
			Host:        route.Host,
			Path:        route.Path,
			Port:        route.Port,
			Protocol:    route.Protocol,
			Exposure:    route.Exposure,
			IngressAuth: endpoint.IngressAuth,
			TLSRequired: route.TLSRequired,
			TLSMode:     route.TLSMode,
		})
		if err != nil {
			return nil, fmt.Errorf("Ente Photos route labels: %w", err)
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
			if !HomeCore(route.CoreModuleRef) {
				labels["traefik.http.routers."+subRouter+".middlewares"] = "stackkit-access-gate-remote@docker"
			} else if route.Exposure == "remote-private" {
				subRemote := subRouter + "-remote"
				labels["traefik.http.routers."+subRemote+".entrypoints"] = "remote"
				labels["traefik.http.routers."+subRemote+".rule"] = subRule
				labels["traefik.http.routers."+subRemote+".service"] = router
			}
		}
	} else if len(endpoint.CompanionSubdomains) > 0 && route.Host != "" {
		prefix, rest, hasDot := strings.Cut(route.Host, ".")
		if hasDot && prefix != "" && rest != "" {
			for _, suffix := range endpoint.CompanionSubdomains {
				subHost := prefix + "-" + suffix + "." + rest
				subRouter := router + "-" + suffix
				subRule := "Host(`" + subHost + "`)"
				labels["traefik.http.routers."+subRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+subRouter+".rule"] = subRule
				labels["traefik.http.routers."+subRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+subRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+subRouter+".tls.certresolver"] = "stackkits"
					}
				}
				if !HomeCore(route.CoreModuleRef) {
					labels["traefik.http.routers."+subRouter+".middlewares"] = "stackkit-access-gate-remote@docker"
				} else if route.Exposure == "remote-private" || route.Exposure == "public" {
					subRemote := subRouter + "-remote"
					labels["traefik.http.routers."+subRemote+".entrypoints"] = "remote"
					labels["traefik.http.routers."+subRemote+".rule"] = subRule
					labels["traefik.http.routers."+subRemote+".service"] = router
				}
			}
		}
	}
	accessgatetable.AddFirstPageRouters(labels, module.ModuleRef)
	if accessgatetable.ApplicationToolPage(module.ModuleRef) {
		appModuleResponseHeaderLabels(labels, router, "tool-frame", map[string]string{
			"X-Frame-Options": accessgatetable.ApplicationToolFrameOptions,
		})
	} else if route.Embed {
		appModuleResponseHeaderLabels(labels, router, "embed", map[string]string{
			"Content-Security-Policy": ApplicationEmbedFrameAncestors, "X-Frame-Options": "",
		})
	}
	return labels, nil
}

// appModuleResponseHeaderLabels sets response headers on every router of the
// route: the kombify.io frame policy of an embeddable application, or the frame
// refusal of an administrator tool. The headers middleware runs after the
// Access Gate and TinyAuth.
func appModuleResponseHeaderLabels(labels map[string]string, router, name string, headers map[string]string) {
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
