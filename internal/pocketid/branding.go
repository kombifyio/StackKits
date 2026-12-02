package pocketid

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// ErrMaskedSecretConfiguration indicates that replaying a configuration would destroy a masked value.
var ErrMaskedSecretConfiguration = errors.New("pocketid: application configuration contains a masked value")

// ErrBrandingReadbackMismatch indicates that Pocket ID's stored branding fields
// differ from the expected BrandingConfiguration during VerifyBranding.
var ErrBrandingReadbackMismatch = errors.New("pocketid: branding readback mismatch")

// BrandingConfiguration selects the non-empty branding fields to update.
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

func refuseMaskedConfiguration(configuration map[string]string, replacedKey string) error {
	for key, value := range configuration {
		if key != replacedKey && value == "XXXXXXXXXX" {
			return fmt.Errorf("%w: %s", ErrMaskedSecretConfiguration, key)
		}
	}
	return nil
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
	if err := refuseMaskedConfiguration(current, ""); err != nil {
		return fmt.Errorf("configure branding: %w", err)
	}
	changed := false
	if name != "" && current["appName"] != name {
		current["appName"] = name
		changed = true
	}
	if accentColor != "" && current["accentColor"] != accentColor {
		current["accentColor"] = accentColor
		changed = true
	}
	if !changed {
		return nil
	}
	var saved []appConfigVariable
	if err := c.do(ctx, http.MethodPut, "/api/application-configuration", current, &saved); err != nil {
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
// appName or accentColor differs from branding.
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
	if (name != "" && actual["appName"] != name) || (accent != "" && actual["accentColor"] != accent) {
		return ErrBrandingReadbackMismatch
	}
	return nil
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
