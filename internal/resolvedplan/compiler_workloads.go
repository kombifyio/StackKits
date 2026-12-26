package resolvedplan

import (
	"fmt"
)

func (c *Compiler) buildWorkloads(spec *specView, resolved *resolution, modules []any) ([]any, error) {
	installBootstrap, err := resolveInstallBootstrapLevel(spec.install)
	if err != nil {
		return nil, err
	}
	result := make([]any, 0, len(resolved.workloadIDs))
	moduleByID := make(map[string]map[string]any, len(modules))
	for _, rawModule := range modules {
		module := rawModule.(map[string]any)
		id, err := stringField(module, "modules", "id")
		if err != nil {
			return nil, err
		}
		moduleByID[id] = module
	}
	for _, id := range resolved.workloadIDs {
		selection := resolved.workloads[id]
		path := "catalog.workloads." + id
		version, err := metadataVersion(selection.contract, path)
		if err != nil {
			return nil, err
		}
		contractHash, err := canonicalHash(selection.contract, true)
		if err != nil {
			return nil, err
		}
		alternativeHash, err := canonicalHash(selection.alternative, true)
		if err != nil {
			return nil, err
		}
		kind, err := stringField(selection.contract, path, "kind")
		if err != nil {
			return nil, err
		}
		functionalCapabilities, err := stringListField(selection.contract, path, "functionalCapabilities", true)
		if err != nil {
			return nil, err
		}
		dataClasses, err := stringListField(selection.contract, path, "dataClasses", false)
		if err != nil {
			return nil, err
		}
		route, err := objectField(selection.alternative, path+".alternatives."+selection.alternativeID, "route")
		if err != nil {
			return nil, err
		}
		setup, err := objectField(selection.alternative, path+".alternatives."+selection.alternativeID, "setup")
		if err != nil {
			return nil, err
		}
		module, exists := moduleByID[selection.moduleID]
		if !exists {
			return nil, fail(ErrUnrealizedModule, "spec.workloads."+id, "resolved workload module %q is missing", selection.moduleID)
		}
		runtime, err := objectField(module, "modules."+selection.moduleID, "runtime")
		if err != nil {
			return nil, err
		}
		resolvedRuntime := map[string]any{}
		for _, field := range []string{"kind", "delivery"} {
			value, err := stringField(runtime, "modules."+selection.moduleID+".runtime", field)
			if err != nil {
				return nil, err
			}
			resolvedRuntime[field] = value
		}
		if selection.runtimeAdapterID != "" {
			adapterProvider := c.catalog.providers[selection.runtimeAdapterProviderID]
			adapterModule := c.catalog.modules[selection.runtimeAdapterModuleID]
			providerVersion, err := metadataVersion(adapterProvider, "catalog.providers."+selection.runtimeAdapterProviderID)
			if err != nil {
				return nil, err
			}
			providerHash, err := canonicalHash(adapterProvider, true)
			if err != nil {
				return nil, err
			}
			moduleVersion, err := metadataVersion(adapterModule, "catalog.modules."+selection.runtimeAdapterModuleID)
			if err != nil {
				return nil, err
			}
			moduleHash, err := canonicalHash(adapterModule, true)
			if err != nil {
				return nil, err
			}
			resolvedRuntime["adapter"] = map[string]any{
				"id":                   selection.runtimeAdapterID,
				"providerRef":          selection.runtimeAdapterProviderID,
				"providerVersion":      providerVersion,
				"providerContractHash": providerHash,
				"moduleRef":            selection.runtimeAdapterModuleID,
				"moduleVersion":        moduleVersion,
				"moduleContractHash":   moduleHash,
			}
			resolvedRuntime["fallback"] = map[string]any{
				"adapterRefs":          append([]string{}, selection.runtimeAdapterFallbackIDs...),
				"identityCommitPolicy": "fallback-before-identity-commit",
				"failurePolicy":        "complete-independent-graph",
			}
		}
		settings, err := cloneObject(selection.settings, true)
		if err != nil {
			return nil, err
		}
		secretRefs, err := cloneObject(selection.secretRefs, true)
		if err != nil {
			return nil, err
		}
		resolvedRoute, err := cloneObject(route, true)
		if err != nil {
			return nil, err
		}
		resolvedSetup, err := cloneObject(setup, true)
		if err != nil {
			return nil, err
		}
		resolvedAlternative := map[string]any{
			"id": selection.alternativeID, "contractHash": alternativeHash,
			"providerRef": selection.providerID, "moduleRef": selection.moduleID,
			"route": resolvedRoute, "runtime": resolvedRuntime, "setup": resolvedSetup,
		}
		if infrastructure, exists, err := optionalObjectField(selection.alternative, path+".alternatives."+selection.alternativeID, "infrastructure"); err != nil {
			return nil, err
		} else if exists {
			resolvedInfrastructure, err := cloneObject(infrastructure, true)
			if err != nil {
				return nil, err
			}
			resolvedAlternative["infrastructure"] = resolvedInfrastructure
		}
		resolvedWorkload := map[string]any{
			"id": id, "version": version, "contractHash": contractHash, "kind": kind,
			"functionalCapabilities": stringSliceAny(functionalCapabilities),
			"dataClasses":            stringSliceAny(dataClasses),
			"alternative":            resolvedAlternative,
			"siteRefs":               stringSliceAny(selection.siteRefs), "nodeRefs": stringSliceAny(selection.nodeRefs),
			"settings": settings, "secretRefs": secretRefs,
		}
		resolvedWorkload["bootstrapLevel"], resolvedWorkload["bootstrapLevelSource"] = installBootstrap.workloadBootstrapLevel(selection.bootstrapLevel)
		if selection.exclusiveNode {
			resolvedWorkload["exclusiveNode"] = true
		}
		result = append(result, resolvedWorkload)
	}
	return result, nil
}

