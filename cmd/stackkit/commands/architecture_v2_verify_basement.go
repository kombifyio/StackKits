package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// verifyArchitectureV2LocalBasementState verifies the Basement core and the
// applications of the node that holds the Homelab owner: the one node of a
// Basement Kit, or the Home node of a Modern Homelab.
func verifyArchitectureV2LocalBasementState(
	ctx context.Context,
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	appliedRequest runtimeexecutor.ExecutionRequest,
	ownerSummary architectureV2OwnerVerifySummary,
	localBinding localevidence.LocalBinding,
	offline bool,
) (architectureV2OwnerVerifySummary, *architectureV2RuntimeVerifySummary, error) {
	if _, err := localevidence.LoadBasementRuntimeCustody(workspaceRoot); err != nil {
		return architectureV2OwnerVerifySummary{}, nil, fmt.Errorf("verify local Basement runtime custody: %w", err)
	}
	binding, err := localevidence.CurrentOwnerRuntimeBinding(workspaceRoot)
	if err != nil {
		return architectureV2OwnerVerifySummary{}, nil, fmt.Errorf("verify PocketID/step-ca owner binding: %w", err)
	}
	ownerSummary.PocketIDSubject = binding.PocketIDSubject
	ownerSummary.OwnerBindingDigest = localevidence.OwnerRuntimeBindingDigest(binding)
	if ownerSummary.OwnerRef != binding.OwnerRef {
		return architectureV2OwnerVerifySummary{}, nil, errors.New("PocketID owner binding differs from local owner custody")
	}
	if offline {
		return ownerSummary, nil, nil
	}
	observation, err := verifyBasementCoreWorkspace(ctx, workspaceRoot, plan, manifest, localBinding)
	if err != nil {
		return ownerSummary, nil, fmt.Errorf("verify live Basement core: %w", err)
	}
	if observation.OwnerRef != ownerSummary.OwnerRef ||
		observation.PocketIDSubject != ownerSummary.PocketIDSubject ||
		observation.OwnerBindingDigest != ownerSummary.OwnerBindingDigest {
		return architectureV2OwnerVerifySummary{}, nil, errors.New("live Basement owner observation differs from signed local binding")
	}
	runtime := &architectureV2RuntimeVerifySummary{
		ExecutionMode: "local-runtime", Live: true,
		ProjectRef: observation.ProjectRef, Status: observation.Status,
		ServiceCount: len(observation.Services), ProbeCount: len(observation.Probes),
	}
	if err := verifyArchitectureV2AppliedWorkloads(ctx, workspaceRoot, appliedRequest, localBinding, runtime); err != nil {
		return ownerSummary, nil, fmt.Errorf("verify live Basement workloads: %w", err)
	}
	return ownerSummary, runtime, nil
}

