package architecturev2renderer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/kombifyio/stackkits/foundation"
	"net"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/kombifyio/stackkits/internal/householdapps"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
)

const (
	applicationDeliveryRouteInputRef    = "delivery-route"
	applicationDeliveryRouteSourceRef   = "network.moduleRoute"
	applicationDeliveryRouteValueType   = "authority-bound-module-route-v1"
	applicationDeliveryRouteCardinality = "single"
)

// applicationHTTPSRootURL projects one validated delivery route for native
// application links. Runtime loopback ports and request headers are not URL
// authorities. Files and Git share this projection.
func applicationHTTPSRootURL(route *applicationDeliveryRoute) (string, error) {
	if route == nil || route.Host == "" || route.Protocol != "https" || !route.TLS.Required {
		return "", fail(ErrInvalidPlan, "application.deliveryRoute", "native application links require a declared HTTPS route")
	}
	host := route.Host
	if route.Port != 0 && route.Port != 443 {
		host = net.JoinHostPort(host, strconv.Itoa(route.Port))
	}
	return (&url.URL{Scheme: "https", Host: host, Path: strings.TrimRight(route.Path, "/") + "/"}).String(), nil
}

type applicationDeliveryTLS struct {
	Required           bool   `json:"required"`
	Mode               string `json:"mode"`
	MinVersion         string `json:"minVersion,omitempty"`
	ProfileRef         string `json:"profileRef,omitempty"`
	IssuerRef          string `json:"issuerRef,omitempty"`
	OwnerCapabilityRef string `json:"ownerCapabilityRef,omitempty"`
}

// applicationDeliveryRoute preserves the complete compiler-owned, secret-safe
// route projection in the workload artifact. Complex backend, health, access,
// and capability bodies remain opaque to the renderer but are checked for
// forbidden authority and remain covered by the artifact digest.
type applicationDeliveryRoute struct {
	CoreModuleRef         string                     `json:"coreModuleRef,omitempty"`
	ID                    string                     `json:"id"`
	ServiceRef            string                     `json:"serviceRef"`
	ModuleRef             string                     `json:"moduleRef"`
	Exposure              string                     `json:"exposure"`
	Protocol              string                     `json:"protocol"`
	UpstreamProtocol      string                     `json:"upstreamProtocol"`
	HealthGateRef         string                     `json:"healthGateRef"`
	BackendPoolRef        string                     `json:"backendPoolRef"`
	OriginSelector        string                     `json:"originSelector"`
	OriginSiteRefs        []string                   `json:"originSiteRefs"`
	OriginSiteRef         string                     `json:"originSiteRef,omitempty"`
	OriginSelection       json.RawMessage            `json:"originSelection,omitempty"`
	Port                  int                        `json:"port"`
	TargetPort            int                        `json:"targetPort"`
	Host                  string                     `json:"host,omitempty"`
	Addresses             []rawServiceRouteAddressV1 `json:"addresses,omitempty"`
	LANSignIn             string                     `json:"lanSignIn,omitempty"`
	LANSignInZone         string                     `json:"lanSignInZone,omitempty"`
	Path                  string                     `json:"path,omitempty"`
	OriginNodeRefs        []string                   `json:"originNodeRefs"`
	BackendPool           json.RawMessage            `json:"backendPool"`
	HealthProbe           json.RawMessage            `json:"healthProbe"`
	CapabilityAuthorities json.RawMessage            `json:"capabilityAuthorities"`
	Access                json.RawMessage            `json:"access"`
	IngressAuth           string                     `json:"ingressAuth,omitempty"`
	TLS                   applicationDeliveryTLS     `json:"tls"`
}

