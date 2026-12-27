package resolvedplan

import (
	"fmt"
	"sort"
)

type readinessModule struct {
	id                      string
	ref                     string
	level                   string
	scope                   string
	runtimeExecution        string
	planOnly                bool
	support                 map[string]any
	enforcementRequirement  map[string]any
	runtimeOwnerRequirement map[string]any
	runtimeAdmission        map[string]any
	units                   []readinessRenderUnit
}

type readinessRenderUnit struct {
	id              string
	ref             string
	rendererRef     string
	publicInputRefs []string
	secretInputRefs []string
	planInputRefs   []string
	values          map[string]any
	secretRefs      map[string]any
	planInputs      map[string]any
	outputs         []string
	instances       []readinessRenderInstance
}

type readinessRenderInstance struct {
	id      string
	outputs map[string]readinessRenderInstanceOutput
}

type readinessRenderInstanceOutput struct {
	artifactRef string
	path        string
}

func moduleExecutionReadiness(raw any, index int, artifactIDs map[string]readinessArtifact, evidenceRefs map[string]struct{}, rendererID, outputRoot string) ([]executionReadinessBlocker, []executionReadinessBlocker, error) {
	module, err := readReadinessModule(raw, index)
	if err != nil {
		return nil, nil, err
	}
	if module.planOnly {
		return nil, nil, nil
	}
	generation, err := moduleGenerationBlockers(module, artifactIDs, rendererID, outputRoot)
	if err != nil {
		return nil, nil, err
	}
	applyOnly, err := moduleApplyBlockers(module, evidenceRefs)
	return generation, applyOnly, err
}

func readReadinessModule(raw any, index int) (readinessModule, error) {
	var result readinessModule
	module, err := asObject(raw, fmt.Sprintf("modules[%d]", index))
	if err != nil {
		return result, err
	}
	result.id, err = stringField(module, fmt.Sprintf("modules[%d]", index), "id")
	if err != nil {
		return result, err
	}
	result.ref = "module:" + result.id
	result.planOnly, err = boolFieldDefault(module, "modules."+result.id, "planOnly", false)
	if err != nil {
		return result, err
	}
	result.support, err = objectField(module, "modules."+result.id, "realizationSupport")
	if err != nil {
		return result, err
	}
	contractVersion, err := stringField(result.support, "modules."+result.id+".realizationSupport", "contractVersion")
	if err != nil {
		return result, err
	}
	if contractVersion != executionReadinessContractVersion {
		return result, fail(ErrContractConflict, "modules."+result.id+".realizationSupport.contractVersion", "unsupported realization support contract %q", contractVersion)
	}
	result.scope, err = stringField(result.support, "modules."+result.id+".realizationSupport", "scope")
	if err != nil {
		return result, err
	}
	result.level, err = stringField(result.support, "modules."+result.id+".realizationSupport", "level")
	if err != nil {
		return result, err
	}
	runtime, err := objectField(module, "modules."+result.id, "runtime")
	if err != nil {
		return result, err
	}
	result.runtimeExecution, err = stringField(runtime, "modules."+result.id+".runtime", "execution")
	if err != nil {
		return result, err
	}
	result.enforcementRequirement, _, err = optionalObjectField(module, "modules."+result.id, "enforcementRequirement")
	if err != nil {
		return result, err
	}
	result.runtimeOwnerRequirement, _, err = optionalObjectField(module, "modules."+result.id, "runtimeOwnerRequirement")
	if err != nil {
		return result, err
	}
	result.runtimeAdmission, _, err = optionalObjectField(module, "modules."+result.id, "runtimeAdmission")
	if err != nil {
		return result, err
	}
	rawUnits, err := objectListField(module, "modules."+result.id, "renderUnits")
	if err != nil {
		return result, err
	}
	seen := make(map[string]struct{}, len(rawUnits))
	for index, rawUnit := range rawUnits {
		unitPath := fmt.Sprintf("modules.%s.renderUnits[%d]", result.id, index)
		unit, err := readReadinessRenderUnit(result.id, rawUnit, unitPath)
		if err != nil {
			return result, err
		}
		if _, duplicate := seen[unit.id]; duplicate {
			return result, fail(ErrContractConflict, unitPath+".id", "render unit %q is duplicated", unit.id)
		}
		seen[unit.id] = struct{}{}
		result.units = append(result.units, unit)
	}
	sort.Slice(result.units, func(i, j int) bool { return result.units[i].id < result.units[j].id })
	return result, nil
}

