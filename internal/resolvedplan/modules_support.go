package resolvedplan

import "fmt"

type moduleDeclaredInputs struct {
	public      map[string]struct{}
	secret      map[string]struct{}
	plan        map[string]struct{}
	bound       map[string]struct{}
	secretBound map[string]struct{}
}

func selectModuleDefaults(defaults map[string]any, declared moduleDeclaredInputs) map[string]any {
	selected := make(map[string]any, len(defaults))
	for key, value := range defaults {
		if _, exists := declared.public[key]; exists {
			selected[key] = value
		}
	}
	return selected
}

func selectModuleRealizationSupport(moduleID string, support map[string]any, selectedUnitIDs map[string]struct{}, declared moduleDeclaredInputs, variant map[string]any, generationTarget string) error {
	path := "catalog.modules." + moduleID + ".realizationSupport"
	if inputs, err := objectField(support, path, "inputs"); err != nil {
		return err
	} else if err := selectSupportRequiredRefs(inputs, path+".inputs", declared.public, declared.secret); err != nil {
		return err
	}
	if planInputs, err := objectField(support, path, "planInputs"); err != nil {
		return err
	} else if err := selectSupportRequiredRefs(planInputs, path+".planInputs", declared.plan); err != nil {
		return err
	}

	artifacts, err := objectField(support, path, "artifacts")
	if err != nil {
		return err
	}
	contracts, err := objectListField(artifacts, path+".artifacts", "contracts")
	if err != nil {
		return err
	}
	selectedContracts := make([]any, 0, len(contracts))
	selectedArtifactIDs := make(map[string]struct{}, len(contracts))
	var explicitArtifactIDs map[string]struct{}
	if variant != nil {
		artifactRefs, err := stringListField(variant, path, "artifactRefs", true)
		if err != nil {
			return err
		}
		explicitArtifactIDs, err = uniqueStringSet(artifactRefs, path+".artifactRefs")
		if err != nil {
			return err
		}
		if err := validateVariantInputRefs(moduleID, variant, declared); err != nil {
			return err
		}
	}
	for index, contract := range contracts {
		contractPath := fmt.Sprintf("%s.artifacts.contracts[%d]", path, index)
		targets, err := stringListField(contract, contractPath, "compatibleTargets", true)
		if err != nil {
			return err
		}
		if !moduleArtifactSupportsTarget(contract, targets, generationTarget) {
			continue
		}
		artifactID, err := stringField(contract, contractPath, "id")
		if err != nil {
			return err
		}
		if explicitArtifactIDs != nil {
			if _, selected := explicitArtifactIDs[artifactID]; !selected {
				continue
			}
		}
		unitRef, err := stringField(contract, contractPath, "unitRef")
		if err != nil {
			return err
		}
		if _, exists := selectedUnitIDs[unitRef]; !exists {
			return fail(ErrContractConflict, contractPath+".unitRef", "artifact selected for target %q belongs to unselected render unit %q", generationTarget, unitRef)
		}
		// A ResolvedPlan records the selected artifact realization, not the
		// catalog's wider compatibility set. Keeping portable contracts
		// multi-target here makes the persisted plan non-canonical under the
		// governed #ResolvedPlan projection used by Day-2 commands.
		contract["compatibleTargets"] = stringSliceAny([]string{generationTarget})
		if contains(targets, generationTarget) {
			selectedContracts = append(selectedContracts, contract)
		} else {
			selectedContract, err := cloneObject(contract, true)
			if err != nil {
				return err
			}
			selectedContract["compatibleTargets"] = stringSliceAny([]string{generationTarget})
			selectedContracts = append(selectedContracts, selectedContract)
		}
		selectedArtifactIDs[artifactID] = struct{}{}
	}
	if explicitArtifactIDs != nil && len(selectedArtifactIDs) != len(explicitArtifactIDs) {
		return fail(ErrContractConflict, path+".artifacts.contracts", "render variant artifactRefs do not resolve exactly for target %q", generationTarget)
	}
	artifacts["contracts"] = selectedContracts
	if err := retainStringRefs(artifacts, path+".artifacts", "requiredRefs", selectedArtifactIDs); err != nil {
		return err
	}
	bindings, err := objectListField(artifacts, path+".artifacts", "outputBindings")
	if err != nil {
		return err
	}
	selectedBindings := make([]any, 0, len(bindings))
	for index, binding := range bindings {
		bindingPath := fmt.Sprintf("%s.artifacts.outputBindings[%d]", path, index)
		artifactRef, err := stringField(binding, bindingPath, "artifactRef")
		if err != nil {
			return err
		}
		unitRef, err := stringField(binding, bindingPath, "unitRef")
		if err != nil {
			return err
		}
		_, artifactSelected := selectedArtifactIDs[artifactRef]
		_, unitSelected := selectedUnitIDs[unitRef]
		if artifactSelected != unitSelected {
			return fail(ErrContractConflict, bindingPath, "artifact and render-unit target variants do not close over target %q", generationTarget)
		}
		if artifactSelected {
			selectedBindings = append(selectedBindings, binding)
		}
	}
	artifacts["outputBindings"] = selectedBindings
	return nil
}

func validateVariantInputRefs(moduleID string, variant map[string]any, declared moduleDeclaredInputs) error {
	path := "catalog.modules." + moduleID + ".renderVariant"
	for _, field := range []struct {
		name string
		set  map[string]struct{}
	}{{"publicInputRefs", declared.public}, {"secretInputRefs", declared.secret}, {"planInputRefs", declared.plan}} {
		refs, err := stringListField(variant, path, field.name, false)
		if err != nil {
			return err
		}
		refsSet, err := uniqueStringSet(refs, path+"."+field.name)
		if err != nil {
			return err
		}
		if len(refsSet) != len(field.set) {
			return fail(ErrContractConflict, path+"."+field.name, "variant input projection is not exact")
		}
		for ref := range refsSet {
			if _, exists := field.set[ref]; !exists {
				return fail(ErrContractConflict, path+"."+field.name, "variant input projection contains undeclared ref %q", ref)
			}
		}
	}
	return nil
}

func selectSupportRequiredRefs(container map[string]any, path string, allowedSets ...map[string]struct{}) error {
	allowed := map[string]struct{}{}
	for _, values := range allowedSets {
		for value := range values {
			allowed[value] = struct{}{}
		}
	}
	return retainStringRefs(container, path, "requiredRefs", allowed)
}

func retainStringRefs(container map[string]any, path, field string, allowed map[string]struct{}) error {
	refs, err := stringListField(container, path, field, false)
	if err != nil {
		return err
	}
	selected := make([]string, 0, len(refs))
	for _, ref := range refs {
		if _, exists := allowed[ref]; exists {
			selected = append(selected, ref)
		}
	}
	container[field] = stringSliceAny(selected)
	return nil
}
