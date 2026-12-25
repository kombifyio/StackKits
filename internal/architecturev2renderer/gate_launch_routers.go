package architecturev2renderer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
)

// The Gate's own paths on every gated host (homelab identity target §6.3).
// The launch exchange and the browser-native session endpoints
// (/.well-known/stackkit/) must reach the Access Gate on every host a browser
// session opens, whatever routes the host's workloads own: a host whose routes
// do not cover "/" would otherwise answer 404 at the router and a browser
// could neither launch nor refresh. One router per gated host and listener
// routes that prefix at the Gate listener (the stackkit-gate service); the
// LAN router carries the LAN gate, the remote router the remote entrypoint's.
const (
	gateLaunchRoutersMarker = "      # stackkit-gate-launch-routers\n"
	gateLaunchPathPrefix    = "/.well-known/stackkit/"
	gateLaunchPriority      = 2000
)

// passkeyOnlyLaunchMatcher admits the homelab-passkey launch exchange and
// browser-native session endpoints. It does not match the kombify-account
// launch path (D-2026-12-16-08).
const (
	passkeyOnlyLaunchPaths   = "Path(`/.well-known/stackkit/launch`) || PathPrefix(`/.well-known/stackkit/dbsc/`)"
	passkeyOnlyLaunchMatcher = "(" + passkeyOnlyLaunchPaths + ")"
)

var gateLaunchRouterLinePattern = regexp.MustCompile("^      - traefik\\.http\\.routers\\.stackkit-gate-[0-9a-f]{16}(-remote)?\\.(" +
	"rule=Host\\(`[a-z0-9.-]+`\\) && (?:" +
	"PathPrefix\\(`/\\.well-known/stackkit/`\\)|" +
	"\\(PathPrefix\\(`/\\.well-known/stackkit/`\\) \\|\\| Path\\(`/sw\\.js`\\)\\)|" +
	"\\(Path\\(`/\\.well-known/stackkit/launch`\\) \\|\\| PathPrefix\\(`/\\.well-known/stackkit/dbsc/`\\)" +
	"(?: \\|\\| Path\\(`/\\.well-known/stackkit/application-session`\\) \\|\\| Path\\(`/sw\\.js`\\))?\\)" +
	")|" +
	"priority=2000|entrypoints=(websecure|remote)|tls=true|tls\\.certresolver=(stackkits|\\$\\{STACKKIT_ROUTER_CERT_RESOLVER\\?\\})|" +
	"middlewares=stackkit-access-gate-lan@docker|service=stackkit-gate)$")

// PublicNameCovers reports whether a public-names certificate for *.<domain>
// and <domain> covers host: the domain itself or exactly one label under it.
func PublicNameCovers(domain, host string) bool {
	host, domain = strings.ToLower(host), strings.ToLower(domain)
	if domain == "" {
		return false
	}
	if host == domain {
		return true
	}
	label, ok := strings.CutSuffix(host, "."+domain)
	return ok && label != "" && !strings.Contains(label, ".")
}

// gateLaunchHosts includes the hosts a browser session of the Hub opens
// (Route.LaunchHostRoute). A Vault-only or sign-in host gets the passkey launch
// routers; it does not get the kombify-account launch path (gateLaunchRule).
func gateLaunchHosts(table accessgatetable.Table) []string {
	hosts := []string{}
	seen := map[string]bool{}
	for _, route := range table.Routes {
		if route.LaunchHostRoute() && !seen[route.Host] {
			seen[route.Host] = true
			hosts = append(hosts, route.Host)
		}
	}
	sort.Strings(hosts)
	return hosts
}

// hostAdmitsKombifyLaunch reports a host with an AuthenticationHuman user
// route. Personal Vault, administration, secrets and recovery never qualify.
func hostAdmitsKombifyLaunch(table accessgatetable.Table, host string) bool {
	for _, route := range table.Routes {
		if route.Host == host && route.KombifySessionAllowed(route.Path) {
			return true
		}
	}
	return false
}

