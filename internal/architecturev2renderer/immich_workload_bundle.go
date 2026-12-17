package architecturev2renderer

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/runtimeprofile"
)

const (
	immichWorkloadModuleID    = "stackkits-immich-runtime"
	immichWorkloadUnitID      = "immich-server"
	immichWorkloadRendererRef = "stackkit"
	immichWorkloadTemplateRef = "builtin://workloads/immich/bundle/v2.json"
	immichWorkloadVersion     = "3.3.0"
	immichWorkloadOutputRef   = "workloads/immich/bundle.json"
)

// This fixed schema identity binds the renderer semantics. The rendered
// document itself also carries the exact plan-owned target and opaque secret
// references, so its artifact hash remains instance-specific.
const immichWorkloadRendererSchema = `stackkit.workload-bundle/v2|ImmichWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:server,ml,postgres,postgres-init,valkey|component-health-failure:blocking-or-degraded|native-oidc:pocketid-confidential-pkce|mobile-oauth:kombify-app-link-v1|immich-config:runtime-owner-only|secret-material:not-included`

const (
	immichOIDCConfigTarget = "/etc/stackkit/immich.json"
	immichOIDCConfigBody   = `{"oauth":{"autoLaunch":true,"autoRegister":true,"buttonText":"Continue with Pocket ID","clientId":"{{clientId}}","clientSecret":"{{clientSecret}}","enabled":true,"issuerUrl":"{{issuer}}","mobileOverrideEnabled":true,"mobileRedirectUri":"https://kombify.io/app/immich-oauth","profileSigningAlgorithm":"none","roleClaim":"immich_role","scope":"openid email profile","signingAlgorithm":"RS256","tokenEndpointAuthMethod":"client_secret_post"}}`
)

var immichOIDCCallbackURLs = []string{"{{origin}}/auth/login", "{{origin}}/user-settings", "app.immich:///oauth-callback", "https://kombify.io/app/immich-oauth"}

type selectedPaaSRuntimeImage struct {
	Ref    string `json:"ref"`
	Digest string `json:"digest"`
}

type selectedPaaSRuntimeVolume struct {
	HostPath string `json:"hostPath,omitempty"`
	ID       string `json:"id"`
	Target   string `json:"target"`
	Class    string `json:"class"`
	Backup   bool   `json:"backup"`
	ReadOnly bool   `json:"readOnly,omitempty"`
	// SelfPath and SharedFrom are ADR-0043 game-node mounts. The common
	// parser admits them only for the Pterodactyl workload.
	SelfPath   bool                      `json:"selfPath,omitempty"`
	SharedFrom *selectedPaaSVolumeSource `json:"sharedFrom,omitempty"`
}

type selectedPaaSVolumeSource struct {
	ComponentRef string `json:"componentRef"`
	VolumeRef    string `json:"volumeRef"`
}

type selectedPaaSDockerLifecycleOwner struct {
	DaemonRef     string `json:"daemonRef"`
	PolicyProfile string `json:"policyProfile"`
}

type selectedPaaSRuntimeHealth struct {
	Kind    string   `json:"kind"`
	Path    string   `json:"path,omitempty"`
	Port    int      `json:"port,omitempty"`
	Command []string `json:"command,omitempty"`
}

