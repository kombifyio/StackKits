package nativehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

const (
	basementCoreProviderRef        = "stackkits-basement-core"
	basementCoreLiteModuleRef      = "stackkits-basement-core-lite-runtime"
	basementCoreUnitRef            = "compose"
	basementCoreWorkloadRef        = "basement-core"
	basementCoreLiteOutputRef      = "platform/basement-core-lite/compose.yaml"
	basementCoreLiteArtifactPrefix = "basement-core-lite-compose-instance-"
	basementCoreLiteImageRef       = "docker.io/library/nginx:alpine"
	basementCoreLiteImageDigest    = "sha256:4a73073bd557c65b759505da037898b61f1be6cbcc3c2c3aeac22d2a470c1752"
	basementCoreMaxArtifactBytes   = 256 << 10
)

type BasementCoreServiceExpectation struct {
	Ref            string
	ImageRef       string
	ImageDigest    string
	HealthRequired bool
}

type BasementCoreHealthExpectation struct {
	RequirementID    string
	SourceRef        string
	Kind             string
	Port             int
	Path             string
	ExpectedStatuses []int
}

// BasementCoreHealthContract is the public, secret-free projection of one
// selected Core profile's post-apply health gate. Commands and local runtime
// owners consume this projection instead of maintaining a second list.
type BasementCoreHealthContract struct {
	SourceRef        string
	Kind             string
	TargetKind       string
	TargetRef        string
	Port             int
	Path             string
	ExpectedStatuses []int
}

// BasementCoreRuntimeProfile is the finite profile identity shared by Apply,
// live Verify, and Restore post-verification. It carries no endpoints,
// credentials, or caller-controlled paths.
type BasementCoreRuntimeProfile struct {
	ProviderRef      string
	ModuleRef        string
	UnitRef          string
	WorkloadRef      string
	OutputRef        string
	ArtifactPrefix   string
	ImageRef         string
	ImageDigest      string
	MaxArtifactBytes int
	Services         []BasementCoreServiceExpectation
	Health           []BasementCoreHealthContract
}

// BasementCoreRuntimeProfileForModule returns the one known local Core
// profile selected by the verified plan. Unknown module identities are
// rejected so a caller cannot turn a generic verifier into a fallback.
func BasementCoreRuntimeProfileForModule(moduleRef string) (BasementCoreRuntimeProfile, bool) {
	profile, ok := basementClosedLocalCoreExecutionProfileForModule(moduleRef)
	if !ok {
		return BasementCoreRuntimeProfile{}, false
	}
	services := profile.serviceContracts()
	result := BasementCoreRuntimeProfile{
		ProviderRef: profile.providerRef, ModuleRef: profile.moduleRef,
		UnitRef: profile.unitRef, WorkloadRef: profile.workloadRef,
		OutputRef: profile.outputRef, ArtifactPrefix: profile.artifactPrefix,
		ImageRef: profile.imageRef, ImageDigest: profile.imageDigest,
		MaxArtifactBytes: profile.maxArtifactBytes,
		Services:         make([]BasementCoreServiceExpectation, len(services)),
		Health:           make([]BasementCoreHealthContract, len(profile.healthSpecs)),
	}
	for index, service := range services {
		result.Services[index] = BasementCoreServiceExpectation(service)
	}
	for index, spec := range profile.healthSpecs {
		result.Health[index] = BasementCoreHealthContract{
			SourceRef: spec.source, Kind: spec.kind, TargetKind: spec.targetKind,
			TargetRef: spec.targetRef, Port: spec.port, Path: spec.path,
			ExpectedStatuses: append([]int(nil), spec.statuses...),
		}
	}
	return result, true
}

func (profile BasementCoreRuntimeProfile) ValidateComposeArtifact(content []byte) bool {
	switch profile.ModuleRef {
	case basementCoreLiteModuleRef:
		return architecturev2renderer.ValidateBasementCoreLiteComposeArtifact(content)
	default:
		return false
	}
}

