package nativehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

const (
	cloudCoreProviderRef    = "stackkits-cloud-core"
	cloudCoreModuleRef      = "stackkits-cloud-core-runtime"
	cloudCoreUnitRef        = "compose"
	cloudCoreWorkloadRef    = "cloud-core"
	cloudCoreOutputRef      = "platform/cloud-core/compose.yaml"
	cloudCoreArtifactPrefix = "cloud-core-compose-instance-"
	cloudCoreImageRef       = "ghcr.io/coollabsio/coolify:4.1.2"
	cloudCoreImageDigest    = "sha256:3a27ba5f7f98ff7763a0a4d6715ec36e564f9622eea8f492c46f90716ea2525f"
)

type CloudCoreProject struct {
	ModuleRef                                         string
	ProjectRef, SiteRef, NodeRef, ExecutionChannelRef string
	ArtifactID, ArtifactDigest                        string
	Definition                                        []byte
	Services                                          []BasementCoreServiceExpectation
	Health                                            []BasementCoreHealthExpectation
}

type CloudCoreApplyObservation struct {
	ProjectRef, ArtifactDigest, Status string
	// The Cloud core owns the same local PocketID owner binding as Basement.
	OwnerRef, PocketIDSubject, OwnerBindingDigest string
	SessionTransitionDigest, SessionOverlayDigest string
}

type CloudCoreVerifyObservation struct {
	ProjectRef, ArtifactDigest, Status            string
	OwnerRef, PocketIDSubject, OwnerBindingDigest string
	SessionTransitionDigest, SessionOverlayDigest string
	SessionComponentMigration                     *localevidence.CloudSessionComponentMigration `json:",omitempty"`
	Services                                      []BasementCoreServiceObservation
	Probes                                        []BasementCoreProbeObservation
}

type CloudCoreOperations interface {
	ApplyProject(context.Context, CloudCoreProject) (CloudCoreApplyObservation, error)
	VerifyProject(context.Context, CloudCoreProject) (CloudCoreVerifyObservation, error)
}

type CloudCoreAuthority struct {
	ProviderContractHash string
	ModuleContractHash   string
	HealthContractHashes map[string]string
}

type CloudCoreExecutor struct {
	profile    cloudCoreExecutionProfile
	identity   runtimeexecutor.ExecutorIdentity
	binding    LocalTargetBinding
	authority  CloudCoreAuthority
	operations CloudCoreOperations
}

func NewCloudCoreExecutor(identity runtimeexecutor.ExecutorIdentity, binding LocalTargetBinding, authority CloudCoreAuthority, operations CloudCoreOperations) *CloudCoreExecutor {
	return &CloudCoreExecutor{identity: identity, binding: binding, authority: cloneCloudCoreAuthority(authority), operations: operations}
}

func NewCloudStandaloneCoreExecutor(identity runtimeexecutor.ExecutorIdentity, binding LocalTargetBinding, authority CloudCoreAuthority, operations CloudCoreOperations) *CloudCoreExecutor {
	executor := NewCloudCoreExecutor(identity, binding, authority, operations)
	executor.profile = cloudCoreExecutionProfile{variant: cloudCoreStandalone}
	return executor
}

// NewCloudJoinedCoreExecutor applies the joined core of a Modern Homelab's
// Cloud member: routing and the remote Access Gate only. Home is its identity
// authority, so its observations carry no owner binding.
func NewCloudJoinedCoreExecutor(identity runtimeexecutor.ExecutorIdentity, binding LocalTargetBinding, authority CloudCoreAuthority, operations CloudCoreOperations) *CloudCoreExecutor {
	executor := NewCloudCoreExecutor(identity, binding, authority, operations)
	executor.profile = cloudCoreExecutionProfile{variant: cloudCoreJoined}
	return executor
}

