package architecturev2renderer

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"

	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const (
	// HomeAssistantLANDiscoverySettingRef is the explicit home-only boolean
	// workload setting that opts Home Assistant Container into local LAN
	// discovery mode (IPv6/mDNS companion support).
	HomeAssistantLANDiscoverySettingRef = engine.HomeAssistantLANDiscoverySettingRef
	// HomeAssistantMatterServerSettingRef is the explicit home-only boolean
	// workload setting that deploys the persistently backed Matter.js Server
	// companion alongside Home Assistant. Requires lan-discovery=true.
	HomeAssistantMatterServerSettingRef = engine.HomeAssistantMatterServerSettingRef

	homeAssistantMatterServerComponentID     = engine.HomeAssistantMatterComponentID
	homeAssistantMatterSocketInitComponentID = engine.HomeAssistantMatterSocketInitID
	homeAssistantMatterServerVolumeID        = "data"
	homeAssistantMatterServerVolumePath      = "/data"
	homeAssistantMatterSocketVolumeID        = engine.HomeAssistantMatterSocketVolumeID

	// HomeAssistantMatterSocketDir is the private runtime socket directory
	// backed by an isolated named volume shared only within the Smart Home
	// workload (initialized to 1000:1000 0700 by matter-socket-init).
	HomeAssistantMatterSocketDir = engine.HomeAssistantMatterSocketDir
	// HomeAssistantMatterSocketPath is the absolute Unix domain socket path
	// Matter.js Server binds via LISTEN_ADDRESS (zero TCP listeners on host
	// interfaces or the shared core bridge).
	HomeAssistantMatterSocketPath = engine.HomeAssistantMatterSocketPath

	// Pinned upstream Open Home Foundation Matter.js Server release verified
	// against Home Assistant Core 2026.9.4 (matter-python-client==1.4.0,
	// SCHEMA_VERSION=11; matterjs-server v1.6.1 advertises SCHEMA_VERSION=15,
	// MIN_SUPPORTED_SCHEMA_VERSION=11) and GHCR multi-arch OCI index
	// (linux/amd64, linux/arm64).
	homeAssistantMatterServerRelease     = "1.6.1"
	homeAssistantMatterServerImageRef    = "ghcr.io/matter-js/matterjs-server:1.6.1"
	homeAssistantMatterServerImageDigest = "sha256:5591f9f65926ca4b13b34cfd9c9888cb9d9ee9f147fe0b04c8e025cbeeee0eb7"

	// HomeAssistantMatterServerURL is the container-local loopback WebSocket
	// endpoint inside Home Assistant that forwards over the private Unix
	// domain socket to Matter.js Server. No other workload on the core bridge
	// or host can reach it.
	HomeAssistantMatterServerURL = "ws://127.0.0.1:5580/ws"
)

var (
	homeAssistantMatterServerHealthCommand = []string{"/usr/local/bin/healthcheck.sh"}
	homeAssistantMatterSocketInitCommand   = append([]string(nil), engine.HomeAssistantMatterSocketInitCommand...)
)

func homeAssistantMatterServerEnvironment() map[string]string {
	return map[string]string{
		"DISABLE_DASHBOARD": "true",
		"LISTEN_ADDRESS":    HomeAssistantMatterSocketPath,
		"LOG_LEVEL":         "info",
		"NODE_OPTIONS":      "--max-old-space-size=512",
		"STORAGE_PATH":      homeAssistantMatterServerVolumePath,
	}
}

func homeAssistantMatterServerDataVolume() selectedPaaSRuntimeVolume {
	return selectedPaaSRuntimeVolume{
		ID:     homeAssistantMatterServerVolumeID,
		Target: homeAssistantMatterServerVolumePath,
		Class:  "persistent",
		Backup: true,
	}
}

func homeAssistantMatterServerSocketVolume() selectedPaaSRuntimeVolume {
	return selectedPaaSRuntimeVolume{
		ID:     homeAssistantMatterSocketVolumeID,
		Target: HomeAssistantMatterSocketDir,
		Class:  "cache",
		Backup: false,
	}
}

func homeAssistantMatterSharedSocketVolume() selectedPaaSRuntimeVolume {
	return selectedPaaSRuntimeVolume{
		ID:         homeAssistantMatterSocketVolumeID,
		Target:     HomeAssistantMatterSocketDir,
		Class:      "cache",
		Backup:     false,
		SharedFrom: &selectedPaaSVolumeSource{ComponentRef: homeAssistantMatterServerComponentID, VolumeRef: homeAssistantMatterSocketVolumeID},
	}
}