func (c *Compiler) buildApplicationLifecycles(workloads []any) ([]any, error) {
	result := make([]any, 0, len(workloads))
	for index, rawWorkload := range workloads {
		workload, ok := rawWorkload.(map[string]any)
		if !ok {
			return nil, fail(ErrInvalidInput, fmt.Sprintf("workloads[%d]", index), "must be an object")
		}
		id, err := stringField(workload, fmt.Sprintf("workloads[%d]", index), "id")
		if err != nil {
			return nil, err
		}
		kind, err := stringField(workload, fmt.Sprintf("workloads[%d]", index), "kind")
		if err != nil {
			return nil, err
		}
		if kind != "application" {
			continue
		}
		contract, exists := c.catalog.applicationLifecycles[id]
		if !exists {
			return nil, fail(ErrInvalidInput, "catalog.applicationLifecycles", "selected application workload %q has no lifecycle contract", id)
		}
		version, err := metadataVersion(contract, "catalog.applicationLifecycles."+id)
		if err != nil {
			return nil, err
		}
		contractHash, err := canonicalHash(contract, true)
		if err != nil {
			return nil, err
		}
		workloadRef, err := stringField(contract, "catalog.applicationLifecycles."+id, "workloadRef")
		if err != nil {
			return nil, err
		}
		packageRef, err := stringField(contract, "catalog.applicationLifecycles."+id, "packageRef")
		if err != nil {
			return nil, err
		}
		lifecycle, err := objectField(contract, "catalog.applicationLifecycles."+id, "lifecycle")
		if err != nil {
			return nil, err
		}
		resolvedLifecycle, err := cloneObject(lifecycle, true)
		if err != nil {
			return nil, err
		}
		delivery, err := c.applicationLifecycleDelivery(workload, id, fmt.Sprintf("workloads[%d]", index))
		if err != nil {
			return nil, err
		}
		result = append(result, map[string]any{
			"id": id, "version": version, "contractHash": contractHash,
			"workloadRef": workloadRef, "packageRef": packageRef,
			"delivery": delivery, "lifecycle": resolvedLifecycle,
		})
	}
	return result, nil
}