// VerifyAppliedCloudCore verifies the exact Cloud core child contract retained
// in the sealed Product Apply request without executing Apply a second time.
func VerifyAppliedCloudCore(ctx context.Context, request runtimeexecutor.ExecutionRequest, expectedBinding LocalTargetBinding, operations CloudCoreOperations) (CloudCoreVerifyObservation, error) {
	if ctx == nil || operations == nil {
		return CloudCoreVerifyObservation{}, errors.New("Cloud core verification requires a context and operations owner")
	}
	if err := request.Validate(); err != nil {
		return CloudCoreVerifyObservation{}, fmt.Errorf("validate applied Cloud runtime custody: %w", err)
	}
	child, binding, authority, err := appliedCloudCoreRequest(request)
	if err != nil {
		return CloudCoreVerifyObservation{}, err
	}
	if binding != expectedBinding || strings.TrimSpace(expectedBinding.SiteRef) == "" || strings.TrimSpace(expectedBinding.NodeRef) == "" || strings.TrimSpace(expectedBinding.ExecutionChannelRef) == "" {
		return CloudCoreVerifyObservation{}, errors.New("applied Cloud core target differs from local owner custody")
	}
	profile, _ := cloudCoreProfileForModule(child.RuntimeTargets[0].ModuleRef)
	if unit := child.RuntimeTargets[0].UnitRef; unit != cloudCoreUnitRef {
		// The OpenTofu executor applied the same Compose project from the
		// Core root that embeds it; Verify observes that project.
		profile.unit = unit
	}
	_, _, project, err := validateCloudCoreProfileRequest(child, binding, authority, profile)
	if err != nil {
		return CloudCoreVerifyObservation{}, err
	}
	observation, err := operations.VerifyProject(ctx, project)
	if err != nil {
		return CloudCoreVerifyObservation{}, err
	}
	if err := validateCloudCoreVerification(project, observation); err != nil {
		return CloudCoreVerifyObservation{}, err
	}
	return observation, nil
}

func appliedCloudCoreRequest(root runtimeexecutor.ExecutionRequest) (runtimeexecutor.ExecutionRequest, LocalTargetBinding, CloudCoreAuthority, error) {
	var targets []runtimeexecutor.RuntimeTarget
	for _, target := range root.RuntimeTargets {
		_, known := cloudCoreProfileForModule(target.ModuleRef)
		unitKnown := target.UnitRef == cloudCoreUnitRef || target.UnitRef == cloudCoreOpenTofuUnitRef || target.UnitRef == cloudCoreTerramateUnitRef
		if known && unitKnown && target.OwnerKind == "module" && target.OwnerRef == target.ModuleRef && target.ProviderRef == cloudCoreProviderRef &&
			target.WorkloadRef == cloudCoreWorkloadRef {
			targets = append(targets, target)
		}
	}
	if len(targets) != 1 {
		return runtimeexecutor.ExecutionRequest{}, LocalTargetBinding{}, CloudCoreAuthority{}, errors.New("applied runtime custody requires exactly one Cloud core target")
	}
	target := targets[0]
	profile, _ := cloudCoreProfileForModule(target.ModuleRef)
	if len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 || strings.TrimSpace(target.ExecutionChannelRef) == "" {
		return runtimeexecutor.ExecutionRequest{}, LocalTargetBinding{}, CloudCoreAuthority{}, errors.New("applied Cloud core target lacks one exact Site, node, and execution channel")
	}
	artifactRefs := make(map[string]struct{}, len(target.ArtifactRefs))
	for _, ref := range target.ArtifactRefs {
		artifactRefs[ref] = struct{}{}
	}
	artifacts := make([]runtimeexecutor.Artifact, 0, len(artifactRefs))
	for _, artifact := range root.Artifacts {
		if _, selected := artifactRefs[artifact.ID]; selected {
			artifacts = append(artifacts, artifact)
		}
	}
	allowedHealth := make(map[string]struct{}, len(profile.healthSpecs()))
	for _, spec := range profile.healthSpecs() {
		allowedHealth[spec.source] = struct{}{}
	}
	health := make([]runtimeexecutor.HealthTarget, 0, len(cloudCoreHealthSpecs))
	healthHashes := make(map[string]string, len(cloudCoreHealthSpecs))
	for _, item := range root.HealthTargets {
		belongs := item.RuntimeRequirementID == target.RequirementID
		if item.RuntimeRequirementID == "" {
			belongs = item.TargetKind == "module" && item.TargetRef == profile.moduleRef() &&
				slices.Equal(item.SiteRefs, target.SiteRefs) && slices.Equal(item.NodeRefs, target.NodeRefs)
		}
		if !belongs {
			continue
		}
		_, selectedSource := allowedHealth[item.SourceRef]
		_, selectedRoute := cloudCoreRouteHealthSources[item.TargetRef]
		if !selectedSource && !(item.TargetKind == "route" && selectedRoute) {
			foreignContract := item.Kind == "contract" && (item.TargetKind == "provider" ||
				item.TargetKind == "module" && item.TargetRef != profile.moduleRef())
			if foreignContract {
				// The sealed root request retains plan-only health owned by every
				// module sharing this runtime. Their own executors verify it.
				continue
			}
			return runtimeexecutor.ExecutionRequest{}, LocalTargetBinding{}, CloudCoreAuthority{}, errors.New("applied Cloud core target contains an unknown health contract")
		}
		health = append(health, item)
		healthHashes[item.SourceRef] = item.ContractHash
	}
	child := runtimeexecutor.ExecutionRequest{
		RuntimeTargets: []runtimeexecutor.RuntimeTarget{target}, Artifacts: artifacts, HealthTargets: health,
	}
	binding := LocalTargetBinding{SiteRef: target.SiteRefs[0], NodeRef: target.NodeRefs[0], ExecutionChannelRef: target.ExecutionChannelRef}
	authority := CloudCoreAuthority{
		ProviderContractHash: target.ProviderContractHash, ModuleContractHash: target.ModuleContractHash, HealthContractHashes: healthHashes,
	}
	return child, binding, authority, nil
}

