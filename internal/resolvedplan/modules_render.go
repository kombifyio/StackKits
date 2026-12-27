package resolvedplan

import (
	"fmt"
	"sort"
)

func resolveModuleRenderUnits(moduleID string, contract map[string]any, rawIntent any, capabilitySecretRefs map[string]any, placement moduleRenderPlacementContext, generationTarget string) ([]any, map[string]struct{}, moduleDeclaredInputs, map[string]any, error) {
	units, err := objectListField(contract, "catalog.modules."+moduleID, "renderUnits")
	if err != nil {
		return nil, nil, moduleDeclaredInputs{}, nil, err
	}
	units, selectedUnitIDs, resolvedVariant, err := selectExplicitModuleRenderVariant(moduleID, contract, units, generationTarget)
	if err != nil {
		return nil, nil, moduleDeclaredInputs{}, nil, err
	}
	defaults, err := resolveModuleInputDefaults(moduleID, contract)
	if err != nil {
		return nil, nil, moduleDeclaredInputs{}, nil, err
	}
	intent, err := resolveModuleRenderIntent(moduleID, rawIntent)
	if err != nil {
		return nil, nil, moduleDeclaredInputs{}, nil, err
	}
	indexed, declared, err := indexModuleRenderUnits(moduleID, units)
	if err != nil {
		return nil, nil, moduleDeclaredInputs{}, nil, err
	}
	defaults = selectModuleDefaults(defaults, declared)
	if err := validateModuleRenderInputs(moduleID, defaults, intent, declared); err != nil {
		return nil, nil, moduleDeclaredInputs{}, nil, err
	}
	for key, value := range capabilitySecretRefs {
		if _, overridden := intent.secretRefs[key]; overridden {
			return nil, nil, moduleDeclaredInputs{}, nil, fail(ErrUnrealizedModule, "spec.modules."+moduleID+".secretRefs."+key, "compiler-bound capability secret cannot be overridden")
		}
		intent.secretRefs[key] = value
	}
	resolved, err := lowerModuleRenderUnits(moduleID, indexed, mergeModuleValues(defaults, withoutComponentRelease(intent.settings)), intent.secretRefs, placement)
	return resolved, selectedUnitIDs, declared, resolvedVariant, err
}

func resolveModuleInputDefaults(moduleID string, contract map[string]any) (map[string]any, error) {
	defaults, exists, err := optionalObjectField(contract, "catalog.modules."+moduleID, "inputDefaults")
	if err != nil || !exists {
		return map[string]any{}, err
	}
	return cloneObject(defaults, false)
}

func resolveModuleRenderIntent(moduleID string, rawIntent any) (moduleRenderIntent, error) {
	result := moduleRenderIntent{settings: map[string]any{}, secretRefs: map[string]any{}}
	if rawIntent == nil {
		return result, nil
	}
	intentPath := "spec.modules." + moduleID
	intent, err := asObject(rawIntent, intentPath)
	if err != nil {
		return result, err
	}
	if _, exists := intent["runtimeProfile"]; exists {
		return result, fail(ErrUnrealizedModule, intentPath+".runtimeProfile", "runtime profiles require a governed profile contract")
	}
	if result.settings, err = cloneOptionalModuleIntentObject(intent, intentPath, "settings"); err != nil {
		return result, err
	}
	result.secretRefs, err = cloneOptionalModuleIntentObject(intent, intentPath, "secretRefs")
	return result, err
}

func cloneOptionalModuleIntentObject(intent map[string]any, intentPath, field string) (map[string]any, error) {
	value, exists, err := optionalObjectField(intent, intentPath, field)
	if err != nil || !exists {
		return map[string]any{}, err
	}
	return cloneObject(value, false)
}

func indexModuleRenderUnits(moduleID string, units []map[string]any) ([]indexedModuleRenderUnit, moduleDeclaredInputs, error) {
	indexed := make([]indexedModuleRenderUnit, 0, len(units))
	declared := moduleDeclaredInputs{public: map[string]struct{}{}, secret: map[string]struct{}{}, plan: map[string]struct{}{}, bound: map[string]struct{}{}, secretBound: map[string]struct{}{}}
	seen := make(map[string]struct{}, len(units))
	for index, unit := range units {
		unitPath := fmt.Sprintf("catalog.modules.%s.renderUnits[%d]", moduleID, index)
		unitID, err := stringField(unit, unitPath, "id")
		if err != nil {
			return nil, declared, err
		}
		if _, duplicate := seen[unitID]; duplicate {
			return nil, declared, fail(ErrContractConflict, unitPath+".id", "render unit %q is duplicated", unitID)
		}
		seen[unitID] = struct{}{}
		if err := collectModuleUnitInputs(unit, unitPath, declared); err != nil {
			return nil, declared, err
		}
		indexed = append(indexed, indexedModuleRenderUnit{id: unitID, unit: unit})
	}
	return indexed, declared, nil
}

