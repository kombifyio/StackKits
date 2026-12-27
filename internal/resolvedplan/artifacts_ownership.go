package resolvedplan

import "fmt"

type moduleArtifactContract struct {
	generationArtifactRecord
	unitRef   string
	outputRef string
}

type moduleArtifactBinding struct {
	unitRef   string
	outputRef string
}

type moduleRenderUnitOutputs struct {
	kind      string
	outputs   map[string]struct{}
	instances []moduleRenderInstance
}

// validateCatalogGenerationArtifactUniqueness covers every governed module,
// including optional modules that are not selected in the current spec. CUE
// enforces the same catalog-wide ownership with exact and portable-case path
// uniqueness and file-tree closure; this Go check prevents a future alternate
// catalog loader from weakening that boundary.
func validateCatalogGenerationArtifactUniqueness(catalog Catalog) error {
	records := make([]generationArtifactRecord, 0, len(catalog.PlanArtifacts))
	for index, raw := range catalog.PlanArtifacts {
		record, _, err := parseGenerationArtifactMetadata(map[string]any(raw), fmt.Sprintf("catalog.planArtifacts[%d]", index), "path")
		if err != nil {
			return err
		}
		records = append(records, record)
	}
	for moduleIndex, module := range catalog.Modules {
		modulePath := fmt.Sprintf("catalog.modules[%d]", moduleIndex)
		support, err := objectField(map[string]any(module), modulePath, "realizationSupport")
		if err != nil {
			return err
		}
		artifacts, err := objectField(support, modulePath+".realizationSupport", "artifacts")
		if err != nil {
			return err
		}
		contracts, err := objectListField(artifacts, modulePath+".realizationSupport.artifacts", "contracts")
		if err != nil {
			return err
		}
		moduleRecords, err := parseCatalogModuleArtifactRecords(contracts, modulePath)
		if err != nil {
			return err
		}
		records = append(records, moduleRecords...)
	}
	return validateGenerationArtifactUniqueness(records)
}

func parseCatalogModuleArtifactRecords(contracts []map[string]any, modulePath string) ([]generationArtifactRecord, error) {
	records := make([]generationArtifactRecord, 0, len(contracts))
	for index, raw := range contracts {
		contractPath := fmt.Sprintf("%s.realizationSupport.artifacts.contracts[%d]", modulePath, index)
		contract, _, err := parseModuleArtifactContract(raw, contractPath)
		if err != nil {
			return nil, err
		}
		contract.path = contract.outputRef
		records = append(records, contract.generationArtifactRecord)
	}
	return records, nil
}

func indexModuleArtifactOwnership(module, artifacts map[string]any, modulePath string) (map[string]struct{}, map[string]moduleArtifactBinding, map[string]moduleRenderUnitOutputs, error) {
	requiredRefs, err := stringListField(artifacts, modulePath+".realizationSupport.artifacts", "requiredRefs", false)
	if err != nil {
		return nil, nil, nil, err
	}
	required, err := uniqueStringSet(requiredRefs, modulePath+".realizationSupport.artifacts.requiredRefs")
	if err != nil {
		return nil, nil, nil, err
	}
	bindings, err := indexModuleArtifactBindings(artifacts, modulePath)
	if err != nil {
		return nil, nil, nil, err
	}
	units, err := indexModuleRenderUnitOutputs(module, modulePath)
	return required, bindings, units, err
}

func indexModuleArtifactBindings(artifacts map[string]any, modulePath string) (map[string]moduleArtifactBinding, error) {
	rawBindings, err := objectListField(artifacts, modulePath+".realizationSupport.artifacts", "outputBindings")
	if err != nil {
		return nil, err
	}
	bindings := make(map[string]moduleArtifactBinding, len(rawBindings))
	for index, raw := range rawBindings {
		bindingPath := fmt.Sprintf("%s.realizationSupport.artifacts.outputBindings[%d]", modulePath, index)
		artifactRef, err := stringField(raw, bindingPath, "artifactRef")
		if err != nil {
			return nil, err
		}
		unitRef, err := stringField(raw, bindingPath, "unitRef")
		if err != nil {
			return nil, err
		}
		outputRef, err := stringField(raw, bindingPath, "outputRef")
		if err != nil {
			return nil, err
		}
		if _, duplicate := bindings[artifactRef]; duplicate {
			return nil, fail(ErrContractConflict, bindingPath+".artifactRef", "artifact %q is bound more than once", artifactRef)
		}
		bindings[artifactRef] = moduleArtifactBinding{unitRef: unitRef, outputRef: outputRef}
	}
	return bindings, nil
}

