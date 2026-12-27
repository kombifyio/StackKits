package resolvedplan

import "fmt"

// validateBridgePolicyFlows keeps every policy-only/private flow inside the
// closed site, data, protocol, method, port, and workload-identity contract.
// A flow does not need a public publication; publication matching is a
// separate, stricter edge-to-origin check below.
//
//nolint:gocyclo // Flow admission is the atomic cross-product of endpoint identity, selector, locality, reachability, and data-policy constraints.
func validateBridgePolicyFlows(flows []map[string]any, selectedSiteRefs, peerSiteRefs []string, endpointIndex resolvedServiceEndpointIndex, authoritySiteRef string, nodeSites map[string]string, data map[string]any) error {
	selectedSites := make(map[string]struct{}, len(selectedSiteRefs))
	for _, siteRef := range selectedSiteRefs {
		if _, duplicate := selectedSites[siteRef]; duplicate {
			return fail(ErrContractConflict, "sites", "duplicate selected site %q", siteRef)
		}
		selectedSites[siteRef] = struct{}{}
	}
	sites := make(map[string]struct{}, len(peerSiteRefs))
	for _, siteRef := range peerSiteRefs {
		if _, duplicate := sites[siteRef]; duplicate {
			return fail(ErrContractConflict, "bridge.overlay.peerSiteRefs", "duplicate peer site %q", siteRef)
		}
		if _, selected := selectedSites[siteRef]; !selected {
			return fail(ErrUnresolvedPlacement, "bridge.overlay.peerSiteRefs", "peer site %q is not selected", siteRef)
		}
		sites[siteRef] = struct{}{}
	}
	if len(flows) == 0 {
		return nil
	}
	bindings, err := objectField(data, "data", "bindings")
	if err != nil {
		return err
	}
	allowedMethods := []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}
	allowedClasses := []string{"public", "internal", "personal", "sensitive", "secret"}
	for index, flow := range flows {
		flowPath := fmt.Sprintf("bridge.policy.allowedFlows[%d]", index)
		fromSiteRef, err := stringField(flow, flowPath, "fromSiteRef")
		if err != nil {
			return err
		}
		toSiteRef, err := stringField(flow, flowPath, "toSiteRef")
		if err != nil {
			return err
		}
		if fromSiteRef == toSiteRef {
			return fail(ErrContractConflict, flowPath, "cross-site flow endpoints must be distinct")
		}
		if _, exists := sites[fromSiteRef]; !exists {
			return fail(ErrUnresolvedPlacement, flowPath+".fromSiteRef", "flow source site %q is not selected", fromSiteRef)
		}
		if _, exists := sites[toSiteRef]; !exists {
			return fail(ErrUnresolvedPlacement, flowPath+".toSiteRef", "flow destination site %q is not selected", toSiteRef)
		}
		serviceRef, err := stringField(flow, flowPath, "serviceRef")
		if err != nil {
			return err
		}
		endpoint, err := resolvePublicationServiceEndpoint(endpointIndex, serviceRef, authoritySiteRef, nodeSites, flowPath)
		if err != nil {
			return err
		}
		if len(endpoint.siteRefs) != 1 || endpoint.siteRefs[0] != toSiteRef {
			return fail(ErrUnresolvedPlacement, flowPath+".toSiteRef", "flow destination %q is not the catalog-owned service origin %v", toSiteRef, endpoint.siteRefs)
		}
		if endpoint.data == nil || endpoint.data.bindingRef != serviceRef {
			return fail(ErrContractConflict, flowPath+".serviceRef", "cross-site service %q requires a same-key catalog data contract", serviceRef)
		}
		if err := validateServiceEndpointData(endpoint, data, "data", flowPath); err != nil {
			return err
		}
		rawBinding, exists := bindings[serviceRef]
		if !exists {
			return fail(ErrContractConflict, flowPath+".serviceRef", "flow service %q has no governed data binding", serviceRef)
		}
		binding, ok := rawBinding.(map[string]any)
		if !ok {
			return fail(ErrInvalidInput, "data.bindings."+serviceRef, "must be an object")
		}
		bindingClasses, err := stringListField(binding, "data.bindings."+serviceRef, "classes", true)
		if err != nil {
			return err
		}
		serviceIdentityRequired, err := boolFieldDefault(flow, flowPath, "serviceIdentityRequired", false)
		if err != nil {
			return err
		}
		if !serviceIdentityRequired {
			return fail(ErrContractConflict, flowPath+".serviceIdentityRequired", "cross-site flows require workload identity")
		}
		protocol, err := stringField(flow, flowPath, "protocol")
		if err != nil {
			return err
		}
		if !contains([]string{"tcp", "udp", "http", "https"}, protocol) {
			return fail(ErrContractConflict, flowPath+".protocol", "unsupported cross-site protocol %q", protocol)
		}
		if protocol != endpoint.upstreamProtocol {
			return fail(ErrContractConflict, flowPath+".protocol", "flow protocol %q differs from catalog endpoint %q", protocol, endpoint.upstreamProtocol)
		}
		ports, err := bridgePortListField(flow, flowPath)
		if err != nil {
			return err
		}
		seenPorts := make(map[int]struct{}, len(ports))
		for portIndex, port := range ports {
			if port < 1 || port > 65535 {
				return fail(ErrContractConflict, fmt.Sprintf("%s.ports[%d]", flowPath, portIndex), "port %d is outside 1..65535", port)
			}
			if _, duplicate := seenPorts[port]; duplicate {
				return fail(ErrContractConflict, fmt.Sprintf("%s.ports[%d]", flowPath, portIndex), "duplicate port %d", port)
			}
			seenPorts[port] = struct{}{}
		}
		if len(ports) != 1 || ports[0] != endpoint.targetPort {
			return fail(ErrContractConflict, flowPath+".ports", "flow ports must exactly bind catalog target port %d", endpoint.targetPort)
		}
		methodsRaw, methodsPresent := flow["methods"]
		if protocol == "http" || protocol == "https" {
			methods, err := stringListField(flow, flowPath, "methods", true)
			if err != nil {
				return err
			}
			if err := validateClosedStringSet(methods, allowedMethods, flowPath+".methods"); err != nil {
				return err
			}
		} else if methodsPresent {
			return fail(ErrContractConflict, flowPath+".methods", "TCP and UDP flows cannot declare HTTP methods, got %v", methodsRaw)
		}
		classes, err := stringListField(flow, flowPath, "dataClasses", true)
		if err != nil {
			return err
		}
		if err := validateClosedStringSet(classes, allowedClasses, flowPath+".dataClasses"); err != nil {
			return err
		}
		if !equalSortedStrings(classes, endpoint.data.requiredClasses) {
			return fail(ErrContractConflict, flowPath+".dataClasses", "flow data classes must exactly bind catalog endpoint classes %v", endpoint.data.requiredClasses)
		}
		for _, dataClass := range classes {
			if !contains(bindingClasses, dataClass) {
				return fail(ErrContractConflict, flowPath+".dataClasses", "data class %q is not governed by binding %q", dataClass, serviceRef)
			}
		}
	}
	return nil
}

