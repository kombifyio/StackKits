package accessgate

// Reason is the stable, value-free classification of one Access Gate decision.
// It is the only diagnostic the gate reports - in the forward-auth answer body
// and in the denial log line - and it is always one of the constants below,
// never a value read from the request (account, subject, device, host, path,
// query, credential, proof, certificate or header value). A new refusal path
// names its reason here; nothing formats request data into one.
type Reason string

// Reasons of an admitted answer.
const (
	ReasonDBSCEndpoint          Reason = "dbsc_endpoint"
	ReasonBrowserLaunchRequired Reason = "browser_launch_required"
	ReasonAppAddressOpened      Reason = "app_address_opened"
	ReasonBrowserSessionStarted Reason = "browser_session_started"
	// ReasonApplicationSignIn is the page that signs the person in to the
	// application they opened.
	ReasonApplicationSignIn Reason = "application_sign_in"
	ReasonPageReopened      Reason = "page_reopened"
	// ReasonSignInExcepted is a path of an own application that signs its
	// callers in itself.
	ReasonSignInExcepted Reason = "sign_in_excepted"
)

// Reasons of a refused answer, in the order the decision table reaches them.
const (
	ReasonListenerUnknown           Reason = "listener_unknown"
	ReasonLANListenerAbsent         Reason = "lan_listener_absent"
	ReasonListenerHeaderPresent     Reason = "listener_header_present"
	ReasonHeaderAliasRefused        Reason = "header_alias_refused"
	ReasonForwardedHeaderRefused    Reason = "forwarded_header_refused"
	ReasonHostInvalid               Reason = "host_invalid"
	ReasonMethodInvalid             Reason = "method_invalid"
	ReasonPathNotCanonical          Reason = "path_not_canonical"
	ReasonLaunchHostRefused         Reason = "launch_host_refused"
	ReasonRouteUnknown              Reason = "route_unknown"
	ReasonRouteLocalOnly            Reason = "route_local_only"
	ReasonMethodNotAllowed          Reason = "method_not_allowed"
	ReasonAnonymousPrivileged       Reason = "anonymous_privileged"
	ReasonAnonymousRouteClosed      Reason = "anonymous_route_closed"
	ReasonAnonymousRateLimited      Reason = "anonymous_rate_limited"
	ReasonWorkloadRouteNotNative    Reason = "workload_route_not_native"
	ReasonHumanRouteWithoutLogin    Reason = "human_route_without_login"
	ReasonRemoteProofRequired       Reason = "remote_proof_required"
	ReasonAppOIDCSessionRefused     Reason = "app_oidc_session_refused"
	ReasonAppPassRefused            Reason = "app_pass_refused"
	ReasonAppHostUnknown            Reason = "app_host_unknown"
	ReasonAppHostPathClosed         Reason = "app_host_path_closed"
	ReasonAppSignInClosed           Reason = "app_sign_in_closed"
	ReasonAppTokenRefused           Reason = "app_token_refused"
	ReasonAppWebhookUnknown         Reason = "app_webhook_unknown" //nolint:gosec // A reason code.
	ReasonAppTokenUnchecked         Reason = "app_token_unchecked" //nolint:gosec // A reason code.
	ReasonAppRateLimited            Reason = "app_rate_limited"
	ReasonDeviceProofRequired       Reason = "device_proof_required"
	ReasonDeviceVerifierUnavailable Reason = "device_verifier_unavailable"
	ReasonDeviceProofUnverified     Reason = "device_proof_unverified"
	ReasonAgentEnvelopeUnverified   Reason = "agent_envelope_unverified"
	ReasonPrincipalInvalid          Reason = "principal_invalid"
	ReasonPrincipalExpired          Reason = "principal_expired"
	ReasonAuthMethodRefused         Reason = "auth_method_refused"
	ReasonGroupDenied               Reason = "group_denied"
	// ReasonHomeActivation is an app that opens on this device once it was
	// connected in the home network.
	ReasonHomeActivation             Reason = "home_activation_required"
	ReasonDeviceWaits                Reason = "device_in_undo_window"
	ReasonPasskeyRequired            Reason = "passkey_required"
	ReasonGroupMembershipUnverified  Reason = "group_membership_unverified"
	ReasonBrowserSessionsUnavailable Reason = "browser_sessions_unavailable"
	ReasonLaunchMalformed            Reason = "launch_malformed"
	ReasonLaunchStateMismatch        Reason = "launch_state_mismatch"
	ReasonLaunchRefused              Reason = "launch_refused"
	ReasonBrowserSessionUnverified   Reason = "browser_session_unverified"
	ReasonBrowserSessionCrossSite    Reason = "browser_session_cross_site"
	ReasonAuthenticationUnknown      Reason = "authentication_unknown"
	// ReasonFrameSignIn is a frame of kombify that has no session of its own
	// yet; ReasonFrameRefused is a grant for one that the gate did not accept.
	ReasonFrameSignIn  Reason = "frame_sign_in"
	ReasonFrameRefused Reason = "frame_refused"
)