func indexModuleRenderUnitOutputs(module map[string]any, modulePath string) (map[string]moduleRenderUnitOutputs, error) {
	rawUnits, err := objectListField(module, modulePath, "renderUnits")
	if err != nil {
		return nil, err
	}
	units := make(map[string]moduleRenderUnitOutputs, len(rawUnits))
	for index, raw := range rawUnits {
		unitPath := fmt.Sprintf("%s.renderUnits[%d]", modulePath, index)
		unitID, err := stringField(raw, unitPath, "id")
		if err != nil {
			return nil, err
		}
		kind, err := stringField(raw, unitPath, "kind")
		if err != nil {
			return nil, err
		}
		outputs, err := stringListField(raw, unitPath, "outputs", true)
		if err != nil {
			return nil, err
		}
		outputSet, err := uniqueStringSet(outputs, unitPath+".outputs")
		if err != nil {
			return nil, err
		}
		if _, duplicate := units[unitID]; duplicate {
			return nil, fail(ErrContractConflict, unitPath+".id", "render unit %q is declared more than once", unitID)
		}
		instances, err := parseModuleRenderInstances(raw, unitPath, unitID, outputSet)
		if err != nil {
			return nil, err
		}
		units[unitID] = moduleRenderUnitOutputs{kind: kind, outputs: outputSet, instances: instances}
	}
	return units, nil
}

func validateModuleArtifactOwnership(contract moduleArtifactContract, contractPath, target string, targets []string, required map[string]struct{}, bindings map[string]moduleArtifactBinding, units map[string]moduleRenderUnitOutputs) error {
	if !contains(targets, target) {
		return fail(ErrUnrealizedModule, contractPath+".compatibleTargets", "selected module artifact %q is incompatible with generation target %q", contract.id, target)
	}
	if _, exists := required[contract.id]; !exists {
		return fail(ErrContractConflict, contractPath+".id", "artifact %q is not declared in requiredRefs", contract.id)
	}
	binding, exists := bindings[contract.id]
	if !exists || binding.unitRef != contract.unitRef || binding.outputRef != contract.outputRef {
		return fail(ErrContractConflict, contractPath, "artifact %q ownership drifts from its output binding", contract.id)
	}
	unit, exists := units[contract.unitRef]
	if !exists {
		return fail(ErrContractConflict, contractPath+".unitRef", "artifact %q references unknown render unit %q", contract.id, contract.unitRef)
	}
	if _, exists := unit.outputs[contract.outputRef]; !exists {
		return fail(ErrContractConflict, contractPath+".outputRef", "artifact %q references undeclared output %q", contract.id, contract.outputRef)
	}
	if artifactKindRequiresMatchingUnit(contract.kind) && contract.kind != unit.kind {
		return fail(ErrContractConflict, contractPath+".kind", "artifact kind %q does not match owning render-unit kind %q", contract.kind, unit.kind)
	}
	return nil
}

func uniqueStringSet(values []string, valuePath string) (map[string]struct{}, error) {
	result := make(map[string]struct{}, len(values))
	for index, value := range values {
		if _, duplicate := result[value]; duplicate {
			return nil, fail(ErrContractConflict, fmt.Sprintf("%s[%d]", valuePath, index), "value %q is duplicated", value)
		}
		result[value] = struct{}{}
	}
	return result, nil
}

func artifactKindRequiresMatchingUnit(kind string) bool {
	return kind == "compose" || kind == "opentofu" || kind == "terramate" || kind == "native-config"
}
