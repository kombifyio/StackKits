package architecturev2renderer

import (
	"fmt"
	"strings"
)

type bridgePublicationExecutorPlan struct {
	StackID            string                     `json:"stackId"`
	Kit                executorBundleKit          `json:"kit"`
	Sites              []executorBundleSite       `json:"sites"`
	ModuleTargets      []executorBundleTarget     `json:"moduleTargets"`
	ModuleCapabilities []executorBundleCapability `json:"moduleCapabilities"`
	ControlPlane       executorBundleControlPlane `json:"controlPlane"`
	BridgePublications []bridgePublication        `json:"bridgePublications"`
}

func (bridgePublicationExecutorPlan) executorContractPlanMarker() {}

type bridgePublication struct {
	ServiceRef         string                       `json:"serviceRef"`
	SourceSiteRef      string                       `json:"sourceSiteRef"`
	EdgeSiteRef        string                       `json:"edgeSiteRef"`
	Host               string                       `json:"host"`
	Protocol           string                       `json:"protocol"`
	Port               int                          `json:"port"`
	Path               string                       `json:"path"`
	DefaultClosed      bool                         `json:"defaultClosed"`
	TLS                bridgePublicationTLS         `json:"tls"`
	Auth               bridgePublicationAuth        `json:"auth"`
	Origin             bridgePublicationOrigin      `json:"origin"`
	RateLimit          bridgePublicationRateLimit   `json:"rateLimit"`
	ModuleRef          string                       `json:"moduleRef"`
	UnitRef            string                       `json:"unitRef"`
	OriginNodeRefs     []string                     `json:"originNodeRefs"`
	OriginInstanceRefs []string                     `json:"originInstanceRefs"`
	OriginTargets      []bridgeOriginMTLSTarget     `json:"originTargets"`
	UpstreamProtocol   string                       `json:"upstreamProtocol"`
	TargetPort         int                          `json:"targetPort"`
	HealthGateRef      string                       `json:"healthGateRef"`
	HealthProbe        *rawPublicRouteHealthProbeV3 `json:"healthProbe,omitempty"`
	DataBindingRef     string                       `json:"dataBindingRef,omitempty"`
	Access             bridgePublicationAccess      `json:"access"`
}

type bridgePublicationTLS struct {
	Required   bool   `json:"required"`
	Mode       string `json:"mode"`
	MinVersion string `json:"minVersion"`
}

type bridgePublicationAuth struct {
	Required  bool   `json:"required"`
	PolicyRef string `json:"policyRef"`
}

type bridgePublicationOrigin struct {
	IdentityRef  string `json:"identityRef"`
	MTLSRequired bool   `json:"mtlsRequired"`
}

type bridgePublicationRateLimit struct {
	Enabled       bool `json:"enabled"`
	Requests      int  `json:"requests"`
	WindowSeconds int  `json:"windowSeconds"`
}

type bridgePublicationAccess struct {
	Exposure               string   `json:"exposure"`
	PolicyExposure         string   `json:"policyExposure"`
	Authentication         string   `json:"authentication"`
	Privilege              string   `json:"privilege"`
	EnrolledDeviceRequired bool     `json:"enrolledDeviceRequired"`
	OwnerStepUpRequired    bool     `json:"ownerStepUpRequired"`
	OwnerRemoteOptIn       bool     `json:"ownerRemoteOptIn"`
	AppAccessAway          bool     `json:"appAccessAway"`
	AllowedMethods         []string `json:"allowedMethods,omitempty"`
	DefaultClosed          bool     `json:"defaultClosed"`
	PolicyRef              string   `json:"policyRef"`
}

