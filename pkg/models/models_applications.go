package models

// ToolRole represents the role of a tool within a StackKit (v5).
type ToolRole string

const (
	RoleDefault     ToolRole = "default"
	RoleAlternative ToolRole = "alternative"
	RoleOptional    ToolRole = "optional"
	RoleAddon       ToolRole = "addon"
)

// ApplicationDef defines an application-layer (L3) service slot in stackkit.yaml.
// Pre-2026-04 named UseCaseDef under `useCases:` — renamed in migration 000084
// to align with the canonical Foundation/Platform/Application layer standard
// (ADR-0012, ARCHITECTURE_V6 §4).
type ApplicationDef struct {
	Role                  ToolRole                                `yaml:"role" json:"role"`
	DefaultTool           string                                  `yaml:"defaultTool,omitempty" json:"defaultTool,omitempty"`
	Alternatives          []string                                `yaml:"alternatives,omitempty" json:"alternatives,omitempty"`
	Description           string                                  `yaml:"description,omitempty" json:"description,omitempty"`
	Package               string                                  `yaml:"package,omitempty" json:"package,omitempty"`
	DefaultRuntimeProfile string                                  `yaml:"defaultRuntimeProfile,omitempty" json:"defaultRuntimeProfile,omitempty"`
	RuntimeProfiles       map[string]ApplicationRuntimeProfileDef `yaml:"runtimeProfiles,omitempty" json:"runtimeProfiles,omitempty"`
	Connectors            map[string]ApplicationConnectorDef      `yaml:"connectors,omitempty" json:"connectors,omitempty"`
	ProductAPIs           map[string]ApplicationProductAPIDef     `yaml:"productApis,omitempty" json:"productApis,omitempty"`
	RIL                   *ApplicationRILDef                      `yaml:"ril,omitempty" json:"ril,omitempty"`
}

// ApplicationRuntimeProfileDef describes one runtime realization for a use case
// package. Control-plane profiles are publishable eligibility/handoff metadata;
// StackKits OSS does not realize them locally.
type ApplicationRuntimeProfileDef struct {
	DisplayName               string   `yaml:"displayName,omitempty" json:"displayName,omitempty"`
	Description               string   `yaml:"description,omitempty" json:"description,omitempty"`
	Realization               string   `yaml:"realization,omitempty" json:"realization,omitempty"` // oss, control-plane, hybrid, external
	PlacementModes            []string `yaml:"placementModes,omitempty" json:"placementModes,omitempty"`
	Contexts                  []string `yaml:"contexts,omitempty" json:"contexts,omitempty"`
	ManagedServerlessEligible bool     `yaml:"managedServerlessEligible,omitempty" json:"managedServerlessEligible,omitempty"`
	RequiresControlPlane      bool     `yaml:"requiresControlPlane,omitempty" json:"requiresControlPlane,omitempty"`
	RequiresLocalBridge       bool     `yaml:"requiresLocalBridge,omitempty" json:"requiresLocalBridge,omitempty"`
	Notes                     []string `yaml:"notes,omitempty" json:"notes,omitempty"`
}

// ApplicationConnectorDef captures package-level connector metadata. Product
// MCP connectors are owned by the product itself (for example Home Assistant's
// native /api/mcp endpoint); StackKits only wires, protects, and verifies them.
type ApplicationConnectorDef struct {
	Kind          string   `yaml:"kind,omitempty" json:"kind,omitempty"`
	Name          string   `yaml:"name,omitempty" json:"name,omitempty"`
	Owner         string   `yaml:"owner,omitempty" json:"owner,omitempty"`
	Endpoint      string   `yaml:"endpoint,omitempty" json:"endpoint,omitempty"`
	Transport     string   `yaml:"transport,omitempty" json:"transport,omitempty"`
	Auth          string   `yaml:"auth,omitempty" json:"auth,omitempty"`
	NativeProduct bool     `yaml:"nativeProduct,omitempty" json:"nativeProduct,omitempty"`
	Capabilities  []string `yaml:"capabilities,omitempty" json:"capabilities,omitempty"`
}

type ApplicationProductAPIDef struct {
	Protocol string `yaml:"protocol,omitempty" json:"protocol,omitempty"`
	BasePath string `yaml:"basePath,omitempty" json:"basePath,omitempty"`
	Auth     string `yaml:"auth,omitempty" json:"auth,omitempty"`
	Purpose  string `yaml:"purpose,omitempty" json:"purpose,omitempty"`
}

type ApplicationRILDef struct {
	Capabilities map[string]ApplicationRILCapabilityDef `yaml:"capabilities,omitempty" json:"capabilities,omitempty"`
}

type ApplicationRILCapabilityDef struct {
	Mode             string `yaml:"mode,omitempty" json:"mode,omitempty"`
	Authority        string `yaml:"authority,omitempty" json:"authority,omitempty"`
	Source           string `yaml:"source,omitempty" json:"source,omitempty"`
	RequiresApproval bool   `yaml:"requiresApproval,omitempty" json:"requiresApproval,omitempty"`
	Evidence         string `yaml:"evidence,omitempty" json:"evidence,omitempty"`
}

// PlatformDef defines a platform service in stackkit.yaml (v5).
type PlatformDef struct {
	Role         ToolRole `yaml:"role" json:"role"`
	DefaultTool  string   `yaml:"defaultTool,omitempty" json:"defaultTool,omitempty"`
	Alternatives []string `yaml:"alternatives,omitempty" json:"alternatives,omitempty"`
}

