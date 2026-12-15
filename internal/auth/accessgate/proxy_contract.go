package accessgate

import (
	"errors"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
)

// IngressGateSchema identifies the reach/proxy enforcement contract. A profile
// describes required enforcement; admission does not attest a deployed proxy.
const IngressGateSchema = "kombify.ingress-gate/v1"

type ReachTransportKind string

const (
	ReachTransportDirect           ReachTransportKind = "direct"
	ReachTransportWireguard        ReachTransportKind = "wireguard"
	ReachTransportHeadscale        ReachTransportKind = "headscale"
	ReachTransportTailscale        ReachTransportKind = "tailscale"
	ReachTransportPangolinNewt     ReachTransportKind = "pangolin_newt"
	ReachTransportCloudflareTunnel ReachTransportKind = "cloudflare_tunnel"
)

type IngressProxyKind string

const (
	IngressProxyTraefik        IngressProxyKind = "traefik"
	IngressProxyCaddy          IngressProxyKind = "caddy"
	IngressProxyPangolinL7     IngressProxyKind = "pangolin_l7"
	IngressProxyTailscaleServe IngressProxyKind = "tailscale_serve"
)

// IngressAdmissionClass distinguishes a complete L7 proxy from a reach overlay
// that still requires the node's Gate behind it. Both must satisfy every
// enforcement invariant before the combined path can be admitted.
type IngressAdmissionClass string

const (
	IngressAdmissionFull                        IngressAdmissionClass = "admitted_full"
	IngressAdmissionReachOnlyRequiresGateBehind IngressAdmissionClass = "reach_only_requires_gate_behind"
	IngressAdmissionRefused                     IngressAdmissionClass = "refused"
)

// ProxyEnforcementProfile declares the seven invariants of an ingress path.
// Preservation covers the public scheme and host plus the request target:
// rewriting them breaks DPoP, __Host- cookies and DBSC session verification.
type ProxyEnforcementProfile struct {
	ReachTransport ReachTransportKind    `json:"reachTransport"`
	IngressProxy   IngressProxyKind      `json:"ingressProxy"`
	AdmissionClass IngressAdmissionClass `json:"admissionClass"`

	// FormalAdmissionGranted attests that a non-Traefik Plane B proxy has passed
	// formal kombify.ingress-gate/v1 conformance admission.
	FormalAdmissionGranted bool `json:"formalAdmissionGranted"`

	// Each listener calls its own /v1/gate/lan or /v1/gate/remote path.
	SeparateLANAndRemoteListeners bool `json:"separateLANAndRemoteListeners"`
	// Forwarded method, host and URI must come from the raw request.
	TrustForwardHeader bool `json:"trustForwardHeader"`
	// Gate-owned names plus CF-* and True-Client-IP are stripped before copying
	// the Gate's response values.
	StrippedRequestHeaders []string `json:"strippedRequestHeaders"`
	// The remote listener additionally strips CF-* and True-Client-IP.
	StripsEdgeHeaders bool `json:"stripsEdgeHeaders"`

	PreservesPublicOrigin           bool `json:"preservesPublicOrigin"`
	RelaysLaunchRedirectsAndCookies bool `json:"relaysLaunchRedirectsAndCookies"`
	ExternalHumanAuthEnabled        bool `json:"externalHumanAuthEnabled"`
	PocketIDFederationVerified      bool `json:"pocketIDFederationVerified"`
	DirectAppBypassPossible         bool `json:"directAppBypassPossible"`
	PocketIDAppGroupsEnforced       bool `json:"pocketIDAppGroupsEnforced"`
	// Named Me visitor grants apply only to verified kombify.me publications
	// reached over the Cloudflare tunnel publication path.
	MeNamedVisitorGrantsSupported bool `json:"meNamedVisitorGrantsSupported"`
	MePublicationPathVerified     bool `json:"mePublicationPathVerified"`
}

// RequiredEdgeHeaders lists the edge headers stripped on the remote listener
// alongside accessgatetable.ResponseHeaders (15 required stripped headers total).
var RequiredEdgeHeaders = []string{"CF-*", "True-Client-IP"}

type ProxyRefusalCode string