func collectModuleUnitInputs(unit map[string]any, unitPath string, declared moduleDeclaredInputs) error {
	publicRefs, err := stringListField(unit, unitPath, "publicInputRefs", false)
	if err != nil {
		return err
	}
	secretRefs, err := stringListField(unit, unitPath, "secretInputRefs", false)
	if err != nil {
		return err
	}
	planRefs, err := stringListField(unit, unitPath, "planInputRefs", false)
	if err != nil {
		return err
	}
	planRefs, err = validateModulePlanInputRefs(planRefs, unitPath+".planInputRefs")
	if err != nil {
		return err
	}
	bindings, err := moduleRenderInputBindings(unit, unitPath)
	if err != nil {
		return err
	}
	for _, inputRef := range publicRefs {
		declared.public[inputRef] = struct{}{}
	}
	for _, inputRef := range secretRefs {
		declared.secret[inputRef] = struct{}{}
	}
	for _, inputRef := range planRefs {
		declared.plan[inputRef] = struct{}{}
	}
	for _, binding := range bindings {
		declared.bound[binding.targetRef] = struct{}{}
	}
	secretBindings, err := moduleRenderSecretInputBindings(unit, unitPath)
	if err != nil {
		return err
	}
	for targetRef := range secretBindings {
		declared.secretBound[targetRef] = struct{}{}
	}
	return nil
}

func validateModuleRenderInputs(moduleID string, defaults map[string]any, intent moduleRenderIntent, declared moduleDeclaredInputs) error {
	for inputRef := range declared.public {
		if _, conflict := declared.secret[inputRef]; conflict {
			return fail(ErrContractConflict, "catalog.modules."+moduleID+".renderUnits", "input %q is declared as both public and secret", inputRef)
		}
		if _, conflict := declared.plan[inputRef]; conflict {
			return fail(ErrContractConflict, "catalog.modules."+moduleID+".renderUnits", "input %q is declared as both public and compiler-owned plan input", inputRef)
		}
	}
	for inputRef := range declared.secret {
		if _, conflict := declared.plan[inputRef]; conflict {
			return fail(ErrContractConflict, "catalog.modules."+moduleID+".renderUnits", "input %q is declared as both secret and compiler-owned plan input", inputRef)
		}
	}
	if err := validateModulePublicValues("catalog.modules."+moduleID+".inputDefaults", defaults, declared, ErrContractConflict); err != nil {
		return err
	}
	if err := validateModulePublicValues("spec.modules."+moduleID+".settings", withoutComponentRelease(intent.settings), declared, ErrUnrealizedModule); err != nil {
		return err
	}
	for key := range intent.secretRefs {
		if _, bound := declared.secretBound[key]; bound {
			return fail(ErrUnrealizedModule, "spec.modules."+moduleID+".secretRefs."+key, "compiler-bound capability secret cannot be set by module intent")
		}
		if _, exists := declared.secret[key]; !exists {
			return fail(ErrUnrealizedModule, "spec.modules."+moduleID+".secretRefs."+key, "secret input is not declared by any render unit")
		}
	}
	return nil
}

func validateModulePublicValues(valuePath string, values map[string]any, declared moduleDeclaredInputs, code ErrorCode) error {
	for key := range values {
		if _, bound := declared.bound[key]; bound {
			return fail(code, valuePath+"."+key, "compiler-bound public input cannot be set by module defaults or StackSpec settings")
		}
		if _, secret := declared.secret[key]; secret {
			return fail(code, valuePath+"."+key, "secret input must use spec.modules secretRefs")
		}
		if _, exists := declared.public[key]; !exists {
			return fail(code, valuePath+"."+key, "input is not declared as public by any render unit")
		}
	}
	return nil
}

func mergeModuleValues(defaults, settings map[string]any) map[string]any {
	for key, value := range settings {
		defaults[key] = value
	}
	return defaults
}