func homeAssistantMatterServerVolumes() []selectedPaaSRuntimeVolume {
	return []selectedPaaSRuntimeVolume{
		homeAssistantMatterServerDataVolume(),
		homeAssistantMatterServerSocketVolume(),
	}
}

func homeAssistantMatterServerLimits() selectedPaaSRuntimeLimits {
	return selectedPaaSRuntimeLimits{
		MemoryLimit:       "512m",
		MemoryReservation: "128m",
	}
}

func homeAssistantMatterSocketInitLimits() selectedPaaSRuntimeLimits {
	return selectedPaaSRuntimeLimits{
		MemoryLimit:       "64m",
		MemoryReservation: "16m",
	}
}

func homeAssistantMatterEnabled(components []selectedPaaSRuntimeComponent) bool {
	for _, component := range components {
		if component.ID == homeAssistantMatterServerComponentID || component.ID == homeAssistantMatterSocketInitComponentID {
			return true
		}
	}
	return false
}

// GovernedHomeAssistantMatterSocketShare reports whether a runtime volume is
// the exact governed private Matter Unix socket share admitted between
// matter-server, matter-socket-init and home-assistant.
func GovernedHomeAssistantMatterSocketShare(moduleRef, componentID string, volume ApplicationDeliveryVolumeDescriptor) bool {
	return moduleRef == homeAssistantWorkloadModuleID &&
		(componentID == homeAssistantWorkloadUnitID || componentID == homeAssistantMatterSocketInitComponentID) &&
		volume.ID == homeAssistantMatterSocketVolumeID &&
		volume.Target == HomeAssistantMatterSocketDir &&
		volume.Class == "cache" &&
		!volume.Backup &&
		!volume.ReadOnly &&
		!volume.SelfPath &&
		volume.HostPath == "" &&
		volume.SharedFromComponent == homeAssistantMatterServerComponentID &&
		volume.SharedFromVolume == homeAssistantMatterSocketVolumeID
}

func governedHomeAssistantMatterSocketShareRaw(moduleRef, componentID string, volume selectedPaaSRuntimeVolume) bool {
	if volume.SharedFrom == nil {
		return false
	}
	return GovernedHomeAssistantMatterSocketShare(moduleRef, componentID, ApplicationDeliveryVolumeDescriptor{
		HostPath:            volume.HostPath,
		ID:                  volume.ID,
		Target:              volume.Target,
		Class:               volume.Class,
		Backup:              volume.Backup,
		ReadOnly:            volume.ReadOnly,
		SelfPath:            volume.SelfPath,
		SharedFromComponent: volume.SharedFrom.ComponentRef,
		SharedFromVolume:    volume.SharedFrom.VolumeRef,
	})
}