func validateClosedStringSet(values, allowed []string, path string) error {
	seen := make(map[string]struct{}, len(values))
	for index, value := range values {
		if !contains(allowed, value) {
			return fail(ErrContractConflict, fmt.Sprintf("%s[%d]", path, index), "unsupported value %q", value)
		}
		if _, duplicate := seen[value]; duplicate {
			return fail(ErrContractConflict, fmt.Sprintf("%s[%d]", path, index), "duplicate value %q", value)
		}
		seen[value] = struct{}{}
	}
	return nil
}

func bridgePortListField(object map[string]any, path string) ([]int, error) {
	raw, exists := object["ports"]
	if !exists {
		return nil, fail(ErrInvalidInput, path+".ports", "field is required")
	}
	values, ok := raw.([]any)
	if !ok || len(values) == 0 {
		return nil, fail(ErrInvalidInput, path+".ports", "must be a non-empty array")
	}
	result := make([]int, 0, len(values))
	for index, value := range values {
		port, err := intField(map[string]any{"value": value}, fmt.Sprintf("%s.ports[%d]", path, index), "value")
		if err != nil {
			return nil, err
		}
		result = append(result, port)
	}
	return result, nil
}

func equalSortedStrings(left, right []string) bool {
	left = sortStringsUnique(left)
	right = sortStringsUnique(right)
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