type selectedPaaSRuntimeComponent struct {
	ID            string                   `json:"id"`
	Role          string                   `json:"role"`
	Lifecycle     string                   `json:"lifecycle"`
	HealthFailure string                   `json:"healthFailure,omitempty"`
	Image         selectedPaaSRuntimeImage `json:"image"`
	DependsOn     []string                 `json:"dependsOn"`
	NetworkRefs   []string                 `json:"networkRefs"`
	Egress        bool                     `json:"egress,omitempty"`
	// StopSignal and Init are the governed stop behavior of a component whose
	// PID 1 does not act on SIGTERM (workload_stop_behavior.go).
	StopSignal string `json:"stopSignal,omitempty"`
	Init       bool   `json:"init,omitempty"`
	// EnabledBySetting marks an optional catalog component; rendered bundles
	// carry only enabled components and never this field.
	EnabledBySetting string `json:"enabledBySetting,omitempty"`
	// SandboxRuntime runs the container under the host's gVisor runtime
	// (workload_sandbox_runtime.go); admitted only for the governed
	// agent-harness component.
	SandboxRuntime         string                      `json:"sandboxRuntime,omitempty"`
	HostKernelCapabilities []string                    `json:"hostKernelCapabilities,omitempty"`
	OwnerEnvironment       map[string]string           `json:"ownerEnvironment,omitempty"`
	Command                []string                    `json:"command,omitempty"`
	Entrypoint             []string                    `json:"entrypoint,omitempty"`
	Environment            map[string]string           `json:"environment,omitempty"`
	SecretEnvironment      map[string]string           `json:"secretEnvironment,omitempty"`
	Volumes                []selectedPaaSRuntimeVolume `json:"volumes,omitempty"`
	Health                 selectedPaaSRuntimeHealth   `json:"health"`
	Resources              *selectedPaaSRuntimeLimits  `json:"resources,omitempty"`
	// ADR-0043 game-node fields; admitted only for the Pterodactyl workload.
	RouteHostLoopback    bool                              `json:"routeHostLoopback,omitempty"`
	DockerLifecycleOwner *selectedPaaSDockerLifecycleOwner `json:"dockerLifecycleOwner,omitempty"`
	// ADR-0046 mail-node fields; admitted only for the Stalwart workload.
	PublishedPorts       []selectedPaaSPublishedPort `json:"publishedPorts,omitempty"`
	RouteHostEnvironment map[string]string           `json:"routeHostEnvironment,omitempty"`
	AcmeTLSALPNPort      int                         `json:"acmeTlsAlpnPort,omitempty"`
	// Owner-chosen LAN rights: a listener published on the host and a host
	// device passed through. Catalog components declare them with the
	// workload setting that enables them; bundles carry only enabled ones.
	LANListeners []selectedPaaSLANListener `json:"lanListeners,omitempty"`
	// HostNetwork runs the governed LAN announcer in the host's network
	// namespace (workload_lan_rights.go); never a generic right.
	HostNetwork       bool                           `json:"hostNetwork,omitempty"`
	DevicePassthrough *selectedPaaSDevicePassthrough `json:"devicePassthrough,omitempty"`
	Devices           []selectedPaaSDevice           `json:"devices,omitempty"`
	// Accelerator is the GPU grant of the module's selected accelerator
	// profile (workload_accelerators.go); absent on every CPU component.
	Accelerator  *selectedPaaSAccelerator  `json:"accelerator,omitempty"`
	PeerNetworks []selectedPaaSPeerNetwork `json:"peerNetworks,omitempty"`
	// CompanionEnvironment is the catalog-declared wiring to selected add-ons;
	// rendered bundles carry only the materialized environment.
	CompanionEnvironment []selectedPaaSCompanionEnvironment `json:"companionEnvironment,omitempty"`
	// CompanionSecretEnvironment is the catalog-declared binding of variables
	// to selected add-ons' custody secret slots; rendered bundles carry only
	// the materialized secretEnvironment entries and their companion slots.
	CompanionSecretEnvironment []selectedPaaSCompanionSecretEnvironment `json:"companionSecretEnvironment,omitempty"`
	// Home identity rights: server-side reach of Pocket ID and its client.
	HomeIdentityAccess *selectedPaaSHomeIdentityAccess `json:"homeIdentityAccess,omitempty"`
	PocketIDClient     *selectedPaaSPocketIDClient     `json:"pocketIDClient,omitempty"`
	JellyfinSSOPlugin  *JellyfinSSOPluginDescriptor    `json:"jellyfinSSOPlugin,omitempty"`
	HomeAssistantOIDC  *HomeAssistantOIDCDescriptor    `json:"homeAssistantOIDC,omitempty"`
	// HomeAssistantNotify is the opt-in kombify notify right (Home Assistant
	// only): declared by the catalog, carried by a bundle only while enabled.
	HomeAssistantNotify *HomeAssistantNotifyDescriptor `json:"homeAssistantNotify,omitempty"`
	// Custody-file rights: a credential delivered as a custody file and the
	// variable that starts the application paused after a restore.
	SecretFiles                  []selectedPaaSSecretFile `json:"secretFiles,omitempty"`
	RestoreActivationEnvironment map[string]string        `json:"restoreActivationEnvironment,omitempty"`
}

// selectedPaaSSecretFile is one custody secret delivered as a read-only file.
type selectedPaaSSecretFile struct {
	Slot            string `json:"slot"`
	Target          string `json:"target"`
	PathEnvironment string `json:"pathEnvironment"`
	UID             int    `json:"uid"`
	GID             int    `json:"gid"`
}

type selectedPaaSHomeIdentityAccess struct {
	CABundleTarget      string   `json:"caBundleTarget"`
	CABundleEnvironment []string `json:"caBundleEnvironment"`
}