func lowerModuleRenderUnits(moduleID string, indexed []indexedModuleRenderUnit, values, secretRefs map[string]any, placement moduleRenderPlacementContext) ([]any, error) {
	sort.Slice(indexed, func(i, j int) bool { return indexed[i].id < indexed[j].id })
	resolved := make([]any, 0, len(indexed))
	for _, indexedUnit := range indexed {
		unit, err := resolveModuleRenderUnit(moduleID, indexedUnit.unit, values, secretRefs, placement)
		if err != nil {
			return nil, err
		}
		resolved = append(resolved, unit)
	}
	return resolved, nil
}

func resolveModuleRenderUnit(moduleID string, contract, moduleValues, moduleSecretRefs map[string]any, placement moduleRenderPlacementContext) (map[string]any, error) {
	unitID, err := stringField(contract, "catalog.modules."+moduleID+".renderUnits", "id")
	if err != nil {
		return nil, err
	}
	unitPath := "catalog.modules." + moduleID + ".renderUnits." + unitID
	if _, legacy := contract["defaultValues"]; legacy {
		return nil, fail(ErrContractConflict, unitPath+".defaultValues", "per-unit defaults are forbidden; use module inputDefaults")
	}
	resolved, err := cloneObject(contract, true)
	if err != nil {
		return nil, err
	}
	publicInputRefs, err := stringListField(contract, unitPath, "publicInputRefs", false)
	if err != nil {
		return nil, err
	}
	secretInputRefs, err := stringListField(contract, unitPath, "secretInputRefs", false)
	if err != nil {
		return nil, err
	}
	planInputRefs, err := stringListField(contract, unitPath, "planInputRefs", false)
	if err != nil {
		return nil, err
	}
	outputs, err := stringListField(contract, unitPath, "outputs", true)
	if err != nil {
		return nil, err
	}
	publicInputRefs = sortStringsUnique(publicInputRefs)
	secretInputRefs = sortStringsUnique(secretInputRefs)
	planInputRefs, err = validateModulePlanInputRefs(planInputRefs, unitPath+".planInputRefs")
	if err != nil {
		return nil, err
	}
	inputBindings, err := moduleRenderInputBindings(contract, unitPath)
	if err != nil {
		return nil, err
	}
	outputs = sortStringsUnique(outputs)
	resolved["publicInputRefs"] = stringSliceAny(publicInputRefs)
	resolved["secretInputRefs"] = stringSliceAny(secretInputRefs)
	resolved["planInputRefs"] = stringSliceAny(planInputRefs)
	resolved["inputBindings"] = moduleRenderInputBindingsAny(inputBindings)
	// The compiler attaches this closed projection only after bridge, identity,
	// data, and topology resolution. It is never populated from module intent.
	resolved["planInputs"] = map[string]any{}
	resolved["outputs"] = stringSliceAny(outputs)

	values := map[string]any{}
	for _, inputRef := range publicInputRefs {
		if value, exists := moduleValues[inputRef]; exists {
			values[inputRef] = value
		}
	}
	secretRefs := map[string]any{}
	for _, inputRef := range secretInputRefs {
		value, exists := moduleSecretRefs[inputRef]
		if !exists {
			return nil, fail(ErrUnrealizedModule, "spec.modules."+moduleID+".secretRefs", "required secret reference %q for render unit %q is missing", inputRef, unitID)
		}
		secretRefs[inputRef] = value
	}
	resolved["values"] = values
	resolved["secretRefs"] = secretRefs
	resolvedPlacement, siteRefs, nodeRefs, daemonBindings, err := resolveModuleRenderUnitPlacement(moduleID, unitID, contract, placement)
	if err != nil {
		return nil, err
	}
	resolved["placement"] = resolvedPlacement
	resolved["siteRefs"] = stringSliceAny(siteRefs)
	resolved["nodeRefs"] = stringSliceAny(nodeRefs)
	resolved["daemonBindings"] = daemonBindings
	instances, err := resolveModuleRenderUnitInstances(moduleID, unitID, resolvedPlacement, placement, daemonBindings)
	if err != nil {
		return nil, err
	}
	resolved["instances"] = instances
	if err := normalizeRuntimeListenerContracts(resolved, unitPath, placement.kitSlug); err != nil {
		return nil, err
	}
	if err := normalizeResolvedUnitInterfaces(resolved, unitPath); err != nil {
		return nil, err
	}
	return resolved, nil
}
