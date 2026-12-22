package architecturev2renderer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/kombifyio/stackkits/foundation"
	"regexp"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/householdapps"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"gopkg.in/yaml.v3"
)

const (
	tinyAuthRouteACLInputRef     = "tinyauth-route-acls"
	tinyAuthRouteACLContractSalt = "|authorization:tinyauth-v5-static-exact-host-groups,session-max-lifetime-3600s,unknown-host-deny,no-docker-provider,pocketid-provider-email-admission|access-gate:stackkit-server-8083,compiler-route-table-v1,lan-gate-then-tinyauth,remote-gate-only,trust-forward-header-off"
)

var tinyAuthRouteACLEnvironmentPattern = regexp.MustCompile(`^TINYAUTH_APPS_ROUTE([A-F0-9]{64})_(CONFIG_DOMAIN|OAUTH_WHITELIST|OAUTH_GROUPS)$`)

var tinyAuthRouteACLGroupsPattern = regexp.MustCompile(`^(owners(,household)?|owners,admins(,household|,household-open,household-app-[a-z][a-z0-9-]*)?)$`)

type coreRuntimeValues struct {
	BackupSource      localbackuppolicy.BackupSourceProjection `json:"backup-source"`
	TinyAuthRouteACLs []rawPublicServiceRouteV4                `json:"tinyauth-route-acls"`
}

func validateTinyAuthRouteACLBinding(raw []byte, includeBackup bool, path string) error {
	var bindings []rawModuleRenderInputBinding
	if err := decodeStrict(raw, &bindings); err != nil {
		return wrap(ErrInvalidPlan, path, "decode core runtime input bindings", err)
	}
	want := 1
	if includeBackup {
		want++
	}
	if len(bindings) != want {
		return fail(ErrInvalidPlan, path, "requires the exact compiler-owned route ACL bindings")
	}
	seenBackup, seenACL := false, false
	for _, binding := range bindings {
		switch binding.TargetRef {
		case "backup-source":
			seenBackup = includeBackup && binding.SourceRef == "backup.localKopiaSource" &&
				binding.ValueType == "local-kopia-backup-source-v1" && binding.Cardinality == "single" &&
				binding.Required && len(binding.DefaultValue) == 0
		case tinyAuthRouteACLInputRef:
			seenACL = binding.SourceRef == "network.routes" &&
				binding.ValueType == "authority-bound-service-route-list-v4" && binding.Cardinality == "list" &&
				binding.Required && len(binding.DefaultValue) == 0
		default:
			return fail(ErrInvalidPlan, path, "contains an ungoverned core runtime input binding")
		}
	}
	if seenACL && seenBackup == includeBackup {
		return nil
	}
	return fail(ErrInvalidPlan, path, "does not match the governed route ACL bindings")
}

// A grantable app admits members without an explicit app list (the open
// group) or granted to that app; any other user-tier route keeps the flat
// household.
func tinyAuthRouteACLGroups(privilege, serviceRef string) (string, bool) {
	switch privilege {
	case "user":
		if householdapps.IsGrantable(serviceRef) {
			return "owners,admins," + householdapps.OpenGroup + "," + householdapps.AppGroup(serviceRef), true
		}
		return "owners,admins,household", true
	case "admin", "identity", "secrets", "vault", "recovery":
		return "owners,admins", true
	default:
		return "", false
	}
}

func tinyAuthRouteACLs(unit RenderUnit) (map[string]string, error) {
	primary, _, err := tinyAuthRouteACLPartition(unit)
	return primary, err
}

