package mereach

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/kombifyio/stackkits/internal/installer"
)

// RevokeEnrollmentResult is the response of DELETE /auth/enrollments/{id} or
// the local status when revoking and removing a stored registration.
// kombify Me returns base_deleted as a string (the deleted base name) or null.
type RevokeEnrollmentResult struct {
	EnrollmentID    string          `json:"enrollment_id,omitempty"`
	Status          string          `json:"status,omitempty"`
	BaseDeletedRaw  json.RawMessage `json:"base_deleted,omitempty"`
	BaseDeletedName string          `json:"-"`
	BaseDeleted     bool            `json:"-"`
	AlreadyAbsent   bool            `json:"-"`
	// AccountKeyKept reports the key of an account enrollment without a stored
	// registration: only its enrollment id can release that one.
	AccountKeyKept bool `json:"-"`
	Legacy         bool `json:"-"`
}

func (r *RevokeEnrollmentResult) resolveBaseDeleted() {
	raw := bytes.TrimSpace(r.BaseDeletedRaw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return
	}
	var name string
	if err := json.Unmarshal(raw, &name); err == nil {
		name = strings.TrimSpace(name)
		if name != "" {
			r.BaseDeletedName = name
			r.BaseDeleted = true
		}
		return
	}
	var flag bool
	if err := json.Unmarshal(raw, &flag); err == nil {
		r.BaseDeleted = flag
	}
}

// RevokeEnrollment self-revokes this key-bound enrollment at kombify Me via
// DELETE /auth/enrollments/{id}, freeing its enrollment cap slot and deleting
// its bound base in the same transaction. Legacy registrations without an
// enrollment ID return Legacy=true without failing.
func (c Client) RevokeEnrollment(ctx context.Context) (RevokeEnrollmentResult, error) {
	if err := validAPI(c.Registration.API); err != nil {
		return RevokeEnrollmentResult{}, err
	}
	if !apiKey.MatchString(c.Registration.APIKey) {
		return RevokeEnrollmentResult{}, errors.New("mereach: valid kbi_ key is required")
	}
	enrollmentID := strings.TrimSpace(c.Registration.EnrollmentID)
	if enrollmentID == "" {
		profile, err := c.AccountStatus(ctx)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) && (apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusGone) {
				return RevokeEnrollmentResult{AlreadyAbsent: true}, nil
			}
			return RevokeEnrollmentResult{}, err
		}
		if profile.Enrollment == nil || profile.Enrollment.IsLegacy || strings.TrimSpace(profile.Enrollment.ID) == "" {
			return RevokeEnrollmentResult{Legacy: true}, nil
		}
		enrollmentID = strings.TrimSpace(profile.Enrollment.ID)
	}
	endpoint := strings.TrimRight(c.Registration.API, "/") + "/auth/enrollments/" + url.PathEscape(enrollmentID)
	var result RevokeEnrollmentResult
	if err := doAPIJSON(ctx, c.HTTP, http.MethodDelete, endpoint, c.Registration.APIKey, "", nil, &result); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && (apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusGone) {
			return RevokeEnrollmentResult{EnrollmentID: enrollmentID, AlreadyAbsent: true}, nil
		}
		return RevokeEnrollmentResult{}, err
	}
	if result.EnrollmentID == "" {
		result.EnrollmentID = enrollmentID
	}
	result.resolveBaseDeleted()
	return result, nil
}

