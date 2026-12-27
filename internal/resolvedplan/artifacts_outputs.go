package resolvedplan

import (
	"fmt"
	"path"
	"strings"
)

// bindResolvedRenderInstanceOutputs projects immutable logical unit outputs
// and their governed artifact bindings onto exact executable instances. The
// logical catalog contracts remain unchanged; only this compiler-owned plan
// projection may create instance-scoped artifact identities and paths.
func bindResolvedRenderInstanceOutputs(moduleID string, rawUnits []any, support map[string]any) error {
	modulePath := "modules." + moduleID
	artifactByUnitOutput, err := indexResolvedArtifactBindings(modulePath, support)
	if err != nil {
		return err
	}

	usedBindings := make(map[string]struct{}, len(artifactByUnitOutput))
	concreteArtifactRefs := make(map[string]struct{})
	concretePaths := make(map[string]struct{})
	for unitIndex, rawUnit := range rawUnits {
		unitPath := fmt.Sprintf("%s.renderUnits[%d]", modulePath, unitIndex)
		if err := bindResolvedRenderUnitInstanceOutputs(
			moduleID, unitPath, rawUnit, artifactByUnitOutput,
			usedBindings, concreteArtifactRefs, concretePaths,
		); err != nil {
			return err
		}
	}
	if len(usedBindings) != len(artifactByUnitOutput) {
		return fail(ErrContractConflict, modulePath+".realizationSupport.artifacts.outputBindings", "artifact binding references no selected render-unit output")
	}
	return nil
}

func indexResolvedArtifactBindings(modulePath string, support map[string]any) (map[string]string, error) {
	artifacts, err := objectField(support, modulePath+".realizationSupport", "artifacts")
	if err != nil {
		return nil, err
	}
	rawBindings, err := objectListField(artifacts, modulePath+".realizationSupport.artifacts", "outputBindings")
	if err != nil {
		return nil, err
	}
	artifactByUnitOutput := make(map[string]string, len(rawBindings))
	for index, rawBinding := range rawBindings {
		bindingPath := fmt.Sprintf("%s.realizationSupport.artifacts.outputBindings[%d]", modulePath, index)
		artifactRef, err := stringField(rawBinding, bindingPath, "artifactRef")
		if err != nil {
			return nil, err
		}
		unitRef, err := stringField(rawBinding, bindingPath, "unitRef")
		if err != nil {
			return nil, err
		}
		outputRef, err := stringField(rawBinding, bindingPath, "outputRef")
		if err != nil {
			return nil, err
		}
		key := moduleUnitOutputKey(unitRef, outputRef)
		if _, duplicate := artifactByUnitOutput[key]; duplicate {
			return nil, fail(ErrContractConflict, bindingPath, "logical unit output %q/%q is bound more than once", unitRef, outputRef)
		}
		artifactByUnitOutput[key] = artifactRef
	}
	return artifactByUnitOutput, nil
}

func bindResolvedRenderUnitInstanceOutputs(
	moduleID, unitPath string,
	rawUnit any,
	artifactByUnitOutput map[string]string,
	usedBindings, concreteArtifactRefs, concretePaths map[string]struct{},
) error {
	unit, err := asObject(rawUnit, unitPath)
	if err != nil {
		return err
	}
	unitID, err := stringField(unit, unitPath, "id")
	if err != nil {
		return err
	}
	logicalOutputs, err := stringListField(unit, unitPath, "outputs", true)
	if err != nil {
		return err
	}
	placement, err := objectField(unit, unitPath, "placement")
	if err != nil {
		return err
	}
	placementScope, err := stringField(placement, unitPath+".placement", "scope")
	if err != nil {
		return err
	}
	instances, err := objectListField(unit, unitPath, "instances")
	if err != nil {
		return err
	}
	if len(instances) == 0 {
		return fail(ErrUnresolvedPlacement, unitPath+".instances", "render unit has no executable instances")
	}
	for instanceIndex, instance := range instances {
		instancePath := fmt.Sprintf("%s.instances[%d]", unitPath, instanceIndex)
		if err := bindResolvedInstanceOutputProjection(
			moduleID, unitID, unitPath, instancePath, placementScope,
			logicalOutputs, instances, instance, artifactByUnitOutput,
			usedBindings, concreteArtifactRefs, concretePaths,
		); err != nil {
			return err
		}
	}
	return nil
}

func bindResolvedInstanceOutputProjection(
	moduleID, unitID, unitPath, instancePath, placementScope string,
	logicalOutputs []string,
	instances []map[string]any,
	instance map[string]any,
	artifactByUnitOutput map[string]string,
	usedBindings, concreteArtifactRefs, concretePaths map[string]struct{},
) error {
	instanceID, err := stringField(instance, instancePath, "id")
	if err != nil {
		return err
	}
	instanceScope, err := stringField(instance, instancePath, "scope")
	if err != nil {
		return err
	}
	if err := validateResolvedInstanceProjectionScope(instanceID, instanceScope, placementScope, unitID, instancePath, len(instances)); err != nil {
		return err
	}
	resolvedOutputs, err := projectResolvedInstanceOutputs(
		moduleID, unitID, unitPath, instanceID, instanceScope, instancePath,
		logicalOutputs, artifactByUnitOutput, usedBindings, concreteArtifactRefs, concretePaths,
	)
	if err != nil {
		return err
	}
	instance["outputs"] = resolvedOutputs
	return nil
}