// BasementCoreProject is the closed, provider-free capability passed to the
// local Docker owner. It contains no executable, Docker endpoint, credential,
// or caller-selected filesystem path.
type BasementCoreProject struct {
	ModuleRef           string
	ProjectRef          string
	SiteRef             string
	NodeRef             string
	ExecutionChannelRef string
	ArtifactID          string
	ArtifactDigest      string
	Definition          []byte
	Services            []BasementCoreServiceExpectation
	Health              []BasementCoreHealthExpectation
}

type BasementCoreServiceObservation struct {
	Ref         string `json:"ref"`
	ImageRef    string `json:"imageRef"`
	ImageDigest string `json:"imageDigest"`
	Status      string `json:"status"`
	Health      string `json:"health"`
}

type BasementCoreProbeObservation struct {
	RequirementID string `json:"requirementId"`
	Status        string `json:"status"`
}

type BasementCoreVerifyObservation struct {
	ProjectRef         string                           `json:"projectRef"`
	ArtifactDigest     string                           `json:"artifactDigest"`
	OwnerRef           string                           `json:"ownerRef"`
	PocketIDSubject    string                           `json:"pocketIdSubject"`
	OwnerBindingDigest string                           `json:"ownerBindingDigest"`
	Status             string                           `json:"status"`
	Services           []BasementCoreServiceObservation `json:"services"`
	Probes             []BasementCoreProbeObservation   `json:"probes"`
	// Joined reports a core joined to the homelab's Authority: it runs every
	// pinned service except Pocket ID (identity target §4).
	Joined bool `json:"joined,omitempty"`
}

type BasementCoreOperations interface {
	VerifyProject(context.Context, BasementCoreProject) (BasementCoreVerifyObservation, error)
}

type BasementCoreAuthority struct {
	ProviderContractHash string
	ModuleContractHash   string
	HealthContractHashes map[string]string
}

type closedLocalCoreExecutionProfile struct {
	displayName             string
	providerRef             string
	moduleRef               string
	unitRef                 string
	workloadRef             string
	outputRef               string
	artifactPrefix          string
	imageRef                string
	imageDigest             string
	maxArtifactBytes        int
	healthSpecs             []basementCoreHealthSpec
	rendererContract        func() architecturev2renderer.RendererContract
	serviceContracts        func() []architecturev2renderer.BasementCoreServiceContract
	validateComposeArtifact func([]byte) bool
}

func basementClosedLocalCoreLiteExecutionProfile() closedLocalCoreExecutionProfile {
	return closedLocalCoreExecutionProfile{
		displayName: "Basement core lite", providerRef: basementCoreProviderRef,
		moduleRef: basementCoreLiteModuleRef, unitRef: basementCoreUnitRef,
		workloadRef: basementCoreWorkloadRef, outputRef: basementCoreLiteOutputRef,
		artifactPrefix: basementCoreLiteArtifactPrefix, imageRef: basementCoreLiteImageRef,
		imageDigest: basementCoreLiteImageDigest, maxArtifactBytes: basementCoreMaxArtifactBytes,
		healthSpecs:             basementCoreHealthSpecs,
		rendererContract:        architecturev2renderer.BasementCoreLiteComposeRendererContract,
		serviceContracts:        architecturev2renderer.BasementCoreLiteServiceContracts,
		validateComposeArtifact: architecturev2renderer.ValidateBasementCoreLiteComposeArtifact,
	}
}

func basementClosedLocalCoreExecutionProfileForModule(moduleRef string) (closedLocalCoreExecutionProfile, bool) {
	switch moduleRef {
	case basementCoreLiteModuleRef:
		return basementClosedLocalCoreLiteExecutionProfile(), true
	default:
		return closedLocalCoreExecutionProfile{}, false
	}
}