// ApplicationDeliveryRouteDescriptor is the non-secret route identity every
// Coolify or standalone adapter must observe after Apply.
//
// Audience is the explicit application-wide access decision. It is omitted
// from every marshalled artifact while no decision exists, so a plan without a
// decision renders exactly the bytes origin/main rendered.
type ApplicationDeliveryRouteDescriptor struct {
	CoreModuleRef         string
	ID                    string
	ServiceRef            string
	ModuleRef             string
	Exposure              string
	Protocol              string
	UpstreamProtocol      string
	HealthGateRef         string
	BackendPoolRef        string
	Host                  string
	Path                  string
	Port                  int
	TargetPort            int
	TLSRequired           bool
	TLSMode               string
	TLSMinVersion         string
	TLSProfileRef         string
	TLSIssuerRef          string
	TLSOwnerCapabilityRef string
	IngressAuth           string
	// AdditionalHosts are the service's non-primary addresses
	// (#ServiceRouteAddressV1): every one is an active origin whose Pocket ID
	// callbacks, CSRF origins and trusted domains are registered with Host's.
	AdditionalHosts []string `json:"additionalHosts,omitempty"`
	// LANGateSession routes the LAN listener through the Access Gate alone:
	// no TinyAuth zone serves the host (#ResolvedServiceRouteV2.lanSignIn).
	LANGateSession bool `json:"lanGateSession,omitempty"`
	// LANForwardAuthMiddleware is the LAN forward-auth middleware of a host
	// on an owned zone (#ResolvedServiceRouteV2.lanSignInZone): that zone's
	// own TinyAuth, never the primary one (#1507). Empty for the primary
	// zone and for a Gate-session host.
	LANForwardAuthMiddleware string                  `json:"lanForwardAuthMiddleware,omitempty"`
	Audience                 *householdapps.Audience `json:"audience,omitempty"`
	// Embed is true when the application's catalog presentation allows a
	// kombify.io frame (`embed: "allowed"`). Omitted while false, so every
	// other route renders the bytes it rendered before.
	Embed bool `json:"embed,omitempty"`
}