const (
	ProxyRefusalUnknownReachTransport        ProxyRefusalCode = "unknown_reach_transport"
	ProxyRefusalUnknownIngressProxy          ProxyRefusalCode = "unknown_ingress_proxy"
	ProxyRefusalUnknownAdmissionClass        ProxyRefusalCode = "unknown_admission_class"
	ProxyRefusalAdmissionClassMismatch       ProxyRefusalCode = "admission_class_mismatch"
	ProxyRefusalFormalAdmissionRequired      ProxyRefusalCode = "formal_admission_required"
	ProxyRefusalExternalProxyUnfederated     ProxyRefusalCode = "external_proxy_unfederated"
	ProxyRefusalExplicitlyRefused            ProxyRefusalCode = "admission_refused"
	ProxyRefusalListenersNotSeparated        ProxyRefusalCode = "listeners_not_separated"
	ProxyRefusalForwardedHeadersTrusted      ProxyRefusalCode = "forwarded_headers_trusted"
	ProxyRefusalRequestHeaderNotStripped     ProxyRefusalCode = "request_header_not_stripped"
	ProxyRefusalEdgeHeadersNotStripped       ProxyRefusalCode = "edge_headers_not_stripped"
	ProxyRefusalPublicOriginNotPreserved     ProxyRefusalCode = "public_origin_not_preserved"
	ProxyRefusalLaunchResponseNotRelayed     ProxyRefusalCode = "launch_redirects_or_cookies_not_relayed"
	ProxyRefusalExternalHumanAuthUnfederated ProxyRefusalCode = "external_human_auth_unfederated"
	ProxyRefusalDirectAppBypassPossible      ProxyRefusalCode = "direct_app_bypass_possible"
	ProxyRefusalPocketIDAppGroupsMissing     ProxyRefusalCode = "pocketid_app_groups_not_enforced"
	ProxyRefusalMeVisitorGrantsOutOfScope    ProxyRefusalCode = "me_named_visitor_grants_out_of_scope"
)

// ProxyViolation carries a stable reason code and, for header cleanup, the
// missing canonical header name. Violations follow contract order.
type ProxyViolation struct {
	Code    ProxyRefusalCode `json:"code"`
	Header  string           `json:"header,omitempty"`
	Message string           `json:"message"`
}

var ErrProxyProfileRefused = errors.New("accessgate: proxy profile refused")

// ProxyAdmissionError reports every violation, including every missing header.
type ProxyAdmissionError struct {
	Violations []ProxyViolation `json:"violations"`
}

func (e *ProxyAdmissionError) Error() string {
	reasons := make([]string, 0, len(e.Violations))
	for _, violation := range e.Violations {
		reasons = append(reasons, string(violation.Code)+": "+violation.Message)
	}
	return fmt.Sprintf("%s: %v: %s", IngressGateSchema, ErrProxyProfileRefused, strings.Join(reasons, "; "))
}

func (e *ProxyAdmissionError) Unwrap() error { return ErrProxyProfileRefused }

