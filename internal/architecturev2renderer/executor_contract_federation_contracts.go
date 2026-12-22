package architecturev2renderer

import (
	"encoding/json"
	"sort"
)

// generationOnlyExecutorDocument is the envelope of an executor contract
// bundle that declares no runtime operation: apply is not implemented and
// runtime enforcement is unverified. Its node-local owner checks the contract
// and claims nothing beyond it.
type generationOnlyExecutorDocument struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Module     struct {
		ID      string `json:"id"`
		Version string `json:"version"`
	} `json:"module"`
	Contract struct {
		Apply                   string `json:"apply"`
		Credentials             string `json:"credentials"`
		Generation              string `json:"generation"`
		ProviderLifecycle       string `json:"providerLifecycle"`
		RuntimeEnforcement      string `json:"runtimeEnforcement"`
		Scope                   string `json:"scope"`
		ServerProviderAuthority string `json:"serverProviderAuthority"`
	} `json:"contract"`
	PlanInputs json.RawMessage `json:"planInputs"`
}

// FederationBackupNodePolicy is the cross-Site backup boundary of one Modern
// node. A node holds no cross-Site copy in the first Beta: every replica is
// refused, so the policy lists only the data this node's Site is primary for.
type FederationBackupNodePolicy struct {
	StackID     string
	SiteRef     string
	NodeRef     string
	SiteKind    string
	PrimaryData []string
}

// FederationObservabilityNodePolicy is the evidence-only bridge observability
// boundary of one Modern node. It never configures a telemetry backend.
type FederationObservabilityNodePolicy struct {
	StackID      string
	SiteRef      string
	NodeRef      string
	SiteKind     string
	Publications int
	Flows        int
}

// FederationCrossSiteReplicaCode marks a data binding that asks for a copy on
// another Site. Cross-Site copies are outside the first Beta.
const FederationCrossSiteReplicaCode = "federation_backup_cross_site_replica"

// ValidateFederationBackupExecutorArtifact verifies one node-local cross-Site
// backup contract for the caller-bound Site/node and refuses every cross-Site
// replica.
func ValidateFederationBackupExecutorArtifact(raw []byte, siteRef, nodeRef string) (FederationBackupNodePolicy, error) {
	plan, siteKind, err := decodeGenerationOnlyFederationArtifact(raw, federationBackupModuleID, siteRef, nodeRef, "federationBackupArtifact")
	if err != nil {
		return FederationBackupNodePolicy{}, err
	}
	var projection federationBackupPolicyProjection
	if err := decodeStrict(plan.FederationBackupPolicy, &projection); err != nil {
		return FederationBackupNodePolicy{}, wrap(ErrInvalidPlan, "federationBackupArtifact.planInputs.federationBackupPolicy", "decode exact backup policy", err)
	}
	policy := FederationBackupNodePolicy{StackID: plan.StackID, SiteRef: siteRef, NodeRef: nodeRef, SiteKind: siteKind}
	for bindingRef, binding := range projection.DataAuthority.Bindings {
		if len(binding.ReplicaSiteRefs) != 0 {
			return FederationBackupNodePolicy{}, fail(ErrInvalidPlan, "federationBackupArtifact.planInputs.federationBackupPolicy.dataAuthority.bindings."+bindingRef,
				"%s: data %q asks for a copy on Site(s) %v; copies across Sites are not available yet", FederationCrossSiteReplicaCode, bindingRef, binding.ReplicaSiteRefs)
		}
		if binding.PrimarySiteRef == siteRef {
			policy.PrimaryData = append(policy.PrimaryData, bindingRef)
		}
	}
	sort.Strings(policy.PrimaryData)
	return policy, nil
}