func (e *CloudCoreExecutor) Identity() runtimeexecutor.ExecutorIdentity { return e.identity }

func (e *CloudCoreExecutor) Execute(ctx context.Context, request runtimeexecutor.ExecutionRequest) (runtimeexecutor.ExecutionOutcome, error) {
	if ctx == nil {
		return runtimeexecutor.ExecutionOutcome{}, errors.New("Cloud core executor requires a context")
	}
	if e == nil || e.operations == nil || strings.TrimSpace(e.binding.SiteRef) == "" || strings.TrimSpace(e.binding.NodeRef) == "" ||
		strings.TrimSpace(e.binding.ExecutionChannelRef) == "" || !validCoreHostBootstrapDigest(e.authority.ProviderContractHash) ||
		!validCoreHostBootstrapDigest(e.authority.ModuleContractHash) || len(e.authority.HealthContractHashes) == 0 {
		return runtimeexecutor.ExecutionOutcome{}, errors.New("Cloud core executor requires one explicit authenticated host authority")
	}
	target, health, project, err := validateCloudCoreProfileRequest(request, e.binding, e.authority, e.profile)
	if err != nil {
		return runtimeexecutor.ExecutionOutcome{}, err
	}
	applied, err := e.operations.ApplyProject(ctx, cloneCloudCoreProject(project))
	if err != nil {
		return runtimeexecutor.ExecutionOutcome{}, fmt.Errorf("apply exact Cloud core project: %w", err)
	}
	if applied.ProjectRef != project.ProjectRef || applied.ArtifactDigest != project.ArtifactDigest ||
		!cloudCoreOwnerBindingMatchesModule(project.ModuleRef, applied.OwnerRef, applied.PocketIDSubject, applied.OwnerBindingDigest) ||
		applied.Status != "applied" {
		return runtimeexecutor.ExecutionOutcome{}, errors.New("Cloud core Apply observation does not prove the exact project, artifact, and owner binding")
	}
	verified, err := e.operations.VerifyProject(ctx, cloneCloudCoreProject(project))
	if err != nil {
		return runtimeexecutor.ExecutionOutcome{}, fmt.Errorf("verify exact Cloud core project: %w", err)
	}
	if err := validateCloudCoreVerification(project, verified); err != nil {
		return runtimeexecutor.ExecutionOutcome{}, err
	}
	if applied.OwnerRef != verified.OwnerRef ||
		applied.PocketIDSubject != verified.PocketIDSubject ||
		applied.OwnerBindingDigest != verified.OwnerBindingDigest ||
		applied.SessionTransitionDigest != verified.SessionTransitionDigest || applied.SessionOverlayDigest != verified.SessionOverlayDigest {
		return runtimeexecutor.ExecutionOutcome{}, errors.New("Cloud core verification does not prove the applied owner binding")
	}
	evidence, err := json.Marshal(struct {
		SchemaVersion string                     `json:"schemaVersion"`
		Apply         CloudCoreApplyObservation  `json:"apply"`
		Verify        CloudCoreVerifyObservation `json:"verify"`
	}{"stackkit.cloud-core-apply-evidence/v1", applied, verified})
	if err != nil {
		return runtimeexecutor.ExecutionOutcome{}, err
	}
	sum := sha256.Sum256(evidence)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	outcome := runtimeexecutor.ExecutionOutcome{Runtime: []runtimeexecutor.RuntimeOutcome{{
		RequirementID: target.RequirementID, InstanceRef: target.InstanceRef, Status: runtimeexecutor.RuntimeStatusApplied,
		ObservationRef: "runtime-observation://cloud-core/" + target.InstanceRef, ObservationDigest: digest,
	}}, Health: make([]runtimeexecutor.HealthOutcome, len(health))}
	for index, item := range health {
		outcome.Health[index] = runtimeexecutor.HealthOutcome{RequirementID: item.RequirementID, TargetRef: item.TargetRef,
			Status: runtimeexecutor.HealthStatusHealthy, ObservationRef: "health-observation://cloud-core/" + item.RequirementID, ObservationDigest: digest}
	}
	sort.Slice(outcome.Health, func(i, j int) bool { return outcome.Health[i].RequirementID < outcome.Health[j].RequirementID })
	return outcome, nil
}