// ReasonUnclassified is the token a refusal reports when its Decision carries
// no allowlisted denial reason. It is deliberately outside the allowlist: a
// drift in the gate's own vocabulary stays visible as unclassified, and the
// raw value is never reported.
const ReasonUnclassified Reason = "unclassified"

var (
	// allowReasons is the fixed allowlist of admitted-answer reasons.
	allowReasons = reasonSet(
		ReasonDBSCEndpoint,
		ReasonBrowserLaunchRequired,
		ReasonBrowserSessionStarted, ReasonAppAddressOpened, ReasonPageReopened, ReasonSignInExcepted,
		ReasonApplicationSignIn,
	)
	// denialReasons is the fixed allowlist of refused-answer reasons; the
	// denial answer body and log line can carry only a member of this set.
	denialReasons = reasonSet(
		ReasonListenerUnknown,
		ReasonLANListenerAbsent,
		ReasonListenerHeaderPresent,
		ReasonHeaderAliasRefused,
		ReasonForwardedHeaderRefused,
		ReasonHostInvalid,
		ReasonMethodInvalid,
		ReasonPathNotCanonical,
		ReasonLaunchHostRefused,
		ReasonRouteUnknown,
		ReasonRouteLocalOnly,
		ReasonMethodNotAllowed,
		ReasonAnonymousPrivileged,
		ReasonAnonymousRouteClosed,
		ReasonAnonymousRateLimited,
		ReasonWorkloadRouteNotNative,
		ReasonHumanRouteWithoutLogin,
		ReasonRemoteProofRequired,
		ReasonAppOIDCSessionRefused,
		ReasonAppPassRefused,
		ReasonAppHostUnknown,
		ReasonAppHostPathClosed,
		ReasonAppSignInClosed,
		ReasonAppTokenRefused,
		ReasonAppWebhookUnknown,
		ReasonAppTokenUnchecked,
		ReasonAppRateLimited,
		ReasonDeviceProofRequired,
		ReasonDeviceVerifierUnavailable,
		ReasonDeviceProofUnverified,
		ReasonAgentEnvelopeUnverified,
		ReasonPrincipalInvalid,
		ReasonPrincipalExpired,
		ReasonAuthMethodRefused,
		ReasonGroupDenied,
		ReasonHomeActivation,
		ReasonDeviceWaits,
		ReasonPasskeyRequired,
		ReasonGroupMembershipUnverified,
		ReasonBrowserSessionsUnavailable,
		ReasonLaunchMalformed,
		ReasonLaunchStateMismatch,
		ReasonLaunchRefused,
		ReasonBrowserSessionUnverified,
		ReasonBrowserSessionCrossSite,
		ReasonAuthenticationUnknown,
		ReasonFrameSignIn,
		ReasonFrameRefused,
	)
)

func reasonSet(reasons ...Reason) map[Reason]struct{} {
	set := make(map[Reason]struct{}, len(reasons))
	for _, reason := range reasons {
		set[reason] = struct{}{}
	}
	return set
}

// Allowed reports whether r is one of the reasons this package defines.
func (r Reason) Allowed() bool {
	if _, ok := allowReasons[r]; ok {
		return true
	}
	_, ok := denialReasons[r]
	return ok
}

// Denial reports whether r is one of the refusal reasons.
func (r Reason) Denial() bool {
	_, ok := denialReasons[r]
	return ok
}

// reportedDenialReason is the only reason a refusal may carry: the decision's
// own when it is an allowlisted denial reason, ReasonUnclassified otherwise.
func reportedDenialReason(decision Decision) Reason {
	if decision.Reason.Denial() {
		return decision.Reason
	}
	return ReasonUnclassified
}
