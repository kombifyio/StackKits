package resolvedplan

import "fmt"

// resolveBridgePlan turns caller intent into an executable publication
// projection. The public listener remains intent-owned; every backend field is
// reconstructed from the selected module service endpoint.
//
//nolint:gocyclo // Bridge realization atomically validates and derives every publication boundary before returning a plan.
func resolveBridgePlan(bridge map[string]any, modules []any, selectedSiteRefs []string, authoritySiteRef string, nodeSites map[string]string, data, access map[string]any, providers []any, catalogModules ...map[string]map[string]any) (map[string]any, error) {
	resolved, err := cloneObject(bridge, false)
	if err != nil {
		return nil, err
	}
	publications, err := objectListOptional(bridge, "publications")
	if err != nil {
		return nil, err
	}
	policy, err := objectField(bridge, "bridge", "policy")
	if err != nil {
		return nil, err
	}
	flows, err := objectListField(policy, "bridge.policy", "allowedFlows")
	if err != nil {
		return nil, err
	}
	overlay, err := objectField(bridge, "bridge", "overlay")
	if err != nil {
		return nil, err
	}
	resolvedOverlay, resolvedControl, err := resolveBridgeCatalogAuthority(bridge, providers)
	if err != nil {
		return nil, err
	}
	resolved["overlay"] = resolvedOverlay
	resolved["controlAgent"] = resolvedControl
	peerSiteRefs, err := stringListField(overlay, "bridge.overlay", "peerSiteRefs", true)
	if err != nil {
		return nil, err
	}
	endpointIndex, err := indexResolvedServiceEndpoints(modules)
	if err != nil {
		return nil, err
	}
	if len(catalogModules) > 1 {
		return nil, fail(ErrInvalidInput, "catalog.modules", "bridge resolution accepts at most one catalog module authority")
	}
	if len(catalogModules) == 1 {
		if err := bindServiceEndpointHealthContracts(endpointIndex, catalogModules[0]); err != nil {
			return nil, err
		}
	}
	if err := validateBridgePolicyFlows(flows, selectedSiteRefs, peerSiteRefs, endpointIndex, authoritySiteRef, nodeSites, data); err != nil {
		return nil, err
	}
	resolvedPublications := make([]any, 0, len(publications))
	for index, publication := range publications {
		path := fmt.Sprintf("bridge.publications[%d]", index)
		serviceRef, err := stringField(publication, path, "serviceRef")
		if err != nil {
			return nil, err
		}
		endpoint, err := resolvePublicationServiceEndpoint(endpointIndex, serviceRef, authoritySiteRef, nodeSites, path)
		if err != nil {
			return nil, err
		}
		sourceSiteRef, err := stringField(publication, path, "sourceSiteRef")
		if err != nil {
			return nil, err
		}
		if len(endpoint.siteRefs) != 1 || endpoint.siteRefs[0] != sourceSiteRef {
			return nil, fail(ErrUnresolvedPlacement, path+".sourceSiteRef", "publication source %q is not the catalog-owned service origin %v", sourceSiteRef, endpoint.siteRefs)
		}
		protocol, err := stringField(publication, path, "protocol")
		if err != nil {
			return nil, err
		}
		if !contains(endpoint.allowedIngressProtocols, protocol) || !contains(endpoint.allowedExposures, "public") {
			return nil, fail(ErrContractConflict, path+".serviceRef", "service endpoint %q does not allow %q public publication", serviceRef, protocol)
		}
		if endpoint.data == nil {
			return nil, fail(ErrContractConflict, path+".serviceRef", "published service endpoint %q must declare a governed data contract", serviceRef)
		}
		if endpoint.data.bindingRef != serviceRef {
			return nil, fail(ErrContractConflict, path+".serviceRef", "published service endpoint %q must bind the same data authority key, got %q", serviceRef, endpoint.data.bindingRef)
		}
		if err := validateServiceEndpointData(endpoint, data, "data", path); err != nil {
			return nil, err
		}
		auth, err := objectField(publication, path, "auth")
		if err != nil {
			return nil, err
		}
		authRequired, err := boolFieldDefault(auth, path+".auth", "required", false)
		if err != nil {
			return nil, err
		}
		if !authRequired {
			return nil, fail(ErrProfileMismatch, path+".auth.required", "public publication authentication must be required")
		}
		policyRef, err := stringField(auth, path+".auth", "policyRef")
		if err != nil {
			return nil, err
		}
		rawPolicy, exists := access[policyRef]
		if !exists {
			return nil, fail(ErrProfileMismatch, path+".auth.policyRef", "access policy %q does not exist", policyRef)
		}
		accessDecision, err := resolveAccessDecision(path+".auth.policyRef", "public", policyRef, rawPolicy)
		if err != nil {
			return nil, err
		}
		if err := validateServiceEndpointAccess(endpoint, accessDecision, path+".access"); err != nil {
			return nil, err
		}
		authentication, err := stringField(accessDecision, path+".access", "authentication")
		if err != nil {
			return nil, err
		}
		enrolledDeviceRequired, err := boolFieldDefault(accessDecision, path+".access", "enrolledDeviceRequired", false)
		if err != nil {
			return nil, err
		}
		if authentication != "human+device" || !enrolledDeviceRequired {
			return nil, fail(ErrProfileMismatch, path+".auth.policyRef", "every bridge publication requires human+device authentication and an enrolled device")
		}
		allowedMethods, err := stringListField(accessDecision, path+".access", "allowedMethods", true)
		if err != nil {
			return nil, fail(ErrProfileMismatch, path+".auth.policyRef", "public publication policy must declare a non-empty allowedMethods set")
		}
		if err := validatePublicationBackendFlow(flows, publication, endpoint, allowedMethods, path); err != nil {
			return nil, err
		}
		projection, err := cloneObject(publication, false)
		if err != nil {
			return nil, err
		}
		projection["moduleRef"] = endpoint.moduleRef
		projection["unitRef"] = endpoint.unitRef
		projection["originNodeRefs"] = stringSliceAny(endpoint.nodeRefs)
		projection["originInstanceRefs"] = stringSliceAny(endpoint.instanceRefs)
		originTargets := make([]any, 0, len(endpoint.instanceRefs))
		for _, instanceRef := range endpoint.instanceRefs {
			nodeRef := endpoint.instanceNodes[instanceRef]
			if nodeRef == "" {
				return nil, fail(ErrUnresolvedPlacement, path+".serviceRef", "service endpoint instance %q has no exact node custody", instanceRef)
			}
			originTargets = append(originTargets, map[string]any{"nodeRef": nodeRef, "instanceRef": instanceRef})
		}
		projection["originTargets"] = originTargets
		projection["upstreamProtocol"] = endpoint.upstreamProtocol
		projection["targetPort"] = endpoint.targetPort
		projection["healthGateRef"] = contractID("module-" + endpoint.moduleRef + "-" + endpoint.healthRef)
		if endpoint.healthContract != nil {
			healthProbe, err := buildPublicationHealthProbe(endpoint, path+".healthProbe")
			if err != nil {
				return nil, err
			}
			if healthProbe != nil {
				projection["healthProbe"] = healthProbe
			}
		}
		projection["dataBindingRef"] = endpoint.data.bindingRef
		projection["access"] = accessDecision
		resolvedPublications = append(resolvedPublications, projection)
	}
	if err := validateBridgeFlowEndpointReachability(flows, resolvedPublications, endpointIndex, authoritySiteRef, nodeSites); err != nil {
		return nil, err
	}
	resolved["publications"] = resolvedPublications
	return resolved, nil
}

