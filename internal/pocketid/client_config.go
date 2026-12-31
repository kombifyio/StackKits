package pocketid

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
)

// SMTPConfiguration is the owner-approved PocketID delivery configuration
// used for email verification. StackKits deliberately does not expose
// PocketID's plaintext or skip-verification modes.
type SMTPConfiguration struct {
	Host     string
	Port     int
	From     string
	User     string
	Password string
	TLS      string
}

// emailVerificationRequired is the v3 application-configuration value that
// holds back an account without a verified address until it confirms the
// mailed token. Admins and accounts without an email are never held back.
const emailVerificationRequired = "required"

type appConfigVariable struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// applicationConfigKeys is the full replacement document of the admin API
// (GET/PUT /api/admin/application-configuration): the complete AppConfigModel
// field set, in source order, which v3.0.0 and v3.5.0 share.
// Requiring every key prevents a partial or masked read from resetting
// unrelated identity settings on PUT.
var applicationConfigKeys = []string{
	"appName", "sessionDuration", "homePageUrl", "emailsVerified", "appearance",
	"allowOwnAccountEdit", "allowUserSignups", "signupDefaultUserGroupIDs", "signupDefaultCustomClaims",
	"requireUserEmail", "smtpEnabled", "smtpHost", "smtpPort", "smtpFrom", "smtpUser", "smtpPassword",
	"smtpTls", "smtpSkipCertVerify", "emailVerification", "ldapEnabled", "ldapUrl", "ldapBindDn",
	"ldapBindPassword", "ldapBase", "ldapUserSearchFilter", "ldapUserGroupSearchFilter", "ldapSkipCertVerify",
	"ldapAttributeUserUniqueIdentifier", "ldapAttributeUserUsername", "ldapAttributeUserEmail",
	"ldapAttributeUserFirstName", "ldapAttributeUserLastName", "ldapAttributeUserDisplayName",
	"ldapAttributeUserProfilePicture", "ldapAttributeUserLanguage", "ldapAttributeGroupMember",
	"ldapAttributeGroupUniqueIdentifier", "ldapAttributeGroupName", "ldapAdminGroupName", "ldapSoftDeleteUsers",
	"ldapAllowProfilePictureOverride", "webauthnUserVerification", "webauthnAllowSyncedPasskeys",
	"webauthnAuthenticatorAttachment", "webauthnAttestation", "emailLoginCodes", "emailLoginCodesForAdmins",
	"deviceLoginEnabled", "cimdUrlAllowlist", "autoCreateClientSecret", "enabledFeatures",
}

// applicationConfigReadOnlyKey names the asset files the container environment
// sets. Pocket ID v3.5.0 adds it to the read only; it is no setting, and a PUT
// neither takes nor returns it.
const applicationConfigReadOnlyKey = "assetEnvFiles"

// ConfigureEmailVerificationSMTP preserves PocketID's complete current
// application configuration while replacing the bounded SMTP and email
// verification values. PocketID exposes a full-replacement API, so a
// partial request would reset unrelated identity policy to defaults.
func (c *Client) ConfigureEmailVerificationSMTP(ctx context.Context, smtp SMTPConfiguration) error {
	host := strings.TrimSpace(smtp.Host)
	from := strings.TrimSpace(smtp.From)
	user := strings.TrimSpace(smtp.User)
	password := smtp.Password
	tls := strings.TrimSpace(smtp.TLS)
	if host == "" || strings.ContainsAny(host, "/?#@\r\n\t ") || smtp.Port < 1 || smtp.Port > 65535 {
		return errors.New("configure email verification: SMTP host and port are invalid")
	}
	address, err := mail.ParseAddress(from)
	if err != nil || address.Address != from {
		return errors.New("configure email verification: SMTP from address is invalid")
	}
	if (user == "") != (password == "") {
		return errors.New("configure email verification: SMTP user and password must be supplied together")
	}
	if tls != "starttls" && tls != "tls" {
		return errors.New("configure email verification: SMTP TLS must be starttls or tls")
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
		return fmt.Errorf("configure email verification: %w", err)
	}
	current["smtpHost"] = host
	current["smtpPort"] = strconv.Itoa(smtp.Port)
	current["smtpFrom"] = from
	current["smtpUser"] = user
	current["smtpPassword"] = password
	current["smtpTls"] = tls
	current["smtpSkipCertVerify"] = "false"
	// v3 sends no mail unless smtpEnabled is on; the upgrade carries a v2
	// installation's SMTP setup over to it, a fresh install starts off.
	current["smtpEnabled"] = "true"
	current["requireUserEmail"] = "true"
	current["emailsVerified"] = "false"
	// v3 replaced the v2 emailVerificationEnabled boolean with this
	// disabled|optional|required enum. "required" is the v2 enabling
	// behaviour: an account without a verified address and without admin
	// access is held back until it confirms the mailed token. Admins are never
	// held back, so the owner always reaches activation.
	current["emailVerification"] = emailVerificationRequired

	// v3 never answers a stored secret. The readable fields must come back as
	// sent, and smtpPassword comes back as the mask that proves a secret is
	// stored (an empty value when none is), so the plaintext is not part of the
	// expectation: comparing it would fail a save that succeeded.
	expected := emailVerificationExpectation(current)

	var saved []appConfigVariable
	if err := c.do(ctx, http.MethodPut, "/api/admin/application-configuration", current, &saved); err != nil {
		return fmt.Errorf("configure email verification: %w", err)
	}
	if err := verifyEmailConfiguration(saved, expected); err != nil {
		return err
	}
	readback, err := c.readApplicationConfiguration(ctx)
	if err != nil {
		return err
	}
	return verifyEmailConfigurationMap(readback, expected)
}