func cloneCloudCoreAuthority(authority CloudCoreAuthority) CloudCoreAuthority {
	result := authority
	result.HealthContractHashes = make(map[string]string, len(authority.HealthContractHashes))
	for key, value := range authority.HealthContractHashes {
		result.HealthContractHashes[key] = value
	}
	return result
}

func cloneCloudCoreProject(project CloudCoreProject) CloudCoreProject {
	project.Definition = append([]byte(nil), project.Definition...)
	project.Services = append([]BasementCoreServiceExpectation(nil), project.Services...)
	project.Health = append([]BasementCoreHealthExpectation(nil), project.Health...)
	for index := range project.Health {
		project.Health[index].ExpectedStatuses = append([]int(nil), project.Health[index].ExpectedStatuses...)
	}
	return project
}

func validateCloudCoreRequest(request runtimeexecutor.ExecutionRequest, binding LocalTargetBinding, authority CloudCoreAuthority) (runtimeexecutor.RuntimeTarget, []runtimeexecutor.HealthTarget, CloudCoreProject, error) {
	return validateCloudCoreProfileRequest(request, binding, authority, cloudCoreExecutionProfile{})
}

func validateCloudCoreProfileRequest(request runtimeexecutor.ExecutionRequest, binding LocalTargetBinding, authority CloudCoreAuthority, profile cloudCoreExecutionProfile) (runtimeexecutor.RuntimeTarget, []runtimeexecutor.HealthTarget, CloudCoreProject, error) {
	if len(request.RuntimeTargets) != 1 || len(request.AccessBindings) != 0 || len(request.HealthTargets) == 0 {
		return runtimeexecutor.RuntimeTarget{}, nil, CloudCoreProject{}, errors.New("Cloud core requires one runtime, at least one health target, and no access binding")
	}
	target := request.RuntimeTargets[0]
	contract := profile.contract()
	imageRef, imageDigest := profile.image()
	instanceRef := profile.unitRef() + "-node-" + binding.NodeRef
	artifactID := profile.artifactPrefix() + instanceRef
	if target.OwnerKind != "module" || target.OwnerRef != profile.moduleRef() || target.OwnerVersion != "" || target.ProviderRef != cloudCoreProviderRef ||
		target.ProviderContractHash != authority.ProviderContractHash || target.ModuleRef != profile.moduleRef() || target.OwnerContractHash != authority.ModuleContractHash ||
		target.ModuleContractHash != authority.ModuleContractHash || target.UnitRef != profile.unitRef() || target.UnitContractHash != contract.ContractHash ||
		target.RuntimeKind != "container" || target.RuntimeDelivery != "stackkit" || target.RuntimeEngine != "docker" || target.InstanceRef != instanceRef ||
		target.WorkloadRef != cloudCoreWorkloadRef || target.ImageRef != imageRef || target.ImageDigest != imageDigest ||
		target.ExecutionChannelRef != binding.ExecutionChannelRef || !slices.Equal(target.SiteRefs, []string{binding.SiteRef}) ||
		!slices.Equal(target.NodeRefs, []string{binding.NodeRef}) || len(target.DaemonBindings) != 0 || len(target.AccessCapabilities) != 0 ||
		len(target.AccessBindingRefs) != 0 || len(target.BackupTargetCapabilities) != 0 || len(target.BackupTargetBindingRefs) != 0 ||
		target.RuntimeAdapter != nil || (!profile.openTofu() && !slices.Equal(target.ArtifactRefs, []string{artifactID})) {
		return runtimeexecutor.RuntimeTarget{}, nil, CloudCoreProject{}, errors.New("runtime target is not the exact bound Cloud core Compose contract")
	}
	artifactKind, artifactFormat := "compose", "yaml"
	var artifact runtimeexecutor.Artifact
	var err error
	if profile.openTofu() {
		artifactKind, artifactFormat = profile.unit, "hcl"
		artifact, err = cloudCoreOpenTofuRootArtifact(request.Artifacts, target, profile)
		artifactID = artifact.ID
	} else {
		artifact, err = exactOwnedArtifactWithPlanMetadata(request.Artifacts, artifactID)
	}
	if err != nil {
		return runtimeexecutor.RuntimeTarget{}, nil, CloudCoreProject{}, fmt.Errorf("select Cloud core artifact: %w", err)
	}
	definition := artifact.Content
	if profile.openTofu() {
		if definition, err = architecturev2renderer.ExtractComposePayload(artifact.Content); err != nil {
			return runtimeexecutor.RuntimeTarget{}, nil, CloudCoreProject{}, fmt.Errorf("derive the Cloud core Compose payload: %w", err)
		}
	}
	if artifact.ID != artifactID || artifact.Kind != artifactKind || artifact.Format != artifactFormat || artifact.Mode != "0640" ||
		artifact.OwnerKind != "render-instance" || artifact.OwnerRef != instanceRef || artifact.OwnerContractHash != contract.ContractHash ||
		artifact.ProviderRef != cloudCoreProviderRef || artifact.ProviderContractHash != authority.ProviderContractHash || artifact.ModuleRef != profile.moduleRef() ||
		artifact.ModuleContractHash != authority.ModuleContractHash || artifact.UnitRef != profile.unitRef() || artifact.UnitContractHash != contract.ContractHash ||
		artifact.InstanceRef != instanceRef || artifact.OutputRef != profile.coreOutputRef() || !slices.Equal(artifact.SiteRefs, target.SiteRefs) ||
		!slices.Equal(artifact.NodeRefs, target.NodeRefs) || len(artifact.Content) == 0 || len(definition) > basementCoreMaxArtifactBytes ||
		!profile.validArtifact(definition) {
		return runtimeexecutor.RuntimeTarget{}, nil, CloudCoreProject{}, errors.New("artifact is not the exact generated Cloud core Compose definition")
	}
	sum := sha256.Sum256(artifact.Content)
	if artifact.Digest != "sha256:"+hex.EncodeToString(sum[:]) {
		return runtimeexecutor.RuntimeTarget{}, nil, CloudCoreProject{}, errors.New("Cloud core artifact digest does not match its immutable content")
	}
	health, expectations, err := exactCloudCoreProfileHealth(request.HealthTargets, target, authority, profile)
	if err != nil {
		return runtimeexecutor.RuntimeTarget{}, nil, CloudCoreProject{}, err
	}
	contracts := profile.services()
	services := make([]BasementCoreServiceExpectation, len(contracts))
	for index, contract := range contracts {
		services[index] = BasementCoreServiceExpectation(contract)
	}
	return target, health, CloudCoreProject{ModuleRef: profile.moduleRef(), ProjectRef: target.InstanceRef, SiteRef: binding.SiteRef, NodeRef: binding.NodeRef,
		ExecutionChannelRef: binding.ExecutionChannelRef, ArtifactID: artifact.ID, ArtifactDigest: artifact.Digest,
		Definition: append([]byte(nil), definition...), Services: services, Health: expectations}, nil
}

