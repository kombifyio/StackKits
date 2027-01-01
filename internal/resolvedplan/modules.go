package resolvedplan

import "sort"

func (c *Compiler) buildModules(spec *specView, resolved *resolution, providerSites, providerNodes map[string][]string) ([]any, []any, map[string][]string, map[string][]string, error) {
	selected, err := c.selectProviderModules(resolved)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if err := c.selectWorkloadModules(resolved, selected); err != nil {
		return nil, nil, nil, nil, err
	}
	if spec.legacyComputeTier {
		tier, err := computeTierFromInstall(spec.install)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		graph, err := loadKitComputeTierGraph(spec.originalDefinition, tier)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if err := applyComputeTierModuleSubstitutions(selected, resolved, c.catalog, graph.moduleSubstitutions); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	if err := c.validateExplicitModuleIntent(spec, selected); err != nil {
		return nil, nil, nil, nil, err
	}
	if err := c.closeModuleDependencies(selected); err != nil {
		return nil, nil, nil, nil, err
	}
	moduleProfiles, err := c.resolveModuleProfiles(spec, selected.selected)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if err := detectModuleCycles(selected.selected, c.catalog); err != nil {
		return nil, nil, nil, nil, err
	}
	modules, moduleSites, moduleNodes, err := c.resolveSelectedModules(spec, resolved, selected.selected, moduleProfiles, providerSites, providerNodes)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if err := c.validateModuleCoverage(resolved, modules); err != nil {
		return nil, nil, nil, nil, err
	}
	runtimeNetworks, err := resolveImplementationInterfaces(modules, spec.nodeByID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return modules, runtimeNetworks, moduleSites, moduleNodes, nil
}

func (c *Compiler) resolveSelectedModules(spec *specView, resolved *resolution, selected map[string]string, moduleProfiles map[string]moduleProfileSelection, providerSites, providerNodes map[string][]string) ([]any, map[string][]string, map[string][]string, error) {
	moduleSites := make(map[string][]string, len(selected))
	moduleNodes := make(map[string][]string, len(selected))
	result := make([]any, 0, len(selected))
	for _, moduleID := range sortedStringMapKeys(selected) {
		module, siteRefs, nodeRefs, err := c.resolveSelectedModule(spec, resolved, moduleID, selected[moduleID], moduleProfiles[moduleID], providerSites, providerNodes)
		if err != nil {
			return nil, nil, nil, err
		}
		result = append(result, module)
		moduleSites[moduleID], moduleNodes[moduleID] = siteRefs, nodeRefs
	}
	return result, moduleSites, moduleNodes, nil
}

func (c *Compiler) validateModuleCoverage(resolved *resolution, modules []any) error {
	// Every selected capability is realized either by a selected governed
	// module or by the explicit host/external owner contract.
	for capability, providerID := range resolved.providerByCap {
		realization, err := objectField(c.catalog.providers[providerID], "catalog.providers."+providerID, "realization")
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
				return fail(ErrUnrealizedCapability, "capabilities."+capability, "provider %q has no explicit matching owner contract", providerID)
			}
			continue
		case "contract":
			continue
		case "topology":
			if err := validateTopologyProviderRealization(providerID, c.catalog.providers[providerID], realization); err != nil {
				return err
			}
			continue
		case "none":
			return fail(ErrUnrealizedCapability, "capabilities."+capability, "provider %q has no approved realization", providerID)
		case "modules":
		default:
			return fail(ErrInvalidInput, "catalog.providers."+providerID+".realization.kind", "unsupported realization %q", kind)
		}
		covered := false
		for _, rawModule := range modules {
			module := rawModule.(map[string]any)
			if module["providerRef"] == providerID && anyStringListContains(module["provides"], capability) {
				covered = true
				break
			}
		}
		if !covered {
			return fail(ErrUnrealizedCapability, "capabilities."+capability, "provider %q has no governed module covering the capability", providerID)
		}
	}
	return nil
}

