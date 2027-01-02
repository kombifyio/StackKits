package architecturev2renderer

import (
	"encoding/json"
	"reflect"
	"sort"

	"github.com/kombifyio/stackkits/internal/runtimeprofile"
)

const (
	// WikiRegistrySecretRef is the fixed recipient of sealed Wallet registry grants.
	WikiRegistrySecretRef = "secret://stackkits/wiki/registry-auth"

	// RoundcubeMailboxScriptPath is the governed script `stackkit setup mail`
	// runs through the fixed Compose exec contract to store the owner's
	// mailbox endpoints on the persistent mailbox volume.
	RoundcubeMailboxScriptPath = "/var/roundcube/config/stackkit/mailbox.sh"

	// SingleContainerWorkloadBundleDescriptor is an alias for WorkloadBundleDescriptor.
	immichWorkloadModuleID            = "stackkits-immich-runtime"
	immichLiteWorkloadModuleID        = "stackkits-immich-lite-runtime"
	immichKioskWorkloadModuleID       = "stackkits-immich-kiosk-runtime"
	immichPowerToolsWorkloadModuleID  = "stackkits-immich-power-tools-runtime"
	immichPublicProxyWorkloadModuleID = "stackkits-immich-public-proxy-runtime"
	cloudreveWorkloadModuleID         = "stackkits-cloudreve-runtime"
	vaultwardenWorkloadModuleID       = "stackkits-vaultwarden-runtime"
	jellyfinWorkloadModuleID          = "stackkits-jellyfin-runtime"
	embyWorkloadModuleID              = "stackkits-emby-runtime"
	navidromeWorkloadModuleID         = "stackkits-navidrome-runtime"
	audiobookshelfWorkloadModuleID    = "stackkits-audiobookshelf-runtime"
	esphomeWorkloadModuleID           = "stackkits-esphome-runtime"
	euroofficeWorkloadModuleID        = "stackkits-euro-office-runtime"
	giteaWorkloadModuleID             = "stackkits-gitea-runtime"
	n8nWorkloadModuleID               = "stackkits-n8n-runtime"
	activepiecesWorkloadModuleID      = "stackkits-activepieces-runtime"
	paperlessWorkloadModuleID         = "stackkits-paperless-runtime"
	workbenchHostWorkloadModuleID     = "stackkits-workbench-host-runtime"
	wikiWorkloadModuleID              = "stackkits-wiki-runtime"
	hermesWorkloadModuleID            = "stackkits-hermes-runtime"
	searxngWorkloadModuleID           = "stackkits-searxng-runtime"
	tikaWorkloadModuleID              = "stackkits-tika-runtime"
	doclingWorkloadModuleID           = "stackkits-docling-runtime"
	litellmWorkloadModuleID           = "stackkits-litellm-runtime"
	qdrantWorkloadModuleID            = "stackkits-qdrant-runtime"
)

// SingleContainerWorkloadBundleDescriptor is the credential-free runtime identity of a private service.
type SingleContainerWorkloadBundleDescriptor = WorkloadBundleDescriptor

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
	Public         bool                                     `json:"publicClient,omitempty"`
	WithoutPKCE    bool                                     `json:"withoutPKCE,omitempty"`
	BesideOwnLogin bool                                     `json:"besideOwnLogin,omitempty"`
	CallbackPath   string                                   `json:"callbackPath,omitempty"`
	CallbackURLs   []string                                 `json:"callbackURLs,omitempty"`
	Environment    map[string]string                        `json:"environment"`
	Configuration  *selectedPaaSPocketIDClientConfiguration `json:"configuration,omitempty"`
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
		// ComponentReleaseOverrides are the effective pins of the companion
		// databases and caches the plan moved (workload_companion_release.go).
		ComponentReleaseOverrides map[string]WorkloadReleaseOverride `json:"componentReleaseOverrides,omitempty"`
		// MemoryLimitOverrides are the raised limits by component
		// (workload_memory_limit.go).
		MemoryLimitOverrides map[string]string `json:"memoryLimitOverrides,omitempty"`
		// Settings are the owner settings the module realizes itself, as text
		// (workload_module_settings.go).
		Settings map[string]string `json:"settings,omitempty"`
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
