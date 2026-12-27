package architecturev2renderer

import (
	"fmt"
	"sort"
	"strings"
)

type bridgeOriginMTLSExecutorPlan struct {
	StackID            string                     `json:"stackId"`
	Kit                executorBundleKit          `json:"kit"`
	Sites              []executorBundleSite       `json:"sites"`
	ModuleTargets      []executorBundleTarget     `json:"moduleTargets"`
	ModuleCapabilities []executorBundleCapability `json:"moduleCapabilities"`
	ControlPlane       executorBundleControlPlane `json:"controlPlane"`
	BridgeOriginMTLS   bridgeOriginMTLSProjection `json:"bridgeOriginMTLS"`
}

type bridgeOriginMTLSProjection struct {
	Publications []bridgeOriginMTLSPublication `json:"publications"`
}

type bridgeOriginMTLSPublication struct {
	ServiceRef         string                           `json:"serviceRef"`
	IdentityRef        string                           `json:"identityRef"`
	SourceSiteRef      string                           `json:"sourceSiteRef"`
	EdgeSiteRef        string                           `json:"edgeSiteRef"`
	ModuleRef          string                           `json:"moduleRef"`
	UnitRef            string                           `json:"unitRef"`
	OriginNodeRefs     []string                         `json:"originNodeRefs"`
	OriginInstanceRefs []string                         `json:"originInstanceRefs"`
	OriginTargets      []bridgeOriginMTLSTarget         `json:"originTargets"`
	UpstreamProtocol   string                           `json:"upstreamProtocol"`
	TargetPort         int                              `json:"targetPort"`
	Transport          bridgeOriginMTLSTransport        `json:"transport"`
	WorkloadIdentity   bridgeOriginMTLSWorkloadIdentity `json:"workloadIdentity"`
	EdgeVerifier       bridgeOriginMTLSEdgeVerifier     `json:"edgeVerifier"`
}

type bridgeOriginMTLSTarget struct {
	NodeRef     string `json:"nodeRef"`
	InstanceRef string `json:"instanceRef"`
}

type bridgeOriginMTLSTransport struct {
	Mode              string `json:"mode"`
	MinimumTLSVersion string `json:"minimumTLSVersion"`
	ServerName        string `json:"serverName"`
	OutboundOnly      bool   `json:"outboundOnly"`
	GeneralLANAccess  bool   `json:"generalLANAccess"`
}

type bridgeOriginMTLSWorkloadIdentity struct {
	CredentialIssuerRef           string `json:"credentialIssuerRef"`
	Issuer                        string `json:"issuer"`
	Audience                      string `json:"audience"`
	VerificationKeySetRef         string `json:"verificationKeySetRef"`
	ProofOfPossessionRequired     bool   `json:"proofOfPossessionRequired"`
	CredentialTTLSeconds          int    `json:"credentialTTLSeconds"`
	RevocationMaxStalenessSeconds int    `json:"revocationMaxStalenessSeconds"`
}

type bridgeOriginMTLSEdgeVerifier struct {
	VerifierRef                string `json:"verifierRef"`
	DistributionRef            string `json:"distributionRef"`
	VerificationKeySetRef      string `json:"verificationKeySetRef"`
	MaxStalenessSeconds        int    `json:"maxStalenessSeconds"`
	IncludesPrivateKeyMaterial bool   `json:"includesPrivateKeyMaterial"`
	IncludesSigningAuthority   bool   `json:"includesSigningAuthority"`
	ReverseAllowed             bool   `json:"reverseAllowed"`
}

func (bridgeOriginMTLSExecutorPlan) executorContractPlanMarker() {}