// ValidateFederationObservabilityExecutorArtifact verifies one node-local
// evidence-only observability contract for the caller-bound Site/node.
func ValidateFederationObservabilityExecutorArtifact(raw []byte, siteRef, nodeRef string) (FederationObservabilityNodePolicy, error) {
	plan, siteKind, err := decodeGenerationOnlyFederationArtifact(raw, federationObservabilityModuleID, siteRef, nodeRef, "federationObservabilityArtifact")
	if err != nil {
		return FederationObservabilityNodePolicy{}, err
	}
	var projection federationObservabilityProjection
	if err := decodeStrict(plan.FederationObservability, &projection); err != nil {
		return FederationObservabilityNodePolicy{}, wrap(ErrInvalidPlan, "federationObservabilityArtifact.planInputs.federationObservability", "decode exact observability projection", err)
	}
	if !projection.EvidenceOnly {
		return FederationObservabilityNodePolicy{}, fail(ErrInvalidPlan, "federationObservabilityArtifact.planInputs.federationObservability.evidenceOnly", "observability must stay evidence-only")
	}
	return FederationObservabilityNodePolicy{
		StackID: plan.StackID, SiteRef: siteRef, NodeRef: nodeRef, SiteKind: siteKind,
		Publications: len(projection.Publications), Flows: len(projection.Flows),
	}, nil
}

// decodeGenerationOnlyFederationArtifact checks the immutable envelope, re-runs
// the complete typed Federation validation and requires the caller-bound
// Site/node to be exactly one of the artifact's module targets.
func decodeGenerationOnlyFederationArtifact(raw []byte, moduleID, siteRef, nodeRef, path string) (federationRuntimeExecutorPlan, string, error) {
	var spec *executorContractBundleSpec
	for index := range executorContractBundleSpecs {
		if executorContractBundleSpecs[index].moduleID == moduleID {
			spec = &executorContractBundleSpecs[index]
		}
	}
	if spec == nil || spec.contractJSON != "" {
		return federationRuntimeExecutorPlan{}, "", fail(ErrRendererFailure, path, "module %q has no generation-only executor contract", moduleID)
	}
	var document generationOnlyExecutorDocument
	if err := decodeStrict(raw, &document); err != nil {
		return federationRuntimeExecutorPlan{}, "", wrap(ErrInvalidPlan, path, "decode exact executor contract artifact", err)
	}
	contract := document.Contract
	if document.APIVersion != "stackkit.executor-contract-bundle/v1" || document.Kind != "ExecutorContractBundle" ||
		document.Module.ID != spec.moduleID || document.Module.Version != spec.moduleVersion ||
		contract.Apply != "not-implemented" || contract.Credentials != "not-included" || contract.Generation != "supported" ||
		contract.ProviderLifecycle != "not-owned" || contract.RuntimeEnforcement != "unverified" ||
		contract.Scope != "generation-only" || contract.ServerProviderAuthority != "not-owned" {
		return federationRuntimeExecutorPlan{}, "", fail(ErrInvalidPlan, path+".contract", "artifact widens or contradicts the generation-only contract")
	}
	decoded, err := decodeFederationRuntimeExecutorPlan(document.PlanInputs, path+".planInputs", *spec)
	if err != nil {
		return federationRuntimeExecutorPlan{}, "", err
	}
	plan := decoded.(federationRuntimeExecutorPlan)
	matches := 0
	for _, target := range plan.ModuleTargets {
		if target.ID == nodeRef && target.SiteRef == siteRef {
			matches++
		}
	}
	if matches != 1 {
		return federationRuntimeExecutorPlan{}, "", fail(ErrInvalidPlan, path+".planInputs.moduleTargets", "artifact must name the caller-bound Site/node exactly once")
	}
	siteKind := ""
	for _, site := range plan.Sites {
		if site.ID == siteRef {
			if siteKind != "" {
				return federationRuntimeExecutorPlan{}, "", fail(ErrDuplicate, path+".planInputs.sites", "caller-bound Site is duplicated")
			}
			siteKind = site.Kind
		}
	}
	if siteKind != "home" && siteKind != "cloud" {
		return federationRuntimeExecutorPlan{}, "", fail(ErrInvalidPlan, path+".planInputs.sites", "caller-bound Site %q is absent or unsupported", siteRef)
	}
	return plan, siteKind, nil
}
