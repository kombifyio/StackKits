// Package models defines the core data structures for StackKits.
package models

import (
	"strings"

	"github.com/kombifyio/stackkits/foundation"
)

// KitAudience values classify a kit for the consumer/prosumer versus business
// product boundary (schemas.#KitAudience, D-2026-11-28-07).
//
// A kit that declares no audience is a consumer kit: the field was added
// without changing the meaning of any kit published before it.
const (
	KitAudienceConsumer = "consumer"
	KitAudienceBusiness = "business"
)

// KitMetadata is the canonical Go representation of the shared metadata
// envelope in schemas.#KitMetadata.
//
// apiVersion and kind are document identity, not metadata: every kit file
// declares them at the document root. They lived here until 2026-08-14 and
// therefore never loaded at all, so every kit's declared schema silently read
// as the empty string. internal/kitio always had them in the right place.
type KitMetadata struct {
	Name        string   `yaml:"name" json:"name"`
	Version     string   `yaml:"version" json:"version"`
	DisplayName string   `yaml:"displayName,omitempty" json:"displayName,omitempty"`
	Description string   `yaml:"description,omitempty" json:"description,omitempty"`
	Summary     string   `yaml:"summary,omitempty" json:"summary,omitempty"`
	Author      string   `yaml:"author,omitempty" json:"author,omitempty"`
	License     string   `yaml:"license,omitempty" json:"license,omitempty"`
	Homepage    string   `yaml:"homepage,omitempty" json:"homepage,omitempty"`
	Repository  string   `yaml:"repository,omitempty" json:"repository,omitempty"`
	Maturity    string   `yaml:"maturity,omitempty" json:"maturity,omitempty"`
	Audience    string   `yaml:"audience,omitempty" json:"audience,omitempty"`
	Status      string   `yaml:"status,omitempty" json:"status,omitempty"`
	Tags        []string `yaml:"tags,omitempty" json:"tags,omitempty"`
}

// AudienceOrDefault returns the declared audience of the kit. A kit that
// declares none is a consumer kit, so every reader that only cares about the
// consumer/prosumer product line can ignore the field entirely.
func (m KitMetadata) AudienceOrDefault() string {
	if m.Audience == "" {
		return KitAudienceConsumer
	}
	return m.Audience
}

// StackKitMetadata is retained as a source-compatible alias. KitMetadata is
// the only concrete Go metadata schema.
type StackKitMetadata = KitMetadata

// StackKit represents a complete stackkit.yaml file
type StackKit struct {
	APIVersion   string                    `yaml:"apiVersion,omitempty" json:"apiVersion,omitempty"`
	Kind         string                    `yaml:"kind,omitempty" json:"kind,omitempty"`
	Metadata     StackKitMetadata          `yaml:"metadata" json:"metadata"`
	SupportedOS  []string                  `yaml:"supportedOS" json:"supportedOS"`
	Requirements Requirements              `yaml:"requirements" json:"requirements"`
	Modes        Modes                     `yaml:"modes" json:"modes"`
	Application  map[string]ApplicationDef `yaml:"application,omitempty" json:"application,omitempty"`
	Platform     map[string]PlatformDef    `yaml:"platform,omitempty" json:"platform,omitempty"`
	Features     Features                  `yaml:"features,omitempty" json:"features,omitempty"`
}

// Requirements defines system requirements
type Requirements struct {
	Minimum     ResourceSpec `yaml:"minimum" json:"minimum"`
	Recommended ResourceSpec `yaml:"recommended" json:"recommended"`
}

// ResourceSpec defines resource specifications
type ResourceSpec struct {
	CPU  int `yaml:"cpu" json:"cpu"`
	RAM  int `yaml:"memory" json:"ram"` // in GB (yaml: "memory" to match stackkit.yaml)
	Disk int `yaml:"disk" json:"disk"`  // in GB
}

// Modes defines deployment modes.
//
// The public install-mode contract is bare / bootstrapped / advanced. Simple
// remains as a legacy stackkit.yaml key so older kit definitions keep loading.
type Modes struct {
	Bare         ModeSpec `yaml:"bare,omitempty" json:"bare,omitempty"`
	Bootstrapped ModeSpec `yaml:"bootstrapped,omitempty" json:"bootstrapped,omitempty"`
	Simple       ModeSpec `yaml:"simple,omitempty" json:"simple,omitempty"`
	Advanced     ModeSpec `yaml:"advanced,omitempty" json:"advanced,omitempty"`
}

