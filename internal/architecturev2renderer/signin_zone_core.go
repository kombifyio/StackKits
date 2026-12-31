package architecturev2renderer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/foundation"
	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"gopkg.in/yaml.v3"
)

// Owned-zone TinyAuth instances and the key-bound sign-in host in the Basement
// core (platform-ko3uj5 slice 4, D-2026-12-16-09).
//
// Every owned zone PlanSignInZones admits gets one more LAN-only TinyAuth
// service in the core Compose project: its own container and data volume, its
// own auth.<zone> router on the LAN listener (never the remote listener), its
// own forward-auth middleware and its own Pocket ID OIDC client against the
// homelab's single sign-in issuer. The client secret lives in
// tinyauth-zones/<hash>.env, which the runtime writes when it
// registers the client. The renderer inserts the services between exact
// markers so the CUE-owned template stays byte-comparable after stripping.
//
// When the plan carries identity.signIn every Pocket ID router also answers
// the sign-in host (h<hash>.kombifyid.com or id.<own domain>): on the LAN
// listener, so the Owner CA (step-ca ACME) issues its certificate and passkey
// sign-in works offline, and on the remote listener, where kombify Me's tunnel
// delivers that host once the homelab claimed it (mereach.ClaimSignInName).
// The Access Gate's table carries the same host (accessGateRoutes).
const (
	tinyAuthZonesBeginMarker = "  # stackkit-tinyauth-zones-begin\n"
	tinyAuthZonesEndMarker   = "  # stackkit-tinyauth-zones-end\n"
	tinyAuthZoneVolumesBegin = "  # stackkit-tinyauth-zone-volumes-begin\n"
	tinyAuthZoneVolumesEnd   = "  # stackkit-tinyauth-zone-volumes-end\n"
	basementCoreNetworksLine = "networks:\n  basement-core:\n"
	basementCoreVolumesLine  = "volumes:\n  pocketid-data: {}\n"

	pocketIDLANRuleTemplate = "traefik.http.routers.pocketid.rule=Host(`id.%s`)"
	// The requests of the same host the passkey guard answers (pocketIDProofRule).
	pocketIDLANProofRuleTemplate = "traefik.http.routers.pocketid-proof.rule=(Host(`id.%s`)"
	// The same two routers on the remote listener.
	pocketIDRemoteRuleTemplate      = "traefik.http.routers.pocketid-remote.rule=Host(`id.%s`)"
	pocketIDRemoteProofRuleTemplate = "traefik.http.routers.pocketid-proof-remote.rule=(Host(`id.%s`)"
	// TinyAuthZoneSecretsDir is the custody directory (under the identity
	// custody root) holding one Pocket ID client environment per zone.
	TinyAuthZoneSecretsDir = "tinyauth-zones"
)

var (
	tinyAuthZoneServicePattern = regexp.MustCompile(`^` + regexp.QuoteMeta(tinyAuthZoneInstancePrefix) + `[0-9a-f]{16}$`)
	tinyAuthImagePattern       = regexp.MustCompile(`(?m)^    image: (ghcr\.io/tinyauthapp/tinyauth:[^\s@]+@sha256:[0-9a-f]{64})\n`)
)

// TinyAuthZoneClientSecretFile is the custody-relative environment file of a
// zone instance's Pocket ID client.
func TinyAuthZoneClientSecretFile(zone TinyAuthZone) string {
	return TinyAuthZoneSecretsDir + "/" + strings.TrimPrefix(zone.Service, tinyAuthZoneInstancePrefix) + ".env"
}

