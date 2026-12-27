package restoreactivation

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"

	"github.com/kombifyio/stackkits/internal/generationartifact"
)

func derivePlanAuthority(
	raw []byte,
	manifest generationartifact.ArtifactManifest,
	operationID string,
	applicationVolumeSets ...[]Volume,
) (planAuthority, error) {
	if len(applicationVolumeSets) > 1 {
		return planAuthority{}, errors.New("restoreactivation: application volume authority is ambiguous")
	}
	var applicationVolumes []Volume
	if len(applicationVolumeSets) == 1 {
		applicationVolumes = applicationVolumeSets[0]
	}
	var plan map[string]any
	if err := json.Unmarshal(raw, &plan); err != nil {
		return planAuthority{}, fmt.Errorf("restoreactivation: decode verified plan: %w", err)
	}
	kit, err := object(plan, "kit")
	if err != nil || text(kit, "slug") == "" {
		return planAuthority{}, errors.New("restoreactivation: plan kit identity is absent")
	}
	kitSlug := text(kit, "slug")
	stackID := text(plan, "stackId")
	if !portableNamePattern.MatchString(stackID) {
		return planAuthority{}, errors.New("restoreactivation: plan stack ID is not a portable runtime identity")
	}
	modules, err := array(plan, "modules")
	if err != nil {
		return planAuthority{}, errors.New("restoreactivation: plan modules are absent")
	}
	core, source, err := selectCoreBackupSource(kitSlug, modules)
	if err != nil {
		return planAuthority{}, err
	}
	coreModuleID := source.moduleID
	// Under the opentofu and terramate targets the Core runtime is the same
	// Compose project applied through an OpenTofu root whose main.tf embeds
	// the Compose artifact byte for byte (ADR-0045 Stage 1).
	renderTarget := text(core, "renderTarget")
	if renderTarget != renderTargetCompose && renderTarget != renderTargetOpenTofu && renderTarget != renderTargetTerramate {
		return planAuthority{}, errors.New("restoreactivation: the kit core runtime has no supported generation target")
	}
	runtime, err := object(core, "runtime")
	if err != nil || text(runtime, "kind") != "container" || text(runtime, "engine") != "docker" ||
		text(runtime, "delivery") != "stackkit" || text(runtime, "execution") != "executable" {
		return planAuthority{}, errors.New("restoreactivation: the kit core runtime is not the exact executable StackKits Docker runtime")
	}
	components, err := array(runtime, "components")
	if err != nil || len(components) == 0 {
		return planAuthority{}, errors.New("restoreactivation: the kit core runtime has no governed components")
	}
	logicalVolumes, kopiaImage, stagingLogical, stagingRoot, err := deriveVolumes(components, source.coreHoldsNoData())
	if err != nil {
		return planAuthority{}, err
	}
	managedNames, policyArtifactID, err := deriveSourcePolicy(core, source, stagingRoot)
	if err != nil {
		return planAuthority{}, err
	}
	composeProject, volumes, liveNames, err := bindManagedVolumes(logicalVolumes, managedNames, applicationVolumes, operationID, source.composeProject())
	if err != nil {
		return planAuthority{}, err
	}
	stagingVolume := composeProject + "_" + stagingLogical
	liveSet := make(map[string]struct{}, len(liveNames))
	for _, liveName := range liveNames {
		liveSet[liveName] = struct{}{}
		if liveName == stagingVolume {
			return planAuthority{}, errors.New("restoreactivation: restore staging volume collides with a managed live volume")
		}
	}
	for _, volume := range volumes {
		if _, collision := liveSet[volume.RollbackName]; collision || volume.RollbackName == stagingVolume {
			return planAuthority{}, errors.New("restoreactivation: deterministic rollback volume collides with governed runtime volumes")
		}
	}
	composeArtifact, policyArtifact, err := bindManifest(plan, manifest, policyArtifactID, coreModuleID, source.composeOutputRef, renderTarget)
	if err != nil {
		return planAuthority{}, err
	}
	return planAuthority{
		renderTarget:    renderTarget,
		stackID:         stackID,
		composeProject:  composeProject,
		coreRuntimeDir:  source.runtimeDir,
		composeArtifact: composeArtifact,
		policyArtifact:  policyArtifact,
		kopiaImage:      kopiaImage,
		stagingVolume:   stagingVolume,
		stagingRoot:     stagingRoot,
		volumes:         volumes,
		liveNames:       liveNames,
	}, nil
}

