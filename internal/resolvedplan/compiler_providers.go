package resolvedplan

func (c *Compiler) buildProviders(spec *specView, resolved *resolution) ([]any, []string, map[string][]string, map[string][]string, error) {
	result := make([]any, 0, len(resolved.providerIDs))
	providerSites := make(map[string][]string, len(resolved.providerIDs))
	providerNodes := make(map[string][]string, len(resolved.providerIDs))
	var evidence []string
	for _, id := range resolved.providerIDs {
		provider, err := c.buildProvider(spec, resolved, id)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		result = append(result, provider.entry)
		providerSites[id] = provider.siteRefs
		providerNodes[id] = provider.nodeRefs
		evidence = append(evidence, provider.evidence...)
	}
	return result, evidence, providerSites, providerNodes, nil
}

type builtProvider struct {
	entry    map[string]any
	evidence []string
	siteRefs []string
	nodeRefs []string
}

func (c *Compiler) buildProvider(spec *specView, resolved *resolution, id string) (builtProvider, error) {
	contract := c.catalog.providers[id]
	version, err := metadataVersion(contract, "catalog.providers."+id)
	if err != nil {
		return builtProvider{}, err
	}
	supported, err := stringListField(contract, "catalog.providers."+id, "supportedSiteKinds", true)
	if err != nil {
		return builtProvider{}, err
	}
	siteRefs, nodeRefs := providerTargetRefs(spec, supported)
	if resolved.availability != nil && id == resolved.availability.providerRef && resolved.availability.selector == "control-plane-members" {
		siteRefs, nodeRefs, err = controlPlaneMemberTargetRefs(spec, supported)
		if err != nil {
			return builtProvider{}, err
		}
	}
	if len(siteRefs) == 0 || len(nodeRefs) == 0 {
		return builtProvider{}, fail(ErrUnrealizedCapability, "providers."+id, "provider has no enabled target nodes")
	}
	contractHash, err := canonicalHash(contract, true)
	if err != nil {
		return builtProvider{}, err
	}
	realization, err := objectField(contract, "catalog.providers."+id, "realization")
	if err != nil {
		return builtProvider{}, err
	}
	resolvedRealization, err := cloneObject(realization, true)
	if err != nil {
		return builtProvider{}, err
	}
	kind, err := stringField(realization, "catalog.providers."+id+".realization", "kind")
	if err != nil {
		return builtProvider{}, err
	}
	providerEvidence, err := stringListField(contract, "catalog.providers."+id, "evidence", false)
	if err != nil {
		return builtProvider{}, err
	}
	owner, err := buildProviderOwner(id, kind, version, contractHash, contract, realization, providerEvidence, resolved)
	if err != nil {
		return builtProvider{}, err
	}
	entry := map[string]any{
		"id": id, "version": version, "contractHash": contractHash,
		"provides":           stringSliceAny(providerCapabilities(id, resolved)),
		"workloadRefs":       stringSliceAny(providerWorkloads(id, resolved)),
		"runtimeAdapterRefs": stringSliceAny(providerRuntimeAdapters(id, resolved)),
		"siteRefs":           stringSliceAny(siteRefs), "realization": resolvedRealization,
	}
	if rawIssuers, exists := contract["certificateIssuers"]; exists {
		cloned, err := cloneObject(map[string]any{"certificateIssuers": rawIssuers}, true)
		if err != nil {
			return builtProvider{}, err
		}
		entry["certificateIssuers"] = cloned["certificateIssuers"]
	}
	for _, field := range []string{"overlayContracts", "remoteActionContracts"} {
		if rawContracts, exists := contract[field]; exists {
			cloned, err := cloneObject(map[string]any{field: rawContracts}, true)
			if err != nil {
				return builtProvider{}, err
			}
			entry[field] = cloned[field]
		}
	}
	if owner != nil {
		entry["owner"] = owner
	}
	return builtProvider{entry: entry, evidence: providerEvidence, siteRefs: siteRefs, nodeRefs: nodeRefs}, nil
}

func providerRuntimeAdapters(providerID string, resolved *resolution) []string {
	var adapters []string
	for _, workload := range resolved.workloads {
		if workload.runtimeAdapterProviderID == providerID && workload.runtimeAdapterID != "" {
			adapters = append(adapters, workload.runtimeAdapterID)
		}
	}
	return sortStringsUnique(adapters)
}

