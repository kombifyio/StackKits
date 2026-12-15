package accessgate

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

const (
	ProxyRefusalFederationIssuerInvalid        ProxyRefusalCode = "federation_issuer_invalid"
	ProxyRefusalFederationClientInvalid        ProxyRefusalCode = "federation_client_invalid"
	ProxyRefusalFederationClaimsInvalid        ProxyRefusalCode = "federation_claims_invalid"
	ProxyRefusalFederationGroupPrefixInvalid   ProxyRefusalCode = "federation_group_prefix_invalid"
	ProxyRefusalFederationBypassPossible       ProxyRefusalCode = "federation_bypass_possible"
	ProxyRefusalFederationGuestScopeInvalid    ProxyRefusalCode = "federation_guest_scope_invalid"
	ProxyRefusalFederationProxyUnsupported     ProxyRefusalCode = "federation_proxy_unsupported"
	ProxyRefusalFederationHumanAuthUndelegated ProxyRefusalCode = "federation_human_auth_undelegated"
)

// ExternalProxyFederationSpec declares the external proxy's Pocket ID OIDC
// binding. Admission validates this declaration, not a live OIDC deployment.
type ExternalProxyFederationSpec struct {
	Proxy                        IngressProxyKind
	ReachTransport               ReachTransportKind
	PocketIDIssuerURL            string
	OIDCClientID                 string
	SubjectClaim                 string
	GroupsClaim                  string
	AppGroupPrefix               string
	HumanAuthDelegatedToPocketID bool
	GateTerminatesAppRoutes      bool
	MeNamedVisitorScope          string
	MePublicationPathVerified    bool
	FormalAdmissionGranted       bool
}

var federationClientIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// AdmitFederatedExternalProxy collects spec violations in contract order and
// always evaluates the resulting profile through the shared final authority.
func AdmitFederatedExternalProxy(spec ExternalProxyFederationSpec) (ProxyEnforcementProfile, error) {
	var violations []ProxyViolation
	refuse := func(code ProxyRefusalCode, message string) {
		violations = append(violations, ProxyViolation{Code: code, Message: message})
	}
	if spec.Proxy != IngressProxyPangolinL7 && spec.Proxy != IngressProxyTailscaleServe {
		refuse(ProxyRefusalFederationProxyUnsupported, "federation requires pangolin_l7 or tailscale_serve")
	}
	issuer, err := url.Parse(spec.PocketIDIssuerURL)
	if err != nil || issuer == nil || !strings.HasPrefix(spec.PocketIDIssuerURL, "https://") || !validCaddyUpstream(spec.PocketIDIssuerURL, false) || issuer.Scheme != "https" {
		refuse(ProxyRefusalFederationIssuerInvalid, "Pocket ID issuer must be a strict HTTPS origin without userinfo, query or fragment")
	}
	if !federationClientIdentifier.MatchString(spec.OIDCClientID) {
		refuse(ProxyRefusalFederationClientInvalid, "OIDC client ID must be a non-empty plain identifier")
	}
	if spec.SubjectClaim != "sub" || spec.GroupsClaim != "groups" {
		refuse(ProxyRefusalFederationClaimsInvalid, "Pocket ID claims must be sub and groups")
	}
	if spec.AppGroupPrefix != "household-app-" {
		refuse(ProxyRefusalFederationGroupPrefixInvalid, "application grants require household-app- groups")
	}
	if !spec.HumanAuthDelegatedToPocketID {
		refuse(ProxyRefusalFederationHumanAuthUndelegated, "all human login must be delegated to Pocket ID")
	}
	if !spec.GateTerminatesAppRoutes {
		refuse(ProxyRefusalFederationBypassPossible, "every application route must terminate through the Gate")
	}
	if spec.MeNamedVisitorScope != "me_publications_only" {
		refuse(ProxyRefusalFederationGuestScopeInvalid, "Me visitor grants must remain limited to Me publications")
	}
	federationVerified := len(violations) == 0
	p := TraefikDefaultProfile()
	p.IngressProxy = spec.Proxy
	p.ReachTransport = spec.ReachTransport
	p.AdmissionClass = ingressAdmissionClass(spec.ReachTransport)
	p.FormalAdmissionGranted = spec.FormalAdmissionGranted
	p.ExternalHumanAuthEnabled = true
	p.PocketIDFederationVerified = federationVerified
	p.DirectAppBypassPossible = !spec.GateTerminatesAppRoutes
	p.PocketIDAppGroupsEnforced = spec.GateTerminatesAppRoutes && spec.AppGroupPrefix == "household-app-" && spec.GroupsClaim == "groups"
	p.MePublicationPathVerified = spec.MePublicationPathVerified
	p.MeNamedVisitorGrantsSupported = spec.MePublicationPathVerified
	if err := AdmitProxyProfile(p); err != nil {
		// AdmitProxyProfile's error is always structured; preserve its complete
		// ordered diagnostics after the federation-specific diagnostics.
		var admissionErr *ProxyAdmissionError
		if errors.As(err, &admissionErr) {
			violations = append(violations, admissionErr.Violations...)
		} else {
			refuse(ProxyRefusalExplicitlyRefused, err.Error())
		}
	}
	if len(violations) > 0 {
		return ProxyEnforcementProfile{}, &ProxyAdmissionError{Violations: violations}
	}
	return p, nil
}

func ingressAdmissionClass(reach ReachTransportKind) IngressAdmissionClass {
	switch reach {
	case ReachTransportWireguard, ReachTransportHeadscale, ReachTransportTailscale, ReachTransportPangolinNewt:
		return IngressAdmissionReachOnlyRequiresGateBehind
	default:
		return IngressAdmissionFull
	}
}
