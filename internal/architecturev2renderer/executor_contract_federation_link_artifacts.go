package architecturev2renderer

import (
	"encoding/json"
	"time"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

type federationLinkExecutorDocument struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Module     struct {
		ID      string `json:"id"`
		Version string `json:"version"`
	} `json:"module"`
	Contract struct {
		Apply                   string   `json:"apply"`
		Credentials             string   `json:"credentials"`
		EndpointDiscovery       string   `json:"endpointDiscovery"`
		FabricLifecycle         string   `json:"fabricLifecycle"`
		Generation              string   `json:"generation"`
		Operations              []string `json:"operations"`
		ProviderLifecycle       string   `json:"providerLifecycle"`
		RouteAuthority          string   `json:"routeAuthority"`
		RuntimeEnforcement      string   `json:"runtimeEnforcement"`
		Scope                   string   `json:"scope"`
		ServerProviderAuthority string   `json:"serverProviderAuthority"`
		TransportImplementation string   `json:"transportImplementation"`
	} `json:"contract"`
	PlanInputs json.RawMessage `json:"planInputs"`
}

// FederationLinkPolicy is the material-free, caller-bound projection for one
// authenticated Home or Cloud node. The opaque binding proves external fabric
// custody without exposing endpoints, credentials, keys, provider resources,
// transport implementation, or general LAN routes.
type FederationLinkPolicy struct {
	StackID       string
	SiteRef       string
	NodeRef       string
	SiteKind      string
	HomeSiteRefs  []string
	CloudSiteRefs []string
	Overlay       FederationLinkOverlayPolicy
	Partition     FederationLinkPartitionPolicy
	Binding       FederationLinkBindingPolicy
}

type FederationLinkOverlayPolicy struct {
	ContractRef             string
	Implementation          string
	Initiation              string
	OutboundEstablished     bool
	TrafficMode             string
	AdvertisePrivateSubnets bool
	AdvertiseDefaultRoute   bool
	AllowBroadRoutes        bool
	PeerSiteRefs            []string
}

type FederationLinkPartitionPolicy struct {
	OnCloudLoss                     string
	OnLinkLoss                      string
	CloudEdge                       string
	LocalIdentityAuthorityAvailable bool
	MaxStaleVerificationSeconds     int
	DenyNewCrossSiteSessions        bool
}

type FederationLinkBindingPolicy struct {
	BindingRef            string
	FabricRef             string
	CustodyAttestationRef string
	RequirementsHash      string
	BindingHash           string
	BridgeContractHash    string
	// LinkContractHash covers the binding without its StackSpec
	// (resolvedplan.ComputeFederationLinkContractHash).
	LinkContractHash string
	// IssuedAt is the binding's provenance; the binding has no validity
	// window, the link lease bounds the link.
	IssuedAt string
}

