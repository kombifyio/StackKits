package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/kombifyio/stackkits/internal/enteorigins"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"gopkg.in/yaml.v3"
	"slices"
	"sort"
	"strconv"
)

// RenderAppModuleV3 renders a validated declaration into the workload
// Compose model and its YAML. The output is a pure function of the
// declaration and the context.
//
//nolint:gocyclo // One renderer keeps every admitted mount and exception visible together.
func RenderAppModuleV3(module AppModuleV3, ctx AppModuleRenderContext) (AppModuleRender, error) {
	path := "render." + module.ModuleRef
	if err := ValidateAppModuleV3(module); err != nil {
		return AppModuleRender{}, err
	}
	if !ComposePayloadProjectPattern.MatchString(AppModuleComposeProjectName(module.WorkloadRef, ctx.NodeRef)) || ctx.NodeRef == "" {
		return AppModuleRender{}, fail(ErrRendererFailure, path+".nodeRef", "node reference does not form a Compose project name")
	}
	routingNetwork := ""
	if module.ModuleRef == EntePhotosModuleRef {
		if ctx.Route == nil {
			return AppModuleRender{}, fail(ErrRendererFailure, path+".route", "Ente Photos requires a declared private HTTPS route")
		}
		origins, err := enteorigins.ValidateRoute(enteorigins.RouteInput{
			Host:        ctx.Route.Host,
			Path:        ctx.Route.Path,
			Port:        ctx.Route.Port,
			Protocol:    ctx.Route.Protocol,
			Exposure:    ctx.Route.Exposure,
			IngressAuth: module.Route.IngressAuth,
			TLSRequired: ctx.Route.TLSRequired,
			TLSMode:     ctx.Route.TLSMode,
		})
		if err != nil {
			return AppModuleRender{}, wrap(ErrRendererFailure, path+".route", "validate Ente Photos route", err)
		}
		normalized := *ctx.Route
		normalized.Host = origins.PhotosHost
		normalized.Path = enteorigins.RequiredPath
		// The API, account and storage origins exist for the primary host only.
		normalized.AdditionalHosts = nil
		ctx.Route = &normalized
	}
	if ctx.Route != nil {
		if module.Route == nil {
			return AppModuleRender{}, fail(ErrRendererFailure, path+".route", "module declares no route endpoint")
		}
		var err error
		if routingNetwork, err = CoreRoutingNetwork(ctx.Route.CoreModuleRef); err != nil {
			return AppModuleRender{}, wrap(ErrRendererFailure, path+".route.coreModuleRef", "resolve routing network", err)
		}
	}
	if ctx.HomeKitBridgeIP != "" && module.ModuleRef != "stackkits-home-assistant-runtime" {
		return AppModuleRender{}, fail(ErrRendererFailure, path+".settings."+HomeAssistantHomeKitSettingRef, "HomeKit Bridge IP is admitted only for stackkits-home-assistant-runtime")
	}
	homeAssistantMatterEnabled := false
	homeAssistantHomeKitEnabled := false
	homeKitBridgeIP := ""
	homeAssistantLANHelper := false
	if module.ModuleRef == "stackkits-home-assistant-runtime" {
		lanDiscovery := ctx.EnabledSettings[HomeAssistantLANDiscoverySettingRef]
		matterServer := ctx.EnabledSettings[HomeAssistantMatterServerSettingRef]
		if ctx.EnabledSettings[HomeAssistantHomeKitSettingRef] {
			return AppModuleRender{}, fail(ErrRendererFailure, path+".settings."+HomeAssistantHomeKitSettingRef, "HomeKit Bridge opt-in requires typed HomeKitBridgeIP and cannot be enabled via EnabledSettings")
		}
		if matterServer && !lanDiscovery {
			return AppModuleRender{}, fail(ErrRendererFailure, path+".settings.matter-server", "Matter Server requires explicit home-only lan-discovery opt-in")
		}
		if (lanDiscovery || matterServer) && (ctx.Route == nil || !HomeCore(ctx.Route.CoreModuleRef)) {
			return AppModuleRender{}, fail(ErrRendererFailure, path+".settings.lan-discovery", "Home Assistant LAN discovery and Matter Server are admitted on Home sites with a Home core only")
		}
		if ctx.HomeKitBridgeIP != "" {
			if !ValidHomeKitLANIP(ctx.HomeKitBridgeIP) {
				return AppModuleRender{}, fail(ErrRendererFailure, path+".settings."+HomeAssistantHomeKitSettingRef, "HomeKit Bridge IP %q must be a canonical RFC 1918 IPv4 address", ctx.HomeKitBridgeIP)
			}
			if !lanDiscovery {
				return AppModuleRender{}, fail(ErrRendererFailure, path+".settings."+HomeAssistantHomeKitSettingRef, "HomeKit Bridge requires explicit home-only lan-discovery opt-in")
			}
			if ctx.Route == nil || !HomeCore(ctx.Route.CoreModuleRef) ||
				(ctx.Route.Exposure != "local" && ctx.Route.Exposure != "remote-private") {
				return AppModuleRender{}, fail(ErrRendererFailure, path+".settings."+HomeAssistantHomeKitSettingRef, "HomeKit Bridge is admitted only for routed private Home Core deployments (local or remote-private)")
			}
			homeAssistantHomeKitEnabled = true
			homeKitBridgeIP = ctx.HomeKitBridgeIP
		}
		homeAssistantMatterEnabled = matterServer
		// Default on for a Home node; only an explicit false turns it off.
		value, set := ctx.EnabledSettings[HomeAssistantLANDiscoverySettingRef]
		homeAssistantLANHelper = ctx.Route != nil && resolvedplan.HomeAssistantLANHelperRuns(set, value, ctx.Route.CoreModuleRef, "", false)
	}
	activeComponents := make([]AppModuleV3Component, 0, len(module.Components))
	hasMatterInit, hasMatterServer, hasHomeKit := false, false, false
	for _, component := range module.Components {
		if component.EnabledBySetting != "" {
			if module.ModuleRef == "stackkits-home-assistant-runtime" && component.ID == HomeAssistantLANDiscoveryComponentID {
				if !homeAssistantLANHelper {
					continue
				}
			} else if module.ModuleRef == "stackkits-home-assistant-runtime" && component.EnabledBySetting == HomeAssistantHomeKitSettingRef {
				if !homeAssistantHomeKitEnabled {
					continue
				}
			} else if !ctx.EnabledSettings[component.EnabledBySetting] {
				continue
			}
		}
		if homeAssistantMatterEnabled {
			switch component.ID {
			case module.EntryComponent:
				component.DependsOn = append(slices.Clone(component.DependsOn), HomeAssistantMatterSocketInitID)
				component.Volumes = append(slices.Clone(component.Volumes), AppModuleV3Volume{
					ID: HomeAssistantMatterSocketVolumeID, Target: HomeAssistantMatterSocketDir, Class: "cache", Backup: false,
					SharedFrom: &AppModuleV3VolumeSource{ComponentRef: HomeAssistantMatterComponentID, VolumeRef: HomeAssistantMatterSocketVolumeID},
				})
			case HomeAssistantMatterSocketInitID:
				hasMatterInit = true
			case HomeAssistantMatterComponentID:
				hasMatterServer = true
			}
		}
		if homeAssistantHomeKitEnabled {
			switch component.ID {
			case module.EntryComponent:
				component.Volumes = append(slices.Clone(component.Volumes), AppModuleV3Volume{
					ID: HomeAssistantHomeKitSocketVolumeID, Target: HomeAssistantHomeKitSocketDir, Class: "cache", Backup: false,
				})
			case HomeAssistantHomeKitComponentID:
				hasHomeKit = true
			}
		}
		if homeAssistantLANHelper && component.ID == module.EntryComponent {
			component.Volumes = append(slices.Clone(component.Volumes), AppModuleV3Volume{
				ID: HomeAssistantLANDiscoverySocketVolumeID, Target: HomeAssistantLANDiscoverySocketDir, Class: "cache", Backup: false,
			})
		}
		activeComponents = append(activeComponents, component)
	}
	if homeAssistantMatterEnabled && (!hasMatterInit || !hasMatterServer) {
		return AppModuleRender{}, fail(ErrRendererFailure, path+".components", "Matter Server opt-in requires both matter-socket-init and matter-server components")
	}
	if homeAssistantHomeKitEnabled && !hasHomeKit {
		return AppModuleRender{}, fail(ErrRendererFailure, path+".components", "HomeKit Bridge opt-in requires the homekit-bridge-lan component")
	}
	document := WorkloadComposeDocument{
		Name:     AppModuleComposeProjectName(module.WorkloadRef, ctx.NodeRef),
		Services: map[string]WorkloadComposeService{},
		Networks: map[string]WorkloadComposeNetwork{},
		Volumes:  map[string]map[string]any{},
	}
	result := AppModuleRender{ProjectName: document.Name, ConfigFiles: map[string][]byte{}, SecretVariables: map[string]string{}}
	lifecycle := make(map[string]string, len(activeComponents))
	for _, component := range activeComponents {
		lifecycle[component.ID] = component.Lifecycle
		for _, networkRef := range component.Networks {
			document.Networks[networkRef] = WorkloadComposeNetwork{Internal: module.Networks[networkRef].Internal}
		}
	}
	routeHost := ""
	if ctx.Route != nil {
		routeHost = ctx.Route.Host
	}
	configInput := ConfigRenderInput{RouteHost: routeHost, EnabledSettings: ctx.EnabledSettings, HomeKitBridgeIP: homeKitBridgeIP, LANDiscoveryHelper: homeAssistantLANHelper}
	profileApplied := ctx.AcceleratorProfile == ""
	companionsApplied, memoryRaised := 0, 0
	for componentID := range ctx.OfflineModels {
		if !slices.ContainsFunc(activeComponents, func(active AppModuleV3Component) bool { return active.ID == componentID && active.OfflineModel != nil }) {
			return AppModuleRender{}, fail(ErrRendererFailure, path+".components."+componentID+".offlineModel", "component imports no offline model")
		}
	}
	for _, component := range activeComponents {
		component, err := appModuleWithSettings(component, ctx.Settings)
		if err != nil {
			return AppModuleRender{}, wrap(ErrRendererFailure, path+".components."+component.ID+".settingVariants", "apply the owner's settings", err)
		}
		if len(ctx.OfflineModels) != 0 {
			component.Egress = false
		}
		offlineModel := ctx.OfflineModels[component.ID]
		if offlineModel != "" {
			component.Command, component.CommandOptions = component.OfflineModel.Command, nil
		}
		for _, option := range component.CommandOptions {
			if !ctx.EnabledSettings[option.UnlessSetting] && !(option.UnlessAccelerated && ctx.AcceleratorProfile != "") {
				component.Command = append(slices.Clone(component.Command), option.Arguments...)
			}
		}
		var trustedAuthorities []string
		component, trustedAuthorities = AppModuleWithCompanions(component, ctx.Companions)
		if profile, declared := component.Traits.AcceleratorProfiles[ctx.AcceleratorProfile]; declared {
			component.Traits.Accelerator = &AppModuleV3Accelerator{Access: profile.Access, ProfileRef: ctx.AcceleratorProfile}
			if profile.Image != nil {
				component.Image = *profile.Image
			}
			profileApplied = true
		}
		if ctx.EntryImage != nil && component.ID == module.EntryComponent {
			// A declared start interval belongs to the declared image.
			component.Image, component.Health.StartInterval = *ctx.EntryImage, ""
		}
		if image, moved := ctx.CompanionImages[component.ID]; moved {
			if component.ID == module.EntryComponent {
				return AppModuleRender{}, fail(ErrRendererFailure, path+".components."+component.ID, "the entry component takes no companion release")
			}
			component.Image, component.Health.StartInterval = image, ""
			component.Volumes = slices.Clone(component.Volumes)
			for index := range component.Volumes {
				component.Volumes[index].Target = resolvedplan.CompanionVolumeTarget(image.Ref, component.Volumes[index].Target)
			}
			companionsApplied++
		}
		componentPath := path + ".components." + component.ID
		service := WorkloadComposeService{
			Image:       component.Image.Ref + "@" + component.Image.Digest,
			PullPolicy:  component.PullPolicy,
			Command:     composeLiteralArguments(component.Command),
			Entrypoint:  composeLiteralArguments(component.Entrypoint),
			DependsOn:   map[string]WorkloadComposeDependency{},
			Environment: map[string]string{},
			Networks:    append([]string(nil), component.Networks...),
			DNS:         append([]string(nil), component.DNS...),
			ExtraHosts:  append([]string(nil), component.ExtraHosts...),
			MACAddress:  component.MACAddress,
			Labels: map[string]string{
				"io.stackkit.health-failure":  component.HealthFailure,
				WorkloadComposeLifecycleLabel: component.Lifecycle,
			},
		}
		if len(service.DNS) == 0 {
			service.DNS = nil
		}
		if len(service.ExtraHosts) == 0 {
			service.ExtraHosts = nil
		}
		for name, value := range component.Labels {
			service.Labels[name] = value
		}
		if selected, bound := ctx.ProfileResources[component.ID]; bound {
			if !component.ResourcesFromComputeProfile {
				return AppModuleRender{}, fail(ErrRendererFailure, componentPath+".resources", "module takes no resources from a compute profile")
			}
			component.Resources = &selected
		}
		if limit, raised := ctx.MemoryLimits[component.ID]; raised {
			if !module.AdmitsMemoryRaise(component.ID, limit) {
				return AppModuleRender{}, fail(ErrRendererFailure, componentPath+".resources", "memory limit %q is no admitted raise", limit)
			}
			resources := *component.Resources
			resources.MemoryLimit = limit
			component.Resources = &resources
			memoryRaised++
		}
		service.Deploy = appModuleDeploy(component.Resources)
		if component.Egress {
			document.Networks[appModuleEgressNetwork] = WorkloadComposeNetwork{}
			service.Networks = append(service.Networks, appModuleEgressNetwork)
		}
		if component.Lifecycle == "daemon" {
			service.Restart = "unless-stopped"
			service.Logging = &WorkloadComposeLogging{Driver: "json-file", Options: map[string]string{"max-size": "10m", "max-file": "3"}}
			if score, ok := appModuleRoleOOMScoreAdj[component.Role]; ok {
				service.OOMScoreAdj = &score
			}
		}
		if component.Restart != "" {
			service.Restart = component.Restart
		}
		if component.Logging != nil {
			service.Logging = &WorkloadComposeLogging{Driver: component.Logging.Driver, Options: component.Logging.Options}
		}
		applyAppModuleSecurity(component.Security, &service)
		for _, dependency := range component.DependsOn {
			depLifecycle, active := lifecycle[dependency]
			if !active {
				return AppModuleRender{}, fail(ErrRendererFailure, componentPath+".dependsOn", "dependency %q is not active", dependency)
			}
			condition := "service_started"
			if depLifecycle != "daemon" {
				condition = "service_completed_successfully"
			}
			if override, ok := component.DependsOnConditions[dependency]; ok {
				condition = override
			}
			service.DependsOn[dependency] = WorkloadComposeDependency{Condition: condition}
		}
		for key, value := range component.Environment {
			service.Environment[key] = composeLiteral(value)
		}
		if module.ModuleRef == EntePhotosModuleRef && component.ID == EntePhotosMuseumComponentID {
			service.Environment[EntePhotosDisableRegistrationEnvVar] = strconv.FormatBool(ctx.EnabledSettings[EntePhotosDisableRegistrationSettingRef])
		}
		if homeAssistantHomeKitEnabled && module.ModuleRef == "stackkits-home-assistant-runtime" && component.ID == HomeAssistantHomeKitComponentID {
			service.Entrypoint = composeLiteralArguments(HomeAssistantHomeKitEntrypoint())
			service.Command = nil
			service.Environment[homeAssistantHomeKitEnvLANIP] = composeLiteral(homeKitBridgeIP)
		}
		if homeAssistantLANHelper && component.ID == HomeAssistantLANDiscoveryComponentID {
			service.Entrypoint = composeLiteralArguments(HomeAssistantLANDiscoveryEntrypoint())
		}
		for key, source := range component.EnvironmentFromRoute {
			if _, conflict := service.Environment[key]; conflict {
				return AppModuleRender{}, fail(ErrRendererFailure, componentPath+".environmentFromRoute", "%s conflicts with a declared variable", key)
			}
			if ctx.Route == nil {
				// Without a delivery route the legacy renderer binds nothing.
				continue
			}
			value, err := AppModuleRouteValue(source, *ctx.Route, trustedAuthorities...)
			if err != nil {
				return AppModuleRender{}, wrap(ErrRendererFailure, componentPath+".environmentFromRoute."+key, "derive route value", err)
			}
			service.Environment[key] = composeLiteral(value)
		}
		if sandbox := component.Traits.SandboxRuntime; sandbox != nil {
			service.Runtime = sandbox.Runtime
			for key, value := range sandbox.CompanionEnv {
				if _, conflict := service.Environment[key]; conflict {
					return AppModuleRender{}, fail(ErrRendererFailure, componentPath+".traits.sandboxRuntime", "companion variable %s conflicts", key)
				}
				service.Environment[key] = composeLiteral(value)
			}
		}
		if component.Runtime != "" {
			service.Runtime = component.Runtime
		}
		for name, value := range ctx.SettingEnvironment[component.ID] {
			if _, conflict := service.Environment[name]; conflict || !slices.Contains(component.SettingEnvironment, name) {
				return AppModuleRender{}, fail(ErrRendererFailure, componentPath+".settingEnvironment", "%s conflicts with a declared variable or is not declared", name)
			}
			service.Environment[name] = composeLiteral(value)
		}
		for _, name := range component.RestoreActivationEnvironment {
			if _, conflict := service.Environment[name]; conflict {
				return AppModuleRender{}, fail(ErrRendererFailure, componentPath+".restoreActivationEnvironment", "%s conflicts with a declared variable", name)
			}
			service.Environment[name] = "${" + RestoreActivationComposeVariable + ":-false}"
		}
		for environmentName, slot := range component.SecretEnvironment {
			variable := AppModuleSecretVariable(component.ID, environmentName)
			result.SecretVariables[variable] = slot
			service.Environment[environmentName] = "${" + variable + ":?required}"
		}
		for _, file := range component.SecretFiles {
			variable := AppModuleSecretVariable(component.ID, "FILE_"+file.Slot)
			result.SecretVariables[variable] = file.Slot
			if document.Secrets == nil {
				document.Secrets = map[string]WorkloadComposeSecret{}
			}
			name := component.ID + "-" + file.Slot
			document.Secrets[name] = WorkloadComposeSecret{Environment: variable}
			service.Secrets = append(service.Secrets, WorkloadComposeServiceSecret{
				Source: name, Target: file.Target, UID: strconv.Itoa(file.UID), GID: strconv.Itoa(file.GID), Mode: 0o400,
			})
			if _, conflict := service.Environment[file.PathEnvironment]; conflict {
				return AppModuleRender{}, fail(ErrRendererFailure, componentPath+".secretFiles", "path variable %s conflicts", file.PathEnvironment)
			}
			service.Environment[file.PathEnvironment] = file.PathValue()
		}
		for _, volume := range component.Volumes {
			if source := ctx.OwnerSources[volume.OwnerSource]; volume.OwnerSource != "" && source != "" {
				service.Volumes = append(service.Volumes, map[string]any{
					"type": "bind", "source": source, "target": volume.Target,
					"read_only": true, "bind": map[string]any{"create_host_path": false},
				})
				continue
			}
			if volume.SharedFrom != nil && !governedAppModuleV3SharedVolume(module.ModuleRef, component.ID, volume) {
				return AppModuleRender{}, fail(ErrRendererFailure, componentPath+".volumes", "shared volume %q is not admitted", volume.ID)
			}
			ref := volume.source(component.ID).composeName()
			document.Volumes[ref] = map[string]any{}
			mount := ref + ":" + volume.Target
			if volume.ReadOnly {
				mount += ":ro"
			}
			service.Volumes = append(service.Volumes, mount)
		}
		if offlineModel != "" {
			service.Volumes = append(service.Volumes, map[string]any{
				"type": "bind", "source": offlineModel, "target": component.OfflineModel.Target,
				"read_only": true, "bind": map[string]any{"create_host_path": false},
			})
		}
		configDigest, mountedConfig := sha256.New(), 0
		for _, file := range module.ConfigFiles {
			if file.ComponentRef != component.ID {
				continue
			}
			renderer, _ := LookupConfigRenderer(file.ConfigRendererRef)
			body, err := renderer.Render(configInput)
			if err != nil {
				return AppModuleRender{}, wrap(ErrRendererFailure, componentPath+".configFiles", "render "+file.ConfigRendererRef, err)
			}
			rel := AppModuleConfigRelPath(file.Target)
			service.Volumes = append(service.Volumes, "./"+rel+":"+file.Target+":ro")
			result.ConfigFiles[rel] = []byte(body)
			fmt.Fprintf(configDigest, "%s\x00%d\x00%s", file.Target, len(body), body)
			mountedConfig++
		}
		if mountedConfig > 0 {
			// A changed config file keeps compose.yaml identical; the digest
			// label makes Compose recreate exactly the affected service.
			service.Labels["io.stackkit.config-digest"] = "sha256:" + hex.EncodeToString(configDigest.Sum(nil))
		}
		if component.StopSignal != "" {
			service.StopSignal = component.StopSignal
		}
		if component.Init != nil && *component.Init {
			enabled := true
			service.Init = &enabled
		}
		if component.Health.Kind == "command" {
			healthCommand := component.Health.Command
			if module.ModuleRef == "stackkits-home-assistant-runtime" && component.ID == HomeAssistantHomeKitComponentID {
				healthCommand = HomeAssistantHomeKitHealthCommand()
			}
			service.Healthcheck = &WorkloadComposeHealthcheck{
				Test:     append([]string{"CMD"}, composeLiteralArguments(healthCommand)...),
				Interval: component.Health.Interval, Timeout: component.Health.Timeout,
				Retries: component.Health.Retries, StartPeriod: component.Health.StartPeriod,
				StartInterval: component.Health.StartInterval,
			}
		} else if component.Health.Kind == "http" && component.Health.StartPeriod != "" {
			// Without a test Docker keeps the image's own check.
			service.Healthcheck = &WorkloadComposeHealthcheck{StartPeriod: component.Health.StartPeriod}
		}
		if component.ID == module.EntryComponent {
			// A device workload has no HTTP probe; its service port is bound instead.
			loopbackPort := module.ServicePort
			if component.Health.Kind == "http" {
				loopbackPort = component.Health.Port
			}
			if loopbackPort > 0 {
				service.Ports = []string{fmt.Sprintf("127.0.0.1::%d", loopbackPort)}
			}
			if ctx.Route != nil {
				document.Networks[appModuleRoutingNetwork] = WorkloadComposeNetwork{Name: routingNetwork, External: true}
				service.Networks = append(service.Networks, appModuleRoutingNetwork)
				labels, err := appModuleRouteLabels(module, *ctx.Route, routingNetwork, ctx.OriginServed)
				if err != nil {
					return AppModuleRender{}, wrap(ErrRendererFailure, componentPath+".route", "render route labels", err)
				}
				if homeAssistantLANHelper {
					addHomeAssistantLANAudioLabels(labels, "stackkit-"+module.Route.ServiceRef)
				}
				for key, value := range labels {
					service.Labels[key] = value
				}
			} else if loopbackPort > 0 {
				// Docker binds no published port for a container attached only
				// to internal networks; the entry gets one workload-local bridge.
				document.Networks[appModuleHealthNetwork] = WorkloadComposeNetwork{}
				service.Networks = append(service.Networks, appModuleHealthNetwork)
			}
		}
		traits := component.Traits
		if len(traits.PublishedPorts) != 0 || traits.ACMETLSALPNPort != 0 {
			if ctx.Route == nil || ctx.Route.Host == "" || ctx.Route.Exposure != "public" {
				return AppModuleRender{}, fail(ErrRendererFailure, componentPath+".traits.publishedPorts", "host ports are published only for a public route host")
			}
		}
		if port := traits.ACMETLSALPNPort; port != 0 {
			router := "stackkit-" + module.Route.ServiceRef + "-acme-tls-alpn"
			service.Labels["traefik.tcp.routers."+router+".entrypoints"] = "websecure"
			service.Labels["traefik.tcp.routers."+router+".rule"] = "HostSNI(`" + ctx.Route.Host + "`) && ALPN(`acme-tls/1`)"
			service.Labels["traefik.tcp.routers."+router+".tls.passthrough"] = "true"
			service.Labels["traefik.tcp.routers."+router+".service"] = router
			service.Labels["traefik.tcp.services."+router+".loadbalancer.server.port"] = strconv.Itoa(port)
		}
		if traits.RouteHostLoopback {
			if ctx.Route == nil || ctx.Route.Host == "" {
				return AppModuleRender{}, fail(ErrRendererFailure, componentPath+".traits.routeHostLoopback", "component needs the route host")
			}
			service.ExtraHosts = append(service.ExtraHosts, ctx.Route.Host+":127.0.0.1")
		}
		for _, port := range traits.PublishedPorts {
			binding := fmt.Sprintf("%d:%d/%s", port.HostPort, port.ContainerPort, port.Protocol)
			if port.HostIP != "" {
				binding = port.HostIP + ":" + binding
			}
			service.Ports = append(service.Ports, binding)
		}
		for _, listener := range traits.LANListeners {
			if listener.SettingRef == "" || ctx.EnabledSettings[listener.SettingRef] {
				service.Ports = append(service.Ports, fmt.Sprintf("%d:%d/%s", listener.Port, listener.Port, listener.Protocol))
			}
		}
		for _, device := range traits.DevicePassthrough {
			if hostPath := ctx.DevicePaths[device.SettingRef]; hostPath != "" {
				service.Devices = append(service.Devices, hostPath+":"+device.Target)
			}
		}
		for _, capName := range traits.HostKernelCapabilities {
			switch capName {
			case "kvm":
				service.Devices = append(service.Devices, "/dev/kvm:/dev/kvm")
			case "tun":
				service.Devices = append(service.Devices, "/dev/net/tun:/dev/net/tun")
				service.CapAdd = append(service.CapAdd, "NET_ADMIN")
			case "android-binder":
				// Android's init mounts binderfs and fusectl; upstream
				// requires a privileged container.
				service.Devices = append(service.Devices, "/dev/binder:/dev/binder")
				service.Privileged = true
			}
		}
		if accelerator := traits.Accelerator; accelerator != nil {
			switch accelerator.Access {
			case "cdi":
				if service.Deploy == nil {
					service.Deploy = &WorkloadComposeDeploy{}
				}
				if service.Deploy.Resources.Reservations == nil {
					service.Deploy.Resources.Reservations = &WorkloadComposeResourceBounds{}
				}
				service.Deploy.Resources.Reservations.Devices = append(service.Deploy.Resources.Reservations.Devices, WorkloadComposeDeviceRequest{
					Driver: "cdi", DeviceIDs: []string{"nvidia.com/gpu=all"}, Capabilities: []string{"gpu"},
				})
			case "rocm-device-nodes":
				service.Devices = append(service.Devices, "/dev/kfd:/dev/kfd", "/dev/dri:/dev/dri")
			default:
				return AppModuleRender{}, fail(ErrRendererFailure, componentPath+".traits.accelerator", "accelerator access %q is not governed", accelerator.Access)
			}
		}
		for _, peer := range traits.PeerNetworks {
			if peer.SettingRef != "" && !ctx.EnabledSettings[peer.SettingRef] {
				continue
			}
			key := "peer-" + peer.WorkloadRef + "-" + peer.NetworkRef
			document.Networks[key] = WorkloadComposeNetwork{Name: AppModuleComposeProjectName(peer.WorkloadRef, ctx.NodeRef) + "_" + peer.NetworkRef, External: true}
			service.Networks = append(service.Networks, key)
		}
		for _, pending := range []struct {
			trait    string
			declared bool
		}{
			{TraitBundledPlugin, traits.BundledPlugin != nil},
			{"homeIdentityAccess", traits.HomeIdentityAccess != nil},
			{"pocketIDClient", traits.PocketIDClient != nil},
			{"homeAssistantNotify", traits.HomeAssistantNotify != nil && ctx.EnabledSettings[traits.HomeAssistantNotify.SettingRef]},
			{TraitDockerLifecycleOwner, traits.DockerLifecycleOwner},
			{TraitOwnHostSSH, traits.OwnHostSSH},
		} {
			if pending.declared {
				result.PendingHostTraits = append(result.PendingHostTraits, PendingHostTrait{ComponentID: component.ID, Trait: pending.trait})
			}
		}
		if traits.HostNetwork {
			service.NetworkMode = "host"
			service.Networks = nil
		}
		sort.Strings(service.Networks)
		sort.SliceStable(service.Volumes, func(i, j int) bool {
			return fmt.Sprint(service.Volumes[i]) < fmt.Sprint(service.Volumes[j])
		})
		if len(service.Volumes) == 0 {
			service.Volumes = nil
		}
		document.Services[component.ID] = service
	}
	if !profileApplied {
		return AppModuleRender{}, fail(ErrRendererFailure, path+".acceleratorProfile", "module declares no accelerator profile %q", ctx.AcceleratorProfile)
	}
	if memoryRaised != len(ctx.MemoryLimits) {
		return AppModuleRender{}, fail(ErrRendererFailure, path+".components", "a memory limit names a component the workload does not run")
	}
	if companionsApplied != len(ctx.CompanionImages) {
		return AppModuleRender{}, fail(ErrRendererFailure, path+".components", "a companion release names a component the workload does not run")
	}
	compose, err := yaml.Marshal(document)
	if err != nil {
		return AppModuleRender{}, wrap(ErrRendererFailure, path, "marshal workload Compose definition", err)
	}
	result.Document, result.Compose = document, compose
	return result, nil
}