func (c *Compiler) resolveSelectedModule(spec *specView, resolved *resolution, moduleID, selectedProvider string, profile moduleProfileSelection, _ map[string][]string, providerNodes map[string][]string) (map[string]any, []string, []string, error) {
	contract := c.catalog.modules[moduleID]
	providerID, err := resolveModuleProvider(moduleID, selectedProvider, contract)
	if err != nil {
		return nil, nil, nil, err
	}
	targetContract := moduleContractWithRuntimeRequirements(contract, profile.runtimeRequirements)
	siteRefs, nodeRefs, err := resolveModuleTargets(moduleID, providerID, targetContract, spec, providerNodes)
	if err != nil {
		return nil, nil, nil, err
	}
	if moduleID == "stackkits-bridge-origin-mtls-runtime" {
		siteRefs, nodeRefs, err = resolveBridgeOriginMTLSTargets(spec, resolved, nodeRefs)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	if runtimeAdapterTargetsModule(resolved, moduleID) {
		siteRefs, nodeRefs, err = resolveRuntimeAdapterModuleTargets(spec, resolved, moduleID, nodeRefs)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	rawIntent := spec.modules[moduleID]
	declaredIntent, _ := rawIntent.(map[string]any)
	moduleSettings, _ := declaredIntent["settings"].(map[string]any)
	if keys := memoryLimitKeys(moduleSettings); len(keys) > 0 {
		return nil, nil, nil, fail(ErrInvalidInput, "spec.modules."+moduleID+".settings."+keys[0],
			"a memory limit is a setting of the use-case application in spec.workloads")
	}
	if workloadID, isWorkload := resolved.workloadByModule[moduleID]; isWorkload {
		workload := resolved.workloads[workloadID]
		nodeRefs = intersectStrings(nodeRefs, workload.nodeRefs)
		if len(nodeRefs) == 0 {
			return nil, nil, nil, fail(ErrUnresolvedPlacement, "spec.workloads."+workloadID+".placement", "workload placement has no eligible module target")
		}
		var narrowedSites []string
		for _, nodeRef := range nodeRefs {
			narrowedSites = append(narrowedSites, spec.nodeByID[nodeRef].siteRef)
		}
		siteRefs = sortStringsUnique(narrowedSites)
		if err := requireComponentReleaseAdapter(workloadID, workload); err != nil {
			return nil, nil, nil, err
		}
		if err := checkWorkloadSettingValues(workloadID, workload); err != nil {
			return nil, nil, nil, err
		}
		ownSettings, planSettings := splitModuleSettings(workload.alternative, workload.settings)
		if workload.runtimeAdapterID == componentReleaseAdapter {
			brand, err := buildBrandProjection(spec.originalSpec)
			if err != nil {
				return nil, nil, nil, err
			}
			if ownSettings, err = withHouseholdSettings(workload.alternative, ownSettings, workload.setupLevel, brand); err != nil {
				return nil, nil, nil, err
			}
		}
		rawIntent = map[string]any{
			"enabled":        true,
			"settings":       planSettings,
			"moduleSettings": ownSettings,
			"secretRefs":     workload.secretRefs,
		}
		// Native v2alpha2 keeps module-local profile selectors in spec.modules
		// even when the workload implementation itself is selected via
		// spec.workloads. Preserve only those typed selectors in the render
		// intent; workload settings remain authoritative for the renderer.
		if declared, exists, err := optionalObjectField(spec.modules, "spec.modules", moduleID); err != nil {
			return nil, nil, nil, err
		} else if exists {
			for _, field := range []string{"computeProfile", "storageProfile", "acceleratorProfile"} {
				if value, present := declared[field]; present {
					intent, ok := rawIntent.(map[string]any)
					if !ok {
						return nil, nil, nil, fail(ErrInvalidInput, "spec.modules."+moduleID, "module render intent is not an object")
					}
					intent[field] = value
				}
			}
		}
		workload.siteRefs, workload.nodeRefs = siteRefs, nodeRefs
	}
	provides, err := resolveModuleProvides(moduleID, providerID, contract, resolved)
	if err != nil {
		return nil, nil, nil, err
	}
	capabilitySecretRefs, err := resolveModuleCapabilitySecretRefs(moduleID, providerID, contract, resolved)
	if err != nil {
		return nil, nil, nil, err
	}
	generationTarget, err := stringField(spec.generation, "spec.generation", "target")
	if err != nil {
		return nil, nil, nil, err
	}
	module, err := c.resolveModuleContract(spec.kitSlug, moduleID, providerID, provides, siteRefs, nodeRefs, contract, rawIntent, capabilitySecretRefs, spec.nodes, generationTarget, profile)
	return module, siteRefs, nodeRefs, err
}

// Private catalog sources can narrow an explicitly declared owner setting
// before the resolved runtime is fingerprinted. The public export has no
// private projector or private workload declaration.
var projectPrivateModuleRuntime = func(string, any, map[string]any) error { return nil }

// The verifier reconstructs the same selected runtime from the bound workload
// input, so a valid owner pin remains acceptable without weakening catalog
// body validation for unrelated modules.
var projectPrivateBoundModuleRuntime = func(ResolvedPlan, string, map[string]any) error { return nil }

func sortedStringMapKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func anyStringListContains(value any, wanted string) bool {
	values, ok := value.([]any)
	if !ok {
		return false
	}
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
