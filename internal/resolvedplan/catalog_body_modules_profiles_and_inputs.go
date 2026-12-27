package resolvedplan

import "fmt"

// validateResolvedModuleProfileBindings binds every selected resource profile
// back to the exact catalog body. Profile-derived runtime requirements are the
// only allowed departure from the module's legacy top-level requirements.
func validateResolvedModuleProfileBindings(module, contract map[string]any, path, expectedSource string) error {
	profileID, hasProfile, err := optionalStringField(module, path, "computeProfile")
	if err != nil {
		return err
	}
	binding, hasBinding, err := optionalObjectField(module, path, "computeProfileBinding")
	if err != nil {
		return err
	}
	profileHash, hasHash, err := optionalStringField(module, path, "computeProfileHash")
	if err != nil {
		return err
	}
	source, hasSource, err := optionalStringField(module, path, "computeProfileSource")
	if err != nil {
		return err
	}
	if !hasProfile {
		if _, declaresProfiles := contract["computeProfiles"]; declaresProfiles {
			return fmt.Errorf("%s omits the module's required compute-profile binding", path)
		}
		if hasBinding || hasHash || hasSource {
			return fmt.Errorf("%s has an incomplete compute-profile binding", path)
		}
		if err := requireCatalogOptionalObjectField(module, contract, path, "runtimeRequirements"); err != nil {
			return err
		}
	} else {
		if !hasBinding || !hasHash || !hasSource {
			return fmt.Errorf("%s compute profile %q has no complete body/hash/source binding", path, profileID)
		}
		if source != expectedSource {
			return fmt.Errorf("%s.computeProfileSource does not match the StackSpec compatibility contract", path)
		}
		profiles, declared, err := optionalObjectField(contract, "catalog.modules", "computeProfiles")
		if err != nil {
			return err
		}
		if !declared {
			return fmt.Errorf("%s selects compute profile %q but the bound module has no compute profiles", path, profileID)
		}
		rawProfile, exists := profiles[profileID]
		if !exists {
			return fmt.Errorf("%s selects compute profile %q outside the bound module body", path, profileID)
		}
		expectedProfile, err := asObject(rawProfile, "catalog.modules.computeProfiles."+profileID)
		if err != nil {
			return err
		}
		if expectedSource == "catalog" {
			if err := requireExecutableModuleProfile(expectedProfile, path+".computeProfile", true); err != nil {
				return err
			}
		}
		expectedProfile, err = cloneObject(expectedProfile, true)
		if err != nil {
			return err
		}
		expectedHash, err := moduleProfileHash(path+"."+profileID, expectedProfile)
		if err != nil {
			return err
		}
		expectedProfile["profileHash"] = expectedHash
		if profileHash != expectedHash {
			return fmt.Errorf("%s.computeProfileHash does not match the bound profile body", path)
		}
		if equal, err := canonicalEqual(binding, expectedProfile); err != nil {
			return err
		} else if !equal {
			return fmt.Errorf("%s.computeProfileBinding does not match the bound profile body", path)
		}
		expectedRequirements, err := runtimeRequirementsForProfile(path, contract, expectedProfile)
		if err != nil {
			return err
		}
		actualRequirements, hasRequirements, err := optionalObjectField(module, path, "runtimeRequirements")
		if err != nil {
			return err
		}
		if (expectedRequirements != nil) != hasRequirements {
			return fmt.Errorf("%s.runtimeRequirements presence does not match the bound compute profile", path)
		}
		if hasRequirements {
			if equal, err := canonicalEqual(actualRequirements, expectedRequirements); err != nil {
				return err
			} else if !equal {
				return fmt.Errorf("%s.runtimeRequirements does not match the bound compute profile", path)
			}
		}
	}
	for _, axis := range []struct {
		idField, hashField, bindingField, contractField string
	}{
		{"storageProfile", "storageProfileHash", "storageProfileBinding", "storageProfiles"},
		{"acceleratorProfile", "acceleratorProfileHash", "acceleratorProfileBinding", "acceleratorProfiles"},
	} {
		selectedID, selected, err := optionalStringField(module, path, axis.idField)
		if err != nil {
			return err
		}
		hash, hasAxisHash, err := optionalStringField(module, path, axis.hashField)
		if err != nil {
			return err
		}
		axisBinding, hasAxisBinding, err := optionalObjectField(module, path, axis.bindingField)
		if err != nil {
			return err
		}
		if !selected {
			// No accelerator profile is the CPU runtime; storage stays required.
			if _, declared := contract[axis.contractField]; declared && expectedSource == "catalog" && axis.contractField != "acceleratorProfiles" {
				return fmt.Errorf("%s omits the module's required %s binding", path, axis.idField)
			}
			if hasAxisHash || hasAxisBinding {
				return fmt.Errorf("%s has an incomplete %s binding", path, axis.idField)
			}
			continue
		}
		if !hasAxisHash || !hasAxisBinding {
			return fmt.Errorf("%s %s %q has no complete body/hash binding", path, axis.idField, selectedID)
		}
		profiles, declared, err := optionalObjectField(contract, "catalog.modules", axis.contractField)
		if err != nil {
			return err
		}
		if !declared {
			return fmt.Errorf("%s selects %s %q but the bound module has no %s", path, axis.idField, selectedID, axis.contractField)
		}
		rawProfile, exists := profiles[selectedID]
		if !exists {
			return fmt.Errorf("%s selects %s %q outside the bound module body", path, axis.idField, selectedID)
		}
		expectedProfile, err := asObject(rawProfile, "catalog.modules."+axis.contractField+"."+selectedID)
		if err != nil {
			return err
		}
		if expectedSource == "catalog" {
			if err := requireExecutableModuleProfile(expectedProfile, path+"."+axis.idField, false); err != nil {
				return err
			}
		}
		expectedProfile, err = cloneObject(expectedProfile, true)
		if err != nil {
			return err
		}
		expectedHash, err := moduleProfileHash(path+"."+axis.contractField+"."+selectedID, expectedProfile)
		if err != nil {
			return err
		}
		expectedProfile["profileHash"] = expectedHash
		if hash != expectedHash {
			return fmt.Errorf("%s.%s does not match the bound profile body", path, axis.hashField)
		}
		if equal, err := canonicalEqual(axisBinding, expectedProfile); err != nil {
			return err
		} else if !equal {
			return fmt.Errorf("%s.%s does not match the bound profile body", path, axis.bindingField)
		}
	}
	return nil
}

