package resolvedplan

func moduleGenerationBlockers(module readinessModule, artifactIDs map[string]readinessArtifact, rendererID, outputRoot string) ([]executionReadinessBlocker, error) {
	if module.planOnly {
		return nil, nil
	}
	var blockers []executionReadinessBlocker
	if module.scope == "umbrella" {
		blockers = append(blockers, executionReadinessBlocker{code: "module-umbrella", refs: []string{module.ref}})
	}
	if module.level == "contract-only" {
		blockers = append(blockers, executionReadinessBlocker{code: "module-contract-only", refs: []string{module.ref}})
	}
	if len(module.units) == 0 {
		blockers = append(blockers, executionReadinessBlocker{code: "module-render-units-missing", refs: []string{module.ref}})
	}
	if module.level == "contract-only" {
		return blockers, nil
	}
	supported, err := supportedGenerationBlockers(module, artifactIDs, rendererID, outputRoot)
	return append(blockers, supported...), err
}

func supportedGenerationBlockers(module readinessModule, artifactIDs map[string]readinessArtifact, rendererID, outputRoot string) ([]executionReadinessBlocker, error) {
	var blockers []executionReadinessBlocker
	compatibleRenderers, err := stringListField(module.support, "modules."+module.id+".realizationSupport", "compatibleRendererRefs", true)
	if err != nil {
		return nil, err
	}
	for _, unit := range module.units {
		if unit.rendererRef != rendererID || !contains(compatibleRenderers, unit.rendererRef) {
			blockers = append(blockers, executionReadinessBlocker{code: "renderer-incompatible", refs: []string{module.ref, unit.ref, "renderer:" + rendererID}})
		}
	}
	inputBlockers, err := moduleInputBlockers(module)
	if err != nil {
		return nil, err
	}
	planInputBlockers, err := modulePlanInputBlockers(module)
	if err != nil {
		return nil, err
	}
	artifactBlockers, err := moduleArtifactBlockers(module, artifactIDs, outputRoot)
	if err != nil {
		return nil, err
	}
	blockers = append(blockers, inputBlockers...)
	blockers = append(blockers, planInputBlockers...)
	return append(blockers, artifactBlockers...), nil
}

func moduleInputBlockers(module readinessModule) ([]executionReadinessBlocker, error) {
	inputs, err := objectField(module.support, "modules."+module.id+".realizationSupport", "inputs")
	if err != nil {
		return nil, err
	}
	complete, err := boolFieldDefault(inputs, "modules."+module.id+".realizationSupport.inputs", "contractComplete", false)
	if err != nil {
		return nil, err
	}
	var blockers []executionReadinessBlocker
	if !complete {
		blockers = append(blockers, executionReadinessBlocker{code: "input-contract-incomplete", refs: []string{module.ref}})
	}
	requiredInputs, err := stringListField(inputs, "modules."+module.id+".realizationSupport.inputs", "requiredRefs", false)
	if err != nil {
		return nil, err
	}
	for _, inputRef := range requiredInputs {
		declared := false
		for _, unit := range module.units {
			if !contains(unit.publicInputRefs, inputRef) && !contains(unit.secretInputRefs, inputRef) {
				continue
			}
			declared = true
			_, inValues := unit.values[inputRef]
			_, inSecrets := unit.secretRefs[inputRef]
			if !inValues && !inSecrets {
				blockers = append(blockers, executionReadinessBlocker{code: "required-input-missing", refs: []string{module.ref, unit.ref, "input:" + module.id + "/" + inputRef}})
			}
		}
		if !declared {
			blockers = append(blockers, executionReadinessBlocker{code: "required-input-missing", refs: []string{module.ref, "input:" + module.id + "/" + inputRef}})
		}
	}
	for _, unit := range module.units {
		for _, inputRef := range unit.secretInputRefs {
			if _, exists := unit.secretRefs[inputRef]; !exists {
				blockers = append(blockers, executionReadinessBlocker{code: "required-input-missing", refs: []string{module.ref, unit.ref, "input:" + module.id + "/" + inputRef}})
			}
		}
	}
	return blockers, nil
}

