package resolvedplan

import (
	"net/netip"
	"regexp"
	"strings"

	"github.com/kombifyio/stackkits/foundation"
)

// dnsHostnamePattern is a strict lowercase multi-label RFC 1123 host name:
// every label 1-63 characters of [a-z0-9-], neither starting nor ending with a
// hyphen, and at least two labels.
var dnsHostnamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)

// normalizeRouteHost is the one host normalization of the compiler: trimmed,
// lowercase and without a trailing root dot.
func normalizeRouteHost(raw string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
}

// validDNSHostname reports whether name (already normalized) is a strict
// multi-label DNS host name and not an IP literal: at most 253 characters, no
// empty or over-long label, no metacharacter, and a top-level label that is
// not all digits (so 10.0.0.1 or 1.2.3 never pass as a name).
func validDNSHostname(name string) bool {
	if len(name) > 253 || !dnsHostnamePattern.MatchString(name) {
		return false
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return false
	}
	tld := name[strings.LastIndexByte(name, '.')+1:]
	return strings.Trim(tld, "0123456789") != ""
}

// resolveRouteAddresses validates a route's per-service address list
// (#ServiceRouteAddressV1, platform-ko3uj5 slice 2) and returns it normalized:
// lowercase hosts, the primary first, the others in input order. A service may
// answer on names from several custom domains, kombify.me and *.lab.home at the
// same time; the homelab carries no zone exclusivity. Exactly one address is
// primary and equals the route host, and no address is a sign-in name.
func resolveRouteAddresses(raw any, host any, path string) ([]any, error) {
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return nil, fail(ErrInvalidInput, path, "must list at least one address")
	}
	routeHost, _ := host.(string)
	routeHost = normalizeRouteHost(routeHost)
	seen := map[string]bool{}
	var primary map[string]any
	var others []any
	for _, entry := range list {
		object, ok := entry.(map[string]any)
		if !ok {
			return nil, fail(ErrInvalidInput, path, "every address is an object")
		}
		name, _ := object["host"].(string)
		name = normalizeRouteHost(name)
		if !validDNSHostname(name) {
			return nil, fail(ErrInvalidInput, path, "address %q is not a DNS name", name)
		}
		if foundation.IsManagedSignInName(name) {
			return nil, fail(ErrInvalidInput, path, "address %q is on the sign-in parent domain %s, which never carries services", name, foundation.ManagedSignInParentDomain)
		}
		if seen[name] {
			return nil, fail(ErrInvalidInput, path, "address %q is listed twice", name)
		}
		seen[name] = true
		isPrimary, _ := object["primary"].(bool)
		resolved := map[string]any{"host": name, "primary": isPrimary}
		if isPrimary {
			if primary != nil {
				return nil, fail(ErrInvalidInput, path, "a service has exactly one primary address")
			}
			primary = resolved
			continue
		}
		others = append(others, resolved)
	}
	if primary == nil {
		return nil, fail(ErrInvalidInput, path, "a service has exactly one primary address")
	}
	if primary["host"] != routeHost {
		return nil, fail(ErrInvalidInput, path, "the primary address %q must equal the route host %q", primary["host"], routeHost)
	}
	return append([]any{primary}, others...), nil
}

// validateRouteHostCollisions refuses two distinct services (moduleRef,
// serviceRef) answering on one (host, path), across every route's primary host
// and every addresses[] entry, and any service name equal to the homelab's
// compiled sign-in host (the key-bound kombifyid.com site or the
// expert-override id.<domain>). Routes of one service may share a name (its
// LAN and remote routes of one policy).
func validateRouteHostCollisions(routes []any, signInHost string) error {
	signInHost = normalizeRouteHost(signInHost)
	owners := map[string]string{}
	for _, raw := range routes {
		route, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := route["id"].(string)
		moduleRef, _ := route["moduleRef"].(string)
		serviceRef, _ := route["serviceRef"].(string)
		owner := moduleRef + "/" + serviceRef
		path, _ := route["path"].(string)
		if path == "" {
			path = "/"
		}
		for _, name := range routeNames(route) {
			name = normalizeRouteHost(name)
			if signInHost != "" && name == signInHost {
				return fail(ErrInvalidInput, "spec.routes."+id, "%q is the homelab's sign-in host and never carries a service", name)
			}
			key := name + "\x00" + path
			if prior, exists := owners[key]; exists && prior != owner {
				return fail(ErrContractConflict, "spec.routes."+id, "%q%s is already served by %s; two services never share one host and path", name, path, prior)
			}
			owners[key] = owner
		}
	}
	return nil
}

