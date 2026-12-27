package mereach

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/installer"
)

func isExpiredOrRevokedAPIError(apiErr *APIError) (expired bool, revoked bool) {
	if apiErr == nil {
		return false, false
	}
	code := strings.ToLower(strings.TrimSpace(apiErr.Code))
	if code == "enrollment_key_revoked" {
		return false, true
	}
	if code == "enrollment_expired" || code == "verification_expired" || code == "token_expired" {
		return true, false
	}
	if apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusGone {
		return true, false
	}
	return false, false
}

func resetAndRestartOrFail(ctx context.Context, workspace, apiRoot, fallbackEmail, homelabName string, opts EnrollOptions, lang string, pollInterval, timeout time.Duration, freshAttempted bool, sentinel error, msgKey string, apiErr *APIError) (EnrollResult, error) {
	_ = RemoveRegistration(workspace)
	if !opts.NonInteractive && !freshAttempted {
		email := strings.TrimSpace(opts.Email)
		if email == "" {
			email = strings.TrimSpace(fallbackEmail)
		}
		if email != "" && strings.Contains(email, "@") {
			return startFreshEnrollment(ctx, workspace, apiRoot, email, homelabName, opts, lang, pollInterval, timeout, true)
		}
	}
	return EnrollResult{}, Decision4GuidanceLang(lang, sentinel, withServerGuidance(installer.Msg(lang, msgKey), apiErr))
}

func verifyExistingRegistration(ctx context.Context, workspace, apiRoot string, reg Registration, homelabName string, opts EnrollOptions, lang string, pollInterval, timeout time.Duration, freshAttempted bool) (EnrollResult, error) {
	if reg.HomelabName != "" {
		homelabName = reg.HomelabName
	}
	client := Client{Registration: reg, HTTP: opts.HTTP}
	view, err := client.Tunnel(ctx)
	if err == nil {
		if view.Base != reg.Base {
			return EnrollResult{}, errors.New("mereach: kombify Me returned a different base than the saved registration")
		}
		return EnrollResult{Domain: reg.Base + "." + Zone, Registration: reg, Reused: true}, nil
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		code := strings.ToLower(strings.TrimSpace(apiErr.Code))
		if apiErr.Status == http.StatusForbidden && (code == "enrollment_pending_verification" || code == "account_not_verified") {
			pending := reg
			pending.Status = StatusPendingVerification
			if opts.NonInteractive || !opts.Wait {
				return EnrollResult{}, Decision4GuidancePendingLang(lang, ErrVerificationPending, installer.Msg(lang, "me_verification_pending"))
			}
			return refreshAndWaitPending(ctx, workspace, apiRoot, pending, homelabName, opts, lang, pollInterval, timeout, freshAttempted)
		}
		if apiErr.IsPlanEntitlementRefusal() {
			return EnrollResult{}, fmt.Errorf("kombify Me refused tunnel access (me_ingress_plan_required):\n%s", apiErr.PlanEntitlementGuidance())
		}
		if expired, revoked := isExpiredOrRevokedAPIError(apiErr); expired || revoked {
			// For an already-active registration, a bare 401 means the enrollment key
			// was revoked or rejected (not an expired verification link). Do not delete
			// local custody on an unattended non-interactive 401.
			isActiveKey401 := apiErr.Status == http.StatusUnauthorized && strings.TrimSpace(apiErr.Code) == ""
			if revoked || isActiveKey401 {
				if opts.NonInteractive {
					return EnrollResult{}, Decision4GuidanceLang(lang, ErrEnrollmentKeyRevoked, withServerGuidance(installer.Msg(lang, "me_enrollment_key_revoked"), apiErr))
				}
				return resetAndRestartOrFail(ctx, workspace, apiRoot, reg.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrEnrollmentKeyRevoked, "me_enrollment_key_revoked", apiErr)
			}
			return resetAndRestartOrFail(ctx, workspace, apiRoot, reg.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrVerificationExpired, "me_verification_expired", apiErr)
		}
		if code == "account_suspended" {
			return EnrollResult{}, mapMeAPIError(lang, apiErr)
		}
		return EnrollResult{}, Decision4GuidanceLang(lang, apiErr, installer.Msg(lang, "me_verify_saved_failed"))
	}
	return EnrollResult{}, Decision4GuidanceLang(lang, ErrMeUnreachable, installer.Msg(lang, "me_verify_saved_unreachable"))
}

