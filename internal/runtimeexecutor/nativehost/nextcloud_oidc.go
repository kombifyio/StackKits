package nativehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/kombifyio/stackkits/internal/appsetup"
)

// Check the trust path as the same non-root identity that initiates login.
func (h *StandaloneComposeNextcloud) HasCABundle(ctx context.Context, path string) error {
	if path != appsetup.NextcloudOIDCCABundlePath {
		return errors.New("Nextcloud CA bundle path differs from the governed mount target")
	}
	if _, err := h.execWWWData(ctx, nil, "test", "-r", path, "-a", "-s", path); err != nil {
		return errors.New("mounted home CA bundle is missing or unreadable by www-data")
	}
	return nil
}

// InstallOIDCAppArchive validates the pinned oidc_login release tarball in
// memory, streams it over stdin into /var/www/html/custom_apps as www-data,
// and enables the oidc_login app.
func (h *StandaloneComposeNextcloud) InstallOIDCAppArchive(ctx context.Context, archive []byte) error {
	if err := appsetup.ValidateNextcloudOIDCArchive(archive); err != nil {
		return err
	}
	if _, err := h.execWWWData(ctx, bytes.NewReader(archive), "tar", "-xzf", "-", "-C", "/var/www/html/custom_apps"); err != nil {
		return fmt.Errorf("extract pinned oidc_login app into Nextcloud custom_apps: %w", err)
	}
	return h.EnableOIDCApp(ctx)
}

// EnableOIDCApp runs `occ app:enable oidc_login`.
func (h *StandaloneComposeNextcloud) EnableOIDCApp(ctx context.Context) error {
	if _, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "app:enable", appsetup.NextcloudOIDCAppID); err != nil {
		return fmt.Errorf("enable Nextcloud %s app: %w", appsetup.NextcloudOIDCAppID, err)
	}
	return nil
}

// No credential value is ever requested from occ. The caller supplies only
// governed public keys or the flag that suppresses a value in support exports.
func (h *StandaloneComposeNextcloud) publicOIDCSetting(ctx context.Context, key string, path ...string) (any, error) {
	args := []string{"php", "/var/www/html/occ", "config:system:get", "--default-value=", "--output=json", key}
	raw, err := h.execWWWData(ctx, nil, append(args, path...)...)
	if err != nil {
		return nil, errors.New("could not read a public Nextcloud OIDC setting")
	}
	var value any
	if json.Unmarshal(bytes.TrimSpace(raw), &value) != nil {
		return nil, errors.New("invalid Nextcloud OIDC setting readback")
	}
	return value, nil
}

func (h *StandaloneComposeNextcloud) CheckOIDCProvider(ctx context.Context, issuer string) error {
	required := map[string]string{
		"oidc_login_provider_url": issuer,
		"oidc_login_client_id":    appsetup.NextcloudOIDCClientID,
	}
	for _, key := range slices.Sorted(maps.Keys(required)) {
		value, err := h.publicOIDCSetting(ctx, key)
		if err != nil {
			return err
		}
		if value != "" && value != required[key] {
			return errors.New("preserve the existing Nextcloud OpenID Connect provider until its account links have been migrated")
		}
	}
	return nil
}

// ConfigureOIDC sends one bounded import over stdin. Protect the client secret
// in Nextcloud's own filtered configuration before it can enter a support export.
func (h *StandaloneComposeNextcloud) ConfigureOIDC(ctx context.Context, issuer string, clientSecret []byte) error {
	if err := h.CheckOIDCProvider(ctx, issuer); err != nil {
		return err
	}
	if _, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "config:system:set", "config_extra_sensitive_values", "oidc_login_client_secret", "--type=boolean", "--value=true"); err != nil {
		return errors.New("cannot protect the OIDC client in Nextcloud configuration exports")
	}
	masked, err := h.publicOIDCSetting(ctx, "config_extra_sensitive_values", "oidc_login_client_secret")
	if err != nil || masked != true {
		return errors.New("Nextcloud has not confirmed the OIDC export protection")
	}
	// Pocket ID owns the stable subject, name and email. No group, privileged
	// role, external storage or home path is imported from identity claims.
	public := map[string]any{
		"oidc_login_provider_url":            issuer,
		"oidc_login_client_id":               appsetup.NextcloudOIDCClientID,
		"oidc_login_button_text":             appsetup.NextcloudOIDCLoginLabel,
		"oidc_login_scope":                   appsetup.NextcloudOIDCScope,
		"oidc_login_code_challenge_method":   "S256",
		"oidc_login_tls_verify":              true,
		"oidc_login_disable_registration":    false,
		"oidc_login_auto_redirect":           false,
		"oidc_login_hide_password_form":      false,
		"oidc_login_password_authentication": false,
		"oidc_login_proxy_ldap":              false,
		"oidc_login_use_external_storage":    false,
		"oidc_login_update_avatar":           false,
		"oidc_login_attributes": map[string]any{
			"id": "sub", "name": "name", "mail": "email", "home": "", "groups": "", "quota": "", "photoURL": "", "birthdate": "",
		},
	}
	public["oidc_login_client_secret"] = string(clientSecret)
	payload, err := json.Marshal(map[string]any{"system": public})
	delete(public, "oidc_login_client_secret")
	if err != nil {
		return errors.New("cannot encode Nextcloud OIDC settings")
	}
	defer clear(payload)
	if _, err := h.execWWWData(ctx, bytes.NewReader(payload), "php", "/var/www/html/occ", "config:import"); err != nil {
		return errors.New("Nextcloud rejected the OIDC system settings")
	}
	for _, key := range slices.Sorted(maps.Keys(public)) {
		got, err := h.publicOIDCSetting(ctx, key)
		if err != nil || !reflect.DeepEqual(got, public[key]) {
			return fmt.Errorf("Nextcloud OIDC setting %s did not match the requested value", key)
		}
	}
	return nil
}