// ApplicationDeliveryComponentDescriptor is the complete non-secret
// container contract consumed by the standalone Compose adapter.
type ApplicationDeliveryComponentDescriptor struct {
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

// ApplicationDeliveryBundleDescriptor is the validated provider-neutral
// workload graph used by the StackKits-owned standalone adapter.
type ApplicationDeliveryBundleDescriptor struct {
	OwnApplication bool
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
	LocalNetwork                  *runtimeprofile.LocalNetwork
	DataProfile                   runtimeprofile.DataProfile
	OfflineBundle                 *runtimeprofile.OfflineBundleRef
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
	Components        []ApplicationDeliveryComponentDescriptor
	ConfigFiles       []ApplicationDeliveryConfigFileDescriptor
	Route             ApplicationDeliveryRouteDescriptor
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

// StandaloneComposeConfigRelPath is the portable owner-workspace path used by
// the standalone Compose adapter for one container-visible configuration file.
// The naming rule belongs to the delivery contract so custody and execution
// cannot derive different paths for the same generated file.
func StandaloneComposeConfigRelPath(containerPath string) string {
	return "files/" + strings.ReplaceAll(strings.TrimPrefix(containerPath, "/"), "/", "_")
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

// ParseApplicationDeliveryWorkloadBundle validates the common v2 envelope and
// returns no secret material. Product executors perform their stricter
// product/version graph validation before invoking an operations owner.
func ParseApplicationDeliveryWorkloadBundle(data []byte) (ApplicationDeliveryBundleDescriptor, error) {
	var identity struct {
		APIVersion string `json:"apiVersion"`
	}
	if json.Unmarshal(data, &identity) == nil && identity.APIVersion == "stackkit.own-application-bundle/v1" {
		return OwnApplicationDescriptor(data)
	}
	path := "applicationDeliveryWorkloadBundle"
	var bundle selectedPaaSWorkloadBundle
	if err := decodeStrict(data, &bundle); err != nil {
		return ApplicationDeliveryBundleDescriptor{}, wrap(ErrInvalidPlan, path, "decode closed workload bundle", err)
	}
	allowedVersion := bundle.APIVersion == "stackkit.workload-bundle/v2" ||
		(bundle.APIVersion == mosquittoWorkloadAPIVersion && bundle.Workload.ModuleRef == mosquittoWorkloadModuleID) ||
		(bundle.APIVersion == adguardHomeWorkloadAPIVersion && bundle.Workload.ModuleRef == adguardHomeWorkloadModuleID) ||
		(bundle.APIVersion == guacamoleWorkloadAPIVersion && bundle.Workload.ModuleRef == guacamoleWorkloadModuleID)
	if !allowedVersion ||
		bundle.Workload.Delivery != "application-adapter" ||
		bundle.Ownership.ExecutionAdapter != "selected-application-adapter" ||
		bundle.Ownership.ProviderLifecycle != "not-owned" ||
		bundle.Ownership.Credentials != "opaque-references-only" {
		return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, path, "common workload delivery identity differs from v2")
	}
	for _, app := range PrivateServices() {
		if app.ModuleID() == bundle.Workload.ModuleRef {
			if _, err := app.Parse(data); err != nil {
				return ApplicationDeliveryBundleDescriptor{}, err
			}
			break
		}
	}
	if bundle.Workload.ModuleRef == privateAIWorkloadModuleID {
		if _, err := ParsePrivateAIWorkloadBundle(data); err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
	} else if bundle.DataProfile != "" || bundle.OfflineBundle != nil || bundle.LocalNetwork != nil {
		return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, path, "this workload does not admit an offline model projection")
	}
	if bundle.DeliveryRoute != nil {
		if err := validateParsedApplicationDeliveryRoute(
			*bundle.DeliveryRoute, bundle.Workload.ModuleRef, bundle.Workload.Ref,
			bundle.Route.TargetPort, path+".deliveryRoute",
		); err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
	}
	if bundle.Workload.ModuleRef == mosquittoWorkloadModuleID {
		if _, err := ParseMosquittoWorkloadBundle(data); err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
	} else if bundle.Workload.ModuleRef != adguardHomeWorkloadModuleID && bundle.Workload.ModuleRef != guacamoleWorkloadModuleID && len(bundle.ComputeProfile) != 0 {
		return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, path+".computeProfile", "workload does not admit a compute profile projection")
	}
	secretRefs := make(map[string]string, len(bundle.SecretRefs))
	for slot, ref := range bundle.SecretRefs {
		if !validSecretReference(ref) {
			return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, path+".secretRefs", "contains an invalid opaque secret reference")
		}
		secretRefs[slot] = ref
	}
	components := make([]ApplicationDeliveryComponentDescriptor, len(bundle.Components))
	seen := make(map[string]struct{}, len(bundle.Components))
	entryFound := false
	for index, component := range bundle.Components {
		componentPath := fmt.Sprintf("%s.components[%d]", path, index)
		if component.HealthFailure == "" {
			// v2 bundles created before health impact was explicit are blocking.
			component.HealthFailure = "blocking"
		}
		if component.EnabledBySetting != "" {
			return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, componentPath+".enabledBySetting", "rendered bundles carry only enabled components")
		}
		seen[component.ID] = struct{}{}
		entryFound = entryFound || component.ID == bundle.Workload.EntryComponent
		for envName, slot := range component.SecretEnvironment {
			if _, exists := secretRefs[slot]; !exists || strings.TrimSpace(envName) == "" {
				return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, componentPath+".secretEnvironment", "references an undeclared secret slot")
			}
		}
		volumes := make([]ApplicationDeliveryVolumeDescriptor, len(component.Volumes))
		for volumeIndex, volume := range component.Volumes {
			media := GovernedMediaLibraryMount(bundle.Workload.ModuleRef, component.ID, volume.ID, volume.Target) && volume.Class == "persistent"
			offline := GovernedOfflineModelMount(bundle.Workload.ModuleRef, component.ID, volume.ID, volume.Target, volume.HostPath, bundle.OfflineBundle) && volume.Class == "cache"
			if volume.HostPath != "" && ((!media && !offline) || !volume.ReadOnly || volume.Backup || !safeCoreHostBootstrapStoragePath(volume.HostPath)) {
				return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, componentPath+".volumes", "host source requires the governed read-only media library")
			}
			if !strings.HasPrefix(volume.Target, "/") {
				return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, componentPath+".volumes", "volume target is invalid")
			}
			_, gameNode := GameNodeModuleFor(bundle.Workload.ModuleRef)
			if volume.SelfPath && !gameNode {
				return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, componentPath+".volumes", "self-path volumes are admitted only for the governed game node")
			}
			if volume.SharedFrom != nil && !gameNode && !governedHomeAssistantMatterSocketShareRaw(bundle.Workload.ModuleRef, component.ID, volume) && !governedHomeAssistantLANDiscoverySocketShareRaw(bundle.Workload.ModuleRef, component.ID, volume) && !governedHomeAssistantHomeKitSocketShareRaw(bundle.Workload.ModuleRef, component.ID, volume) {
				return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, componentPath+".volumes", "shared volumes are admitted only for governed inter-component mounts")
			}
			volumes[volumeIndex] = ApplicationDeliveryVolumeDescriptor{
				ID: volume.ID, Target: volume.Target, Class: volume.Class, Backup: volume.Backup, ReadOnly: volume.ReadOnly, HostPath: volume.HostPath,
				SelfPath: volume.SelfPath,
			}
			if volume.SharedFrom != nil {
				volumes[volumeIndex].SharedFromComponent, volumes[volumeIndex].SharedFromVolume = volume.SharedFrom.ComponentRef, volume.SharedFrom.VolumeRef
			}
		}
		if _, gameNode := GameNodeModuleFor(bundle.Workload.ModuleRef); (component.RouteHostLoopback || component.DockerLifecycleOwner != nil) && !gameNode {
			return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, componentPath, "loopback route host and Docker lifecycle ownership are admitted only for the governed game node")
		}
		if err := validateStopBehavior(bundle.Workload.ModuleRef, component, componentPath); err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
		lanListeners, devices, err := parseLANRights(component, bundle.Workload.ModuleRef, componentPath)
		if err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
		if err := validateHostNetwork(bundle.Workload.ModuleRef, component, componentPath); err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
		accelerator, err := parseAccelerator(component, bundle.Workload.ModuleRef, componentPath)
		if err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
		peerNetworks, err := parsePeerNetworks(component, bundle.Workload.ModuleRef, componentPath)
		if err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
		if err := validateSandboxRuntime(bundle.Workload.ModuleRef, component, componentPath); err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
		if err := validateHostKernelCapabilities(bundle.Workload.ModuleRef, component, componentPath); err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
		if len(component.CompanionEnvironment) != 0 || len(component.CompanionSecretEnvironment) != 0 {
			return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, componentPath+".companionEnvironment", "rendered bundles carry only materialized companion wiring")
		}
		if err := validateHomeIdentityRights(bundle.Workload.ModuleRef, component, componentPath); err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
		if err := validateHomeAssistantNotify(bundle.Workload.ModuleRef, component, componentPath); err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
		if component.PocketIDClient != nil && bundle.DeliveryRoute == nil {
			return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, componentPath+".pocketIDClient", "a Pocket ID client needs the declared HTTPS route for its callback")
		}
		homeIdentityAccess, pocketIDClient := homeIdentityDescriptors(component)
		hostBindings, err := parseComponentHostBindings(component, bundle.Workload.ModuleRef, bundle.DeliveryRoute, componentPath)
		if err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
		secretFiles, restoreEnvironment, err := parseGovernedCustodyNodeFields(component, bundle.Workload.ModuleRef, secretRefs, componentPath)
		if err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
		if component.HealthFailure != "blocking" && component.HealthFailure != "degraded" {
			return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, componentPath+".healthFailure", "must be blocking or degraded")
		}
		components[index] = ApplicationDeliveryComponentDescriptor{
			ID: component.ID, Role: component.Role, Lifecycle: component.Lifecycle,
			HealthFailure: component.HealthFailure,
			ImageRef:      component.Image.Ref, ImageDigest: component.Image.Digest,
			DependsOn:         append([]string(nil), component.DependsOn...),
			NetworkRefs:       append([]string(nil), component.NetworkRefs...),
			Egress:            component.Egress,
			StopSignal:        component.StopSignal,
			Init:              component.Init,
			OwnerEnvironment:  cloneStringMap(component.OwnerEnvironment),
			Command:           append([]string(nil), component.Command...),
			Entrypoint:        append([]string(nil), component.Entrypoint...),
			Environment:       cloneStringMap(component.Environment),
			SecretEnvironment: cloneStringMap(component.SecretEnvironment),
			Volumes:           volumes, HealthKind: component.Health.Kind,
			HealthPath: component.Health.Path, HealthPort: component.Health.Port,
			HealthCommand:                append([]string(nil), component.Health.Command...),
			Resources:                    resourcesDescriptor(component.Resources),
			RouteHostLoopback:            component.RouteHostLoopback,
			DockerLifecycleOwner:         component.DockerLifecycleOwner != nil,
			PublishedTCPPorts:            hostBindings.PublishedTCPPorts,
			RouteHostEnvironment:         hostBindings.RouteHostEnvironment,
			ACMETLSALPNPort:              hostBindings.ACMETLSALPNPort,
			LANListeners:                 lanListeners,
			Devices:                      devices,
			HostNetwork:                  component.HostNetwork,
			Accelerator:                  accelerator,
			SandboxRuntime:               component.SandboxRuntime,
			HostKernelCapabilities:       append([]string(nil), component.HostKernelCapabilities...),
			PeerNetworks:                 peerNetworks,
			HomeIdentityAccess:           homeIdentityAccess,
			PocketIDClient:               pocketIDClient,
			SecretFiles:                  secretFiles,
			RestoreActivationEnvironment: restoreEnvironment,
			JellyfinSSOPlugin:            component.JellyfinSSOPlugin,
			HomeAssistantOIDC:            component.HomeAssistantOIDC,
			HomeAssistantNotify:          component.HomeAssistantNotify,
		}
	}
	if bundle.Workload.ModuleRef == adguardHomeWorkloadModuleID {
		if _, err := ParseAdguardHomeWorkloadBundle(data); err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
	}
	if bundle.Workload.ModuleRef == guacamoleWorkloadModuleID {
		if _, err := ParseGuacamoleWorkloadBundle(data); err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
	}
	if bundle.Workload.ModuleRef == entePhotosWorkloadModuleID {
		if _, err := ParseEntePhotosWorkloadBundle(data); err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
	}
	if !entryFound || len(components) == 0 {
		return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, path+".components", "entry component is absent")
	}
	for index, component := range components {
		for _, dependency := range component.DependsOn {
			if _, exists := seen[dependency]; !exists {
				return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, fmt.Sprintf("%s.components[%d].dependsOn", path, index), "dependency is outside the closed component graph")
			}
		}
	}
	sort.Slice(components, func(i, j int) bool { return components[i].ID < components[j].ID })
	configFiles, err := validateApplicationDeliveryConfigFiles(bundle.ConfigFiles, path+".configFiles")
	if err != nil {
		return ApplicationDeliveryBundleDescriptor{}, err
	}
	descriptor := ApplicationDeliveryBundleDescriptor{
		LocalNetwork: bundle.LocalNetwork,
		DataProfile:  bundle.DataProfile, OfflineBundle: bundle.OfflineBundle,
		WorkloadRef: bundle.Workload.Ref, ModuleRef: bundle.Workload.ModuleRef,
		Release: bundle.Workload.Release, EntryComponent: bundle.Workload.EntryComponent,
		SiteRef: bundle.Target.SiteRef, NodeRef: bundle.Target.NodeRef, InstanceRef: bundle.Target.InstanceRef,
		SecretRefs: secretRefs, Components: components, ConfigFiles: configFiles,
		RequiredPrivilege: bundle.Route.RequiredPrivilege,
		ServicePort:       bundle.Route.TargetPort,
	}
	if bundle.DeliveryRoute != nil {
		descriptor.Route = bundle.DeliveryRoute.descriptor()
	}
	if err := applyWorkloadReleaseOverride(&descriptor, bundle.Workload.ReleaseOverride, path+".workload.releaseOverride"); err != nil {
		return ApplicationDeliveryBundleDescriptor{}, err
	}
	if err := applyWorkloadCompanionOverrides(&descriptor, bundle.Workload.ComponentReleaseOverrides, path+".workload.componentReleaseOverrides"); err != nil {
		return ApplicationDeliveryBundleDescriptor{}, err
	}
	if bundle.DaemonSocketPath != "" {
		if _, gameNode := GameNodeModuleFor(bundle.Workload.ModuleRef); !gameNode || validateDockerSocketPath(bundle.DaemonSocketPath) != nil {
			return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, path+".daemonSocketPath", "a Docker socket is admitted only for the governed game node")
		}
		descriptor.DaemonSocketPath = bundle.DaemonSocketPath
	}
	return descriptor, nil
}

