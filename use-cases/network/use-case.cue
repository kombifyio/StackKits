package network

import "github.com/kombifyio/stackkits/foundation"

Package: foundation.#UseCasePackage & {
	metadata: {name: "network", useCaseRef: "network", displayName: "DNS Filtering (Platform)", version: "0.2.0", layer: "platform", category: "network", lifecycle: "experimental", description: foundation.PlatformCatalog.entries["dns-filter"].description}
	tools: pihole: {moduleSlug: "pihole", role: "primary", required: false, rationale: "Choose Pi-hole for its web-managed DNS filter lists on a trusted LAN. DHCP remains off.", capabilities: ["dns-filtering", "filter-lists"]}
	selection:             {role: "optional", defaultTool: {moduleSlug: "adguard-home", role: "primary", required: true, rationale: "AdGuard Home owns filtering; the existing kit resolver owns local names.", capabilities: ["dns-filtering", "selected-client-dns"]}, alternatives: [tools.pihole]}
	defaultRuntimeProfile: "home-dns-filter"
	runtimeProfiles: "home-dns-filter": {displayName: "Selected-client DNS filter", description: "A private-client filter beside the existing local DNS resolver.", realization: "oss", placementModes: ["local-only", "standard"], managedServerlessEligible: false, requiresControlPlane: false, requiresLocalBridge: false, notes: ["Clients or an explicit router rule must address DNS port 53535. LAN publication is opt-in; no DHCP, router change, mesh or resolver takeover occurs. Edit AdGuard Home client policy in the StackSpec or manage Pi-hole lists in the private dashboard. Query logging stays off."]}
	computeTiers: {
		low:      {included: true, moduleSlug: "adguard-home", functions: ["dns-filtering", "selected-client-dns"], load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}, notes: ["Same DNS/setup recipe; smaller policy allocation. Physical small-device acceptance remains pending."]}
		standard: {included: true, moduleSlug: "adguard-home", functions: ["dns-filtering", "selected-client-dns"], load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}, notes: ["Existing standard RAM allocation; CPU envelope is explicit. Measurements and policy are distinct."]}
		high:     {included: true, moduleSlug: "adguard-home", functions: ["dns-filtering", "selected-client-dns"], load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}, notes: ["Same DNS/setup recipe; larger policy allocation. No measured high benefit or full V1 support is inferred."]}
	}
	tools: "adguard-home": {moduleSlug: "adguard-home", role: "primary", required: true, rationale: "Digest-pinned upstream application with explicit private clients, node-custodied owner and no query retention.", capabilities: ["dns-filtering", "selected-client-dns"]}
	lifecycle: foundation.#StandardUseCaseLifecycle & {stages: setup: {}}
	evidence:  {healthChecks: ["adguard-home-http"], required: ["route", "runtime-owner", "removal"]}
	setup:     {defaultPolicy: "on_demand", drops: [{name: "adguard-home-policy-check", policy: "on_demand", description: "Verify installed selected-client filtering and local resolver through the existing custodied owner API. No policy change or client DNS reachability claim."}, {name: "pihole-filter-lists-check", policy: "on_demand", description: "Verify the installed Pi-hole owner login and read back its filter, resolver and DHCP policy through supported Pi-hole v6 endpoints. No policy change and no client DNS reachability claim."}]}
	agentSurface: {
		productAlternatives: ["adguard-home", "pihole"]
		equipPolicy:         "on-generate"
		lifecycleMcp:        {}
		productMcps:         []
		apis:                [{alternatives: ["adguard-home"], id: "adguard-home", protocol: "rest", purpose: "Observe the upstream DNS filter using the existing custodied owner.", auth: "custodied-owner-login"}, {alternatives: ["pihole"], id: "pihole", protocol: "rest", purpose: "Verify filtering, privacy and DHCP settings with the custodied Pi-hole administrator.", auth: "custodied-owner-login"}]
		skills:              [{id: "filter-lists", audience: "stack-operator", source: "stackkits", path: "use-cases/network/agent/filter-lists/SKILL.md", alternatives: ["pihole"]}, {id: "dns-policy", audience: "stack-operator", source: "stackkits", alternatives: ["adguard-home"], path: "use-cases/network/agent/dns-policy/SKILL.md"}]
		cliHelpers:          []
		configBaseline:      {status: "omitted", reason: "Each backend checks its own policy through the installed administrator account."}
	}
}
