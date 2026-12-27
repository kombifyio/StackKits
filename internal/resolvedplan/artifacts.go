package resolvedplan

import (
	"fmt"
	"path"
	"regexp"
	"sort"

	"github.com/kombifyio/stackkits/internal/terramatestackgraph"
)

var (
	generationArtifactIDPattern   = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	generationArtifactPathPattern = regexp.MustCompile(`^[A-Za-z0-9.][A-Za-z0-9._-]*(/[A-Za-z0-9._-]+)*$`)
	windowsReservedArtifactBase   = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])$`)
)

type generationArtifactRecord struct {
	id                string
	kind              string
	path              string
	format            string
	mode              string
	required          bool
	compatibleTargets []string
	owner             map[string]any
}

type moduleRenderInstance struct {
	id      string
	scope   string
	outputs map[string]moduleRenderInstanceOutput
}

type moduleRenderInstanceOutput struct {
	ref         string
	artifactRef string
	path        string
}

// deriveGenerationArtifacts lowers only CUE-normalized plan authority and the
// contracts carried by selected resolved modules. It has no caller-supplied or
// target-indexed Go metadata fallback.
func deriveGenerationArtifacts(planContracts []map[string]any, modules []any, target, outputRoot string) ([]any, error) {
	if !validGenerationOutputRoot(outputRoot) {
		return nil, fail(ErrContractConflict, "generation.outputRoot", "output root is not a canonical portable relative path")
	}
	records, err := derivePlanArtifactRecords(planContracts, target, outputRoot)
	if err != nil {
		return nil, err
	}
	for index, rawModule := range modules {
		modulePath := fmt.Sprintf("modules[%d]", index)
		module, err := asObject(rawModule, modulePath)
		if err != nil {
			return nil, err
		}
		// A Terramate plan can contain an explicit Terramate wrapper alongside
		// ordinary modules that intentionally retain their OpenTofu contract.
		// The resolved module target is authoritative for its own artifacts.
		moduleTarget, hasModuleTarget, err := optionalStringField(module, modulePath, "renderTarget")
		if err != nil {
			return nil, err
		}
		if !hasModuleTarget {
			moduleTarget = target
		}
		moduleRecords, err := deriveModuleArtifactRecords(module, modulePath, moduleTarget, outputRoot)
		if err != nil {
			return nil, err
		}
		records = append(records, moduleRecords...)
	}
	if err := validateReservedGenerationControlPaths(records, outputRoot); err != nil {
		return nil, err
	}
	if err := validateGenerationArtifactUniqueness(records); err != nil {
		return nil, err
	}
	sort.Slice(records, func(i, j int) bool { return records[i].id < records[j].id })
	artifacts := make([]any, 0, len(records))
	for _, record := range records {
		if record.owner == nil {
			return nil, fail(ErrContractConflict, "generation.artifacts", "generation artifact %q has no exact owner", record.id)
		}
		artifacts = append(artifacts, record.document())
	}
	return artifacts, nil
}

// derivePlanArtifactRecords admits exactly two CUE-governed plan-scope
// artifacts: the resolved-plan snapshot for every target and the Terramate
// stack graph, which exists only under the terramate target.
func derivePlanArtifactRecords(contracts []map[string]any, target, outputRoot string) ([]generationArtifactRecord, error) {
	if len(contracts) == 0 || len(contracts) > 2 {
		return nil, fail(ErrContractConflict, "catalog.planArtifacts", "the CUE-governed plan artifacts are the resolved-plan snapshot and the Terramate stack graph")
	}
	records := make([]generationArtifactRecord, 0, len(contracts))
	seen := make(map[string]struct{}, len(contracts))
	for index, contract := range contracts {
		contractPath := fmt.Sprintf("catalog.planArtifacts[%d]", index)
		record, targets, err := parseGenerationArtifactMetadata(contract, contractPath, "path")
		if err != nil {
			return nil, err
		}
		if _, duplicate := seen[record.id]; duplicate {
			return nil, fail(ErrContractConflict, contractPath, "plan artifact %q is duplicated", record.id)
		}
		seen[record.id] = struct{}{}
		switch {
		case record.id == "resolved-plan" && record.kind == "metadata" && record.path == ".stackkit/resolved-plan.json" && record.format == "json" && record.mode == "0600" && record.required:
			if !contains(targets, target) {
				return nil, fail(ErrContractConflict, contractPath+".compatibleTargets", "resolved-plan does not support generation target %q", target)
			}
		case record.id == terramatestackgraph.ArtifactID && record.kind == "metadata" && record.path == terramatestackgraph.ArtifactPath && record.format == "json" && record.mode == "0640" && record.required &&
			len(targets) == 1 && targets[0] == terramatestackgraph.GenerationTarget:
			if target != terramatestackgraph.GenerationTarget {
				continue
			}
		default:
			return nil, fail(ErrContractConflict, contractPath, "only the exact CUE-governed resolved-plan and Terramate stack graph artifacts are allowed at plan scope")
		}
		record.path = path.Join(outputRoot, record.path)
		record.owner = map[string]any{"kind": "plan"}
		records = append(records, record)
	}
	if _, exists := seen["resolved-plan"]; !exists {
		return nil, fail(ErrContractConflict, "catalog.planArtifacts", "the resolved-plan artifact is required")
	}
	return records, nil
}

func deriveModuleArtifactRecords(module map[string]any, modulePath, target, outputRoot string) ([]generationArtifactRecord, error) {
	moduleID, err := stringField(module, modulePath, "id")
	if err != nil {
		return nil, err
	}
	artifacts, err := resolvedModuleArtifactAuthority(module, modulePath)
	if err != nil {
		return nil, err
	}
	contracts, err := objectListField(artifacts, modulePath+".realizationSupport.artifacts", "contracts")
	if err != nil {
		return nil, err
	}
	requiredRefs, bindings, units, err := indexModuleArtifactOwnership(module, artifacts, modulePath)
	if err != nil {
		return nil, err
	}
	records := make([]generationArtifactRecord, 0, len(contracts))
	seenContracts := make(map[string]struct{}, len(contracts))
	for index, rawContract := range contracts {
		contractPath := fmt.Sprintf("%s.realizationSupport.artifacts.contracts[%d]", modulePath, index)
		contract, targets, err := parseModuleArtifactContract(rawContract, contractPath)
		if err != nil {
			return nil, err
		}
		if err := validateModuleArtifactOwnership(contract, contractPath, target, targets, requiredRefs, bindings, units); err != nil {
			return nil, err
		}
		seenContracts[contract.id] = struct{}{}
		unit := units[contract.unitRef]
		for _, instance := range unit.instances {
			instanceOutput, exists := instance.outputs[contract.outputRef]
			if !exists {
				return nil, fail(ErrContractConflict, contractPath+".outputRef", "render instance %q does not own logical output %q", instance.id, contract.outputRef)
			}
			expectedArtifactRef, expectedPath, err := projectModuleInstanceArtifact(moduleID, contract.id, contract.outputRef, instance)
			if err != nil {
				return nil, err
			}
			if instanceOutput.artifactRef != expectedArtifactRef || instanceOutput.path != expectedPath {
				return nil, fail(ErrContractConflict, contractPath+".outputRef", "render instance %q output projection drifts from governed artifact %q", instance.id, contract.id)
			}
			concrete := contract.generationArtifactRecord
			concrete.id = instanceOutput.artifactRef
			concrete.path = path.Join(outputRoot, instanceOutput.path)
			concrete.owner = map[string]any{
				"kind": "render-instance", "moduleRef": moduleID, "unitRef": contract.unitRef,
				"instanceRef": instance.id, "outputRef": contract.outputRef,
			}
			records = append(records, concrete)
		}
	}
	if len(seenContracts) != len(requiredRefs) || len(seenContracts) != len(bindings) {
		return nil, fail(ErrContractConflict, modulePath+".realizationSupport.artifacts", "module %q has orphan artifact references or output bindings", moduleID)
	}
	return records, nil
}

func projectModuleInstanceArtifact(moduleID, logicalArtifactRef, logicalOutputRef string, instance moduleRenderInstance) (string, string, error) {
	switch instance.scope {
	case "module":
		return logicalArtifactRef, logicalOutputRef, nil
	case "node-local":
		artifactRef := logicalArtifactRef + "-instance-" + instance.id
		outputPath := path.Join("instances", moduleID, instance.id, logicalOutputRef)
		if !generationArtifactIDPattern.MatchString(artifactRef) {
			return "", "", fail(ErrContractConflict, "modules."+moduleID+".renderUnits.instances", "projected artifact ID %q is not portable", artifactRef)
		}
		if !validRelativeGenerationArtifactPath(outputPath) || isStackKitControlNamespacePath(outputPath) {
			return "", "", fail(ErrContractConflict, "modules."+moduleID+".renderUnits.instances", "projected artifact path %q is not portable", outputPath)
		}
		return artifactRef, outputPath, nil
	default:
		return "", "", fail(ErrContractConflict, "modules."+moduleID+".renderUnits.instances", "unsupported render instance scope %q", instance.scope)
	}
}

func resolvedModuleArtifactAuthority(module map[string]any, modulePath string) (map[string]any, error) {
	support, err := objectField(module, modulePath, "realizationSupport")
	if err != nil {
		return nil, err
	}
	return objectField(support, modulePath+".realizationSupport", "artifacts")
}

func (record generationArtifactRecord) document() map[string]any {
	document := map[string]any{
		"id": record.id, "kind": record.kind, "path": record.path,
		"format": record.format, "mode": record.mode, "required": record.required,
	}
	document["owner"] = record.owner
	return document
}
