package resolvedplan

import "fmt"

func validateResolvedModuleSupportProjection(module, contract map[string]any, path string) error {
	moduleID, err := stringField(module, path, "id")
	if err != nil {
		return err
	}
	target, err := stringField(module, path, "renderTarget")
	if err != nil {
		return err
	}
	rawUnits, err := objectListField(module, path, "renderUnits")
	if err != nil {
		return err
	}
	units := make([]map[string]any, len(rawUnits))
	selectedUnitIDs := make(map[string]struct{}, len(rawUnits))
	for index, rawUnit := range rawUnits {
		unit, err := asObject(rawUnit, fmt.Sprintf("%s.renderUnits[%d]", path, index))
		if err != nil {
			return err
		}
		units[index] = unit
		unitID, err := stringField(unit, fmt.Sprintf("%s.renderUnits[%d]", path, index), "id")
		if err != nil {
			return err
		}
		selectedUnitIDs[unitID] = struct{}{}
	}
	_, declared, err := indexModuleRenderUnits(moduleID, units)
	if err != nil {
		return err
	}
	resolvedVariant, hasResolvedVariant, err := optionalObjectField(module, path, "renderVariant")
	if err != nil {
		return err
	}
	contractUnits, err := objectListField(contract, "catalog.modules."+moduleID, "renderUnits")
	if err != nil {
		return err
	}
	_, _, wantVariant, err := selectExplicitModuleRenderVariant(moduleID, contract, contractUnits, target)
	if err != nil {
		return err
	}
	if (wantVariant != nil) != hasResolvedVariant {
		return fmt.Errorf("%s.renderVariant presence does not match the target-selected bound catalog body", path)
	}
	if wantVariant != nil {
		equal, err := canonicalEqual(resolvedVariant, wantVariant)
		if err != nil {
			return err
		}
		if !equal {
			return fmt.Errorf("%s.renderVariant does not match the target-selected bound catalog body", path)
		}
	}
	contractSupport, err := objectField(contract, "catalog.modules."+moduleID, "realizationSupport")
	if err != nil {
		return err
	}
	wantSupport, err := cloneObject(contractSupport, true)
	if err != nil {
		return err
	}
	if err := selectModuleRealizationSupport(moduleID, wantSupport, selectedUnitIDs, declared, wantVariant, target); err != nil {
		return err
	}
	haveSupport, err := objectField(module, path, "realizationSupport")
	if err != nil {
		return err
	}
	equal, err := canonicalEqual(haveSupport, wantSupport)
	if err != nil {
		return err
	}
	if !equal {
		return fmt.Errorf("%s.realizationSupport does not match the target-selected bound catalog body", path)
	}
	return nil
}

func resolvedBridgeOriginMTLSTargets(plan ResolvedPlan, nodeSites map[string]string) ([]string, []string, error) {
	bridge, err := objectField(map[string]any(plan), "resolvedPlan", "bridge")
	if err != nil {
		return nil, nil, err
	}
	publications, err := objectListField(bridge, "resolvedPlan.bridge", "publications")
	if err != nil {
		return nil, nil, err
	}
	nodeSet := map[string]struct{}{}
	siteSet := map[string]struct{}{}
	for index, publication := range publications {
		path := fmt.Sprintf("resolvedPlan.bridge.publications[%d]", index)
		nodeRefs, err := stringListField(publication, path, "originNodeRefs", true)
		if err != nil {
			return nil, nil, err
		}
		sourceSiteRef, err := stringField(publication, path, "sourceSiteRef")
		if err != nil {
			return nil, nil, err
		}
		for _, nodeRef := range nodeRefs {
			if nodeSites[nodeRef] != sourceSiteRef {
				return nil, nil, fmt.Errorf("%s.originNodeRefs contains node %q outside source Site %q", path, nodeRef, sourceSiteRef)
			}
			nodeSet[nodeRef] = struct{}{}
			siteSet[sourceSiteRef] = struct{}{}
		}
	}
	if len(nodeSet) == 0 {
		return nil, nil, fmt.Errorf("resolvedPlan.bridge.publications has no origin nodes")
	}
	return sortedSet(siteSet), sortedSet(nodeSet), nil
}

