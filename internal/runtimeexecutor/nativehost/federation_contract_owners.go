package nativehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

// FederationContractOwner names one of the three Modern Homelab owners whose
// contract every node checks for itself: the federation policy, the
// cross-Site backup boundary and the bridge observability boundary. None of
// them changes the host. The policy is enforced by the node's inter-site link;
// cross-Site copies and a telemetry backend are not part of the first Beta, so
// their owners prove the boundary and claim no protection or monitoring.
type FederationContractOwner string

const (
	FederationContractPolicy        FederationContractOwner = "policy"
	FederationContractBackup        FederationContractOwner = "backup"
	FederationContractObservability FederationContractOwner = "observability"
)

// Statuses a node reports for one federation contract owner.
const (
	FederationContractStatusPolicyChecked   = "contract-checked"
	FederationContractStatusNoCrossSiteCopy = "no-cross-site-copy"
	FederationContractStatusEvidenceOnly    = "evidence-only"
	FederationContractStatusOtherServer     = "other-server"
)

const federationContractMaxArtifactSize = 256 << 10

type federationContractSpec struct {
	providerRef     string
	moduleRef       string
	unitRef         string
	runtimeKind     string
	outputRef       string
	artifactPrefix  string
	healthSourceRef string
	unitContract    func() string
}

var federationContractSpecs = map[FederationContractOwner]federationContractSpec{
	FederationContractPolicy: {
		providerRef: "stackkits-modern-federation-policy", moduleRef: "stackkits-modern-federation-policy-manifest",
		unitRef: "policy-bundle", runtimeKind: "native", outputRef: "modern/federation/policy.json",
		artifactPrefix: "modern-federation-policy-manifest-instance-", healthSourceRef: "modern-federation-policy-enforcement",
		unitContract: func() string { return architecturev2renderer.ModernFederationPolicyRendererContract().ContractHash },
	},
	FederationContractBackup: {
		providerRef: "stackkits-federation-backup", moduleRef: "stackkits-federation-backup-runtime",
		unitRef: "executor-contract", runtimeKind: "host", outputRef: "modern/federation/backup/executor-contract.json",
		artifactPrefix: "federation-backup-executor-contract-instance-", healthSourceRef: "federation-backup-health",
		unitContract: func() string {
			return architecturev2renderer.FederationBackupExecutorBundleRendererContract().ContractHash
		},
	},
	FederationContractObservability: {
		providerRef: "stackkits-federation-observability", moduleRef: "stackkits-federation-observability-runtime",
		unitRef: "executor-contract", runtimeKind: "host", outputRef: "modern/federation/observability/executor-contract.json",
		artifactPrefix: "federation-observability-executor-contract-instance-", healthSourceRef: "federation-observability-health",
		unitContract: func() string {
			return architecturev2renderer.FederationObservabilityExecutorBundleRendererContract().ContractHash
		},
	},
}

// FederationContractOwnerForModule maps a module ref to its contract owner.
func FederationContractOwnerForModule(moduleRef string) (FederationContractOwner, bool) {
	for owner, spec := range federationContractSpecs {
		if spec.moduleRef == moduleRef {
			return owner, true
		}
	}
	return "", false
}

// FederationContractObservation is what one node proved about one owner. It
// is the observation of Apply and the line of Verify.
type FederationContractObservation struct {
	Owner          FederationContractOwner `json:"owner"`
	SiteRef        string                  `json:"siteRef"`
	NodeRef        string                  `json:"nodeRef"`
	SiteKind       string                  `json:"siteKind,omitempty"`
	Status         string                  `json:"status"`
	Message        string                  `json:"message"`
	StackID        string                  `json:"stackId,omitempty"`
	ArtifactDigest string                  `json:"artifactDigest,omitempty"`
	// DeclaredFlows, Publications and PrimaryData are counts and refs of the
	// checked contract, not measurements of traffic or data.
	DeclaredFlows int      `json:"declaredFlows,omitempty"`
	Publications  int      `json:"publications,omitempty"`
	PrimaryData   []string `json:"primaryData,omitempty"`
}

// FederationContractAuthority is the exact construction-owned contract
// identity of one runtime target.
type FederationContractAuthority struct {
	ProviderContractHash string
	ModuleContractHash   string
	HealthContractHash   string
}