// tinyAuthRouteACLPartition returns the primary TinyAuth's exact-host ACLs and
// the compiled plan of the secondary owned-zone TinyAuth instances
// (platform-ko3uj5 slice 4). A forward-auth name outside the primary zone
// without the Gate session marker must belong to an owned zone that
// PlanSignInZones admits; anything else fails closed (#1507).
func tinyAuthRouteACLPartition(unit RenderUnit) (map[string]string, SignInZonePlan, error) {
	groupsByHost, secondary, err := tinyAuthRouteACLHosts(unit)
	if err != nil {
		return nil, SignInZonePlan{}, err
	}
	path := "resolvedPlan.modules." + unit.ModuleID() + ".values." + tinyAuthRouteACLInputRef
	if len(secondary) == 0 {
		return groupsByHost, SignInZonePlan{}, nil
	}
	domain, _ := unit.NetworkDomainBase()
	prefix, _ := unit.NetworkSubdomainPrefix()
	issuer, ok := unit.SignInHost()
	if !ok {
		issuer = "id." + domain
	}
	routes := make([]SignInZoneRoute, 0, len(secondary))
	for _, host := range sortedKeys(secondary) {
		routes = append(routes, SignInZoneRoute{Host: host, Groups: secondary[host]})
	}
	plan, err := PlanSignInZones(SignInZoneInput{
		PrimaryZone: domain, SubdomainPrefix: prefix, OwnedZones: unit.NetworkOwnedZones(),
		IssuerHost: issuer, Routes: routes,
	})
	if err != nil {
		return nil, SignInZonePlan{}, wrap(ErrInvalidPlan, path, "plan the owned-zone TinyAuth instances", err)
	}
	for _, route := range routes {
		// The compiler's zone (the name's immediate parent) and the planner's
		// partition must agree exactly; a sparse zone was stamped gate-session.
		if err := plan.ValidateForwardAuthBinding(route.Host, TinyAuthZoneMiddleware(route.Host[strings.IndexByte(route.Host, '.')+1:])); err != nil {
			return nil, SignInZonePlan{}, wrap(ErrInvalidPlan, path, "bind owned-zone TinyAuth", err)
		}
	}
	for _, zone := range plan.Zones {
		if zone.Primary {
			return nil, SignInZonePlan{}, fail(ErrInvalidPlan, path, "an owned-zone partition contains the primary zone")
		}
	}
	return groupsByHost, plan, nil
}

