package resolvedplan

func missingFederationLinkBindingBlockers(module readinessModule) ([]executionReadinessBlocker, error) {
	var blockers []executionReadinessBlocker
	for _, unit := range module.units {
		requirementsRaw, requiresLink := unit.planInputs["federationLinkRequirements"]
		if !requiresLink {
			continue
		}
		bindingsRaw, hasBindings := unit.planInputs["externalFederationLinkBindings"]
		if !hasBindings {
			return nil, fail(ErrContractConflict, "modules."+module.id+".renderUnits."+unit.id+".planInputs", "federation link requirement is missing its external binding projection")
		}
		requirements, err := asObject(requirementsRaw, "modules."+module.id+".renderUnits."+unit.id+".planInputs.federationLinkRequirements")
		if err != nil {
			return nil, err
		}
		bindings, err := asObject(bindingsRaw, "modules."+module.id+".renderUnits."+unit.id+".planInputs.externalFederationLinkBindings")
		if err != nil {
			return nil, err
		}
		for _, capabilityRef := range sortedStringMapKeys(requirements) {
			if _, bound := bindings[capabilityRef]; bound {
				continue
			}
			requirement, err := asObject(requirements[capabilityRef], "federationLinkRequirements."+capabilityRef)
			if err != nil {
				return nil, err
			}
			hash, err := stringField(requirement, "federationLinkRequirements."+capabilityRef, "requirementsHash")
			if err != nil {
				return nil, err
			}
			blockers = append(blockers, executionReadinessBlocker{
				code: "external-federation-link-binding-missing",
				refs: []string{module.ref, "capability:" + capabilityRef, "federation-link-requirement:" + hash},
			})
		}
	}
	return blockers, nil
}

func missingBackupTargetBindingBlockers(module readinessModule) ([]executionReadinessBlocker, error) {
	var blockers []executionReadinessBlocker
	for _, unit := range module.units {
		requirementsRaw, requiresTarget := unit.planInputs["backupTargetRequirements"]
		bindingsRaw, hasBindings := unit.planInputs["externalBackupTargetBindings"]
		if !requiresTarget {
			projectionRaw, hasProjection := unit.planInputs["cloudOffsiteBackup"]
			if !hasProjection {
				continue
			}
			projection, err := asObject(projectionRaw, "modules."+module.id+".renderUnits."+unit.id+".planInputs.cloudOffsiteBackup")
			if err != nil {
				return nil, err
			}
			requirementsRaw, requiresTarget = projection["requirements"]
			bindingsRaw, hasBindings = projection["bindings"]
		}
		if !requiresTarget {
			continue
		}
		if !hasBindings {
			return nil, fail(ErrContractConflict, "modules."+module.id+".renderUnits."+unit.id+".planInputs", "backup target requirement is missing its external binding projection")
		}
		requirements, err := asObject(requirementsRaw, "modules."+module.id+".renderUnits."+unit.id+".planInputs.backupTargetRequirements")
		if err != nil {
			return nil, err
		}
		bindings, err := asObject(bindingsRaw, "modules."+module.id+".renderUnits."+unit.id+".planInputs.externalBackupTargetBindings")
		if err != nil {
			return nil, err
		}
		for _, siteRef := range sortedStringMapKeys(requirements) {
			capabilityRequirements, err := asObject(requirements[siteRef], "backupTargetRequirements."+siteRef)
			if err != nil {
				return nil, err
			}
			capabilityBindings, _ := bindings[siteRef].(map[string]any)
			for _, capabilityRef := range sortedStringMapKeys(capabilityRequirements) {
				if _, bound := capabilityBindings[capabilityRef]; bound {
					continue
				}
				requirement, err := asObject(capabilityRequirements[capabilityRef], "backupTargetRequirements."+siteRef+"."+capabilityRef)
				if err != nil {
					return nil, err
				}
				hash, err := stringField(requirement, "backupTargetRequirements."+siteRef+"."+capabilityRef, "requirementsHash")
				if err != nil {
					return nil, err
				}
				blockers = append(blockers, executionReadinessBlocker{
					code: "external-backup-target-binding-missing",
					refs: []string{module.ref, "site:" + siteRef, "capability:" + capabilityRef, "backup-target-requirement:" + hash},
				})
			}
		}
	}
	return blockers, nil
}

