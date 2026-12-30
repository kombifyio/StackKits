package nativehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"

	"github.com/kombifyio/stackkits/internal/appsetup"
)

var nextcloudAppPasswordPattern = regexp.MustCompile(`^[A-Za-z0-9]{40,128}$`)

// IssueAppPassword replaces the app passwords of that name on one account and
// returns the new one. It travels over the exec's stdout only.
func (h *StandaloneComposeNextcloud) IssueAppPassword(ctx context.Context, userID, name string) (string, error) {
	if err := h.RevokeAppPassword(ctx, userID, name); err != nil {
		return "", err
	}
	raw, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "user:auth-tokens:add", "--name="+name, "--no-interaction", "--", userID)
	if err != nil {
		return "", errors.New("Nextcloud issued no app password")
	}
	defer clear(raw)
	lines := bytes.Fields(raw)
	if len(lines) == 0 || !nextcloudAppPasswordPattern.Match(lines[len(lines)-1]) {
		return "", errors.New("Nextcloud returned no app password")
	}
	return string(lines[len(lines)-1]), nil
}

// RevokeAppPassword deletes every app password of that name on one account.
func (h *StandaloneComposeNextcloud) RevokeAppPassword(ctx context.Context, userID, name string) error {
	if userID != appsetup.NextcloudLocalOwner {
		if err := appsetup.ValidateNextcloudSubject(userID); err != nil {
			return err
		}
	}
	raw, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "user:auth-tokens:list", "--output=json", "--", userID)
	if err != nil {
		return errors.New("Nextcloud did not list the account's app passwords")
	}
	var tokens []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if json.Unmarshal(bytes.TrimSpace(raw), &tokens) != nil {
		return errors.New("Nextcloud listed the account's app passwords in an unexpected form")
	}
	for _, token := range tokens {
		if token.Name != name {
			continue
		}
		if _, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "user:auth-tokens:delete", "--", userID, strconv.FormatInt(token.ID, 10)); err != nil {
			return errors.New("Nextcloud did not delete the earlier app password")
		}
	}
	return nil
}