// selectCoreBackupSource selects the one core runtime of the plan's kit that
// owns a local Kopia source. A kit without one fails closed with
// ErrCoreBackupSourceAbsent.
func selectCoreBackupSource(kitSlug string, modules []any) (map[string]any, coreBackupSource, error) {
	var core map[string]any
	var selected coreBackupSource
	for _, candidate := range modules {
		module, ok := candidate.(map[string]any)
		if !ok {
			return nil, coreBackupSource{}, errors.New("restoreactivation: plan module is not an object")
		}
		source, known := coreBackupSourceForModule(text(module, "id"))
		if !known || source.kitSlug != kitSlug {
			continue
		}
		if core != nil {
			return nil, coreBackupSource{}, errors.New("restoreactivation: the kit core runtime selection is ambiguous")
		}
		core, selected = module, source
	}
	if core == nil {
		return nil, coreBackupSource{}, fmt.Errorf("%w (kit %q)", ErrCoreBackupSourceAbsent, kitSlug)
	}
	return core, selected, nil
}

func deriveSourcePolicy(core map[string]any, profile coreBackupSource, stagingRoot string) ([]string, string, error) {
	source, artifactID, err := readSourcePolicy(core, profile.policyOutputRef)
	if err != nil {
		return nil, "", err
	}
	if source == nil || artifactID == "" || text(source, "kind") != "docker-volume-root" ||
		text(source, "containerPath") == "" || text(source, "hostPath") == "" || source["readOnly"] != true {
		return nil, "", errors.New("restoreactivation: backup source authority is incomplete")
	}
	if text(source, "coreModuleRef") != profile.moduleID {
		return nil, "", errors.New("restoreactivation: backup source authority is not bound to the selected core profile")
	}
	managed, err := stringArray(source, "managedVolumeNames")
	if err != nil || len(managed) == 0 {
		return nil, "", errors.New("restoreactivation: backup source managedVolumeNames is empty or invalid")
	}
	excludes, err := stringArray(source, "excludePaths")
	if err != nil {
		return nil, "", errors.New("restoreactivation: backup source exclusions are invalid")
	}
	expectedStagingExclusion := text(source, "containerPath") + "/" +
		profile.composeProject() + "_kopia-restore-staging/_data"
	stagingExcluded := false
	for _, excluded := range excludes {
		if excluded == expectedStagingExclusion {
			if stagingExcluded {
				return nil, "", errors.New("restoreactivation: backup staging exclusion is ambiguous")
			}
			stagingExcluded = true
		}
	}
	if !stagingExcluded || stagingRoot != "/restore-staging" {
		return nil, "", errors.New("restoreactivation: isolated restore staging is not excluded from backups")
	}
	return managed, artifactID, nil
}

// readSourcePolicy is the single reader for the CUE-owned source-policy unit.
// Callers may apply their domain-specific checks after this structural binding,
// but must not read mutable generated policy files as a replacement authority.
func readSourcePolicy(core map[string]any, expectedOutputRef string) (map[string]any, string, error) {
	units, err := array(core, "renderUnits")
	if err != nil {
		return nil, "", errors.New("restoreactivation: the kit core render units are absent")
	}
	var source map[string]any
	var artifactID string
	for _, raw := range units {
		unit, ok := raw.(map[string]any)
		if !ok {
			return nil, "", errors.New("restoreactivation: core render unit is not an object")
		}
		if text(unit, "id") != "source-policy" {
			continue
		}
		if source != nil || text(unit, "kind") != "native-config" || text(unit, "applyMode") != "artifact-only" {
			return nil, "", errors.New("restoreactivation: backup source-policy selection is ambiguous")
		}
		values, valueErr := object(unit, "values")
		if valueErr != nil {
			return nil, "", errors.New("restoreactivation: backup source-policy values are absent")
		}
		source, valueErr = object(values, "backup-source")
		if valueErr != nil {
			return nil, "", errors.New("restoreactivation: backup source authority is absent")
		}
		instances, instanceErr := array(unit, "instances")
		if instanceErr != nil || len(instances) != 1 {
			return nil, "", errors.New("restoreactivation: backup source-policy must have one exact local instance")
		}
		instance, ok := instances[0].(map[string]any)
		if !ok || text(instance, "scope") != "node-local" {
			return nil, "", errors.New("restoreactivation: backup source-policy instance is not node-local")
		}
		outputs, outputErr := array(instance, "outputs")
		if outputErr != nil || len(outputs) != 1 {
			return nil, "", errors.New("restoreactivation: backup source-policy must have one exact artifact output")
		}
		output, ok := outputs[0].(map[string]any)
		if !ok {
			return nil, "", errors.New("restoreactivation: backup source-policy output is invalid")
		}
		if text(output, "ref") != expectedOutputRef {
			return nil, "", errors.New("restoreactivation: backup source-policy output is not bound to the selected core profile")
		}
		artifactID = text(output, "artifactRef")
	}
	if source == nil || artifactID == "" {
		return nil, "", fmt.Errorf("%w: its source-policy unit is absent", ErrCoreBackupSourceAbsent)
	}
	return source, artifactID, nil
}