type selectedPaaSPocketIDClient struct {
	Public        bool                                     `json:"publicClient,omitempty"`
	CallbackPath  string                                   `json:"callbackPath,omitempty"`
	CallbackURLs  []string                                 `json:"callbackURLs,omitempty"`
	Environment   map[string]string                        `json:"environment"`
	Configuration *selectedPaaSPocketIDClientConfiguration `json:"configuration,omitempty"`
}

type selectedPaaSPocketIDClientConfiguration struct {
	Target string `json:"target"`
	Body   string `json:"body"`
}

// selectedPaaSPeerNetwork names the internal network of another workload an
// add-on component joins on the same node.
type selectedPaaSPeerNetwork struct {
	WorkloadRef string `json:"workloadRef"`
	NetworkRef  string `json:"networkRef"`
}

type selectedPaaSLANListener struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	// SettingRef names the owner setting that turns the listener on; empty
	// means the listener is on with its module (the SpeechKit server only).
	SettingRef string `json:"settingRef,omitempty"`
}

type selectedPaaSDevicePassthrough struct {
	SettingRef string `json:"settingRef"`
	Target     string `json:"target"`
}

type selectedPaaSDevice struct {
	HostPath string `json:"hostPath"`
	Target   string `json:"target"`
}

type selectedPaaSPublishedPort struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
}

// selectedPaaSRuntimeLimits is the declared per-container ceiling. Absent
// means the component declared none and none is rendered.
type selectedPaaSRuntimeLimits struct {
	MemoryLimit       string  `json:"memoryLimit,omitempty"`
	MemoryReservation string  `json:"memoryReservation,omitempty"`
	CPUs              float64 `json:"cpus,omitempty"`
}

type selectedPaaSServiceEndpoint struct {
	ServiceRef              string   `json:"serviceRef"`
	UpstreamProtocol        string   `json:"upstreamProtocol"`
	TargetPort              int      `json:"targetPort"`
	RequiredPrivilege       string   `json:"requiredPrivilege"`
	IngressAuth             string   `json:"ingressAuth,omitempty"`
	AllowedIngressProtocols []string `json:"allowedIngressProtocols"`
	AllowedExposures        []string `json:"allowedExposures"`
	OriginSelector          string   `json:"originSelector"`
	HealthRef               string   `json:"healthRef"`
	Data                    struct {
		BindingRef      string   `json:"bindingRef"`
		RequiredClasses []string `json:"requiredClasses"`
		Locality        string   `json:"locality"`
	} `json:"data"`
}

type selectedPaaSWorkloadBundle struct {
	LocalNetwork  *runtimeprofile.LocalNetwork     `json:"localNetwork,omitempty"`
	APIVersion    string                           `json:"apiVersion"`
	Kind          string                           `json:"kind"`
	DataProfile   runtimeprofile.DataProfile       `json:"dataProfile,omitempty"`
	OfflineBundle *runtimeprofile.OfflineBundleRef `json:"offlineBundle,omitempty"`
	Workload      struct {
		Ref            string `json:"ref"`
		AlternativeRef string `json:"alternativeRef"`
		ModuleRef      string `json:"moduleRef"`
		Release        string `json:"release"`
		Delivery       string `json:"delivery"`
		EntryComponent string `json:"entryComponentRef"`
		// ReleaseOverride is the effective entry pin when the plan selected
		// another release than the catalog default (workload_release.go).
		ReleaseOverride *WorkloadReleaseOverride `json:"releaseOverride,omitempty"`
	} `json:"workload"`
	Target struct {
		SiteRef     string `json:"siteRef"`
		NodeRef     string `json:"nodeRef"`
		InstanceRef string `json:"instanceRef"`
	} `json:"target"`
	Ownership struct {
		ExecutionAdapter  string `json:"executionAdapter"`
		ProviderLifecycle string `json:"providerLifecycle"`
		Credentials       string `json:"credentials"`
	} `json:"ownership"`
	SecretRefs    map[string]string              `json:"secretRefs"`
	Components    []selectedPaaSRuntimeComponent `json:"components"`
	Route         selectedPaaSServiceEndpoint    `json:"route"`
	DeliveryRoute *applicationDeliveryRoute      `json:"deliveryRoute,omitempty"`
	ConfigFiles   []selectedPaaSConfigFile       `json:"configFiles,omitempty"`
	// ComputeProfile is an optional compiler-owned resource body. Only a
	// workload whose renderer explicitly admits it may carry this projection.
	ComputeProfile json.RawMessage `json:"computeProfile,omitempty"`
	// DaemonSocketPath is the approved Docker socket of an ADR-0043 lifecycle
	// owner; absent for every other workload.
	DaemonSocketPath string `json:"daemonSocketPath,omitempty"`
}