func cloneStringMap(input map[string]string) map[string]string {
	result := make(map[string]string, len(input))
	for key, value := range input {
		result[key] = value
	}
	return result
}

func validateApplicationDeliveryConfigFiles(files []selectedPaaSConfigFile, path string) ([]ApplicationDeliveryConfigFileDescriptor, error) {
	out := make([]ApplicationDeliveryConfigFileDescriptor, 0, len(files))
	seen := make(map[string]struct{}, len(files))
	for _, file := range files {
		if !strings.HasPrefix(file.Path, "/") || strings.Contains(file.Path, "\\") || strings.Contains(file.Path, "..") || strings.TrimSpace(file.Body) == "" {
			return nil, fail(ErrInvalidPlan, path, "config file path or body is invalid")
		}
		if _, dup := seen[file.Path]; dup {
			return nil, fail(ErrInvalidPlan, path, "config file path is duplicated")
		}
		seen[file.Path] = struct{}{}
		out = append(out, ApplicationDeliveryConfigFileDescriptor{Path: file.Path, Body: file.Body})
	}
	return out, nil
}

func (route applicationDeliveryRoute) descriptor() ApplicationDeliveryRouteDescriptor {
	ingressAuth := route.IngressAuth
	if ingressAuth == "" {
		ingressAuth = "native"
	}
	var access map[string]json.RawMessage
	// The artifact parser validates an explicitly present audience before the
	// descriptor is created. Other access facts retain their opaque contract.
	_ = json.Unmarshal(route.Access, &access)
	var audience *householdapps.Audience
	if raw, explicit := access["audience"]; explicit {
		_ = json.Unmarshal(raw, &audience)
	}
	return ApplicationDeliveryRouteDescriptor{
		Audience:      audience,
		CoreModuleRef: route.CoreModuleRef,
		ID:            route.ID, ServiceRef: route.ServiceRef, ModuleRef: route.ModuleRef,
		Exposure: route.Exposure, Protocol: route.Protocol, UpstreamProtocol: route.UpstreamProtocol,
		HealthGateRef: route.HealthGateRef, BackendPoolRef: route.BackendPoolRef,
		Host: route.Host, Path: route.Path, Port: route.Port, TargetPort: route.TargetPort,
		TLSRequired: route.TLS.Required, TLSMode: route.TLS.Mode, TLSMinVersion: route.TLS.MinVersion,
		TLSProfileRef: route.TLS.ProfileRef, TLSIssuerRef: route.TLS.IssuerRef,
		TLSOwnerCapabilityRef:    route.TLS.OwnerCapabilityRef,
		IngressAuth:              ingressAuth,
		AdditionalHosts:          route.additionalHosts(),
		LANGateSession:           route.LANSignIn == foundation.LANSignInGateSession,
		LANForwardAuthMiddleware: TinyAuthZoneMiddleware(route.LANSignInZone),
		Embed:                    applicationEmbedAllowed(route.ModuleRef),
	}
}