func validateResolvedInstanceProjectionScope(instanceID, instanceScope, placementScope, unitID, instancePath string, instanceCount int) error {
	if instanceScope != placementScope {
		return fail(ErrContractConflict, instancePath+".scope", "instance scope %q does not match placement scope %q", instanceScope, placementScope)
	}
	if instanceScope == "module" && (instanceCount != 1 || instanceID != unitID+"-logical") {
		return fail(ErrContractConflict, instancePath, "module-scoped unit must have exactly the canonical logical instance %q", unitID+"-logical")
	}
	if instanceScope != "module" && instanceScope != "node-local" {
		return fail(ErrContractConflict, instancePath+".scope", "unsupported render instance scope %q", instanceScope)
	}
	return nil
}

func projectResolvedInstanceOutputs(
	moduleID, unitID, unitPath, instanceID, instanceScope, instancePath string,
	logicalOutputs []string,
	artifactByUnitOutput map[string]string,
	usedBindings, concreteArtifactRefs, concretePaths map[string]struct{},
) ([]any, error) {
	resolvedOutputs := make([]any, 0, len(logicalOutputs))
	for _, logicalOutput := range logicalOutputs {
		bindingKey := moduleUnitOutputKey(unitID, logicalOutput)
		logicalArtifactRef, exists := artifactByUnitOutput[bindingKey]
		if !exists {
			return nil, fail(ErrContractConflict, unitPath+".outputs", "logical output %q has no governed artifact binding", logicalOutput)
		}
		usedBindings[bindingKey] = struct{}{}
		artifactRef, outputPath := projectResolvedInstanceOutput(moduleID, instanceID, instanceScope, logicalArtifactRef, logicalOutput)
		if err := claimResolvedInstanceOutput(instancePath, artifactRef, outputPath, concreteArtifactRefs, concretePaths); err != nil {
			return nil, err
		}
		resolvedOutputs = append(resolvedOutputs, map[string]any{
			"ref": logicalOutput, "artifactRef": artifactRef, "path": outputPath,
		})
	}
	return resolvedOutputs, nil
}

func projectResolvedInstanceOutput(moduleID, instanceID, instanceScope, logicalArtifactRef, logicalOutput string) (string, string) {
	if instanceScope == "node-local" {
		return logicalArtifactRef + "-instance-" + instanceID, path.Join("instances", moduleID, instanceID, logicalOutput)
	}
	return logicalArtifactRef, logicalOutput
}

func claimResolvedInstanceOutput(instancePath, artifactRef, outputPath string, concreteArtifactRefs, concretePaths map[string]struct{}) error {
	if !generationArtifactIDPattern.MatchString(artifactRef) {
		return fail(ErrContractConflict, instancePath+".outputs", "projected artifact ID %q is not portable", artifactRef)
	}
	if !validRelativeGenerationArtifactPath(outputPath) || isStackKitControlNamespacePath(outputPath) {
		return fail(ErrContractConflict, instancePath+".outputs", "projected artifact path %q is not portable", outputPath)
	}
	if _, duplicate := concreteArtifactRefs[artifactRef]; duplicate {
		return fail(ErrContractConflict, instancePath+".outputs", "projected artifact ID %q is owned more than once in module", artifactRef)
	}
	pathKey := strings.ToLower(outputPath)
	if _, duplicate := concretePaths[pathKey]; duplicate {
		return fail(ErrContractConflict, instancePath+".outputs", "projected artifact path %q is owned more than once in module", outputPath)
	}
	concreteArtifactRefs[artifactRef] = struct{}{}
	concretePaths[pathKey] = struct{}{}
	return nil
}

func moduleUnitOutputKey(unitRef, outputRef string) string {
	return unitRef + "\x00" + outputRef
}

func parseModuleRenderInstanceOutputs(rawInstance map[string]any, instancePath string, logicalOutputs map[string]struct{}) (map[string]moduleRenderInstanceOutput, error) {
	rawOutputs, err := objectListField(rawInstance, instancePath, "outputs")
	if err != nil {
		return nil, err
	}
	if len(rawOutputs) != len(logicalOutputs) {
		return nil, fail(ErrContractConflict, instancePath+".outputs", "render instance must project every logical unit output exactly once")
	}
	outputs := make(map[string]moduleRenderInstanceOutput, len(rawOutputs))
	for outputIndex, rawOutput := range rawOutputs {
		outputPath := fmt.Sprintf("%s.outputs[%d]", instancePath, outputIndex)
		output, err := parseModuleRenderInstanceOutput(rawOutput, outputPath, logicalOutputs, outputs)
		if err != nil {
			return nil, err
		}
		outputs[output.ref] = output
	}
	return outputs, nil
}

func parseModuleRenderInstanceOutput(
	rawOutput map[string]any,
	outputPath string,
	logicalOutputs map[string]struct{},
	outputs map[string]moduleRenderInstanceOutput,
) (moduleRenderInstanceOutput, error) {
	ref, err := stringField(rawOutput, outputPath, "ref")
	if err != nil {
		return moduleRenderInstanceOutput{}, err
	}
	artifactRef, err := stringField(rawOutput, outputPath, "artifactRef")
	if err != nil {
		return moduleRenderInstanceOutput{}, err
	}
	materializedPath, err := stringField(rawOutput, outputPath, "path")
	if err != nil {
		return moduleRenderInstanceOutput{}, err
	}
	if _, declared := logicalOutputs[ref]; !declared {
		return moduleRenderInstanceOutput{}, fail(ErrContractConflict, outputPath+".ref", "instance output %q is not declared by its logical unit", ref)
	}
	if _, duplicate := outputs[ref]; duplicate {
		return moduleRenderInstanceOutput{}, fail(ErrContractConflict, outputPath+".ref", "logical output %q is projected more than once", ref)
	}
	return moduleRenderInstanceOutput{ref: ref, artifactRef: artifactRef, path: materializedPath}, nil
}
