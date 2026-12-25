package architecturev2

import (
	"maps"
	"slices"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// ServeAwayFromHome gives the stored intent of a home that has a way in from
// outside what the same home gets when it is set up today: the remote reach
// capability, the vault's access rule and, for every application the Kit opens
// to its people, a route that answers away from home too. It reports whether
// anything changed.
//
// It acts once: an intent that has the capability is served away already, and
// whatever keeps an application at home there is somebody's choice. The caller
// knows that the home is reachable. A local-only homelab stays at home, and so
// does an application somebody narrowed or announces on the home network, or
// whose access policy is one of keptHome: the Owner decided about it.
func (s *Service) ServeAwayFromHome(raw []byte, keptHome ...string) (StackSpecValidation, bool, error) {
	current, err := s.ValidateStackSpec(raw)
	if err != nil {
		return StackSpecValidation{}, false, err
	}
	spec, err := resolvedplan.DecodeDocument[map[string]any](current.CanonicalStackSpec)
	if err != nil {
		return StackSpecValidation{}, false, err
	}
	definition := s.authority.definitions[current.KitProfile]
	capabilities := initialAuthoringObject(spec, "capabilities")
	offered, _ := definition["capabilities"].(map[string]any)
	domain, _ := nestedString(spec, "network", "domain", "base")
	if isLocalOnlySpec(spec, domain) ||
		slices.Contains(planStrings(capabilities["enable"]), PrivateRemoteAccessCapability) ||
		slices.Contains(planStrings(capabilities["disable"]), PrivateRemoteAccessCapability) ||
		(!nativeStringListContains(offered["required"], PrivateRemoteAccessCapability) &&
			!nativeStringListContains(offered["optional"], PrivateRemoteAccessCapability)) {
		return current, false, nil
	}
	if err := appendNestedStringList(spec, []string{PrivateRemoteAccessCapability}, "capabilities", "enable"); err != nil {
		return StackSpecValidation{}, false, err
	}
	access, _ := spec["access"].(map[string]any)
	routes, _ := spec["routes"].(map[string]any)
	// LAN discovery announces a route only while its access rule is local-only.
	discovery, _ := spec["lanDiscovery"].(map[string]any)
	announced := map[string]bool{}
	for _, ref := range planStrings(discovery["advertiseRouteRefs"]) {
		route, _ := routes[ref].(map[string]any)
		policyRef, _ := route["accessPolicyRef"].(string)
		announced[policyRef] = true
	}
	kitVault := kitAccessPolicy(definition, "vault")
	for policyRef, rawPolicy := range access {
		if policy, _ := rawPolicy.(map[string]any); !announced[policyRef] && !slices.Contains(keptHome, policyRef) {
			openHomeDefault(policy, kitVault, "human+device")
		}
	}
	for _, rawRoute := range routes {
		// Only a home site serves a local route, so this never meets a Cloud one.
		route, _ := rawRoute.(map[string]any)
		policyRef, _ := route["accessPolicyRef"].(string)
		policy, _ := access[policyRef].(map[string]any)
		moduleRef, _ := route["moduleRef"].(string)
		if route["exposure"] == "local" &&
			servesAwayFromHome(spec, moduleServiceEndpoint(catalogModule(s.authority.catalog, moduleRef), route["serviceRef"]), policy) {
			route["exposure"] = "remote-private"
		}
	}
	next, err := s.validateChangedIntent(spec)
	return next, err == nil, err
}

// LeaveLocalOnly gives the intent of a local-only homelab that has just moved
// to a public name the setup the same home gets at that name: no local-only
// placement and the Kit's access rules in place of the ones the Kit narrows
// for a local-only homelab. Its routes open with ServeAwayFromHome once the
// home has its way in. A full-local homelab stays local-only.
func (s *Service) LeaveLocalOnly(raw []byte) (StackSpecValidation, error) {
	current, err := s.ValidateStackSpec(raw)
	if err != nil {
		return StackSpecValidation{}, err
	}
	spec, err := resolvedplan.DecodeDocument[map[string]any](current.CanonicalStackSpec)
	if err != nil {
		return StackSpecValidation{}, err
	}
	if profile, _ := spec["dataProfile"].(string); profile == "full-local" {
		return current, nil
	}
	delete(spec, "placement")
	definition := s.authority.definitions[current.KitProfile]
	access, _ := spec["access"].(map[string]any)
	for _, rawPolicy := range access {
		policy, _ := rawPolicy.(map[string]any)
		openHomeDefault(policy, kitAccessPolicy(definition, "user"), "human")
		openHomeDefault(policy, kitAccessPolicy(definition, "vault"), "human+device")
	}
	return s.validateChangedIntent(spec)
}

// kitAccessPolicy is the Kit's access rule for a home application of one
// privilege.
func kitAccessPolicy(definition map[string]any, privilege string) map[string]any {
	authoring, _ := definition["authoring"].(map[string]any)
	contract, _ := authoring["selectedWorkloadAccess"].(map[string]any)
	policies, _ := contract["accessPolicies"].(map[string]any)
	policy, _ := policies[privilege].(map[string]any)
	return policy
}

// openHomeDefault replaces a stored access policy with the Kit's when the Kit
// opens that privilege away from home and the stored one is exactly what a Kit
// writes for a home that nobody reaches from outside. One field somebody set
// differently (an audience, methods, sites, a step-up) keeps it as it is.
func openHomeDefault(stored, kit map[string]any, authentication string) {
	if kit["exposure"] != "remote-private" || stored["privilege"] != kit["privilege"] ||
		stored["exposure"] != "local-only" || stored["authentication"] != authentication {
		return
	}
	written := map[string]any{
		"exposure": "local-only", "privilege": kit["privilege"], "authentication": authentication,
		"enrolledDeviceRequired": authentication == "human+device",
		"ownerStepUpRequired":    kit["privilege"] != "user",
		"ownerRemoteOptIn":       false, "appAccessAway": false,
	}
	for field, value := range stored {
		if expected, known := written[field]; !known || value != expected {
			return
		}
	}
	delete(stored, "enrolledDeviceRequired")
	maps.Copy(stored, kit)
}

// moduleServiceEndpoint is the endpoint a module declares for one service.
func moduleServiceEndpoint(module map[string]any, serviceRef any) map[string]any {
	units, _ := module["renderUnits"].([]any)
	for _, rawUnit := range units {
		unit, _ := rawUnit.(map[string]any)
		endpoints, _ := unit["serviceEndpoints"].([]any)
		for _, rawEndpoint := range endpoints {
			if endpoint, _ := rawEndpoint.(map[string]any); endpoint != nil && endpoint["serviceRef"] == serviceRef {
				return endpoint
			}
		}
	}
	return nil
}