// Pocket ID's default sign-in lasts a day; a household's lasts 30, so a device
// that signed in once opens every application without asking again
// (D-2026-12-10-03). Pocket ID itself asks for the passkey before every
// administrative action (sudo mode), and a removed or disabled person has no
// session. A duration somebody chose stays.
const (
	defaultSessionMinutes   = "1440"
	householdSessionMinutes = "43200"
)

// ApplyHouseholdPolicy sets Pocket ID's allowOwnAccountEdit policy to false
// and its session duration to the household's, while preserving every other
// pinned application configuration field and stored secret. It is a read-only
// no-op when both already hold (for example via the container environment or an
// earlier apply). Admins and StackKits API calls remain unaffected;
// ordinary members can no longer change their own email address to match an
// unlinked relying-party account (such as Immich).
func (c *Client) ApplyHouseholdPolicy(ctx context.Context) error {
	unlock, err := c.lockConfiguration(ctx)
	if err != nil {
		return err
	}
	defer unlock()

	current, err := c.readApplicationConfiguration(ctx)
	if err != nil {
		return err
	}
	if current["allowOwnAccountEdit"] == "false" && current["sessionDuration"] != defaultSessionMinutes {
		return nil
	}
	if err := refuseUnexpectedMask(current); err != nil {
		return fmt.Errorf("apply household policy: %w", err)
	}
	current["allowOwnAccountEdit"] = "false"
	if current["sessionDuration"] == defaultSessionMinutes {
		current["sessionDuration"] = householdSessionMinutes
	}

	var saved []appConfigVariable
	if err := c.do(ctx, http.MethodPut, "/api/admin/application-configuration", current, &saved); err != nil {
		return fmt.Errorf("apply household policy: %w", err)
	}
	if err := verifyApplicationConfigurationVariables("apply household policy", saved, current); err != nil {
		return err
	}
	readback, err := c.readApplicationConfiguration(ctx)
	if err != nil {
		return err
	}
	return verifyApplicationConfigurationMap("apply household policy", readback, current)
}

func verifyApplicationConfigurationVariables(op string, variables []appConfigVariable, expected map[string]string) error {
	actual := make(map[string]string, len(variables))
	for _, variable := range variables {
		if variable.Key == "" {
			return fmt.Errorf("%s: readback is malformed", op)
		}
		if _, duplicate := actual[variable.Key]; duplicate {
			return fmt.Errorf("%s: duplicate response key", op)
		}
		actual[variable.Key] = variable.Value
	}
	return verifyApplicationConfigurationMap(op, actual, expected)
}

func verifyApplicationConfigurationMap(op string, actual, expected map[string]string) error {
	if len(actual) != len(expected) {
		return fmt.Errorf("%s: response field set differs", op)
	}
	for key, value := range expected {
		if actualValue, ok := actual[key]; !ok || actualValue != value {
			return fmt.Errorf("%s: response differs at %s", op, key)
		}
	}
	return nil
}

func (c *Client) readApplicationConfiguration(ctx context.Context) (map[string]string, error) {
	var variables []appConfigVariable
	if err := c.do(ctx, http.MethodGet, "/api/admin/application-configuration", nil, &variables); err != nil {
		return nil, fmt.Errorf("read PocketID application configuration: %w", err)
	}
	configuration := make(map[string]string, len(variables))
	for _, variable := range variables {
		if variable.Key == "" {
			return nil, errors.New("read PocketID application configuration: empty key")
		}
		if variable.Key == applicationConfigReadOnlyKey {
			continue
		}
		if _, duplicate := configuration[variable.Key]; duplicate {
			return nil, errors.New("read PocketID application configuration: duplicate key")
		}
		configuration[variable.Key] = variable.Value
	}
	if len(configuration) != len(applicationConfigKeys) {
		return nil, errors.New("read PocketID application configuration: pinned field set differs")
	}
	for _, required := range applicationConfigKeys {
		if _, ok := configuration[required]; !ok {
			return nil, errors.New("read PocketID application configuration: pinned field set is incomplete")
		}
	}
	return configuration, nil
}

func verifyEmailConfiguration(variables []appConfigVariable, expected map[string]string) error {
	actual := make(map[string]string, len(variables))
	for _, variable := range variables {
		if variable.Key == "" {
			return errors.New("configure email verification: readback is malformed")
		}
		if _, duplicate := actual[variable.Key]; duplicate {
			return errors.New("configure email verification: readback contains a duplicate key")
		}
		actual[variable.Key] = variable.Value
	}
	return verifyEmailConfigurationMap(actual, expected)
}

// emailVerificationReadableKeys are the settings a save writes and reads back as
// they were sent. smtpPassword is not one of them: it is a secret, and only its
// readback form can be checked.
var emailVerificationReadableKeys = []string{
	"smtpEnabled", "smtpHost", "smtpPort", "smtpFrom", "smtpUser", "smtpTls",
	"smtpSkipCertVerify", "requireUserEmail", "emailsVerified", "emailVerification",
}

// Verify the SMTP update and preservation of the existing LDAP credential.
// Pocket ID only reports whether each secret is set.
func emailVerificationExpectation(sent map[string]string) map[string]string {
	expected := make(map[string]string, len(emailVerificationReadableKeys)+len(sensitiveApplicationConfigKeys))
	for _, key := range emailVerificationReadableKeys {
		expected[key] = sent[key]
	}
	for _, key := range sensitiveApplicationConfigKeys {
		expected[key] = storedSecretReadback(sent[key])
	}
	return expected
}

func verifyEmailConfigurationMap(actual, expected map[string]string) error {
	for key, value := range expected {
		if got, ok := actual[key]; !ok || got != value {
			return errors.New("configure email verification: PocketID readback differs from the owner-approved settings")
		}
	}
	return nil
}
