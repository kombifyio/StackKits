package resolvedplan

import "fmt"

type reachabilityView struct {
	allowedAccessExposures []string
	routes                 map[string]routeReachabilityRule
}

type routeReachabilityRule struct {
	allowed              bool
	requiredRealizations []routeCapabilityRealizationRequirement
	allowedOriginKinds   []string
}

type routeCapabilityRealizationRequirement struct {
	capabilityRef string
	role          string
}

func parseReachabilityContract(contract map[string]any) (reachabilityView, error) {
	var result reachabilityView
	accessPolicies, err := objectField(contract, "definition.reachability", "accessPolicies")
	if err != nil {
		return result, err
	}
	result.allowedAccessExposures, err = stringListField(accessPolicies, "definition.reachability.accessPolicies", "allowedExposures", true)
	if err != nil {
		return result, err
	}
	if len(result.allowedAccessExposures) == 0 {
		return result, fail(ErrInvalidInput, "definition.reachability.accessPolicies.allowedExposures", "at least one access exposure is required")
	}

	routes, err := objectField(contract, "definition.reachability", "routes")
	if err != nil {
		return result, err
	}
	expectedExposures := []string{"local", "public", "remote-private"}
	actualExposures := sortedStringMapKeys(routes)
	if !equalStrings(actualExposures, expectedExposures) {
		return result, fail(ErrInvalidInput, "definition.reachability.routes", "expected exactly route rules %v, got %v", expectedExposures, actualExposures)
	}
	result.routes = make(map[string]routeReachabilityRule, len(expectedExposures))
	for _, exposure := range expectedExposures {
		path := "definition.reachability.routes." + exposure
		rawRule, err := objectField(routes, "definition.reachability.routes", exposure)
		if err != nil {
			return result, err
		}
		rule := routeReachabilityRule{}
		if rule.allowed, err = requiredBoolField(rawRule, path, "allowed"); err != nil {
			return result, err
		}
		rawRequirements, err := objectListField(rawRule, path, "requiredRealizations")
		if err != nil {
			return result, err
		}
		seenCapabilities := map[string]struct{}{}
		seenRoles := map[string]struct{}{}
		for index, rawRequirement := range rawRequirements {
			requirementPath := fmt.Sprintf("%s.requiredRealizations[%d]", path, index)
			capabilityRef, err := stringField(rawRequirement, requirementPath, "capabilityRef")
			if err != nil {
				return result, err
			}
			role, err := stringField(rawRequirement, requirementPath, "role")
			if err != nil {
				return result, err
			}
			if !contains([]string{"access", "transport", "edge", "egress"}, role) {
				return result, fail(ErrInvalidInput, requirementPath+".role", "unsupported route realization role %q", role)
			}
			if _, duplicate := seenCapabilities[capabilityRef]; duplicate {
				return result, fail(ErrInvalidInput, requirementPath+".capabilityRef", "route capability realization %q is duplicated", capabilityRef)
			}
			if _, duplicate := seenRoles[role]; duplicate {
				return result, fail(ErrInvalidInput, requirementPath+".role", "route realization role %q is duplicated", role)
			}
			seenCapabilities[capabilityRef] = struct{}{}
			seenRoles[role] = struct{}{}
			rule.requiredRealizations = append(rule.requiredRealizations, routeCapabilityRealizationRequirement{capabilityRef: capabilityRef, role: role})
		}
		if rule.allowedOriginKinds, err = stringListField(rawRule, path, "allowedOriginKinds", true); err != nil {
			return result, err
		}
		if rule.allowed && len(rule.allowedOriginKinds) == 0 {
			return result, fail(ErrInvalidInput, path+".allowedOriginKinds", "an allowed route exposure requires at least one origin kind")
		}
		if exposure == "local" && len(rule.requiredRealizations) != 0 {
			return result, fail(ErrInvalidInput, path+".requiredRealizations", "local routes cannot declare capability realizations")
		}
		if exposure != "local" && rule.allowed && len(rule.requiredRealizations) == 0 {
			return result, fail(ErrInvalidInput, path+".requiredRealizations", "non-local routes require at least one capability realization")
		}
		if !rule.allowed && (len(rule.requiredRealizations) != 0 || len(rule.allowedOriginKinds) != 0) {
			return result, fail(ErrInvalidInput, path, "a denied route exposure cannot declare capabilities or origin kinds")
		}
		result.routes[exposure] = rule
	}
	return result, nil
}

func requiredBoolField(object map[string]any, path, name string) (bool, error) {
	if _, exists := object[name]; !exists {
		return false, fail(ErrInvalidInput, joinPath(path, name), "required boolean is missing")
	}
	return boolFieldDefault(object, path, name, false)
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