// renderTinyAuthZones inserts the owned-zone TinyAuth services and volumes and
// the sign-in host of the Pocket ID LAN routers. A core template without the
// insertion points (the Cloud graph) refuses owned zones fail-closed.
func renderTinyAuthZones(unit RenderUnit, compose []byte, plan SignInZonePlan) ([]byte, error) {
	compose, err := renderPocketIDSignInHost(unit, compose)
	if err != nil {
		return nil, err
	}
	if len(plan.Zones) == 0 {
		return compose, nil
	}
	if bytes.Count(compose, []byte("\n"+basementCoreNetworksLine)) != 1 || bytes.Count(compose, []byte("\n"+basementCoreVolumesLine)) != 1 {
		return nil, fail(ErrInvalidPlan, "resolvedPlan.network.configuration.domain.ownedZones", "this core serves no owned-zone TinyAuth; owned zones need the Basement core")
	}
	images := tinyAuthImagePattern.FindAllSubmatch(compose, -1)
	if len(images) != 1 {
		return nil, fail(ErrOutputChanged, "renderer.tinyauth-zones", "Compose template lacks the exact TinyAuth image")
	}
	services, volumes, err := renderTinyAuthZoneBlocks(plan, string(images[0][1]))
	if err != nil {
		return nil, err
	}
	compose = bytes.Replace(compose, []byte("\n"+basementCoreNetworksLine), []byte("\n"+tinyAuthZonesBeginMarker+services+tinyAuthZonesEndMarker+basementCoreNetworksLine), 1)
	compose = bytes.Replace(compose, []byte("\n"+basementCoreVolumesLine), []byte("\n"+basementCoreVolumesLine+tinyAuthZoneVolumesBegin+volumes+tinyAuthZoneVolumesEnd), 1)
	return compose, nil
}

// renderTinyAuthZoneBlocks renders the services and volumes (without markers)
// of every secondary zone of plan, in plan order.
func renderTinyAuthZoneBlocks(plan SignInZonePlan, image string) (string, string, error) {
	var services, volumes strings.Builder
	for _, zone := range plan.Zones {
		if zone.Primary {
			continue
		}
		block, err := tinyAuthZoneService(zone, image)
		if err != nil {
			return "", "", err
		}
		services.WriteString(block)
		fmt.Fprintf(&volumes, "  %s-data: {}\n", zone.Service)
	}
	return services.String(), volumes.String(), nil
}