// RevokeAndRemoveRegistration revokes the stored key-bound enrollment at
// kombify Me via DELETE /auth/enrollments/{id} before deleting the local
// registration and Ed25519 key from Owner custody so removed homelabs stop
// counting toward the account enrollment cap.
func RevokeAndRemoveRegistration(ctx context.Context, workspace string, httpClient *http.Client) (RevokeEnrollmentResult, error) {
	reg, err := LoadStoredRegistration(workspace)
	if errors.Is(err, ErrNoRegistration) {
		if rmErr := RemoveRegistration(workspace); rmErr != nil {
			return RevokeEnrollmentResult{}, rmErr
		}
		_, keyErr := os.Stat(accountEnrollmentKeyPath(workspace))
		return RevokeEnrollmentResult{AlreadyAbsent: true, AccountKeyKept: keyErr == nil}, nil
	}
	if err != nil {
		return RevokeEnrollmentResult{}, err
	}
	// Of an account enrollment the stored key may be dead: an interrupted run
	// replaced it at kombify Me. Its account key still releases it.
	accountEnrollment, err := isAccountEnrollment(workspace, reg)
	if err != nil {
		return RevokeEnrollmentResult{}, err
	}
	var res RevokeEnrollmentResult
	if accountEnrollment {
		res, err = ReleaseConfirmed(ctx, workspace, reg.API, reg.EnrollmentID, httpClient)
	} else {
		res, err = Client{Registration: reg, HTTP: httpClient}.RevokeEnrollment(ctx)
	}
	if err != nil {
		return RevokeEnrollmentResult{}, err
	}
	if rmErr := RemoveRegistration(workspace); rmErr != nil {
		return res, rmErr
	}
	return res, nil
}

// Decision4GuidanceLang formats the localized fail-closed stop message with
// the two ways forward required by owner decision D-2026-12-16-06 for states
// where no email verification is currently pending.
func Decision4GuidanceLang(lang string, cause error, summary string) error {
	resolved := installer.ResolveLanguage(lang)
	return fmt.Errorf("%s (%w).\n%s", summary, cause, installer.Msg(resolved, "me_two_ways_forward"))
}

// Decision4GuidancePendingLang formats the localized fail-closed stop message
// for states where an email verification link is genuinely pending in the
// person's inbox.
func Decision4GuidancePendingLang(lang string, cause error, summary string) error {
	resolved := installer.ResolveLanguage(lang)
	return fmt.Errorf("%s (%w).\n%s", summary, cause, installer.Msg(resolved, "me_two_ways_forward_pending"))
}

func withServerGuidance(summary string, apiErr *APIError) string {
	if apiErr == nil || apiErr.UserGuidance == nil {
		return summary
	}
	extra := strings.TrimSpace(apiErr.PlanEntitlementGuidance())
	if extra == "" {
		return summary
	}
	return summary + "\n" + extra
}