func resumePendingRegistration(ctx context.Context, workspace, apiRoot string, pending Registration, homelabName string, opts EnrollOptions, lang string, pollInterval, timeout time.Duration, freshAttempted bool) (EnrollResult, error) {
	if pending.HomelabName != "" {
		homelabName = pending.HomelabName
	}
	if strings.TrimSpace(pending.API) != "" {
		apiRoot = strings.TrimRight(strings.TrimSpace(pending.API), "/")
	}
	client := Client{Registration: pending, HTTP: opts.HTTP}
	profile, err := client.AccountStatus(ctx)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			if expired, revoked := isExpiredOrRevokedAPIError(apiErr); expired || revoked {
				if revoked {
					return resetAndRestartOrFail(ctx, workspace, apiRoot, pending.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrEnrollmentKeyRevoked, "me_enrollment_key_revoked", apiErr)
				}
				return resetAndRestartOrFail(ctx, workspace, apiRoot, pending.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrVerificationExpired, "me_verification_expired", apiErr)
			}
			return EnrollResult{}, mapMeAPIError(lang, apiErr)
		}
		return EnrollResult{}, Decision4GuidanceLang(lang, err, installer.Msg(lang, "me_check_status_failed"))
	}
	return handleProfileState(ctx, workspace, apiRoot, pending, homelabName, profile, opts, lang, pollInterval, timeout, true, freshAttempted)
}

func handleProfileState(ctx context.Context, workspace, apiRoot string, pending Registration, homelabName string, profile AccountProfile, opts EnrollOptions, lang string, pollInterval, timeout time.Duration, reused, freshAttempted bool) (EnrollResult, error) {
	if pending.Email == "" && strings.TrimSpace(profile.Email) != "" {
		pending.Email = strings.ToLower(strings.TrimSpace(profile.Email))
	}
	if profile.Enrollment != nil {
		if pending.EnrollmentID == "" && strings.TrimSpace(profile.Enrollment.ID) != "" {
			pending.EnrollmentID = strings.TrimSpace(profile.Enrollment.ID)
		}
		if pending.KeyLabel == "" && strings.TrimSpace(profile.Enrollment.KeyLabel) != "" {
			pending.KeyLabel = strings.TrimSpace(profile.Enrollment.KeyLabel)
		}
		if pending.Base == "" && baseLabel.MatchString(strings.ToLower(strings.TrimSpace(profile.Enrollment.BaseSubdomainName))) {
			pending.Base = strings.ToLower(strings.TrimSpace(profile.Enrollment.BaseSubdomainName))
		}
	}
	switch profile.effectiveEnrollmentStatus() {
	case "active":
		return finalizeAllocation(ctx, workspace, pending, homelabName, lang, opts.HTTP, reused)
	case "pending":
		if opts.NonInteractive || !opts.Wait {
			return EnrollResult{}, Decision4GuidancePendingLang(lang, ErrVerificationPending, installer.Msg(lang, "me_verification_pending"))
		}
		return refreshAndWaitPending(ctx, workspace, apiRoot, pending, homelabName, opts, lang, pollInterval, timeout, freshAttempted)
	case "suspended":
		return EnrollResult{}, Decision4GuidanceLang(lang, ErrAccountSuspended, installer.Msg(lang, "me_account_suspended"))
	case "revoked":
		return resetAndRestartOrFail(ctx, workspace, apiRoot, pending.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrEnrollmentKeyRevoked, "me_enrollment_key_revoked", nil)
	case "expired":
		return resetAndRestartOrFail(ctx, workspace, apiRoot, pending.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrVerificationExpired, "me_verification_expired", nil)
	default:
		return EnrollResult{}, Decision4GuidanceLang(lang, fmt.Errorf("enrollment status %q", profile.effectiveEnrollmentStatus()), installer.Msg(lang, "me_not_active"))
	}
}