func tinyAuthZoneService(zone TinyAuthZone, image string) (string, error) {
	if zone.Primary || !tinyAuthZoneServicePattern.MatchString(zone.Service) || zone.ClientID != zone.Service ||
		!basementDomainPattern.MatchString(zone.AuthHost) || zone.AuthHost != "auth."+zone.Zone ||
		zone.Middleware != tinyAuthZoneMiddlewarePrefix+strings.TrimPrefix(zone.Service, tinyAuthZoneInstancePrefix)+"@docker" ||
		zone.Service != tinyAuthZoneInstancePrefix+TinyAuthZoneHash(zone.Zone) ||
		zone.CallbackURL != "https://"+zone.AuthHost+tinyAuthOAuthCallbackPath ||
		!strings.HasPrefix(zone.IssuerURL, "https://") || !basementDomainPattern.MatchString(strings.TrimPrefix(zone.IssuerURL, "https://")) {
		return "", fail(ErrInvalidPlan, "renderer.tinyauth-zones", "owned zone %q has no exact TinyAuth identity", zone.Zone)
	}
	middleware := strings.TrimSuffix(zone.Middleware, "@docker")
	var acl []string
	for _, host := range sortedKeys(zone.ACLs) {
		groups := zone.ACLs[host]
		if !basementDomainPattern.MatchString(host) || !tinyAuthRouteACLGroupsPattern.MatchString(groups) {
			return "", fail(ErrInvalidPlan, "renderer.tinyauth-zones", "owned zone %q has an unenforceable ACL", zone.Zone)
		}
		sum := sha256.Sum256([]byte(host))
		key := "TINYAUTH_APPS_ROUTE" + strings.ToUpper(hex.EncodeToString(sum[:]))
		acl = append(acl,
			fmt.Sprintf("      %s_CONFIG_DOMAIN: %q\n", key, host),
			fmt.Sprintf("      %s_OAUTH_WHITELIST: %q\n", key, "/.*/"),
			fmt.Sprintf("      %s_OAUTH_GROUPS: %q\n", key, groups))
	}
	name := zone.Service
	return "  " + name + `:
    image: ` + image + `
    restart: unless-stopped
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    oom_score_adj: -500
    mem_limit: 256m
    # Owned zone ` + zone.Zone + `: its own TinyAuth cookie parent and Pocket ID
    # client against the single sign-in issuer. Its only env_file is its own
    # required custody file (client secret and session expiry); it never
    # reads the primary TinyAuth environment.
    env_file:
      - path: "${STACKKIT_CUSTODY_DIR:?}/` + TinyAuthZoneClientSecretFile(zone) + `"
    environment:
      SSL_CERT_FILE: /step-ca/root.crt
      TINYAUTH_APPURL: "https://` + zone.AuthHost + `"
      TINYAUTH_AUTH_ACLS_POLICY: deny
      TINYAUTH_AUTH_SESSIONMAXLIFETIME: "3600"
      TINYAUTH_AUTH_SECURECOOKIE: "true"
      TINYAUTH_DATABASE_PATH: /data/tinyauth.db
      TINYAUTH_LABELPROVIDER: none
      TINYAUTH_ANALYTICS_ENABLED: "false"
      TINYAUTH_OAUTH_AUTOREDIRECT: pocketid
      TINYAUTH_OAUTH_PROVIDERS_POCKETID_NAME: Pocket ID
      TINYAUTH_OAUTH_PROVIDERS_POCKETID_WHITELIST: "/.*/"
      TINYAUTH_OAUTH_PROVIDERS_POCKETID_CLIENTID: "` + zone.ClientID + `"
      TINYAUTH_OAUTH_PROVIDERS_POCKETID_REDIRECTURL: "` + zone.CallbackURL + `"
      TINYAUTH_OAUTH_PROVIDERS_POCKETID_AUTHURL: "` + zone.IssuerURL + `/authorize"
      TINYAUTH_OAUTH_PROVIDERS_POCKETID_TOKENURL: http://pocketid:1411/api/oidc/token
      TINYAUTH_OAUTH_PROVIDERS_POCKETID_USERINFOURL: http://pocketid:1411/api/oidc/userinfo
      TINYAUTH_OAUTH_PROVIDERS_POCKETID_SCOPES: openid email profile groups
      TINYAUTH_OAUTH_PROVIDERS_POCKETID_INSECURE: "false"
` + strings.Join(acl, "") + `    volumes:
      - ` + name + `-data:/data
      - ${STACKKIT_CUSTODY_DIR:?}/basement-runtime/step-ca/certs/root_ca.crt:/step-ca/root.crt:ro
    healthcheck:
      test: ["CMD", "tinyauth", "healthcheck"]
      interval: 10s
      timeout: 5s
      retries: 12
      start_period: 10s
    labels:
      - traefik.enable=true
      - traefik.http.routers.` + name + `.rule=Host(` + "`" + zone.AuthHost + "`" + `)
      - traefik.http.routers.` + name + `.entrypoints=websecure
      - traefik.http.routers.` + name + `.tls=true
      - traefik.http.routers.` + name + `.tls.certresolver=` + basementCoreRouteCertResolver + `
      - traefik.http.routers.` + name + `.service=` + name + `
      - traefik.http.services.` + name + `.loadbalancer.server.port=3000
      - traefik.http.middlewares.` + middleware + `.forwardauth.address=http://stackkit-server:8083/v1/gate/home/` + name + `
      - traefik.http.middlewares.` + middleware + `.forwardauth.trustForwardHeader=false
      - traefik.http.middlewares.` + middleware + `.forwardauth.authResponseHeaders=remote-user,remote-sub,remote-name,remote-email,remote-groups
    networks: [basement-core]
`, nil
}

