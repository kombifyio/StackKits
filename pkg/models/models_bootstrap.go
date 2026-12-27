package models

import "strings"

// BootstrapSpec configures setup policy defaults for the selected install mode.
// Mode is kept only as a legacy/scenario bootstrap selector; public install
// mode remains StackSpec.Mode.
type BootstrapSpec struct {
	Mode                     string `yaml:"mode,omitempty" json:"mode,omitempty"` // legacy/scenario selector: full_auto, guided, minimal, or an explicit install-mode alias
	PlatformPolicy           string `yaml:"platformPolicy,omitempty" json:"platformPolicy,omitempty"`
	ApplicationDefaultPolicy string `yaml:"applicationDefaultPolicy,omitempty" json:"applicationDefaultPolicy,omitempty"`
}

func (b BootstrapSpec) EffectiveMode() string {
	mode := strings.ToLower(strings.TrimSpace(b.Mode))
	if mode == "" {
		return BootstrapModeFullAuto
	}
	return mode
}

func IsKnownBootstrapMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", BootstrapModeFullAuto, BootstrapModeGuided, BootstrapModeMinimal:
		return true
	default:
		return false
	}
}

func IsKnownBootstrapSelector(mode string) bool {
	if IsKnownBootstrapMode(mode) {
		return true
	}
	switch NormalizeInstallMode(mode) {
	case InstallModeBare, InstallModeBootstrapped, InstallModeAdvanced:
		return true
	default:
		return false
	}
}

// DemoDataSpec controls optional sample content for beta onboarding.
type DemoDataSpec struct {
	Enabled *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
}

func (d DemoDataSpec) EffectiveEnabled() bool {
	return d.Enabled != nil && *d.Enabled
}