func tinyAuthRouteACLHosts(unit RenderUnit) (map[string]string, map[string]string, error) {
	secondary := map[string]string{}
	var values coreRuntimeValues
	if err := decodeStrict(unit.ValuesJSON(), &values); err != nil {
		return nil, nil, wrap(ErrInvalidPlan, "resolvedPlan.modules."+unit.ModuleID()+".values", "decode compiler-owned route ACLs", err)
	}
	groupsByHost := map[string]string{}
	var endpoints []rawModuleServiceEndpoint
	if err := decodeStrict(unit.ServiceEndpointsJSON(), &endpoints); err != nil {
		return nil, nil, wrap(ErrInvalidPlan, "resolvedPlan.modules."+unit.ModuleID()+".serviceEndpoints", "decode core route privileges", err)
	}
	domain, _ := unit.NetworkDomainBase()
	prefix, _ := unit.NetworkSubdomainPrefix()
	coreHosts := map[string]string{}
	for _, route := range values.TinyAuthRouteACLs {
		if unit.ModuleID() == cloudStandaloneCoreModuleID && route.ModuleRef == unit.ModuleID() && route.Exposure == "public" {
			if prior, exists := coreHosts[route.ServiceRef]; exists && prior != route.Host {
				return nil, nil, fail(ErrInvalidPlan, "resolvedPlan.modules."+unit.ModuleID()+".routes", "core service has conflicting public hosts")
			}
			coreHosts[route.ServiceRef] = route.Host
		}
	}
	for _, endpoint := range endpoints {
		if endpoint.IngressAuth != "forward-auth" {
			continue
		}
		service := endpoint.ServiceRef
		if service == "basement-hub" {
			service = "base"
		}
		host := service + "." + domain
		if prefix != "" {
			host = prefix + "-" + service + "." + domain
		}
		if explicit, exists := coreHosts[service]; exists {
			host = explicit
		}
		groups, ok := tinyAuthRouteACLGroups(endpoint.RequiredPrivilege, endpoint.ServiceRef)
		if !ok || !basementDomainPattern.MatchString(host) {
			return nil, nil, fail(ErrInvalidPlan, "resolvedPlan.modules."+unit.ModuleID()+".serviceEndpoints", "core route %q has no enforceable TinyAuth host/privilege policy", endpoint.ServiceRef)
		}
		groupsByHost[host] = groups
	}
	for _, route := range values.TinyAuthRouteACLs {
		if route.IngressAuth != "forward-auth" || (route.ModuleRef != unit.ModuleID() && route.CoreModuleRef != unit.ModuleID()) {
			continue
		}
		if route.LANSignIn != "" {
			// The Access Gate alone serves this host on the LAN. Never bind it
			// to this core's TinyAuth, whose cookie its parent never receives
			// (#1507); TinyAuth's unknown-host deny stays the backstop.
			if route.LANSignIn != foundation.LANSignInGateSession {
				return nil, nil, fail(ErrInvalidPlan, "resolvedPlan.modules."+unit.ModuleID()+".values."+tinyAuthRouteACLInputRef, "route %q has an unknown LAN sign-in", route.ID)
			}
			continue
		}
		host := strings.ToLower(strings.TrimSpace(route.Host))
		groups, ok := applicationAudienceGroups(route.Access, route.ServiceRef)
		if !ok || host == "" || !basementDomainPattern.MatchString(host) || host != route.Host {
			return nil, nil, fail(ErrInvalidPlan, "resolvedPlan.modules."+unit.ModuleID()+".values."+tinyAuthRouteACLInputRef, "forward-auth route %q has no enforceable TinyAuth host/privilege policy", route.ID)
		}
		if err := validateRouteAddresses(host, route.Addresses, "resolvedPlan.modules."+unit.ModuleID()+".values."+tinyAuthRouteACLInputRef+"."+route.ID+".addresses"); err != nil {
			return nil, nil, err
		}
		names := []string{host}
		for index, address := range route.Addresses {
			if index > 0 {
				names = append(names, address.Host)
			}
		}
		for _, name := range names {
			// The primary zone's TinyAuth serves only names under its own
			// cookie parent; any other name belongs to its owned zone's
			// TinyAuth, which tinyAuthRouteACLPartition proves (#1507).
			if foundation.LANSignInGateReason(domain, name) != "" {
				if route.LANSignInZone == "" {
					return nil, nil, fail(ErrInvalidPlan, "resolvedPlan.modules."+unit.ModuleID()+".values."+tinyAuthRouteACLInputRef, "forward-auth route %q name %q is outside the primary TinyAuth zone and has neither an owned zone nor the LAN Gate session", route.ID, name)
				}
				if existing, exists := secondary[name]; exists && existing != groups {
					return nil, nil, fail(ErrInvalidPlan, "resolvedPlan.modules."+unit.ModuleID()+".values."+tinyAuthRouteACLInputRef, "host %q has conflicting route privileges", name)
				}
				if err := validateLANSignInZoneNames(route.LANSignInZone, []string{name}); err != nil {
					return nil, nil, fail(ErrInvalidPlan, "resolvedPlan.modules."+unit.ModuleID()+".values."+tinyAuthRouteACLInputRef, "forward-auth route %q: %v", route.ID, err)
				}
				secondary[name] = groups
				continue
			}
			if route.LANSignInZone != "" {
				return nil, nil, fail(ErrInvalidPlan, "resolvedPlan.modules."+unit.ModuleID()+".values."+tinyAuthRouteACLInputRef, "forward-auth route %q name %q is in the primary zone but names owned zone %q", route.ID, name, route.LANSignInZone)
			}
			if existing, exists := groupsByHost[name]; exists && existing != groups {
				return nil, nil, fail(ErrInvalidPlan, "resolvedPlan.modules."+unit.ModuleID()+".values."+tinyAuthRouteACLInputRef, "host %q has conflicting route privileges", name)
			}
			groupsByHost[name] = groups
		}
	}
	if len(groupsByHost) == 0 && len(secondary) == 0 {
		return nil, nil, fail(ErrInvalidPlan, "resolvedPlan.modules."+unit.ModuleID()+".values."+tinyAuthRouteACLInputRef, "contains no forward-auth route owned by this core")
	}
	return groupsByHost, secondary, nil
}

// renderTinyAuthRouteACLs renders the compiler-owned route authorization of a
// core: TinyAuth's exact-host group ACLs for the LAN listener and the Access
// Gate's route table for both listeners.
func renderTinyAuthRouteACLs(unit RenderUnit, compose []byte) ([]byte, error) {
	compose, err := renderTinyAuthGroupACLs(unit, compose)
	if err != nil {
		return nil, err
	}
	compose, err = renderAccessGateRoutes(unit, compose)
	if err != nil {
		return nil, err
	}
	return renderGateLaunchRouters(unit, compose)
}