// hostHasGatedPage reports a host with a route of its own a browser session
// opens, as opposed to a sign-in host with administration pages below it.
func hostHasGatedPage(table accessgatetable.Table, host string) bool {
	return slices.ContainsFunc(table.Routes, func(route accessgatetable.Route) bool {
		return route.Host == host && route.BrowserSessionAllowed(route.Path)
	})
}

// gateLaunchRule is the Traefik matcher for one gated host. User-route hosts
// keep the whole Gate well-known prefix, and the Gate still refuses a
// kombify launch whose target is Vault or privileged. A host with no such
// user route publishes only the homelab-passkey launch and DBSC paths. A host
// whose page takes its application session from the Gate also gets its service
// worker there. A joined Cloud core publishes the whole prefix on every host.
func gateLaunchRule(table accessgatetable.Table, host string, joined bool) string {
	if slices.ContainsFunc(table.Routes, func(route accessgatetable.Route) bool { return route.Host == host && route.ApplicationPageSignIn() }) {
		launch := "PathPrefix(`" + gateLaunchPathPrefix + "`)"
		if !joined && !hostAdmitsKombifyLaunch(table, host) {
			launch = passkeyOnlyLaunchPaths + " || Path(`" + accessgatetable.ApplicationSessionPath + "`)"
		}
		return fmt.Sprintf("Host(`%s`) && (%s || Path(`%s`))", host, launch, accessgatetable.ApplicationServiceWorkerPath)
	}
	if joined || hostAdmitsKombifyLaunch(table, host) {
		return fmt.Sprintf("Host(`%s`) && PathPrefix(`%s`)", host, gateLaunchPathPrefix)
	}
	return fmt.Sprintf("Host(`%s`) && %s", host, passkeyOnlyLaunchMatcher)
}

// renderGateLaunchRouters inserts the per-host Gate routers directly after
// their governed marker. A template without the marker is left as it is; the
// standalone Cloud core has its own insertion point.
func renderGateLaunchRouters(unit RenderUnit, compose []byte) ([]byte, error) {
	if unit.ModuleID() == cloudStandaloneCoreModuleID {
		table, err := accessGateRoutes(unit)
		if err != nil {
			return nil, err
		}
		return renderCloudGateLaunchRouters(table, compose)
	}
	marker := []byte(gateLaunchRoutersMarker)
	switch bytes.Count(compose, marker) {
	case 0:
		return compose, nil
	case 1:
	default:
		return nil, fail(ErrOutputChanged, "renderer.gate-launch-routers", "Compose template has more than one Gate launch router insertion point")
	}
	table, err := accessGateRoutes(unit)
	if err != nil {
		return nil, err
	}
	domain, _ := unit.NetworkDomainBase()
	lines, err := basementGateLaunchLines(table, domain)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return compose, nil
	}
	return bytes.Replace(compose, marker, append(append([]byte(nil), marker...), []byte(strings.Join(lines, "\n")+"\n")...), 1), nil
}

// basementGateLaunchLines is the per-host Gate router tuple for the Basement
// core. A personal Vault host keeps the homelab-passkey launch and DBSC
// paths and does not publish the kombify-account launch path. A sign-in host
// gets the same two for its administration pages, on the remote listener only:
// at home no Gate stands before Pocket ID.
func basementGateLaunchLines(table accessgatetable.Table, domain string) ([]string, error) {
	var lines []string
	for _, host := range gateLaunchHosts(table) {
		if !basementDomainPattern.MatchString(host) || host != strings.ToLower(host) {
			return nil, fail(ErrInvalidPlan, "renderer.gate-launch-routers", "gated host %q is not a plain lowercase host name", host)
		}
		sum := sha256.Sum256([]byte(host))
		id := "stackkit-gate-" + hex.EncodeToString(sum[:])[:16]
		rule := gateLaunchRule(table, host, false)
		// A host the public-names certificate covers names the core resolver
		// (none while that certificate serves); any other host keeps step-ca.
		resolver := "stackkits"
		if PublicNameCovers(domain, host) {
			resolver = basementCoreRouteCertResolver
		}
		if table.LANListener && hostHasGatedPage(table, host) {
			lines = append(lines,
				fmt.Sprintf("      - traefik.http.routers.%s.rule=%s", id, rule),
				fmt.Sprintf("      - traefik.http.routers.%s.priority=%d", id, gateLaunchPriority),
				fmt.Sprintf("      - traefik.http.routers.%s.entrypoints=websecure", id),
				fmt.Sprintf("      - traefik.http.routers.%s.tls=true", id),
				fmt.Sprintf("      - traefik.http.routers.%s.tls.certresolver=%s", id, resolver),
				fmt.Sprintf("      - traefik.http.routers.%s.middlewares=stackkit-access-gate-lan@docker", id),
				fmt.Sprintf("      - traefik.http.routers.%s.service=stackkit-gate", id),
			)
		}
		lines = append(lines,
			fmt.Sprintf("      - traefik.http.routers.%s-remote.rule=%s", id, rule),
			fmt.Sprintf("      - traefik.http.routers.%s-remote.priority=%d", id, gateLaunchPriority),
			fmt.Sprintf("      - traefik.http.routers.%s-remote.entrypoints=remote", id),
			fmt.Sprintf("      - traefik.http.routers.%s-remote.service=stackkit-gate", id),
		)
	}
	return lines, nil
}