// BreakGlassConfig describes the emergency account and server-recovery scope.
// Pointer bools let us distinguish omitted defaults from explicit false.
type BreakGlassConfig struct {
	Enabled        *bool  `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Scope          string `yaml:"scope,omitempty" json:"scope,omitempty"`
	PocketIDAdmin  *bool  `yaml:"pocketidAdmin,omitempty" json:"pocketidAdmin,omitempty"`
	TinyAuthStatic *bool  `yaml:"tinyauthStatic,omitempty" json:"tinyauthStatic,omitempty"`
	ServerRecovery *bool  `yaml:"serverRecovery,omitempty" json:"serverRecovery,omitempty"`
}

func (b BreakGlassConfig) IsZero() bool {
	return b.Enabled == nil &&
		b.Scope == "" &&
		b.PocketIDAdmin == nil &&
		b.TinyAuthStatic == nil &&
		b.ServerRecovery == nil
}

func (b BreakGlassConfig) EffectiveEnabled() bool {
	return b.Enabled == nil || *b.Enabled
}

func (b BreakGlassConfig) EffectiveScope() string {
	if strings.TrimSpace(b.Scope) != "" {
		return strings.TrimSpace(b.Scope)
	}
	return BreakGlassScopeFullEmergencyAdmin
}

// OwnerConfig holds the owner-provisioning fields that `stackkit init` captures
// and Homelab may pass through stack-spec handoff. `bootstrapMode` is the
// current lane selector:
//   - auto: owner identity is resolved by kombify Cloud/Homelab. StackKits
//     must not require or invent owner.email/owner.username in the public spec.
//   - custom: explicit self-hosted/local Owner. Email and username are required.
//   - none: no Owner bootstrap for OSS/BYOS or legacy/manual setups.
//
// Persisted to stack-spec.yaml under the `owner:` key with omitempty so older
// specs round-trip without picking up an empty owner block.
type OwnerConfig struct {
	// BootstrapMode selects how owner identity is prepared: "auto", "custom",
	// or "none". Empty preserves legacy specs; a non-empty Source with no
	// BootstrapMode resolves to custom(local) or auto(cloud).
	BootstrapMode string `yaml:"bootstrapMode,omitempty" json:"bootstrapMode,omitempty"`

	// Source selects the provisioning path: "local" for custom self-hosted
	// bootstrap or "cloud" for orchestrator-managed auto bootstrap.
	Source string `yaml:"source,omitempty" json:"source,omitempty"`

	// Email is the owner's address. Required only for custom bootstrap.
	Email string `yaml:"email,omitempty" json:"email,omitempty"`

	// Username is the PocketID login handle. Required only for custom bootstrap.
	Username string `yaml:"username,omitempty" json:"username,omitempty"`

	// DisplayName is rendered in PocketID's UI; defaults to Username when empty.
	DisplayName string `yaml:"displayName,omitempty" json:"displayName,omitempty"`

	// RecoveryPassphraseHash is the argon2id-PHC hash of the recovery
	// passphrase used to encrypt the break-glass bundle. Required when Source
	// is non-empty; the plaintext is re-prompted at apply-time.
	RecoveryPassphraseHash string `yaml:"recoveryPassphraseHash,omitempty" json:"recoveryPassphraseHash,omitempty"`

	// RecoveryMaterialRef points at orchestrator-owned recovery material. It is
	// a reference only; plaintext recovery passphrases do not belong in specs.
	RecoveryMaterialRef string `yaml:"recoveryMaterialRef,omitempty" json:"recoveryMaterialRef,omitempty"`

	// CloudOIDCIssuer is the URL of the external OIDC issuer for auto/cloud
	// owner bootstrap.
	CloudOIDCIssuer string `yaml:"cloudOidcIssuer,omitempty" json:"cloudOidcIssuer,omitempty"`

	// CloudOIDCClientID is the registered client ID at the cloud OIDC issuer.
	CloudOIDCClientID string `yaml:"cloudOidcClientId,omitempty" json:"cloudOidcClientId,omitempty"`

	// CloudOIDCClientSecretRef is a secret-store reference (e.g. doppler:// or
	// secret://) pointing at the OIDC client secret. The literal secret is
	// never persisted in the spec.
	CloudOIDCClientSecretRef string `yaml:"cloudOidcClientSecretRef,omitempty" json:"cloudOidcClientSecretRef,omitempty"`

	// CloudOIDCForeignSubject is the cloud user's stable subject ID at the
	// external IdP. PocketID uses it to federate the local owner record.
	CloudOIDCForeignSubject string `yaml:"cloudOidcForeignSubject,omitempty" json:"cloudOidcForeignSubject,omitempty"`
}

// IsZero lets YAML encoders omit an empty owner block while still preserving
// an explicit bootstrapMode: none block.
func (o OwnerConfig) IsZero() bool {
	return o.BootstrapMode == "" &&
		o.Source == "" &&
		o.Email == "" &&
		o.Username == "" &&
		o.DisplayName == "" &&
		o.RecoveryPassphraseHash == "" &&
		o.RecoveryMaterialRef == "" &&
		o.CloudOIDCIssuer == "" &&
		o.CloudOIDCClientID == "" &&
		o.CloudOIDCClientSecretRef == "" &&
		o.CloudOIDCForeignSubject == ""
}

// EffectiveBootstrapMode normalizes legacy owner specs to the new lane model.
func (o OwnerConfig) EffectiveBootstrapMode() string {
	mode := strings.ToLower(strings.TrimSpace(o.BootstrapMode))
	if mode != "" {
		return mode
	}
	switch strings.ToLower(strings.TrimSpace(o.Source)) {
	case OwnerSourceLocal:
		return OwnerBootstrapModeCustom
	case OwnerSourceCloud, OwnerSourceFirstRun:
		return OwnerBootstrapModeAuto
	default:
		return ""
	}
}

func IsKnownOwnerBootstrapMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", OwnerBootstrapModeAuto, OwnerBootstrapModeCustom, OwnerBootstrapModeNone:
		return true
	default:
		return false
	}
}

func IsKnownOwnerSource(source string) bool {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "", OwnerSourceLocal, OwnerSourceCloud, OwnerSourceFirstRun:
		return true
	default:
		return false
	}
}

// IdentitySpec configures the identity/auth stack behavior.
type IdentitySpec struct {
	// AuthMode overrides the default TinyAuth auth mode (e.g. "passkeys_plus_legacy").
	AuthMode string `yaml:"authMode,omitempty" json:"authMode,omitempty"`
	// SecondUserEmail is an optional second admin user email.
	SecondUserEmail string `yaml:"secondUserEmail,omitempty" json:"secondUserEmail,omitempty"`
	// OIDCProvider selects the OIDC provider ("pocketid" default, or external).
	OIDCProvider string `yaml:"oidcProvider,omitempty" json:"oidcProvider,omitempty"`
	// LDAPEnabled enables LLDAP for directory services.
	LDAPEnabled *bool `yaml:"ldapEnabled,omitempty" json:"ldapEnabled,omitempty"`
	// LDAPOrganization sets the LDAP organization name.
	LDAPOrganization string `yaml:"ldapOrganization,omitempty" json:"ldapOrganization,omitempty"`
}
