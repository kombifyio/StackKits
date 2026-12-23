package architecturev2renderer

import (
	"reflect"
	"slices"

	"github.com/kombifyio/stackkits/internal/engine"
)

const (
	homeAssistantLANDiscoveryComponentID = engine.HomeAssistantLANDiscoveryComponentID

	nativeDockerLANDiscoverySocketVolumeMount = "home-assistant-" + engine.HomeAssistantLANDiscoverySocketVolumeID + ":" + engine.HomeAssistantLANDiscoverySocketDir
)

func homeAssistantLANDiscoverySocketVolume() selectedPaaSRuntimeVolume {
	return selectedPaaSRuntimeVolume{
		ID:     engine.HomeAssistantLANDiscoverySocketVolumeID,
		Target: engine.HomeAssistantLANDiscoverySocketDir,
		Class:  "cache",
		Backup: false,
	}
}

func homeAssistantLANDiscoverySharedSocketVolume() selectedPaaSRuntimeVolume {
	volume := homeAssistantLANDiscoverySocketVolume()
	volume.SharedFrom = &selectedPaaSVolumeSource{ComponentRef: homeAssistantWorkloadUnitID, VolumeRef: engine.HomeAssistantLANDiscoverySocketVolumeID}
	return volume
}

func homeAssistantLANDiscoveryEnabled(components []selectedPaaSRuntimeComponent) bool {
	return slices.ContainsFunc(components, func(component selectedPaaSRuntimeComponent) bool {
		return component.ID == homeAssistantLANDiscoveryComponentID
	})
}

func governedHomeAssistantLANDiscoverySocketShareRaw(moduleRef, componentID string, volume selectedPaaSRuntimeVolume) bool {
	return moduleRef == homeAssistantWorkloadModuleID && componentID == homeAssistantLANDiscoveryComponentID &&
		reflect.DeepEqual(volume, homeAssistantLANDiscoverySharedSocketVolume())
}

// validateHomeAssistantLANDiscoveryComponent enforces the closed contract of
// the host-network mDNS helper: the pinned Home Assistant image and its
// Python, unprivileged and read-only, one shared socket volume and nothing else.
func validateHomeAssistantLANDiscoveryComponent(component selectedPaaSRuntimeComponent, path string) error {
	limits := selectedPaaSRuntimeLimits{MemoryLimit: "128m", MemoryReservation: "32m"}
	if component.ID != homeAssistantLANDiscoveryComponentID ||
		component.Role != "application" || component.Lifecycle != "daemon" ||
		(component.HealthFailure != "" && component.HealthFailure != "blocking") ||
		component.Image.Ref != homeAssistantImageRef || component.Image.Digest != homeAssistantImageDigest ||
		!component.HostNetwork || len(component.NetworkRefs) != 0 || component.Egress ||
		!exactStringList(component.DependsOn, []string{homeAssistantWorkloadUnitID}) ||
		len(component.Command) != 0 || !slices.Equal(component.Entrypoint, engine.HomeAssistantLANDiscoveryEntrypoint()) ||
		len(component.Environment) != 0 || component.StopSignal != "" || component.Init || component.SandboxRuntime != "" ||
		len(component.OwnerEnvironment) != 0 || len(component.SecretEnvironment) != 0 || len(component.SecretFiles) != 0 ||
		len(component.RestoreActivationEnvironment) != 0 || component.RouteHostLoopback || component.DockerLifecycleOwner != nil ||
		len(component.PublishedPorts) != 0 || len(component.RouteHostEnvironment) != 0 || component.AcmeTLSALPNPort != 0 ||
		len(component.LANListeners) != 0 || component.DevicePassthrough != nil || len(component.Devices) != 0 ||
		component.Accelerator != nil || len(component.PeerNetworks) != 0 ||
		len(component.CompanionEnvironment) != 0 || len(component.CompanionSecretEnvironment) != 0 ||
		component.HomeIdentityAccess != nil || component.PocketIDClient != nil || component.JellyfinSSOPlugin != nil ||
		component.HomeAssistantOIDC != nil || component.HomeAssistantNotify != nil ||
		component.Health.Kind != "command" || component.Health.Path != "" || component.Health.Port != 0 ||
		!slices.Equal(component.Health.Command, engine.HomeAssistantLANDiscoveryHealthCommand()) ||
		component.Resources == nil || *component.Resources != limits ||
		!reflect.DeepEqual(component.Volumes, []selectedPaaSRuntimeVolume{homeAssistantLANDiscoverySharedSocketVolume()}) {
		return fail(ErrInvalidPlan, path, "LAN discovery helper differs from the closed private companion contract")
	}
	return validateHostNetwork(homeAssistantWorkloadModuleID, component, path)
}

// validateLANDiscoveryService is the same contract on the translated Compose
// service of the Stage 2 native Docker root.
func (r *nativeDockerRender) validateLANDiscoveryService(servicePath string, service WorkloadComposeService) error {
	homeAssistant, hasHA := r.document.Services[homeAssistantWorkloadUnitID]
	dependency, depends := service.DependsOn[homeAssistantWorkloadUnitID]
	entrypoint, err := unescapeComposeLiteralList(service.Entrypoint)
	if err != nil || !hasHA || homeAssistant.NetworkMode != "" || service.Image != homeAssistant.Image ||
		service.Image != homeAssistantImageRef+"@"+homeAssistantImageDigest ||
		r.oneShot[homeAssistantLANDiscoveryComponentID] || (service.Restart != "" && service.Restart != "unless-stopped") ||
		service.NetworkMode != "host" || len(service.Networks) != 0 || len(service.Ports) != 0 ||
		len(service.Devices) != 0 || len(service.ExtraHosts) != 0 || len(service.Secrets) != 0 ||
		len(service.Environment) != 0 || len(service.Command) != 0 || service.StopSignal != "" || service.Init != nil ||
		len(service.DependsOn) != 1 || !depends || dependency.Condition != "service_started" ||
		len(service.Volumes) != 1 || service.Volumes[0] != any(nativeDockerLANDiscoverySocketVolumeMount) ||
		!slices.Equal(entrypoint, engine.HomeAssistantLANDiscoveryEntrypoint()) ||
		!slices.Equal(service.CapDrop, []string{nativeDockerHomeKitCapDropAll}) ||
		!slices.Equal(service.SecurityOpt, []string{nativeDockerHomeKitSecurityOpt}) ||
		service.User != nativeDockerHomeKitBridgeUser || !service.ReadOnly {
		return fail(ErrRendererFailure, servicePath, "LAN discovery helper differs from the closed private companion contract")
	}
	return nil
}