func decodeBridgePublicationExecutorPlan(raw []byte, path string, spec executorContractBundleSpec) (executorContractPlan, error) {
	var plan bridgePublicationExecutorPlan
	if err := decodeStrict(raw, &plan); err != nil {
		return nil, wrap(ErrInvalidPlan, path, "decode exact bridge publication handoff", err)
	}
	if err := validateExecutorContractPlanCommon(plan.StackID, plan.Kit, plan.Sites, plan.ModuleTargets, plan.ModuleCapabilities, plan.ControlPlane, spec, path); err != nil {
		return nil, err
	}
	if len(plan.BridgePublications) == 0 {
		return nil, fail(ErrInvalidPlan, path+".bridgePublications", "requires at least one compiler-owned service publication")
	}
	for index, publication := range plan.BridgePublications {
		if err := validateBridgePublication(publication, fmt.Sprintf("%s.bridgePublications[%d]", path, index)); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

func validateBridgePublication(publication bridgePublication, path string) error {
	if publication.SourceSiteRef == publication.EdgeSiteRef || publication.Host == "" ||
		publication.Protocol != "https" || publication.Port != 443 || !strings.HasPrefix(publication.Path, "/") ||
		!publication.DefaultClosed || !publication.TLS.Required || publication.TLS.Mode != "terminate-at-edge" ||
		!containsExecutorBundleString([]string{"TLS1.2", "TLS1.3"}, publication.TLS.MinVersion) ||
		!publication.Auth.Required || publication.Auth.PolicyRef == "" ||
		publication.Origin.IdentityRef == "" || !publication.Origin.MTLSRequired ||
		!publication.RateLimit.Enabled || publication.RateLimit.Requests < 1 || publication.RateLimit.WindowSeconds < 1 ||
		publication.ModuleRef == "" || publication.UnitRef == "" ||
		!containsExecutorBundleString([]string{"http", "https", "tcp"}, publication.UpstreamProtocol) ||
		publication.TargetPort < 1 || publication.TargetPort > 65535 || publication.HealthGateRef == "" {
		return fail(ErrInvalidPlan, path, "service publication closure is incomplete or widened")
	}
	if publication.HealthProbe != nil {
		if err := validateBridgePublicationHealthProbe(*publication.HealthProbe, publication.UpstreamProtocol, publication.TargetPort, path+".healthProbe"); err != nil {
			return err
		}
	}
	for index, target := range publication.OriginTargets {
		targetPath := fmt.Sprintf("%s.originTargets[%d]", path, index)
		if err := requireContractID(target.NodeRef, targetPath+".nodeRef"); err != nil {
			return err
		}
		if err := requireContractID(target.InstanceRef, targetPath+".instanceRef"); err != nil {
			return err
		}
	}
	access := publication.Access
	if access.Exposure != "public" || access.PolicyExposure != "public" ||
		!containsExecutorBundleString([]string{"human", "human+device", "agent", "workload"}, access.Authentication) ||
		!containsExecutorBundleString([]string{"user", "sign-in", "admin", "identity", "secrets", "vault", "recovery"}, access.Privilege) ||
		!access.DefaultClosed || access.PolicyRef != publication.Auth.PolicyRef ||
		len(access.AllowedMethods) == 0 || access.AppAccessAway {
		return fail(ErrInvalidPlan, path+".access", "public access policy is incomplete or widened")
	}
	for _, method := range access.AllowedMethods {
		if !containsExecutorBundleString([]string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}, method) {
			return fail(ErrInvalidPlan, path+".access.allowedMethods", "unsupported HTTP method")
		}
	}
	return nil
}

func validateBridgePublicationHealthProbe(probe rawPublicRouteHealthProbeV3, upstreamProtocol string, targetPort int, path string) error {
	if probe.Protocol != upstreamProtocol || probe.Port != targetPort || probe.TimeoutSeconds < 1 || probe.TimeoutSeconds > 300 {
		return fail(ErrInvalidPlan, path, "backend Health probe does not match the exact publication upstream")
	}
	switch probe.Kind {
	case "http":
		if probe.Protocol != "http" || probe.Method != "GET" || probe.FollowRedirects == nil || *probe.FollowRedirects ||
			!strings.HasPrefix(probe.Path, "/") || len(probe.ExpectedStatuses) == 0 {
			return fail(ErrInvalidPlan, path, "HTTP backend Health must be an address-free GET with redirects disabled")
		}
		seen := make(map[int]struct{}, len(probe.ExpectedStatuses))
		for index, status := range probe.ExpectedStatuses {
			if status < 100 || status > 599 {
				return fail(ErrInvalidPlan, fmt.Sprintf("%s.expectedStatuses[%d]", path, index), "status is outside 100..599")
			}
			if _, duplicate := seen[status]; duplicate {
				return fail(ErrDuplicate, path+".expectedStatuses", "status is duplicated")
			}
			seen[status] = struct{}{}
		}
	case "tcp":
		if probe.Protocol != "tcp" || probe.Method != "" || probe.FollowRedirects != nil || probe.Path != "" || len(probe.ExpectedStatuses) != 0 {
			return fail(ErrInvalidPlan, path, "TCP backend Health cannot carry HTTP authority")
		}
	default:
		return fail(ErrInvalidPlan, path+".kind", "unsupported publication backend Health kind")
	}
	return nil
}

func projectBridgePublicationForInstance(decoded executorContractPlan, unit RenderUnit, path string) (executorContractPlan, error) {
	plan, ok := decoded.(bridgePublicationExecutorPlan)
	if !ok {
		return nil, fail(ErrInvalidPlan, path+".planInputs", "publication decoder returned an unexpected plan type")
	}
	siteRef, hasSite := unit.SiteRef()
	nodeRef, hasNode := unit.NodeRef()
	if !hasSite || !hasNode {
		return nil, fail(ErrInvalidPlan, path+".instances", "publication runtime requires one exact Cloud Site/node instance")
	}
	var target *executorBundleTarget
	for index := range plan.ModuleTargets {
		if plan.ModuleTargets[index].ID == nodeRef && plan.ModuleTargets[index].SiteRef == siteRef {
			if target != nil {
				return nil, fail(ErrDuplicate, path+".moduleTargets", "publication instance target is duplicated")
			}
			copy := plan.ModuleTargets[index]
			target = &copy
		}
	}
	if target == nil {
		return nil, fail(ErrInvalidPlan, path+".moduleTargets", "publication instance is outside compiler-owned targets")
	}
	publications := make([]bridgePublication, 0, len(plan.BridgePublications))
	for _, publication := range plan.BridgePublications {
		if publication.EdgeSiteRef == siteRef {
			publications = append(publications, publication)
		}
	}
	if len(publications) == 0 {
		return nil, fail(ErrInvalidPlan, path+".bridgePublications", "Cloud edge instance has no compiler-owned publication")
	}
	plan.ModuleTargets = []executorBundleTarget{*target}
	plan.BridgePublications = publications
	return plan, nil
}
