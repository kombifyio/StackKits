package resolvedplan

import "fmt"

// validateBridgeFlowEndpointReachability prevents a cross-site allow flow from
// widening a catalog endpoint's reachability. Private policy flows require an
// explicit remote-private exposure and the origin protocol as an allowed
// ingress protocol. A public-only endpoint is reachable only through an exact,
// already validated publication whose listener protocol is independently
// governed by the endpoint contract.
func validateBridgeFlowEndpointReachability(flows []map[string]any, publications []any, endpointIndex resolvedServiceEndpointIndex, authoritySiteRef string, nodeSites map[string]string) error {
	for index, flow := range flows {
		flowPath := fmt.Sprintf("bridge.policy.allowedFlows[%d]", index)
		serviceRef, err := stringField(flow, flowPath, "serviceRef")
		if err != nil {
			return err
		}
		endpoint, err := resolvePublicationServiceEndpoint(endpointIndex, serviceRef, authoritySiteRef, nodeSites, flowPath)
		if err != nil {
			return err
		}
		protocol, err := stringField(flow, flowPath, "protocol")
		if err != nil {
			return err
		}
		if contains(endpoint.allowedExposures, "remote-private") && contains(endpoint.allowedIngressProtocols, protocol) {
			continue
		}
		if !contains(endpoint.allowedExposures, "public") {
			return fail(ErrContractConflict, flowPath+".serviceRef", "cross-site service %q allows neither governed remote-private ingress for %q nor public publication", serviceRef, protocol)
		}
		matched := false
		for publicationIndex, rawPublication := range publications {
			publication, err := asObject(rawPublication, fmt.Sprintf("bridge.publications[%d]", publicationIndex))
			if err != nil {
				return err
			}
			exact, err := bridgeFlowMatchesResolvedPublication(flow, publication, endpoint, flowPath)
			if err != nil {
				return err
			}
			if exact {
				matched = true
				break
			}
		}
		if !matched {
			return fail(ErrContractConflict, flowPath+".serviceRef", "public-only cross-site service %q requires an exact validated publication", serviceRef)
		}
	}
	return nil
}

func bridgeFlowMatchesResolvedPublication(flow, publication map[string]any, endpoint resolvedServiceEndpoint, flowPath string) (bool, error) {
	fromSiteRef, err := stringField(flow, flowPath, "fromSiteRef")
	if err != nil {
		return false, err
	}
	toSiteRef, err := stringField(flow, flowPath, "toSiteRef")
	if err != nil {
		return false, err
	}
	serviceRef, err := stringField(flow, flowPath, "serviceRef")
	if err != nil {
		return false, err
	}
	if publication["edgeSiteRef"] != fromSiteRef || publication["sourceSiteRef"] != toSiteRef || publication["serviceRef"] != serviceRef ||
		publication["moduleRef"] != endpoint.moduleRef || publication["unitRef"] != endpoint.unitRef || publication["dataBindingRef"] != endpoint.data.bindingRef {
		return false, nil
	}
	protocol, err := stringField(flow, flowPath, "protocol")
	if err != nil {
		return false, err
	}
	ports, err := bridgePortListField(flow, flowPath)
	if err != nil {
		return false, err
	}
	if publication["upstreamProtocol"] != protocol || len(ports) != 1 || publication["targetPort"] != ports[0] {
		return false, nil
	}
	if protocol != "http" && protocol != "https" {
		return true, nil
	}
	methods, err := stringListField(flow, flowPath, "methods", true)
	if err != nil {
		return false, err
	}
	access, err := objectField(publication, "bridge.publications", "access")
	if err != nil {
		return false, err
	}
	allowedMethods, err := stringListField(access, "bridge.publications.access", "allowedMethods", true)
	if err != nil {
		return false, err
	}
	return equalSortedStrings(methods, allowedMethods), nil
}

//nolint:gocyclo // Flow matching intentionally checks the complete publication tuple and rejects partial or widened matches.
func validatePublicationBackendFlow(flows []map[string]any, publication map[string]any, endpoint resolvedServiceEndpoint, allowedMethods []string, path string) error {
	sourceSiteRef, err := stringField(publication, path, "sourceSiteRef")
	if err != nil {
		return err
	}
	edgeSiteRef, err := stringField(publication, path, "edgeSiteRef")
	if err != nil {
		return err
	}
	matchedIndex := -1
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
		serviceRef, err := stringField(flow, flowPath, "serviceRef")
		if err != nil {
			return err
		}
		if fromSiteRef != edgeSiteRef || toSiteRef != sourceSiteRef || serviceRef != endpoint.serviceRef {
			continue
		}
		protocol, err := stringField(flow, flowPath, "protocol")
		if err != nil {
			return err
		}
		ports, err := bridgePortListField(flow, flowPath)
		if err != nil {
			return err
		}
		classes, err := stringListField(flow, flowPath, "dataClasses", true)
		if err != nil {
			return err
		}
		if protocol != endpoint.upstreamProtocol || len(ports) != 1 || ports[0] != endpoint.targetPort || !equalSortedStrings(classes, endpoint.data.requiredClasses) {
			continue
		}
		if protocol == "http" || protocol == "https" {
			methods, err := stringListField(flow, flowPath, "methods", true)
			if err != nil {
				return err
			}
			if !equalSortedStrings(methods, allowedMethods) {
				continue
			}
		}
		if matchedIndex == -1 {
			matchedIndex = index
		}
	}
	if matchedIndex == -1 {
		return fail(ErrContractConflict, path+".serviceRef", "published service %q requires at least one exact edge-to-origin flow for %s/%d, access methods, and data classes %v; got none", endpoint.serviceRef, endpoint.upstreamProtocol, endpoint.targetPort, endpoint.data.requiredClasses)
	}
	return nil
}