// refreshAndWaitPending re-signs a fresh challenge with the stored Ed25519 key
// and repeats POST /auth/register on resume so a lost or missed verification
// mail is refreshed without requiring any manual command.
func refreshAndWaitPending(ctx context.Context, workspace, apiRoot string, pending Registration, homelabName string, opts EnrollOptions, lang string, pollInterval, timeout time.Duration, freshAttempted bool) (EnrollResult, error) {
	if strings.TrimSpace(pending.API) != "" {
		apiRoot = strings.TrimRight(strings.TrimSpace(pending.API), "/")
	}
	storedEmail := strings.ToLower(strings.TrimSpace(pending.Email))
	requestedEmail := strings.ToLower(strings.TrimSpace(opts.Email))
	if !opts.NonInteractive && !freshAttempted && requestedEmail != "" && strings.Contains(requestedEmail, "@") && storedEmail != "" && requestedEmail != storedEmail {
		// The person supplied a corrected email on re-run: self-revoke the old
		// pending enrollment best-effort at kombify Me, clear local custody, and
		// start a fresh enrollment to the corrected address.
		revokeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, _ = (Client{Registration: pending, HTTP: opts.HTTP}).RevokeEnrollment(revokeCtx)
		cancel()
		_ = RemoveRegistration(workspace)
		return startFreshEnrollment(ctx, workspace, apiRoot, requestedEmail, homelabName, opts, lang, pollInterval, timeout, true)
	}
	email := storedEmail
	if email == "" {
		email = requestedEmail
	}
	if pending.PublicKey != "" {
		privKey, keyErr := loadEnrollmentPrivateKey(workspace)
		if keyErr != nil || email == "" || !strings.Contains(email, "@") {
			// Custody key missing/unreadable for a pending key-bound enrollment:
			// remove stale registration and start fresh in the same interactive run.
			return resetAndRestartOrFail(ctx, workspace, apiRoot, email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrVerificationExpired, "me_verification_expired", nil)
		}
		challenge, err := RequestChallenge(ctx, apiRoot, challengePurposeEnrol, lang, opts.HTTP)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				if apiErr.Status == http.StatusTooManyRequests {
					// A valid verification mail was already sent recently; continue
					// waiting for confirmation instead of failing the run.
					return waitAndFinalize(ctx, workspace, apiRoot, pending, homelabName, opts, lang, pollInterval, timeout, freshAttempted)
				}
				return EnrollResult{}, mapMeAPIError(lang, apiErr)
			}
			return EnrollResult{}, Decision4GuidanceLang(lang, err, installer.Msg(lang, "me_unreachable"))
		}
		sigB64, err := SignEnrollmentChallenge(email, pending.PublicKey, challenge.Nonce, privKey)
		if err != nil {
			return EnrollResult{}, err
		}
		regResp, err := RegisterEnrollment(ctx, apiRoot, email, pending.PublicKey, challenge.Nonce, sigB64, lang, opts.HTTP)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				if expired, revoked := isExpiredOrRevokedAPIError(apiErr); expired || revoked {
					if revoked {
						return resetAndRestartOrFail(ctx, workspace, apiRoot, email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrEnrollmentKeyRevoked, "me_enrollment_key_revoked", apiErr)
					}
					return resetAndRestartOrFail(ctx, workspace, apiRoot, email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrVerificationExpired, "me_verification_expired", apiErr)
				}
				code := strings.ToLower(strings.TrimSpace(apiErr.Code))
				if code == "enrollment_key_already_registered" {
					// The person may have clicked the link between AccountStatus and RegisterEnrollment.
					profile, statusErr := (Client{Registration: pending, HTTP: opts.HTTP}).AccountStatus(ctx)
					if statusErr == nil && profile.effectiveEnrollmentStatus() == "active" {
						return finalizeAllocation(ctx, workspace, pending, homelabName, lang, opts.HTTP, true)
					}
				}
				if apiErr.Status == http.StatusTooManyRequests {
					// A valid verification mail was already sent recently; continue
					// waiting for confirmation instead of failing the run.
					return waitAndFinalize(ctx, workspace, apiRoot, pending, homelabName, opts, lang, pollInterval, timeout, freshAttempted)
				}
				return EnrollResult{}, mapMeAPIError(lang, apiErr)
			}
			return EnrollResult{}, Decision4GuidanceLang(lang, err, installer.Msg(lang, "me_unreachable"))
		}
		// If Me returned 201 with a fresh key (for instance if the old pending row
		// expired between AccountStatus and RegisterEnrollment), persist it.
		if apiKey.MatchString(regResp.APIKey) {
			pending.APIKey = regResp.APIKey
			if strings.TrimSpace(regResp.UserID) != "" {
				pending.UserID = strings.TrimSpace(regResp.UserID)
			}
			if strings.TrimSpace(regResp.EnrollmentID) != "" {
				pending.EnrollmentID = strings.TrimSpace(regResp.EnrollmentID)
			}
			if strings.TrimSpace(regResp.KeyLabel) != "" {
				pending.KeyLabel = strings.TrimSpace(regResp.KeyLabel)
			}
			if err := SavePendingRegistration(workspace, pending); err != nil {
				return EnrollResult{}, fmt.Errorf("mereach: update pending registration in Owner custody: %w", err)
			}
		}
		enrollmentActive := strings.EqualFold(strings.TrimSpace(regResp.EnrollmentStatus), StatusActive) ||
			(strings.TrimSpace(regResp.EnrollmentStatus) == "" && strings.EqualFold(strings.TrimSpace(regResp.Status), StatusActive))
		if enrollmentActive {
			return finalizeAllocation(ctx, workspace, pending, homelabName, lang, opts.HTTP, false)
		}
	}
	return waitAndFinalize(ctx, workspace, apiRoot, pending, homelabName, opts, lang, pollInterval, timeout, freshAttempted)
}