// ValidateFederationLinkExecutorArtifact verifies the executable contract,
// exact compiler/custody hashes and the caller-bound Site/node at one trusted
// UTC instant immediately before runtime mutation.
func ValidateFederationLinkExecutorArtifact(raw []byte, siteRef, nodeRef string, evaluatedAt time.Time) (FederationLinkPolicy, error) {
	var document federationLinkExecutorDocument
	if err := decodeStrict(raw, &document); err != nil {
		return FederationLinkPolicy{}, wrap(ErrInvalidPlan, "federationLinkArtifact", "decode exact federation-link artifact", err)
	}
	spec := executorContractBundleSpecFor(federationLinkModuleID)
	if document.APIVersion != "stackkit.executor-contract-bundle/v1" || document.Kind != "ExecutorContractBundle" ||
		document.Module.ID != spec.moduleID || document.Module.Version != spec.moduleVersion ||
		document.Contract.Apply != "typed-local-operations" || document.Contract.Credentials != "external-owner" ||
		document.Contract.EndpointDiscovery != "external-owner" || document.Contract.FabricLifecycle != "not-owned" ||
		document.Contract.Generation != "supported" ||
		!exactStringList(document.Contract.Operations, []string{"establish-inter-site-link", "remove-inter-site-link", "verify-inter-site-link"}) ||
		document.Contract.ProviderLifecycle != "not-owned" || document.Contract.RouteAuthority != "compiler-owned-declared-flows-only" ||
		document.Contract.RuntimeEnforcement != "adapter-verified" || document.Contract.Scope != "federated-site-node" ||
		document.Contract.ServerProviderAuthority != "not-owned" || document.Contract.TransportImplementation != "external-owner" {
		return FederationLinkPolicy{}, fail(ErrInvalidPlan, "federationLinkArtifact.contract", "artifact widens or contradicts the typed federation-link authority")
	}
	decoded, err := decodeFederationRuntimeExecutorPlan(document.PlanInputs, "federationLinkArtifact.planInputs", spec)
	if err != nil {
		return FederationLinkPolicy{}, err
	}
	plan := decoded.(federationRuntimeExecutorPlan)
	if len(plan.ModuleTargets) != 1 || plan.ModuleTargets[0].ID != nodeRef || plan.ModuleTargets[0].SiteRef != siteRef {
		return FederationLinkPolicy{}, fail(ErrInvalidPlan, "federationLinkArtifact.planInputs.moduleTargets", "artifact must contain exactly the caller-bound federation Site/node")
	}
	siteKind := ""
	for _, site := range plan.Sites {
		if site.ID == siteRef {
			if siteKind != "" {
				return FederationLinkPolicy{}, fail(ErrDuplicate, "federationLinkArtifact.planInputs.sites", "caller-bound federation Site is duplicated")
			}
			siteKind = site.Kind
		}
	}
	if siteKind != "home" && siteKind != "cloud" {
		return FederationLinkPolicy{}, fail(ErrInvalidPlan, "federationLinkArtifact.planInputs.sites", "caller-bound federation Site is absent or unsupported")
	}
	var projection federationLinkPolicyProjection
	if err := decodeStrict(plan.FederationLinkPolicy, &projection); err != nil {
		return FederationLinkPolicy{}, wrap(ErrInvalidPlan, "federationLinkArtifact.planInputs.federationLinkPolicy", "decode exact link policy", err)
	}
	var requirements map[string]map[string]any
	if err := json.Unmarshal(plan.FederationLinkRequirements, &requirements); err != nil {
		return FederationLinkPolicy{}, wrap(ErrInvalidPlan, "federationLinkArtifact.planInputs.federationLinkRequirements", "decode exact requirement", err)
	}
	requirement := requirements[federationLinkCapability]
	var bindings map[string]map[string]any
	if err := json.Unmarshal(plan.ExternalFederationLinkBindings, &bindings); err != nil {
		return FederationLinkPolicy{}, wrap(ErrInvalidPlan, "federationLinkArtifact.planInputs.externalFederationLinkBindings", "decode exact binding", err)
	}
	binding, present := bindings[federationLinkCapability]
	if !present {
		return FederationLinkPolicy{}, fail(ErrInvalidPlan, "federationLinkArtifact.planInputs.externalFederationLinkBindings", "runtime requires one exact external federation-link binding")
	}
	issuedAt, _ := binding["issuedAt"].(string)
	if _, err := time.Parse(time.RFC3339Nano, issuedAt); err != nil || evaluatedAt.IsZero() {
		return FederationLinkPolicy{}, fail(ErrInvalidPlan, "federationLinkArtifact.planInputs.externalFederationLinkBindings.inter-site-link.issuedAt", "binding issue time or evaluation time is unreadable")
	}
	linkContractHash, err := resolvedplan.ComputeFederationLinkContractHash(resolvedplan.ExternalFederationLinkBinding(binding))
	if err != nil {
		return FederationLinkPolicy{}, wrap(ErrInvalidPlan, "federationLinkArtifact.planInputs.externalFederationLinkBindings", "hash the exact link contract", err)
	}
	get := func(body map[string]any, field string) string {
		value, _ := body[field].(string)
		return value
	}
	stringSlice := func(value any) []string {
		rawValues, _ := value.([]any)
		values := make([]string, len(rawValues))
		for index, rawValue := range rawValues {
			values[index], _ = rawValue.(string)
		}
		return values
	}
	return FederationLinkPolicy{
		StackID: plan.StackID, SiteRef: siteRef, NodeRef: nodeRef, SiteKind: siteKind,
		HomeSiteRefs:  append([]string(nil), stringSlice(requirement["homeSiteRefs"])...),
		CloudSiteRefs: append([]string(nil), stringSlice(requirement["cloudSiteRefs"])...),
		Overlay: FederationLinkOverlayPolicy{
			ContractRef: projection.Overlay.ContractRef, Implementation: projection.Overlay.Implementation,
			Initiation: projection.Overlay.Initiation, OutboundEstablished: projection.Overlay.OutboundEstablished,
			TrafficMode: projection.Overlay.TrafficMode, AdvertisePrivateSubnets: projection.Overlay.AdvertisePrivateSubnets,
			AdvertiseDefaultRoute: projection.Overlay.AdvertiseDefaultRoute, AllowBroadRoutes: projection.Overlay.AllowBroadRoutes,
			PeerSiteRefs: append([]string(nil), projection.Overlay.PeerSiteRefs...),
		},
		Partition: FederationLinkPartitionPolicy{
			OnCloudLoss: projection.Partition.OnCloudLoss, OnLinkLoss: projection.Partition.OnLinkLoss,
			CloudEdge: projection.Partition.CloudEdge, LocalIdentityAuthorityAvailable: projection.Partition.LocalIdentityAuthorityAvailable,
			MaxStaleVerificationSeconds: projection.Partition.MaxStaleVerificationSeconds,
			DenyNewCrossSiteSessions:    projection.Partition.DenyNewCrossSiteSessions,
		},
		Binding: FederationLinkBindingPolicy{
			BindingRef: get(binding, "bindingRef"), FabricRef: get(binding, "fabricRef"),
			CustodyAttestationRef: get(binding, "custodyAttestationRef"), RequirementsHash: get(binding, "requirementsHash"),
			BindingHash: get(binding, "bindingHash"), BridgeContractHash: get(binding, "bridgeContractHash"),
			LinkContractHash: linkContractHash, IssuedAt: issuedAt,
		},
	}, nil
}