type selectedPaaSConfigFile struct {
	Path string `json:"path"`
	Body string `json:"body"`
}

// SelectedPaaSWorkloadComponentDescriptor is the immutable component identity
// every external selected-PaaS adapter must observe after applying a bundle.
type SelectedPaaSWorkloadComponentDescriptor struct {
	ID            string
	Lifecycle     string
	HealthFailure string
	ImageRef      string
	ImageDigest   string
}

// ImmichWorkloadBundleDescriptor is the safe, credential-free projection of
// one validated Immich workload artifact. SecretRef is an opaque reference;
// this package never resolves or accepts secret material.
type ImmichWorkloadBundleDescriptor struct {
	WorkloadRef string
	ModuleRef   string
	Release     string
	SiteRef     string
	NodeRef     string
	InstanceRef string
	SecretRef   string
	Components  []SelectedPaaSWorkloadComponentDescriptor
	Route       ApplicationDeliveryRouteDescriptor
}

// ParseImmichWorkloadBundle validates the closed generated artifact before a
// runtime adapter can consume it. No provider, endpoint, credential, daemon,
// socket, lease, generation, or lifecycle authority exists in this schema.
func ParseImmichWorkloadBundle(data []byte) (ImmichWorkloadBundleDescriptor, error) {
	path := "immichWorkloadBundle"
	var bundle selectedPaaSWorkloadBundle
	if err := decodeStrict(data, &bundle); err != nil {
		return ImmichWorkloadBundleDescriptor{}, wrap(ErrInvalidPlan, path, "decode closed Immich workload bundle", err)
	}
	if bundle.APIVersion != "stackkit.workload-bundle/v2" || bundle.Kind != "ImmichWorkloadBundle" ||
		bundle.Workload.Ref != "photos" || bundle.Workload.AlternativeRef != "immich" || (bundle.Workload.ModuleRef != immichWorkloadModuleID && bundle.Workload.ModuleRef != immichLiteWorkloadModuleID) ||
		bundle.Workload.Release != "v3.3.4" || bundle.Workload.Delivery != "application-adapter" || bundle.Workload.EntryComponent != "immich-server" ||
		bundle.Ownership.ExecutionAdapter != "selected-application-adapter" || bundle.Ownership.ProviderLifecycle != "not-owned" || bundle.Ownership.Credentials != "opaque-references-only" {
		return ImmichWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path, "workload or ownership identity differs from the closed Immich v3.3.4 contract")
	}
	if len(bundle.SecretRefs) != 1 || !validSecretReference(bundle.SecretRefs["database-password"]) {
		return ImmichWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path+".secretRefs", "requires exactly one opaque database-password reference")
	}
	componentsJSON, err := json.Marshal(bundle.Components)
	if err != nil {
		return ImmichWorkloadBundleDescriptor{}, wrap(ErrInvalidPlan, path+".components", "canonicalize component graph", err)
	}
	components, err := validateImmichRuntimeComponents(componentsJSON, path+".components")
	if err != nil {
		return ImmichWorkloadBundleDescriptor{}, err
	}
	if bundle.Workload.ModuleRef == immichLiteWorkloadModuleID {
		if err := validateImmichLiteComponents(components, path+".components"); err != nil {
			return ImmichWorkloadBundleDescriptor{}, err
		}
	}
	if err := validateImmichNativeOIDC(components, path+".components"); err != nil {
		return ImmichWorkloadBundleDescriptor{}, err
	}
	if len(bundle.ConfigFiles) != 0 {
		return ImmichWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path+".configFiles", "Immich runtime configuration belongs to owner-only Pocket ID client custody")
	}
	if err := validateImmichServiceEndpoint(bundle.Route, path+".route"); err != nil {
		return ImmichWorkloadBundleDescriptor{}, err
	}
	if bundle.DeliveryRoute != nil {
		if err := validateParsedApplicationDeliveryRoute(*bundle.DeliveryRoute, bundle.Workload.ModuleRef, "photos", 2283, path+".deliveryRoute"); err != nil {
			return ImmichWorkloadBundleDescriptor{}, err
		}
	}
	descriptor := ImmichWorkloadBundleDescriptor{
		WorkloadRef: bundle.Workload.Ref, ModuleRef: bundle.Workload.ModuleRef, Release: bundle.Workload.Release,
		SiteRef: bundle.Target.SiteRef, NodeRef: bundle.Target.NodeRef, InstanceRef: bundle.Target.InstanceRef,
		SecretRef: bundle.SecretRefs["database-password"], Components: make([]SelectedPaaSWorkloadComponentDescriptor, len(components)),
	}
	if bundle.DeliveryRoute != nil {
		descriptor.Route = bundle.DeliveryRoute.descriptor()
	}
	for index, component := range components {
		descriptor.Components[index] = SelectedPaaSWorkloadComponentDescriptor{ID: component.ID, Lifecycle: component.Lifecycle, HealthFailure: component.HealthFailure, ImageRef: component.Image.Ref, ImageDigest: component.Image.Digest}
	}
	if err := applySelectedPaaSReleaseOverride(descriptor.ModuleRef, bundle.Workload.EntryComponent, &descriptor.Release, descriptor.Components, bundle.Workload.ReleaseOverride, path+".workload.releaseOverride"); err != nil {
		return ImmichWorkloadBundleDescriptor{}, err
	}
	return descriptor, nil
}