//nolint:gocyclo // Readiness must decode every render-unit authority class together before deriving blockers or generation support.
func readReadinessRenderUnit(moduleID string, rawUnit map[string]any, unitPath string) (readinessRenderUnit, error) {
	var result readinessRenderUnit
	var err error
	result.id, err = stringField(rawUnit, unitPath, "id")
	if err != nil {
		return result, err
	}
	result.ref = "unit:" + moduleID + "/" + result.id
	for _, field := range []string{"kind", "templateRef", "version", "contractHash"} {
		if _, err := stringField(rawUnit, unitPath, field); err != nil {
			return result, err
		}
	}
	result.rendererRef, err = stringField(rawUnit, unitPath, "rendererRef")
	if err != nil {
		return result, err
	}
	result.publicInputRefs, err = stringListField(rawUnit, unitPath, "publicInputRefs", false)
	if err != nil {
		return result, err
	}
	result.secretInputRefs, err = stringListField(rawUnit, unitPath, "secretInputRefs", false)
	if err != nil {
		return result, err
	}
	result.planInputRefs, err = stringListField(rawUnit, unitPath, "planInputRefs", false)
	if err != nil {
		return result, err
	}
	result.outputs, err = stringListField(rawUnit, unitPath, "outputs", true)
	if err != nil {
		return result, err
	}
	rawInstances, err := objectListField(rawUnit, unitPath, "instances")
	if err != nil {
		return result, err
	}
	seenInstances := make(map[string]struct{}, len(rawInstances))
	for instanceIndex, rawInstance := range rawInstances {
		instancePath := fmt.Sprintf("%s.instances[%d]", unitPath, instanceIndex)
		instanceID, err := stringField(rawInstance, instancePath, "id")
		if err != nil {
			return result, err
		}
		if _, duplicate := seenInstances[instanceID]; duplicate {
			return result, fail(ErrContractConflict, instancePath+".id", "render instance %q is duplicated", instanceID)
		}
		seenInstances[instanceID] = struct{}{}
		instance := readinessRenderInstance{id: instanceID, outputs: map[string]readinessRenderInstanceOutput{}}
		rawOutputs, err := objectListField(rawInstance, instancePath, "outputs")
		if err != nil {
			return result, err
		}
		for outputIndex, rawOutput := range rawOutputs {
			outputPath := fmt.Sprintf("%s.outputs[%d]", instancePath, outputIndex)
			ref, err := stringField(rawOutput, outputPath, "ref")
			if err != nil {
				return result, err
			}
			artifactRef, err := stringField(rawOutput, outputPath, "artifactRef")
			if err != nil {
				return result, err
			}
			materializedPath, err := stringField(rawOutput, outputPath, "path")
			if err != nil {
				return result, err
			}
			if _, duplicate := instance.outputs[ref]; duplicate {
				return result, fail(ErrContractConflict, outputPath+".ref", "logical output %q is projected more than once", ref)
			}
			instance.outputs[ref] = readinessRenderInstanceOutput{artifactRef: artifactRef, path: materializedPath}
		}
		result.instances = append(result.instances, instance)
	}
	sort.Slice(result.instances, func(i, j int) bool { return result.instances[i].id < result.instances[j].id })
	result.values, err = objectField(rawUnit, unitPath, "values")
	if err != nil {
		return result, err
	}
	result.secretRefs, err = objectField(rawUnit, unitPath, "secretRefs")
	if err != nil {
		return result, err
	}
	result.planInputs, err = objectField(rawUnit, unitPath, "planInputs")
	if err != nil {
		return result, err
	}
	return result, nil
}