func buildPublicationHealthProbe(endpoint resolvedServiceEndpoint, path string) (map[string]any, error) {
	healthPath := "modules." + endpoint.moduleRef + ".health." + endpoint.healthRef
	kind, err := stringField(endpoint.healthContract, healthPath, "kind")
	if err != nil {
		return nil, err
	}
	timeoutSeconds, err := intField(endpoint.healthContract, healthPath, "timeoutSeconds")
	if err != nil {
		return nil, err
	}
	contractPort, err := intField(endpoint.healthContract, healthPath, "port")
	if err != nil {
		return nil, err
	}
	if contractPort != endpoint.targetPort {
		return nil, fail(ErrContractConflict, healthPath+".port", "health port %d does not match publication target port %d", contractPort, endpoint.targetPort)
	}
	switch endpoint.upstreamProtocol {
	case "http":
		if kind != "http" {
			return nil, nil
		}
		probePath, err := stringField(endpoint.healthContract, healthPath, "path")
		if err != nil {
			return nil, err
		}
		expectedStatuses, exists := endpoint.healthContract["expectedStatuses"]
		if !exists {
			return nil, fail(ErrContractConflict, healthPath+".expectedStatuses", "HTTP publication health contract has no expected statuses")
		}
		return map[string]any{
			"kind": "http", "protocol": "http", "port": endpoint.targetPort,
			"timeoutSeconds": timeoutSeconds, "method": "GET", "followRedirects": false,
			"path": probePath, "expectedStatuses": expectedStatuses,
		}, nil
	case "tcp":
		if kind != "tcp" {
			return nil, nil
		}
		return map[string]any{
			"kind": "tcp", "protocol": "tcp", "port": endpoint.targetPort,
			"timeoutSeconds": timeoutSeconds,
		}, nil
	case "https":
		// A public publication descriptor cannot authorize SNI, peer identity,
		// or trust roots. Keep HTTPS contract-only until an executor-private
		// target binding closes those inputs.
		return nil, nil
	default:
		return nil, fail(ErrContractConflict, path+".protocol", "unsupported publication backend protocol %q", endpoint.upstreamProtocol)
	}
}