// cloudGateLaunchAnchorPattern is the governed label line the standalone Cloud
// core's launch routers follow, with the indentation of its encoded template.
var cloudGateLaunchAnchorPattern = regexp.MustCompile("(?m)^([ ]+)- " + regexp.QuoteMeta(cloudGateLaunchAnchor) + "\n")

// cloudCoreCertResolverLabel is present exactly while the core routers order
// their certificates themselves; the origin certificate variant has none.
var cloudCoreCertResolverLabel = regexp.MustCompile(`(?m)^[ ]+- traefik[.]http[.]routers[.]stackkit-hub[.]tls[.]certresolver=stackkits\n`)

// renderCloudGateLaunchRouters inserts the standalone Cloud core's per-host
// Gate routers: one public listener, behind the remote gate, with the
// certificate source of the core's own routers.
func renderCloudGateLaunchRouters(table accessgatetable.Table, compose []byte) ([]byte, error) {
	anchors := cloudGateLaunchAnchorPattern.FindAllSubmatchIndex(compose, -1)
	if len(anchors) != 1 {
		return nil, fail(ErrOutputChanged, "renderer.gate-launch-routers", "Cloud core template lacks its single Gate launch router insertion point")
	}
	match := anchors[0]
	indent := string(compose[match[2]:match[3]])
	resolver := cloudCoreCertResolverLabel.Match(compose)
	originCert := bytes.Contains(compose, []byte(":/origin-tls:ro"))
	var lines strings.Builder
	for _, host := range gateLaunchHosts(table) {
		if !basementDomainPattern.MatchString(host) || host != strings.ToLower(host) {
			return nil, fail(ErrInvalidPlan, "renderer.gate-launch-routers", "gated host %q is not a plain lowercase host name", host)
		}
		sum := sha256.Sum256([]byte(host))
		id := "stackkit-gate-" + hex.EncodeToString(sum[:])[:16]
		labels := []string{
			"rule=" + gateLaunchRule(table, host, false),
			fmt.Sprintf("priority=%d", gateLaunchPriority), "entrypoints=websecure", "tls=true",
		}
		if resolver || (originCert && !managedOriginCertificateDomain(host)) {
			labels = append(labels, "tls.certresolver=stackkits")
		}
		for _, label := range append(labels, "middlewares=stackkit-access-gate-remote@docker", "service=stackkit-gate") {
			fmt.Fprintf(&lines, "%s- traefik.http.routers.%s.%s\n", indent, id, label)
		}
	}
	out := append([]byte(nil), compose[:match[1]]...)
	return append(append(out, lines.String()...), compose[match[1]:]...), nil
}

// stripCloudGateLaunchRouters removes the launch routers for the closed
// artifact comparison. It admits exactly the routers the artifact's own route
// table yields; the plan digest binds that table.
func stripCloudGateLaunchRouters(content []byte) ([]byte, bool) {
	stripped := cloudGateLaunchRouterLines.ReplaceAll(content, nil)
	table, _, found, ok := accessGateRoutesFromArtifact(content)
	if !ok {
		return nil, false
	}
	if !found {
		return content, bytes.Equal(stripped, content)
	}
	expected, err := renderCloudGateLaunchRouters(table, stripped)
	return stripped, err == nil && bytes.Equal(expected, content)
}