func exactClosedLocalCoreArtifact(artifacts []runtimeexecutor.Artifact, target runtimeexecutor.RuntimeTarget, artifactID, unitHash string, profile closedLocalCoreExecutionProfile) (runtimeexecutor.Artifact, error) {
	var artifact runtimeexecutor.Artifact
	found := 0
	for _, candidate := range artifacts {
		if candidate.ID == artifactID {
			artifact = candidate
			found++
		}
	}
	if found != 1 || artifact.Kind != "compose" || artifact.Format != "yaml" || artifact.Mode != "0640" ||
		artifact.OwnerKind != "render-instance" || artifact.OwnerRef != target.InstanceRef ||
		artifact.OwnerContractHash != unitHash || artifact.ProviderRef != target.ProviderRef ||
		artifact.ProviderContractHash != target.ProviderContractHash || artifact.ModuleRef != target.ModuleRef ||
		artifact.ModuleContractHash != target.ModuleContractHash || artifact.UnitRef != target.UnitRef ||
		artifact.UnitContractHash != unitHash || artifact.InstanceRef != target.InstanceRef ||
		artifact.OutputRef != profile.outputRef || !slices.Equal(artifact.SiteRefs, target.SiteRefs) ||
		!slices.Equal(artifact.NodeRefs, target.NodeRefs) || len(artifact.Content) == 0 ||
		len(artifact.Content) > profile.maxArtifactBytes ||
		!profile.validateComposeArtifact(artifact.Content) {
		return runtimeexecutor.Artifact{}, fmt.Errorf("artifact is not the exact CUE-owned %s Compose instance", profile.displayName)
	}
	sum := sha256.Sum256(artifact.Content)
	if artifact.Digest != "sha256:"+hex.EncodeToString(sum[:]) {
		return runtimeexecutor.Artifact{}, errors.New("Basement core artifact digest does not match immutable content")
	}
	return artifact, nil
}

type basementCoreHealthSpec struct {
	source, kind, targetKind, targetRef, path string
	port, probePort, timeout                  int
	statuses                                  []int
}

var basementCoreHealthSpecs = []basementCoreHealthSpec{
	{source: "basement-hub-http", kind: "http", targetKind: "module", targetRef: basementCoreLiteModuleRef, path: "/healthz", port: 80, timeout: 30, statuses: []int{200, 301}},
	{source: "basement-router-http", kind: "http", targetKind: "module", targetRef: basementCoreLiteModuleRef, path: "/ping", port: 8080, timeout: 30, statuses: []int{200}},
	{source: "local-kopia-runtime-container", kind: "container", targetKind: "module", targetRef: basementCoreLiteModuleRef},
	{source: "pocketid-http", kind: "http", targetKind: "module", targetRef: basementCoreLiteModuleRef, path: "/", port: 1411, timeout: 30, statuses: []int{200, 302}},
	{source: "stackkit-mcp-route", kind: "http", targetKind: "module", targetRef: basementCoreLiteModuleRef, path: "/api/http/routers/stackkit-mcp@docker", port: 8080, timeout: 30, statuses: []int{200}},
	{source: "stackkit-server-http", kind: "http", targetKind: "module", targetRef: basementCoreLiteModuleRef, path: "/health", port: 8082, timeout: 30, statuses: []int{200}},
	{source: "step-ca-tcp", kind: "tcp", targetKind: "module", targetRef: basementCoreLiteModuleRef, port: 9000, timeout: 30},
	{source: "tinyauth-http", kind: "http", targetKind: "module", targetRef: basementCoreLiteModuleRef, path: "/", port: 4000, timeout: 30, statuses: []int{200, 302}},
}

