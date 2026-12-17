package pocketid

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// ErrMaskedSecretConfiguration indicates that a field Pocket ID does not treat
// as a secret carries its mask, so replaying the document would store the
// placeholder as the value.
var ErrMaskedSecretConfiguration = errors.New("pocketid: application configuration masks a field it does not treat as a secret")

// redactedApplicationConfigValue is the placeholder Pocket ID v3.0.0 returns for
// every non-empty configuration value whose model field carries
// `sensitive:"true"` (backend/internal/appconfig/model.go: redactedValue). It
// appears both on GET and on the PUT response, and it is the only evidence the
// API gives that a secret is stored.
const redactedApplicationConfigValue = "XXXXXXXXXX"

// sensitiveApplicationConfigKeys mirrors the Pocket ID v3.0.0 AppConfigModel
// fields tagged `sensitive:"true"`. UpdateAppConfig drops a change to one of
// them when the request carries the mask ("redacted" in the pinned service), so
// a full-document replay preserves the stored credential instead of overwriting
// it with the placeholder.
var sensitiveApplicationConfigKeys = []string{"smtpPassword", "ldapBindPassword"}

// storedSecretReadback returns the value Pocket ID is required to answer for a
// secret that holds material: the mask, never the plaintext. An empty secret
// reads back empty. The pinned release encrypts these values with
// ENCRYPTION_KEY and never returns them again, so the mask is the whole of the
// readback evidence.
func storedSecretReadback(secret string) string {
	if secret == "" {
		return ""
	}
	return redactedApplicationConfigValue
}

// refuseUnexpectedMask fails closed when a field Pocket ID does not tag
// sensitive carries the mask. Every other masked field is safe to replay: the
// server skips it on PUT and keeps the stored secret. This one would otherwise
// be written as the literal placeholder.
func refuseUnexpectedMask(configuration map[string]string) error {
	for key, value := range configuration {
		if value == redactedApplicationConfigValue && !sensitiveApplicationConfigKey(key) {
			return fmt.Errorf("%w: %s", ErrMaskedSecretConfiguration, key)
		}
	}
	return nil
}

// sensitiveApplicationConfigKey reports whether Pocket ID answers this key as a
// secret.
func sensitiveApplicationConfigKey(key string) bool {
	return slices.Contains(sensitiveApplicationConfigKeys, key)
}

// ErrBrandingReadbackMismatch indicates that Pocket ID's stored branding fields
// differ from the expected BrandingConfiguration during VerifyBranding.
var ErrBrandingReadbackMismatch = errors.New("pocketid: branding readback mismatch")

// BrandingConfiguration selects the non-empty branding fields to update.
// AccentColor is written into v3's appearance document as its `primary` color,
// the one color both light and dark mode derive their palette from.
type BrandingConfiguration struct {
	AppName     string
	AccentColor string
}

type configWriteGate struct {
	sem chan struct{}
}

func newConfigWriteGate() *configWriteGate {
	return &configWriteGate{sem: make(chan struct{}, 1)}
}

// fallbackConfigWriteGate serializes callers that construct a zero-value &Client{}
// literal instead of NewClient without embedding a non-copyable sync primitive
// in Client.
var fallbackConfigWriteGate = newConfigWriteGate()

var brandingColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func (c *Client) lockConfiguration(ctx context.Context) (func(), error) {
	gate := c.writeGate
	if gate == nil {
		gate = fallbackConfigWriteGate
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case gate.sem <- struct{}{}:
	}
	release := func() { <-gate.sem }
	handedOff := false
	defer func() {
		if !handedOff {
			release()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.AuthorityLock == nil {
		handedOff = true
		return release, nil
	}
	unlock, err := c.AuthorityLock(ctx)
	if err != nil {
		return nil, err
	}
	if unlock == nil {
		return nil, errors.New("pocketid: authority lock returned no unlock function")
	}
	handedOff = true
	return func() { defer release(); unlock() }, nil
}

func disallowedAppNameRune(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
}

func validateBrandingConfiguration(branding BrandingConfiguration) (name, accentColor string, err error) {
	if !utf8.ValidString(branding.AppName) || strings.IndexFunc(branding.AppName, disallowedAppNameRune) >= 0 {
		return "", "", errors.New("configure branding: invalid app name")
	}
	name = norm.NFC.String(strings.TrimSpace(branding.AppName))
	if (branding.AppName != "" && name == "") || utf8.RuneCountInString(name) > 30 {
		return "", "", errors.New("configure branding: invalid app name")
	}
	if branding.AccentColor != "" && !brandingColor.MatchString(branding.AccentColor) {
		return "", "", errors.New("configure branding: invalid accent color")
	}
	if name == "" && branding.AccentColor == "" {
		return "", "", errors.New("configure branding: at least one field is required")
	}
	return name, branding.AccentColor, nil
}

// ConfigureBranding preserves all other pinned application configuration fields.
// It replays the whole document, masked secrets included: Pocket ID keeps a
// stored smtpPassword or ldapBindPassword when the value it is sent is the mask,
// so a branding change never overwrites a configured mail or directory
// credential, and the masked value reads back unchanged.
func (c *Client) ConfigureBranding(ctx context.Context, branding BrandingConfiguration) error {
	name, accentColor, err := validateBrandingConfiguration(branding)
	if err != nil {
		return err
	}
	unlock, err := c.lockConfiguration(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	current, err := c.readApplicationConfiguration(ctx)
	if err != nil {
		return err
	}
	if err := refuseUnexpectedMask(current); err != nil {
		return fmt.Errorf("configure branding: %w", err)
	}
	changed := false
	if name != "" && current["appName"] != name {
		current["appName"] = name
		changed = true
	}
	if accentColor != "" {
		appearance, err := withAppearancePrimary(current["appearance"], accentColor)
		if err != nil {
			return fmt.Errorf("configure branding: %w", err)
		}
		if current["appearance"] != appearance {
			current["appearance"] = appearance
			changed = true
		}
	}
	if !changed {
		return nil
	}
	var saved []appConfigVariable
	if err := c.do(ctx, http.MethodPut, "/api/admin/application-configuration", current, &saved); err != nil {
		return fmt.Errorf("configure branding: %w", err)
	}
	if err := verifyBrandingConfiguration(saved, current); err != nil {
		return err
	}
	readback, err := c.readApplicationConfiguration(ctx)
	if err != nil {
		return err
	}
	return verifyBrandingConfigurationMap(readback, current)
}

// VerifyBranding reads Pocket ID's pinned application configuration under the
// configuration lock and returns ErrBrandingReadbackMismatch when the effective
// appName or primary appearance color differs from branding.
func (c *Client) VerifyBranding(ctx context.Context, branding BrandingConfiguration) error {
	name, accent, err := validateBrandingConfiguration(branding)
	if err != nil {
		return err
	}
	unlock, err := c.lockConfiguration(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	actual, err := c.readApplicationConfiguration(ctx)
	if err != nil {
		return err
	}
	if name != "" && actual["appName"] != name {
		return ErrBrandingReadbackMismatch
	}
	if accent != "" {
		primary, err := appearancePrimary(actual["appearance"])
		if err != nil || primary != accent {
			return ErrBrandingReadbackMismatch
		}
	}
	return nil
}

// appearancePrimary returns the `primary` color of the appearance document, or
// "" when the document does not set one.
func appearancePrimary(document string) (string, error) {
	fields, err := appearanceFields(document)
	if err != nil {
		return "", err
	}
	raw, ok := fields["primary"]
	if !ok || string(raw) == "null" {
		return "", nil
	}
	var color string
	if err := json.Unmarshal(raw, &color); err != nil {
		return "", errors.New("configure branding: appearance primary is not a color string")
	}
	return color, nil
}

// withAppearancePrimary returns the appearance document with its `primary`
// color replaced, keeping every other appearance field the owner set. Pocket ID
// fills the fields a stored document leaves out with its own defaults.
func withAppearancePrimary(document, color string) (string, error) {
	fields, err := appearanceFields(document)
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(color)
	if err != nil {
		return "", errors.New("configure branding: appearance primary is not encodable")
	}
	fields["primary"] = encoded
	merged, err := json.Marshal(fields)
	if err != nil {
		return "", errors.New("configure branding: appearance document is not encodable")
	}
	return string(merged), nil
}

func appearanceFields(document string) (map[string]json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	if strings.TrimSpace(document) == "" {
		return fields, nil
	}
	if err := json.Unmarshal([]byte(document), &fields); err != nil || fields == nil {
		return nil, errors.New("configure branding: appearance is not a JSON object")
	}
	return fields, nil
}

func verifyBrandingConfiguration(variables []appConfigVariable, expected map[string]string) error {
	actual := make(map[string]string, len(variables))
	for _, variable := range variables {
		if _, duplicate := actual[variable.Key]; duplicate {
			return errors.New("configure branding: duplicate response key")
		}
		actual[variable.Key] = variable.Value
	}
	return verifyBrandingConfigurationMap(actual, expected)
}

func verifyBrandingConfigurationMap(actual, expected map[string]string) error {
	if len(actual) != len(expected) {
		return errors.New("configure branding: response field set differs")
	}
	for key, value := range expected {
		if actualValue, ok := actual[key]; !ok || actualValue != value {
			return fmt.Errorf("configure branding: response differs at %s", key)
		}
	}
	return nil
}