// FederationContractExecutor checks one node-local federation contract. It has
// no operations: nothing on the host changes and no peer is contacted.
type FederationContractExecutor struct {
	owner     FederationContractOwner
	identity  runtimeexecutor.ExecutorIdentity
	binding   LocalTargetBinding
	authority FederationContractAuthority
}

// NewFederationContractExecutor binds one owner to one exact Site/node target.
func NewFederationContractExecutor(owner FederationContractOwner, identity runtimeexecutor.ExecutorIdentity, binding LocalTargetBinding, authority FederationContractAuthority) *FederationContractExecutor {
	return &FederationContractExecutor{owner: owner, identity: identity, binding: binding, authority: authority}
}

func (e *FederationContractExecutor) Identity() runtimeexecutor.ExecutorIdentity { return e.identity }

func (e *FederationContractExecutor) Execute(ctx context.Context, request runtimeexecutor.ExecutionRequest) (runtimeexecutor.ExecutionOutcome, error) {
	if ctx == nil {
		return runtimeexecutor.ExecutionOutcome{}, errors.New("federation contract executor requires a context")
	}
	if e == nil || strings.TrimSpace(e.binding.SiteRef) == "" || strings.TrimSpace(e.binding.NodeRef) == "" ||
		strings.TrimSpace(e.binding.ExecutionChannelRef) == "" || !validCoreHostBootstrapDigest(e.authority.ProviderContractHash) ||
		!validCoreHostBootstrapDigest(e.authority.ModuleContractHash) || !validCoreHostBootstrapDigest(e.authority.HealthContractHash) {
		return runtimeexecutor.ExecutionOutcome{}, errors.New("federation contract executor requires one exact Site/node target binding")
	}
	if _, known := federationContractSpecs[e.owner]; !known {
		return runtimeexecutor.ExecutionOutcome{}, fmt.Errorf("federation contract owner %q is unknown", e.owner)
	}
	if err := request.Validate(); err != nil {
		return runtimeexecutor.ExecutionOutcome{}, fmt.Errorf("validate sealed federation %s request: %w", e.owner, err)
	}
	if len(request.RuntimeTargets) != 1 || len(request.HealthTargets) != 1 || len(request.RuntimeTargets[0].ArtifactRefs) != 1 ||
		len(request.AccessBindings) != 0 || len(request.BackupTargetBindings) != 0 {
		return runtimeexecutor.ExecutionOutcome{}, fmt.Errorf("federation %s executor requires one runtime target, health target and artifact and no external binding", e.owner)
	}
	target, health := request.RuntimeTargets[0], request.HealthTargets[0]
	// Apply hands every owner the plan's metadata beside its own artifact.
	artifact, err := exactOwnedArtifactWithPlanMetadata(request.Artifacts, target.ArtifactRefs[0])
	if err != nil {
		return runtimeexecutor.ExecutionOutcome{}, fmt.Errorf("federation %s executor: %w", e.owner, err)
	}
	observation, err := checkFederationContract(e.owner, target, health, artifact, e.binding, &e.authority)
	if err != nil {
		return runtimeexecutor.ExecutionOutcome{}, err
	}
	evidence, err := json.Marshal(struct {
		SchemaVersion string                        `json:"schemaVersion"`
		RequestDigest string                        `json:"requestDigest"`
		Observation   FederationContractObservation `json:"observation"`
	}{"stackkit.federation-contract-evidence/v1", request.RequestDigest, observation})
	if err != nil {
		return runtimeexecutor.ExecutionOutcome{}, fmt.Errorf("marshal federation %s evidence: %w", e.owner, err)
	}
	sum := sha256.Sum256(evidence)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	ref := "federation-" + string(e.owner) + "/" + target.InstanceRef
	return runtimeexecutor.ExecutionOutcome{
		Runtime: []runtimeexecutor.RuntimeOutcome{{
			RequirementID: target.RequirementID, InstanceRef: target.InstanceRef, Status: runtimeexecutor.RuntimeStatusApplied,
			ObservationRef: "runtime-observation://" + ref, ObservationDigest: digest,
		}},
		Health: []runtimeexecutor.HealthOutcome{{
			RequirementID: health.RequirementID, TargetRef: health.TargetRef, Status: runtimeexecutor.HealthStatusHealthy,
			ObservationRef: "health-observation://" + ref, ObservationDigest: digest,
		}},
	}, nil
}