// AdmitProxyProfile fails closed on unknown kinds and every violated invariant.
// No early return may hide a second unsafe property from the caller.
func AdmitProxyProfile(p ProxyEnforcementProfile) error {
	var violations []ProxyViolation
	refuse := func(code ProxyRefusalCode, message string) {
		violations = append(violations, ProxyViolation{Code: code, Message: message})
	}
	isVPNReachOverlay := false
	switch p.ReachTransport {
	case ReachTransportDirect, ReachTransportCloudflareTunnel:
	case ReachTransportWireguard, ReachTransportHeadscale, ReachTransportTailscale, ReachTransportPangolinNewt:
		isVPNReachOverlay = true
	default:
		refuse(ProxyRefusalUnknownReachTransport, "select a known reach transport")
	}
	knownProxy := true
	switch p.IngressProxy {
	case IngressProxyTraefik:
	case IngressProxyCaddy:
		if !p.FormalAdmissionGranted {
			refuse(ProxyRefusalFormalAdmissionRequired, "non-Traefik L7 proxy requires formal kombify.ingress-gate/v1 admission")
		}
	case IngressProxyPangolinL7, IngressProxyTailscaleServe:
		if !p.FormalAdmissionGranted {
			refuse(ProxyRefusalFormalAdmissionRequired, "non-Traefik L7 proxy requires formal kombify.ingress-gate/v1 admission")
		}
		if !p.PocketIDFederationVerified {
			refuse(ProxyRefusalExternalProxyUnfederated, "external L7 proxy replacement requires verified Pocket ID federation")
		}
	default:
		knownProxy = false
		refuse(ProxyRefusalUnknownIngressProxy, "select a known ingress proxy")
	}
	switch p.AdmissionClass {
	case IngressAdmissionFull:
		if isVPNReachOverlay {
			refuse(ProxyRefusalAdmissionClassMismatch, "VPN reach overlays must declare reach_only_requires_gate_behind")
		}
	case IngressAdmissionReachOnlyRequiresGateBehind:
		if !isVPNReachOverlay && knownProxy && p.ReachTransport != "" {
			refuse(ProxyRefusalAdmissionClassMismatch, "direct and tunnel paths with an admitted L7 proxy must declare admitted_full")
		}
	case IngressAdmissionRefused:
		refuse(ProxyRefusalExplicitlyRefused, "this ingress mode is refused; terminate through the node's Access Gate")
	default:
		refuse(ProxyRefusalUnknownAdmissionClass, "select a known admission class")
	}
	if !p.SeparateLANAndRemoteListeners {
		refuse(ProxyRefusalListenersNotSeparated, "bind LAN and remote listeners to distinct /v1/gate/lan and /v1/gate/remote paths")
	}
	if p.TrustForwardHeader {
		refuse(ProxyRefusalForwardedHeadersTrusted, "derive forwarded method, host and URI from the raw request")
	}
	stripped := make(map[string]bool, len(p.StrippedRequestHeaders))
	for _, header := range p.StrippedRequestHeaders {
		stripped[strings.ToLower(header)] = true
	}
	for _, header := range accessgatetable.ResponseHeaders {
		if !stripped[strings.ToLower(header)] {
			violations = append(violations, ProxyViolation{
				Code:    ProxyRefusalRequestHeaderNotStripped,
				Header:  header,
				Message: "strip client-supplied " + header + " before copying the Gate's value",
			})
		}
	}
	missingEdgeHeader := false
	for _, edgeHeader := range RequiredEdgeHeaders {
		if !stripped[strings.ToLower(edgeHeader)] {
			missingEdgeHeader = true
			break
		}
	}
	if !p.StripsEdgeHeaders || missingEdgeHeader {
		refuse(ProxyRefusalEdgeHeadersNotStripped, "strip CF-* and True-Client-IP on the remote listener and declare them in strippedRequestHeaders")
	}
	if !p.PreservesPublicOrigin {
		refuse(ProxyRefusalPublicOriginNotPreserved, "preserve the public origin and request target for DPoP, __Host- cookies and DBSC sessions")
	}
	if !p.RelaysLaunchRedirectsAndCookies {
		refuse(ProxyRefusalLaunchResponseNotRelayed, "relay launch 302, Set-Cookie and Referrer-Policy: no-referrer responses")
	}
	if p.ExternalHumanAuthEnabled && !p.PocketIDFederationVerified {
		refuse(ProxyRefusalExternalHumanAuthUnfederated, "disable external human auth or verify Pocket ID federation to prevent double login and bypass")
	}
	if p.DirectAppBypassPossible {
		refuse(ProxyRefusalDirectAppBypassPossible, "every application route must terminate through Access Gate")
	}
	if !p.PocketIDAppGroupsEnforced {
		refuse(ProxyRefusalPocketIDAppGroupsMissing, "enforce Pocket ID application groups on every application route")
	}
	if p.MeNamedVisitorGrantsSupported && (p.ReachTransport != ReachTransportCloudflareTunnel || !p.MePublicationPathVerified) {
		refuse(ProxyRefusalMeVisitorGrantsOutOfScope, "Me named visitor grants require a verified kombify.me publication path over Cloudflare tunnel")
	}
	if len(violations) != 0 {
		return &ProxyAdmissionError{Violations: violations}
	}
	return nil
}

