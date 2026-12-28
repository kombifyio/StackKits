package resolvedplan

import "fmt"

func resolveModuleProvides(moduleID, providerID string, contract map[string]any, resolved *resolution) ([]string, error) {
	role, err := stringField(contract, "catalog.modules."+moduleID, "role")
	if err != nil {
		return nil, err
	}
	contractProvides, err := stringListField(contract, "catalog.modules."+moduleID, "provides", true)
	if err != nil {
		return nil, err
	}
	if len(contractProvides) == 0 {
		if role == "workload" {
			return []string{}, nil
		}
		hasTypedImplementation, err := moduleProvidesTypedImplementation(moduleID, contract)
		if err != nil {
			return nil, err
		}
		if !hasTypedImplementation {
			return nil, fail(ErrUnrealizedModule, "catalog.modules."+moduleID, "selected module realizes neither a selected capability nor a typed implementation contract")
		}
		return []string{}, nil
	}
	var provides []string
	for _, capability := range resolved.capabilityIDs {
		if contains(contractProvides, capability) && (providerID == "" || resolved.providerByCap[capability] == providerID) {
			provides = append(provides, capability)
		}
	}
	provides = sortStringsUnique(provides)
	if len(provides) == 0 {
		return nil, fail(ErrUnrealizedModule, "catalog.modules."+moduleID, "selected module realizes no selected capability")
	}
	return provides, nil
}

func moduleProvidesTypedImplementation(moduleID string, contract map[string]any) (bool, error) {
	path := "catalog.modules." + moduleID
	if _, exists, err := optionalObjectField(contract, path, "runtimeAdapterBootstrap"); err != nil {
		return false, err
	} else if exists {
		return true, nil
	}
	if _, exists, err := optionalObjectField(contract, path, "runtimeAdapter"); err != nil {
		return false, err
	} else if exists {
		return true, nil
	}
	if _, exists, err := optionalObjectField(contract, path, "runtimeAdapterAgent"); err != nil {
		return false, err
	} else if exists {
		return true, nil
	}
	support, err := objectField(contract, path, "realizationSupport")
	if err != nil {
		return false, err
	}
	scope, err := stringField(support, path+".realizationSupport", "scope")
	if err != nil {
		return false, err
	}
	level, err := stringField(support, path+".realizationSupport", "level")
	if err != nil {
		return false, err
	}
	if scope != "concrete" || (level != "generation-ready" && level != "apply-ready") {
		return false, nil
	}
	units, err := objectListField(contract, path, "renderUnits")
	if err != nil {
		return false, err
	}
	for index, unit := range units {
		interfaces, err := objectListOptional(unit, "providesInterfaces")
		if err != nil {
			return false, fail(ErrInvalidInput, fmt.Sprintf("%s.renderUnits[%d].providesInterfaces", path, index), "%v", err)
		}
		if len(interfaces) > 0 {
			return true, nil
		}
	}
	return false, nil
}