// VerifyAppliedFederationContracts re-checks, from the applied request of this
// node, every federation contract owner that names this node. It reads no
// host state and contacts no peer.
func VerifyAppliedFederationContracts(applied runtimeexecutor.ExecutionRequest, binding LocalTargetBinding) ([]FederationContractObservation, error) {
	artifacts := make(map[string]runtimeexecutor.Artifact, len(applied.Artifacts))
	for _, artifact := range applied.Artifacts {
		artifacts[artifact.ID] = artifact
	}
	var observations []FederationContractObservation
	for _, target := range applied.RuntimeTargets {
		owner, ok := FederationContractOwnerForModule(target.ModuleRef)
		if !ok || !slices.Equal(target.NodeRefs, []string{binding.NodeRef}) {
			continue
		}
		spec := federationContractSpecs[owner]
		var health *runtimeexecutor.HealthTarget
		for index := range applied.HealthTargets {
			candidate := applied.HealthTargets[index]
			if candidate.SourceRef == spec.healthSourceRef && candidate.TargetRef == spec.moduleRef &&
				slices.Equal(candidate.NodeRefs, target.NodeRefs) && slices.Equal(candidate.SiteRefs, target.SiteRefs) {
				if health != nil {
					return nil, fmt.Errorf("federation %s has more than one applied health target on %s", owner, binding.NodeRef)
				}
				health = &candidate
			}
		}
		if health == nil || len(target.ArtifactRefs) != 1 {
			return nil, fmt.Errorf("federation %s on %s has no exact applied health target and artifact", owner, binding.NodeRef)
		}
		artifact, ok := artifacts[target.ArtifactRefs[0]]
		if !ok {
			return nil, fmt.Errorf("federation %s on %s lost its applied artifact", owner, binding.NodeRef)
		}
		observation, err := checkFederationContract(owner, target, *health, artifact, binding, nil)
		if err != nil {
			return nil, err
		}
		observations = append(observations, observation)
	}
	slices.SortFunc(observations, func(a, b FederationContractObservation) int { return strings.Compare(string(a.Owner), string(b.Owner)) })
	return observations, nil
}

