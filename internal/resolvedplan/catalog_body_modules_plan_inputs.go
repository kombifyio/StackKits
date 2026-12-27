package resolvedplan

import "fmt"

func validateResolvedModuleSecretInputProjection(plan ResolvedPlan, module map[string]any, path string) error {
	moduleID, err := stringField(module, path, "id")
	if err != nil {
		return err
	}
	providerRef, err := stringField(module, path, "providerRef")
	if err != nil {
		return err
	}
	rawCapabilities, err := objectListField(map[string]any(plan), "resolvedPlan", "capabilities")
	if err != nil {
		return err
	}
	capabilities, err := indexObjectsByID(rawCapabilities, "resolvedPlan.capabilities")
	if err != nil {
		return err
	}
	units, err := objectListField(module, path, "renderUnits")
	if err != nil {
		return err
	}
	for index, unit := range units {
		unitPath := fmt.Sprintf("%s.renderUnits[%d]", path, index)
		unitID, err := stringField(unit, unitPath, "id")
		if err != nil {
			return err
		}
		unitPath = path + ".renderUnits." + unitID
		bindings, err := moduleRenderSecretInputBindings(unit, unitPath)
		if err != nil {
			return err
		}
		secrets, err := objectField(unit, unitPath, "secretRefs")
		if err != nil {
			return err
		}
		for targetRef, binding := range bindings {
			capability, exists := capabilities[binding.capabilityRef]
			if !exists {
				return fmt.Errorf("%s.secretInputBindings.%s references absent capability %q", unitPath, targetRef, binding.capabilityRef)
			}
			capabilityProvider, err := stringField(capability, "resolvedPlan.capabilities."+binding.capabilityRef, "providerRef")
			if err != nil {
				return err
			}
			if capabilityProvider != providerRef {
				return fmt.Errorf("%s.secretInputBindings.%s capability is not owned by module provider %q", unitPath, targetRef, providerRef)
			}
			capabilitySecrets, exists, err := optionalObjectField(capability, "resolvedPlan.capabilities."+binding.capabilityRef, "secretRefs")
			if err != nil || !exists {
				return fmt.Errorf("%s.secretInputBindings.%s capability secret source is unavailable", unitPath, targetRef)
			}
			sourceSecret, sourceExists := capabilitySecrets[binding.key]
			targetSecret, targetExists := secrets[targetRef]
			if !sourceExists || !targetExists {
				return fmt.Errorf("%s.secretInputBindings.%s does not resolve an exact source and target", unitPath, targetRef)
			}
			equal, err := canonicalEqual(sourceSecret, targetSecret)
			if err != nil {
				return err
			}
			if !equal {
				return fmt.Errorf("%s.secretRefs.%s is not the exact capability secret projection for module %q", unitPath, targetRef, moduleID)
			}
		}
	}
	return nil
}