// validateHomeAssistantMatterSocketInitComponent enforces the exact closed
// contract for the one-shot private socket ownership initializer.
func validateHomeAssistantMatterSocketInitComponent(component selectedPaaSRuntimeComponent, path string) error {
	if component.ID != homeAssistantMatterSocketInitComponentID ||
		component.Role != "database-init" ||
		component.Lifecycle != "one-shot" ||
		(component.HealthFailure != "" && component.HealthFailure != "blocking") ||
		component.Image.Ref != homeAssistantImageRef ||
		component.Image.Digest != homeAssistantImageDigest ||
		component.HostNetwork ||
		!exactStringList(component.NetworkRefs, []string{"home-assistant-internal"}) ||
		len(component.DependsOn) != 0 ||
		component.Egress ||
		!slices.Equal(component.Command, homeAssistantMatterSocketInitCommand) ||
		len(component.Entrypoint) != 0 ||
		component.StopSignal != "" ||
		component.Init ||
		component.SandboxRuntime != "" ||
		len(component.Environment) != 0 ||
		len(component.OwnerEnvironment) != 0 ||
		len(component.SecretEnvironment) != 0 ||
		len(component.SecretFiles) != 0 ||
		len(component.RestoreActivationEnvironment) != 0 ||
		component.RouteHostLoopback ||
		component.DockerLifecycleOwner != nil ||
		len(component.PublishedPorts) != 0 ||
		len(component.RouteHostEnvironment) != 0 ||
		component.AcmeTLSALPNPort != 0 ||
		len(component.LANListeners) != 0 ||
		component.DevicePassthrough != nil ||
		len(component.Devices) != 0 ||
		component.Accelerator != nil ||
		len(component.PeerNetworks) != 0 ||
		len(component.CompanionEnvironment) != 0 ||
		len(component.CompanionSecretEnvironment) != 0 ||
		component.HomeIdentityAccess != nil ||
		component.PocketIDClient != nil ||
		component.JellyfinSSOPlugin != nil ||
		component.HomeAssistantOIDC != nil ||
		component.HomeAssistantNotify != nil {
		return fail(ErrInvalidPlan, path, "Matter socket initializer differs from the closed private socket ownership contract")
	}
	if component.Health.Kind != "completion" || component.Health.Path != "" || component.Health.Port != 0 || len(component.Health.Command) != 0 {
		return fail(ErrInvalidPlan, path+".health", "Matter socket initializer requires completion health")
	}
	wantLimits := homeAssistantMatterSocketInitLimits()
	if component.Resources == nil || *component.Resources != wantLimits {
		return fail(ErrInvalidPlan, path+".resources", "Matter socket initializer resources differ from the closed 64m/16m contract")
	}
	wantVolumes := []selectedPaaSRuntimeVolume{homeAssistantMatterSharedSocketVolume()}
	if !reflect.DeepEqual(component.Volumes, wantVolumes) {
		return fail(ErrInvalidPlan, path+".volumes", "Matter socket initializer admits only the shared private socket volume")
	}
	return nil
}

// validateHomeAssistantMatterComponent enforces the exact closed contract for
// the opt-in Matter Server companion: pinned non-root matterjs-server image,
// host networking for IPv6/mDNS, private Unix domain socket LISTEN_ADDRESS
// with zero TCP listeners and dashboard disabled, persistent backup-covered
// /data volume plus isolated non-backup /run/matter-server socket volume, and
// zero secrets, devices, published ports, or extra privileges.
func validateHomeAssistantMatterComponent(component selectedPaaSRuntimeComponent, path string) error {
	if component.ID != homeAssistantMatterServerComponentID ||
		component.Role != "application" ||
		component.Lifecycle != "daemon" ||
		(component.HealthFailure != "" && component.HealthFailure != "blocking") ||
		component.Image.Ref != homeAssistantMatterServerImageRef ||
		component.Image.Digest != homeAssistantMatterServerImageDigest ||
		!component.HostNetwork ||
		len(component.NetworkRefs) != 0 ||
		!exactStringList(component.DependsOn, []string{homeAssistantMatterSocketInitComponentID}) ||
		component.Egress ||
		len(component.Command) != 0 ||
		len(component.Entrypoint) != 0 ||
		component.StopSignal != "" ||
		component.Init ||
		component.SandboxRuntime != "" ||
		len(component.OwnerEnvironment) != 0 ||
		len(component.SecretEnvironment) != 0 ||
		len(component.SecretFiles) != 0 ||
		len(component.RestoreActivationEnvironment) != 0 ||
		component.RouteHostLoopback ||
		component.DockerLifecycleOwner != nil ||
		len(component.PublishedPorts) != 0 ||
		len(component.RouteHostEnvironment) != 0 ||
		component.AcmeTLSALPNPort != 0 ||
		len(component.LANListeners) != 0 ||
		component.DevicePassthrough != nil ||
		len(component.Devices) != 0 ||
		component.Accelerator != nil ||
		len(component.PeerNetworks) != 0 ||
		len(component.CompanionEnvironment) != 0 ||
		len(component.CompanionSecretEnvironment) != 0 ||
		component.HomeIdentityAccess != nil ||
		component.PocketIDClient != nil ||
		component.JellyfinSSOPlugin != nil ||
		component.HomeAssistantOIDC != nil ||
		component.HomeAssistantNotify != nil {
		return fail(ErrInvalidPlan, path, "Matter Server companion differs from the closed "+homeAssistantMatterServerRelease+" contract")
	}
	if !maps.Equal(component.Environment, homeAssistantMatterServerEnvironment()) {
		return fail(ErrInvalidPlan, path+".environment", "Matter Server companion must disable the dashboard and bind LISTEN_ADDRESS=%s with /data storage and no TCP PORT", HomeAssistantMatterSocketPath)
	}
	if component.Health.Kind != "command" || component.Health.Path != "" || component.Health.Port != 0 ||
		!slices.Equal(component.Health.Command, homeAssistantMatterServerHealthCommand) {
		return fail(ErrInvalidPlan, path+".health", "Matter Server companion requires the pinned /usr/local/bin/healthcheck.sh command probe")
	}
	wantLimits := homeAssistantMatterServerLimits()
	if component.Resources == nil || *component.Resources != wantLimits {
		return fail(ErrInvalidPlan, path+".resources", "Matter Server companion resources differ from the closed 512m/128m contract")
	}
	if !reflect.DeepEqual(component.Volumes, homeAssistantMatterServerVolumes()) {
		return fail(ErrInvalidPlan, path+".volumes", "Matter Server companion requires exactly its persistent backup-covered /data volume and private /run/matter-server socket volume")
	}
	if err := validateHostNetwork(homeAssistantWorkloadModuleID, component, path); err != nil {
		return err
	}
	return nil
}