// specOwnedZones returns spec.network.domain.ownedZones (platform-ko3uj5
// slice 4) as a set. Every zone is a strict lowercase multi-label DNS name,
// listed once, distinct from network.domain.base and never kombify.me,
// kombifyid.com or a name under either.
func specOwnedZones(spec *specView) (map[string]bool, error) {
	domain, _ := spec.network["domain"].(map[string]any)
	raw, present := domain["ownedZones"]
	if !present {
		return map[string]bool{}, nil
	}
	const path = "spec.network.domain.ownedZones"
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return nil, fail(ErrInvalidInput, path, "must list at least one zone")
	}
	base := normalizeRouteHost(specDomainBase(spec))
	zones := make(map[string]bool, len(list))
	for _, entry := range list {
		zone, _ := entry.(string)
		if zone != normalizeRouteHost(zone) || !validDNSHostname(zone) {
			return nil, fail(ErrInvalidInput, path, "zone %q is not a lowercase DNS name", zone)
		}
		if foundation.IsManagedAddressName(zone) || foundation.IsManagedSignInName(zone) {
			return nil, fail(ErrInvalidInput, path, "zone %q is a kombify-managed name and never an owner-controlled TinyAuth zone", zone)
		}
		if zone == base {
			return nil, fail(ErrInvalidInput, path, "zone %q is network.domain.base, the primary zone", zone)
		}
		if zones[zone] {
			return nil, fail(ErrInvalidInput, path, "zone %q is listed twice", zone)
		}
		zones[zone] = true
	}
	return zones, nil
}

// routeTinyAuthZone returns the one TinyAuth zone serving every name of a
// forward-auth route: the primary zone (base) for names its TinyAuth cookie
// parent covers, or the owned zone that is the immediate parent of the name.
// served is false when names span zones, or a name is an apex, a flat
// kombify.me name or under a foreign parent: the Access Gate session serves
// such a route. This is the same partition the renderer's PlanSignInZones
// computes.
func routeTinyAuthZone(base string, owned map[string]bool, names []string) (zone string, served bool) {
	base = normalizeRouteHost(base)
	for index, name := range names {
		name = normalizeRouteHost(name)
		candidate := ""
		if foundation.LANSignInGateReason(base, name) == "" {
			candidate = base
		} else if dot := strings.IndexByte(name, '.'); dot > 0 && owned[name[dot+1:]] && !foundation.IsManagedSignInName(name) {
			candidate = name[dot+1:]
		} else {
			return "", false
		}
		if index > 0 && candidate != zone {
			return "", false
		}
		zone = candidate
	}
	return zone, len(names) > 0
}

// stampSparseOwnedZoneRoutes moves every forward-auth route of an owned zone
// carrying fewer than two distinct service names to the Access Gate session:
// one TinyAuth instance per single service would add a sign-in hop and a
// Pocket ID client without sharing a session.
func stampSparseOwnedZoneRoutes(owned map[string]bool, routes []any) {
	if len(owned) == 0 {
		return
	}
	names := map[string]map[string]bool{}
	for _, raw := range routes {
		route, ok := raw.(map[string]any)
		zone, zoned := route["lanSignInZone"].(string)
		if !ok || !zoned {
			continue
		}
		if names[zone] == nil {
			names[zone] = map[string]bool{}
		}
		for _, name := range routeNames(route) {
			names[zone][normalizeRouteHost(name)] = true
		}
	}
	for _, raw := range routes {
		route, ok := raw.(map[string]any)
		zone, zoned := route["lanSignInZone"].(string)
		if ok && zoned && len(names[zone]) < 2 {
			delete(route, "lanSignInZone")
			route["lanSignIn"] = foundation.LANSignInGateSession
		}
	}
}
