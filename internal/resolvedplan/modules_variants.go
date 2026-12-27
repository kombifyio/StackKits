package resolvedplan

import "fmt"

// resolveModuleGenerationTarget is the single orchestration alias seam.
// Terramate is not a fourth provider renderer: modules that own an explicit
// Terramate wrapper select it, while ordinary infrastructure modules retain
// their governed OpenTofu variant. Compose-only modules are never aliased.
func resolveModuleGenerationTarget(moduleID string, contract map[string]any, requested string) (string, error) {
	if requested != "terramate" {
		return requested, nil
	}
	path := "catalog.modules." + moduleID
	variants, err := objectListOptional(contract, "renderVariants")
	if err != nil {
		return "", fail(ErrContractConflict, path+".renderVariants", "%v", err)
	}
	for _, candidate := range []string{"terramate", "opentofu"} {
		for index, variant := range variants {
			target, err := stringField(variant, fmt.Sprintf("%s.renderVariants[%d]", path, index), "target")
			if err != nil {
				return "", err
			}
			if target == candidate {
				return candidate, nil
			}
		}
	}
	if len(variants) > 0 {
		// Keep the requested target so ordinary selection fails closed instead
		// of ever treating a Compose-only workload as Terramate/OpenTofu.
		return requested, nil
	}
	units, err := objectListField(contract, path, "renderUnits")
	if err != nil {
		return "", err
	}
	for _, candidate := range []string{"terramate", "opentofu"} {
		for index, unit := range units {
			targets, err := stringListField(unit, fmt.Sprintf("%s.renderUnits[%d]", path, index), "compatibleTargets", false)
			if err != nil {
				return "", err
			}
			if len(targets) == 0 {
				targets = []string{"compose", "opentofu"}
			}
			if contains(targets, candidate) {
				return candidate, nil
			}
		}
	}
	if len(units) == 0 {
		return "opentofu", nil
	}
	return requested, nil
}

type indexedModuleRenderUnit struct {
	id   string
	unit map[string]any
}

type moduleRenderIntent struct {
	settings   map[string]any
	secretRefs map[string]any
}

func selectModuleRenderUnits(moduleID string, units []map[string]any, generationTarget string) ([]map[string]any, map[string]struct{}, error) {
	selected := make([]map[string]any, 0, len(units))
	selectedIDs := make(map[string]struct{}, len(units))
	for index, unit := range units {
		unitPath := fmt.Sprintf("catalog.modules.%s.renderUnits[%d]", moduleID, index)
		targets, err := stringListField(unit, unitPath, "compatibleTargets", false)
		if err != nil {
			return nil, nil, err
		}
		// External catalogs are normalized by CUE, which materializes the
		// default. The fallback keeps direct package-level contract tests honest.
		if len(targets) == 0 {
			targets = []string{"compose", "opentofu"}
		}
		if !moduleRenderUnitSupportsTarget(unit, targets, generationTarget) {
			continue
		}
		unitID, err := stringField(unit, unitPath, "id")
		if err != nil {
			return nil, nil, err
		}
		selectedUnit, err := cloneObject(unit, true)
		if err != nil {
			return nil, nil, err
		}
		// A ResolvedPlan carries the selected variant, not the catalog's wider
		// compatibility set. This makes the projection exact and hash-visible.
		selectedUnit["compatibleTargets"] = stringSliceAny([]string{generationTarget})
		selected = append(selected, selectedUnit)
		selectedIDs[unitID] = struct{}{}
	}
	if len(units) > 0 && len(selected) == 0 {
		return nil, nil, fail(ErrUnrealizedModule, "catalog.modules."+moduleID+".renderUnits", "module has no render variant for generation target %q", generationTarget)
	}
	return selected, selectedIDs, nil
}

// Terramate is the orchestration layer over OpenTofu, but only target-neutral
// module material may be inherited implicitly. Compose definitions, raw
// OpenTofu units, and Terramate programs require an explicit target variant so
// a caller cannot relabel executable infrastructure by selecting a target.
func moduleRenderUnitSupportsTarget(unit map[string]any, targets []string, target string) bool {
	if contains(targets, target) {
		return true
	}
	if target != "terramate" || !contains(targets, "opentofu") {
		return false
	}
	kind, _ := unit["kind"].(string)
	switch kind {
	case "native-config", "host", "job", "cue-fragment":
		return true
	default:
		return false
	}
}

