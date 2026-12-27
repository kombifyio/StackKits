package resolvedplan

import "fmt"

type providerModuleSelection struct {
	selected map[string]string // selected module ID -> governing selected provider ID
	required map[string]string // required module ID -> governing selected provider ID
	optional map[string]string // optional module ID -> governing selected provider ID
	governed map[string]string // every module exposed by a selected provider
}

func (c *Compiler) selectWorkloadModules(resolved *resolution, selection *providerModuleSelection) error {
	for _, workloadID := range resolved.workloadIDs {
		workload := resolved.workloads[workloadID]
		providerID, governed := selection.governed[workload.moduleID]
		if !governed || providerID != workload.providerID {
			return fail(ErrUnrealizedModule, "spec.workloads."+workloadID+".alternative", "module %q is not governed by provider %q", workload.moduleID, workload.providerID)
		}
		selection.selected[workload.moduleID] = workload.providerID
		if workload.runtimeAdapterModuleID != "" {
			adapterProviderID, governed := selection.governed[workload.runtimeAdapterModuleID]
			if !governed || adapterProviderID != workload.runtimeAdapterProviderID {
				return fail(ErrUnrealizedModule, "spec.workloads."+workloadID+".runtimeAdapterRef", "runtime adapter module %q is not governed by provider %q", workload.runtimeAdapterModuleID, workload.runtimeAdapterProviderID)
			}
			selection.selected[workload.runtimeAdapterModuleID] = workload.runtimeAdapterProviderID
		}
	}
	return nil
}

func (c *Compiler) selectProviderModules(resolved *resolution) (*providerModuleSelection, error) {
	selection := &providerModuleSelection{
		selected: make(map[string]string),
		required: make(map[string]string),
		optional: make(map[string]string),
		governed: make(map[string]string),
	}
	for _, providerID := range resolved.providerIDs {
		provider := c.catalog.providers[providerID]
		realization, err := objectField(provider, "catalog.providers."+providerID, "realization")
		if err != nil {
			return nil, err
		}
		kind, err := stringField(realization, "catalog.providers."+providerID+".realization", "kind")
		if err != nil {
			return nil, err
		}
		switch kind {
		case "none":
			return nil, fail(ErrUnrealizedCapability, "catalog.providers."+providerID+".realization", "selected provider has no approved realization")
		case "contract":
			continue
		case "topology":
			if err := validateTopologyProviderRealization(providerID, provider, realization); err != nil {
				return nil, err
			}
			continue
		case "host", "external":
			ownerRef, err := stringField(realization, "catalog.providers."+providerID+".realization", "ownerRef")
			if err != nil {
				return nil, err
			}
			if ownerRef != providerID {
				return nil, fail(ErrContractConflict, "catalog.providers."+providerID+".realization.ownerRef", "ownerRef must identify the selected provider contract")
			}
			if _, err := objectField(realization, "catalog.providers."+providerID+".realization", "realizationSupport"); err != nil {
				return nil, err
			}
			continue
		case "modules":
			moduleRefs, err := objectField(realization, "catalog.providers."+providerID+".realization", "moduleRefs")
			if err != nil {
				return nil, err
			}
			required, err := stringListField(moduleRefs, "catalog.providers."+providerID+".realization.moduleRefs", "required", false)
			if err != nil {
				return nil, err
			}
			optional, err := stringListField(moduleRefs, "catalog.providers."+providerID+".realization.moduleRefs", "optional", false)
			if err != nil {
				return nil, err
			}
			if len(required)+len(optional) == 0 {
				return nil, fail(ErrUnrealizedModule, "catalog.providers."+providerID+".realization.moduleRefs", "modules realization must govern at least one required or optional module")
			}
			if err := c.registerProviderModuleRefs(selection, providerID, required, true); err != nil {
				return nil, err
			}
			if err := c.registerProviderModuleRefs(selection, providerID, optional, false); err != nil {
				return nil, err
			}
		default:
			return nil, fail(ErrInvalidInput, "catalog.providers."+providerID+".realization.kind", "unsupported realization %q", kind)
		}
	}
	return selection, nil
}

func validateTopologyProviderRealization(providerID string, provider, realization map[string]any) error {
	path := "catalog.providers." + providerID
	topology, err := objectField(realization, path+".realization", "topology")
	if err != nil {
		return err
	}
	siteKinds, err := stringListField(topology, path+".realization.topology", "siteKinds", true)
	if err != nil {
		return err
	}
	supported, err := stringListField(provider, path, "supportedSiteKinds", true)
	if err != nil {
		return err
	}
	siteKinds = sortStringsUnique(siteKinds)
	supported = sortStringsUnique(supported)
	if len(siteKinds) != len(supported) {
		return fail(ErrContractConflict, path+".realization.topology.siteKinds", "must exactly match supportedSiteKinds")
	}
	for index := range siteKinds {
		if siteKinds[index] != supported[index] {
			return fail(ErrContractConflict, path+".realization.topology.siteKinds", "must exactly match supportedSiteKinds")
		}
	}
	return nil
}

