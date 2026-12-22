package architecturev2renderer

import (
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/foundation"
)

// Multi-origin native OIDC (platform-ko3uj5 slice 3). A service that answers on
// several addresses (#ServiceRouteAddressV1) is one Pocket ID client with every
// active origin registered: hosting or moving an app on a second domain never
// produces invalid_redirect_uri at Pocket ID or a CSRF 403 at the app.

// validateRouteAddresses mirrors the compiler: the primary address comes first
// and equals host, hosts are unique lowercase DNS names, and none is a name on
// the sign-in parent domain.
func validateRouteAddresses(host string, addresses []rawServiceRouteAddressV1, path string) error {
	if len(addresses) == 0 {
		return nil
	}
	if !addresses[0].Primary || addresses[0].Host != host {
		return fail(ErrInvalidPlan, path, "the first address is the primary and equals the route host")
	}
	seen := map[string]bool{}
	for index, address := range addresses {
		_, notIP := netip.ParseAddr(address.Host)
		if (index > 0) == address.Primary || notIP == nil || !basementDomainPattern.MatchString(address.Host) || seen[address.Host] ||
			foundation.IsManagedSignInName(address.Host) {
			return fail(ErrInvalidPlan, path, "address %q is not a unique non-primary service name", address.Host)
		}
		seen[address.Host] = true
	}
	return nil
}

// ApplicationRouteOrigins returns every active HTTPS origin of a delivery
// route: the primary host first, then each additional address.
func ApplicationRouteOrigins(route ApplicationDeliveryRouteDescriptor) []string {
	hosts := append([]string{route.Host}, route.AdditionalHosts...)
	origins := make([]string, 0, len(hosts))
	seen := map[string]bool{}
	for _, host := range hosts {
		host = strings.ToLower(strings.TrimSpace(host))
		if host == "" || seen[host] {
			continue
		}
		seen[host] = true
		if route.Port != 0 && route.Port != 443 {
			host = net.JoinHostPort(host, strconv.Itoa(route.Port))
		}
		origins = append(origins, "https://"+host)
	}
	return origins
}

// PocketIDCallbackURLsForOrigins expands every {{origin}} callback template
// once per active origin (primary first, template order within each origin)
// and keeps origin-independent callbacks (app schemes, fixed relays) once.
func PocketIDCallbackURLsForOrigins(templates, origins []string) []string {
	var callbacks []string
	seen := map[string]bool{}
	add := func(value string) {
		if !seen[value] {
			seen[value] = true
			callbacks = append(callbacks, value)
		}
	}
	for _, origin := range origins {
		for _, template := range templates {
			if strings.Contains(template, "{{origin}}") {
				add(strings.ReplaceAll(template, "{{origin}}", origin))
			}
		}
	}
	for _, template := range templates {
		if !strings.Contains(template, "{{origin}}") {
			add(template)
		}
	}
	return callbacks
}

// additionalRouteOrigins are the HTTPS origins (no path) of a delivery route's
// non-primary addresses, on the route's port, in plan order.
func additionalRouteOrigins(route *applicationDeliveryRoute) []string {
	if route == nil {
		return nil
	}
	var origins []string
	for _, host := range route.additionalHosts() {
		if route.Port != 0 && route.Port != 443 {
			host = net.JoinHostPort(host, strconv.Itoa(route.Port))
		}
		origins = append(origins, "https://"+host)
	}
	return origins
}