func providerWorkloads(providerID string, resolved *resolution) []string {
	var workloads []string
	for id, workload := range resolved.workloads {
		if workload.providerID == providerID {
			workloads = append(workloads, id)
		}
	}
	return sortStringsUnique(workloads)
}

func providerCapabilities(providerID string, resolved *resolution) []string {
	var provides []string
	for capability, provider := range resolved.providerByCap {
		if provider == providerID {
			provides = append(provides, capability)
		}
	}
	return sortStringsUnique(provides)
}

func providerTargetRefs(spec *specView, supported []string) ([]string, []string) {
	var siteRefs, nodeRefs []string
	for _, node := range spec.nodes {
		if !node.enabled || !contains(supported, node.siteKind) {
			continue
		}
		nodeRefs = append(nodeRefs, node.id)
		siteRefs = append(siteRefs, node.siteRef)
	}
	return sortStringsUnique(siteRefs), sortStringsUnique(nodeRefs)
}

func controlPlaneMemberTargetRefs(spec *specView, supported []string) ([]string, []string, error) {
	members, err := stringListField(spec.controlPlane, "spec.controlPlane", "members", true)
	if err != nil {
		return nil, nil, err
	}
	var siteRefs, nodeRefs []string
	for _, member := range members {
		node, exists := spec.nodeByID[member]
		if !exists || !node.enabled || !contains(supported, node.siteKind) {
			return nil, nil, fail(ErrUnrealizedCapability, "spec.controlPlane.members", "HA provider cannot target control member %q", member)
		}
		nodeRefs = append(nodeRefs, node.id)
		siteRefs = append(siteRefs, node.siteRef)
	}
	return sortStringsUnique(siteRefs), sortStringsUnique(nodeRefs), nil
}

func buildProviderOwner(providerID, kind, version, contractHash string, contract, realization map[string]any, evidence []string, resolved *resolution) (map[string]any, error) {
	switch kind {
	case "host", "external":
		return buildHostExternalProviderOwner(providerID, kind, version, contractHash, contract, realization, evidence, resolved)
	case "modules", "none", "contract", "topology":
		return nil, nil
	default:
		return nil, fail(ErrInvalidInput, "catalog.providers."+providerID+".realization.kind", "unsupported realization %q", kind)
	}
}

func buildHostExternalProviderOwner(providerID, kind, version, contractHash string, contract, realization map[string]any, evidence []string, resolved *resolution) (map[string]any, error) {
	path := "catalog.providers." + providerID + ".realization"
	ownerRef, err := stringField(realization, path, "ownerRef")
	if err != nil {
		return nil, err
	}
	if ownerRef != providerID {
		return nil, fail(ErrContractConflict, path+".ownerRef", "ownerRef must identify the provider contract itself until a governed owner catalog exists")
	}
	support, err := objectField(realization, path, "realizationSupport")
	if err != nil {
		return nil, err
	}
	resolvedSupport, err := cloneObject(support, true)
	if err != nil {
		return nil, err
	}
	ownerInputs, err := resolveProviderOwnerInputs(providerID, realization, resolved)
	if err != nil {
		return nil, err
	}
	healthContracts, err := objectListOptional(contract, "health")
	if err != nil {
		return nil, err
	}
	if len(healthContracts) == 0 || len(evidence) == 0 {
		return nil, fail(ErrUnrealizedCapability, path+".ownerRef", "host/external owner requires governed health and evidence contracts")
	}
	return map[string]any{
		"ref": ownerRef, "kind": kind, "version": version, "contractHash": contractHash,
		"realizationSupport": resolvedSupport, "inputs": ownerInputs,
	}, nil
}