// additionalHosts are the route's non-primary addresses in plan order.
func (route applicationDeliveryRoute) additionalHosts() []string {
	var hosts []string
	for _, address := range route.Addresses {
		if !address.Primary && address.Host != route.Host {
			hosts = append(hosts, address.Host)
		}
	}
	return hosts
}

// hosts is the primary host followed by every additional address.
func (route applicationDeliveryRoute) hosts() []string {
	return append([]string{route.Host}, route.additionalHosts()...)
}

func validateApplicationDeliveryRouteInput(
	unit RenderUnit,
	moduleRef, serviceRef string,
	targetPort int,
	path string,
) (*applicationDeliveryRoute, error) {
	if !exactStringList(unit.PublicInputRefs(), []string{applicationDeliveryRouteInputRef}) ||
		len(unit.PlanInputRefs()) != 0 || !emptyJSONObject(unit.PlanInputsJSON()) {
		return nil, fail(ErrInvalidPlan, path, "requires only the exact compiler-owned delivery route input")
	}
	var bindings []struct {
		TargetRef    string          `json:"targetRef"`
		SourceRef    string          `json:"sourceRef"`
		ValueType    string          `json:"valueType"`
		Cardinality  string          `json:"cardinality"`
		Required     bool            `json:"required"`
		DefaultValue json.RawMessage `json:"defaultValue"`
	}
	if err := decodeStrict(unit.InputBindingsJSON(), &bindings); err != nil || len(bindings) != 1 ||
		bindings[0].TargetRef != applicationDeliveryRouteInputRef ||
		bindings[0].SourceRef != applicationDeliveryRouteSourceRef ||
		bindings[0].ValueType != applicationDeliveryRouteValueType ||
		bindings[0].Cardinality != applicationDeliveryRouteCardinality || bindings[0].Required ||
		!bytes.Equal(bytes.TrimSpace(bindings[0].DefaultValue), []byte("null")) {
		return nil, fail(ErrInvalidPlan, path+".inputBindings", "delivery route binding identity differs from the compiler-owned contract")
	}
	var values struct {
		Route *applicationDeliveryRoute `json:"delivery-route"`
	}
	if err := decodeStrict(unit.ValuesJSON(), &values); err != nil {
		return nil, wrap(ErrInvalidPlan, path+".values", "decode exact delivery route", err)
	}
	if values.Route == nil {
		return nil, nil
	}
	route := values.Route
	if err := validateParsedApplicationDeliveryRoute(*route, moduleRef, serviceRef, targetPort, path+".values.delivery-route"); err != nil {
		return nil, err
	}
	return route, nil
}