func (c *Compiler) resolveModuleContract(kitSlug, moduleID, providerID string, provides, siteRefs, nodeRefs []string, contract map[string]any, rawIntent any, capabilitySecretRefs map[string]any, nodes []nodeView, generationTarget string, profile moduleProfileSelection) (map[string]any, error) {
	version, err := metadataVersion(contract, "catalog.modules."+moduleID)
	if err != nil {
		return nil, err
	}
	contractHash, err := canonicalHash(contract, true)
	if err != nil {
		return nil, err
	}
	placement := newModuleRenderPlacementContext(kitSlug, siteRefs, nodeRefs, nodes)
	resolvedRuntime, resolvedRenderUnits, resolvedSupport, resolvedVariant, renderTarget, err := resolveModuleRuntimeContracts(moduleID, contract, rawIntent, capabilitySecretRefs, placement, generationTarget)
	if err != nil {
		return nil, err
	}
	serviceControls, err := resolveModuleServiceControls(moduleID, contract)
	if err != nil {
		return nil, err
	}
	module := map[string]any{
		"id": moduleID, "version": version, "contractHash": contractHash,
		"provides": stringSliceAny(provides), "siteRefs": stringSliceAny(siteRefs), "nodeRefs": stringSliceAny(nodeRefs),
		"runtime": resolvedRuntime, "serviceControls": serviceControls,
		"renderTarget": renderTarget, "renderUnits": resolvedRenderUnits, "realizationSupport": resolvedSupport,
	}
	if resolvedVariant != nil {
		module["renderVariant"] = resolvedVariant
	}
	role, err := stringField(contract, "catalog.modules."+moduleID, "role")
	if err != nil {
		return nil, err
	}
	module["role"] = role
	if providerID != "" {
		module["providerRef"] = providerID
	}
	if planOnly, exists := contract["planOnly"]; exists {
		module["planOnly"] = planOnly
	}
	requires, err := stringListField(contract, "catalog.modules."+moduleID, "requires", false)
	if err != nil {
		return nil, err
	}
	if requires = sortStringsUnique(requires); len(requires) > 0 {
		module["requires"] = stringSliceAny(requires)
	}
	if profile.profile != nil {
		module["computeProfile"] = profile.tier
		module["computeProfileHash"] = profile.hash
		module["computeProfileBinding"] = profile.profile
		module["computeProfileSource"] = profile.source
	}
	if profile.storageProfile != "" {
		module["storageProfile"] = profile.storageProfile
		module["storageProfileHash"] = profile.storageProfileHash
		module["storageProfileBinding"] = profile.storageBinding
	}
	if profile.acceleratorProfile != "" {
		module["acceleratorProfile"] = profile.acceleratorProfile
		module["acceleratorProfileHash"] = profile.acceleratorProfileHash
		module["acceleratorProfileBinding"] = profile.acceleratorBinding
	}
	for _, field := range []string{
		"nodeSelection", "enforcementRequirement", "runtimeOwnerRequirement",
		"runtimeAdapter", "runtimeAdapterAgent", "runtimeAdapterBootstrap", "storageAllocationContract", "dataBindingContract",
		"backupSourceContract", "snapshotContract", "restoreContract", "recoveryContract",
	} {
		contractValue, exists, err := optionalObjectField(contract, "catalog.modules."+moduleID, field)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		resolvedValue, err := cloneObject(contractValue, true)
		if err != nil {
			return nil, err
		}
		module[field] = resolvedValue
	}
	if profile.runtimeRequirements != nil {
		module["runtimeRequirements"] = profile.runtimeRequirements
	} else if requirements, exists, err := optionalObjectField(contract, "catalog.modules."+moduleID, "runtimeRequirements"); err != nil {
		return nil, err
	} else if exists {
		cloned, err := cloneObject(requirements, true)
		if err != nil {
			return nil, err
		}
		module["runtimeRequirements"] = cloned
	}
	if requirements, exists := module["runtimeRequirements"].(map[string]any); exists {
		admission, err := evaluateRuntimeAdmission(requirements, nodeRefs, nodes)
		if err != nil {
			return nil, err
		}
		module["runtimeAdmission"] = admission
	}
	return module, nil
}

func resolveModuleRuntimeContracts(moduleID string, contract map[string]any, rawIntent any, capabilitySecretRefs map[string]any, placement moduleRenderPlacementContext, generationTarget string) (map[string]any, []any, map[string]any, map[string]any, string, error) {
	runtimeContract, err := objectField(contract, "catalog.modules."+moduleID, "runtime")
	if err != nil {
		return nil, nil, nil, nil, "", err
	}
	resolvedRuntime, err := cloneObject(runtimeContract, true)
	if err != nil {
		return nil, nil, nil, nil, "", err
	}
	if err := projectComponentRelease(moduleID, rawIntent, contract, resolvedRuntime); err != nil {
		return nil, nil, nil, nil, "", err
	}
	if err := projectPrivateModuleRuntime(moduleID, rawIntent, resolvedRuntime); err != nil {
		return nil, nil, nil, nil, "", err
	}
	renderTarget, err := resolveModuleGenerationTarget(moduleID, contract, generationTarget)
	if err != nil {
		return nil, nil, nil, nil, "", err
	}
	resolvedRenderUnits, selectedUnitIDs, declared, resolvedVariant, err := resolveModuleRenderUnits(moduleID, contract, rawIntent, capabilitySecretRefs, placement, renderTarget)
	if err != nil {
		return nil, nil, nil, nil, "", err
	}
	supportContract, err := objectField(contract, "catalog.modules."+moduleID, "realizationSupport")
	if err != nil {
		return nil, nil, nil, nil, "", err
	}
	resolvedSupport, err := cloneObject(supportContract, true)
	if err != nil {
		return nil, nil, nil, nil, "", err
	}
	if err := selectModuleRealizationSupport(moduleID, resolvedSupport, selectedUnitIDs, declared, resolvedVariant, renderTarget); err != nil {
		return nil, nil, nil, nil, "", err
	}
	if err := bindResolvedRenderInstanceOutputs(moduleID, resolvedRenderUnits, resolvedSupport); err != nil {
		return nil, nil, nil, nil, "", err
	}
	return resolvedRuntime, resolvedRenderUnits, resolvedSupport, resolvedVariant, renderTarget, nil
}
