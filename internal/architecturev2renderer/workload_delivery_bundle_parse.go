package architecturev2renderer

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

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
	application, known := ApplicationByModule(bundle.Workload.ModuleRef)
	profiled := known && application.profiledBundle
	if bundle.Workload.ModuleRef == mosquittoWorkloadModuleID && !profiled {
		return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, path+".workload.moduleRef", "broker requires its registered profile reader")
	}
	allowedVersion := bundle.APIVersion == "stackkit.workload-bundle/v2" ||
		(bundle.APIVersion == "stackkit."+profileBundleFormat && profiled) ||
		(bundle.APIVersion == guacamoleWorkloadAPIVersion && bundle.Workload.ModuleRef == guacamoleWorkloadModuleID)
	if !allowedVersion ||
		bundle.Workload.Delivery != "application-adapter" ||
		bundle.Ownership.ExecutionAdapter != "selected-application-adapter" ||
		bundle.Ownership.ProviderLifecycle != "not-owned" ||
		bundle.Ownership.Credentials != "opaque-references-only" {
		return ApplicationDeliveryBundleDescriptor{}, fail(ErrInvalidPlan, path, "common workload delivery identity differs from v2")
	}
	for _, slug := range []string{"dokuwiki", "pihole", "openhab", "papra", "snappymail"} {
		if "stackkits-"+slug+"-runtime" == bundle.Workload.ModuleRef {
			if _, err := ParseWorkloadBundleByModule(bundle.Workload.ModuleRef, data); err != nil {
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
	if profiled {
		if _, err := application.Parse(data); err != nil {
			return ApplicationDeliveryBundleDescriptor{}, err
		}
	} else if bundle.Workload.ModuleRef != guacamoleWorkloadModuleID && len(bundle.ComputeProfile) != 0 {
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
		if component.PocketIDClient != nil && !component.PocketIDClient.BesideOwnLogin && bundle.DeliveryRoute == nil {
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
	if err := applyWorkloadMemoryLimits(&descriptor, bundle.Workload.MemoryLimitOverrides, path+".workload.memoryLimitOverrides"); err != nil {
		return ApplicationDeliveryBundleDescriptor{}, err
	}
	if err := applyWorkloadModuleSettings(&descriptor, bundle.Workload.Settings, path+".workload.settings"); err != nil {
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
