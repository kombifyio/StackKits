package architecturev2renderer

import (
	"encoding/json"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

const (
	adguardHomeWorkloadModuleID   = "stackkits-adguard-home-runtime"
	adguardHomeWorkloadAPIVersion = "stackkit." + profileBundleFormat
	adguardHomeV2APIVersion       = "stackkit.workload-bundle/v2"
)

// The upstream configuration remains application-owned behavior. StackKits
// supplies the exact explicit baseline at each activation; DHCP and log custody
// are never inferred from the home network or an observed client.
type AdguardHomeDNSPolicy struct {
	SelectedClients []string `json:"selectedClients"`
	LocalResolver   string   `json:"localResolver"`
	BlockedDomains  []string `json:"blockedDomains"`
}

var adguardHomeDomainPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)+$`)

func validAdguardHomeEnvironment(environment map[string]string) bool {
	if len(environment) != 3 {
		return false
	}
	policy, config, err := adguardHomePolicyConfiguration([]byte(environment["STACKKITS_DNS_POLICY"]), environment["STACKKITS_DOMAIN"], "adguardHome.environment")
	return err == nil && policy == environment["STACKKITS_DNS_POLICY"] && config == environment["STACKKITS_DNS_CONFIG_JSON"]
}

func materializeAdguardHomeDNSPolicy(unit RenderUnit, settings map[string]json.RawMessage, components []selectedPaaSRuntimeComponent, path string) error {
	domain, ok := unit.NetworkDomainBase()
	if !ok {
		return fail(ErrInvalidPlan, path, "Network requires the existing resolved local zone")
	}
	policy, config, err := adguardHomePolicyConfiguration(settings["dns-policy"], domain, path)
	if err != nil {
		return err
	}
	for index := range components {
		components[index].Environment = map[string]string{
			"STACKKITS_DNS_POLICY":      policy,
			"STACKKITS_DOMAIN":          domain,
			"STACKKITS_DNS_CONFIG_JSON": config,
		}
	}
	return nil
}

func verifyAndStripAdguardHomeDNSPolicy(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 1 || !validAdguardHomeEnvironment(components[0].Environment) {
		return fail(ErrInvalidPlan, path, "AdguardHome runtime graph differs from the closed contract")
	}
	components[0].Environment = nil
	return nil
}

func adguardHomePolicyConfiguration(raw []byte, domain, path string) (string, string, error) {
	var p AdguardHomeDNSPolicy
	if err := decodeStrict(raw, &p); err != nil {
		return "", "", wrap(ErrInvalidPlan, path, "decode explicit DNS policy", err)
	}
	if !adguardHomeDomainPattern.MatchString(domain) || len(p.SelectedClients) == 0 || len(p.SelectedClients) > 32 || len(p.BlockedDomains) == 0 || len(p.BlockedDomains) > 128 {
		return "", "", fail(ErrInvalidPlan, path, "requires a canonical local zone, explicit private clients and blocked domains")
	}
	host, port, err := net.SplitHostPort(p.LocalResolver)
	address, addrErr := netip.ParseAddr(host)
	if err != nil || addrErr != nil || !address.IsPrivate() || port != "53" {
		return "", "", fail(ErrInvalidPlan, path, "local resolver must be an existing private IP on port 53")
	}
	clients := []any{}
	seen := map[string]bool{}
	for index, client := range p.SelectedClients {
		prefix, err := netip.ParsePrefix(client)
		if err != nil {
			address, e := netip.ParseAddr(client)
			if e != nil {
				return "", "", fail(ErrInvalidPlan, path, "selected client must be an explicit private IP or prefix")
			}
			prefix = netip.PrefixFrom(address, address.BitLen())
		}
		if !prefix.Addr().IsPrivate() || prefix != prefix.Masked() || prefix.Bits() < 8 || prefix.Addr().Is6() && prefix.Bits() < 7 {
			return "", "", fail(ErrInvalidPlan, path, "selected client must stay within a canonical private address range")
		}
		// Checking the last address as well prevents a private starting address
		// from admitting a prefix that extends into publicly routable clients.
		allowed := false
		for _, network := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"} {
			outer := netip.MustParsePrefix(network)
			if outer.Contains(prefix.Addr()) && prefix.Bits() >= outer.Bits() {
				allowed = true
			}
		}
		if !allowed || seen[prefix.String()] {
			return "", "", fail(ErrInvalidPlan, path, "client ranges must be distinct and entirely private")
		}
		seen[prefix.String()] = true
		p.SelectedClients[index] = prefix.String()
		clients = append(clients, map[string]any{"name": "selected-" + strconv.Itoa(index+1), "ids": []string{prefix.String()}, "use_global_settings": false, "filtering_enabled": true, "safebrowsing_enabled": false, "parental_enabled": false, "use_global_blocked_services": true})
	}
	rules := []string{}
	for _, name := range p.BlockedDomains {
		if len(name) > 253 || !adguardHomeDomainPattern.MatchString(name) || name == domain || strings.HasSuffix(name, "."+domain) {
			return "", "", fail(ErrInvalidPlan, path, "blocked names must be canonical domains outside the owned local zone")
		}
		rules = append(rules, "||"+name+"^")
	}
	configuration := map[string]any{
		"schema_version": 34,
		"http":           map[string]any{"address": "0.0.0.0:8080"},
		"users":          []any{map[string]any{"name": "owner", "password": "@@OWNER_BCRYPT@@"}},
		"dns":            map[string]any{"bind_hosts": []string{"0.0.0.0"}, "port": 53535, "upstream_dns": []string{p.LocalResolver}, "bootstrap_dns": []string{"9.9.9.9"}, "allowed_clients": []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7", "127.0.0.0/8", "::1/128"}, "enable_dnssec": true, "ratelimit": 20, "cache_enabled": false, "cache_size": 0, "use_private_ptr_resolvers": false, "resolve_clients": false},
		"filtering":      map[string]any{"protection_enabled": true, "filtering_enabled": false, "blocking_mode": "nxdomain"},
		"user_rules":     rules, "filters": []any{},
		"clients":    map[string]any{"persistent": clients, "runtime_sources": map[string]bool{"whois": false, "arp": false, "rdns": false, "dhcp": false, "hosts": false}},
		"querylog":   map[string]any{"enabled": false, "file_enabled": false},
		"statistics": map[string]any{"enabled": false},
		"dhcp":       map[string]any{"enabled": false},
	}
	canonical, _ := json.Marshal(p)
	body, _ := json.Marshal(configuration)
	return string(canonical), string(body), nil
}

// withRetainedAdguardHomeV2 is read-only. Current plans use the module's
// profiled v3 parser first. Applied v2 bundles stay readable with their exact
// original allocation and cannot carry a v3 compute profile.
func withRetainedAdguardHomeV2(base governedWorkload, owner selectedPaaSRuntimeComponent, current func([]byte) (WorkloadBundleDescriptor, error)) func([]byte) (WorkloadBundleDescriptor, error) {
	retained := base
	retained.apiVersion, retained.earlierAPIVersion = adguardHomeV2APIVersion, ""
	retained.rendered = func(bundle *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, path string) error {
		if len(bundle.ComputeProfile) != 0 {
			return fail(ErrInvalidPlan, path+".computeProfile", "retained v2 Network bundles cannot carry a v3 profile")
		}
		if len(components) != 1 || components[0].ID != owner.ID {
			return fail(ErrInvalidPlan, path+".components", "unknown retained Network release")
		}
		want := selectedPaaSRuntimeLimits{MemoryLimit: "256m", MemoryReservation: "128m"}
		if components[0].Resources == nil || *components[0].Resources != want {
			return fail(ErrInvalidPlan, path+".components", "retained Network allocation differs from its frozen v2 recipe")
		}
		defaults := *owner.Resources
		components[0].Resources = &defaults
		return base.rendered(bundle, components, path)
	}
	return func(data []byte) (WorkloadBundleDescriptor, error) {
		descriptor, err := current(data)
		if err != nil {
			if prior, priorErr := retained.parse(data); priorErr == nil {
				return prior, nil
			}
		}
		return descriptor, err
	}
}

type AdguardHomeWorkloadBundleDescriptor = WorkloadBundleDescriptor

func ParseAdguardHomeWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return ParseWorkloadBundleByModule(adguardHomeWorkloadModuleID, data)
}

func init() {
	governedCustodyNodeRights[adguardHomeWorkloadModuleID] = governedEntrypointSecretFiles(map[string][]selectedPaaSSecretFile{"adguard-home": nil})
}