func decodeBridgeOriginMTLSExecutorPlan(raw []byte, path string, spec executorContractBundleSpec) (executorContractPlan, error) {
	var plan bridgeOriginMTLSExecutorPlan
	if err := decodeStrict(raw, &plan); err != nil {
		return nil, wrap(ErrInvalidPlan, path, "decode exact bridge origin mTLS handoff", err)
	}
	if err := validateExecutorContractPlanCommon(plan.StackID, plan.Kit, plan.Sites, plan.ModuleTargets, plan.ModuleCapabilities, plan.ControlPlane, spec, path); err != nil {
		return nil, err
	}
	if len(plan.BridgeOriginMTLS.Publications) == 0 {
		return nil, fail(ErrInvalidPlan, path+".bridgeOriginMTLS.publications", "requires at least one exact publication")
	}
	targetRefs := make([]string, len(plan.ModuleTargets))
	for index := range plan.ModuleTargets {
		targetRefs[index] = plan.ModuleTargets[index].ID
	}
	originRefs := map[string]struct{}{}
	previousService := ""
	for index, publication := range plan.BridgeOriginMTLS.Publications {
		itemPath := fmt.Sprintf("%s.bridgeOriginMTLS.publications[%d]", path, index)
		if previousService != "" && publication.ServiceRef <= previousService {
			return nil, fail(ErrDuplicate, itemPath+".serviceRef", "publications must be unique and sorted")
		}
		previousService = publication.ServiceRef
		if publication.IdentityRef != publication.ServiceRef+"-origin" || publication.SourceSiteRef == publication.EdgeSiteRef ||
			publication.ModuleRef == "" || publication.UnitRef == "" || !sortedUniqueNonEmpty(publication.OriginNodeRefs) ||
			!sortedUniqueNonEmpty(publication.OriginInstanceRefs) ||
			len(publication.OriginNodeRefs) != len(publication.OriginInstanceRefs) ||
			len(publication.OriginTargets) != len(publication.OriginNodeRefs) ||
			publication.TargetPort < 1 || publication.TargetPort > 65535 ||
			!containsExecutorBundleString([]string{"http", "https", "tcp"}, publication.UpstreamProtocol) {
			return nil, fail(ErrInvalidPlan, itemPath, "publication origin closure is incomplete or widened")
		}
		targetNodes := make([]string, 0, len(publication.OriginTargets))
		targetInstances := make([]string, 0, len(publication.OriginTargets))
		seenTargetPairs := make(map[string]struct{}, len(publication.OriginTargets))
		for targetIndex, target := range publication.OriginTargets {
			targetPath := fmt.Sprintf("%s.originTargets[%d]", itemPath, targetIndex)
			pair := target.NodeRef + "\x00" + target.InstanceRef
			if _, duplicate := seenTargetPairs[pair]; duplicate {
				return nil, fail(ErrDuplicate, targetPath, "origin target pair is duplicated")
			}
			seenTargetPairs[pair] = struct{}{}
			targetNodes = append(targetNodes, target.NodeRef)
			targetInstances = append(targetInstances, target.InstanceRef)
		}
		sort.Strings(targetNodes)
		sort.Strings(targetInstances)
		if !exactStringList(targetNodes, publication.OriginNodeRefs) || !exactStringList(targetInstances, publication.OriginInstanceRefs) {
			return nil, fail(ErrInvalidPlan, itemPath+".originTargets", "origin target pairs must exactly bind the governed node and instance sets")
		}
		for _, nodeRef := range publication.OriginNodeRefs {
			originRefs[nodeRef] = struct{}{}
		}
		transport := publication.Transport
		if transport.Mode != "mtls-origin-proxy" || transport.MinimumTLSVersion != "TLS1.3" ||
			transport.ServerName != publication.ServiceRef+".origin.stackkit.internal" ||
			!transport.OutboundOnly || transport.GeneralLANAccess {
			return nil, fail(ErrInvalidPlan, itemPath+".transport", "origin transport must be outbound-only TLS1.3 mTLS without LAN authority")
		}
		identity := publication.WorkloadIdentity
		if identity.CredentialIssuerRef != "home-workload-credential-issuer" ||
			!strings.HasPrefix(identity.Issuer, "urn:stackkit:") ||
			!strings.HasSuffix(identity.Audience, ":audience:stackkit-workload") ||
			!strings.HasSuffix(identity.VerificationKeySetRef, ":keyset:home-workload-verification-keys") ||
			!identity.ProofOfPossessionRequired || identity.CredentialTTLSeconds < 300 ||
			identity.CredentialTTLSeconds > 86400 || identity.RevocationMaxStalenessSeconds < 0 ||
			identity.RevocationMaxStalenessSeconds > identity.CredentialTTLSeconds {
			return nil, fail(ErrInvalidPlan, itemPath+".workloadIdentity", "origin must bind the exact possession-bound Home workload identity")
		}
		verifier := publication.EdgeVerifier
		if verifier.VerifierRef != "modern-cloud-workload-verifier" ||
			verifier.DistributionRef != "modern-workload-verifier-distribution" ||
			verifier.VerificationKeySetRef != identity.VerificationKeySetRef ||
			verifier.MaxStalenessSeconds != 300 || verifier.IncludesPrivateKeyMaterial ||
			verifier.IncludesSigningAuthority || verifier.ReverseAllowed {
			return nil, fail(ErrInvalidPlan, itemPath+".edgeVerifier", "Cloud edge verifier must receive only fresh one-way verification authority")
		}
	}
	originNodeRefs := make([]string, 0, len(originRefs))
	for nodeRef := range originRefs {
		originNodeRefs = append(originNodeRefs, nodeRef)
	}
	sort.Strings(originNodeRefs)
	for _, nodeRef := range originNodeRefs {
		if !containsExecutorBundleString(targetRefs, nodeRef) {
			return nil, fail(ErrInvalidPlan, path+".bridgeOriginMTLS.publications", "origin node is outside module targets")
		}
	}
	return plan, nil
}