func (c *Compiler) registerProviderModuleRefs(selection *providerModuleSelection, providerID string, moduleIDs []string, required bool) error {
	for _, moduleID := range moduleIDs {
		contract, exists := c.catalog.modules[moduleID]
		if !exists {
			return fail(ErrUnknownModule, "catalog.providers."+providerID+".realization.moduleRefs", "provider references unknown module %q", moduleID)
		}
		if existing, exists := selection.governed[moduleID]; exists {
			return fail(ErrContractConflict, "catalog.providers."+providerID+".realization.moduleRefs", "module %q is governed more than once by %q and %q", moduleID, existing, providerID)
		}
		if declaredProvider, hasProvider, err := optionalStringField(contract, "catalog.modules."+moduleID, "providerRef"); err != nil {
			return err
		} else if hasProvider && declaredProvider != providerID {
			return fail(ErrContractConflict, "catalog.modules."+moduleID+".providerRef", "module declares provider %q but realization is governed by %q", declaredProvider, providerID)
		}
		selection.governed[moduleID] = providerID
		if required {
			selection.required[moduleID] = providerID
			selection.selected[moduleID] = providerID
		} else {
			selection.optional[moduleID] = providerID
		}
	}
	return nil
}

func (c *Compiler) validateExplicitModuleIntent(spec *specView, selection *providerModuleSelection) error {
	// Explicit module intent can refine a governed selected module, but cannot
	// manufacture a module outside the provider realization graph.
	for moduleID, rawIntent := range spec.modules {
		contract, exists := c.catalog.modules[moduleID]
		if !exists {
			return fail(ErrUnknownModule, "spec.modules."+moduleID, "no governed module contract exists")
		}
		role, err := stringField(contract, "catalog.modules."+moduleID, "role")
		if err != nil {
			return err
		}
		if role == "workload" && spec.apiVersion != architectureAPIVersionV2Alpha2 {
			return fail(ErrUnrealizedModule, "spec.modules."+moduleID, "workload modules are selected only through spec.workloads")
		}
		if role == "workload" {
			if _, selected := selection.selected[moduleID]; !selected {
				return fail(ErrUnrealizedModule, "spec.modules."+moduleID, "module profiles may only refine an already selected workload alternative")
			}
		}
		providerID, governed := selection.governed[moduleID]
		if !governed {
			return fail(ErrUnrealizedModule, "spec.modules."+moduleID, "module is not governed by any selected provider realization")
		}
		intent, err := asObject(rawIntent, "spec.modules."+moduleID)
		if err != nil {
			return err
		}
		if role == "workload" {
			for _, field := range []string{"settings", "secretRefs", "runtimeProfile"} {
				if _, present := intent[field]; present {
					return fail(ErrInvalidInput, "spec.modules."+moduleID+"."+field, "workload settings and secrets remain owned by spec.workloads")
				}
			}
		}
		enabled, err := boolFieldDefault(intent, "spec.modules."+moduleID, "enabled", true)
		if err != nil {
			return err
		}
		_, required := selection.required[moduleID]
		if !enabled && required {
			return fail(ErrUnrealizedModule, "spec.modules."+moduleID, "a provider-required module cannot be disabled")
		}
		if !enabled && role == "workload" {
			return fail(ErrUnrealizedModule, "spec.modules."+moduleID, "a selected workload module cannot be disabled by its profile intent")
		}
		if enabled {
			selection.selected[moduleID] = providerID
		}
	}
	return nil
}

func (c *Compiler) closeModuleDependencies(selection *providerModuleSelection) error {
	// Required provider modules are already selected. A dependency may point to
	// one of those modules, but it may not silently promote an optional module;
	// optional selection is exclusively explicit StackSpec intent.
	for changed := true; changed; {
		changed = false
		for _, moduleID := range sortedStringMapKeys(selection.selected) {
			contract, exists := c.catalog.modules[moduleID]
			if !exists {
				return fail(ErrUnknownModule, "catalog.modules."+moduleID, "provider references an unknown module")
			}
			requires, err := stringListField(contract, "catalog.modules."+moduleID, "requires", false)
			if err != nil {
				return err
			}
			for _, dependencyID := range requires {
				if _, exists := c.catalog.modules[dependencyID]; !exists {
					return fail(ErrUnknownModule, "catalog.modules."+moduleID+".requires", "unknown module dependency %q", dependencyID)
				}
				providerID, governed := selection.governed[dependencyID]
				if !governed {
					return fail(ErrUnrealizedModule, "catalog.modules."+moduleID+".requires", "dependency %q is not governed by a selected provider realization", dependencyID)
				}
				if _, exists := selection.selected[dependencyID]; !exists {
					if _, optional := selection.optional[dependencyID]; optional {
						return fail(ErrUnrealizedModule, "catalog.modules."+moduleID+".requires", "optional dependency %q must be explicitly enabled through spec.modules", dependencyID)
					}
					selection.selected[dependencyID] = providerID
					changed = true
				}
			}
		}
	}
	return nil
}

func detectModuleCycles(selected map[string]string, catalog *indexedCatalog) error {
	state := make(map[string]uint8, len(selected))
	var visit func(string, []string) error
	visit = func(id string, stack []string) error {
		switch state[id] {
		case 1:
			return fail(ErrContractConflict, "catalog.modules."+id+".requires", "module dependency cycle: %s", fmt.Sprint(append(stack, id)))
		case 2:
			return nil
		}
		state[id] = 1
		requires, err := stringListField(catalog.modules[id], "catalog.modules."+id, "requires", false)
		if err != nil {
			return err
		}
		for _, dependency := range sortStringsUnique(requires) {
			if err := visit(dependency, append(stack, id)); err != nil {
				return err
			}
		}
		state[id] = 2
		return nil
	}
	for _, id := range sortedStringMapKeys(selected) {
		if err := visit(id, nil); err != nil {
			return err
		}
	}
	return nil
}
