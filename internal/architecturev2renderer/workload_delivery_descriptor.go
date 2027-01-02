package architecturev2renderer

import (
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
)

// ApplicationDeliveryComponentDescriptor is the complete non-secret
// container contract consumed by the standalone Compose adapter.
type ApplicationDeliveryComponentDescriptor struct {
	// SettingFiles are public files the applied settings mount read-only, by
	// their path in the container.
	SettingFiles map[string]string

	ID                string
	Role              string
	Lifecycle         string
	HealthFailure     string
	ImageRef          string
	ImageID           string
	ImageDigest       string
	DependsOn         []string
	NetworkRefs       []string
	Egress            bool
	OwnerEnvironment  map[string]string
	Command           []string
	Entrypoint        []string
	Environment       map[string]string
	SecretEnvironment map[string]string
	Volumes           []ApplicationDeliveryVolumeDescriptor
	HealthKind        string
	HealthPath        string
	HealthPort        int
	HealthCommand     []string
	Resources         *ApplicationDeliveryResourcesDescriptor
	// RouteHostLoopback resolves the workload route host to loopback inside
	// this component (ADR-0043, a game-node Panel only).
	RouteHostLoopback bool
	// DockerLifecycleOwner receives the approved Docker socket (ADR-0043,
	// a game-node Wings only).
	DockerLifecycleOwner bool
	// PublishedTCPPorts are bound on every host address (ADR-0046, Stalwart
	// only). RouteHostEnvironment names variables that receive the route host
	// and ACMETLSALPNPort the listener that answers TLS-ALPN-01 challenges.
	PublishedTCPPorts    []int
	RouteHostEnvironment []string
	ACMETLSALPNPort      int
	// LANListeners are published on every host address and Devices passed
	// through; both exist only when the owner enabled their workload setting.
	LANListeners []ApplicationDeliveryLANListener
	Devices      []ApplicationDeliveryDevice
	// HostNetwork runs the governed LAN announcer in the host's network
	// namespace; it then has no network of its own.
	HostNetwork bool
	// Accelerator is the GPU grant of the module's selected accelerator
	// profile; nil for every CPU component.
	Accelerator *ApplicationDeliveryAccelerator
	// SandboxRuntime is the host container runtime the component runs under
	// ("runsc" for the governed agent harness); empty means the daemon default.
	SandboxRuntime string
	// HostKernelCapabilities are Linux kernel device interfaces required by
	// governed ephemeral test-emulator components ("kvm", "android-binder").
	HostKernelCapabilities []string
	// PeerNetworks are internal networks of other workloads on the node this
	// add-on component joins; governed per module.
	PeerNetworks []ApplicationDeliveryPeerNetwork
	// HomeIdentityAccess and PocketIDClient are the governed native OIDC
	// rights of the component (nil when not declared).
	JellyfinSSOPlugin *JellyfinSSOPluginDescriptor
	HomeAssistantOIDC *HomeAssistantOIDCDescriptor
	// HomeAssistantNotify is the owner-enabled kombify notify right; the node
	// adapter binds its address and secret at Apply.
	HomeAssistantNotify *HomeAssistantNotifyDescriptor
	HomeIdentityAccess  *ApplicationDeliveryHomeIdentityAccess
	PocketIDClient      *ApplicationDeliveryPocketIDClient
	// SecretFiles are custody secrets mounted read-only as files, and
	// RestoreActivationEnvironment names variables that are "true" only when
	// restore activation created the container (governed per module).
	SecretFiles                  []ApplicationDeliverySecretFile
	RestoreActivationEnvironment []string
	// StopSignal and Init are the governed stop behavior (empty and false
	// keep the image's own stop signal and PID 1).
	StopSignal string
	Init       bool
	// OwnConfigFiles are the reviewed configuration files of one service of an
	// own application (homelab.own-application/v5), mounted read-only. Their
	// secret references resolve through SecretEnvironment.
	OwnConfigFiles []ownapplication.ConfigFile
}

// ApplicationDeliverySecretFile is one custody secret slot delivered as a
// read-only file at Target, owned by UID and GID; PathEnvironment receives
// the file path.
type ApplicationDeliverySecretFile struct {
	Slot            string
	Target          string
	PathEnvironment string
	UID             int
	GID             int
}

// ApplicationDeliveryPeerNetwork is one governed internal network of another
// workload on the same node.
type ApplicationDeliveryPeerNetwork struct {
	WorkloadRef string
	NetworkRef  string
}

// ApplicationDeliveryLANListener is one owner-enabled non-HTTP LAN listener.
type ApplicationDeliveryLANListener struct {
	Port     int
	Protocol string
}

// ApplicationDeliveryOwnPublishedPort is one admitted host port of an adopted
// own application; an empty HostIP binds every host address.
type ApplicationDeliveryOwnPublishedPort struct {
	HostIP        string
	HostPort      int
	ContainerPort int
	Protocol      string
}

// ApplicationDeliveryOwnEgressTarget is one admitted per-app IPv4 egress
// allowlist target (LAN or API host:port/protocol) enforced by ownappfirewall.
type ApplicationDeliveryOwnEgressTarget struct {
	Host     string
	Port     int
	Protocol string
}

// ApplicationDeliveryOwnRoute is one web address of an own application and the
// component that serves it.
type ApplicationDeliveryOwnRoute struct {
	Component string
	Route     ApplicationDeliveryRouteDescriptor
}

// ApplicationDeliveryDevice is one owner-chosen host device passthrough.
type ApplicationDeliveryDevice struct {
	HostPath string
	Target   string
}

