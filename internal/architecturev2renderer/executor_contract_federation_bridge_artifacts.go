package architecturev2renderer

import (
	"encoding/json"
	"fmt"
)

type bridgePublicationExecutorDocument struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Module     struct {
		ID      string `json:"id"`
		Version string `json:"version"`
	} `json:"module"`
	Contract struct {
		Apply                   string   `json:"apply"`
		CertificateIssuance     string   `json:"certificateIssuance"`
		Credentials             string   `json:"credentials"`
		DNSMutation             string   `json:"dnsMutation"`
		Generation              string   `json:"generation"`
		Operations              []string `json:"operations"`
		ProviderLifecycle       string   `json:"providerLifecycle"`
		PublicationAuthority    string   `json:"publicationAuthority"`
		RuntimeEnforcement      string   `json:"runtimeEnforcement"`
		Scope                   string   `json:"scope"`
		ServerProviderAuthority string   `json:"serverProviderAuthority"`
		TransportImplementation string   `json:"transportImplementation"`
	} `json:"contract"`
	PlanInputs json.RawMessage `json:"planInputs"`
}

// BridgePublicationPolicy is the exact material-free policy for one Cloud
// edge node. DNS, certificates, credentials and transport remain external.
type BridgePublicationPolicy struct {
	StackID      string
	SiteRef      string
	NodeRef      string
	Publications []BridgePublicationRule
}

type BridgePublicationRule struct {
	ServiceRef             string
	SourceSiteRef          string
	EdgeSiteRef            string
	Host                   string
	Protocol               string
	Port                   int
	Path                   string
	TLSMinVersion          string
	AuthPolicyRef          string
	OriginIdentityRef      string
	RateLimitRequests      int
	RateLimitWindowSeconds int
	ModuleRef              string
	UnitRef                string
	OriginNodeRefs         []string
	OriginInstanceRefs     []string
	OriginTargets          []BridgePublicationOriginTarget
	UpstreamProtocol       string
	TargetPort             int
	HealthGateRef          string
	HealthProbe            *BridgePublicationHealthProbe
	DataBindingRef         string
	Authentication         string
	Privilege              string
	EnrolledDeviceRequired bool
	OwnerStepUpRequired    bool
	AllowedMethods         []string
}

type BridgePublicationOriginTarget struct {
	NodeRef     string
	InstanceRef string
}

type BridgePublicationHealthProbe struct {
	Kind             string
	Protocol         string
	Port             int
	TimeoutSeconds   int
	Method           string
	FollowRedirects  bool
	Path             string
	ExpectedStatuses []int
}