func bindManifest(
	plan map[string]any,
	manifest generationartifact.ArtifactManifest,
	policyArtifactID string,
	coreModuleID string,
	composeOutputRef string,
	renderTarget string,
) (generationartifact.RenderedArtifact, generationartifact.RenderedArtifact, error) {
	// The compose target selects the Core Compose artifact; an OpenTofu
	// target selects the Core root main.tf that carries the same payload.
	coreUnitRef, coreOutputRef, coreKind, coreFormat := "compose", composeOutputRef, "compose", "yaml"
	if renderTarget != renderTargetCompose {
		coreUnitRef, coreOutputRef = renderTarget, path.Join(path.Dir(composeOutputRef), openTofuConfigFile)
		coreKind, coreFormat = renderTarget, "hcl"
	}
	generation, err := object(plan, "generation")
	if err != nil {
		return generationartifact.RenderedArtifact{}, generationartifact.RenderedArtifact{}, errors.New("restoreactivation: plan generation authority is absent")
	}
	declared, err := array(generation, "artifacts")
	if err != nil {
		return generationartifact.RenderedArtifact{}, generationartifact.RenderedArtifact{}, errors.New("restoreactivation: plan artifact authority is absent")
	}
	declaredByID := make(map[string]map[string]any, len(declared))
	for _, raw := range declared {
		artifact, ok := raw.(map[string]any)
		if !ok || text(artifact, "id") == "" {
			return generationartifact.RenderedArtifact{}, generationartifact.RenderedArtifact{}, errors.New("restoreactivation: plan artifact declaration is invalid")
		}
		id := text(artifact, "id")
		if _, duplicate := declaredByID[id]; duplicate {
			return generationartifact.RenderedArtifact{}, generationartifact.RenderedArtifact{}, errors.New("restoreactivation: duplicate plan artifact identity")
		}
		declaredByID[id] = artifact
	}
	manifestByID := make(map[string]generationartifact.RenderedArtifact, len(manifest.Artifacts))
	for _, artifact := range manifest.Artifacts {
		if _, duplicate := manifestByID[artifact.ID]; duplicate {
			return generationartifact.RenderedArtifact{}, generationartifact.RenderedArtifact{}, errors.New("restoreactivation: duplicate manifest artifact identity")
		}
		declaredArtifact := declaredByID[artifact.ID]
		if declaredArtifact == nil || artifact.Path != text(declaredArtifact, "path") ||
			artifact.Kind != text(declaredArtifact, "kind") || artifact.Format != text(declaredArtifact, "format") ||
			artifact.Mode != text(declaredArtifact, "mode") {
			return generationartifact.RenderedArtifact{}, generationartifact.RenderedArtifact{}, fmt.Errorf("restoreactivation: manifest artifact %q substitutes its plan declaration", artifact.ID)
		}
		manifestByID[artifact.ID] = artifact
	}
	var compose generationartifact.RenderedArtifact
	for id, declaration := range declaredByID {
		required, _ := declaration["required"].(bool)
		if required {
			if _, exists := manifestByID[id]; !exists {
				return generationartifact.RenderedArtifact{}, generationartifact.RenderedArtifact{}, fmt.Errorf("restoreactivation: required manifest artifact %q is absent", id)
			}
		}
		owner, _ := object(declaration, "owner")
		if text(owner, "moduleRef") == coreModuleID && text(owner, "unitRef") == coreUnitRef {
			if renderTarget == renderTargetTerramate &&
				text(owner, "outputRef") == path.Join(path.Dir(composeOutputRef), terramateStackFile) {
				// The Terramate unit also owns the stack.tm.hcl beside main.tf.
				continue
			}
			if compose.ID != "" || text(owner, "outputRef") != coreOutputRef || text(declaration, "kind") != coreKind || text(declaration, "format") != coreFormat {
				return generationartifact.RenderedArtifact{}, generationartifact.RenderedArtifact{}, errors.New("restoreactivation: the kit core Compose artifact selection is ambiguous")
			}
			compose = manifestByID[id]
		}
	}
	policy := manifestByID[policyArtifactID]
	if compose.ID == "" || !digestPattern.MatchString(compose.SHA256) ||
		policy.ID == "" || !digestPattern.MatchString(policy.SHA256) {
		return generationartifact.RenderedArtifact{}, generationartifact.RenderedArtifact{}, errors.New("restoreactivation: exact Compose or source-policy manifest artifact is absent")
	}
	return compose, policy, nil
}