// ownSignInHost is the compiled sign-in host when it is another name than the
// identity host id.<domain> the core template already routes; "" otherwise.
func ownSignInHost(unit RenderUnit) string {
	host, ok := unit.SignInHost()
	domain, _ := unit.NetworkDomainBase()
	if !ok || host == "id."+domain {
		return ""
	}
	return host
}

// pocketIDRuleTemplates are the Pocket ID router rules of a core: sign-in and
// passkey guard, and the same two on the remote listener where the core has
// one. The Cloud core has a single, public listener.
func pocketIDRuleTemplates(compose []byte) []string {
	templates := []string{pocketIDLANRuleTemplate, pocketIDLANProofRuleTemplate}
	if bytes.Contains(compose, []byte("traefik.http.routers.pocketid-remote.")) {
		templates = append(templates, pocketIDRemoteRuleTemplate, pocketIDRemoteProofRuleTemplate)
	}
	return templates
}

// renderPocketIDSignInHost adds the compiled sign-in host to every Pocket ID
// router of the core (pocketIDRuleTemplates). Without
// identity.signIn, or with the legacy id.<domain> host, the template is
// unchanged.
func renderPocketIDSignInHost(unit RenderUnit, compose []byte) ([]byte, error) {
	host := ownSignInHost(unit)
	if host == "" {
		return compose, nil
	}
	domain, _ := unit.NetworkDomainBase()
	if foundation.IsManagedSignInName(host) && !foundation.IsKeyBoundSignInSite(host) {
		return nil, fail(ErrInvalidPlan, "resolvedPlan.identity.signIn.host", "%q is not the key-bound sign-in site", host)
	}
	rule := []byte(fmt.Sprintf(pocketIDLANRuleTemplate, domain))
	if bytes.Count(compose, rule) != 1 {
		// A core without the Pocket ID LAN router (Cloud) has no sign-in host
		// of its own to serve.
		return compose, nil
	}
	for _, template := range pocketIDRuleTemplates(compose) {
		rule := []byte(fmt.Sprintf(template, domain))
		if bytes.Count(compose, rule) != 1 {
			return nil, fail(ErrOutputChanged, "renderer.pocketid-sign-in-host", "Compose template lacks the exact Pocket ID router %q", template)
		}
		compose = bytes.Replace(compose, rule, append(append([]byte(nil), rule...), []byte(" || Host(`"+host+"`)")...), 1)
	}
	// The passkeys of this homelab work on the sign-in host alone, so the
	// overview's link to its people leads there.
	return bytes.Replace(compose, []byte(peoplePageURL("id."+domain)), []byte(peoplePageURL(host)), 1), nil
}

// peoplePageURL is the overview's link to the identity provider's people.
func peoplePageURL(host string) string { return "https://" + host + accessgatetable.PeoplePagePath }

var pocketIDLANRulePattern = regexp.MustCompile("traefik\\.http\\.routers\\.pocketid\\.rule=Host\\(`id\\.([a-z0-9.-]+)`\\)")

// pocketIDSignInHostPattern matches the added host once in each rule of
// pocketIDRuleTemplates, in the order of the template.
var pocketIDSignInHostPattern = regexp.MustCompile("(traefik\\.http\\.routers\\.(pocketid(?:-remote)?\\.rule=|pocketid-proof(?:-remote)?\\.rule=\\()Host\\(`id\\.[a-z0-9.-]+`\\)) \\|\\| Host\\(`([a-z0-9.-]+)`\\)")

