package resolvedplan

import (
	"fmt"
	"sort"
)

func projectPublicRouteList(value any, path string, withProbe, withAuthority bool) ([]any, error) {
	raw, ok := value.([]any)
	if !ok {
		return nil, fail(ErrInvalidInput, path, "expected route list, got %T", value)
	}
	result := make([]any, 0, len(raw))
	for index, item := range raw {
		route, err := asObject(item, fmt.Sprintf("%s[%d]", path, index))
		if err != nil {
			return nil, err
		}
		pool, err := objectField(route, fmt.Sprintf("%s[%d]", path, index), "backendPool")
		if err != nil {
			return nil, err
		}
		var probe map[string]any
		if withProbe {
			rawProbe, err := objectField(route, fmt.Sprintf("%s[%d]", path, index), "healthProbe")
			if err != nil {
				return nil, err
			}
			probe, err = projectPublicRouteHealthProbe(rawProbe, route, pool, fmt.Sprintf("%s[%d].healthProbe", path, index), true)
			if err != nil {
				return nil, err
			}
		}
		projected, err := projectPublicRoute(route, pool, probe, fmt.Sprintf("%s[%d]", path, index), withAuthority)
		if err != nil {
			return nil, err
		}
		result = append(result, projected)
	}
	sortPublicRouteProjectionByID(result)
	return result, nil
}

func projectPublicRouteListFromNetwork(network, gates map[string]any, path string, withProbe, withAuthority bool) ([]any, error) {
	routes, err := objectListField(network, path, "routes")
	if err != nil {
		return nil, err
	}
	pools, err := objectListField(network, path, "backendPools")
	if err != nil {
		return nil, err
	}
	poolsByID := make(map[string]map[string]any, len(pools))
	for index, pool := range pools {
		poolID, err := stringField(pool, fmt.Sprintf("%s.backendPools[%d]", path, index), "id")
		if err != nil {
			return nil, err
		}
		poolsByID[poolID] = pool
	}
	healthByID := map[string]map[string]any{}
	if withProbe {
		if gates == nil {
			return nil, fail(ErrInvalidInput, "resolvedPlan.gates", "route health gates are unavailable for v3 projection")
		}
		health, err := objectListField(gates, "resolvedPlan.gates", "health")
		if err != nil {
			return nil, err
		}
		for index, gate := range health {
			gateID, err := stringField(gate, fmt.Sprintf("resolvedPlan.gates.health[%d]", index), "id")
			if err != nil {
				return nil, err
			}
			healthByID[gateID] = gate
		}
	}
	result := make([]any, 0, len(routes))
	for index, route := range routes {
		routePath := fmt.Sprintf("%s.routes[%d]", path, index)
		poolRef, err := stringField(route, routePath, "backendPoolRef")
		if err != nil {
			return nil, err
		}
		pool, exists := poolsByID[poolRef]
		if !exists {
			return nil, fail(ErrContractConflict, routePath+".backendPoolRef", "backend pool %q does not exist", poolRef)
		}
		var probe map[string]any
		if withProbe {
			healthRef, err := stringField(route, routePath, "healthGateRef")
			if err != nil {
				return nil, err
			}
			healthGate, exists := healthByID[healthRef]
			if !exists {
				return nil, fail(ErrContractConflict, routePath+".healthGateRef", "health gate %q does not exist", healthRef)
			}
			probe, err = projectPublicRouteHealthProbe(healthGate, route, pool, routePath+".healthProbe", false)
			if err != nil {
				return nil, err
			}
		}
		projected, err := projectPublicRoute(route, pool, probe, routePath, withAuthority)
		if err != nil {
			return nil, err
		}
		result = append(result, projected)
	}
	sortPublicRouteProjectionByID(result)
	return result, nil
}

// sortPublicRouteProjectionByID makes each pre-normalization projection stable.
// CUE canonicalization may later reorder set-semantic routes by their complete
// serialized value, so downstream renderers enforce identity uniqueness rather
// than treating this intermediate order as a contract.
func sortPublicRouteProjectionByID(routes []any) {
	sort.Slice(routes, func(i, j int) bool {
		return routes[i].(map[string]any)["id"].(string) < routes[j].(map[string]any)["id"].(string)
	})
}

