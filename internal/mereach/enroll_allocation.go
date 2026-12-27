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

// AllocatedBase is the response of POST /subdomains/auto-register.
type AllocatedBase struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	FQDN   string `json:"fqdn"`
	Status string `json:"status"`
}

// NormalizeHomelabName shapes a workspace or stack name into a valid Me
// homelab_name component (lowercase letters, digits and hyphens, max 32 chars).
func NormalizeHomelabName(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	var out strings.Builder
	pendingDash := false
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if pendingDash && out.Len() > 0 {
				out.WriteByte('-')
			}
			pendingDash = false
			out.WriteRune(r)
			continue
		}
		if out.Len() > 0 {
			pendingDash = true
		}
	}
	name := strings.Trim(out.String(), "-")
	if len(name) > 32 {
		name = strings.TrimRight(name[:32], "-")
	}
	if name == "" {
		return "homelab"
	}
	return name
}

// AutoRegisterBase idempotently allocates the self-hosted base
// sh-<homelab_name>-<key_label>.<Zone> for the authenticated enrollment key.
// Me derives the label from the enrolled Ed25519 key (or legacy binding);
// device_fingerprint is never sent.
func (c Client) AutoRegisterBase(ctx context.Context, homelabName string) (AllocatedBase, error) {
	if err := validAPI(c.Registration.API); err != nil {
		return AllocatedBase{}, err
	}
	if !apiKey.MatchString(c.Registration.APIKey) {
		return AllocatedBase{}, errors.New("mereach: valid kbi_ key is required")
	}
	payload := map[string]string{
		"homelab_name": NormalizeHomelabName(homelabName),
		"kind":         "self-hosted",
	}
	endpoint := strings.TrimRight(c.Registration.API, "/") + "/subdomains/auto-register"
	var base AllocatedBase
	if err := doAPIJSON(ctx, c.HTTP, http.MethodPost, endpoint, c.Registration.APIKey, "", payload, &base); err != nil {
		return AllocatedBase{}, err
	}
	base.Name = strings.ToLower(strings.TrimSpace(base.Name))
	if !baseLabel.MatchString(base.Name) {
		return AllocatedBase{}, errors.New("mereach: kombify Me returned an invalid base label")
	}
	expectedFQDN := base.Name + "." + Zone
	if base.FQDN != "" && !strings.EqualFold(base.FQDN, expectedFQDN) {
		return AllocatedBase{}, errors.New("mereach: kombify Me returned an unexpected install zone")
	}
	base.FQDN = expectedFQDN
	return base, nil
}

func waitAndFinalize(ctx context.Context, workspace, apiRoot string, pending Registration, homelabName string, opts EnrollOptions, lang string, pollInterval, timeout time.Duration, freshAttempted bool) (EnrollResult, error) {
	if opts.NonInteractive || !opts.Wait {
		return EnrollResult{}, Decision4GuidancePendingLang(lang, ErrVerificationPending, installer.Msg(lang, "me_verification_pending"))
	}
	if opts.OnPending != nil {
		email := pending.Email
		if email == "" {
			email = opts.Email
		}
		opts.OnPending(email)
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	client := Client{Registration: pending, HTTP: opts.HTTP}
	for {
		select {
		case <-ctx.Done():
			return EnrollResult{}, Decision4GuidancePendingLang(lang, ErrVerificationTimeout, installer.Msg(lang, "me_verification_interrupted"))
		case <-deadline.C:
			return EnrollResult{}, Decision4GuidancePendingLang(lang, ErrVerificationTimeout, installer.Msg(lang, "me_verification_timeout"))
		case <-ticker.C:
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
					if apiErr.Status == http.StatusForbidden {
						return EnrollResult{}, mapMeAPIError(lang, apiErr)
					}
				}
				continue
			}
			switch profile.effectiveEnrollmentStatus() {
			case "active":
				if profile.Enrollment != nil && pending.Base == "" && baseLabel.MatchString(strings.ToLower(strings.TrimSpace(profile.Enrollment.BaseSubdomainName))) {
					pending.Base = strings.ToLower(strings.TrimSpace(profile.Enrollment.BaseSubdomainName))
				}
				return finalizeAllocation(ctx, workspace, pending, homelabName, lang, opts.HTTP, false)
			case "pending":
				continue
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
	}
}

func finalizeAllocation(ctx context.Context, workspace string, reg Registration, homelabName, lang string, httpClient *http.Client, reused bool) (EnrollResult, error) {
	client := Client{Registration: reg, HTTP: httpClient}
	if reg.Base == "" {
		base, err := client.AutoRegisterBase(ctx, homelabName)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				if apiErr.IsPlanEntitlementRefusal() {
					return EnrollResult{}, fmt.Errorf("kombify Me refused base allocation (me_ingress_plan_required):\n%s", apiErr.PlanEntitlementGuidance())
				}
				code := strings.ToLower(strings.TrimSpace(apiErr.Code))
				if code == "enrollment_pending_verification" || code == "enrollment_base_bound" || code == "account_suspended" || code == "enrollment_key_revoked" || code == "rate_limited" || apiErr.Status == http.StatusTooManyRequests || apiErr.IsQuotaExceeded() {
					return EnrollResult{}, mapMeAPIError(lang, apiErr)
				}
				if apiErr.Status == http.StatusConflict {
					return EnrollResult{}, Decision4GuidanceLang(lang, ErrBaseAddressTaken, withServerGuidance(installer.Msg(lang, "me_base_address_taken"), apiErr))
				}
			}
			return EnrollResult{}, Decision4GuidanceLang(lang, err, installer.Msg(lang, "me_allocation_failed"))
		}
		reg.Base = base.Name
	} else {
		view, err := client.Tunnel(ctx)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) && apiErr.IsPlanEntitlementRefusal() {
				return EnrollResult{}, fmt.Errorf("kombify Me refused tunnel access (me_ingress_plan_required):\n%s", apiErr.PlanEntitlementGuidance())
			}
			return EnrollResult{}, Decision4GuidanceLang(lang, err, installer.Msg(lang, "me_confirm_base_failed"))
		}
		if view.Base != reg.Base {
			return EnrollResult{}, errors.New("mereach: kombify Me returned a different base than the saved registration")
		}
	}
	reg.Status = StatusActive
	if err := SaveRegistration(workspace, reg); err != nil {
		return EnrollResult{}, fmt.Errorf("mereach: save active registration in Owner custody: %w", err)
	}
	return EnrollResult{
		Domain:       reg.Base + "." + Zone,
		Registration: reg,
		Reused:       reused,
	}, nil
}