// ModeSpec defines a single deployment mode
type ModeSpec struct {
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description" json:"description"`
	Engine      string `yaml:"engine" json:"engine"` // "opentofu" or "terramate"
	Default     bool   `yaml:"default,omitempty" json:"default,omitempty"`
}

const (
	ComputeTierLow      = "low"
	ComputeTierStandard = "standard"
	ComputeTierHigh     = "high"

	RuntimeNative = "native"

	StorageOverlay2    = "overlay2"
	StorageVFS         = "vfs"
	StorageFuseOverlay = "fuse-overlayfs"

	VirtNone   = "none"
	VirtKVM    = "kvm"
	VirtLXC    = "lxc"
	VirtOpenVZ = "openvz"

	DNSFixNone = "none"

	InstallModeBare         = "bare"
	InstallModeBootstrapped = "bootstrapped"
	InstallModeAdvanced     = "advanced"
	InstallModeSimpleLegacy = "simple"
	InstallModeTerramate    = "terramate"
	InstallModeAdvancedTM   = "advanced-terramate"
	InstallModeDefault      = InstallModeBootstrapped

	// PAAS platform types
	PAASDokploy = "dokploy"
	PAASCoolify = "coolify"
	PAASKomodo  = "komodo"
	PAASDockge  = "dockge"
	PAASNone    = "none"

	// Reverse proxy backend — determines which Traefik instance routes platform services.
	// User app rollouts are owned by the selected PaaS; StackKit only records
	// route and manifest handoff metadata for those apps.
	ReverseProxyStandalone = "standalone"
	ReverseProxyStackKit   = "stackkit"
	ReverseProxyDokploy    = "dokploy"
	ReverseProxyCoolify    = "coolify"

	PlatformFallbackDisabled          = "disabled"
	PlatformFallbackStandaloneCompose = "standalone-compose"

	// Domain constants — managed domain parameters and Me API base come from
	// the single CUE source in foundation/architecture_v2.cue.
	DomainHomelab = "homelab"
	// DomainHomeLab keeps the historical constant name for compatibility. The
	// canonical local deployment domain is resolved by the scoped device profile
	// installed during Home device enrollment. It never relies on .localhost,
	// mDNS, a hosts file, or router DHCP configuration. It has two labels: the
	// login broker scopes its session cookie to the parent of auth.<domain>, and
	// a single-label parent such as "home" is a public suffix no browser shares
	// a cookie for (owner decision 2026-09-26).
	DomainHomeLab             = "lab.home"
	DomainHomeLocalhost       = "home.localhost"
	DomainStackHome           = "stack.home"
	DomainHomeKombifyLegacy   = "home.kombify"
	DomainHomeLabLegacy       = "home.lab"
	DomainHomeDNS             = "home"
	LocalTechnicalEmailDomain = "example.com"

	OwnerBootstrapModeAuto   = "auto"
	OwnerBootstrapModeCustom = "custom"
	OwnerBootstrapModeNone   = "none"

	OwnerSourceLocal    = "local"
	OwnerSourceCloud    = "cloud"
	OwnerSourceFirstRun = "first-run"

	BreakGlassScopeFullEmergencyAdmin = "full-emergency-admin"

	BootstrapModeFullAuto = "full_auto"
	BootstrapModeGuided   = "guided"
	BootstrapModeMinimal  = "minimal"

	SetupPolicyManual    = "manual"
	SetupPolicyOnDemand  = "on_demand"
	SetupPolicyAutomatic = "automatic"

	RuntimeProfileKombifyManaged          = "kombify-managed"
	RuntimeProfileKombifyManagedHybrid    = "kombify-managed-hybrid"
	RuntimeProfileSelfHostedContainer     = "self-hosted-container"
	RuntimeProfileSelfHostedHAOS          = "self-hosted-ha-os"
	RuntimeProfileBringYourOwnHA          = "bring-your-own-ha"
	RuntimeProfileSelfHostedLightweight   = "self-hosted-lightweight"
	RuntimeProfileSelfHostedCollaboration = "self-hosted-collaboration"
	RuntimeProfileKombifyManagedFiles     = "kombify-managed-files"
	RuntimeProfileKombifyManagedDMS       = "kombify-managed-dms"
	RuntimeProfileBringYourOwnStorage     = "bring-your-own-storage"

	SetupRunStatusRunning   = "running"
	SetupRunStatusWaiting   = "waiting"
	SetupRunStatusCompleted = "completed"
	SetupRunStatusFailed    = "failed"

	BootstrapPhaseDesired        = "desired"
	BootstrapPhasePrepared       = "prepared"
	BootstrapPhaseOwnerActivated = "owner_activated"
	BootstrapPhaseConfigured     = "configured"
	BootstrapPhaseVerified       = "verified"
)