func validateParsedApplicationDeliveryRoute(
	route applicationDeliveryRoute,
	moduleRef, serviceRef string,
	targetPort int,
	path string,
) error {
	if route.ModuleRef != moduleRef || route.ServiceRef != serviceRef || route.TargetPort != targetPort ||
		route.ID == "" || route.HealthGateRef == "" || route.BackendPoolRef == "" ||
		route.Port < 1 || route.Port > 65535 || route.TargetPort < 1 || route.TargetPort > 65535 ||
		!containsStringValue([]string{"local", "remote-private", "public"}, route.Exposure) ||
		!containsStringValue([]string{"http", "https", "tcp"}, route.Protocol) ||
		!containsStringValue([]string{"http", "https", "tcp"}, route.UpstreamProtocol) {
		return fail(ErrInvalidPlan, path, "route identity differs from the exact workload endpoint")
	}
	if route.Exposure != "local" && strings.TrimSpace(route.Host) == "" {
		return fail(ErrInvalidPlan, path+".host", "non-local delivery route requires an exact host")
	}
	if route.Protocol == "https" && (!route.TLS.Required || route.TLS.Mode == "disabled") {
		return fail(ErrInvalidPlan, path+".tls", "HTTPS route requires an enabled TLS contract")
	}
	if err := validateRouteAddresses(route.Host, route.Addresses, path+".addresses"); err != nil {
		return err
	}
	if route.LANSignIn != "" && (route.LANSignIn != foundation.LANSignInGateSession || route.IngressAuth != "forward-auth" || route.Host == "") {
		return fail(ErrInvalidPlan, path+".lanSignIn", "only a forward-auth host takes the Access Gate LAN session")
	}
	if route.LANSignInZone != "" {
		if route.LANSignIn != "" || route.IngressAuth != "forward-auth" || route.Host == "" {
			return fail(ErrInvalidPlan, path+".lanSignInZone", "only a forward-auth host without the Gate session takes an owned-zone TinyAuth")
		}
		if err := validateLANSignInZoneNames(route.LANSignInZone, append([]string{route.Host}, route.additionalHosts()...)); err != nil {
			return fail(ErrInvalidPlan, path+".lanSignInZone", "%v", err)
		}
	}
	ingressAuth := route.IngressAuth
	if ingressAuth == "" {
		ingressAuth = "native"
	}
	if !containsStringValue([]string{"none", "native", "forward-auth"}, ingressAuth) {
		return fail(ErrInvalidPlan, path+".ingressAuth", "ingress auth mode is not supported")
	}
	for field, raw := range map[string]json.RawMessage{
		"backendPool": route.BackendPool, "healthProbe": route.HealthProbe,
		"capabilityAuthorities": route.CapabilityAuthorities, "access": route.Access,
	} {
		if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fail(ErrInvalidPlan, path+"."+field, "required route projection is missing")
		}
		if err := rejectForbiddenApplicationRouteAuthority(raw, path+"."+field); err != nil {
			return err
		}
	}
	var accessFields map[string]json.RawMessage
	if err := json.Unmarshal(route.Access, &accessFields); err != nil {
		return wrap(ErrInvalidPlan, path+".access", "decode route access object", err)
	}
	if _, explicit := accessFields["audience"]; explicit {
		var access rawPublicRouteAccessV2
		if err := decodeStrict(route.Access, &access); err != nil {
			return wrap(ErrInvalidPlan, path+".access", "decode audience-bound route access", err)
		}
		if access.Audience == nil {
			return fail(ErrInvalidPlan, path+".access.audience", "an explicit audience cannot be null")
		}
		if _, ok := applicationAudienceGroups(access, serviceRef); !ok || ingressAuth != "forward-auth" || route.Exposure != "local" || route.Protocol != "https" {
			return fail(ErrInvalidPlan, path+".access.audience", "invalid local application audience")
		}
	}
	if len(route.OriginSelection) > 0 {
		if err := rejectForbiddenApplicationRouteAuthority(route.OriginSelection, path+".originSelection"); err != nil {
			return err
		}
	}
	return nil
}