//nolint:gocyclo // Input projection intentionally checks presence, classification, defaults, and exact catalog equality together.
func validateResolvedModuleInputProjection(module, contract map[string]any, path string) error {
	defaults, hasDefaults, err := optionalObjectField(contract, "catalog.modules", "inputDefaults")
	if err != nil {
		return err
	}
	if !hasDefaults {
		defaults = map[string]any{}
	}
	units, err := objectListField(module, path, "renderUnits")
	if err != nil {
		return err
	}
	type resolvedUnitInputs struct {
		id         string
		publicRefs []string
		secretRefs []string
		values     map[string]any
		secrets    map[string]any
	}
	resolvedUnits := make([]resolvedUnitInputs, 0, len(units))
	publicValues := map[string]any{}
	secretValues := map[string]any{}
	publicPresent := map[string]bool{}
	for index, unit := range units {
		unitPath := fmt.Sprintf("%s.renderUnits[%d]", path, index)
		id, err := stringField(unit, unitPath, "id")
		if err != nil {
			return err
		}
		publicRefs, err := stringListField(unit, unitPath, "publicInputRefs", false)
		if err != nil {
			return err
		}
		secretRefs, err := stringListField(unit, unitPath, "secretInputRefs", false)
		if err != nil {
			return err
		}
		values, err := objectField(unit, unitPath, "values")
		if err != nil {
			return err
		}
		secrets, err := objectField(unit, unitPath, "secretRefs")
		if err != nil {
			return err
		}
		resolvedUnits = append(resolvedUnits, resolvedUnitInputs{id: id, publicRefs: publicRefs, secretRefs: secretRefs, values: values, secrets: secrets})
		for key, value := range values {
			publicPresent[key] = true
			if first, exists := publicValues[key]; exists {
				equal, err := canonicalEqual(first, value)
				if err != nil {
					return err
				}
				if !equal {
					return fmt.Errorf("%s public input %q resolves differently across render units", path, key)
				}
			} else {
				publicValues[key] = value
			}
		}
		for key, value := range secrets {
			if first, exists := secretValues[key]; exists {
				equal, err := canonicalEqual(first, value)
				if err != nil {
					return err
				}
				if !equal {
					return fmt.Errorf("%s secret input %q resolves differently across render units", path, key)
				}
			} else {
				secretValues[key] = value
			}
		}
	}
	for _, unit := range resolvedUnits {
		for _, inputRef := range unit.publicRefs {
			_, defaulted := defaults[inputRef]
			if !defaulted && !publicPresent[inputRef] {
				continue
			}
			if _, exists := unit.values[inputRef]; !exists {
				return fmt.Errorf("%s.renderUnits.%s.values omits module-level public input %q", path, unit.id, inputRef)
			}
		}
		for _, inputRef := range unit.secretRefs {
			if _, exists := unit.secrets[inputRef]; !exists {
				return fmt.Errorf("%s.renderUnits.%s.secretRefs omits required module-level secret input %q", path, unit.id, inputRef)
			}
		}
	}
	return nil
}
