package appsetup

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var nextcloudSubjectPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@-]{0,127}$`)

// NextcloudUserInfo is the non-secret user readback from
// `occ user:info --output=json -- <user_id>`.
type NextcloudUserInfo struct {
	UserID  string   `json:"user_id"`
	Enabled bool     `json:"enabled"`
	Groups  []string `json:"groups"`
}

// NextcloudUserHost is the closed Nextcloud user-revocation boundary owned by
// the standalone Compose executor; it exposes no arbitrary shell or occ call.
type NextcloudUserHost interface {
	Status(context.Context) (NextcloudStatus, error)
	UserInfo(ctx context.Context, userID string) (NextcloudUserInfo, bool, error)
	DisableUser(ctx context.Context, userID string) error
}

// NextcloudUserRevocationResult records what Nextcloud user revocation did
// without carrying credentials, filenames or display names.
type NextcloudUserRevocationResult struct {
	Present         bool
	AlreadyDisabled bool
	Disabled        bool
}

// ValidateNextcloudSubject checks that subject is a safe, non-privileged
// Nextcloud user identifier mapped from Pocket ID `sub` via oidc_login.
func ValidateNextcloudSubject(subject string) error {
	trimmed := strings.TrimSpace(subject)
	if trimmed == "" || trimmed != subject || !nextcloudSubjectPattern.MatchString(trimmed) {
		return errors.New("Nextcloud user revocation requires a valid Pocket ID subject")
	}
	lower := strings.ToLower(trimmed)
	if lower == "owner" || lower == "admin" {
		return errors.New("refusing to disable a privileged Nextcloud account")
	}
	return nil
}

// RevokeNextcloudUser disables the Nextcloud user mapped to the removed
// Pocket ID subject and verifies via readback that the account is disabled.
// Disabling the user ends active Nextcloud web, OCS, WebDAV and token sessions
// without deleting company files owned by that user. It fails closed if
// Nextcloud is unavailable, in maintenance, refuses occ, or if the account
// belongs to the Nextcloud admin group.
func RevokeNextcloudUser(ctx context.Context, host NextcloudUserHost, subject string) (NextcloudUserRevocationResult, error) {
	if ctx == nil || host == nil {
		return NextcloudUserRevocationResult{}, errors.New("Nextcloud user revocation requires a bounded context and admitted host")
	}
	if err := ValidateNextcloudSubject(subject); err != nil {
		return NextcloudUserRevocationResult{}, err
	}
	status, err := host.Status(ctx)
	if err != nil {
		return NextcloudUserRevocationResult{}, fmt.Errorf("verify Nextcloud readiness before revoking user: %w", err)
	}
	if !status.Installed || status.Maintenance || status.NeedsDBUpgrade {
		return NextcloudUserRevocationResult{}, errors.New("Nextcloud is not ready to revoke user sessions; ensure it is installed and out of maintenance before retrying")
	}

	info, found, err := host.UserInfo(ctx, subject)
	if err != nil {
		return NextcloudUserRevocationResult{}, fmt.Errorf("inspect Nextcloud user before revocation: %w", err)
	}
	if !found {
		return NextcloudUserRevocationResult{Present: false}, nil
	}
	if strings.TrimSpace(info.UserID) != subject {
		return NextcloudUserRevocationResult{}, errors.New("Nextcloud returned an unexpected user record during revocation")
	}
	for _, group := range info.Groups {
		if strings.EqualFold(strings.TrimSpace(group), "admin") {
			return NextcloudUserRevocationResult{}, errors.New("refusing to disable a Nextcloud administrator account")
		}
	}
	if !info.Enabled {
		return NextcloudUserRevocationResult{Present: true, AlreadyDisabled: true, Disabled: true}, nil
	}

	if err := host.DisableUser(ctx, subject); err != nil {
		return NextcloudUserRevocationResult{}, fmt.Errorf("disable Nextcloud user: %w", err)
	}

	after, afterFound, err := host.UserInfo(ctx, subject)
	if err != nil {
		return NextcloudUserRevocationResult{}, fmt.Errorf("verify Nextcloud user disabled state: %w", err)
	}
	if !afterFound || strings.TrimSpace(after.UserID) != subject || after.Enabled {
		return NextcloudUserRevocationResult{}, errors.New("Nextcloud did not confirm the user account is disabled")
	}
	return NextcloudUserRevocationResult{Present: true, Disabled: true}, nil
}