func requiredStrippedHeadersCopy() []string {
	headers := make([]string, 0, len(accessgatetable.ResponseHeaders)+len(RequiredEdgeHeaders))
	headers = append(headers, accessgatetable.ResponseHeaders...)
	headers = append(headers, RequiredEdgeHeaders...)
	return headers
}

// TraefikDefaultProfile declares the node's canonical ForwardAuth contract.
// Copy the shared list so callers cannot mutate the route-table authority.
func TraefikDefaultProfile() ProxyEnforcementProfile {
	return ProxyEnforcementProfile{
		ReachTransport:                  ReachTransportDirect,
		IngressProxy:                    IngressProxyTraefik,
		AdmissionClass:                  IngressAdmissionFull,
		SeparateLANAndRemoteListeners:   true,
		StrippedRequestHeaders:          requiredStrippedHeadersCopy(),
		StripsEdgeHeaders:               true,
		PreservesPublicOrigin:           true,
		RelaysLaunchRedirectsAndCookies: true,
		PocketIDAppGroupsEnforced:       true,
	}
}

// CaddyForwardAuthProfile is the required Caddy L7 forward_auth contract once
// formal admission is granted for a deployed Caddy renderer.
func CaddyForwardAuthProfile() ProxyEnforcementProfile {
	p := TraefikDefaultProfile()
	p.IngressProxy = IngressProxyCaddy
	p.FormalAdmissionGranted = true
	return p
}

// PangolinReachOverlayProfile uses Newt solely for reach to the node's Gate.
// Pangolin login and Me visitor grants are not application authorization.
func PangolinReachOverlayProfile() ProxyEnforcementProfile {
	p := TraefikDefaultProfile()
	p.ReachTransport = ReachTransportPangolinNewt
	p.AdmissionClass = IngressAdmissionReachOnlyRequiresGateBehind
	return p
}

// TailscaleReachOverlayProfile keeps Traefik and the Gate behind the overlay.
func TailscaleReachOverlayProfile() ProxyEnforcementProfile {
	p := TraefikDefaultProfile()
	p.ReachTransport = ReachTransportTailscale
	p.AdmissionClass = IngressAdmissionReachOnlyRequiresGateBehind
	return p
}

// PangolinL7UnfederatedProfile records a refused replacement: Pangolin human
// login without verified Pocket ID federation cannot replace Gate enforcement.
func PangolinL7UnfederatedProfile() ProxyEnforcementProfile {
	return ProxyEnforcementProfile{
		ReachTransport:           ReachTransportPangolinNewt,
		IngressProxy:             IngressProxyPangolinL7,
		AdmissionClass:           IngressAdmissionRefused,
		ExternalHumanAuthEnabled: true,
		DirectAppBypassPossible:  true,
	}
}

// TailscaleServeDirectProfile records a refused direct app path: tailnet
// membership provides reach, not Pocket ID app groups or Gate authorization.
func TailscaleServeDirectProfile() ProxyEnforcementProfile {
	return ProxyEnforcementProfile{
		ReachTransport:          ReachTransportTailscale,
		IngressProxy:            IngressProxyTailscaleServe,
		AdmissionClass:          IngressAdmissionRefused,
		DirectAppBypassPossible: true,
	}
}

// PangolinL7FederatedProfile declares the required Pocket ID-federated L7
// contract. Use AdmitFederatedExternalProxy to validate a concrete OIDC spec.
func PangolinL7FederatedProfile() ProxyEnforcementProfile {
	p := PangolinReachOverlayProfile()
	p.IngressProxy = IngressProxyPangolinL7
	p.FormalAdmissionGranted = true
	p.PocketIDFederationVerified = true
	p.ExternalHumanAuthEnabled = true
	return p
}

// TailscaleServeFederatedProfile keeps app authorization at the Gate while
// delegating every human login to the Authority's Pocket ID.
func TailscaleServeFederatedProfile() ProxyEnforcementProfile {
	p := TailscaleReachOverlayProfile()
	p.IngressProxy = IngressProxyTailscaleServe
	p.FormalAdmissionGranted = true
	p.PocketIDFederationVerified = true
	p.ExternalHumanAuthEnabled = true
	return p
}
