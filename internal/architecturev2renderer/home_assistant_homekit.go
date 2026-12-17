package architecturev2renderer

import (
	"encoding/json"
	"reflect"
	"slices"

	"github.com/kombifyio/stackkits/internal/engine"
)

const (
	// HomeAssistantHomeKitSettingRef is the explicit home-only string workload
	// setting naming one canonical RFC 1918 IPv4 address for the private Apple
	// Home Bridge companion (homekit-bridge-lan). Requires lan-discovery=true
	// and a private Home Core route (local or remote-private).
	HomeAssistantHomeKitSettingRef = engine.HomeAssistantHomeKitSettingRef

	homeAssistantHomeKitComponentID    = engine.HomeAssistantHomeKitComponentID
	homeAssistantHomeKitSocketVolumeID = engine.HomeAssistantHomeKitSocketVolumeID

	// HomeAssistantHomeKitSocketDir is the private runtime socket directory
	// backed by an isolated named volume owned by home-assistant and shared
	// solely with homekit-bridge-lan (initialized to 1000:1000 0700).
	HomeAssistantHomeKitSocketDir = engine.HomeAssistantHomeKitSocketDir

	homeAssistantHomeKitLANIPEnv = "HOMEKIT_LAN_IP"
)

func homeAssistantHomeKitSocketVolume() selectedPaaSRuntimeVolume {
	return selectedPaaSRuntimeVolume{
		ID:     homeAssistantHomeKitSocketVolumeID,
		Target: HomeAssistantHomeKitSocketDir,
		Class:  "cache",
		Backup: false,
	}
}

func homeAssistantHomeKitSharedSocketVolume() selectedPaaSRuntimeVolume {
	return selectedPaaSRuntimeVolume{
		ID:         homeAssistantHomeKitSocketVolumeID,
		Target:     HomeAssistantHomeKitSocketDir,
		Class:      "cache",
		Backup:     false,
		SharedFrom: &selectedPaaSVolumeSource{ComponentRef: homeAssistantWorkloadUnitID, VolumeRef: homeAssistantHomeKitSocketVolumeID},
	}
}

func homeAssistantHomeKitLimits() selectedPaaSRuntimeLimits {
	return selectedPaaSRuntimeLimits{
		MemoryLimit:       "128m",
		MemoryReservation: "32m",
	}
}

func homeAssistantHomeKitEnabled(components []selectedPaaSRuntimeComponent) bool {
	for _, component := range components {
		if component.ID == homeAssistantHomeKitComponentID {
			return true
		}
	}
	return false
}

func homeAssistantHomeKitBridgeIP(components []selectedPaaSRuntimeComponent) string {
	for _, component := range components {
		if component.ID == homeAssistantHomeKitComponentID {
			return component.Environment[homeAssistantHomeKitLANIPEnv]
		}
	}
	return ""
}

// GovernedHomeAssistantHomeKitSocketShare reports whether a runtime volume is
// the exact governed private HomeKit Unix socket share admitted between
// home-assistant and homekit-bridge-lan.
func GovernedHomeAssistantHomeKitSocketShare(moduleRef, componentID string, volume ApplicationDeliveryVolumeDescriptor) bool {
	return moduleRef == homeAssistantWorkloadModuleID &&
		componentID == homeAssistantHomeKitComponentID &&
		volume.ID == homeAssistantHomeKitSocketVolumeID &&
		volume.Target == HomeAssistantHomeKitSocketDir &&
		volume.Class == "cache" &&
		!volume.Backup &&
		!volume.ReadOnly &&
		!volume.SelfPath &&
		volume.HostPath == "" &&
		volume.SharedFromComponent == homeAssistantWorkloadUnitID &&
		volume.SharedFromVolume == homeAssistantHomeKitSocketVolumeID
}

func governedHomeAssistantHomeKitSocketShareRaw(moduleRef, componentID string, volume selectedPaaSRuntimeVolume) bool {
	if volume.SharedFrom == nil {
		return false
	}
	return GovernedHomeAssistantHomeKitSocketShare(moduleRef, componentID, ApplicationDeliveryVolumeDescriptor{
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

// validateHomeAssistantHomeKitComponent enforces the exact closed contract for
// the opt-in private HomeKit Bridge companion: pinned Home Assistant image,
// host networking for LAN mDNS and TCP 21064 on one explicit RFC 1918 IPv4
// address, fixed Python announcer entrypoint, private /run/stackkit-homekit
// socket volume shared solely from home-assistant, fixed health command,
// 128m/32m memory bounds, and zero secrets, devices, published ports, or extra
// privileges.
func validateHomeAssistantHomeKitComponent(component selectedPaaSRuntimeComponent, path string) error {
	if component.ID != homeAssistantHomeKitComponentID ||
		component.Role != "application" ||
		component.Lifecycle != "daemon" ||
		(component.HealthFailure != "" && component.HealthFailure != "blocking") ||
		component.Image.Ref != homeAssistantImageRef ||
		component.Image.Digest != homeAssistantImageDigest ||
		!component.HostNetwork ||
		len(component.NetworkRefs) != 0 ||
		!exactStringList(component.DependsOn, []string{homeAssistantWorkloadUnitID}) ||
		component.Egress ||
		len(component.Command) != 0 ||
		!slices.Equal(component.Entrypoint, engine.HomeAssistantHomeKitEntrypoint()) ||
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
		return fail(ErrInvalidPlan, path, "HomeKit Bridge companion differs from the closed private companion contract")
	}
	if len(component.Environment) != 1 || !engine.ValidHomeKitLANIP(component.Environment[homeAssistantHomeKitLANIPEnv]) {
		return fail(ErrInvalidPlan, path+".environment", "HomeKit Bridge companion requires only canonical RFC 1918 IPv4 HOMEKIT_LAN_IP")
	}
	if component.Health.Kind != "command" || component.Health.Path != "" || component.Health.Port != 0 ||
		!slices.Equal(component.Health.Command, engine.HomeAssistantHomeKitHealthCommand()) {
		return fail(ErrInvalidPlan, path+".health", "HomeKit Bridge companion requires the fixed governed health command")
	}
	wantLimits := homeAssistantHomeKitLimits()
	if component.Resources == nil || *component.Resources != wantLimits {
		return fail(ErrInvalidPlan, path+".resources", "HomeKit Bridge companion resources differ from the closed 128m/32m contract")
	}
	wantVolumes := []selectedPaaSRuntimeVolume{homeAssistantHomeKitSharedSocketVolume()}
	if !reflect.DeepEqual(component.Volumes, wantVolumes) {
		return fail(ErrInvalidPlan, path+".volumes", "HomeKit Bridge companion admits only the shared private /run/stackkit-homekit socket volume")
	}
	if err := validateHostNetwork(homeAssistantWorkloadModuleID, component, path); err != nil {
		return err
	}
	return nil
}

func parseOptionalStringSetting(settings map[string]json.RawMessage, key, path string) (string, error) {
	raw, set := settings[key]
	if !set {
		return "", nil
	}
	var value *string
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return "", fail(ErrInvalidPlan, path+"."+key, "must be a string")
	}
	return *value, nil
}