// materializeHomeAssistantLANDiscoveryAndMatter evaluates the explicit
// home-only lan-discovery, matter-server and homekit-bridge-ip settings,
// strips disabled optional components, and attaches private Unix socket
// shares/dependencies to Home Assistant only for enabled companions.
func materializeHomeAssistantLANDiscoveryAndMatter(
	components []selectedPaaSRuntimeComponent,
	settings map[string]json.RawMessage,
	route *applicationDeliveryRoute,
	siteRef string,
	fullLocal bool,
	path string,
) ([]selectedPaaSRuntimeComponent, error) {
	lanDiscovery, err := parseOptionalBoolSetting(settings, HomeAssistantLANDiscoverySettingRef, path)
	if err != nil {
		return nil, err
	}
	matterServer, err := parseOptionalBoolSetting(settings, HomeAssistantMatterServerSettingRef, path)
	if err != nil {
		return nil, err
	}
	homeKitIP, err := parseOptionalStringSetting(settings, HomeAssistantHomeKitSettingRef, path)
	if err != nil {
		return nil, err
	}
	homeKitEnabled := homeKitIP != ""
	if matterServer && !lanDiscovery {
		return nil, fail(ErrInvalidPlan, path+"."+HomeAssistantMatterServerSettingRef,
			"Matter Server requires explicit home-only %s opt-in", HomeAssistantLANDiscoverySettingRef)
	}
	if homeKitEnabled {
		if !engine.ValidHomeKitLANIP(homeKitIP) {
			return nil, fail(ErrInvalidPlan, path+"."+HomeAssistantHomeKitSettingRef,
				"HomeKit Bridge IP %q must be a canonical RFC 1918 IPv4 address", homeKitIP)
		}
		if !lanDiscovery {
			return nil, fail(ErrInvalidPlan, path+"."+HomeAssistantHomeKitSettingRef,
				"HomeKit Bridge requires explicit home-only %s opt-in", HomeAssistantLANDiscoverySettingRef)
		}
		if route == nil || !engine.HomeCore(route.CoreModuleRef) || siteRef == "cloud" ||
			(route.Exposure != "local" && route.Exposure != "remote-private") {
			return nil, fail(ErrInvalidPlan, path+"."+HomeAssistantHomeKitSettingRef,
				"HomeKit Bridge is admitted only for routed private Home Core deployments (local or remote-private)")
		}
	}
	if lanDiscovery || matterServer {
		if route == nil || !engine.HomeCore(route.CoreModuleRef) || siteRef == "cloud" {
			return nil, fail(ErrInvalidPlan, path+"."+HomeAssistantLANDiscoverySettingRef,
				"Home Assistant LAN discovery and Matter Server are admitted on Home sites with a Home core only")
		}
	}
	// The discovery helper is on for a Home node unless the owner turns it off.
	// Full Local admits no host-network companion.
	_, lanDiscoverySet := settings[HomeAssistantLANDiscoverySettingRef]
	lanHelper := route != nil && resolvedplan.HomeAssistantLANHelperRuns(lanDiscoverySet, lanDiscovery, route.CoreModuleRef, siteRef, fullLocal) &&
		homeAssistantLANDiscoveryEnabled(components)
	result := make([]selectedPaaSRuntimeComponent, 0, len(components))
	matterInitDeclared := false
	matterServerDeclared := false
	homeKitDeclared := false
	for _, component := range components {
		switch component.ID {
		case homeAssistantWorkloadUnitID:
			if component.EnabledBySetting != "" {
				return nil, fail(ErrInvalidPlan, path+".components", "entry component %q may not be optional", component.ID)
			}
			if matterServer {
				component.DependsOn = append(slices.Clone(component.DependsOn), homeAssistantMatterSocketInitComponentID)
				component.Volumes = append(slices.Clone(component.Volumes), homeAssistantMatterSharedSocketVolume())
			}
			if homeKitEnabled {
				component.Volumes = append(slices.Clone(component.Volumes), homeAssistantHomeKitSocketVolume())
			}
			if lanHelper {
				component.Volumes = append(slices.Clone(component.Volumes), homeAssistantLANDiscoverySocketVolume())
			}
			result = append(result, component)
		case homeAssistantLANDiscoveryComponentID:
			if component.EnabledBySetting != HomeAssistantLANDiscoverySettingRef {
				return nil, fail(ErrInvalidPlan, path+".components", "the LAN discovery helper must be gated by %q", HomeAssistantLANDiscoverySettingRef)
			}
			if !lanHelper {
				continue
			}
			if len(component.Entrypoint) != 0 || len(component.Command) != 0 || len(component.Environment) != 0 {
				return nil, fail(ErrInvalidPlan, path+".components", "the LAN discovery catalog component must not declare entrypoint, command or environment")
			}
			component.EnabledBySetting = ""
			component.Entrypoint = engine.HomeAssistantLANDiscoveryEntrypoint()
			result = append(result, component)
		case homeAssistantMatterSocketInitComponentID:
			if component.EnabledBySetting != HomeAssistantMatterServerSettingRef {
				return nil, fail(ErrInvalidPlan, path+".components", "Matter socket initializer must be gated by %q", HomeAssistantMatterServerSettingRef)
			}
			matterInitDeclared = true
			if !matterServer {
				continue
			}
			component.EnabledBySetting = ""
			result = append(result, component)
		case homeAssistantMatterServerComponentID:
			if component.EnabledBySetting != HomeAssistantMatterServerSettingRef {
				return nil, fail(ErrInvalidPlan, path+".components", "Matter Server component must be gated by %q", HomeAssistantMatterServerSettingRef)
			}
			matterServerDeclared = true
			if !matterServer {
				continue
			}
			// A resolved plan sorts unordered arrays by canonical JSON, so
			// the unbacked socket precedes data. Restore module order for
			// Compose parity, retaining every field for closed validation.
			if len(component.Volumes) == 2 && component.Volumes[0].ID == homeAssistantMatterSocketVolumeID {
				component.Volumes = []selectedPaaSRuntimeVolume{component.Volumes[1], component.Volumes[0]}
			}
			component.EnabledBySetting = ""
			result = append(result, component)
		case homeAssistantHomeKitComponentID:
			if component.EnabledBySetting != HomeAssistantHomeKitSettingRef {
				return nil, fail(ErrInvalidPlan, path+".components", "HomeKit Bridge component must be gated by %q", HomeAssistantHomeKitSettingRef)
			}
			homeKitDeclared = true
			if !homeKitEnabled {
				continue
			}
			if len(component.Entrypoint) != 0 || len(component.Command) != 0 || len(component.Environment) != 0 {
				return nil, fail(ErrInvalidPlan, path+".components", "HomeKit Bridge catalog component must not declare entrypoint, command or environment")
			}
			component.EnabledBySetting = ""
			component.Entrypoint = engine.HomeAssistantHomeKitEntrypoint()
			component.Environment = map[string]string{homeAssistantHomeKitLANIPEnv: homeKitIP}
			result = append(result, component)
		default:
			if component.EnabledBySetting != "" {
				return nil, fail(ErrInvalidPlan, path+".components", "unexpected optional component %q", component.ID)
			}
			result = append(result, component)
		}
	}
	if matterServer && (!matterInitDeclared || !matterServerDeclared) {
		return nil, fail(ErrInvalidPlan, path+".components", "Matter Server setting is enabled but the catalog lacks %s or %s", homeAssistantMatterSocketInitComponentID, homeAssistantMatterServerComponentID)
	}
	if homeKitEnabled && !homeKitDeclared {
		return nil, fail(ErrInvalidPlan, path+".components", "HomeKit Bridge setting is enabled but the catalog lacks %s", homeAssistantHomeKitComponentID)
	}
	return result, nil
}
