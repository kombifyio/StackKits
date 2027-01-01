package engine

import (
	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"strings"
)

// AppModuleRoute is the plan's delivery route of the entry component, as
// the standalone Compose owner receives it.
type AppModuleRoute struct {
	CoreModuleRef         string
	ID                    string
	Exposure              string
	Protocol              string
	HealthGateRef         string
	BackendPoolRef        string
	Host                  string
	Path                  string
	Port                  int
	TLSRequired           bool
	TLSMode               string
	TLSMinVersion         string
	TLSProfileRef         string
	TLSIssuerRef          string
	TLSOwnerCapabilityRef string
	// AdditionalHosts are the service's non-primary addresses
	// (#ServiceRouteAddressV1); each joins the primary host rule.
	AdditionalHosts []string
	// LANGateSession routes the LAN listener through the Access Gate alone
	// (#ResolvedServiceRouteV2.lanSignIn).
	LANGateSession bool
	// LANForwardAuthMiddleware is the owned zone's own TinyAuth middleware
	// (#ResolvedServiceRouteV2.lanSignInZone); empty for the primary zone.
	LANForwardAuthMiddleware string
	// Embed lets kombify.io dashboards frame the application
	// (catalog presentation `embed: "allowed"`).
	Embed bool
}

// ApplicationEmbedFrameAncestors is the Content-Security-Policy a route of an
// embeddable application answers with: only the application itself and the
// kombify app may frame it.
const ApplicationEmbedFrameAncestors = accessgatetable.ApplicationEmbedFrameAncestors

// AppModuleRenderContext is the plan-bound input of one render. It carries
// no workspace path and no secret material.
type AppModuleRenderContext struct {
	NodeRef string
	Route   *AppModuleRoute
	// EntryImage is the plan's admitted entry release override; nil runs the
	// declared pin.
	EntryImage *AppModuleV3Image
	// CompanionImages are the plan's admitted later versions of companion
	// databases and caches by component. Every other component keeps its
	// declaration.
	CompanionImages map[string]AppModuleV3Image
	// MemoryLimits are the plan's raised memory limits by component.
	MemoryLimits map[string]string
	// EnabledSettings are the owner-enabled workload settings (LAN rights,
	// device passthrough, notify).
	EnabledSettings map[string]bool
	// Settings are the values of the owner's settings that select a declared
	// variant; an absent one runs the declared default.
	Settings map[string]string
	// OfflineModels are the host directories of the offline bundle's models by
	// component. With one the workload runs Full Local: nothing keeps egress.
	OfflineModels map[string]string
	// Companions are the selected add-on workloads of this node, by workload
	// and alternative.
	Companions []AppModuleCompanion
	// AcceleratorProfile is the selected GPU profile; empty is the CPU run.
	AcceleratorProfile string
	// SettingEnvironment are the values the plan computed from the owner's
	// settings, by component and variable.
	SettingEnvironment map[string]map[string]string
	// ProfileResources are the selected compute profile's ceilings by component.
	ProfileResources map[string]AppModuleV3Resources
	// DevicePaths are the owner-chosen host devices by setting; OwnerSources
	// are the owner-custodied host directories by source name.
	DevicePaths, OwnerSources map[string]string
	// HomeKitBridgeIP is the opt-in private RFC 1918 IPv4 address for Home
	// Assistant's private HomeKit Bridge companion (homekit-bridge-lan).
	HomeKitBridgeIP string
	// OriginServed is the host fact that a delivered origin or public-names
	// certificate already covers the route host (no ACME resolver label).
	OriginServed bool
}

// AppModuleCompanion identifies one selected add-on workload.
type AppModuleCompanion struct {
	WorkloadRef    string
	AlternativeRef string
}

// RestoreActivationComposeVariable is the Compose interpolation variable that
// restore activation sets to "true" when it starts a restored workload. Every
// other start leaves it false.
const RestoreActivationComposeVariable = "STACKKIT_RESTORE_ACTIVATION"

// AppModuleCompanionSecretSlot is the workload secret slot that carries an
// add-on's secret; it names the add-on so it never collides with the
// application's own slots.
func AppModuleCompanionSecretSlot(workloadRef, slot string) string { return workloadRef + "-" + slot }

// PendingHostTrait is a declared trait the node adapter binds from workspace
// custody at Apply; the engine never renders it.
type PendingHostTrait struct {
	ComponentID string
	Trait       string
}

// AppModuleRender is the deterministic output of one render.
type AppModuleRender struct {
	ProjectName string
	Document    WorkloadComposeDocument
	Compose     []byte
	// ConfigFiles are project-relative generated files.
	ConfigFiles map[string][]byte
	// SecretVariables maps each .env interpolation variable to its slot.
	SecretVariables   map[string]string
	PendingHostTraits []PendingHostTrait
}

// Container defaults every daemon gets unless its declaration overrides
// them. They match the standalone Compose owner.
var appModuleRoleOOMScoreAdj = map[string]int{
	"database":         -500,
	"database-init":    -500,
	"cache":            -250,
	"application":      -100,
	"machine-learning": 500,
}

const (
	appModuleHealthNetwork  = "stackkit-workload-health"
	appModuleEgressNetwork  = "stackkit-workload-egress"
	appModuleRoutingNetwork = "stackkit-routing"
	appModuleRemoteListener = "io.stackkit.remote-listener"
)

// AppModuleComposeProjectName is the Compose project of a workload on a node.
func AppModuleComposeProjectName(workloadRef, nodeRef string) string {
	return "stackkit-" + workloadRef + "-" + nodeRef
}

// AppModuleSecretVariable is the .env interpolation variable of one secret.
func AppModuleSecretVariable(componentID, environmentName string) string {
	value := strings.ToUpper(componentID + "_" + environmentName)
	return "STACKKIT_SECRET_" + strings.NewReplacer("-", "_", ".", "_").Replace(value)
}

// AppModuleConfigRelPath is the project-relative path of a generated
// configuration file (architecturev2renderer.StandaloneComposeConfigRelPath).
func AppModuleConfigRelPath(containerPath string) string {
	return "files/" + strings.ReplaceAll(strings.TrimPrefix(containerPath, "/"), "/", "_")
}