// Features defines optional features
type Features struct {
	MultiNode    bool `yaml:"multiNode,omitempty" json:"multiNode,omitempty"`
	VPNOverlay   bool `yaml:"vpnOverlay,omitempty" json:"vpnOverlay,omitempty"`
	PublicAccess bool `yaml:"publicAccess,omitempty" json:"publicAccess,omitempty"`
}

// PlatformFallbackSpec controls the explicit bare-metal fallback path for
// StackKit-owned platform apps. The zero value is the strict PaaS path.
type PlatformFallbackSpec struct {
	Enabled bool   `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Mode    string `yaml:"mode,omitempty" json:"mode,omitempty"` // disabled or standalone-compose
}

// AppSpec describes a user application deployed behind the StackKits platform.
type AppSpec struct {
	Kind    string            `yaml:"kind,omitempty" json:"kind,omitempty"`
	Image   string            `yaml:"image,omitempty" json:"image,omitempty"`
	Port    int               `yaml:"port,omitempty" json:"port,omitempty"`
	Route   AppRouteSpec      `yaml:"route,omitempty" json:"route,omitempty"`
	Health  AppHealthSpec     `yaml:"health,omitempty" json:"health,omitempty"`
	Setup   AppSetupSpec      `yaml:"setup,omitempty" json:"setup,omitempty"`
	Env     map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	Secrets map[string]string `yaml:"secrets,omitempty" json:"secrets,omitempty"`
}

// AppSetupSpec describes first-run setup behavior for a platform-managed app.
type AppSetupSpec struct {
	Policy string          `yaml:"policy,omitempty" json:"policy,omitempty"`
	Drops  []SetupDropSpec `yaml:"drops,omitempty" json:"drops,omitempty"`
}

// SetupDropSpec describes a setup unit that can run separately from deploy.
type SetupDropSpec struct {
	Name          string            `yaml:"name" json:"name"`
	Version       string            `yaml:"version,omitempty" json:"version,omitempty"`
	Runner        string            `yaml:"runner,omitempty" json:"runner,omitempty"`
	Description   string            `yaml:"description,omitempty" json:"description,omitempty"`
	RollbackNotes []string          `yaml:"rollbackNotes,omitempty" json:"rollbackNotes,omitempty"`
	Command       []string          `yaml:"command,omitempty" json:"command,omitempty"`
	Env           map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	Secrets       map[string]string `yaml:"secrets,omitempty" json:"secrets,omitempty"`
}

// AppRouteSpec describes how an app is exposed through Traefik.
type AppRouteSpec struct {
	Host string `yaml:"host,omitempty" json:"host,omitempty"`
	Auth string `yaml:"auth,omitempty" json:"auth,omitempty"` // login-gateway (default) or public
}

// AppHealthSpec describes the app health endpoint contract.
type AppHealthSpec struct {
	Path string `yaml:"path,omitempty" json:"path,omitempty"`
}

// ResolveReverseProxy determines which Traefik instance routes platform services
// based on the PaaS selection. Day-1 installs use StackKit's own Traefik so a
// fresh node never depends on a PaaS-created Docker network that does not exist
// yet.
func (s *StackSpec) ResolveReverseProxy() string {
	return ResolveReverseProxyForPAAS(s.PAAS)
}

// ResolveReverseProxyForPAAS determines which Traefik instance routes platform
// services for the given PAAS selection.
func ResolveReverseProxyForPAAS(paas string) string {
	switch paas {
	case PAASDokploy:
		return ReverseProxyDokploy
	case PAASCoolify:
		return ReverseProxyCoolify
	case PAASKomodo:
		return ReverseProxyStackKit
	default:
		return ReverseProxyStandalone
	}
}

// ResolvePAAS returns the explicit PaaS choice, or none when it is omitted.
func (s *StackSpec) ResolvePAAS() string {
	if s.PAAS != "" {
		return s.PAAS
	}
	return s.resolvePAASByTier()
}

// ResolvePAASForContext is the canonical auto-selection policy for normal
// StackKit platform adapters. Explicit user config wins; otherwise no PaaS is
// selected (ADR-0049: Coolify is not part of the default core and returns
// through the Marketplace use case). Komodo and Coolify stay explicit choices;
// Dokploy remains a legacy compatibility value and is not pursued.
func (s *StackSpec) ResolvePAASForContext(ctx NodeContext) string {
	if s.PAAS != "" {
		return s.PAAS
	}

	return PAASNone
}

func (s *StackSpec) resolvePAASByTier() string {
	return PAASNone
}

// IsStandardPAAS reports whether the platform is part of the production
// StackKit PaaS standard. Draft adapters may still be supported by lower-level
// contracts, but they are not standard rollout choices.
func IsStandardPAAS(paas string) bool {
	return paas == PAASCoolify || paas == PAASKomodo
}

// IsDraftPAAS reports whether the platform has adapter work but is not part of
// the production PaaS standard or canonical E2E matrix.
func IsDraftPAAS(paas string) bool {
	return paas == PAASDokploy
}

// IsSupportedPAAS reports whether StackKit has a platform adapter contract for
// the value. This includes draft adapters used by focused contract tests.
func IsSupportedPAAS(paas string) bool {
	return IsStandardPAAS(paas) || IsDraftPAAS(paas)
}