// ValidateBridgePublicationExecutorArtifact verifies the executable contract
// and returns only the caller-bound Cloud edge projection.
func ValidateBridgePublicationExecutorArtifact(raw []byte, siteRef, nodeRef string) (BridgePublicationPolicy, error) {
	var document bridgePublicationExecutorDocument
	if err := decodeStrict(raw, &document); err != nil {
		return BridgePublicationPolicy{}, wrap(ErrInvalidPlan, "bridgePublicationArtifact", "decode exact publication artifact", err)
	}
	spec := executorContractBundleSpecFor(bridgePublicationModuleID)
	if document.APIVersion != "stackkit.executor-contract-bundle/v1" || document.Kind != "ExecutorContractBundle" ||
		document.Module.ID != spec.moduleID || document.Module.Version != spec.moduleVersion ||
		document.Contract.Apply != "typed-local-operations" || document.Contract.CertificateIssuance != "not-owned" ||
		document.Contract.Credentials != "not-included" || document.Contract.DNSMutation != "not-owned" ||
		document.Contract.Generation != "supported" ||
		!exactStringList(document.Contract.Operations, []string{"apply-service-publication", "remove-service-publication", "verify-service-publication"}) ||
		document.Contract.ProviderLifecycle != "not-owned" || document.Contract.PublicationAuthority != "compiler-owned-exact" ||
		document.Contract.RuntimeEnforcement != "adapter-verified" || document.Contract.Scope != "cloud-edge-node" ||
		document.Contract.ServerProviderAuthority != "not-owned" || document.Contract.TransportImplementation != "external-owner" {
		return BridgePublicationPolicy{}, fail(ErrInvalidPlan, "bridgePublicationArtifact.contract", "artifact widens or contradicts the typed publication authority")
	}
	decoded, err := decodeBridgePublicationExecutorPlan(document.PlanInputs, "bridgePublicationArtifact.planInputs", spec)
	if err != nil {
		return BridgePublicationPolicy{}, err
	}
	plan := decoded.(bridgePublicationExecutorPlan)
	if len(plan.ModuleTargets) != 1 || plan.ModuleTargets[0].ID != nodeRef || plan.ModuleTargets[0].SiteRef != siteRef {
		return BridgePublicationPolicy{}, fail(ErrInvalidPlan, "bridgePublicationArtifact.planInputs.moduleTargets", "artifact must contain exactly the caller-bound Cloud Site/node")
	}
	rules := make([]BridgePublicationRule, len(plan.BridgePublications))
	for index, publication := range plan.BridgePublications {
		if publication.EdgeSiteRef != siteRef {
			return BridgePublicationPolicy{}, fail(ErrInvalidPlan, fmt.Sprintf("bridgePublicationArtifact.planInputs.bridgePublications[%d].edgeSiteRef", index), "publication is outside caller-bound Cloud Site")
		}
		rules[index] = BridgePublicationRule{
			ServiceRef: publication.ServiceRef, SourceSiteRef: publication.SourceSiteRef, EdgeSiteRef: publication.EdgeSiteRef,
			Host: publication.Host, Protocol: publication.Protocol, Port: publication.Port, Path: publication.Path,
			TLSMinVersion: publication.TLS.MinVersion, AuthPolicyRef: publication.Auth.PolicyRef,
			OriginIdentityRef: publication.Origin.IdentityRef, RateLimitRequests: publication.RateLimit.Requests,
			RateLimitWindowSeconds: publication.RateLimit.WindowSeconds, ModuleRef: publication.ModuleRef,
			UnitRef: publication.UnitRef, OriginNodeRefs: append([]string(nil), publication.OriginNodeRefs...),
			OriginInstanceRefs: append([]string(nil), publication.OriginInstanceRefs...),
			OriginTargets: func() []BridgePublicationOriginTarget {
				targets := make([]BridgePublicationOriginTarget, len(publication.OriginTargets))
				for targetIndex, target := range publication.OriginTargets {
					targets[targetIndex] = BridgePublicationOriginTarget{NodeRef: target.NodeRef, InstanceRef: target.InstanceRef}
				}
				return targets
			}(),
			UpstreamProtocol: publication.UpstreamProtocol,
			TargetPort:       publication.TargetPort, HealthGateRef: publication.HealthGateRef, DataBindingRef: publication.DataBindingRef,
			HealthProbe: func() *BridgePublicationHealthProbe {
				if publication.HealthProbe == nil {
					return nil
				}
				return &BridgePublicationHealthProbe{
					Kind: publication.HealthProbe.Kind, Protocol: publication.HealthProbe.Protocol,
					Port: publication.HealthProbe.Port, TimeoutSeconds: publication.HealthProbe.TimeoutSeconds,
					Method: publication.HealthProbe.Method, FollowRedirects: publication.HealthProbe.FollowRedirects != nil && *publication.HealthProbe.FollowRedirects,
					Path: publication.HealthProbe.Path, ExpectedStatuses: append([]int(nil), publication.HealthProbe.ExpectedStatuses...),
				}
			}(),
			Authentication: publication.Access.Authentication, Privilege: publication.Access.Privilege,
			EnrolledDeviceRequired: publication.Access.EnrolledDeviceRequired,
			OwnerStepUpRequired:    publication.Access.OwnerStepUpRequired,
			AllowedMethods:         append([]string(nil), publication.Access.AllowedMethods...),
		}
	}
	return BridgePublicationPolicy{StackID: plan.StackID, SiteRef: siteRef, NodeRef: nodeRef, Publications: rules}, nil
}

type bridgeOriginMTLSExecutorDocument struct {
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
		Operations              []string `json:"operations"`
		ProviderLifecycle       string   `json:"providerLifecycle"`
		ReverseTrust            string   `json:"reverseTrust"`
		RuntimeEnforcement      string   `json:"runtimeEnforcement"`
		Scope                   string   `json:"scope"`
		ServerProviderAuthority string   `json:"serverProviderAuthority"`
		TransportImplementation string   `json:"transportImplementation"`
	} `json:"contract"`
	PlanInputs json.RawMessage `json:"planInputs"`
}

// BridgeOriginMTLSPolicy is the exact material-free policy for one Home origin
// node. Credential and transport implementations remain outside StackKits.
type BridgeOriginMTLSPolicy struct {
	StackID      string
	SiteRef      string
	NodeRef      string
	Publications []BridgeOriginMTLSPublicationPolicy
}

type BridgeOriginMTLSPublicationPolicy struct {
	ServiceRef                    string
	IdentityRef                   string
	EdgeSiteRef                   string
	ModuleRef                     string
	UnitRef                       string
	OriginInstanceRef             string
	UpstreamProtocol              string
	TargetPort                    int
	ServerName                    string
	MinimumTLSVersion             string
	CredentialIssuerRef           string
	Issuer                        string
	Audience                      string
	VerificationKeySetRef         string
	CredentialTTLSeconds          int
	RevocationMaxStalenessSeconds int
	EdgeVerifierRef               string
	VerifierDistributionRef       string
	VerifierMaxStalenessSeconds   int
}