func verifyBasementCoreWorkspace(
	ctx context.Context,
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	localBinding localevidence.LocalBinding,
) (nativehost.BasementCoreVerifyObservation, error) {
	if ctx == nil {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("Basement workspace verification requires a context")
	}
	requirements := plan.ApplyRequirements()
	unitRef, err := architectureV2CoreRuntimeUnitRef(plan)
	if err != nil {
		return nativehost.BasementCoreVerifyObservation{}, err
	}
	var target generationartifact.ApplyRuntimeRequirement
	var profile nativehost.BasementCoreRuntimeProfile
	targets := 0
	for _, candidate := range requirements.RuntimeInstances {
		candidateProfile, supported := nativehost.BasementCoreRuntimeProfileForModule(candidate.ModuleRef)
		if supported && candidate.OwnerKind == "module" &&
			candidate.OwnerRef == candidateProfile.ModuleRef &&
			candidate.ProviderRef == candidateProfile.ProviderRef &&
			candidate.UnitRef == unitRef &&
			candidate.WorkloadRef == candidateProfile.WorkloadRef {
			target = candidate
			profile = candidateProfile
			targets++
		}
	}
	if targets != 1 {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("verified plan requires exactly one Basement core runtime")
	}
	coreArtifact := architectureV2CoreArtifactShape(target.UnitRef, profile.OutputRef, profile.MaxArtifactBytes)
	if len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 || len(target.ArtifactRefs) != coreArtifact.artifactRefs ||
		target.RuntimeKind != "container" || target.RuntimeDelivery != "stackkit" ||
		target.RuntimeEngine != "docker" {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("verified Basement runtime is not the closed single-node Compose contract")
	}
	channelRef, err := verifiedLocalBasementExecutionChannel(requirements, target, localBinding)
	if err != nil {
		return nativehost.BasementCoreVerifyObservation{}, err
	}
	// The Core artifact is the Compose artifact under the compose target and
	// the Core OpenTofu root main.tf, which embeds the same Compose payload,
	// under the opentofu and terramate targets.
	var (
		artifactRequirement generationartifact.ApplyArtifactRequirement
		rendered            generationartifact.RenderedArtifact
		requirementCount    int
		renderedCount       int
	)
	for _, candidate := range requirements.Artifacts {
		if slices.Contains(target.ArtifactRefs, candidate.ID) && candidate.OutputRef == coreArtifact.outputRef {
			artifactRequirement = candidate
			requirementCount++
		}
	}
	for _, candidate := range manifest.Artifacts {
		if requirementCount == 1 && candidate.ID == artifactRequirement.ID {
			rendered = candidate
			renderedCount++
		}
	}
	if requirementCount != 1 || renderedCount != 1 ||
		artifactRequirement.Kind != coreArtifact.kind || artifactRequirement.Format != coreArtifact.format ||
		artifactRequirement.ExecutionClass != generationartifact.ApplyExecutionClassExecutable ||
		artifactRequirement.UnitRef != target.UnitRef || artifactRequirement.InstanceRef != target.InstanceRef ||
		rendered.Kind != artifactRequirement.Kind || rendered.Format != artifactRequirement.Format ||
		rendered.Mode != artifactRequirement.Mode {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("verified generation lacks the exact executable Basement Compose artifact")
	}
	artifactPath := filepath.Join(workspaceRoot, filepath.FromSlash(rendered.Path))
	info, err := os.Lstat(artifactPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() <= 0 || info.Size() > int64(coreArtifact.maxBytes) {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("Basement Compose artifact is not a bounded plain file")
	}
	content, err := os.ReadFile(artifactPath) // #nosec G304 -- The generation gate has already verified these exact workspace artifact paths.
	if err != nil {
		return nativehost.BasementCoreVerifyObservation{}, fmt.Errorf("read Basement Compose artifact: %w", err)
	}
	digest := sha256.Sum256(content)
	if "sha256:"+hex.EncodeToString(digest[:]) != rendered.SHA256 {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("Basement Compose artifact differs from the CUE-owned standard")
	}
	definition := content
	if coreArtifact.openTofu {
		definition, err = verifyArchitectureV2CoreOpenTofuRoot(workspaceRoot, profile.ModuleRef, content)
		if err != nil {
			return nativehost.BasementCoreVerifyObservation{}, fmt.Errorf("verify the Basement core OpenTofu root: %w", err)
		}
	}
	if !profile.ValidateComposeArtifact(definition) {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("Basement Compose artifact differs from the CUE-owned standard")
	}
	services := append([]nativehost.BasementCoreServiceExpectation(nil), profile.Services...)
	health, err := verifiedBasementCoreHealth(requirements, target)
	if err != nil {
		return nativehost.BasementCoreVerifyObservation{}, err
	}
	project := nativehost.BasementCoreProject{
		ModuleRef: profile.ModuleRef, ProjectRef: target.InstanceRef, SiteRef: target.SiteRefs[0], NodeRef: target.NodeRefs[0],
		ExecutionChannelRef: channelRef, ArtifactID: rendered.ID, ArtifactDigest: rendered.SHA256,
		Definition: definition, Services: services, Health: health,
	}
	operations, err := newArchitectureV2BasementCoreVerifyOperations(workspaceRoot)
	if err != nil {
		return nativehost.BasementCoreVerifyObservation{}, err
	}
	observation, err := operations.VerifyProject(ctx, project)
	if err != nil {
		return nativehost.BasementCoreVerifyObservation{}, err
	}
	if observation.ProjectRef != project.ProjectRef || observation.ArtifactDigest != project.ArtifactDigest ||
		observation.Status != "ready" || len(observation.Services) != len(observation.ExpectedServices(project)) ||
		len(observation.Probes) != len(project.Health) {
		return nativehost.BasementCoreVerifyObservation{}, errors.New("live Basement observation does not prove the exact ready project")
	}
	return observation, nil
}

// newArchitectureV2BasementCoreVerifyOperations is the host observation owner
// of the live Basement core check; tests substitute it.
var newArchitectureV2BasementCoreVerifyOperations = nativehost.NewOSBasementCoreOperations

func verifiedLocalBasementExecutionChannel(
	requirements generationartifact.ApplyRequirements,
	target generationartifact.ApplyRuntimeRequirement,
	localBinding localevidence.LocalBinding,
) (string, error) {
	if len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 ||
		localBinding.SiteRef != target.SiteRefs[0] || localBinding.NodeRef != target.NodeRefs[0] ||
		strings.TrimSpace(localBinding.ChannelRef) == "" {
		return "", errors.New("local owner custody does not bind the exact Basement Site/node/channel")
	}
	matches := 0
	for _, host := range requirements.Hosts {
		if host.SiteRef != target.SiteRefs[0] || host.NodeRef != target.NodeRefs[0] {
			continue
		}
		matches++
		if host.External {
			return "", errors.New("verified Basement host is external and cannot use local owner custody")
		}
		if host.ExecutionChannelRef != "" && host.ExecutionChannelRef != localBinding.ChannelRef {
			return "", errors.New("verified Basement host conflicts with the local owner execution channel")
		}
	}
	if matches != 1 {
		return "", errors.New("verified plan has no unique local Basement host")
	}
	return localBinding.ChannelRef, nil
}

func verifiedBasementCoreHealth(
	requirements generationartifact.ApplyRequirements,
	target generationartifact.ApplyRuntimeRequirement,
) ([]nativehost.BasementCoreHealthExpectation, error) {
	profile, ok := nativehost.BasementCoreRuntimeProfileForModule(target.ModuleRef)
	if !ok {
		return nil, errors.New("verified Basement runtime has an unsupported local profile")
	}
	bySource := make(map[string]generationartifact.ApplyHealthRequirement, len(profile.Health))
	for _, item := range requirements.HealthRequirements {
		for _, want := range profile.Health {
			if item.SourceRef != want.SourceRef || item.Kind != want.Kind ||
				item.TargetKind != want.TargetKind || item.TargetRef != want.TargetRef {
				continue
			}
			if _, duplicate := bySource[item.SourceRef]; duplicate {
				return nil, errors.New("verified Basement health requirements contain a duplicate source")
			}
			bySource[item.SourceRef] = item
		}
	}
	health := make([]nativehost.BasementCoreHealthExpectation, 0, len(profile.Health))
	for _, want := range profile.Health {
		item, ok := bySource[want.SourceRef]
		if !ok {
			return nil, errors.New("verified Basement runtime lacks one of its exact profile postconditions")
		}
		expectation := nativehost.BasementCoreHealthExpectation{
			RequirementID: item.ID, SourceRef: item.SourceRef, Kind: item.Kind,
			Port: want.Port, Path: want.Path,
			ExpectedStatuses: append([]int(nil), want.ExpectedStatuses...),
		}
		health = append(health, expectation)
	}
	return health, nil
}