var (
	// DomainKombifyMe is the managed parent domain for automatic homelab
	// addresses, loaded from foundation/architecture_v2.cue via
	// foundation/managed_domains.go.
	DomainKombifyMe = foundation.ManagedAddressParentDomain
)

// IsKombifyMeDomain returns true for the managed kombify.me shared domain.
func IsKombifyMeDomain(domain string) bool {
	return strings.EqualFold(domain, DomainKombifyMe)
}

// IsManagedAddressDomain reports whether domain is the managed address parent
// or one of its subdomains (e.g. <base>.kombify.me).
func IsManagedAddressDomain(domain string) bool {
	lower := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	parent := strings.ToLower(DomainKombifyMe)
	return lower == parent || strings.HasSuffix(lower, "."+parent)
}

// NeedsSyntheticAdminEmail reports whether the configured admin identity is only
// a placeholder and must be converted into a usable email-shaped login.
func NeedsSyntheticAdminEmail(email string) bool {
	email = strings.TrimSpace(email)
	return email == "" || strings.EqualFold(email, "admin")
}

// DefaultAppHost returns the route host for a StackSpec app when route.host is
// omitted. kombify.me app routes use the flat registry service naming shape.
func DefaultAppHost(domain, subdomainPrefix, appName string) string {
	domain = strings.TrimSpace(domain)
	if domain == "" {
		domain = DomainHomeLab
	}
	prefix := strings.Trim(strings.TrimSpace(subdomainPrefix), ".")
	if IsKombifyMeDomain(domain) && prefix != "" {
		return prefix + "-" + appName + "." + domain
	}
	return appName + "." + domain
}

// IsLocalDomain returns true for local-only or non-routable domains.
func IsLocalDomain(domain string) bool {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if domain == "" ||
		domain == DomainHomelab ||
		domain == DomainHomeLab ||
		domain == DomainStackHome ||
		domain == DomainHomeKombifyLegacy ||
		domain == DomainHomeLabLegacy ||
		domain == DomainHomeLocalhost ||
		domain == DomainHomeDNS ||
		domain == "stack.local" ||
		domain == "localhost" {
		return true
	}

	localSuffixes := []string{".kombify", ".internal", ".local", ".lab", ".lan", ".home", ".homebase", ".localhost"}
	for _, suffix := range localSuffixes {
		if strings.HasSuffix(domain, suffix) {
			return true
		}
	}

	return false
}

// HasCustomPublicDomain returns true when the stack uses a routable, non-kombify domain.
func (s *StackSpec) HasCustomPublicDomain() bool {
	return s.Domain != "" && !IsLocalDomain(s.Domain) && !IsKombifyMeDomain(s.Domain)
}

