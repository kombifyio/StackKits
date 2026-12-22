package architecturev2renderer

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
)

// cloudHubRouterLabel ends the governed Hub router of the Cloud core. The
// routers of the further Hub addresses follow it.
const cloudHubRouterLabel = "            - traefik.http.routers.hub.middlewares=stackkit-access-gate-remote@docker\n"

var cloudHubAddressRuleLabel = regexp.MustCompile("^            - traefik[.]http[.]routers[.]hub-address-[0-9]+[.]rule=Host\\(`([a-z0-9.-]+)`\\)\n")

// cloudHubAddresses returns the names the Hub of a Cloud core answers on
// besides its primary host (#ServiceRouteAddressV1). Pocket ID and TinyAuth
// keep one name: passkeys and the sign-in callback belong to it.
func cloudHubAddresses(unit RenderUnit) ([]string, error) {
	if unit.ModuleID() != cloudStandaloneCoreModuleID {
		return nil, nil
	}
	path := "resolvedPlan.modules." + unit.ModuleID() + ".values." + tinyAuthRouteACLInputRef
	var values coreRuntimeValues
	if err := decodeStrict(unit.ValuesJSON(), &values); err != nil {
		return nil, wrap(ErrInvalidPlan, path, "decode compiler-owned routes", err)
	}
	var names []string
	for _, route := range values.TinyAuthRouteACLs {
		if route.ModuleRef != unit.ModuleID() || len(route.Addresses) < 2 {
			continue
		}
		routePath := path + "." + route.ID + ".addresses"
		if err := validateRouteAddresses(route.Host, route.Addresses, routePath); err != nil {
			return nil, err
		}
		if route.ServiceRef != "base" {
			return nil, fail(ErrInvalidPlan, routePath, "service %q answers on one address: sign-in belongs to that name", route.ServiceRef)
		}
		further := make([]string, 0, len(route.Addresses)-1)
		for _, address := range route.Addresses[1:] {
			further = append(further, address.Host)
		}
		if names != nil && !slices.Equal(names, further) {
			return nil, fail(ErrInvalidPlan, routePath, "the Hub routes name different addresses")
		}
		names = further
	}
	return names, nil
}

// renderCloudHubAddresses gives every further Hub address its own router
// behind the same Access Gate.
func renderCloudHubAddresses(unit RenderUnit, compose []byte) ([]byte, error) {
	names, err := cloudHubAddresses(unit)
	if err != nil || len(names) == 0 {
		return compose, err
	}
	label := []byte(cloudHubRouterLabel)
	if bytes.Count(compose, label) != 1 {
		return nil, fail(ErrOutputChanged, "renderer.cloud-hub-addresses", "Compose template lacks the exact Hub router")
	}
	routers := slices.Clone(label)
	for index, name := range names {
		routers = append(routers, cloudHubAddressRouter(compose, index+1, name)...)
	}
	return bytes.Replace(compose, label, routers, 1), nil
}

// cloudHubAddressRouter renders the router of one further address. A managed
// name served by the delivered origin certificate requests no ACME
// certificate, as in withStandaloneOriginCertificateRouter.
func cloudHubAddressRouter(compose []byte, index int, name string) []byte {
	resolver := "tls.certresolver=stackkits"
	if managedOriginCertificateDomain(name) && bytes.Contains(compose, []byte(":/origin-tls:ro")) {
		resolver = ""
	}
	var router bytes.Buffer
	for _, field := range []string{
		"rule=Host(`" + name + "`)", "entrypoints=websecure", "tls=true", resolver,
		"middlewares=stackkit-access-gate-remote@docker", "service=hub",
	} {
		if field != "" {
			fmt.Fprintf(&router, "            - traefik.http.routers.hub-address-%d.%s\n", index, field)
		}
	}
	return router.Bytes()
}

// stripCloudHubAddresses removes the routers of the further Hub addresses for
// the closed artifact comparison. Only the exact governed router is removed;
// any other line stays and fails the comparison.
func stripCloudHubAddresses(content []byte) []byte {
	start := bytes.Index(content, []byte(cloudHubRouterLabel))
	if start < 0 {
		return content
	}
	start += len(cloudHubRouterLabel)
	rest := content[start:]
	for index := 1; ; index++ {
		rule := cloudHubAddressRuleLabel.FindSubmatch(rest)
		if rule == nil {
			break
		}
		router := cloudHubAddressRouter(content, index, string(rule[1]))
		if !bytes.HasPrefix(rest, router) {
			break
		}
		rest = rest[len(router):]
	}
	return append(slices.Clone(content[:start]), rest...)
}