// cloudCoreOpenTofuRootArtifact selects the Core root main.tf the OpenTofu or
// Terramate target owns. Under terramate the target also owns its stack file;
// only immutable resolved-plan metadata may accompany them.
func cloudCoreOpenTofuRootArtifact(artifacts []runtimeexecutor.Artifact, target runtimeexecutor.RuntimeTarget, profile cloudCoreExecutionProfile) (runtimeexecutor.Artifact, error) {
	wantRefs := 1
	if profile.unit == cloudCoreTerramateUnitRef {
		wantRefs = 2
	}
	stackRef := path.Join(path.Dir(profile.outputRef()), "stack.tm.hcl")
	var root runtimeexecutor.Artifact
	roots, stacks, owned := 0, 0, 0
	for _, candidate := range artifacts {
		if !slices.Contains(target.ArtifactRefs, candidate.ID) {
			if candidate.OwnerKind != "plan" || candidate.ExecutionClass != runtimeexecutor.ArtifactExecutionClassPlan ||
				candidate.Kind != "metadata" || candidate.Format != "json" {
				return runtimeexecutor.Artifact{}, errors.New("request contains an unrelated executable artifact")
			}
			continue
		}
		owned++
		switch candidate.OutputRef {
		case profile.coreOutputRef():
			root = candidate
			roots++
		case stackRef:
			if profile.unit == cloudCoreTerramateUnitRef && candidate.Kind == profile.unit && candidate.UnitRef == profile.unit &&
				candidate.InstanceRef == target.InstanceRef {
				stacks++
			}
		}
	}
	if len(target.ArtifactRefs) != wantRefs || owned != wantRefs || roots != 1 || roots+stacks != wantRefs {
		return runtimeexecutor.Artifact{}, errors.New("request does not contain exactly the governed Cloud core OpenTofu root")
	}
	return root, nil
}

