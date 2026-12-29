package resolvedplan

import (
	"fmt"
	"reflect"
)

//nolint:gocyclo // Module-body validation exhaustively binds placement, inputs, render units, and selected capabilities.
func validateResolvedModuleBodies(plan ResolvedPlan, catalog *indexedCatalog, capabilityProviders, workloadProviders, runtimeAdapterProviders, workloadModules, runtimeAdapterModules map[string]string, workloadPlacements map[string]resolvedWorkloadPlacement) error {
	values, err := objectListField(map[string]any(plan), "resolvedPlan", "modules")
	if err != nil {
		return err
	}
	kit, err := objectField(map[string]any(plan), "resolvedPlan", "kit")
	if err != nil {
		return err
	}
	kitSlug, err := stringField(kit, "resolvedPlan.kit", "slug")
	if err != nil {
		return err
	}
	actual := make(map[string]map[string]any, len(values))
	for index, value := range values {
		path := fmt.Sprintf("resolvedPlan.modules[%d]", index)
		id, err := stringField(value, path, "id")
		if err != nil {
			return err
		}
		if _, duplicate := actual[id]; duplicate {
			return fmt.Errorf("%s duplicates module %q", path, id)
		}
		actual[id] = value
	}

	selectedProviders := make(map[string]struct{})
	for _, providerRef := range capabilityProviders {
		selectedProviders[providerRef] = struct{}{}
	}
	for _, providerRef := range workloadProviders {
		selectedProviders[providerRef] = struct{}{}
	}
	for _, providerRef := range runtimeAdapterProviders {
		selectedProviders[providerRef] = struct{}{}
	}
	requiredModules := make(map[string]struct{})
	allowedModules := make(map[string]struct{})
	for providerID := range selectedProviders {
		realization, err := objectField(catalog.providers[providerID], "catalog.providers."+providerID, "realization")
		if err != nil {
			return err
		}
		moduleRefs, err := objectField(realization, "catalog.providers."+providerID+".realization", "moduleRefs")
		if err != nil {
			return err
		}
		for _, field := range []string{"required", "optional"} {
			ids, err := stringListField(moduleRefs, "catalog.providers."+providerID+".realization.moduleRefs", field, false)
			if err != nil {
				return err
			}
			for _, id := range ids {
				allowedModules[id] = struct{}{}
				if field == "required" {
					requiredModules[id] = struct{}{}
				}
			}
		}
	}
	for id := range requiredModules {
		if _, exists := actual[id]; !exists {
			return fmt.Errorf("resolvedPlan.modules omits required bound module %q", id)
		}
	}
	for moduleID := range workloadModules {
		if _, exists := actual[moduleID]; !exists {
			return fmt.Errorf("resolvedPlan.modules omits workload-selected module %q", moduleID)
		}
	}
	for moduleID := range runtimeAdapterModules {
		if _, exists := actual[moduleID]; !exists {
			return fmt.Errorf("resolvedPlan.modules omits runtime-adapter-selected module %q", moduleID)
		}
	}
	for id := range actual {
		if _, allowed := allowedModules[id]; !allowed {
			return fmt.Errorf("resolvedPlan.modules.%s is not selected by a bound provider module contract", id)
		}
	}

	nodeSites, nodeKinds, enabledNodes, err := resolvedTopologyIndex(plan)
	if err != nil {
		return err
	}
	moduleTargetSpec, err := resolvedModuleTargetSpec(plan)
	if err != nil {
		return err
	}
	compatibility, err := objectField(map[string]any(plan), "resolvedPlan", "compatibility")
	if err != nil {
		return err
	}
	profileSource := "catalog"
	if compatibility["specAPIVersion"] == "stackkit/v2alpha1" {
		profileSource = "legacy-adapter"
	}
	for _, id := range mapKeys(actual) {
		module := actual[id]
		contract := catalog.modules[id]
		if contract == nil {
			return fmt.Errorf("resolvedPlan.modules.%s has no bound catalog body", id)
		}
		path := "resolvedPlan.modules." + id
		providerRef, err := stringField(contract, "catalog.modules."+id, "providerRef")
		if err != nil {
			return err
		}
		haveProviderRef, err := stringField(module, path, "providerRef")
		if err != nil {
			return err
		}
		if haveProviderRef != providerRef {
			return fmt.Errorf("%s.providerRef does not match the bound module body", path)
		}
		if err := requireCatalogField(module, contract, path, "role"); err != nil {
			return err
		}
		if err := requireCatalogOptionalField(module, contract, path, "planOnly"); err != nil {
			return err
		}
		boundRuntime, err := objectField(contract, "catalog.modules."+id, "runtime")
		if err != nil {
			return err
		}
		expectedRuntime, err := cloneObject(boundRuntime, true)
		if err != nil {
			return err
		}
		if err := projectBoundComponentRelease(plan, id, contract, expectedRuntime); err != nil {
			return err
		}
		if err := projectBoundModuleSettings(plan, catalog, id, expectedRuntime); err != nil {
			return err
		}
		if err := projectPrivateBoundModuleRuntime(plan, id, expectedRuntime); err != nil {
			return err
		}
		if err := requireCatalogObjectField(module, map[string]any{"runtime": expectedRuntime}, path, "runtime"); err != nil {
			return err
		}
		if err := validateResolvedServiceControls(module, contract, id, path); err != nil {
			return err
		}
		if err := validateResolvedModuleSupportProjection(module, contract, path); err != nil {
			return err
		}
		for _, field := range []string{
			"nodeSelection", "enforcementRequirement", "runtimeOwnerRequirement",
			"runtimeAdapter", "runtimeAdapterAgent", "storageAllocationContract", "dataBindingContract",
			"backupSourceContract", "snapshotContract", "restoreContract", "recoveryContract",
		} {
			if err := requireCatalogOptionalObjectField(module, contract, path, field); err != nil {
				return err
			}
		}
		if err := validateResolvedModuleProfileBindings(module, contract, path, profileSource); err != nil {
			return err
		}
		wantRequires, err := stringListField(contract, "catalog.modules."+id, "requires", false)
		if err != nil {
			return err
		}
		haveRequires, err := stringListField(module, path, "requires", false)
		if err != nil {
			return err
		}
		haveRequiresUnique := sortStringsUnique(haveRequires)
		if len(haveRequires) != len(haveRequiresUnique) || !reflect.DeepEqual(haveRequiresUnique, sortStringsUnique(wantRequires)) {
			return fmt.Errorf("%s.requires does not match the bound module body", path)
		}
		wantProvides, err := selectedModuleCapabilities(contract, providerRef, capabilityProviders)
		if err != nil {
			return err
		}
		haveProvides, err := stringListField(module, path, "provides", true)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(haveProvides, wantProvides) {
			return fmt.Errorf("%s.provides is not the exact selected capability projection", path)
		}
		providerKinds, err := stringListField(catalog.providers[providerRef], "catalog.providers."+providerRef, "supportedSiteKinds", true)
		if err != nil {
			return err
		}
		providerNodes := map[string][]string{providerRef: eligibleNodesForKinds(enabledNodes, nodeKinds, providerKinds)}
		runtimeRequirements, _, err := optionalObjectField(module, path, "runtimeRequirements")
		if err != nil {
			return err
		}
		targetContract := moduleContractWithRuntimeRequirements(contract, runtimeRequirements)
		wantSites, wantNodes, err := resolveModuleTargetsWithInventoryAttestation(id, providerRef, targetContract, moduleTargetSpec, providerNodes, false)
		if err != nil {
			return fmt.Errorf("%s placement cannot be reconstructed from its bound contract: %w", path, err)
		}
		if placement, isWorkloadModule := workloadPlacements[id]; isWorkloadModule {
			wantSites, wantNodes = placement.siteRefs, placement.nodeRefs
		}
		if id == "stackkits-bridge-origin-mtls-runtime" {
			wantSites, wantNodes, err = resolvedBridgeOriginMTLSTargets(plan, nodeSites)
			if err != nil {
				return fmt.Errorf("%s placement cannot be reconstructed from its resolved publication origins: %w", path, err)
			}
		}
		if _, isRuntimeAdapterModule := runtimeAdapterModules[id]; isRuntimeAdapterModule {
			wantSites, wantNodes, err = resolvedRuntimeAdapterModuleTargets(plan, id, nodeSites)
			if err != nil {
				return fmt.Errorf("%s placement cannot be reconstructed from its resolved workload adapter bindings: %w", path, err)
			}
		}
		haveNodes, err := stringListField(module, path, "nodeRefs", true)
		if err != nil {
			return err
		}
		haveSites, err := stringListField(module, path, "siteRefs", true)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(haveNodes, wantNodes) || !reflect.DeepEqual(haveSites, wantSites) {
			return fmt.Errorf("%s site/node placement is not the exact bound module projection", path)
		}
		if err := validateResolvedRenderUnitBodies(module, contract, kitSlug, path); err != nil {
			return err
		}
		if err := validateResolvedModuleInputProjection(module, contract, path); err != nil {
			return err
		}
		if err := validateResolvedModuleSecretInputProjection(plan, module, path); err != nil {
			return err
		}
		if err := validateResolvedModulePlanInputProjection(plan, module, path); err != nil {
			return err
		}
	}
	return nil
}