func projectPublicRoute(route, pool, probe map[string]any, path string, withAuthority bool) (map[string]any, error) {
	result := map[string]any{}
	for _, field := range []string{"id", "serviceRef", "moduleRef", "exposure", "protocol", "upstreamProtocol", "healthGateRef", "backendPoolRef"} {
		value, err := stringField(route, path, field)
		if err != nil {
			return nil, err
		}
		result[field] = value
	}
	selector, hasSelector, err := optionalStringField(route, path, "originSelector")
	if err != nil {
		return nil, err
	}
	if !hasSelector {
		return nil, fail(ErrInvalidInput, path+".originSelector", "current route selector is missing")
	}
	if !contains([]string{"single-site", "control-authority-site", "multi-zone", "edge-pool"}, selector) {
		return nil, fail(ErrInvalidInput, path+".originSelector", "unsupported selector %q", selector)
	}
	result["originSelector"] = selector
	sites, err := stringListField(route, path, "originSiteRefs", true)
	if err != nil {
		return nil, err
	}
	result["originSiteRefs"] = stringSliceAny(sortStringsUnique(sites))
	originSiteRef, hasOriginSiteRef, err := optionalStringField(route, path, "originSiteRef")
	if err != nil {
		return nil, err
	}
	if selector == "single-site" || selector == "control-authority-site" {
		if !hasOriginSiteRef || len(sites) != 1 || originSiteRef != sites[0] {
			return nil, fail(ErrContractConflict, path+".originSiteRef", "single-Site selector requires one exact origin Site")
		}
		if _, exists := route["originSelection"]; exists {
			return nil, fail(ErrContractConflict, path+".originSelection", "single-Site selector forbids an origin selection policy")
		}
		result["originSiteRef"] = originSiteRef
	} else {
		if hasOriginSiteRef {
			return nil, fail(ErrContractConflict, path+".originSiteRef", "multi-Site selector forbids an invented primary Site")
		}
		selection, err := objectField(route, path, "originSelection")
		if err != nil {
			return nil, err
		}
		projectedSelection, err := projectPublicOriginSelection(selection, selector, sites, path+".originSelection")
		if err != nil {
			return nil, err
		}
		result["originSelection"] = projectedSelection
		if poolSelection, exists, err := optionalObjectField(pool, path+".backendPool", "originSelection"); err != nil {
			return nil, err
		} else if exists {
			equal, err := canonicalEqual(selection, poolSelection)
			if err != nil || !equal {
				return nil, fail(ErrContractConflict, path+".originSelection", "route and backend pool selection contracts differ")
			}
		}
	}
	for _, field := range []string{"port", "targetPort"} {
		value, err := intField(route, path, field)
		if err != nil {
			return nil, err
		}
		result[field] = value
	}
	ingressAuth, hasIngressAuth, err := optionalStringField(route, path, "ingressAuth")
	if err != nil {
		return nil, err
	}
	if !hasIngressAuth {
		ingressAuth = "native"
	}
	result["ingressAuth"] = ingressAuth
	for _, field := range []string{"host", "path", "coreModuleRef", "lanSignIn", "lanSignInZone"} {
		if value, exists, err := optionalStringField(route, path, field); err != nil {
			return nil, err
		} else if exists {
			result[field] = value
		}
	}
	// Every name of a multi-address service and its LAN sign-in marker reach
	// the renderers (TinyAuth ACLs, Access Gate, delivery routes, workload
	// bundles); dropping them would leave additional names ungated and bind a
	// gate-session host to TinyAuth (platform-ko3uj5 slices 2 and 3).
	if addresses, exists, err := projectPublicRouteAddresses(route, path); err != nil {
		return nil, err
	} else if exists {
		result["addresses"] = addresses
	}
	nodes, err := stringListField(route, path, "originNodeRefs", true)
	if err != nil {
		return nil, err
	}
	result["originNodeRefs"] = stringSliceAny(sortStringsUnique(nodes))
	publicPool, err := projectPublicBackendPool(pool, path+".backendPool")
	if err != nil {
		return nil, err
	}
	result["backendPool"] = publicPool
	if err := validatePublicRouteOriginSets(route, pool, path); err != nil {
		return nil, err
	}
	if probe != nil {
		result["healthProbe"] = probe
	}
	if withAuthority {
		authorities, err := projectPublicRouteCapabilityAuthorities(route, path)
		if err != nil {
			return nil, err
		}
		result["capabilityAuthorities"] = authorities
	}
	access, err := objectField(route, path, "access")
	if err != nil {
		return nil, err
	}
	result["access"], err = projectPublicRouteAccess(access, path+".access")
	if err != nil {
		return nil, err
	}
	tls, err := objectField(route, path, "tls")
	if err != nil {
		return nil, err
	}
	required, ok := tls["required"].(bool)
	if !ok {
		return nil, fail(ErrInvalidInput, path+".tls.required", "expected boolean")
	}
	mode, err := stringField(tls, path+".tls", "mode")
	if err != nil {
		return nil, err
	}
	publicTLS := map[string]any{"required": required, "mode": mode}
	if minVersion, exists, err := optionalStringField(tls, path+".tls", "minVersion"); err != nil {
		return nil, err
	} else if exists {
		publicTLS["minVersion"] = minVersion
	}
	for _, field := range []string{"profileRef", "issuerRef"} {
		if value, exists, err := optionalStringField(tls, path+".tls", field); err != nil {
			return nil, err
		} else if exists {
			publicTLS[field] = value
		}
	}
	if ownerCapabilityRef, exists, err := optionalStringField(tls, path+".tls", "ownerCapabilityRef"); err != nil {
		return nil, err
	} else if exists {
		publicTLS["ownerCapabilityRef"] = ownerCapabilityRef
	}
	result["tls"] = publicTLS
	return result, nil
}