// stripTinyAuthZones removes exactly what renderTinyAuthZones inserted, after
// checking each inserted service is a well-formed zone TinyAuth instance.
func stripTinyAuthZones(content []byte) ([]byte, bool) {
	signInHost := ""
	if matches := pocketIDSignInHostPattern.FindAllSubmatch(content, -1); len(matches) != 0 {
		routers := map[string]bool{}
		host := string(matches[0][3])
		for _, match := range matches {
			routers[string(match[2])] = true
			if string(match[3]) != host {
				return nil, false
			}
		}
		// A core rendered before the host was served away from home carries it
		// in the two LAN rules only. Its plan stays executable.
		want := len(pocketIDRuleTemplates(content))
		lanOnly := len(matches) == 2 && routers["pocketid.rule="] && routers["pocketid-proof.rule=("]
		if len(routers) != len(matches) || len(matches) != want && !lanOnly {
			return nil, false
		}
		signInHost = host
		if !basementDomainPattern.MatchString(host) || (foundation.IsManagedSignInName(host) && !foundation.IsKeyBoundSignInSite(host)) {
			return nil, false
		}
		content = pocketIDSignInHostPattern.ReplaceAll(content, []byte("$1"))
		if domain := pocketIDLANRulePattern.FindSubmatch(content); domain != nil {
			content = bytes.Replace(content, []byte(peoplePageURL(host)), []byte(peoplePageURL("id."+string(domain[1]))), 1)
		}
	}
	services, ok := cutMarkedBlock(content, tinyAuthZonesBeginMarker, tinyAuthZonesEndMarker)
	if !ok {
		return nil, false
	}
	if services == nil {
		return content, !bytes.Contains(content, []byte(tinyAuthZoneVolumesBegin))
	}
	// Both blocks sit exactly where renderTinyAuthZones placed them: the
	// services block directly before the core's networks section, the
	// volumes block directly after the core's pocketid-data volume.
	if bytes.Count(content, []byte(tinyAuthZonesEndMarker+basementCoreNetworksLine)) != 1 ||
		bytes.Count(content, []byte("\n"+basementCoreVolumesLine+tinyAuthZoneVolumesBegin)) != 1 {
		return nil, false
	}
	volumes, ok := cutMarkedBlock(services.rest, tinyAuthZoneVolumesBegin, tinyAuthZoneVolumesEnd)
	if !ok || volumes == nil {
		return nil, false
	}
	wantServices, wantVolumes, ok := canonicalTinyAuthZoneBlocks(volumes.rest, services.block, signInHost)
	if !ok || string(services.block) != wantServices || string(volumes.block) != wantVolumes {
		return nil, false
	}
	return volumes.rest, true
}

// canonicalTinyAuthZoneBlocks re-plans and re-renders the owned zones an
// inserted block declares. The block admits only when it is byte-identical
// to that canonical rendering, so no other key (ports, privileges, mounts,
// commands, networks, env files, labels), image, ACL, zone or issuer passes.
// rest is the core without the zone blocks; signInHost the stripped Pocket ID
// sign-in host ("" for id.<domain>).
func canonicalTinyAuthZoneBlocks(rest, block []byte, signInHost string) (string, string, bool) {
	domainMatch := pocketIDLANRulePattern.FindAllSubmatch(rest, -1)
	images := tinyAuthImagePattern.FindAllSubmatch(rest, -1)
	if len(domainMatch) != 1 || len(images) != 1 {
		return "", "", false
	}
	domain := string(domainMatch[0][1])
	issuer := signInHost
	if issuer == "" {
		issuer = "id." + domain
	}
	var document map[string]struct {
		Environment map[string]string `yaml:"environment"`
	}
	if yaml.Unmarshal(block, &document) != nil || len(document) == 0 {
		return "", "", false
	}
	var zones []string
	var routes []SignInZoneRoute
	for _, name := range sortedKeys(document) {
		environment := document[name].Environment
		zone, ok := strings.CutPrefix(environment["TINYAUTH_APPURL"], "https://auth.")
		if !ok || name != tinyAuthZoneInstancePrefix+TinyAuthZoneHash(zone) {
			return "", "", false
		}
		zones = append(zones, zone)
		for key, host := range environment {
			route, isDomain := strings.CutSuffix(key, "_CONFIG_DOMAIN")
			if !isDomain {
				continue
			}
			groups, ok := environment[route+"_OAUTH_GROUPS"]
			if !ok {
				return "", "", false
			}
			routes = append(routes, SignInZoneRoute{Host: host, Groups: groups})
		}
	}
	sort.Slice(routes, func(i, j int) bool { return routes[i].Host < routes[j].Host })
	plan, err := PlanSignInZones(SignInZoneInput{PrimaryZone: domain, OwnedZones: zones, IssuerHost: issuer, Routes: routes})
	if err != nil {
		return "", "", false
	}
	services, volumes, err := renderTinyAuthZoneBlocks(plan, string(images[0][1]))
	if err != nil {
		return "", "", false
	}
	return services, volumes, true
}