func projectBridgeOriginMTLSForInstance(decoded executorContractPlan, unit RenderUnit, path string) (executorContractPlan, error) {
	plan, ok := decoded.(bridgeOriginMTLSExecutorPlan)
	if !ok {
		return nil, fail(ErrInvalidPlan, path+".planInputs", "origin mTLS decoder returned an unexpected plan type")
	}
	siteRef, hasSite := unit.SiteRef()
	nodeRef, hasNode := unit.NodeRef()
	if !hasSite || !hasNode {
		return nil, fail(ErrInvalidPlan, path+".instances", "origin mTLS requires one exact Site/node instance")
	}
	originNodeSet := make(map[string]struct{}, len(plan.ModuleTargets))
	for _, publication := range plan.BridgeOriginMTLS.Publications {
		for _, target := range publication.OriginTargets {
			originNodeSet[target.NodeRef] = struct{}{}
		}
	}
	originNodes := make([]string, 0, len(originNodeSet))
	for nodeRef := range originNodeSet {
		originNodes = append(originNodes, nodeRef)
	}
	sort.Strings(originNodes)
	moduleTargetRefs := make([]string, len(plan.ModuleTargets))
	for index, target := range plan.ModuleTargets {
		moduleTargetRefs[index] = target.ID
	}
	if !exactStringList(originNodes, moduleTargetRefs) {
		return nil, fail(ErrInvalidPlan, path+".bridgeOriginMTLS.publications", "unprojected origin targets must exactly cover module targets")
	}
	targets := make([]executorBundleTarget, 0, 1)
	for _, target := range plan.ModuleTargets {
		if target.ID == nodeRef && target.SiteRef == siteRef {
			targets = append(targets, target)
		}
	}
	if len(targets) != 1 {
		return nil, fail(ErrInvalidPlan, path+".moduleTargets", "origin mTLS instance must match exactly one compiler-owned target")
	}
	publications := make([]bridgeOriginMTLSPublication, 0, len(plan.BridgeOriginMTLS.Publications))
	for index, publication := range plan.BridgeOriginMTLS.Publications {
		for _, target := range publication.OriginTargets {
			if target.NodeRef != nodeRef {
				continue
			}
			if publication.SourceSiteRef != siteRef {
				return nil, fail(ErrInvalidPlan, fmt.Sprintf("%s.bridgeOriginMTLS.publications[%d].sourceSiteRef", path, index), "origin publication Site does not match its exact instance")
			}
			projected := publication
			projected.OriginNodeRefs = []string{nodeRef}
			projected.OriginInstanceRefs = []string{target.InstanceRef}
			projected.OriginTargets = []bridgeOriginMTLSTarget{target}
			publications = append(publications, projected)
		}
	}
	if len(publications) == 0 {
		return nil, fail(ErrInvalidPlan, path+".bridgeOriginMTLS.publications", "origin mTLS instance has no compiler-owned publication")
	}
	plan.BridgeOriginMTLS.Publications = publications
	return plan, nil
}