func ImmichWorkloadBundleRendererContract() RendererContract {
	return RendererContract{
		Kind: "native-config", RendererRef: immichWorkloadRendererRef,
		TemplateRef: immichWorkloadTemplateRef, Version: immichWorkloadVersion,
		ContractHash: hashRendererSchema(immichWorkloadRendererSchema),
	}
}

type immichWorkloadBundleRenderer struct{ contract RendererContract }

func newImmichWorkloadBundleRenderer() immichWorkloadBundleRenderer {
	return immichWorkloadBundleRenderer{contract: ImmichWorkloadBundleRendererContract()}
}

func (r immichWorkloadBundleRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bundle, err := validateImmichWorkloadUnit(unit, r.contract, immichWorkloadModuleID, false)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(bundle)
	if err != nil {
		return nil, wrap(ErrRendererFailure, "renderer.immich-workload", "marshal governed workload bundle", err)
	}
	data = append(data, '\n')
	return []UnitOutput{{Ref: immichWorkloadOutputRef, Bytes: data}}, nil
}

//nolint:gocyclo // Keep the complete workload authority check at one auditable boundary.
func validateImmichWorkloadUnit(unit RenderUnit, contract RendererContract, moduleID string, omitML bool) (selectedPaaSWorkloadBundle, error) {
	path := "resolvedPlan.modules." + moduleID + ".renderUnits." + immichWorkloadUnitID
	if unit.ModuleID() != moduleID || unit.ID() != immichWorkloadUnitID {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path, "renderer accepts only %s/%s", moduleID, immichWorkloadUnitID)
	}
	if unit.Kind() != contract.Kind || unit.RendererRef() != contract.RendererRef || unit.TemplateRef() != contract.TemplateRef || unit.Version() != contract.Version || unit.ContractHash() != contract.ContractHash {
		return selectedPaaSWorkloadBundle{}, fail(ErrOutputChanged, path, "render-unit implementation identity differs from the registered Immich workload contract")
	}
	if unit.RuntimeKind() != "container" || unit.RuntimeDelivery() != "application-adapter" {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".runtime", "Immich requires exact container/application-adapter delivery")
	}
	engine, hasEngine := unit.RuntimeEngine()
	imageRef, hasImage := unit.ContainerImageRef()
	imageDigest, hasDigest := unit.ContainerImageDigest()
	entryComponent, hasEntry := unit.RuntimeEntryComponentRef()
	if !hasEngine || engine != "docker" || !hasImage || imageRef != "ghcr.io/immich-app/immich-server:v3.3.4" || !hasDigest || imageDigest != "sha256:f6475c58b07a8d89ec845aa8782731d36656c3c17d943e0a101dc6ed99a2e53f" || !hasEntry || entryComponent != "immich-server" {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".runtime", "runtime identity must match the exact governed Immich v3.3.4 entry component")
	}
	siteRef, hasSite := unit.SiteRef()
	nodeRef, hasNode := unit.NodeRef()
	if unit.InstanceScope() != "node-local" || !hasSite || !hasNode {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".instances", "Immich requires one exact node-local target")
	}
	if !exactStringList(unit.LogicalSiteRefs(), []string{siteRef}) || !exactStringList(unit.LogicalNodeRefs(), []string{nodeRef}) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".instances", "logical placement must close over the exact rendered target")
	}
	_, hasDaemonRef := unit.DaemonRef()
	_, hasDaemonInstance := unit.DaemonInstanceRef()
	_, hasDaemonEngine := unit.DaemonEngine()
	_, hasDaemonSocket := unit.DaemonSocketPath()
	if hasDaemonRef || hasDaemonInstance || hasDaemonEngine || hasDaemonSocket {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".instances", "selected-PaaS workloads do not receive daemon or socket authority")
	}
	deliveryRoute, err := validateApplicationDeliveryRouteInput(unit, moduleID, "photos", 2283, path+".inputs")
	if err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	if !exactStringList(unit.SecretInputRefs(), []string{"database-password"}) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".secretInputRefs", "requires exactly the database-password secret slot")
	}
	secretRefs := map[string]string{}
	if err := decodeStrict(unit.SecretRefsJSON(), &secretRefs); err != nil || len(secretRefs) != 1 || !validSecretReference(secretRefs["database-password"]) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".secretRefs", "requires one opaque database-password reference and no secret material")
	}
	if !emptyJSONArray(unit.ProvidedInterfacesJSON()) || !emptyJSONArray(unit.RequiredInterfacesJSON()) || !emptyJSONArray(unit.PrivilegedInterfaceApprovalsJSON()) || !emptyJSONArray(unit.RuntimeNetworkBindingsJSON()) {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".interfaces", "selected-PaaS bundle receives no host, socket, or runtime-network authority")
	}
	var placement struct {
		Scope       string `json:"scope"`
		Cardinality string `json:"cardinality"`
	}
	if err := decodeStrict(unit.PlacementJSON(), &placement); err != nil || placement.Scope != "node-local" || placement.Cardinality != "one-per-node" {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".placement", "requires exact node-local/one-per-node placement")
	}
	wantOutput := immichWorkloadOutputRef
	if moduleID == immichLiteWorkloadModuleID {
		wantOutput = immichLiteWorkloadOutputRef
	}
	if outputs := unit.DeclaredOutputs(); len(outputs) != 1 || outputs[0] != wantOutput {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".outputs", "requires exactly output %q", wantOutput)
	}
	components, err := validateImmichRuntimeComponents(unit.RuntimeComponentsJSON(), path+".runtime.components")
	if err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	if omitML {
		if err := validateImmichLiteComponents(components, path+".runtime.components"); err != nil {
			return selectedPaaSWorkloadBundle{}, err
		}
	}
	if err := validateImmichNativeOIDC(components, path+".runtime.components"); err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	var endpoints []selectedPaaSServiceEndpoint
	if err := decodeStrict(unit.ServiceEndpointsJSON(), &endpoints); err != nil || len(endpoints) != 1 {
		return selectedPaaSWorkloadBundle{}, fail(ErrInvalidPlan, path+".serviceEndpoints", "requires one exact photos endpoint")
	}
	endpoint := endpoints[0]
	if err := validateImmichServiceEndpoint(endpoint, path+".serviceEndpoints"); err != nil {
		return selectedPaaSWorkloadBundle{}, err
	}
	bundle := selectedPaaSWorkloadBundle{APIVersion: "stackkit.workload-bundle/v2", Kind: "ImmichWorkloadBundle", SecretRefs: secretRefs, Components: components, Route: endpoint, DeliveryRoute: deliveryRoute}
	bundle.Workload.Ref = "photos"
	bundle.Workload.AlternativeRef = "immich"
	bundle.Workload.ModuleRef = moduleID
	bundle.Workload.Release = "v3.3.4"
	bundle.Workload.Delivery = "application-adapter"
	bundle.Workload.EntryComponent = entryComponent
	bundle.Target.SiteRef, bundle.Target.NodeRef, bundle.Target.InstanceRef = siteRef, nodeRef, unit.InstanceID()
	bundle.Ownership.ExecutionAdapter = "selected-application-adapter"
	bundle.Ownership.ProviderLifecycle = "not-owned"
	bundle.Ownership.Credentials = "opaque-references-only"
	return bundle, nil
}

