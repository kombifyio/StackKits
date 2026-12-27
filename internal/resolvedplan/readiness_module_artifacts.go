package resolvedplan

import (
	"fmt"
	"path"
)

// moduleArtifactOwnershipBlockers is the Go-side parity check for the CUE
// catalog and ResolvedPlan global artifactRef uniqueness constraints. Artifact
// references in blockers are module-namespaced so every conflicting owner is
// unambiguous even though the invalid plan reused one global artifact ID.
func moduleArtifactOwnershipBlockers(modules []any) ([]executionReadinessBlocker, error) {
	type owner struct {
		moduleID    string
		unitRef     string
		artifactRef string
		outputRef   string
	}
	artifactOwners := make(map[string][]owner)
	outputOwners := make(map[string][]owner)
	for moduleIndex, raw := range modules {
		modulePath := fmt.Sprintf("modules[%d]", moduleIndex)
		module, err := asObject(raw, modulePath)
		if err != nil {
			return nil, err
		}
		moduleID, err := stringField(module, modulePath, "id")
		if err != nil {
			return nil, err
		}
		support, err := objectField(module, "modules."+moduleID, "realizationSupport")
		if err != nil {
			return nil, err
		}
		artifacts, err := objectField(support, "modules."+moduleID+".realizationSupport", "artifacts")
		if err != nil {
			return nil, err
		}
		bindings, err := objectListField(artifacts, "modules."+moduleID+".realizationSupport.artifacts", "outputBindings")
		if err != nil {
			return nil, err
		}
		for bindingIndex, binding := range bindings {
			bindingPath := fmt.Sprintf("modules.%s.realizationSupport.artifacts.outputBindings[%d]", moduleID, bindingIndex)
			artifactRef, err := stringField(binding, bindingPath, "artifactRef")
			if err != nil {
				return nil, err
			}
			unitRef, err := stringField(binding, bindingPath, "unitRef")
			if err != nil {
				return nil, err
			}
			outputRef, err := stringField(binding, bindingPath, "outputRef")
			if err != nil {
				return nil, err
			}
			candidate := owner{moduleID: moduleID, unitRef: unitRef, artifactRef: artifactRef, outputRef: outputRef}
			artifactOwners[artifactRef] = append(artifactOwners[artifactRef], candidate)
			outputOwners[outputRef] = append(outputOwners[outputRef], candidate)
		}
	}

	var blockers []executionReadinessBlocker
	appendConflict := func(owners []owner) {
		moduleIDs := make(map[string]struct{}, len(owners))
		for _, owner := range owners {
			moduleIDs[owner.moduleID] = struct{}{}
		}
		if len(moduleIDs) < 2 {
			return
		}
		refs := make([]string, 0, len(owners)*3)
		for _, owner := range owners {
			refs = append(refs,
				"module:"+owner.moduleID,
				"unit:"+owner.moduleID+"/"+owner.unitRef,
				moduleArtifactRef(owner.moduleID, owner.artifactRef),
			)
		}
		blockers = append(blockers, executionReadinessBlocker{code: "artifact-output-mismatch", refs: refs})
	}
	for _, owners := range artifactOwners {
		appendConflict(owners)
	}
	for _, owners := range outputOwners {
		appendConflict(owners)
	}
	return blockers, nil
}

func moduleArtifactRef(moduleID, artifactRef string) string {
	return "artifact:" + moduleID + "/" + artifactRef
}

func moduleArtifactBlockers(module readinessModule, artifactIDs map[string]readinessArtifact, outputRoot string) ([]executionReadinessBlocker, error) {
	artifactSupport, err := objectField(module.support, "modules."+module.id+".realizationSupport", "artifacts")
	if err != nil {
		return nil, err
	}
	requiredArtifacts, err := stringListField(artifactSupport, "modules."+module.id+".realizationSupport.artifacts", "requiredRefs", true)
	if err != nil {
		return nil, err
	}
	bindings, err := objectListField(artifactSupport, "modules."+module.id+".realizationSupport.artifacts", "outputBindings")
	if err != nil {
		return nil, err
	}
	units := indexReadinessModuleUnitOutputs(module)
	bindingBlockers, boundArtifacts, boundOutputs, err := moduleArtifactBindingBlockers(module, bindings, units, artifactIDs, outputRoot)
	if err != nil {
		return nil, err
	}
	blockers, err := missingRequiredModuleArtifactBlockers(module, requiredArtifacts, bindings, units, artifactIDs)
	if err != nil {
		return nil, err
	}
	blockers = append(blockers, bindingBlockers...)
	blockers = append(blockers, unboundModuleArtifactBlockers(module, requiredArtifacts, boundArtifacts, boundOutputs)...)
	return blockers, nil
}

type readinessModuleUnitOutputs struct {
	ref     string
	outputs map[string][]readinessRenderInstanceOutput
}

type readinessArtifactBinding struct {
	artifactRef string
	unitRef     string
	outputRef   string
}

func indexReadinessModuleUnitOutputs(module readinessModule) map[string]readinessModuleUnitOutputs {
	result := make(map[string]readinessModuleUnitOutputs, len(module.units))
	for _, unit := range module.units {
		outputs := make(map[string][]readinessRenderInstanceOutput, len(unit.outputs))
		for _, output := range unit.outputs {
			outputs[output] = nil
		}
		for _, instance := range unit.instances {
			for outputRef, output := range instance.outputs {
				if _, declared := outputs[outputRef]; declared {
					outputs[outputRef] = append(outputs[outputRef], output)
				}
			}
		}
		result[unit.id] = readinessModuleUnitOutputs{ref: unit.ref, outputs: outputs}
	}
	return result
}