func moduleArtifactSupportsTarget(contract map[string]any, targets []string, target string) bool {
	if contains(targets, target) {
		return true
	}
	if target != "terramate" || !contains(targets, "opentofu") {
		return false
	}
	kind, _ := contract["kind"].(string)
	switch kind {
	case "metadata", "script", "native-config":
		return true
	default:
		return false
	}
}

func selectExplicitModuleRenderVariant(moduleID string, contract map[string]any, units []map[string]any, generationTarget string) ([]map[string]any, map[string]struct{}, map[string]any, error) {
	variants, err := objectListOptional(contract, "renderVariants")
	if err != nil {
		return nil, nil, nil, fail(ErrContractConflict, "catalog.modules."+moduleID+".renderVariants", "%v", err)
	}
	if len(variants) == 0 {
		selected, selectedIDs, err := selectModuleRenderUnits(moduleID, units, generationTarget)
		return selected, selectedIDs, nil, err
	}
	matches := make([]map[string]any, 0, 1)
	for index, variant := range variants {
		target, err := stringField(variant, fmt.Sprintf("catalog.modules.%s.renderVariants[%d]", moduleID, index), "target")
		if err != nil {
			return nil, nil, nil, err
		}
		if target == generationTarget {
			matches = append(matches, variant)
		}
	}
	if len(matches) == 0 && generationTarget == "terramate" {
		for index, variant := range variants {
			target, err := stringField(
				variant,
				fmt.Sprintf("catalog.modules.%s.renderVariants[%d]", moduleID, index),
				"target",
			)
			if err != nil {
				return nil, nil, nil, err
			}
			if target == "opentofu" {
				matches = append(matches, variant)
			}
		}
	}
	if len(matches) != 1 {
		return nil, nil, nil, fail(ErrUnrealizedModule, "catalog.modules."+moduleID+".renderVariants", "generation target %q resolves %d variants, want exactly one", generationTarget, len(matches))
	}
	variant, err := cloneObject(matches[0], true)
	if err != nil {
		return nil, nil, nil, err
	}
	variant["target"] = generationTarget
	unitRefs, err := stringListField(variant, "catalog.modules."+moduleID+".renderVariants", "unitRefs", true)
	if err != nil {
		return nil, nil, nil, err
	}
	unitRefSet, err := uniqueStringSet(unitRefs, "catalog.modules."+moduleID+".renderVariants.unitRefs")
	if err != nil {
		return nil, nil, nil, err
	}
	selected := make([]map[string]any, 0, len(unitRefs))
	selectedIDs := make(map[string]struct{}, len(unitRefs))
	for index, unit := range units {
		unitPath := fmt.Sprintf("catalog.modules.%s.renderUnits[%d]", moduleID, index)
		unitID, err := stringField(unit, unitPath, "id")
		if err != nil {
			return nil, nil, nil, err
		}
		if _, exists := unitRefSet[unitID]; !exists {
			continue
		}
		targets, err := stringListField(unit, unitPath, "compatibleTargets", false)
		if err != nil {
			return nil, nil, nil, err
		}
		if len(targets) == 0 {
			targets = []string{"compose", "opentofu"}
		}
		if !moduleRenderUnitSupportsTarget(unit, targets, generationTarget) {
			return nil, nil, nil, fail(ErrContractConflict, unitPath+".compatibleTargets", "variant selects unit outside target %q", generationTarget)
		}
		selectedUnit, err := cloneObject(unit, true)
		if err != nil {
			return nil, nil, nil, err
		}
		selectedUnit["compatibleTargets"] = stringSliceAny([]string{generationTarget})
		selected = append(selected, selectedUnit)
		selectedIDs[unitID] = struct{}{}
	}
	if len(selectedIDs) != len(unitRefSet) {
		return nil, nil, nil, fail(ErrContractConflict, "catalog.modules."+moduleID+".renderVariants.unitRefs", "variant references unknown render unit")
	}
	return selected, selectedIDs, variant, nil
}