func validateImmichNativeOIDC(components []selectedPaaSRuntimeComponent, path string) error {
	for _, component := range components {
		if component.ID != "immich-server" {
			continue
		}
		access, client := component.HomeIdentityAccess, component.PocketIDClient
		if access == nil || access.CABundleTarget != "/etc/stackkit/ca-bundle.pem" ||
			!exactStringList(access.CABundleEnvironment, []string{"NODE_EXTRA_CA_CERTS"}) {
			return fail(ErrInvalidPlan, path, "Immich must trust Pocket ID through its own Node.js CA root")
		}
		if client == nil || client.CallbackPath != "" || !exactStringList(client.CallbackURLs, immichOIDCCallbackURLs) ||
			!reflect.DeepEqual(client.Environment, map[string]string{"IMMICH_CONFIG_FILE": immichOIDCConfigTarget}) ||
			client.Configuration == nil || client.Configuration.Target != immichOIDCConfigTarget || client.Configuration.Body != immichOIDCConfigBody {
			return fail(ErrInvalidPlan, path, "Immich requires its exact Pocket ID callbacks and owner-only native OAuth configuration")
		}
		return nil
	}
	return fail(ErrInvalidPlan, path, "Immich server component is absent")
}

func validateImmichLiteComponents(components []selectedPaaSRuntimeComponent, path string) error {
	for _, component := range components {
		if component.ID == "immich-server" && component.Environment["IMMICH_MACHINE_LEARNING_ENABLED"] != "false" {
			return fail(ErrInvalidPlan, path, "lite Immich must disable machine-learning work on the server")
		}
		if component.ID == "immich-machine-learning" || component.Role == "machine-learning" {
			return fail(ErrInvalidPlan, path, "lite Immich omits machine-learning")
		}
		if _, exists := component.Environment["IMMICH_MACHINE_LEARNING_URL"]; exists {
			return fail(ErrInvalidPlan, path, "lite Immich omits machine-learning URL")
		}
		for _, dep := range component.DependsOn {
			if dep == "immich-machine-learning" {
				return fail(ErrInvalidPlan, path, "lite Immich omits machine-learning")
			}
		}
	}
	return nil
}