func missingRequiredModuleArtifactBlockers(module readinessModule, requiredArtifacts []string, bindings []map[string]any, units map[string]readinessModuleUnitOutputs, artifactIDs map[string]readinessArtifact) ([]executionReadinessBlocker, error) {
	required := make(map[string]struct{}, len(requiredArtifacts))
	for _, artifactRef := range requiredArtifacts {
		required[artifactRef] = struct{}{}
	}
	var blockers []executionReadinessBlocker
	covered := make(map[string]struct{}, len(requiredArtifacts))
	for index, raw := range bindings {
		binding, err := parseReadinessArtifactBinding(module.id, index, raw)
		if err != nil {
			return nil, err
		}
		if _, isRequired := required[binding.artifactRef]; !isRequired {
			continue
		}
		covered[binding.artifactRef] = struct{}{}
		unit, unitExists := units[binding.unitRef]
		outputs, outputExists := unit.outputs[binding.outputRef]
		if !unitExists || !outputExists || len(outputs) == 0 {
			blockers = append(blockers, executionReadinessBlocker{code: "required-artifact-missing", refs: []string{module.ref, moduleArtifactRef(module.id, binding.artifactRef)}})
			continue
		}
		for _, output := range outputs {
			artifact, exists := artifactIDs[output.artifactRef]
			if !exists || !artifact.required {
				blockers = append(blockers, executionReadinessBlocker{code: "required-artifact-missing", refs: []string{module.ref, unit.ref, moduleArtifactRef(module.id, output.artifactRef)}})
			}
		}
	}
	for _, artifactRef := range requiredArtifacts {
		if _, exists := covered[artifactRef]; !exists {
			blockers = append(blockers, executionReadinessBlocker{code: "required-artifact-missing", refs: []string{module.ref, moduleArtifactRef(module.id, artifactRef)}})
		}
	}
	return blockers, nil
}

func moduleArtifactBindingBlockers(module readinessModule, bindings []map[string]any, units map[string]readinessModuleUnitOutputs, artifactIDs map[string]readinessArtifact, outputRoot string) ([]executionReadinessBlocker, map[string]struct{}, map[string]struct{}, error) {
	var blockers []executionReadinessBlocker
	boundArtifacts := make(map[string]struct{}, len(bindings))
	boundOutputs := make(map[string]struct{}, len(bindings))
	for index, raw := range bindings {
		binding, err := parseReadinessArtifactBinding(module.id, index, raw)
		if err != nil {
			return nil, nil, nil, err
		}
		boundArtifacts[binding.artifactRef] = struct{}{}
		boundOutputs[readinessUnitOutputKey(binding.unitRef, binding.outputRef)] = struct{}{}
		if refs := mismatchedArtifactBindingRefs(module, binding, units, artifactIDs, outputRoot); refs != nil {
			blockers = append(blockers, executionReadinessBlocker{code: "artifact-output-mismatch", refs: refs})
		}
	}
	return blockers, boundArtifacts, boundOutputs, nil
}

func parseReadinessArtifactBinding(moduleID string, index int, raw map[string]any) (readinessArtifactBinding, error) {
	bindingPath := fmt.Sprintf("modules.%s.realizationSupport.artifacts.outputBindings[%d]", moduleID, index)
	artifactRef, err := stringField(raw, bindingPath, "artifactRef")
	if err != nil {
		return readinessArtifactBinding{}, err
	}
	unitRef, err := stringField(raw, bindingPath, "unitRef")
	if err != nil {
		return readinessArtifactBinding{}, err
	}
	outputRef, err := stringField(raw, bindingPath, "outputRef")
	if err != nil {
		return readinessArtifactBinding{}, err
	}
	return readinessArtifactBinding{artifactRef: artifactRef, unitRef: unitRef, outputRef: outputRef}, nil
}

func mismatchedArtifactBindingRefs(module readinessModule, binding readinessArtifactBinding, units map[string]readinessModuleUnitOutputs, artifactIDs map[string]readinessArtifact, outputRoot string) []string {
	unit, unitExists := units[binding.unitRef]
	outputs, outputExists := unit.outputs[binding.outputRef]
	if unitExists && outputExists && len(outputs) > 0 {
		for _, output := range outputs {
			artifact, artifactExists := artifactIDs[output.artifactRef]
			if !artifactExists || !artifact.required || artifact.path != path.Join(outputRoot, output.path) {
				return []string{module.ref, unit.ref, moduleArtifactRef(module.id, output.artifactRef)}
			}
		}
		return nil
	}
	refs := []string{module.ref, moduleArtifactRef(module.id, binding.artifactRef)}
	if unitExists {
		return append(refs, unit.ref)
	}
	return append(refs, "unit:"+module.id+"/"+binding.unitRef)
}

func unboundModuleArtifactBlockers(module readinessModule, requiredArtifacts []string, boundArtifacts, boundOutputs map[string]struct{}) []executionReadinessBlocker {
	var blockers []executionReadinessBlocker
	for _, artifactRef := range requiredArtifacts {
		if _, bound := boundArtifacts[artifactRef]; !bound {
			blockers = append(blockers, executionReadinessBlocker{code: "artifact-output-mismatch", refs: []string{module.ref, moduleArtifactRef(module.id, artifactRef)}})
		}
	}
	for _, unit := range module.units {
		for _, outputRef := range unit.outputs {
			if _, bound := boundOutputs[readinessUnitOutputKey(unit.id, outputRef)]; !bound {
				blockers = append(blockers, executionReadinessBlocker{code: "artifact-output-mismatch", refs: []string{module.ref, unit.ref}})
			}
		}
	}
	return blockers
}

func readinessUnitOutputKey(unitRef, outputRef string) string {
	return unitRef + "\x00" + outputRef
}