func renderTinyAuthGroupACLs(unit RenderUnit, compose []byte) ([]byte, error) {
	groupsByHost, zones, err := tinyAuthRouteACLPartition(unit)
	if err != nil {
		return nil, err
	}
	hosts := make([]string, 0, len(groupsByHost))
	for host := range groupsByHost {
		hosts = append(hosts, host)
	}
	sort.Strings(hosts)
	var lines []string
	for _, host := range hosts {
		sum := sha256.Sum256([]byte(host))
		// The app name is longer than a legal DNS label. TinyAuth's secondary
		// app-name prefix lookup therefore cannot admit any host; only the exact
		// configured domain can select this ACL.
		key := "TINYAUTH_APPS_ROUTE" + strings.ToUpper(hex.EncodeToString(sum[:]))
		lines = append(lines,
			fmt.Sprintf("      %s_CONFIG_DOMAIN: %q", key, host),
			fmt.Sprintf("      %s_OAUTH_WHITELIST: %q", key, "/.*/"),
			fmt.Sprintf("      %s_OAUTH_GROUPS: %q", key, groupsByHost[host]),
		)
	}
	marker := []byte("      # stackkit-tinyauth-route-acls\n")
	if bytes.Count(compose, marker) == 1 {
		compose = bytes.Replace(compose, marker, append(marker, []byte(strings.Join(lines, "\n")+"\n")...), 1)
		return renderTinyAuthZones(unit, compose, zones)
	}
	if len(zones.Zones) != 0 {
		return nil, fail(ErrInvalidPlan, "resolvedPlan.network.configuration.domain.ownedZones", "this core serves no owned-zone TinyAuth; owned zones need the Basement core")
	}
	// The standalone Cloud graph is derived through YAML decoding, which
	// intentionally drops comments. Its closed label-provider line remains an
	// exact, unique insertion point.
	anchors := tinyAuthLabelProviderAnchorPattern.FindAllSubmatchIndex(compose, -1)
	if len(anchors) != 1 {
		return nil, fail(ErrOutputChanged, "renderer.tinyauth-route-acls", "Compose template lacks the exact TinyAuth ACL insertion point")
	}
	match := anchors[0]
	indent := string(compose[match[2]:match[3]])
	for index, line := range lines {
		lines[index] = indent + strings.TrimPrefix(line, "      ")
	}
	anchor := compose[match[0]:match[1]]
	insertion := append(append([]byte(nil), anchor...), []byte(strings.Join(lines, "\n")+"\n")...)
	return bytes.Replace(compose, anchor, insertion, 1), nil
}

func stripTinyAuthRouteACLs(content []byte) ([]byte, bool) {
	content, ok := stripTinyAuthZones(content)
	if !ok {
		return nil, false
	}
	content, ok = stripGateLaunchRouters(content)
	if !ok {
		return nil, false
	}
	content, ok = stripAccessGateRoutes(content)
	if !ok {
		return nil, false
	}
	var document struct {
		Services map[string]struct {
			Environment map[string]string `yaml:"environment"`
		} `yaml:"services"`
	}
	if yaml.Unmarshal(content, &document) != nil {
		return nil, false
	}
	environment := document.Services["tinyauth"].Environment
	seen := map[string]map[string]string{}
	for key, value := range environment {
		match := tinyAuthRouteACLEnvironmentPattern.FindStringSubmatch(key)
		if match == nil {
			continue
		}
		if seen[match[1]] == nil {
			seen[match[1]] = map[string]string{}
		}
		seen[match[1]][match[2]] = value
	}
	for hash, fields := range seen {
		host, ok := fields["CONFIG_DOMAIN"]
		if !ok || len(fields) != 3 || !basementDomainPattern.MatchString(host) || host != strings.ToLower(host) ||
			fields["OAUTH_WHITELIST"] != "/.*/" || !tinyAuthRouteACLGroupsPattern.MatchString(fields["OAUTH_GROUPS"]) {
			return nil, false
		}
		sum := sha256.Sum256([]byte(host))
		if hash != strings.ToUpper(hex.EncodeToString(sum[:])) {
			return nil, false
		}
	}
	lines := bytes.Split(content, []byte("\n"))
	out := make([][]byte, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(string(line))
		if strings.HasPrefix(trimmed, "TINYAUTH_APPS_ROUTE") {
			key := strings.SplitN(trimmed, ":", 2)[0]
			if tinyAuthRouteACLEnvironmentPattern.MatchString(key) {
				continue
			}
		}
		out = append(out, line)
	}
	return bytes.Join(out, []byte("\n")), true
}