func missingHomeBackupTargetBindingBlockers(module readinessModule) ([]executionReadinessBlocker, error) {
	var blockers []executionReadinessBlocker
	for _, unit := range module.units {
		requirementsRaw, requiresTarget := unit.planInputs["homeBackupTargetRequirements"]
		if !requiresTarget {
			continue
		}
		bindingsRaw, hasBindings := unit.planInputs["externalHomeBackupTargetBindings"]
		if !hasBindings {
			return nil, fail(ErrContractConflict, "modules."+module.id+".renderUnits."+unit.id+".planInputs", "Home backup target requirement is missing its external binding projection")
		}
		requirements, err := asObject(requirementsRaw, "modules."+module.id+".renderUnits."+unit.id+".planInputs.homeBackupTargetRequirements")
		if err != nil {
			return nil, err
		}
		bindings, err := asObject(bindingsRaw, "modules."+module.id+".renderUnits."+unit.id+".planInputs.externalHomeBackupTargetBindings")
		if err != nil {
			return nil, err
		}
		for _, siteRef := range sortedStringMapKeys(requirements) {
			capabilityRequirements, err := asObject(requirements[siteRef], "homeBackupTargetRequirements."+siteRef)
			if err != nil {
				return nil, err
			}
			capabilityBindings, _ := bindings[siteRef].(map[string]any)
			for _, capabilityRef := range sortedStringMapKeys(capabilityRequirements) {
				if _, bound := capabilityBindings[capabilityRef]; bound {
					continue
				}
				requirement, err := asObject(capabilityRequirements[capabilityRef], "homeBackupTargetRequirements."+siteRef+"."+capabilityRef)
				if err != nil {
					return nil, err
				}
				hash, err := stringField(requirement, "homeBackupTargetRequirements."+siteRef+"."+capabilityRef, "requirementsHash")
				if err != nil {
					return nil, err
				}
				blockers = append(blockers, executionReadinessBlocker{code: "external-home-backup-target-binding-missing", refs: []string{module.ref, "site:" + siteRef, "capability:" + capabilityRef, "home-backup-target-requirement:" + hash}})
			}
		}
	}
	return blockers, nil
}

func missingHomeAccessBindingBlockers(module readinessModule) ([]executionReadinessBlocker, error) {
	var blockers []executionReadinessBlocker
	for _, unit := range module.units {
		requirementsRaw, requiresHomeAccess := unit.planInputs["homeAccessRequirements"]
		if !requiresHomeAccess {
			continue
		}
		bindingsRaw, hasBindingProjection := unit.planInputs["externalHomeAccessBindings"]
		if !hasBindingProjection {
			return nil, fail(ErrContractConflict, "modules."+module.id+".renderUnits."+unit.id+".planInputs", "Home access requirement is missing its external binding projection")
		}
		requirements, err := asObject(requirementsRaw, "modules."+module.id+".renderUnits."+unit.id+".planInputs.homeAccessRequirements")
		if err != nil {
			return nil, err
		}
		bindings, err := asObject(bindingsRaw, "modules."+module.id+".renderUnits."+unit.id+".planInputs.externalHomeAccessBindings")
		if err != nil {
			return nil, err
		}
		for _, siteRef := range sortedStringMapKeys(requirements) {
			capabilityRequirements, err := asObject(requirements[siteRef], "homeAccessRequirements."+siteRef)
			if err != nil {
				return nil, err
			}
			capabilityBindings, _ := bindings[siteRef].(map[string]any)
			for _, capabilityRef := range sortedStringMapKeys(capabilityRequirements) {
				if _, bound := capabilityBindings[capabilityRef]; bound {
					continue
				}
				requirement, err := asObject(capabilityRequirements[capabilityRef], "homeAccessRequirements."+siteRef+"."+capabilityRef)
				if err != nil {
					return nil, err
				}
				requirementsHash, err := stringField(requirement, "homeAccessRequirements."+siteRef+"."+capabilityRef, "requirementsHash")
				if err != nil {
					return nil, err
				}
				blockers = append(blockers, executionReadinessBlocker{
					code: "external-home-access-binding-missing",
					refs: []string{module.ref, "site:" + siteRef, "capability:" + capabilityRef, "home-access-requirement:" + requirementsHash},
				})
			}
		}
	}
	return blockers, nil
}

func unboundOwnerBlocker(module readinessModule, requirement map[string]any, field, code, ownerPrefix string) (*executionReadinessBlocker, error) {
	path := "modules." + module.id + "." + field
	status, err := stringField(requirement, path, "status")
	if err != nil {
		return nil, err
	}
	ownerRef, err := stringField(requirement, path, "ownerRef")
	if err != nil {
		return nil, err
	}
	healthRef, err := stringField(requirement, path, "requiredHealthRef")
	if err != nil {
		return nil, err
	}
	evidenceRef, err := stringField(requirement, path, "requiredEvidenceRef")
	if err != nil {
		return nil, err
	}
	if status == "bound" && field == "enforcementRequirement" {
		return nil, nil
	}
	if status != "unbound" {
		return nil, fail(ErrContractConflict, path+".status", "unsupported owner requirement status %q", status)
	}
	return &executionReadinessBlocker{
		code: code,
		refs: []string{
			module.ref,
			ownerPrefix + ownerRef,
			"health:" + healthRef,
			"evidence:" + evidenceRef,
		},
	}, nil
}
