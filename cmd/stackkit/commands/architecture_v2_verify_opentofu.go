package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/deploymentcontract"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

func verifyArchitectureV2OpenTofuState(
	ctx context.Context,
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	runtime *architectureV2RuntimeVerifySummary,
	offline bool,
) ([]opentofu.StateInspection, error) {
	if offline || runtime == nil || !runtime.Live {
		return nil, nil
	}
	target, err := upgradelifecycle.GenerationTargetForPlan(plan)
	if err != nil {
		return nil, fmt.Errorf("select OpenTofu state verification target: %w", err)
	}
	owner := opentofu.Runtime{WorkspaceRoot: workspaceRoot}
	expected, err := owner.AdoptedStateRoots()
	if err != nil {
		return nil, err
	}
	if target == opentofu.UnitRef || target == opentofu.TerramateUnitRef {
		planned, err := expectedArchitectureV2OpenTofuStateRoots(workspaceRoot, plan, target)
		if err != nil {
			return nil, fmt.Errorf("bind live OpenTofu state roots: %w", err)
		}
		expected = append(expected, planned...)
	} else if len(expected) == 0 {
		return nil, nil
	}
	states, err := owner.InspectStates(ctx, expected)
	if err != nil {
		return nil, fmt.Errorf("verify live OpenTofu state: %w", err)
	}
	return states, nil
}

// coolifyAPIManagedWorkload reports a Coolify workload its platform API owns
// without an OpenTofu root, proven by its owner-signed node deployment record
// (manager equal to the adapter, no provider recipe). Owner observation verifies
// its runtime. A missing or unreadable record keeps the OpenTofu root expectation.
func coolifyAPIManagedWorkload(workspaceRoot string, adapter *generationartifact.ApplyRuntimeAdapterRequirement, project string) bool {
	if workspaceRoot == "" || adapter == nil || adapter.ID != "coolify" {
		return false
	}
	state, err := deploymentcontract.LoadOwnerHostDeployment(workspaceRoot, project)
	return err == nil && state.Manager == adapter.ID && state.RecipeDigest == ""
}

// nativeMarketplaceRequirement names the natively executed Marketplace unit,
// which the native owner installs without an OpenTofu state root.
func nativeMarketplaceRequirement(moduleRef, unitRef string) bool {
	return moduleRef == architecturev2renderer.MarketplaceCoolifyModuleRef && unitRef == architecturev2renderer.MarketplaceCoolifyUnitRef
}

func expectedArchitectureV2OpenTofuStateRoots(workspaceRoot string, plan generationartifact.VerifiedPlan, target string) ([]opentofu.ExpectedStateRoot, error) {
	coreRuntimeDirs := make(map[string]string)
	for _, binding := range opentofu.DefaultModuleBindings() {
		coreRuntimeDirs[binding.ModuleRef] = binding.RuntimeDir
	}
	contractRoots := map[string]struct{}{
		string(architecturev2.ProductRuntimeOwnerBridgeOriginMTLS):       {},
		string(architecturev2.ProductRuntimeOwnerFederationLink):         {},
		string(architecturev2.ProductRuntimeOwnerFederationControlAgent): {},
		string(architecturev2.ProductRuntimeOwnerBridgePublication):      {},
	}
	byRoot := make(map[string]opentofu.ExpectedStateRoot)
	add := func(root, moduleRef, instanceRef string) error {
		item := opentofu.ExpectedStateRoot{Root: root, ModuleRef: moduleRef, InstanceRef: instanceRef}
		if prior, exists := byRoot[root]; exists {
			if prior != item {
				return fmt.Errorf("OpenTofu root %s has multiple planned owners", root)
			}
			return nil
		}
		byRoot[root] = item
		return nil
	}
	for _, requirement := range plan.ApplyRequirements().RuntimeInstances {
		if runtimeDir, core := coreRuntimeDirs[requirement.ModuleRef]; core && requirement.UnitRef == target {
			root, err := opentofu.RootRelativePath(runtimeDir)
			if err != nil {
				return nil, err
			}
			if err := add(root, requirement.ModuleRef, requirement.InstanceRef); err != nil {
				return nil, err
			}
			continue
		}
		if _, wrapped := contractRoots[requirement.ModuleRef]; wrapped {
			root, err := opentofu.ModuleRootRelativePath(requirement.ModuleRef)
			if err != nil {
				return nil, err
			}
			if err := add(root, requirement.ModuleRef, requirement.InstanceRef); err != nil {
				return nil, err
			}
			continue
		}
		// Only the natively executed Marketplace installation owns no OpenTofu
		// root; its owner observation verifies it. Every other workload unit
		// keeps its stackkit-<workload>-<node> state-root verification.
		if requirement.WorkloadRef != "" && !nativeMarketplaceRequirement(requirement.ModuleRef, requirement.UnitRef) {
			if len(requirement.NodeRefs) == 0 {
				return nil, fmt.Errorf("workload %s has no planned node root", requirement.WorkloadRef)
			}
			for _, nodeRef := range requirement.NodeRefs {
				project := "stackkit-" + requirement.WorkloadRef + "-" + nodeRef
				if coolifyAPIManagedWorkload(workspaceRoot, requirement.RuntimeAdapter, project) {
					continue
				}
				root, err := opentofu.WorkloadRootRelativePath(project)
				if err != nil {
					return nil, err
				}
				if err := add(root, requirement.ModuleRef, requirement.InstanceRef); err != nil {
					return nil, err
				}
			}
		}
	}
	result := make([]opentofu.ExpectedStateRoot, 0, len(byRoot))
	for _, item := range byRoot {
		result = append(result, item)
	}
	slices.SortFunc(result, func(a, b opentofu.ExpectedStateRoot) int { return strings.Compare(a.Root, b.Root) })
	return result, nil
}