// ValidateBridgeOriginMTLSExecutorArtifact verifies the exact executable
// contract and selects only the caller-bound Home node projection.
func ValidateBridgeOriginMTLSExecutorArtifact(raw []byte, siteRef, nodeRef string) (BridgeOriginMTLSPolicy, error) {
	var document bridgeOriginMTLSExecutorDocument
	if err := decodeStrict(raw, &document); err != nil {
		return BridgeOriginMTLSPolicy{}, wrap(ErrInvalidPlan, "bridgeOriginMTLSArtifact", "decode exact origin mTLS artifact", err)
	}
	spec := executorContractBundleSpecFor(bridgeOriginMTLSModuleID)
	if document.APIVersion != "stackkit.executor-contract-bundle/v1" || document.Kind != "ExecutorContractBundle" ||
		document.Module.ID != spec.moduleID || document.Module.Version != spec.moduleVersion ||
		document.Contract.Apply != "typed-local-operations" || document.Contract.Credentials != "external-owner" ||
		document.Contract.Generation != "supported" ||
		!exactStringList(document.Contract.Operations, []string{"bind-origin-mtls-proxy", "remove-origin-mtls-proxy", "verify-origin-mtls"}) ||
		document.Contract.ProviderLifecycle != "not-owned" || document.Contract.ReverseTrust != "forbidden" ||
		document.Contract.RuntimeEnforcement != "adapter-verified" || document.Contract.Scope != "home-origin-node" ||
		document.Contract.ServerProviderAuthority != "not-owned" || document.Contract.TransportImplementation != "external-owner" {
		return BridgeOriginMTLSPolicy{}, fail(ErrInvalidPlan, "bridgeOriginMTLSArtifact.contract", "artifact widens or contradicts the typed origin mTLS authority")
	}
	decoded, err := decodeBridgeOriginMTLSExecutorPlan(document.PlanInputs, "bridgeOriginMTLSArtifact.planInputs", spec)
	if err != nil {
		return BridgeOriginMTLSPolicy{}, err
	}
	plan := decoded.(bridgeOriginMTLSExecutorPlan)
	matchingTargets := 0
	for _, target := range plan.ModuleTargets {
		if target.ID == nodeRef && target.SiteRef == siteRef {
			matchingTargets++
		}
	}
	if matchingTargets != 1 {
		return BridgeOriginMTLSPolicy{}, fail(ErrInvalidPlan, "bridgeOriginMTLSArtifact.planInputs.moduleTargets", "artifact topology must contain the caller-bound Home Site/node exactly once")
	}
	publications := make([]BridgeOriginMTLSPublicationPolicy, len(plan.BridgeOriginMTLS.Publications))
	for index, publication := range plan.BridgeOriginMTLS.Publications {
		if publication.SourceSiteRef != siteRef || len(publication.OriginNodeRefs) != 1 ||
			publication.OriginNodeRefs[0] != nodeRef || len(publication.OriginInstanceRefs) != 1 ||
			len(publication.OriginTargets) != 1 || publication.OriginTargets[0].NodeRef != nodeRef ||
			publication.OriginTargets[0].InstanceRef != publication.OriginInstanceRefs[0] {
			return BridgeOriginMTLSPolicy{}, fail(ErrInvalidPlan, fmt.Sprintf("bridgeOriginMTLSArtifact.planInputs.bridgeOriginMTLS.publications[%d]", index), "publication is not exact for the caller-bound Home node")
		}
		publications[index] = BridgeOriginMTLSPublicationPolicy{
			ServiceRef: publication.ServiceRef, IdentityRef: publication.IdentityRef,
			EdgeSiteRef: publication.EdgeSiteRef, ModuleRef: publication.ModuleRef, UnitRef: publication.UnitRef,
			OriginInstanceRef: publication.OriginInstanceRefs[0], UpstreamProtocol: publication.UpstreamProtocol,
			TargetPort: publication.TargetPort, ServerName: publication.Transport.ServerName,
			MinimumTLSVersion:   publication.Transport.MinimumTLSVersion,
			CredentialIssuerRef: publication.WorkloadIdentity.CredentialIssuerRef,
			Issuer:              publication.WorkloadIdentity.Issuer, Audience: publication.WorkloadIdentity.Audience,
			VerificationKeySetRef:         publication.WorkloadIdentity.VerificationKeySetRef,
			CredentialTTLSeconds:          publication.WorkloadIdentity.CredentialTTLSeconds,
			RevocationMaxStalenessSeconds: publication.WorkloadIdentity.RevocationMaxStalenessSeconds,
			EdgeVerifierRef:               publication.EdgeVerifier.VerifierRef,
			VerifierDistributionRef:       publication.EdgeVerifier.DistributionRef,
			VerifierMaxStalenessSeconds:   publication.EdgeVerifier.MaxStalenessSeconds,
		}
	}
	return BridgeOriginMTLSPolicy{StackID: plan.StackID, SiteRef: siteRef, NodeRef: nodeRef, Publications: publications}, nil
}