// ApplicationDeliveryResourcesDescriptor is the declared per-container ceiling
// carried through to the adapter. Nil means the component declared none.
type ApplicationDeliveryResourcesDescriptor struct {
	MemoryLimit       string
	MemoryReservation string
	CPUs              float64
	// PidsLimit is the process ceiling of an own application's container.
	PidsLimit int `json:",omitempty"`
}

func resourcesDescriptor(limits *selectedPaaSRuntimeLimits) *ApplicationDeliveryResourcesDescriptor {
	if limits == nil {
		return nil
	}
	return &ApplicationDeliveryResourcesDescriptor{
		MemoryLimit: limits.MemoryLimit, MemoryReservation: limits.MemoryReservation, CPUs: limits.CPUs,
	}
}

type ApplicationDeliveryVolumeDescriptor struct {
	HostPath string
	ID       string
	Target   string
	Class    string
	Backup   bool
	ReadOnly bool
	// SelfPath also mounts the named volume at its own host path.
	SelfPath bool
	// SharedFromComponent/SharedFromVolume name the owning component volume.
	SharedFromComponent string
	SharedFromVolume    string
}

// ComposeName resolves shared mounts to the volume owned by the source component.
func (v ApplicationDeliveryVolumeDescriptor) ComposeName(componentID string) string {
	if v.SharedFromComponent != "" {
		return engine.AppModuleComposeVolumeName(v.SharedFromComponent, v.SharedFromVolume)
	}
	return engine.AppModuleComposeVolumeName(componentID, v.ID)
}

// ApplicationDeliveryBundleDescriptor is the validated provider-neutral
// workload graph used by the StackKits-owned standalone adapter.
type ApplicationDeliveryBundleDescriptor struct {
	OwnApplication bool
	// OwnApplicationProject is an own application of several declared services
	// (homelab.own-application/v3 and v5); each has its own container identity.
	OwnApplicationProject bool
	// OwnApplicationFirewalled puts an own application on its managed host
	// firewall bridge (fixed MAC, IPv6 off, restore unit and watcher) instead of
	// an internal-only network. It holds with outbound Internet, published
	// ports, explicit egress allowlist targets, or any combination;
	// OwnApplicationOutbound additionally grants public IPv4 egress.
	OwnApplicationFirewalled bool
	OwnApplicationOutbound   bool
	// OwnApplicationPorts are the host ports an adopted own application keeps
	// publishing (homelab.own-application/v4); only its entry publishes them.
	OwnApplicationPorts []ApplicationDeliveryOwnPublishedPort
	// OwnApplicationEgressAllowlist are explicit IPv4 host:port/protocol
	// destinations the firewalled application may initiate connections to.
	OwnApplicationEgressAllowlist []ApplicationDeliveryOwnEgressTarget
	// OwnApplicationRoutes are the further web addresses of an own application
	// (homelab.own-application/v5) beside Route, each on its own component.
	OwnApplicationRoutes []ApplicationDeliveryOwnRoute
	LocalNetwork         *runtimeprofile.LocalNetwork
	DataProfile          runtimeprofile.DataProfile
	OfflineBundle        *runtimeprofile.OfflineBundleRef
	// RequiredPrivilege is the verified catalog service endpoint admission.
	RequiredPrivilege string
	WorkloadRef       string
	ModuleRef         string
	Release           string
	EntryComponent    string
	SiteRef           string
	NodeRef           string
	InstanceRef       string
	SecretRefs        map[string]string
	// Settings are the recorded owner settings the module realizes itself;
	// Components already carry their effect.
	Settings    map[string]string
	Components  []ApplicationDeliveryComponentDescriptor
	ConfigFiles []ApplicationDeliveryConfigFileDescriptor
	Route       ApplicationDeliveryRouteDescriptor
	// ServicePort is the declared target port of the workload service endpoint
	// (used to probe unrouted TCP-service workloads such as Redroid ADB 5555).
	ServicePort int
	// DaemonSocketPath is set only for an ADR-0043 lifecycle-owner workload.
	DaemonSocketPath string
}

type ApplicationDeliveryConfigFileDescriptor struct {
	Path string
	Body string
}

// OwnRoutes lists every web address of an own application, the one on the
// application's own hostname first.
func (bundle ApplicationDeliveryBundleDescriptor) OwnRoutes() []ApplicationDeliveryOwnRoute {
	return append([]ApplicationDeliveryOwnRoute{{Component: bundle.EntryComponent, Route: bundle.Route}}, bundle.OwnApplicationRoutes...)
}

// StandaloneComposeConfigRelPath is the portable owner-workspace path used by
// the standalone Compose adapter for one container-visible configuration file.
// The naming rule belongs to the delivery contract so custody and execution
// cannot derive different paths for the same generated file.
func StandaloneComposeConfigRelPath(containerPath string) string {
	return "files/" + strings.ReplaceAll(strings.TrimPrefix(containerPath, "/"), "/", "_")
}

// SignInBesideOwnLogin reports an application whose home sign-in stands beside a
// password of its own: no step may keep it from running because that sign-in is
// missing.
func (bundle ApplicationDeliveryBundleDescriptor) SignInBesideOwnLogin() bool {
	return slices.ContainsFunc(bundle.Components, func(component ApplicationDeliveryComponentDescriptor) bool {
		return component.PocketIDClient != nil && component.PocketIDClient.BesideOwnLogin
	})
}

// RegistersOwnSignIn reports an application that signs people in itself: it
// registers a client with the Pocket ID of the server it runs on, next to the
// protected sign-in in front of its route.
func (bundle ApplicationDeliveryBundleDescriptor) RegistersOwnSignIn() bool {
	for _, component := range bundle.Components {
		if component.PocketIDClient != nil || component.HomeAssistantOIDC != nil {
			return true
		}
	}
	return false
}