// mapMeAPIError maps every kombify Me / Gateway error code truthfully to its
// typed sentinel error, localized explanation, server user_guidance (when
// supplied) and actionable next steps.
func mapMeAPIError(lang string, apiErr *APIError) error {
	if apiErr.IsPlanEntitlementRefusal() {
		return fmt.Errorf("kombify Me refused enrollment (me_ingress_plan_required):\n%s", apiErr.PlanEntitlementGuidance())
	}
	code := strings.ToLower(strings.TrimSpace(apiErr.Code))
	msg := strings.ToLower(strings.TrimSpace(apiErr.Message))

	switch code {
	case "invalid_signature":
		return Decision4GuidanceLang(lang, ErrInvalidSignature, withServerGuidance(installer.Msg(lang, "me_invalid_signature"), apiErr))
	case "invalid_nonce":
		return Decision4GuidanceLang(lang, ErrInvalidNonce, withServerGuidance(installer.Msg(lang, "me_invalid_nonce"), apiErr))
	case "nonce_expired":
		return Decision4GuidanceLang(lang, ErrNonceExpired, withServerGuidance(installer.Msg(lang, "me_nonce_expired"), apiErr))
	case "nonce_replayed":
		return Decision4GuidanceLang(lang, ErrNonceReplayed, withServerGuidance(installer.Msg(lang, "me_nonce_replayed"), apiErr))
	case "enrollment_cap_reached":
		return Decision4GuidanceLang(lang, ErrEnrollmentCapReached, withServerGuidance(installer.Msg(lang, "me_enrollment_cap_reached"), apiErr))
	case "enrollment_key_already_registered":
		return Decision4GuidanceLang(lang, ErrEnrollmentKeyAlreadyRegistered, withServerGuidance(installer.Msg(lang, "me_enrollment_key_already_registered"), apiErr))
	case "enrollment_key_revoked":
		return Decision4GuidanceLang(lang, ErrEnrollmentKeyRevoked, withServerGuidance(installer.Msg(lang, "me_enrollment_key_revoked"), apiErr))
	case "enrollment_base_bound":
		return Decision4GuidanceLang(lang, ErrEnrollmentBaseBound, withServerGuidance(installer.Msg(lang, "me_enrollment_base_bound"), apiErr))
	case "account_suspended":
		return Decision4GuidanceLang(lang, ErrAccountSuspended, withServerGuidance(installer.Msg(lang, "me_account_suspended"), apiErr))
	case "rate_limited":
		return Decision4GuidanceLang(lang, ErrRateLimited, withServerGuidance(installer.Msg(lang, "me_rate_limited"), apiErr))
	case "enrollment_pending_verification", "account_not_verified":
		return Decision4GuidancePendingLang(lang, ErrVerificationPending, withServerGuidance(installer.Msg(lang, "me_verification_pending"), apiErr))
	case "enrollment_expired", "verification_expired", "token_expired":
		return Decision4GuidanceLang(lang, ErrVerificationExpired, withServerGuidance(installer.Msg(lang, "me_verification_expired"), apiErr))
	case "quota_exceeded":
		return Decision4GuidanceLang(lang, ErrQuotaExceeded, withServerGuidance(installer.Msg(lang, "me_quota_exceeded", strings.TrimSpace(apiErr.Message)), apiErr))
	case "registration_identity_denied", "registration_identity_mismatch":
		return Decision4GuidanceLang(lang, apiErr, withServerGuidance(installer.Msg(lang, "me_identity_denied"), apiErr))
	case "registration_identity_unavailable":
		return Decision4GuidanceLang(lang, ErrRegistrationIdentityUnavailable, withServerGuidance(installer.Msg(lang, "me_identity_unavailable"), apiErr))
	case "delivery_failed", "provider_offline":
		return Decision4GuidanceLang(lang, apiErr, withServerGuidance(installer.Msg(lang, "me_verification_unavailable"), apiErr))
	}

	switch apiErr.Status {
	case http.StatusGone:
		return Decision4GuidanceLang(lang, ErrVerificationExpired, withServerGuidance(installer.Msg(lang, "me_verification_expired"), apiErr))
	case http.StatusTooManyRequests:
		if apiErr.IsQuotaExceeded() {
			return Decision4GuidanceLang(lang, ErrQuotaExceeded, withServerGuidance(installer.Msg(lang, "me_quota_exceeded", strings.TrimSpace(apiErr.Message)), apiErr))
		}
		return Decision4GuidanceLang(lang, ErrRateLimited, withServerGuidance(installer.Msg(lang, "me_rate_limited"), apiErr))
	case http.StatusForbidden:
		if strings.Contains(msg, "suspended") {
			return Decision4GuidanceLang(lang, ErrAccountSuspended, withServerGuidance(installer.Msg(lang, "me_account_suspended"), apiErr))
		}
		if strings.Contains(msg, "pending") {
			return Decision4GuidancePendingLang(lang, ErrVerificationPending, withServerGuidance(installer.Msg(lang, "me_verification_pending"), apiErr))
		}
		return Decision4GuidanceLang(lang, apiErr, withServerGuidance(installer.Msg(lang, "me_refused"), apiErr))
	case http.StatusBadGateway, http.StatusServiceUnavailable:
		return Decision4GuidanceLang(lang, apiErr, withServerGuidance(installer.Msg(lang, "me_verification_unavailable"), apiErr))
	default:
		return Decision4GuidanceLang(lang, apiErr, withServerGuidance(installer.Msg(lang, "me_refused"), apiErr))
	}
}