func validateImmichServiceEndpoint(endpoint selectedPaaSServiceEndpoint, path string) error {
	if endpoint.ServiceRef != "photos" || endpoint.UpstreamProtocol != "http" || endpoint.TargetPort != 2283 || endpoint.RequiredPrivilege != "user" || endpoint.OriginSelector != "control-authority-site" || endpoint.HealthRef != "immich-http" || !validBundleApplicationIngressAuth(endpoint.IngressAuth) || endpoint.Data.BindingRef != "photos" || endpoint.Data.Locality != "primary-site" || !exactStringList(endpoint.Data.RequiredClasses, []string{"personal"}) || !exactStringList(endpoint.AllowedIngressProtocols, []string{"http", "https"}) || !sameStringSet(endpoint.AllowedExposures, []string{"local", "remote-private", "public"}) {
		return fail(ErrInvalidPlan, path, "photos route authority differs from the governed Immich endpoint")
	}
	return nil
}

func validateImmichRuntimeComponents(raw []byte, path string) ([]selectedPaaSRuntimeComponent, error) {
	var components []selectedPaaSRuntimeComponent
	if err := decodeStrict(raw, &components); err != nil {
		return nil, wrap(ErrInvalidPlan, path, "decode closed component graph", err)
	}
	sort.Slice(components, func(i, j int) bool { return components[i].ID < components[j].ID })
	for index := range components {
		component := &components[index]
		if component.HealthFailure == "" {
			// Bundles generated before the v3.1 component contract are blocking.
			component.HealthFailure = "blocking"
		}
		for key := range component.Environment {
			lower := strings.ToLower(key)
			if strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") || strings.Contains(lower, "key") {
				return nil, fail(ErrInvalidPlan, path+"["+component.ID+"].environment."+key, "credential-like values must use secretEnvironment")
			}
		}
		if !validSHA256(component.Image.Digest) || component.ID == "" ||
			(component.HealthFailure != "blocking" && component.HealthFailure != "degraded") {
			return nil, fail(ErrInvalidPlan, path, "components must have exact immutable identities in canonical ID order")
		}
	}
	return components, nil
}

