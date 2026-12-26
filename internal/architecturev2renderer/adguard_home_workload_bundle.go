package architecturev2renderer

import (
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

const adguardHomeWorkloadRendererSchema = "stackkit.workload-bundle/v3|AdguardHomeWorkloadBundle|application-adapter|compute-profile:module-compute-profile-v1|allocation:cpu-ram-only|dns-policy:private-selected-clients-v1|dns-rate:20-unchanged|dns-port:53535-opt-in|dhcp:off|querylog:off|owner:bcrypt-file|startup:sha256:b4994455865c0ccd2e9a7ecdf720713c4e2ba61132e156dc72e7c61003899427"

func validateAdguardHomeRuntimeComponents(components []selectedPaaSRuntimeComponent, profile json.RawMessage, path string) ([]selectedPaaSRuntimeComponent, error) {
	limits, err := adguardHomeSelectedLimits(profile)
	if err != nil {
		return nil, wrap(ErrInvalidPlan, path, "validate the selected Network allocation", err)
	}
	command, err := pinnedStringListReadOnly(adguardHomeCommandJSON)
	if err != nil {
		return nil, fail(ErrInvalidPlan, path, "AdguardHome pinned command is unavailable")
	}
	if len(components) != 1 || !validAdguardHomeEnvironment(components[0].Environment) {
		return nil, fail(ErrInvalidPlan, path, "AdguardHome runtime graph differs from the closed "+adguardHomeRelease+" contract")
	}
	if _, _, err := parseLANRights(components[0], adguardHomeWorkloadModuleID, fmt.Sprintf("%s[0]", path)); err != nil {
		return nil, err
	}
	want := selectedPaaSRuntimeComponent{
		ID: "adguard-home", Role: "application", Lifecycle: "daemon", Egress: true,
		Image:             selectedPaaSRuntimeImage{Ref: adguardHomeImageRef, Digest: adguardHomeImageDigest},
		NetworkRefs:       []string{"adguard-home-internal"},
		Entrypoint:        []string{"/bin/sh"},
		Command:           command,
		Environment:       components[0].Environment,
		SecretEnvironment: map[string]string{"STACKKITS_OWNER_HASH_FILE": "owner-password"},
		LANListeners:      components[0].LANListeners,
		Volumes: []selectedPaaSRuntimeVolume{
			governedVolume("config", "/opt/adguardhome/conf", true),
			governedVolume("work", "/opt/adguardhome/work", false),
		},
		Health:    selectedPaaSRuntimeHealth{Kind: "http", Path: "/login.html", Port: 8080},
		Resources: limits,
	}
	if err := (governedComponentGraph{
		moduleID: adguardHomeWorkloadModuleID, name: "AdguardHome", release: adguardHomeRelease,
		forbidAccelerator: true,
		components:        []selectedPaaSRuntimeComponent{want},
	}).validate(components, path); err != nil {
		return nil, err
	}
	return components, nil
}

func validAdguardHomeEnvironment(environment map[string]string) bool {
	if len(environment) != 3 {
		return false
	}
	policy, config, err := adguardHomePolicyConfiguration([]byte(environment["STACKKITS_DNS_POLICY"]), environment["STACKKITS_DOMAIN"], "adguardHome.environment")
	return err == nil && policy == environment["STACKKITS_DNS_POLICY"] && config == environment["STACKKITS_DNS_CONFIG_JSON"]
}

// The upstream configuration remains application-owned behavior. StackKits
// supplies the exact explicit baseline at each activation; DHCP and log custody
// are never inferred from the home network or an observed client.
type AdguardHomeDNSPolicy struct {
	SelectedClients []string `json:"selectedClients"`
	LocalResolver   string   `json:"localResolver"`
	BlockedDomains  []string `json:"blockedDomains"`
}

var adguardHomeDomainPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)+$`)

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

const (
	adguardHomeWorkloadModuleID   = "stackkits-adguard-home-runtime"
	adguardHomeWorkloadAPIVersion = "stackkit.workload-bundle/v3"
)

// adguardHomeWorkload admits the component graph in its materialized form:
// the DNS policy and the local zone set the environment, the compute profile
// the resources and the owner settings the LAN listeners.
func adguardHomeWorkload() governedWorkload {
	return governedWorkload{
		kind: "AdguardHomeWorkloadBundle", name: "AdguardHome", slug: "adguard-home", workloadRef: "network",
		release: adguardHomeRelease, imageRef: adguardHomeImageRef, imageDigest: adguardHomeImageDigest, schema: adguardHomeWorkloadRendererSchema,
		apiVersion: adguardHomeWorkloadAPIVersion, earlierAPIVersion: "stackkit.workload-bundle/v2",
		endpoint:    governedWorkloadEndpoint{port: 8080, dataClasses: []string{"personal"}, protocols: []string{"https"}},
		secretSlots: []string{"owner-password"},
		inputs:      governedProfileInputs("lan-listener", "dns-policy"),
		components:  func([]selectedPaaSRuntimeComponent, string) error { return nil },
		materialize: func(unit RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
			for index := range bundle.Components {
				if err := validateDeclaredLANRights(adguardHomeWorkloadModuleID, bundle.Components[index], path+".runtime.components"); err != nil {
					return err
				}
				if err := materializeLANRights(&bundle.Components[index], inputs.settings, path+".inputs"); err != nil {
					return err
				}
			}
			domain, ok := unit.NetworkDomainBase()
			if !ok {
				return fail(ErrInvalidPlan, path, "Network requires the existing resolved local zone")
			}
			policy, config, err := adguardHomePolicyConfiguration(inputs.settings["dns-policy"], domain, path)
			if err != nil {
				return err
			}
			for index := range bundle.Components {
				bundle.Components[index].Environment = map[string]string{"STACKKITS_DNS_POLICY": policy, "STACKKITS_DOMAIN": domain, "STACKKITS_DNS_CONFIG_JSON": config}
				limits, _, err := computeProfileLimits(inputs.computeProfile, adguardHomeWorkloadModuleID)
				if err != nil {
					return err
				}
				bundle.Components[index].Resources = limits
			}
			if _, err := validateAdguardHomeRuntimeComponents(bundle.Components, inputs.computeProfile, path+".runtime.components"); err != nil {
				return err
			}
			bundle.ComputeProfile = inputs.computeProfile
			return nil
		},
		rendered: func(bundle *selectedPaaSWorkloadBundle, _ []selectedPaaSRuntimeComponent, path string) error {
			for index, component := range bundle.Components {
				if _, _, err := parseLANRights(component, adguardHomeWorkloadModuleID, fmt.Sprintf("%s.components[%d]", path, index)); err != nil {
					return err
				}
			}
			legacy := bundle.APIVersion == "stackkit.workload-bundle/v2"
			if legacy && len(bundle.ComputeProfile) != 0 {
				return fail(ErrInvalidPlan, path+".computeProfile", "retained v2 Network bundles cannot carry a v3 profile")
			}
			if !legacy && len(bundle.ComputeProfile) == 0 {
				return fail(ErrInvalidPlan, path+".computeProfile", "Network allocation requires its selected compiler-bound profile")
			}
			if _, err := validateAdguardHomeRuntimeComponents(bundle.Components, bundle.ComputeProfile, path+".components"); err != nil {
				return err
			}
			bundle.ComputeProfile = nil
			return nil
		},
		describe: func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			descriptor.OwnerPasswordRef = bundle.SecretRefs["owner-password"]
			// The closed reader has already validated and canonicalized this policy.
			// Setup observes this same intent rather than accepting another policy file.
			_ = json.Unmarshal([]byte(bundle.Components[0].Environment["STACKKITS_DNS_POLICY"]), &descriptor.DNSPolicy)
			descriptor.LocalDomain = bundle.Components[0].Environment["STACKKITS_DOMAIN"]
		},
	}.closed()
}

type AdguardHomeWorkloadBundleDescriptor = WorkloadBundleDescriptor

func ParseAdguardHomeWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return adguardHomeWorkload().parse(data)
}

func init() {
	governedCustodyNodeRights[adguardHomeWorkloadModuleID] = governedEntrypointSecretFiles(map[string][]selectedPaaSSecretFile{"adguard-home": nil})
	registerGovernedApplication(adguardHomeWorkload)
}
