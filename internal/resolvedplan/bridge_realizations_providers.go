package resolvedplan

import "fmt"

func selectedBridgeProvider(providers []any, capabilityRef string) (map[string]any, error) {
	var match map[string]any
	for index, raw := range providers {
		provider, err := asObject(raw, fmt.Sprintf("resolvedPlan.providers[%d]", index))
		if err != nil {
			return nil, err
		}
		provides, err := stringListField(provider, fmt.Sprintf("resolvedPlan.providers[%d]", index), "provides", true)
		if err != nil {
			return nil, err
		}
		if !contains(provides, capabilityRef) {
			continue
		}
		if match != nil {
			return nil, fail(ErrContractConflict, "resolvedPlan.providers", "multiple selected providers claim bridge capability %q", capabilityRef)
		}
		match = provider
	}
	if match == nil {
		return nil, fail(ErrUnknownProvider, "bridge", "no selected provider owns bridge capability %q", capabilityRef)
	}
	return match, nil
}

func providerSubcontract(provider map[string]any, field, contractRef, path string) (map[string]any, error) {
	contracts, err := objectListOptional(provider, field)
	if err != nil {
		return nil, err
	}
	var match map[string]any
	for index, contract := range contracts {
		id, err := stringField(contract, fmt.Sprintf("resolvedPlan.providers.%s[%d]", field, index), "id")
		if err != nil {
			return nil, err
		}
		if id != contractRef {
			continue
		}
		if match != nil {
			return nil, fail(ErrContractConflict, path, "provider duplicates contract %q", contractRef)
		}
		match = contract
	}
	if match == nil {
		return nil, fail(ErrProfileMismatch, path, "selected provider does not own contract %q", contractRef)
	}
	return match, nil
}

func validateBridgeSubcontractOwner(provider, contract map[string]any, capabilityRef, path string) error {
	contractCapability, err := stringField(contract, path, "capabilityRef")
	if err != nil {
		return err
	}
	if contractCapability != capabilityRef {
		return fail(ErrContractConflict, path, "contract capability %q does not match selected authority %q", contractCapability, capabilityRef)
	}
	moduleRef, err := stringField(contract, path, "moduleRef")
	if err != nil {
		return err
	}
	realization, err := objectField(provider, path, "realization")
	if err != nil {
		return err
	}
	moduleRefs, err := objectField(realization, path+".realization", "moduleRefs")
	if err != nil {
		return err
	}
	required, err := stringListField(moduleRefs, path+".realization.moduleRefs", "required", false)
	if err != nil {
		return err
	}
	optional, err := stringListField(moduleRefs, path+".realization.moduleRefs", "optional", false)
	if err != nil {
		return err
	}
	if !contains(append(required, optional...), moduleRef) {
		return fail(ErrContractConflict, path, "contract module %q is not owned by the selected provider", moduleRef)
	}
	return nil
}