func projectPublicRouteCapabilityAuthorities(route map[string]any, path string) ([]any, error) {
	requirements, err := routeCapabilityRequirementsFromProjection(route, path)
	if err != nil {
		return nil, err
	}
	seenRoles := make(map[string]struct{}, len(requirements))
	result := make([]any, 0, len(requirements))
	for _, requirement := range requirements {
		if requirement.role != "access" && requirement.role != "transport" && requirement.role != "edge" && requirement.role != "egress" {
			return nil, fail(ErrContractConflict, path+".capabilityRealizations", "unsupported route capability role %q", requirement.role)
		}
		if _, duplicate := seenRoles[requirement.role]; duplicate {
			return nil, fail(ErrContractConflict, path+".capabilityRealizations", "route capability role %q is duplicated", requirement.role)
		}
		seenRoles[requirement.role] = struct{}{}
		result = append(result, map[string]any{"capabilityRef": requirement.capabilityRef, "role": requirement.role})
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].(map[string]any)["capabilityRef"].(string) < result[j].(map[string]any)["capabilityRef"].(string)
	})
	return result, nil
}

func projectPublicRouteAccess(access map[string]any, path string) (map[string]any, error) {
	result := map[string]any{}
	for _, field := range []string{"exposure", "policyExposure", "authentication", "privilege", "policyRef"} {
		value, err := stringField(access, path, field)
		if err != nil {
			return nil, err
		}
		result[field] = value
	}
	for _, field := range []string{"enrolledDeviceRequired", "ownerStepUpRequired", "ownerRemoteOptIn", "appAccessAway", "defaultClosed"} {
		value, exists := access[field]
		boolean, ok := value.(bool)
		if !exists || !ok {
			return nil, fail(ErrInvalidInput, path+"."+field, "expected boolean")
		}
		result[field] = boolean
	}
	if audience, exists, err := resolveApplicationAudience(access, path); err != nil {
		return nil, err
	} else if exists {
		result["audience"] = audience
	}
	for _, field := range []string{"allowedSiteRefs", "allowedMethods"} {
		if _, exists := access[field]; !exists {
			continue
		}
		values, err := stringListField(access, path, field, false)
		if err != nil {
			return nil, err
		}
		result[field] = stringSliceAny(sortStringsUnique(values))
	}
	if limit, exists, err := optionalObjectField(access, path, "anonymousRateLimit"); err != nil {
		return nil, err
	} else if exists {
		projected := make(map[string]any, 2)
		for _, field := range []string{"requests", "windowSeconds"} {
			value, err := intField(limit, path+".anonymousRateLimit", field)
			if err != nil {
				return nil, err
			}
			if value < 1 {
				return nil, fail(ErrInvalidInput, path+".anonymousRateLimit."+field, "must be at least 1")
			}
			projected[field] = value
		}
		result["anonymousRateLimit"] = projected
	}
	return result, nil
}

// projectPublicRouteAddresses copies a route's compiler-normalized address list
// (#ServiceRouteAddressV1: primary first and equal to host) into the public
// route projection.
func projectPublicRouteAddresses(route map[string]any, path string) ([]any, bool, error) {
	raw, exists := route["addresses"]
	if !exists {
		return nil, false, nil
	}
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return nil, false, fail(ErrContractConflict, path+".addresses", "must list at least one address")
	}
	host, _ := route["host"].(string)
	projected := make([]any, 0, len(list))
	for index, entry := range list {
		address, ok := entry.(map[string]any)
		if !ok {
			return nil, false, fail(ErrContractConflict, path+".addresses", "every address is an object")
		}
		name, nameOK := address["host"].(string)
		primary, primaryOK := address["primary"].(bool)
		if !nameOK || !primaryOK || name == "" || primary != (index == 0) || (index == 0 && name != host) {
			return nil, false, fail(ErrContractConflict, path+".addresses", "the primary address is first and equals the route host")
		}
		projected = append(projected, map[string]any{"host": name, "primary": primary})
	}
	return projected, true, nil
}