func resolvedRuntimeAdapterModuleTargets(plan ResolvedPlan, moduleID string, nodeSites map[string]string) ([]string, []string, error) {
	workloads, err := objectListField(map[string]any(plan), "resolvedPlan", "workloads")
	if err != nil {
		return nil, nil, err
	}
	nodeSet := map[string]struct{}{}
	siteSet := map[string]struct{}{}
	for index, workload := range workloads {
		path := fmt.Sprintf("resolvedPlan.workloads[%d]", index)
		alternative, err := objectField(workload, path, "alternative")
		if err != nil {
			return nil, nil, err
		}
		runtime, err := objectField(alternative, path+".alternative", "runtime")
		if err != nil {
			return nil, nil, err
		}
		adapter, exists, err := optionalObjectField(runtime, path+".alternative.runtime", "adapter")
		if err != nil {
			return nil, nil, err
		}
		if !exists {
			continue
		}
		adapterModuleID, err := stringField(adapter, path+".alternative.runtime.adapter", "moduleRef")
		if err != nil {
			return nil, nil, err
		}
		if adapterModuleID != moduleID {
			continue
		}
		nodeRefs, err := stringListField(workload, path, "nodeRefs", true)
		if err != nil {
			return nil, nil, err
		}
		for _, nodeRef := range nodeRefs {
			siteRef, exists := nodeSites[nodeRef]
			if !exists {
				return nil, nil, fmt.Errorf("%s.nodeRefs contains unknown node %q", path, nodeRef)
			}
			nodeSet[nodeRef] = struct{}{}
			siteSet[siteRef] = struct{}{}
		}
	}
	if len(nodeSet) == 0 {
		return nil, nil, fmt.Errorf("runtime adapter module %q has no workload targets", moduleID)
	}
	return sortedSet(siteSet), sortedSet(nodeSet), nil
}

func validateResolvedModuleCoverage(plan ResolvedPlan, catalog *indexedCatalog, capabilityProviders map[string]string) error {
	moduleValues, err := objectListField(map[string]any(plan), "resolvedPlan", "modules")
	if err != nil {
		return err
	}
	for _, capabilityID := range mapKeys(capabilityProviders) {
		providerID := capabilityProviders[capabilityID]
		realization, err := objectField(catalog.providers[providerID], "catalog.providers."+providerID, "realization")
		if err != nil {
			return err
		}
		kind, err := stringField(realization, "catalog.providers."+providerID+".realization", "kind")
		if err != nil {
			return err
		}
		switch kind {
		case "host", "external":
			ownerRef, err := stringField(realization, "catalog.providers."+providerID+".realization", "ownerRef")
			if err != nil {
				return err
			}
			if ownerRef != providerID {
				return fmt.Errorf("resolved capability %q selects provider %q without its exact owner contract", capabilityID, providerID)
			}
			continue
		case "contract":
			continue
		case "topology":
			if err := validateTopologyProviderRealization(providerID, catalog.providers[providerID], realization); err != nil {
				return err
			}
			continue
		case "none":
			return fmt.Errorf("resolved capability %q selects provider %q without an approved realization", capabilityID, providerID)
		case "modules":
		default:
			return fmt.Errorf("catalog.providers.%s.realization.kind %q is unsupported", providerID, kind)
		}

		covered := false
		for index, module := range moduleValues {
			path := fmt.Sprintf("resolvedPlan.modules[%d]", index)
			moduleProvider, err := stringField(module, path, "providerRef")
			if err != nil {
				return err
			}
			if moduleProvider != providerID {
				continue
			}
			provides, err := stringListField(module, path, "provides", true)
			if err != nil {
				return err
			}
			if contains(provides, capabilityID) {
				covered = true
				break
			}
		}
		if !covered {
			return fmt.Errorf("resolved capability %q has no selected bound module covering provider %q", capabilityID, providerID)
		}
	}
	return nil
}