type markedBlock struct {
	block []byte
	rest  []byte
}

// cutMarkedBlock removes one begin..end block (markers included). It returns a
// nil block when neither marker occurs and false on any other shape.
func cutMarkedBlock(content []byte, begin, end string) (*markedBlock, bool) {
	beginCount, endCount := bytes.Count(content, []byte(begin)), bytes.Count(content, []byte(end))
	if beginCount == 0 && endCount == 0 {
		return nil, true
	}
	if beginCount != 1 || endCount != 1 {
		return nil, false
	}
	start := bytes.Index(content, []byte(begin))
	stop := bytes.Index(content, []byte(end))
	if stop < start {
		return nil, false
	}
	block := append([]byte(nil), content[start+len(begin):stop]...)
	rest := append(append([]byte(nil), content[:start]...), content[stop+len(end):]...)
	return &markedBlock{block: block, rest: rest}, true
}

// BasementCoreZoneServiceContracts returns the readiness contracts of the
// owned-zone TinyAuth services a validated Basement core artifact carries:
// each runs the pinned TinyAuth image with its command health contract.
func BasementCoreZoneServiceContracts(content []byte) []BasementCoreServiceContract {
	services, ok := cutMarkedBlock(content, tinyAuthZonesBeginMarker, tinyAuthZonesEndMarker)
	if !ok || services == nil {
		return nil
	}
	var document map[string]struct {
		Image string `yaml:"image"`
	}
	if yaml.Unmarshal(services.block, &document) != nil {
		return nil
	}
	var tinyAuth BasementCoreServiceContract
	for _, contract := range BasementCoreLiteServiceContracts() {
		if contract.Ref == "tinyauth" {
			tinyAuth = contract
		}
	}
	var result []BasementCoreServiceContract
	for _, name := range sortedKeys(document) {
		if !tinyAuthZoneServicePattern.MatchString(name) || document[name].Image != tinyAuth.ImageRef+"@"+tinyAuth.ImageDigest {
			return nil
		}
		result = append(result, BasementCoreServiceContract{
			Ref: name, ImageRef: tinyAuth.ImageRef, ImageDigest: tinyAuth.ImageDigest, HealthRequired: tinyAuth.HealthRequired,
		})
	}
	return result
}

// TinyAuthZoneMiddleware is the forward-auth middleware of an owned zone's
// TinyAuth; "" for no zone.
func TinyAuthZoneMiddleware(zone string) string {
	zone = normalizeZoneHost(zone)
	if zone == "" {
		return ""
	}
	return tinyAuthZoneMiddlewarePrefix + TinyAuthZoneHash(zone) + "@docker"
}

// validateLANSignInZoneNames requires every name of an owned-zone route to sit
// directly under that zone: the zone's TinyAuth cookie parent.
func validateLANSignInZoneNames(zone string, names []string) error {
	if ok, _ := tinyAuthZoneAllowed(zone); !ok || foundation.IsManagedAddressName(zone) || !basementDomainPattern.MatchString(zone) {
		return fmt.Errorf("%q cannot carry an owned-zone TinyAuth", zone)
	}
	for _, name := range names {
		name = normalizeZoneHost(name)
		if dot := strings.IndexByte(name, '.'); dot <= 0 || name[dot+1:] != zone {
			return fmt.Errorf("name %q is not directly under owned zone %q", name, zone)
		}
	}
	return nil
}