// checkFederationContract is the single rule Apply and Verify share. A nil
// authority (Verify) accepts the hashes the sealed applied request carries.
func checkFederationContract(
	owner FederationContractOwner,
	target runtimeexecutor.RuntimeTarget,
	health runtimeexecutor.HealthTarget,
	artifact runtimeexecutor.Artifact,
	binding LocalTargetBinding,
	authority *FederationContractAuthority,
) (FederationContractObservation, error) {
	spec := federationContractSpecs[owner]
	instance := spec.unitRef + "-node-" + binding.NodeRef
	unitContract := spec.unitContract()
	if authority != nil && (target.ProviderContractHash != authority.ProviderContractHash || target.ModuleContractHash != authority.ModuleContractHash ||
		health.ContractHash != authority.HealthContractHash) {
		return FederationContractObservation{}, fmt.Errorf("federation %s target does not bind the exact constructed contract", owner)
	}
	if target.OwnerKind != "module" || target.OwnerRef != spec.moduleRef || target.OwnerVersion != "" ||
		target.ProviderRef != spec.providerRef || target.ModuleRef != spec.moduleRef || target.OwnerContractHash != target.ModuleContractHash ||
		target.UnitRef != spec.unitRef || target.UnitContractHash != unitContract || target.RuntimeKind != spec.runtimeKind ||
		target.RuntimeDelivery != "stackkit" || target.RuntimeEngine != "" || target.WorkloadRef != "" || target.ImageRef != "" ||
		len(target.DaemonBindings) != 0 || len(target.AccessCapabilities) != 0 || len(target.AccessBindingRefs) != 0 ||
		len(target.BackupTargetCapabilities) != 0 || len(target.BackupTargetBindingRefs) != 0 ||
		!slices.Equal(target.SiteRefs, []string{binding.SiteRef}) || !slices.Equal(target.NodeRefs, []string{binding.NodeRef}) ||
		target.ExecutionChannelRef != binding.ExecutionChannelRef || target.InstanceRef != instance ||
		len(target.ArtifactRefs) != 1 || target.ArtifactRefs[0] != spec.artifactPrefix+instance {
		return FederationContractObservation{}, fmt.Errorf("runtime target is not the exact node-local federation %s contract of %s/%s", owner, binding.SiteRef, binding.NodeRef)
	}
	if health.SourceRef != spec.healthSourceRef || health.Phase != "post-apply" || health.Kind != "contract" ||
		health.TargetKind != "module" || health.TargetRef != spec.moduleRef || health.RouteRef != "" || health.BackendPoolRef != "" ||
		health.Probe != nil || !slices.Equal(health.SiteRefs, target.SiteRefs) || !slices.Equal(health.NodeRefs, target.NodeRefs) ||
		strings.TrimSpace(health.RequirementID) == "" {
		return FederationContractObservation{}, fmt.Errorf("health target is not the exact federation %s postcondition", owner)
	}
	if artifact.ID != target.ArtifactRefs[0] || artifact.Kind != "native-config" || artifact.Format != "json" || artifact.Mode != "0640" ||
		artifact.OwnerKind != "render-instance" || artifact.OwnerRef != instance || artifact.OwnerContractHash != unitContract ||
		artifact.ProviderRef != spec.providerRef || artifact.ProviderContractHash != target.ProviderContractHash ||
		artifact.ModuleRef != spec.moduleRef || artifact.ModuleContractHash != target.ModuleContractHash ||
		artifact.UnitRef != spec.unitRef || artifact.UnitContractHash != unitContract || artifact.InstanceRef != instance ||
		artifact.OutputRef != spec.outputRef || !slices.Equal(artifact.SiteRefs, target.SiteRefs) || !slices.Equal(artifact.NodeRefs, target.NodeRefs) ||
		len(artifact.Content) == 0 || len(artifact.Content) > federationContractMaxArtifactSize {
		return FederationContractObservation{}, fmt.Errorf("artifact is not the exact CUE-owned federation %s instance", owner)
	}
	sum := sha256.Sum256(artifact.Content)
	if artifact.Digest != "sha256:"+hex.EncodeToString(sum[:]) {
		return FederationContractObservation{}, fmt.Errorf("federation %s artifact digest does not match its content", owner)
	}
	observation := FederationContractObservation{
		Owner: owner, SiteRef: binding.SiteRef, NodeRef: binding.NodeRef, ArtifactDigest: artifact.Digest,
	}
	switch owner {
	case FederationContractPolicy:
		policy, err := architecturev2renderer.ValidateModernFederationPolicyArtifact(artifact.Content)
		if err != nil {
			return FederationContractObservation{}, fmt.Errorf("validate the federation policy: %w", err)
		}
		switch {
		case slices.Contains(policy.HomeSiteRefs, binding.SiteRef):
			observation.SiteKind = "home"
		case slices.Contains(policy.CloudSiteRefs, binding.SiteRef):
			observation.SiteKind = "cloud"
		default:
			return FederationContractObservation{}, fmt.Errorf("the federation policy does not name Site %q", binding.SiteRef)
		}
		if !policy.DefaultDeny {
			return FederationContractObservation{}, errors.New("the federation policy is not default-deny")
		}
		observation.StackID, observation.DeclaredFlows = policy.StackID, len(policy.AllowedFlows)
		observation.Status = FederationContractStatusPolicyChecked
		observation.Message = "default deny between the sites with only the declared flows; the inter-site link of this server enforces it"
	case FederationContractBackup:
		policy, err := architecturev2renderer.ValidateFederationBackupExecutorArtifact(artifact.Content, binding.SiteRef, binding.NodeRef)
		if err != nil {
			return FederationContractObservation{}, fmt.Errorf("validate the cross-site backup boundary: %w", err)
		}
		observation.StackID, observation.SiteKind, observation.PrimaryData = policy.StackID, policy.SiteKind, policy.PrimaryData
		observation.Status = FederationContractStatusNoCrossSiteCopy
		observation.Message = "no data of this server is copied to the other site; copies across sites are not available yet"
	case FederationContractObservability:
		policy, err := architecturev2renderer.ValidateFederationObservabilityExecutorArtifact(artifact.Content, binding.SiteRef, binding.NodeRef)
		if err != nil {
			return FederationContractObservation{}, fmt.Errorf("validate the bridge observability boundary: %w", err)
		}
		observation.StackID, observation.SiteKind = policy.StackID, policy.SiteKind
		observation.DeclaredFlows, observation.Publications = policy.Flows, policy.Publications
		observation.Status = FederationContractStatusEvidenceOnly
		observation.Message = "the declared flows and publications are recorded as evidence; no monitoring is set up between the sites"
	}
	return observation, nil
}

var _ runtimeexecutor.Executor = (*FederationContractExecutor)(nil)