func validateResolvedServiceControls(module, contract map[string]any, moduleID, path string) error {
	have, err := objectListOptional(module, "serviceControls")
	if err != nil {
		return err
	}
	wantValues, err := resolveModuleServiceControls(moduleID, contract)
	if err != nil {
		return err
	}
	want := make([]map[string]any, len(wantValues))
	for index, value := range wantValues {
		want[index], err = asObject(value, fmt.Sprintf("catalog.modules.%s.serviceControls[%d]", moduleID, index))
		if err != nil {
			return err
		}
	}
	haveByKey, err := indexServiceControlBodies(have, path+".serviceControls")
	if err != nil {
		return err
	}
	wantByKey, err := indexServiceControlBodies(want, "catalog.modules."+moduleID+".serviceControls")
	if err != nil {
		return err
	}
	equal, err := canonicalEqual(haveByKey, wantByKey)
	if err != nil {
		return err
	}
	if !equal {
		return fmt.Errorf("%s.serviceControls does not match the bound catalog body", path)
	}
	return nil
}

func indexServiceControlBodies(values []map[string]any, path string) (map[string]map[string]any, error) {
	result := make(map[string]map[string]any, len(values))
	for index, value := range values {
		key, err := stringField(value, fmt.Sprintf("%s[%d]", path, index), "key")
		if err != nil {
			return nil, err
		}
		if _, duplicate := result[key]; duplicate {
			return nil, fmt.Errorf("%s duplicates key %q", path, key)
		}
		result[key] = value
	}
	return result, nil
}
