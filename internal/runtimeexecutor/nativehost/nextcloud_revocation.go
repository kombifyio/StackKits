package nativehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/internal/appsetup"
)

// UserInfo reads `occ user:info --output=json -- <userID>` inside the admitted
// Nextcloud container. It returns found=false only when Nextcloud explicitly
// reports "User not found"; every other failure returns an error so callers
// fail closed.
func (h *StandaloneComposeNextcloud) UserInfo(ctx context.Context, userID string) (appsetup.NextcloudUserInfo, bool, error) {
	if err := appsetup.ValidateNextcloudSubject(userID); err != nil {
		return appsetup.NextcloudUserInfo{}, false, err
	}
	raw, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "user:info", "--output=json", "--", userID)
	if err != nil {
		if isNextcloudUserNotFound(err) {
			return appsetup.NextcloudUserInfo{}, false, nil
		}
		return appsetup.NextcloudUserInfo{}, false, fmt.Errorf("run Nextcloud occ user:info: %w", err)
	}
	var info appsetup.NextcloudUserInfo
	if err := json.Unmarshal(bytes.TrimSpace(raw), &info); err != nil {
		return appsetup.NextcloudUserInfo{}, false, errors.New("Nextcloud occ user:info returned invalid JSON")
	}
	return info, true, nil
}

// DisableUser runs `occ user:disable -- <userID>` inside the admitted
// Nextcloud container.
func (h *StandaloneComposeNextcloud) DisableUser(ctx context.Context, userID string) error {
	if err := appsetup.ValidateNextcloudSubject(userID); err != nil {
		return err
	}
	if _, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "user:disable", "--", userID); err != nil {
		return fmt.Errorf("run Nextcloud occ user:disable: %w", err)
	}
	return nil
}

func isNextcloudUserNotFound(err error) bool {
	if err == nil {
		return false
	}
	var procErr *standaloneComposeProcessError
	if errors.As(err, &procErr) {
		return strings.Contains(strings.ToLower(procErr.output), "user not found")
	}
	return strings.Contains(strings.ToLower(err.Error()), "user not found")
}
