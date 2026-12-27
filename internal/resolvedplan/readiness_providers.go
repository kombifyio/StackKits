package resolvedplan

import (
	"fmt"
)

type readinessProvider struct {
	id      string
	ref     string
	level   string
	scope   string
	support map[string]any
	inputs  map[string]any
}

func providerExecutionReadiness(raw any, index int, artifactIDs map[string]readinessArtifact, evidenceRefs map[string]struct{}, rendererID string) ([]executionReadinessBlocker, []executionReadinessBlocker, error) {
	provider, err := asObject(raw, fmt.Sprintf("providers[%d]", index))
	if err != nil {
		return nil, nil, err
	}
	id, err := stringField(provider, fmt.Sprintf("providers[%d]", index), "id")
	if err != nil {
		return nil, nil, err
	}
	ref := "provider:" + id
	realization, err := objectField(provider, "providers."+id, "realization")
	if err != nil {
		return nil, nil, err
	}
	kind, err := stringField(realization, "providers."+id+".realization", "kind")
	if err != nil {
		return nil, nil, err
	}
	switch kind {
	case "none":
		return []executionReadinessBlocker{{code: "provider-realization-none", refs: []string{ref}}}, nil, nil
	case "modules":
		return nil, nil, nil
	case "contract":
		return nil, nil, nil
	case "topology":
		return nil, nil, nil
	case "host", "external":
	default:
		return nil, nil, fail(ErrInvalidInput, "providers."+id+".realization.kind", "unsupported realization %q", kind)
	}
	owner, err := objectField(provider, "providers."+id, "owner")
	if err != nil {
		return nil, nil, err
	}
	support, err := objectField(owner, "providers."+id+".owner", "realizationSupport")
	if err != nil {
		return nil, nil, err
	}
	contractVersion, err := stringField(support, "providers."+id+".owner.realizationSupport", "contractVersion")
	if err != nil {
		return nil, nil, err
	}
	if contractVersion != executionReadinessContractVersion {
		return nil, nil, fail(ErrContractConflict, "providers."+id+".owner.realizationSupport.contractVersion", "unsupported realization support contract %q", contractVersion)
	}
	inputs, err := objectField(owner, "providers."+id+".owner", "inputs")
	if err != nil {
		return nil, nil, err
	}
	readiness := readinessProvider{id: id, ref: ref, support: support, inputs: inputs}
	readiness.scope, err = stringField(support, "providers."+id+".owner.realizationSupport", "scope")
	if err != nil {
		return nil, nil, err
	}
	readiness.level, err = stringField(support, "providers."+id+".owner.realizationSupport", "level")
	if err != nil {
		return nil, nil, err
	}
	generation, err := providerGenerationBlockers(readiness, artifactIDs, rendererID)
	if err != nil {
		return nil, nil, err
	}
	applyOnly, err := providerApplyBlockers(readiness, evidenceRefs)
	return generation, applyOnly, err
}

func providerGenerationBlockers(provider readinessProvider, artifactIDs map[string]readinessArtifact, rendererID string) ([]executionReadinessBlocker, error) {
	var blockers []executionReadinessBlocker
	if provider.scope == "umbrella" {
		blockers = append(blockers, executionReadinessBlocker{code: "provider-owner-umbrella", refs: []string{provider.ref}})
	}
	if provider.level == "contract-only" {
		blockers = append(blockers, executionReadinessBlocker{code: "provider-owner-contract-only", refs: []string{provider.ref}})
		return blockers, nil
	}
	compatibleRenderers, err := stringListField(provider.support, "providers."+provider.id+".owner.realizationSupport", "compatibleRendererRefs", true)
	if err != nil {
		return nil, err
	}
	if len(compatibleRenderers) > 0 && !contains(compatibleRenderers, rendererID) {
		blockers = append(blockers, executionReadinessBlocker{code: "renderer-incompatible", refs: []string{provider.ref, "renderer:" + rendererID}})
	}
	inputs, err := objectField(provider.support, "providers."+provider.id+".owner.realizationSupport", "inputs")
	if err != nil {
		return nil, err
	}
	complete, err := boolFieldDefault(inputs, "providers."+provider.id+".owner.realizationSupport.inputs", "contractComplete", false)
	if err != nil {
		return nil, err
	}
	if !complete {
		blockers = append(blockers, executionReadinessBlocker{code: "input-contract-incomplete", refs: []string{provider.ref}})
	}
	requiredInputs, err := stringListField(inputs, "providers."+provider.id+".owner.realizationSupport.inputs", "requiredRefs", false)
	if err != nil {
		return nil, err
	}
	values, err := objectField(provider.inputs, "providers."+provider.id+".owner.inputs", "values")
	if err != nil {
		return nil, err
	}
	secretRefs, err := objectField(provider.inputs, "providers."+provider.id+".owner.inputs", "secretRefs")
	if err != nil {
		return nil, err
	}
	for _, inputRef := range requiredInputs {
		_, inValues := values[inputRef]
		_, inSecrets := secretRefs[inputRef]
		if !inValues && !inSecrets {
			blockers = append(blockers, executionReadinessBlocker{code: "required-input-missing", refs: []string{provider.ref, "input:" + provider.id + "/" + inputRef}})
		}
	}
	artifactSupport, err := objectField(provider.support, "providers."+provider.id+".owner.realizationSupport", "artifacts")
	if err != nil {
		return nil, err
	}
	requiredArtifacts, err := stringListField(artifactSupport, "providers."+provider.id+".owner.realizationSupport.artifacts", "requiredRefs", true)
	if err != nil {
		return nil, err
	}
	for _, artifactRef := range requiredArtifacts {
		artifact, exists := artifactIDs[artifactRef]
		if !exists || !artifact.required {
			blockers = append(blockers, executionReadinessBlocker{code: "required-artifact-missing", refs: []string{provider.ref, "artifact:" + artifactRef}})
		}
	}
	return blockers, nil
}

func providerApplyBlockers(provider readinessProvider, evidenceRefs map[string]struct{}) ([]executionReadinessBlocker, error) {
	return realizationApplyBlockers(
		provider.level,
		provider.ref,
		provider.support,
		"providers."+provider.id+".owner.realizationSupport",
		"provider-owner-apply-support-missing",
		evidenceRefs,
	)
}

type readinessArtifact struct {
	path     string
	required bool
}

func indexReadinessArtifacts(artifacts []any) (map[string]readinessArtifact, error) {
	artifactIDs := make(map[string]readinessArtifact, len(artifacts))
	artifactPaths := make(map[string]string, len(artifacts))
	for index, raw := range artifacts {
		path := fmt.Sprintf("generation.artifacts[%d]", index)
		artifact, err := asObject(raw, path)
		if err != nil {
			return nil, err
		}
		id, err := stringField(artifact, path, "id")
		if err != nil {
			return nil, err
		}
		if _, duplicate := artifactIDs[id]; duplicate {
			return nil, fail(ErrContractConflict, path+".id", "generation artifact %q is duplicated", id)
		}
		required, err := boolFieldDefault(artifact, path, "required", true)
		if err != nil {
			return nil, err
		}
		artifactPath, err := stringField(artifact, path, "path")
		if err != nil {
			return nil, err
		}
		if previousID, duplicate := artifactPaths[artifactPath]; duplicate {
			return nil, fail(ErrContractConflict, path+".path", "generation artifact path %q is already owned by %q", artifactPath, previousID)
		}
		artifactIDs[id] = readinessArtifact{path: artifactPath, required: required}
		artifactPaths[artifactPath] = id
	}
	return artifactIDs, nil
}