// Cloud module health contracts use container target ports; the local owner
// probes the exact host listeners published by the Cloud Compose artifact.
var cloudCoreHealthSpecs = []basementCoreHealthSpec{
	{source: "cloud-coolify-http", kind: "http", targetKind: "module", targetRef: cloudCoreModuleRef, path: "/", port: 8080, probePort: 8000, timeout: 30, statuses: []int{200, 302}},
	{source: "cloud-hub-http", kind: "http", targetKind: "module", targetRef: cloudCoreModuleRef, path: "/healthz", port: 80, probePort: 8081, timeout: 30, statuses: []int{200}},
	{source: "cloud-pocketid-http", kind: "http", targetKind: "module", targetRef: cloudCoreModuleRef, path: "/", port: 1411, probePort: 1411, timeout: 30, statuses: []int{200, 302}},
	{source: "cloud-router-http", kind: "http", targetKind: "module", targetRef: cloudCoreModuleRef, path: "/ping", port: 8080, probePort: 8080, timeout: 30, statuses: []int{200}},
	{source: "cloud-stackkit-mcp-route", kind: "http", targetKind: "module", targetRef: cloudCoreModuleRef, path: "/api/http/routers/stackkit-mcp@docker", port: 8080, probePort: 8080, timeout: 30, statuses: []int{200}},
	{source: "cloud-stackkit-server-http", kind: "http", targetKind: "module", targetRef: cloudCoreModuleRef, path: "/health", port: 8082, probePort: 8082, timeout: 30, statuses: []int{200}},
	{source: "cloud-tinyauth-http", kind: "http", targetKind: "module", targetRef: cloudCoreModuleRef, path: "/", port: 3000, probePort: 4000, timeout: 30, statuses: []int{200, 302}},
}