// TinyAuthZoneClient is the secret-free Pocket ID client identity of one
// owned-zone TinyAuth instance in a rendered Basement core.
type TinyAuthZoneClient struct {
	ClientID    string
	CallbackURL string
	// SecretFile is the custody-relative environment file the runtime writes
	// the issued client credential to.
	SecretFile string
}

// BasementCoreTinyAuthZoneClients reads the owned-zone TinyAuth clients back
// from a rendered Basement core artifact, in service order.
func BasementCoreTinyAuthZoneClients(content []byte) []TinyAuthZoneClient {
	services, ok := cutMarkedBlock(content, tinyAuthZonesBeginMarker, tinyAuthZonesEndMarker)
	if !ok || services == nil {
		return nil
	}
	var document map[string]struct {
		Environment map[string]string `yaml:"environment"`
	}
	if yaml.Unmarshal(services.block, &document) != nil {
		return nil
	}
	var clients []TinyAuthZoneClient
	for _, name := range sortedKeys(document) {
		environment := document[name].Environment
		appURL := environment["TINYAUTH_APPURL"]
		callback := environment["TINYAUTH_OAUTH_PROVIDERS_POCKETID_REDIRECTURL"]
		if !tinyAuthZoneServicePattern.MatchString(name) || environment["TINYAUTH_OAUTH_PROVIDERS_POCKETID_CLIENTID"] != name ||
			!strings.HasPrefix(appURL, "https://auth.") || callback != appURL+tinyAuthOAuthCallbackPath {
			return nil
		}
		clients = append(clients, TinyAuthZoneClient{
			ClientID: name, CallbackURL: callback,
			SecretFile: TinyAuthZoneSecretsDir + "/" + strings.TrimPrefix(name, tinyAuthZoneInstancePrefix) + ".env",
		})
	}
	return clients
}

// BasementCoreLANSignInNames are the names the LAN resolver must answer with
// this node for a rendered Basement core: the sign-in host its Pocket ID LAN
// router serves (when it differs from id.<domain>), every owned zone with
// a TinyAuth instance (auth.<zone> and the zone's services), and every other
// host a home-only route serves. Such a host (one service on an own domain, a
// flat kombify.me name) has no public path: without this answer neither a
// device at home nor the step-ca challenge for its certificate finds it. The
// resolver already answers domain, the node's own, and every name below it.
func BasementCoreLANSignInNames(content []byte, domain string) []string {
	var names []string
	if match := pocketIDSignInHostPattern.FindSubmatch(content); match != nil {
		names = append(names, string(match[3]))
	}
	for _, client := range BasementCoreTinyAuthZoneClients(content) {
		appURL := strings.TrimSuffix(client.CallbackURL, tinyAuthOAuthCallbackPath)
		names = append(names, strings.TrimPrefix(appURL, "https://auth."))
	}
	zones := append([]string{domain}, names...)
	for _, host := range homeOnlyRouteHosts(content) {
		if !slices.ContainsFunc(zones, func(zone string) bool { return host == zone || strings.HasSuffix(host, "."+zone) }) {
			names = append(names, host)
		}
	}
	sort.Strings(names)
	return slices.Compact(names)
}

// homeOnlyRouteHosts are the hosts the rendered core's gate table serves on
// the LAN only.
func homeOnlyRouteHosts(content []byte) []string {
	line := accessGateRoutesLine.Find(content)
	if line == nil {
		return nil
	}
	var environment map[string]string
	var table accessgatetable.Table
	if yaml.Unmarshal(line, &environment) != nil ||
		json.Unmarshal([]byte(environment[accessGateRoutesEnvironment]), &table) != nil {
		return nil
	}
	var hosts []string
	for _, route := range table.Routes {
		if route.Exposure == accessgatetable.ExposureLocalOnly {
			hosts = append(hosts, normalizeZoneHost(route.Host))
		}
	}
	return hosts
}