func modulePlanInputBlockers(module readinessModule) ([]executionReadinessBlocker, error) {
	planInputs, exists, err := optionalObjectField(module.support, "modules."+module.id+".realizationSupport", "planInputs")
	if err != nil {
		return nil, err
	}
	if !exists {
		for _, unit := range module.units {
			if len(unit.planInputRefs) > 0 || len(unit.planInputs) > 0 {
				return []executionReadinessBlocker{{code: "input-contract-incomplete", refs: []string{module.ref}}}, nil
			}
		}
		return nil, nil
	}
	complete, err := boolFieldDefault(planInputs, "modules."+module.id+".realizationSupport.planInputs", "contractComplete", false)
	if err != nil {
		return nil, err
	}
	var blockers []executionReadinessBlocker
	if !complete {
		blockers = append(blockers, executionReadinessBlocker{code: "input-contract-incomplete", refs: []string{module.ref}})
	}
	requiredInputs, err := stringListField(planInputs, "modules."+module.id+".realizationSupport.planInputs", "requiredRefs", false)
	if err != nil {
		return nil, err
	}
	for _, inputRef := range requiredInputs {
		declared := false
		for _, unit := range module.units {
			if !contains(unit.planInputRefs, inputRef) {
				continue
			}
			declared = true
			if _, present := unit.planInputs[inputRef]; !present {
				blockers = append(blockers, executionReadinessBlocker{code: "required-input-missing", refs: []string{module.ref, unit.ref, "input:" + module.id + "/" + inputRef}})
			}
		}
		if !declared {
			blockers = append(blockers, executionReadinessBlocker{code: "required-input-missing", refs: []string{module.ref, "input:" + module.id + "/" + inputRef}})
		}
	}
	return blockers, nil
}

func moduleApplyBlockers(module readinessModule, evidenceRefs map[string]struct{}) ([]executionReadinessBlocker, error) {
	var blockers []executionReadinessBlocker
	if module.runtimeExecution == "executable" {
		var err error
		blockers, err = realizationApplyBlockers(
			module.level,
			module.ref,
			module.support,
			"modules."+module.id+".realizationSupport",
			"module-apply-support-missing",
			evidenceRefs,
		)
		if err != nil {
			return blockers, err
		}
	}
	if module.enforcementRequirement != nil {
		policyBlocker, err := unboundOwnerBlocker(module, module.enforcementRequirement, "enforcementRequirement", "policy-enforcement-owner-unbound", "enforcement:")
		if err != nil {
			return nil, err
		}
		if policyBlocker != nil {
			blockers = append(blockers, *policyBlocker)
		}
	}
	if module.runtimeOwnerRequirement != nil {
		runtimeBlocker, err := unboundOwnerBlocker(module, module.runtimeOwnerRequirement, "runtimeOwnerRequirement", "runtime-owner-unbound", "runtime-owner:")
		if err != nil {
			return nil, err
		}
		if runtimeBlocker != nil {
			blockers = append(blockers, *runtimeBlocker)
		}
	}
	homeAccessBlockers, err := missingHomeAccessBindingBlockers(module)
	if err != nil {
		return nil, err
	}
	blockers = append(blockers, homeAccessBlockers...)
	backupTargetBlockers, err := missingBackupTargetBindingBlockers(module)
	if err != nil {
		return nil, err
	}
	blockers = append(blockers, backupTargetBlockers...)
	homeBackupTargetBlockers, err := missingHomeBackupTargetBindingBlockers(module)
	if err != nil {
		return nil, err
	}
	blockers = append(blockers, homeBackupTargetBlockers...)
	federationLinkBlockers, err := missingFederationLinkBindingBlockers(module)
	if err != nil {
		return nil, err
	}
	blockers = append(blockers, federationLinkBlockers...)
	admissionBlocker, err := runtimeAdmissionBlocker(module)
	if err != nil {
		return nil, err
	}
	if admissionBlocker != nil {
		blockers = append(blockers, *admissionBlocker)
	}
	return blockers, nil
}

func runtimeAdmissionBlocker(module readinessModule) (*executionReadinessBlocker, error) {
	if module.runtimeAdmission == nil {
		return nil, nil
	}
	status, err := stringField(module.runtimeAdmission, "modules."+module.id+".runtimeAdmission", "status")
	if err != nil {
		return nil, err
	}
	switch status {
	case "ready":
		return nil, nil
	case "unverified":
		return &executionReadinessBlocker{code: "inventory-fact-unverified", refs: []string{module.ref}}, nil
	case "unsatisfied":
		return &executionReadinessBlocker{code: "runtime-capacity-unsatisfied", refs: []string{module.ref}}, nil
	default:
		return nil, fail(ErrContractConflict, "modules."+module.id+".runtimeAdmission.status", "unsupported runtime admission status %q", status)
	}
}