// verifyArchitectureV2CloudCoreOpenTofuRoot checks the installed Core
// OpenTofu root of a Cloud core applied under the opentofu or terramate unit;
// a Cloud core applied under the compose unit has no root.
func verifyArchitectureV2CloudCoreOpenTofuRoot(workspaceRoot string, appliedRequest runtimeexecutor.ExecutionRequest) error {
	for _, target := range appliedRequest.RuntimeTargets {
		if target.OwnerKind != "module" || target.ProviderRef != "stackkits-cloud-core" ||
			(target.UnitRef != opentofu.UnitRef && target.UnitRef != opentofu.TerramateUnitRef) {
			continue
		}
		var mainTF []byte
		roots := 0
		for _, artifact := range appliedRequest.Artifacts {
			if slices.Contains(target.ArtifactRefs, artifact.ID) && path.Base(artifact.OutputRef) == opentofu.ConfigFile {
				mainTF = artifact.Content
				roots++
			}
		}
		if roots != 1 {
			return errors.New("applied Cloud core target does not own exactly one OpenTofu root")
		}
		if _, err := verifyArchitectureV2CoreOpenTofuRoot(workspaceRoot, target.ModuleRef, mainTF); err != nil {
			return fmt.Errorf("verify the Cloud core OpenTofu root: %w", err)
		}
	}
	return nil
}

// architectureV2CoreRuntimeUnitRef returns the render unit of the Core
// runtime, which is named after the plan generation target: compose,
// opentofu, or terramate.
func architectureV2CoreRuntimeUnitRef(plan generationartifact.VerifiedPlan) (string, error) {
	target, err := upgradelifecycle.GenerationTargetForPlan(plan)
	if err != nil {
		return "", fmt.Errorf("select the Core runtime unit: %w", err)
	}
	return target, nil
}

// architectureV2CoreArtifact is the governed Core artifact of one runtime
// unit: the Compose artifact, or the Core OpenTofu root main.tf that embeds
// it (plus, under terramate, the stack file beside it).
type architectureV2CoreArtifact struct {
	kind, format, outputRef string
	artifactRefs, maxBytes  int
	openTofu                bool
}

func architectureV2CoreArtifactShape(unitRef, composeOutputRef string, maxComposeBytes int) architectureV2CoreArtifact {
	switch unitRef {
	case opentofu.UnitRef, opentofu.TerramateUnitRef:
		refs := 1
		if unitRef == opentofu.TerramateUnitRef {
			refs = 2
		}
		return architectureV2CoreArtifact{
			kind: unitRef, format: opentofu.ArtifactFormat,
			outputRef:    path.Join(path.Dir(composeOutputRef), opentofu.ConfigFile),
			artifactRefs: refs, maxBytes: 1 << 20, openTofu: true,
		}
	default:
		return architectureV2CoreArtifact{
			kind: "compose", format: "yaml", outputRef: composeOutputRef, artifactRefs: 1, maxBytes: maxComposeBytes,
		}
	}
}

// verifyArchitectureV2CoreOpenTofuRoot binds the installed Core OpenTofu root
// of an opentofu or terramate install to the governed root artifact with the
// rules the executor-state capture uses: the root configuration is the
// artifact, the runtime compose.yaml is the payload it embeds, and the root
// holds applied state. It returns the Compose payload.
func verifyArchitectureV2CoreOpenTofuRoot(workspaceRoot, moduleRef string, mainTF []byte) ([]byte, error) {
	payload, err := architecturev2renderer.ExtractComposePayload(mainTF)
	if err != nil {
		return nil, fmt.Errorf("derive the Compose payload: %w", err)
	}
	runtimeDir, _, ok := nativehost.NativeComposeProject(moduleRef)
	if !ok {
		return nil, errors.New("the Core module has no native runtime directory")
	}
	rootPath, err := opentofu.RootRelativePath(runtimeDir)
	if err != nil {
		return nil, err
	}
	root := filepath.Join(workspaceRoot, filepath.FromSlash(rootPath))
	readPlain := func(name string) ([]byte, error) {
		info, err := os.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a plain file", filepath.Base(name))
		}
		return os.ReadFile(name) // #nosec G304 -- The generation gate has already verified these exact workspace artifact paths.
	}
	config, err := readPlain(filepath.Join(root, opentofu.ConfigFile))
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(config, mainTF) {
		return nil, errors.New("the installed root configuration differs from the governed Core root artifact")
	}
	compose, err := readPlain(filepath.Join(filepath.Dir(root), opentofu.ComposeFile))
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(compose, payload) {
		return nil, errors.New("the runtime compose.yaml differs from the Compose payload of the governed Core root")
	}
	state, err := readPlain(filepath.Join(root, opentofu.StateFile))
	if err != nil || len(state) == 0 {
		return nil, errors.New("the Core OpenTofu root holds no applied state")
	}
	return payload, nil
}