func expectedImmichRuntimeComponents() []selectedPaaSRuntimeComponent {
	components := []selectedPaaSRuntimeComponent{
		{ID: "immich-machine-learning", Role: "machine-learning", Lifecycle: "daemon", HealthFailure: "degraded", Image: selectedPaaSRuntimeImage{Ref: "ghcr.io/immich-app/immich-machine-learning:v3.3.4", Digest: "sha256:1ab8674e7cec41009abb3812de62a16cc1917e73d486233a5471b048d26fc14d"}, DependsOn: []string{}, NetworkRefs: []string{"immich-internal"}, Egress: true, Volumes: []selectedPaaSRuntimeVolume{{ID: "model-cache", Target: "/cache", Class: "cache", Backup: false}}, Health: selectedPaaSRuntimeHealth{Kind: "command", Command: []string{"python3", "healthcheck.py"}}, Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "3g", MemoryReservation: "512m"}},
		{ID: "immich-postgres", Role: "database", Lifecycle: "daemon", Image: selectedPaaSRuntimeImage{Ref: "ghcr.io/immich-app/postgres:14-vectorchord0.4.3-pgvectors0.2.0", Digest: "sha256:bcf63357191b76a916ae5eb93464d65c07511da41e3bf7a8416db519b40b1c23"}, DependsOn: []string{}, NetworkRefs: []string{"immich-internal"}, Environment: map[string]string{"POSTGRES_DB": "immich", "POSTGRES_INITDB_ARGS": "--data-checksums", "POSTGRES_USER": "immich"}, SecretEnvironment: map[string]string{"POSTGRES_PASSWORD": "database-password"}, Volumes: []selectedPaaSRuntimeVolume{{ID: "database", Target: "/var/lib/postgresql/data", Class: "persistent", Backup: true}}, Health: selectedPaaSRuntimeHealth{Kind: "command", Command: []string{"pg_isready", "-U", "immich", "-d", "postgres"}}, Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "2g", MemoryReservation: "256m"}},
		{ID: "immich-postgres-init", Role: "database-init", Lifecycle: "one-shot", Image: selectedPaaSRuntimeImage{Ref: "ghcr.io/immich-app/postgres:14-vectorchord0.4.3-pgvectors0.2.0", Digest: "sha256:bcf63357191b76a916ae5eb93464d65c07511da41e3bf7a8416db519b40b1c23"}, DependsOn: []string{"immich-postgres"}, NetworkRefs: []string{"immich-internal"}, Command: []string{"sh", "-c", "until pg_isready -h immich-postgres -U immich -d postgres; do sleep 1; done; psql -h immich-postgres -U immich -d postgres -tAc \"SELECT 1 FROM pg_database WHERE datname = 'immich'\" | grep -q 1 || createdb -h immich-postgres -U immich immich"}, Environment: map[string]string{"PGUSER": "immich"}, SecretEnvironment: map[string]string{"PGPASSWORD": "database-password"}, Health: selectedPaaSRuntimeHealth{Kind: "completion"}, Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "256m"}},
		{ID: "immich-server", Role: "application", Lifecycle: "daemon", Image: selectedPaaSRuntimeImage{Ref: "ghcr.io/immich-app/immich-server:v3.3.4", Digest: "sha256:f6475c58b07a8d89ec845aa8782731d36656c3c17d943e0a101dc6ed99a2e53f"}, DependsOn: []string{"immich-machine-learning", "immich-postgres-init", "immich-valkey"}, NetworkRefs: []string{"immich-internal"}, Environment: map[string]string{"DB_DATABASE_NAME": "immich", "DB_HOSTNAME": "immich-postgres", "DB_PORT": "5432", "DB_USERNAME": "immich", "IMMICH_MACHINE_LEARNING_URL": "http://immich-machine-learning:3003", "REDIS_HOSTNAME": "immich-valkey", "REDIS_PORT": "6379"}, SecretEnvironment: map[string]string{"DB_PASSWORD": "database-password"}, Volumes: []selectedPaaSRuntimeVolume{{ID: "library", Target: "/data", Class: "persistent", Backup: true}}, Health: selectedPaaSRuntimeHealth{Kind: "http", Path: "/api/server/ping", Port: 2283}, Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "3g", MemoryReservation: "512m"}},
		{ID: "immich-valkey", Role: "cache", Lifecycle: "daemon", Image: selectedPaaSRuntimeImage{Ref: "docker.io/valkey/valkey:9", Digest: "sha256:3b55fbaa0cd93cf0d9d961f405e4dfcc70efe325e2d84da207a0a8e6d8fde4f9"}, DependsOn: []string{}, NetworkRefs: []string{"immich-internal"}, Command: []string{"valkey-server"}, Health: selectedPaaSRuntimeHealth{Kind: "command", Command: []string{"redis-cli", "ping"}}, Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "512m", MemoryReservation: "64m"}},
	}
	sort.Slice(components, func(i, j int) bool { return components[i].ID < components[j].ID })
	return components
}

func sameStringSet(left, right []string) bool {
	left = append([]string(nil), left...)
	right = append([]string(nil), right...)
	sort.Strings(left)
	sort.Strings(right)
	return reflect.DeepEqual(left, right)
}

// validBundleApplicationIngressAuth admits application ingress modes that a
// selected-PaaS bundle may project. Catalog I1 routes are TinyAuth
// forward-auth; empty and native remain the CUE default for fixtures that
// have not yet projected the catalog field.
func validBundleApplicationIngressAuth(value string) bool {
	return value == "" || value == "native" || value == "forward-auth"
}