func (c *Compiler) applicationLifecycleDelivery(
	resolvedWorkload map[string]any,
	workloadID string,
	path string,
) (map[string]any, error) {
	resolvedAlternative, err := objectField(resolvedWorkload, path, "alternative")
	if err != nil {
		return nil, err
	}
	alternativeID, err := stringField(resolvedAlternative, path+".alternative", "id")
	if err != nil {
		return nil, err
	}
	resolvedRuntime, err := objectField(resolvedAlternative, path+".alternative", "runtime")
	if err != nil {
		return nil, err
	}
	deliveryKind, err := stringField(resolvedRuntime, path+".alternative.runtime", "delivery")
	if err != nil {
		return nil, err
	}
	delivery := map[string]any{"kind": deliveryKind}
	if deliveryKind != "application-adapter" && deliveryKind != "selected-paas" {
		return delivery, nil
	}
	resolvedAdapter, exists, err := optionalObjectField(resolvedRuntime, path+".alternative.runtime", "adapter")
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fail(
			ErrContractConflict,
			path+".alternative.runtime.adapter",
			"application workload %q requires one exact delivery adapter",
			workloadID,
		)
	}
	adapterRef, err := stringField(resolvedAdapter, path+".alternative.runtime.adapter", "id")
	if err != nil {
		return nil, err
	}

	catalogWorkload, exists := c.catalog.workloads[workloadID]
	if !exists {
		return nil, fail(ErrInvalidInput, "catalog.workloads", "selected application workload %q is absent", workloadID)
	}
	alternatives, err := objectListField(catalogWorkload, "catalog.workloads."+workloadID, "alternatives")
	if err != nil {
		return nil, err
	}
	var selectedAlternative map[string]any
	for index, alternative := range alternatives {
		candidateID, candidateErr := stringField(
			alternative,
			fmt.Sprintf("catalog.workloads.%s.alternatives[%d]", workloadID, index),
			"id",
		)
		if candidateErr != nil {
			return nil, candidateErr
		}
		if candidateID == alternativeID {
			if selectedAlternative != nil {
				return nil, fail(
					ErrContractConflict,
					"catalog.workloads."+workloadID+".alternatives",
					"application alternative %q is duplicated",
					alternativeID,
				)
			}
			selectedAlternative = alternative
		}
	}
	if selectedAlternative == nil {
		return nil, fail(
			ErrContractConflict,
			"catalog.workloads."+workloadID+".alternatives",
			"selected application alternative %q is absent",
			alternativeID,
		)
	}
	catalogRuntime, err := objectField(
		selectedAlternative,
		"catalog.workloads."+workloadID+".alternatives."+alternativeID,
		"runtime",
	)
	if err != nil {
		return nil, err
	}
	compatibility, err := objectListField(
		catalogRuntime,
		"catalog.workloads."+workloadID+".alternatives."+alternativeID+".runtime",
		"compatibility",
	)
	if err != nil {
		return nil, err
	}
	var capabilities map[string]any
	for index, row := range compatibility {
		rowPath := fmt.Sprintf(
			"catalog.workloads.%s.alternatives.%s.runtime.compatibility[%d]",
			workloadID,
			alternativeID,
			index,
		)
		rowAdapterRef, rowErr := stringField(row, rowPath, "adapterRef")
		if rowErr != nil {
			return nil, rowErr
		}
		if rowAdapterRef != adapterRef {
			continue
		}
		if capabilities != nil {
			return nil, fail(
				ErrContractConflict,
				rowPath,
				"delivery adapter %q has duplicate compatibility rows",
				adapterRef,
			)
		}
		rawCapabilities, rowErr := objectField(row, rowPath, "capabilities")
		if rowErr != nil {
			return nil, rowErr
		}
		capabilities, rowErr = cloneObject(rawCapabilities, true)
		if rowErr != nil {
			return nil, rowErr
		}
	}
	if capabilities == nil {
		return nil, fail(
			ErrContractConflict,
			"catalog.workloads."+workloadID+".alternatives."+alternativeID+".runtime.compatibility",
			"selected delivery adapter %q has no compatibility row",
			adapterRef,
		)
	}
	delivery["adapterRef"] = adapterRef
	delivery["capabilities"] = capabilities
	return delivery, nil
}