var cloudCoreRouteHealthSources = map[string]string{
	"cloud-coolify-public":  "cloud-coolify-http",
	"cloud-hub-public":      "cloud-hub-http",
	"cloud-pocketid-public": "cloud-pocketid-http",
	"cloud-tinyauth-public": "cloud-tinyauth-http",
}

func exactCloudCoreProfileHealth(input []runtimeexecutor.HealthTarget, target runtimeexecutor.RuntimeTarget, authority CloudCoreAuthority, profile cloudCoreExecutionProfile) ([]runtimeexecutor.HealthTarget, []BasementCoreHealthExpectation, error) {
	bySource := make(map[string]runtimeexecutor.HealthTarget, len(input))
	byRequirement := make(map[string]runtimeexecutor.HealthTarget, len(input))
	for _, item := range input {
		if _, duplicate := bySource[item.SourceRef]; duplicate {
			return nil, nil, errors.New("Cloud core health targets contain a duplicate source")
		}
		bySource[item.SourceRef] = item
		byRequirement[item.RequirementID] = item
	}
	health := make([]runtimeexecutor.HealthTarget, 0, len(cloudCoreHealthSpecs))
	expectations := make([]BasementCoreHealthExpectation, 0, len(cloudCoreHealthSpecs))
	for _, spec := range profile.healthSpecs() {
		item, ok := bySource[spec.source]
		if !ok {
			// The kit decides which core services it selects; a spec this plan
			// does not carry is simply not part of this rollout.
			continue
		}
		hash, trusted := authority.HealthContractHashes[spec.source]
		if !trusted || !validCoreHostBootstrapDigest(hash) || item.ContractHash != hash || item.Phase != "post-apply" ||
			item.Kind != spec.kind || item.TargetKind != spec.targetKind || item.TargetRef != spec.targetRef ||
			!slices.Equal(item.SiteRefs, target.SiteRefs) || !slices.Equal(item.NodeRefs, target.NodeRefs) {
			return nil, nil, errors.New("Cloud core health authority does not match its CUE-owned contract")
		}
		if item.Probe != nil && (item.Probe.Protocol != spec.kind || item.Probe.Port != spec.port ||
			item.Probe.TimeoutSeconds != spec.timeout || item.Probe.Path != spec.path || item.Probe.Method != "GET" ||
			!slices.Equal(item.Probe.ExpectedStatuses, spec.statuses)) {
			return nil, nil, errors.New("Cloud core health probe differs from the CUE-owned contract")
		}
		health = append(health, item)
		expectations = append(expectations, BasementCoreHealthExpectation{RequirementID: item.RequirementID, SourceRef: item.SourceRef,
			Kind: item.Kind, Port: spec.probePort, Path: spec.path, ExpectedStatuses: append([]int(nil), spec.statuses...)})
	}
	for _, item := range input {
		if item.TargetKind != "route" {
			continue
		}
		source, found := byRequirement[item.SourceRef]
		sourceRef, knownRoute := cloudCoreRouteHealthSources[item.TargetRef]
		spec, knownSource := profile.healthSpec(sourceRef)
		hash, trusted := authority.HealthContractHashes[item.SourceRef]
		if !found || !knownRoute || !knownSource || !trusted || !validCoreHostBootstrapDigest(hash) ||
			item.ContractHash != hash || item.RuntimeRequirementID != target.RequirementID || item.Phase != "post-apply" ||
			item.Kind != "http" || item.RouteRef != item.TargetRef || strings.TrimSpace(item.BackendPoolRef) == "" ||
			source.SourceRef != sourceRef || source.TargetKind != "module" || source.TargetRef != profile.moduleRef() ||
			!slices.Equal(item.SiteRefs, target.SiteRefs) || !slices.Equal(item.NodeRefs, target.NodeRefs) || item.Probe == nil ||
			item.Probe.Protocol != "http" || item.Probe.Port != spec.port || item.Probe.TimeoutSeconds != spec.timeout ||
			item.Probe.Method != "GET" || item.Probe.FollowRedirects || item.Probe.Path != spec.path ||
			!slices.Equal(item.Probe.ExpectedStatuses, spec.statuses) {
			return nil, nil, errors.New("Cloud core route health authority does not match its exact module probe")
		}
		health = append(health, item)
		expectations = append(expectations, BasementCoreHealthExpectation{RequirementID: item.RequirementID, SourceRef: item.SourceRef,
			Kind: item.Kind, Port: spec.probePort, Path: spec.path, ExpectedStatuses: append([]int(nil), spec.statuses...)})
	}
	if len(health) != len(input) {
		return nil, nil, errors.New("Cloud core health authority contains an unsupported target")
	}
	return health, expectations, nil
}