var (
	pinnedStringListCache sync.Map // string -> []string
	pinnedStringListCount atomic.Int32
)

const maxPinnedStringListEntries = 64

func pinnedStringListReadOnly(raw string) ([]string, error) {
	if cached, ok := pinnedStringListCache.Load(raw); ok {
		return cached.([]string), nil
	}
	var parsed []string
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, err
	}
	if pinnedStringListCount.Load() < maxPinnedStringListEntries {
		if _, loaded := pinnedStringListCache.LoadOrStore(raw, parsed); !loaded {
			pinnedStringListCount.Add(1)
		}
	}
	return parsed, nil
}

func pinnedStringListClone(raw string) ([]string, error) {
	list, err := pinnedStringListReadOnly(raw)
	if err != nil {
		return nil, err
	}
	return slices.Clone(list), nil
}

var forbiddenApplicationRouteAuthorityKeys = map[string]struct{}{
	"credential": {}, "credentials": {}, "credentialref": {}, "credentialrefs": {},
	"secret": {}, "secrets": {}, "secretref": {}, "secretrefs": {},
	"managementaddress": {}, "managementaddresses": {}, "socketpath": {},
	"daemonref": {}, "daemoninstanceref": {}, "providerendpoint": {},
	"providertoken": {}, "accountref": {}, "resourceid": {}, "leaseid": {},
}