func resolveProviderOwnerInputs(providerID string, realization map[string]any, resolved *resolution) (map[string]any, error) {
	bindings, exists, err := optionalObjectField(realization, "catalog.providers."+providerID+".realization", "inputBindings")
	if err != nil {
		return nil, err
	}
	values := map[string]any{}
	secretRefs := map[string]any{}
	if !exists {
		return map[string]any{"values": values, "secretRefs": secretRefs}, nil
	}
	for _, inputRef := range sortedStringMapKeys(bindings) {
		binding, err := asObject(bindings[inputRef], "catalog.providers."+providerID+".realization.inputBindings."+inputRef)
		if err != nil {
			return nil, err
		}
		source, err := stringField(binding, "catalog.providers."+providerID+".realization.inputBindings."+inputRef, "source")
		if err != nil {
			return nil, err
		}
		capabilityRef, err := stringField(binding, "catalog.providers."+providerID+".realization.inputBindings."+inputRef, "capabilityRef")
		if err != nil {
			return nil, err
		}
		if resolved.providerByCap[capabilityRef] != providerID {
			return nil, fail(ErrContractConflict, "catalog.providers."+providerID+".realization.inputBindings."+inputRef+".capabilityRef", "input binding capability %q is not selected through this provider", capabilityRef)
		}
		key, err := stringField(binding, "catalog.providers."+providerID+".realization.inputBindings."+inputRef, "key")
		if err != nil {
			return nil, err
		}
		switch source {
		case "capability-setting":
			value, bound := resolved.settingsByCap[capabilityRef][key]
			if !bound {
				continue
			}
			clone, err := cloneObject(map[string]any{"value": value}, true)
			if err != nil {
				return nil, err
			}
			values[inputRef] = clone["value"]
		case "capability-secret":
			value, bound := resolved.secretRefsByCap[capabilityRef][key]
			if bound {
				secretRefs[inputRef] = value
			}
		default:
			return nil, fail(ErrInvalidInput, "catalog.providers."+providerID+".realization.inputBindings."+inputRef+".source", "unsupported owner input source %q", source)
		}
	}
	return map[string]any{"values": values, "secretRefs": secretRefs}, nil
}

func (c *Compiler) attachProviderOwnerGateRefs(providers []any, gates map[string]any) error {
	healthGates, err := objectListField(gates, "gates", "health")
	if err != nil {
		return err
	}
	evidenceGates, err := objectListField(gates, "gates", "evidence")
	if err != nil {
		return err
	}
	healthByProvider := make(map[string][]string)
	for _, gate := range healthGates {
		targetKind, err := stringField(gate, "gates.health", "targetKind")
		if err != nil {
			return err
		}
		if targetKind != "provider" {
			continue
		}
		targetRef, err := stringField(gate, "gates.health", "targetRef")
		if err != nil {
			return err
		}
		gateID, err := stringField(gate, "gates.health", "id")
		if err != nil {
			return err
		}
		healthByProvider[targetRef] = append(healthByProvider[targetRef], gateID)
	}
	evidenceByScenario := make(map[string]string, len(evidenceGates))
	for _, gate := range evidenceGates {
		scenario, err := stringField(gate, "gates.evidence", "scenario")
		if err != nil {
			return err
		}
		gateID, err := stringField(gate, "gates.evidence", "id")
		if err != nil {
			return err
		}
		evidenceByScenario[scenario] = gateID
	}
	for _, rawProvider := range providers {
		provider, err := asObject(rawProvider, "providers")
		if err != nil {
			return err
		}
		rawOwner, exists := provider["owner"]
		if !exists {
			continue
		}
		owner, err := asObject(rawOwner, "providers.owner")
		if err != nil {
			return err
		}
		providerID, err := stringField(provider, "providers", "id")
		if err != nil {
			return err
		}
		healthRefs := sortStringsUnique(healthByProvider[providerID])
		if len(healthRefs) == 0 {
			return fail(ErrUnrealizedCapability, "providers."+providerID+".owner.healthGateRefs", "owner has no provider health gate")
		}
		scenarios, err := stringListField(c.catalog.providers[providerID], "catalog.providers."+providerID, "evidence", true)
		if err != nil {
			return err
		}
		evidenceRefs := make([]string, 0, len(scenarios))
		for _, scenario := range scenarios {
			gateID, exists := evidenceByScenario[scenario]
			if !exists {
				return fail(ErrUnrealizedCapability, "providers."+providerID+".owner.evidenceGateRefs", "owner evidence scenario %q has no resolved gate", scenario)
			}
			evidenceRefs = append(evidenceRefs, gateID)
		}
		owner["healthGateRefs"] = stringSliceAny(healthRefs)
		owner["evidenceGateRefs"] = stringSliceAny(sortStringsUnique(evidenceRefs))
	}
	return nil
}