func validateCloudCoreVerification(project CloudCoreProject, observation CloudCoreVerifyObservation) error {
	if observation.ProjectRef != project.ProjectRef || observation.ArtifactDigest != project.ArtifactDigest || observation.Status != "ready" ||
		!cloudCoreOwnerBindingMatchesModule(project.ModuleRef, observation.OwnerRef, observation.PocketIDSubject, observation.OwnerBindingDigest) ||
		len(observation.Services) != len(project.Services) || len(observation.Probes) != len(project.Health) {
		return errors.New("Cloud core verification does not prove the exact ready project")
	}
	if project.ModuleRef == cloudJoinedCoreModuleRef && (observation.SessionComponentMigration != nil ||
		observation.SessionTransitionDigest != "" || observation.SessionOverlayDigest != "") {
		return errors.New("joined Cloud core verification carries no session derivative")
	}
	wantServices := append([]BasementCoreServiceExpectation(nil), project.Services...)
	if observation.SessionComponentMigration != nil {
		if project.ModuleRef != cloudStandaloneCoreModuleRef || !validCoreHostBootstrapDigest(observation.SessionTransitionDigest) || !validCoreHostBootstrapDigest(observation.SessionOverlayDigest) {
			return errors.New("Cloud component observation requires its verified standalone session derivative")
		}
		var err error
		wantServices, err = sessionComponentServices(wantServices, observation.SessionComponentMigration)
		if err != nil {
			return err
		}
	}
	gotServices := append([]BasementCoreServiceObservation(nil), observation.Services...)
	sort.Slice(wantServices, func(i, j int) bool { return wantServices[i].Ref < wantServices[j].Ref })
	sort.Slice(gotServices, func(i, j int) bool { return gotServices[i].Ref < gotServices[j].Ref })
	for index, want := range wantServices {
		got := gotServices[index]
		if got.Ref != want.Ref || got.ImageRef != want.ImageRef || got.ImageDigest != want.ImageDigest || got.Status != "running" ||
			(want.HealthRequired && got.Health != "healthy") || (!want.HealthRequired && got.Health != "not-configured") {
			return errors.New("Cloud core service verification differs from the pinned component graph")
		}
	}
	wantProbes := append([]BasementCoreHealthExpectation(nil), project.Health...)
	gotProbes := append([]BasementCoreProbeObservation(nil), observation.Probes...)
	sort.Slice(wantProbes, func(i, j int) bool { return wantProbes[i].RequirementID < wantProbes[j].RequirementID })
	sort.Slice(gotProbes, func(i, j int) bool { return gotProbes[i].RequirementID < gotProbes[j].RequirementID })
	for index, want := range wantProbes {
		got := gotProbes[index]
		if got.RequirementID != want.RequirementID || got.Status != "healthy" {
			return errors.New("Cloud core probe verification differs from the authorized postconditions")
		}
	}
	return nil
}

// cloudCoreOwnerBindingMatchesModule is the owner rule of each Cloud core: the
// full and standalone cores prove their local Pocket ID owner binding; the
// joined core has none, so any owner field is refused.
func cloudCoreOwnerBindingMatchesModule(moduleRef, ownerRef, pocketIDSubject, ownerBindingDigest string) bool {
	if moduleRef == cloudJoinedCoreModuleRef {
		return ownerRef == "" && pocketIDSubject == "" && ownerBindingDigest == ""
	}
	return ownerRef != "" && pocketIDSubject != "" && validCoreHostBootstrapDigest(ownerBindingDigest)
}

var _ runtimeexecutor.Executor = (*CloudCoreExecutor)(nil)