// validateResolvedModulePlanInputProjection reconstructs every compiler-owned
// plan input from the persisted plan. Re-hashing a plan after changing,
// omitting, or widening planInputs therefore cannot manufacture authority.
//
//nolint:gocyclo // Persisted-plan rebound validation exhaustively compares every governed module input projection.
func validateResolvedModulePlanInputProjection(plan ResolvedPlan, module map[string]any, path string) error {
	source, err := modulePlanInputSourceFromResolvedPlan(plan)
	if err != nil {
		return err
	}
	moduleID, err := stringField(module, path, "id")
	if err != nil {
		return err
	}
	units, err := objectListField(module, path, "renderUnits")
	if err != nil {
		return err
	}
	for index, unit := range units {
		unitPath := fmt.Sprintf("%s.renderUnits[%d]", path, index)
		unitID, err := stringField(unit, unitPath, "id")
		if err != nil {
			return err
		}
		unitPath = path + ".renderUnits." + unitID
		refs, err := stringListField(unit, unitPath, "planInputRefs", false)
		if err != nil {
			return err
		}
		if normalized := sortStringsUnique(refs); len(normalized) != len(refs) {
			return fmt.Errorf("%s.planInputRefs contains duplicate or empty refs", unitPath)
		}
		inputs, err := objectField(unit, unitPath, "planInputs")
		if err != nil {
			return err
		}
		if !sameStringSet(mapKeys(inputs), refs) {
			return fmt.Errorf("%s.planInputs is not the exact 1:1 planInputRefs projection", unitPath)
		}
		for _, ref := range refs {
			want, err := source.resolve(ref, moduleID, module)
			if err != nil {
				return fmt.Errorf("recompute %s.planInputs.%s: %w", unitPath, ref, err)
			}
			equal, err := canonicalEqual(inputs[ref], want)
			if err != nil {
				return err
			}
			if !equal {
				return fmt.Errorf("%s.planInputs.%s is not the exact compiler-derived projection", unitPath, ref)
			}
		}
		bindings, err := moduleRenderInputBindings(unit, unitPath)
		if err != nil {
			return err
		}
		if len(bindings) == 0 {
			continue
		}
		values, err := objectField(unit, unitPath, "values")
		if err != nil {
			return err
		}
		identity, err := objectField(map[string]any(plan), "resolvedPlan", "identity")
		if err != nil {
			return err
		}
		identityTrust, err := objectField(map[string]any(plan), "resolvedPlan", "identityTrust")
		if err != nil {
			return err
		}
		failurePolicy, err := objectField(map[string]any(plan), "resolvedPlan", "failurePolicy")
		if err != nil {
			return err
		}
		controlPlane, err := objectField(map[string]any(plan), "resolvedPlan", "controlPlane")
		if err != nil {
			return err
		}
		data, err := objectField(map[string]any(plan), "resolvedPlan", "data")
		if err != nil {
			return err
		}
		sites, err := objectListField(map[string]any(plan), "resolvedPlan", "sites")
		if err != nil {
			return err
		}
		nodes, err := objectListField(map[string]any(plan), "resolvedPlan", "nodes")
		if err != nil {
			return err
		}
		stackID, err := stringField(map[string]any(plan), "resolvedPlan", "stackId")
		if err != nil {
			return err
		}
		network, err := objectField(map[string]any(plan), "resolvedPlan", "network")
		if err != nil {
			return err
		}
		gates, err := objectField(map[string]any(plan), "resolvedPlan", "gates")
		if err != nil {
			return err
		}
		install, err := objectField(map[string]any(plan), "resolvedPlan", "install")
		if err != nil {
			return err
		}
		system, err := objectField(map[string]any(plan), "resolvedPlan", "system")
		if err != nil {
			return err
		}
		storage, err := objectField(map[string]any(plan), "resolvedPlan", "storage")
		if err != nil {
			return err
		}
		kit, err := objectField(map[string]any(plan), "resolvedPlan", "kit")
		if err != nil {
			return err
		}
		workloads, err := objectListField(map[string]any(plan), "resolvedPlan", "workloads")
		if err != nil {
			return err
		}
		lifecycles, err := objectListField(map[string]any(plan), "resolvedPlan", "applicationLifecycles")
		if err != nil {
			return err
		}
		modules, err := objectListField(map[string]any(plan), "resolvedPlan", "modules")
		if err != nil {
			return err
		}
		planBackupPolicy, _, err := optionalObjectField(map[string]any(plan), "resolvedPlan", "backupPolicy")
		if err != nil {
			return err
		}
		bindingSource := moduleRenderInputSource{
			backupPolicy: planBackupPolicy,
			stackID:      stackID, kit: kit, sites: objectMapsAsAny(sites),
			identity: identity, identityTrust: identityTrust, controlPlane: controlPlane, data: data,
			failurePolicy: failurePolicy, network: network, gates: gates,
			install: install, system: system, storage: storage, nodes: objectMapsAsAny(nodes), workloads: objectMapsAsAny(workloads), lifecycles: objectMapsAsAny(lifecycles), modules: objectMapsAsAny(modules),
			dataProfile: plan["dataProfile"],
		}
		target := moduleRenderInputTarget{}
		for _, binding := range bindings {
			if binding.sourceRef != moduleInputSourceLocalKopiaBackup {
				continue
			}
			target, err = localKopiaRenderInputTarget(unit, unitPath)
			if err != nil {
				return err
			}
			break
		}
		for _, binding := range bindings {
			want, available, err := bindingSource.resolve(binding, moduleID, target)
			if err != nil {
				return fmt.Errorf("recompute %s.values.%s: %w", unitPath, binding.targetRef, err)
			}
			if !available {
				if binding.required {
					return fmt.Errorf("recompute %s.values.%s: required source %s is unavailable", unitPath, binding.targetRef, binding.sourceRef)
				}
				want = binding.defaultValue
			}
			have, exists := values[binding.targetRef]
			if !exists {
				return fmt.Errorf("%s.values.%s omits compiler-bound public input", unitPath, binding.targetRef)
			}
			equal, err := canonicalEqual(have, want)
			if err != nil {
				return err
			}
			if !equal {
				return fmt.Errorf("%s.values.%s is not the exact compiler-derived input binding", unitPath, binding.targetRef)
			}
		}
	}
	return nil
}