// StackSpec represents the user's deployment specification (stack-spec.yaml)
type StackSpec struct {
	Name             string               `yaml:"name" json:"name"`
	StackKit         string               `yaml:"stackkit" json:"stackkit"`
	Mode             string               `yaml:"mode,omitempty" json:"mode,omitempty"`
	Runtime          string               `yaml:"runtime,omitempty" json:"runtime,omitempty"` // "docker" or "native"
	Context          string               `yaml:"context,omitempty" json:"context,omitempty"`
	Placement        PlacementSpec        `yaml:"placementMode,omitempty" json:"placementMode,omitempty"`
	Domain           string               `yaml:"domain,omitempty" json:"domain,omitempty"`
	SubdomainPrefix  string               `yaml:"subdomainPrefix,omitempty" json:"subdomainPrefix,omitempty"`
	Email            string               `yaml:"email,omitempty" json:"email,omitempty"`
	AdminEmail       string               `yaml:"adminEmail,omitempty" json:"adminEmail,omitempty"`
	Network          NetworkSpec          `yaml:"network,omitempty" json:"network,omitempty"`
	Compute          ComputeSpec          `yaml:"compute,omitempty" json:"compute,omitempty"`
	Storage          StorageSpec          `yaml:"storage,omitempty" json:"storage,omitempty"`
	SSH              SSHSpec              `yaml:"ssh,omitempty" json:"ssh,omitempty"`
	Nodes            []NodeSpec           `yaml:"nodes,omitempty" json:"nodes,omitempty"`
	TLS              TLSSpec              `yaml:"tls,omitempty" json:"tls,omitempty"`
	PAAS             string               `yaml:"paas,omitempty" json:"paas,omitempty"` // explicit platform adapter override; omitted resolves to Coolify
	Addons           []string             `yaml:"addons,omitempty" json:"addons,omitempty"`
	Application      map[string]any       `yaml:"application,omitempty" json:"application,omitempty"`
	Services         map[string]any       `yaml:"services,omitempty" json:"services,omitempty"`
	Apps             map[string]AppSpec   `yaml:"apps,omitempty" json:"apps,omitempty"`
	PlatformFallback PlatformFallbackSpec `yaml:"platformFallback,omitempty" json:"platformFallback,omitempty"`
	Environment      map[string]string    `yaml:"environment,omitempty" json:"environment,omitempty"`
	Metadata         map[string]string    `yaml:"metadata,omitempty" json:"metadata,omitempty"`
	Identity         *IdentitySpec        `yaml:"identity,omitempty" json:"identity,omitempty"`

	// Owner is set by `stackkit init` or orchestration handoff when owner
	// bootstrap is requested. Empty means owner provisioning is disabled. The
	// explicit bootstrapMode separates SaaS auto-owner, self-hosted custom
	// owner, and OSS/BYOS no-owner specs without inventing a fake human owner.
	Owner OwnerConfig `yaml:"owner,omitempty" json:"owner,omitempty"`

	// BreakGlass declares the emergency-admin contract. It is enabled by
	// default even when omitted; the explicit block exists so Admin/private
	// specs can prove that break-glass is a separate full-emergency path rather
	// than a second daily admin account.
	BreakGlass BreakGlassConfig `yaml:"breakGlass,omitempty" json:"breakGlass,omitempty"`

	// Bootstrap configures setup policy defaults. Install mode selects the
	// automation surface; bootstrapped defaults to automatic platform setup and
	// on-demand application setup.
	Bootstrap BootstrapSpec `yaml:"bootstrap,omitempty" json:"bootstrap,omitempty"`

	// DemoData controls optional seed content for app verification. It is off
	// by default so L3 applications are not preconfigured unless requested.
	DemoData DemoDataSpec `yaml:"demoData,omitempty" json:"demoData,omitempty"`

	// Extended spec sections — derived from basement-kit CUE schemas.
	// These capture the full Zielbild that StackKits need to generate configs.
	System          *SystemSpec           `yaml:"system,omitempty" json:"system,omitempty"`
	DNS             *DNSSpec              `yaml:"dns,omitempty" json:"dns,omitempty"`
	VPN             *VPNSpec              `yaml:"vpn,omitempty" json:"vpn,omitempty"`
	Firewall        *FirewallSpec         `yaml:"firewall,omitempty" json:"firewall,omitempty"`
	Backup          *BackupSpec           `yaml:"backup,omitempty" json:"backup,omitempty"`
	Observability   *ObservabilitySpec    `yaml:"observability,omitempty" json:"observability,omitempty"`
	ContainerConfig *ContainerRuntimeSpec `yaml:"container,omitempty" json:"container,omitempty"`
	Branding        *BrandingSpec         `yaml:"branding,omitempty" json:"branding,omitempty"`
	Tunnel          *TunnelSpec           `yaml:"tunnel,omitempty" json:"tunnel,omitempty"`
	DriftDetection  *DriftDetectionSpec   `yaml:"driftDetection,omitempty" json:"driftDetection,omitempty"`
}