type federationControlAgentExecutorDocument struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Module     struct {
		ID      string `json:"id"`
		Version string `json:"version"`
	} `json:"module"`
	Contract struct {
		Apply                   string   `json:"apply"`
		Credentials             string   `json:"credentials"`
		Generation              string   `json:"generation"`
		InboundAuthority        string   `json:"inboundAuthority"`
		Operations              []string `json:"operations"`
		ProviderLifecycle       string   `json:"providerLifecycle"`
		RuntimeEnforcement      string   `json:"runtimeEnforcement"`
		Scope                   string   `json:"scope"`
		ServerProviderAuthority string   `json:"serverProviderAuthority"`
		TransportImplementation string   `json:"transportImplementation"`
	} `json:"contract"`
	PlanInputs json.RawMessage `json:"planInputs"`
}

// FederationControlAgentPolicy contains the exact, material-free policy for
// one Modern Site/node. Transport endpoints, credentials, tunnel mechanics
// and custody are intentionally absent.
type FederationControlAgentPolicy struct {
	StackID      string
	SiteRef      string
	NodeRef      string
	SiteKind     string
	ContractHash string
	Actions      []FederationControlAgentAction
	Partition    FederationControlAgentPartition
}

// ValidateFederationControlAgentExecutorArtifact verifies a complete
// node-local control-agent artifact. It does not discover a peer or transport:
// the caller is bound to exactly one compiler-selected Site/node.
func ValidateFederationControlAgentExecutorArtifact(raw []byte, siteRef, nodeRef string) (FederationControlAgentPolicy, error) {
	var document federationControlAgentExecutorDocument
	if err := decodeStrict(raw, &document); err != nil {
		return FederationControlAgentPolicy{}, wrap(ErrInvalidPlan, "federationControlAgentArtifact", "decode exact control-agent artifact", err)
	}
	spec := executorContractBundleSpecFor(federationControlAgentModuleID)
	if document.APIVersion != "stackkit.executor-contract-bundle/v1" || document.Kind != "ExecutorContractBundle" ||
		document.Module.ID != spec.moduleID || document.Module.Version != spec.moduleVersion ||
		document.Contract.Apply != "typed-local-operations" || document.Contract.Credentials != "external-owner" ||
		document.Contract.Generation != "supported" || document.Contract.InboundAuthority != "forbidden" ||
		!exactStringList(document.Contract.Operations, []string{"bind-outbound-control-agent", "remove-outbound-control-agent", "verify-outbound-control-agent"}) ||
		document.Contract.ProviderLifecycle != "not-owned" || document.Contract.RuntimeEnforcement != "adapter-verified" ||
		document.Contract.Scope != "federated-site-node" || document.Contract.ServerProviderAuthority != "not-owned" ||
		document.Contract.TransportImplementation != "external-owner" {
		return FederationControlAgentPolicy{}, fail(ErrInvalidPlan, "federationControlAgentArtifact.contract", "artifact widens or contradicts the typed outbound control-agent authority")
	}
	decoded, err := decodeFederationRuntimeExecutorPlan(document.PlanInputs, "federationControlAgentArtifact.planInputs", spec)
	if err != nil {
		return FederationControlAgentPolicy{}, err
	}
	plan := decoded.(federationRuntimeExecutorPlan)
	if len(plan.ModuleTargets) != 1 || plan.ModuleTargets[0].ID != nodeRef || plan.ModuleTargets[0].SiteRef != siteRef {
		return FederationControlAgentPolicy{}, fail(ErrInvalidPlan, "federationControlAgentArtifact.planInputs.moduleTargets", "artifact must contain exactly the caller-bound federation Site/node")
	}
	siteKind := ""
	for _, site := range plan.Sites {
		if site.ID == siteRef {
			if siteKind != "" {
				return FederationControlAgentPolicy{}, fail(ErrDuplicate, "federationControlAgentArtifact.planInputs.sites", "caller-bound federation Site is duplicated")
			}
			siteKind = site.Kind
		}
	}
	if siteKind != "home" && siteKind != "cloud" {
		return FederationControlAgentPolicy{}, fail(ErrInvalidPlan, "federationControlAgentArtifact.planInputs.sites", "caller-bound federation Site is absent or unsupported")
	}
	var projection federationControlActionsProjection
	if err := decodeStrict(plan.FederationControlActions, &projection); err != nil {
		return FederationControlAgentPolicy{}, wrap(ErrInvalidPlan, "federationControlAgentArtifact.planInputs.federationControlActions", "decode exact control-action projection", err)
	}
	if err := validateFederationControlActions(projection, "federationControlAgentArtifact.planInputs.federationControlActions"); err != nil {
		return FederationControlAgentPolicy{}, err
	}
	return FederationControlAgentPolicy{
		StackID: plan.StackID, SiteRef: siteRef, NodeRef: nodeRef, SiteKind: siteKind,
		ContractHash: projection.ContractHash,
		Actions:      append([]FederationControlAgentAction(nil), projection.Actions...),
		Partition:    FederationControlAgentPartition(projection.Partition),
	}, nil
}