func isForbiddenApplicationRouteAuthorityKey(key string) bool {
	var stack [32]byte
	if len(key) <= len(stack) {
		hasUpper := false
		for i := 0; i < len(key); i++ {
			c := key[i]
			if c >= 0x80 {
				_, blocked := forbiddenApplicationRouteAuthorityKeys[strings.ToLower(key)]
				return blocked
			}
			if c >= 'A' && c <= 'Z' {
				hasUpper = true
			}
		}
		if !hasUpper {
			_, blocked := forbiddenApplicationRouteAuthorityKeys[key]
			return blocked
		}
		buf := stack[:len(key)]
		for i := 0; i < len(key); i++ {
			c := key[i]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			buf[i] = c
		}
		_, blocked := forbiddenApplicationRouteAuthorityKeys[string(buf)]
		return blocked
	}
	_, blocked := forbiddenApplicationRouteAuthorityKeys[strings.ToLower(key)]
	return blocked
}

func rejectForbiddenApplicationRouteAuthority(raw []byte, path string) error {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return wrap(ErrInvalidPlan, path, "decode route projection", err)
	}
	var visit func(any) error
	visit = func(current any) error {
		switch typed := current.(type) {
		case map[string]any:
			for key, child := range typed {
				if isForbiddenApplicationRouteAuthorityKey(key) {
					return fail(ErrInvalidPlan, path+"."+key, "route projection contains forbidden provider, credential, or host authority")
				}
				if err := visit(child); err != nil {
					return err
				}
			}
		case []any:
			for index, child := range typed {
				if err := visit(child); err != nil {
					return fmt.Errorf("%s[%d]: %w", path, index, err)
				}
			}
		}
		return nil
	}
	return visit(value)
}

// governedMediaLibraryMounts lists the only workload components that may bind
// the owner-custodied media root, each read-only at one exact target.
var governedMediaLibraryMounts = map[string]struct{ component, target string }{
	jellyfinWorkloadModuleID:       {component: "jellyfin", target: "/media"},
	embyWorkloadModuleID:           {component: "emby", target: "/media"},
	navidromeWorkloadModuleID:      {component: "navidrome", target: "/music"},
	audiobookshelfWorkloadModuleID: {component: "audiobookshelf", target: "/audiobooks"},
}

// GovernedMediaLibraryMount reports whether a host source is the declared
// read-only media library of that workload module and component.
func GovernedMediaLibraryMount(moduleRef, componentID, volumeID, target string) bool {
	mount, ok := governedMediaLibraryMounts[moduleRef]
	return ok && volumeID == "library" && mount.component == componentID && mount.target == target
}

// sameEnvironment compares declared component environments; an omitted and an
// empty environment are the same closed contract.
func sameEnvironment(actual, expected map[string]string) bool {
	if len(actual) != len(expected) {
		return false
	}
	for key, value := range expected {
		if got, ok := actual[key]; !ok || got != value {
			return false
		}
	}
	return true
}