func exactClosedLocalCoreHealth(input []runtimeexecutor.HealthTarget, target runtimeexecutor.RuntimeTarget, authority BasementCoreAuthority, profile closedLocalCoreExecutionProfile) ([]runtimeexecutor.HealthTarget, []BasementCoreHealthExpectation, error) {
	bySource := make(map[string]runtimeexecutor.HealthTarget, len(input))
	for _, item := range input {
		if _, duplicate := bySource[item.SourceRef]; duplicate {
			return nil, nil, errors.New("Basement core health targets contain a duplicate source")
		}
		bySource[item.SourceRef] = item
	}
	health := make([]runtimeexecutor.HealthTarget, 0, len(profile.healthSpecs))
	expectations := make([]BasementCoreHealthExpectation, 0, len(profile.healthSpecs))
	for _, spec := range profile.healthSpecs {
		item, ok := bySource[spec.source]
		hash, trusted := authority.HealthContractHashes[spec.source]
		if !ok || !trusted || !validCoreHostBootstrapDigest(hash) ||
			item.ContractHash != hash || item.Phase != "post-apply" || item.Kind != spec.kind ||
			item.TargetKind != spec.targetKind || item.TargetRef != spec.targetRef ||
			item.RouteRef != "" || item.BackendPoolRef != "" ||
			!slices.Equal(item.SiteRefs, target.SiteRefs) || !slices.Equal(item.NodeRefs, target.NodeRefs) {
			return nil, nil, errors.New("health target is not the exact Basement core postcondition")
		}
		if spec.kind == "contract" {
			if item.Probe != nil {
				return nil, nil, errors.New("Basement core provider contract must not carry a caller probe")
			}
		} else {
			// Direct module probes are executor-owned in runtimeexecutor/v1;
			// only route gates may carry a caller Probe DTO. If a future
			// contract supplies one, it must still match the CUE-owned spec.
			if item.Probe != nil && (item.Probe.Protocol != spec.kind || item.Probe.Port != spec.port ||
				item.Probe.TimeoutSeconds != spec.timeout || item.Probe.Path != spec.path ||
				(spec.kind == "http" && (item.Probe.Method != "GET" ||
					!slices.Equal(item.Probe.ExpectedStatuses, spec.statuses)))) {
				return nil, nil, errors.New("Basement core health probe differs from the CUE-owned contract")
			}
		}
		health = append(health, item)
		expectations = append(expectations, BasementCoreHealthExpectation{
			RequirementID: item.RequirementID, SourceRef: spec.source, Kind: spec.kind,
			Port: spec.port, Path: spec.path, ExpectedStatuses: append([]int(nil), spec.statuses...),
		})
	}
	return health, expectations, nil
}

func validateBasementCoreVerification(project BasementCoreProject, observation BasementCoreVerifyObservation) error {
	project.Services = observation.ExpectedServices(project)
	if observation.ProjectRef != project.ProjectRef || observation.ArtifactDigest != project.ArtifactDigest ||
		observation.OwnerRef == "" || observation.PocketIDSubject == "" ||
		!validCoreHostBootstrapDigest(observation.OwnerBindingDigest) ||
		observation.Status != "ready" || len(observation.Services) != len(project.Services) ||
		len(observation.Probes) != len(project.Health) {
		return errors.New("Basement core verification does not prove the exact ready project")
	}
	wantServices := append([]BasementCoreServiceExpectation(nil), project.Services...)
	gotServices := append([]BasementCoreServiceObservation(nil), observation.Services...)
	sort.Slice(wantServices, func(i, j int) bool { return wantServices[i].Ref < wantServices[j].Ref })
	sort.Slice(gotServices, func(i, j int) bool { return gotServices[i].Ref < gotServices[j].Ref })
	for index, want := range wantServices {
		got := gotServices[index]
		wantHealth := "not-configured"
		if want.HealthRequired {
			wantHealth = "healthy"
		}
		if got.Ref != want.Ref || got.ImageRef != want.ImageRef || got.ImageDigest != want.ImageDigest ||
			got.Status != "running" || got.Health != wantHealth {
			return errors.New("Basement core verification does not prove every pinned service")
		}
	}
	wantProbes := make(map[string]struct{}, len(project.Health))
	for _, item := range project.Health {
		wantProbes[item.RequirementID] = struct{}{}
	}
	for _, item := range observation.Probes {
		if _, ok := wantProbes[item.RequirementID]; !ok || item.Status != "healthy" {
			return errors.New("Basement core verification does not prove every governed probe")
		}
		delete(wantProbes, item.RequirementID)
	}
	if len(wantProbes) != 0 {
		return errors.New("Basement core verification omitted a governed probe")
	}
	return nil
}