var cloudGateLaunchRouterLines = regexp.MustCompile(`(?m)^[ ]+- traefik[.]http[.]routers[.]stackkit-gate-.*\n`)

// renderJoinedGateLaunchRouters inserts the joined Cloud core's per-host Gate
// routers after the governed marker, which the joined template always has.
// Traefik reads the container exactly when the table has a route: the remote
// gate middleware is declared on it, so every Cloud application router
// depends on it. A joined table admits only browser-session user routes
// (joinedCloudRoutesRefusal), so every routed host has a launch router.
func renderJoinedGateLaunchRouters(table accessgatetable.Table, compose []byte) ([]byte, error) {
	marker := []byte(gateLaunchRoutersMarker)
	if bytes.Count(compose, marker) != 1 {
		return nil, fail(ErrOutputChanged, "renderer.gate-launch-routers", "joined Cloud core template lacks its single Gate launch router insertion point")
	}
	if len(table.Routes) == 0 {
		return compose, nil
	}
	hosts := gateLaunchHosts(table)
	if len(hosts) == 0 {
		return nil, fail(ErrInvalidPlan, "renderer.gate-launch-routers", "joined Cloud core routes open no browser session host")
	}
	var lines []string
	for _, host := range hosts {
		if !basementDomainPattern.MatchString(host) || host != strings.ToLower(host) {
			return nil, fail(ErrInvalidPlan, "renderer.gate-launch-routers", "gated host %q is not a plain lowercase host name", host)
		}
		sum := sha256.Sum256([]byte(host))
		id := "stackkit-gate-" + hex.EncodeToString(sum[:])[:16]
		lines = append(lines,
			fmt.Sprintf("      - traefik.http.routers.%s.rule=%s", id, gateLaunchRule(table, host, true)),
			fmt.Sprintf("      - traefik.http.routers.%s.priority=%d", id, gateLaunchPriority),
			fmt.Sprintf("      - traefik.http.routers.%s.entrypoints=websecure", id),
			fmt.Sprintf("      - traefik.http.routers.%s.tls=true", id),
			fmt.Sprintf("      - traefik.http.routers.%s.tls.certresolver=stackkits", id),
			fmt.Sprintf("      - traefik.http.routers.%s.middlewares=stackkit-access-gate-remote@docker", id),
			fmt.Sprintf("      - traefik.http.routers.%s.service=stackkit-gate", id),
		)
	}
	if bytes.Count(compose, []byte(cloudJoinedStackKitServerTraefikDisabled)) != 1 {
		return nil, fail(ErrOutputChanged, "renderer.gate-launch-routers", "joined Cloud core template lacks its single disabled Traefik label")
	}
	compose = bytes.Replace(compose, []byte(cloudJoinedStackKitServerTraefikDisabled), []byte(cloudJoinedStackKitServerTraefikEnabled), 1)
	return bytes.Replace(compose, marker, append(append([]byte(nil), marker...), []byte(strings.Join(lines, "\n")+"\n")...), 1), nil
}

// stripGateLaunchRouters removes the per-host routers for the closed artifact
// comparison; any other line under the stackkit-gate- prefix fails it.
func stripGateLaunchRouters(content []byte) ([]byte, bool) {
	return stripGateLaunchRouterLines(content, gateLaunchRouterLinePattern)
}

func stripGateLaunchRouterLines(content []byte, pattern *regexp.Regexp) ([]byte, bool) {
	lines := bytes.Split(content, []byte("\n"))
	out := make([][]byte, 0, len(lines))
	for _, line := range lines {
		if bytes.HasPrefix(line, []byte("      - traefik.http.routers.stackkit-gate-")) {
			if !pattern.Match(line) {
				return nil, false
			}
			continue
		}
		out = append(out, line)
	}
	return bytes.Join(out, []byte("\n")), true
}
