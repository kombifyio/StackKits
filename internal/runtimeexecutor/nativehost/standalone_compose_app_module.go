package nativehost

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/engine"
)

// renderAppModule renders a workload whose production Compose project comes
// from its embedded #AppModuleV3 declaration (ADR-0055 Stage 1). The bundle
// supplies only the plan-bound facts: node, route, owner-enabled settings,
// secret references, raised memory limits and an admitted entry release. The
// component graph is the declaration's, and a bundle that states another graph
// is refused. Secret material and the identity rights resolve on this node,
// after the engine render, through the same owners every other workload uses.
func (o *osStandaloneComposeWorkloadOperations) renderAppModule(
	module engine.AppModuleV3,
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	facts standaloneComposeHostFacts,
) ([]byte, []byte, map[string][]byte, error) {
	ctx, err := appModuleRenderInput(module, bundle)
	if err != nil {
		return nil, nil, nil, err
	}
	ctx.OriginServed = o.originServes(bundle.Route)
	render, err := engine.RenderAppModuleV3(module, ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := appModuleRenderMatchesBundle(module, render, bundle); err != nil {
		return nil, nil, nil, err
	}
	secretValues := make(map[string]string, len(render.SecretVariables))
	prepared := false
	for variable, slot := range render.SecretVariables {
		var material []byte
		if facts.activation != nil && slot == immichIssuedSlot {
			material, err = facts.activation.ForApply(o.workspaceRoot, bundle.SecretRefs[slot], slot)
			prepared = true
		} else {
			material, err = o.workloadSecretMaterial(bundle.SecretRefs[slot])
		}
		if err != nil {
			return nil, nil, nil, fmt.Errorf("resolve owner-only material for secret slot %q: %w", slot, err)
		}
		secretValues[variable] = string(material)
		clear(material)
	}
	if facts.activation != nil && !prepared {
		return nil, nil, nil, errors.New("the pending credential has no authorized component binding")
	}
	document, configFiles := render.Document, render.ConfigFiles
	for _, component := range bundle.Components {
		service := document.Services[component.ID]
		if err := o.encodeSecretReferences(bundle, component, document.Name, secretValues); err != nil {
			return nil, nil, nil, err
		}
		if err := o.bindOwnerEnvironment(component, &service); err != nil {
			return nil, nil, nil, err
		}
		if err := o.bindComponentHostTraits(bundle, component, facts, document, &service, secretValues, configFiles); err != nil {
			return nil, nil, nil, err
		}
		if err := bindGameNodeHostPaths(module, bundle, component, facts.dockerRoot, document.Name, &service); err != nil {
			return nil, nil, nil, err
		}
		if err := mountLibraryFolder(&document, component.ID, &service, facts.libraryFolder); err != nil {
			return nil, nil, nil, err
		}
		sort.SliceStable(service.Volumes, func(i, j int) bool {
			return fmt.Sprint(service.Volumes[i]) < fmt.Sprint(service.Volumes[j])
		})
		document.Services[component.ID] = service
	}
	return finishStandaloneComposeProject(bundle, document, secretValues, configFiles)
}

// bindGameNodeHostPaths gives the Docker lifecycle owner (Wings, ADR-0043) the
// daemon socket and its containers' logs. Wings hands its data path to the
// daemon for the game containers, so every component that mounts that volume
// also sees it at its own path on this host.
func bindGameNodeHostPaths(
	module engine.AppModuleV3,
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	dockerRoot, project string,
	service *standaloneComposeService,
) error {
	selfPaths := map[string]bool{}
	for _, declared := range module.Components {
		for _, volume := range declared.Volumes {
			if volume.SelfPath {
				selfPaths[engine.AppModuleComposeVolumeName(declared.ID, volume.ID)] = true
			}
		}
	}
	for _, volume := range component.Volumes {
		ref := volume.ComposeName(component.ID)
		if !selfPaths[ref] {
			continue
		}
		if dockerRoot == "" {
			return errors.New("the game node's data volume needs the Docker data root of this host")
		}
		hostPath := filepath.Join(dockerRoot, "volumes", project+"_"+ref, "_data")
		service.Volumes = append(service.Volumes, ref+":"+hostPath)
		service.Environment[architecturev2renderer.GameDataHostPathEnv] = hostPath
	}
	if !component.DockerLifecycleOwner {
		return nil
	}
	if bundle.DaemonSocketPath == "" || dockerRoot == "" {
		return errors.New("Docker lifecycle ownership needs the daemon socket and data root of this host")
	}
	containers := filepath.Join(dockerRoot, "containers")
	service.Volumes = append(service.Volumes,
		map[string]any{"type": "bind", "source": bundle.DaemonSocketPath, "target": "/var/run/docker.sock", "bind": map[string]any{"create_host_path": false}},
		map[string]any{"type": "bind", "source": containers, "target": containers, "read_only": true, "bind": map[string]any{"create_host_path": false}},
	)
	return nil
}

// encodeSecretReferences writes each governed reference file in the form the
// pinned image reads. An existing bcrypt verifier stays while it still
// authenticates the custody value.
func (o *osStandaloneComposeWorkloadOperations) encodeSecretReferences(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	project string,
	secretValues map[string]string,
) error {
	for name, slot := range component.SecretEnvironment {
		file, governed := architecturev2renderer.GovernedWorkloadSecretReferenceFile(bundle.ModuleRef, component.ID, name)
		if !governed {
			continue
		}
		variable := standaloneComposeSecretVariable(component.ID, "FILE_"+slot)
		content, err := o.secretReferenceFileContent(file, secretValues[variable], project, variable)
		if err != nil {
			return fmt.Errorf("secret slot %q: %w", slot, err)
		}
		secretValues[variable] = content
	}
	return nil
}

// appModuleRenderInput derives the engine's plan-bound input: the settings the
// plan enabled, an admitted entry release and the delivery route.
func appModuleRenderInput(
	module engine.AppModuleV3,
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
) (engine.AppModuleRenderContext, error) {
	ctx := engine.AppModuleRenderContext{
		NodeRef: bundle.NodeRef, EnabledSettings: map[string]bool{}, Settings: map[string]string{}, OfflineModels: map[string]string{},
		DevicePaths: map[string]string{}, OwnerSources: map[string]string{},
		ProfileResources: map[string]engine.AppModuleV3Resources{}, SettingEnvironment: map[string]map[string]string{},
		MemoryLimits: map[string]string{},
	}
	maps.Copy(ctx.Settings, bundle.Settings)
	if bundle.WorkloadRef != module.WorkloadRef || bundle.EntryComponent != module.EntryComponent {
		return ctx, errors.New("workload bundle differs from its module declaration")
	}
	for _, component := range bundle.Components {
		index := slices.IndexFunc(module.Components, func(declared engine.AppModuleV3Component) bool { return declared.ID == component.ID })
		if index < 0 {
			return ctx, fmt.Errorf("workload bundle component %q is not declared by its module", component.ID)
		}
		declared := module.Components[index]
		switch setting := declared.EnabledBySetting; setting {
		case "":
		case engine.HomeAssistantHomeKitSettingRef:
			ctx.HomeKitBridgeIP = component.Environment["HOMEKIT_LAN_IP"]
			ctx.EnabledSettings[engine.HomeAssistantLANDiscoverySettingRef] = true
		case engine.HomeAssistantMatterServerSettingRef:
			ctx.EnabledSettings[setting] = true
			ctx.EnabledSettings[engine.HomeAssistantLANDiscoverySettingRef] = true
		default:
			ctx.EnabledSettings[setting] = true
		}
		if component.HomeAssistantNotify != nil {
			ctx.EnabledSettings[component.HomeAssistantNotify.SettingRef] = true
		}
		if module.ModuleRef == engine.EntePhotosModuleRef && component.ID == engine.EntePhotosMuseumComponentID {
			ctx.EnabledSettings[engine.EntePhotosDisableRegistrationSettingRef] = component.Environment[engine.EntePhotosDisableRegistrationEnvVar] == "true"
		}
		if declared.ResourcesFromComputeProfile {
			// A plan without a compute profile states no ceilings.
			selected := engine.AppModuleV3Resources{}
			if limits := component.Resources; limits != nil {
				selected = engine.AppModuleV3Resources{MemoryLimit: limits.MemoryLimit, MemoryReservation: limits.MemoryReservation, CPUs: limits.CPUs}
			}
			ctx.ProfileResources[component.ID] = selected
		}
		// The bundle parser admitted a raised limit; every other difference in
		// resources stays refused after the render.
		if limits := component.Resources; limits != nil && module.AdmitsMemoryRaise(component.ID, limits.MemoryLimit) {
			ctx.MemoryLimits[component.ID] = limits.MemoryLimit
		}
		for _, name := range declared.SettingEnvironment {
			if value, computed := component.Environment[name]; computed {
				if ctx.SettingEnvironment[component.ID] == nil {
					ctx.SettingEnvironment[component.ID] = map[string]string{}
				}
				ctx.SettingEnvironment[component.ID][name] = value
			}
		}
		appModuleOwnerRights(module, declared, component, &ctx)
		if accelerator := component.Accelerator; accelerator != nil {
			profile, admitted := declared.Traits.AcceleratorProfiles[accelerator.Profile]
			if !admitted || profile.Access != accelerator.Access {
				return ctx, fmt.Errorf("workload bundle component %q accelerator differs from its module declaration", component.ID)
			}
			ctx.AcceleratorProfile = accelerator.Profile
			if profile.Image != nil {
				declared.Image = *profile.Image
			}
		}
		image := engine.AppModuleV3Image{Ref: component.ImageRef, Digest: component.ImageDigest}
		if image == declared.Image {
			continue
		}
		// The bundle parser admitted this companion release and this entry
		// release override; no other pin may differ from the declaration.
		if pin, moved := architecturev2renderer.WorkloadCompanionDefaults(bundle.ModuleRef)[component.ID]; moved &&
			declared.Image == (engine.AppModuleV3Image{Ref: pin.Ref, Digest: pin.Digest}) {
			if ctx.CompanionImages == nil {
				ctx.CompanionImages = map[string]engine.AppModuleV3Image{}
			}
			ctx.CompanionImages[component.ID] = image
			continue
		}
		if component.ID != bundle.EntryComponent || bundle.Release == module.Release {
			return ctx, fmt.Errorf("workload bundle component %q image differs from its module declaration", component.ID)
		}
		ctx.EntryImage = &image
	}
	// The LAN discovery helper is on by default, so a bundle without it says
	// that the plan turned it off or did not admit it.
	if module.ModuleRef == homeAssistantWorkloadModuleRef && !ctx.EnabledSettings[engine.HomeAssistantLANDiscoverySettingRef] {
		ctx.EnabledSettings[engine.HomeAssistantLANDiscoverySettingRef] = false
	}
	if route := bundle.Route; route.ID != "" {
		if declared := module.Route; declared == nil || declared.ServiceRef != route.ServiceRef || declared.TargetPort != route.TargetPort ||
			declared.UpstreamProtocol != route.UpstreamProtocol || declared.IngressAuth != route.IngressAuth ||
			declared.RequiredPrivilege != bundle.RequiredPrivilege {
			return ctx, errors.New("workload bundle route endpoint differs from its module declaration")
		}
		ctx.Route = &engine.AppModuleRoute{
			CoreModuleRef: route.CoreModuleRef, ID: route.ID, Exposure: route.Exposure, Protocol: route.Protocol,
			HealthGateRef: route.HealthGateRef, BackendPoolRef: route.BackendPoolRef,
			Host: route.Host, Path: route.Path, Port: route.Port,
			TLSRequired: route.TLSRequired, TLSMode: route.TLSMode, TLSMinVersion: route.TLSMinVersion,
			TLSProfileRef: route.TLSProfileRef, TLSIssuerRef: route.TLSIssuerRef, TLSOwnerCapabilityRef: route.TLSOwnerCapabilityRef,
			AdditionalHosts: route.AdditionalHosts, LANGateSession: route.LANGateSession,
			LANForwardAuthMiddleware: route.LANForwardAuthMiddleware, Embed: route.Embed,
		}
	}
	return ctx, nil
}

// appModuleOwnerRights reads the owner's selections the plan materialized into
// one component: LAN listeners, peer networks, command options, a host device, the media library and the
// add-ons wired to it. A right the module does not declare is left out here
// and refused by appModuleRenderMatchesBundle.
func appModuleOwnerRights(
	module engine.AppModuleV3,
	declared engine.AppModuleV3Component,
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	ctx *engine.AppModuleRenderContext,
) {
	for _, listener := range declared.Traits.LANListeners {
		if listener.SettingRef != "" && slices.Contains(component.LANListeners, architecturev2renderer.ApplicationDeliveryLANListener{Port: listener.Port, Protocol: listener.Protocol}) {
			ctx.EnabledSettings[listener.SettingRef] = true
		}
	}
	for _, peer := range declared.Traits.PeerNetworks {
		if peer.SettingRef != "" && slices.Contains(component.PeerNetworks, architecturev2renderer.ApplicationDeliveryPeerNetwork{WorkloadRef: peer.WorkloadRef, NetworkRef: peer.NetworkRef}) {
			ctx.EnabledSettings[peer.SettingRef] = true
		}
	}
	for _, variant := range declared.SettingVariants {
		// The bundle records the settings the module realizes itself.
		if setting, _ := module.Setting(variant.SettingRef); !setting.PlanInput {
			continue
		}
		if value, selected := appModuleSettingValue(variant, component); selected {
			ctx.Settings[variant.SettingRef] = value
		}
	}
	for _, volume := range component.Volumes {
		if declared.OfflineModel != nil && volume.Target == declared.OfflineModel.Target {
			ctx.OfflineModels[component.ID] = volume.HostPath
		}
	}
	for _, option := range declared.CommandOptions {
		if option.UnlessSetting != "" && !slices.Contains(component.Command, option.Arguments[0]) {
			ctx.EnabledSettings[option.UnlessSetting] = true
		}
	}
	for _, device := range declared.Traits.DevicePassthrough {
		for _, bound := range component.Devices {
			if bound.Target == device.Target {
				ctx.DevicePaths[device.SettingRef] = bound.HostPath
			}
		}
	}
	for _, volume := range declared.Volumes {
		for _, bound := range component.Volumes {
			if volume.OwnerSource != "" && bound.ID == volume.ID && bound.HostPath != "" {
				ctx.OwnerSources[volume.OwnerSource] = bound.HostPath
			}
		}
	}
	for _, companion := range declared.Companions {
		wired := len(companion.Environment)+len(companion.SecretEnvironment)+len(companion.TrustedAuthorities) != 0
		for name, value := range companion.Environment {
			wired = wired && component.Environment[name] == value
		}
		for name, slot := range companion.SecretEnvironment {
			wired = wired && component.SecretEnvironment[name] == engine.AppModuleCompanionSecretSlot(companion.WorkloadRef, slot)
		}
		for _, authority := range companion.TrustedAuthorities {
			wired = wired && slices.ContainsFunc(slices.Collect(maps.Keys(declared.EnvironmentFromRoute)), func(name string) bool {
				return declared.EnvironmentFromRoute[name] == "https-trusted-authorities" &&
					slices.Contains(strings.Fields(component.Environment[name]), authority)
			})
		}
		if wired {
			ctx.Companions = append(ctx.Companions, engine.AppModuleCompanion{WorkloadRef: companion.WorkloadRef, AlternativeRef: companion.AlternativeRef})
		}
	}
}

// hostKernelCapabilityDevices are the device nodes of each governed kernel
// interface.
var hostKernelCapabilityDevices = map[string]string{
	architecturev2renderer.HostKernelCapabilityKVM:           "/dev/kvm:/dev/kvm",
	architecturev2renderer.HostKernelCapabilityTun:           "/dev/net/tun:/dev/net/tun",
	architecturev2renderer.HostKernelCapabilityAndroidBinder: "/dev/binder:/dev/binder",
}

// appModuleSettingValue reads the owner's value from a component the plan built
// with this variant.
func appModuleSettingValue(variant engine.AppModuleV3SettingVariant, component architecturev2renderer.ApplicationDeliveryComponentDescriptor) (string, bool) {
	tail := len(component.Command) - len(variant.Arguments)
	if tail < 0 || !slices.Equal(component.Command[tail:], variant.Arguments) {
		return "", false
	}
	for name, value := range variant.Environment {
		if component.Environment[name] != value {
			return "", false
		}
	}
	for name, slot := range variant.SecretEnvironment {
		if component.SecretEnvironment[name] != slot {
			return "", false
		}
	}
	if variant.ValueEnvironment != "" {
		value := component.Environment[variant.ValueEnvironment]
		return value, value != ""
	}
	return variant.Value, true
}

// appModuleNodeSecretSlots are the declared slots no component ever receives.
// They belong to the node itself, such as the registry sign-in of a private
// image; a slot of an unselected component or setting stays out.
func appModuleNodeSecretSlots(module engine.AppModuleV3) []string {
	received := map[string]bool{}
	for _, component := range module.Components {
		for _, slot := range component.SecretEnvironment {
			received[slot] = true
		}
		for _, file := range component.SecretFiles {
			received[file.Slot] = true
		}
		for _, variant := range component.SettingVariants {
			for _, slot := range variant.SecretEnvironment {
				received[slot] = true
			}
		}
	}
	var slots []string
	for slot := range module.Secrets {
		if !received[slot] {
			slots = append(slots, slot)
		}
	}
	return slots
}

// appModuleRenderMatchesBundle refuses a render that differs from the graph
// the plan states. Backup, removal, readback and observation act on the
// bundle, so the two must never name different containers, mounts, variables
// or secret slots.
func appModuleRenderMatchesBundle(
	module engine.AppModuleV3,
	render engine.AppModuleRender,
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
) error {
	differs := func(componentID, fact string) error {
		return fmt.Errorf("workload bundle component %q %s differs from its module declaration", componentID, fact)
	}
	if len(render.Document.Services) != len(bundle.Components) || len(render.ConfigFiles) != len(bundle.ConfigFiles) {
		return errors.New("workload bundle graph differs from its module declaration")
	}
	for _, file := range bundle.ConfigFiles {
		if body, ok := render.ConfigFiles[architecturev2renderer.StandaloneComposeConfigRelPath(file.Path)]; !ok || string(body) != file.Body {
			return errors.New("workload bundle configuration file differs from its module declaration")
		}
	}
	secrets, slots := map[string]string{}, map[string]struct{}{}
	pending := map[engine.PendingHostTrait]struct{}{}
	for _, component := range bundle.Components {
		service, rendered := render.Document.Services[component.ID]
		index := slices.IndexFunc(module.Components, func(declared engine.AppModuleV3Component) bool { return declared.ID == component.ID })
		if !rendered || index < 0 {
			return differs(component.ID, "selection")
		}
		declared, err := engine.AppModuleWithSettings(module.Components[index], bundle.Settings)
		if err != nil {
			return err
		}

		if component.RouteHostLoopback != declared.Traits.RouteHostLoopback || component.ACMETLSALPNPort != declared.Traits.ACMETLSALPNPort ||
			!slices.Equal(component.HostKernelCapabilities, declared.Traits.HostKernelCapabilities) || component.ImageID != "" {
			return differs(component.ID, "host rights")
		}

		environment := make(map[string]string, len(component.Environment))
		for name, value := range component.Environment {
			environment[name] = strings.ReplaceAll(value, "$", "$$")
		}
		for name, slot := range component.SecretEnvironment {
			if file, governed := architecturev2renderer.GovernedWorkloadSecretReferenceFile(bundle.ModuleRef, component.ID, name); governed {
				reference := engine.AppModuleV3SecretFile{Slot: slot, Target: file.Target, PathEnvironment: name, UID: file.UID, GID: file.GID, Encoding: "yaml", Key: file.Key}
				if file.BcryptBase64 {
					reference.Encoding = "bcrypt-base64"
				}
				if !slices.Contains(declared.SecretFiles, reference) || reference.PathValue() != file.Reference {
					return differs(component.ID, "secret reference")
				}
				environment[name] = file.Reference
				secrets[standaloneComposeSecretVariable(component.ID, "FILE_"+slot)], slots[slot] = slot, struct{}{}
				continue
			}
			variable := standaloneComposeSecretVariable(component.ID, name)
			environment[name] = "${" + variable + ":?required}"
			secrets[variable], slots[slot] = slot, struct{}{}
		}
		for _, file := range component.SecretFiles {
			environment[file.PathEnvironment] = file.Target
			secrets[standaloneComposeSecretVariable(component.ID, "FILE_"+file.Slot)], slots[file.Slot] = file.Slot, struct{}{}
			if !slices.Contains(declared.SecretFiles, engine.AppModuleV3SecretFile{Slot: file.Slot, Target: file.Target, PathEnvironment: file.PathEnvironment, UID: file.UID, GID: file.GID}) {
				return differs(component.ID, "secret file")
			}
		}
		routeHost := standaloneComposeService{Environment: environment, Labels: map[string]string{}}
		if err := standaloneComposeHostBindings(bundle, component, &routeHost); err != nil {
			return err
		}
		for _, name := range component.RestoreActivationEnvironment {
			environment[name] = "${" + architecturev2renderer.RestoreActivationComposeVariable + ":-false}"
		}
		if !maps.Equal(environment, service.Environment) || !maps.Equal(component.OwnerEnvironment, declared.OwnerEnvironment) {
			return differs(component.ID, "environment")
		}

		mounts := make([]string, 0, len(component.Volumes))
		for _, volume := range component.Volumes {
			selfPath := slices.ContainsFunc(declared.Volumes, func(owned engine.AppModuleV3Volume) bool { return owned.ID == volume.ID && owned.SelfPath })
			if volume.SelfPath != selfPath || volume.HostPath != "" &&
				(!architecturev2renderer.GovernedMediaLibraryMount(bundle.ModuleRef, component.ID, volume.ID, volume.Target) &&
					!architecturev2renderer.GovernedOfflineModelMount(bundle.ModuleRef, component.ID, volume.ID, volume.Target, volume.HostPath, bundle.OfflineBundle) ||
					!volume.ReadOnly || volume.Backup) {
				return differs(component.ID, "host source")
			}
			if volume.HostPath != "" {
				mounts = append(mounts, fmt.Sprint(map[string]any{
					"type": "bind", "source": volume.HostPath, "target": volume.Target,
					"read_only": true, "bind": map[string]any{"create_host_path": false},
				}))
				continue
			}
			ref := volume.ComposeName(component.ID)
			mount := ref + ":" + volume.Target
			if volume.ReadOnly {
				mount += ":ro"
			}
			mounts = append(mounts, mount)
		}
		for _, file := range bundle.ConfigFiles {
			if standaloneComposeVolumeOwnsPath(component.Volumes, file.Path) {
				mounts = append(mounts, "./"+architecturev2renderer.StandaloneComposeConfigRelPath(file.Path)+":"+file.Path+":ro")
			}
		}
		slices.Sort(mounts)
		if !slices.EqualFunc(mounts, service.Volumes, func(mount string, actual any) bool { return fmt.Sprint(actual) == mount }) {
			return differs(component.ID, "volumes")
		}

		var ports, devices []string
		if component.ID == bundle.EntryComponent && component.HealthKind == "http" {
			ports = append(ports, fmt.Sprintf("127.0.0.1::%d", component.HealthPort))
		} else if component.ID == bundle.EntryComponent && bundle.ServicePort > 0 {
			ports = append(ports, fmt.Sprintf("127.0.0.1::%d", bundle.ServicePort))
		}
		ports = append(ports, routeHost.Ports...)
		for _, listener := range component.LANListeners {
			ports = append(ports, fmt.Sprintf("%d:%d/%s", listener.Port, listener.Port, listener.Protocol))
		}
		for _, device := range component.Devices {
			devices = append(devices, device.HostPath+":"+device.Target)
		}
		for _, capability := range component.HostKernelCapabilities {
			devices = append(devices, hostKernelCapabilityDevices[capability])
		}
		if component.Accelerator == nil && !slices.Equal(devices, service.Devices) {
			return differs(component.ID, "devices")
		}

		dependencies := slices.Sorted(maps.Keys(service.DependsOn))
		networks := slices.Clone(component.NetworkRefs)
		for _, peer := range component.PeerNetworks {
			networks = append(networks, "peer-"+peer.WorkloadRef+"-"+peer.NetworkRef)
		}
		switch {
		case !slices.Equal(service.Command, standaloneComposeLiteralArguments(component.Command)),
			!slices.Equal(service.Entrypoint, standaloneComposeLiteralArguments(component.Entrypoint)):
			return differs(component.ID, "command")
		case !slices.Equal(dependencies, slices.Sorted(slices.Values(component.DependsOn))):
			return differs(component.ID, "dependencies")
		case component.Accelerator == nil && !reflect.DeepEqual(service.Deploy, componentDeploy(component.Resources)):
			return differs(component.ID, "resources")
		case !slices.Equal(service.Ports, ports):
			return differs(component.ID, "ports")
		case service.Runtime != component.SandboxRuntime:
			return differs(component.ID, "sandbox runtime")
		case component.HostNetwork != (service.NetworkMode == "host"),
			!component.HostNetwork && slices.ContainsFunc(networks, func(name string) bool { return !slices.Contains(service.Networks, name) }),
			slices.ContainsFunc(service.Networks, func(name string) bool { return strings.HasPrefix(name, "peer-") && !slices.Contains(networks, name) }):
			return differs(component.ID, "networks")
		case component.Role != declared.Role, component.Lifecycle != declared.Lifecycle, component.HealthFailure != declared.HealthFailure,
			component.StopSignal != "" && component.StopSignal != service.StopSignal, component.Init != (service.Init != nil),
			component.Egress != slices.Contains(service.Networks, "stackkit-workload-egress"):
			return differs(component.ID, "lifecycle")
		case service.StopSignal != "" && !backupexec.SupportedStopSignal(service.StopSignal):
			// The quiesce owner must be able to stop the container with it.
			return fmt.Errorf("component %s declares stop signal %q, which the backup quiesce owner does not admit", component.ID, service.StopSignal)
		case component.HealthKind != declared.Health.Kind, component.HealthPath != declared.Health.Path, component.HealthPort != declared.Health.Port,
			component.HealthKind == "command" && (service.Healthcheck == nil ||
				!slices.Equal(service.Healthcheck.Test, append([]string{"CMD"}, standaloneComposeLiteralArguments(component.HealthCommand)...))):
			return differs(component.ID, "health")
		case !appModuleIdentityMatches(declared.Traits, component):
			return differs(component.ID, "identity rights")
		}
		for trait, bound := range map[string]bool{
			engine.TraitDockerLifecycleOwner: component.DockerLifecycleOwner,
			engine.TraitBundledPlugin:        component.HomeAssistantOIDC != nil || component.JellyfinSSOPlugin != nil,
			"homeIdentityAccess":             component.HomeIdentityAccess != nil,
			"pocketIDClient":                 component.PocketIDClient != nil,
			"homeAssistantNotify":            component.HomeAssistantNotify != nil,
		} {
			if bound {
				pending[engine.PendingHostTrait{ComponentID: component.ID, Trait: trait}] = struct{}{}
			}
		}
	}
	if !maps.Equal(secrets, render.SecretVariables) {
		return errors.New("workload bundle secret slots differ from its module declaration")
	}
	for _, slot := range appModuleNodeSecretSlots(module) {
		slots[slot] = struct{}{}
	}
	if len(slots) != len(bundle.SecretRefs) {
		return errors.New("workload bundle secret slots differ from its module declaration")
	}
	for slot := range bundle.SecretRefs {
		if _, declared := slots[slot]; !declared {
			return errors.New("workload bundle secret slots differ from its module declaration")
		}
	}
	if len(pending) != len(render.PendingHostTraits) {
		return errors.New("a module host trait has no bound right in the workload bundle")
	}
	for _, trait := range render.PendingHostTraits {
		if _, bound := pending[trait]; !bound {
			return fmt.Errorf("module host trait %q of component %q has no bound right in the workload bundle", trait.Trait, trait.ComponentID)
		}
	}
	return nil
}

// appModuleIdentityMatches compares the declared identity and notify rights
// with the ones the plan carries. The host binding reads the plan's copy.
func appModuleIdentityMatches(traits engine.AppModuleV3Traits, component architecturev2renderer.ApplicationDeliveryComponentDescriptor) bool {
	if access := component.HomeIdentityAccess; access != nil {
		declared := traits.HomeIdentityAccess
		if declared == nil || declared.CABundleTarget != access.CABundleTarget || !slices.Equal(declared.CABundleEnvironment, access.CABundleEnvironment) {
			return false
		}
	}
	if client := component.PocketIDClient; client != nil {
		declared := traits.PocketIDClient
		if declared == nil || declared.PublicClient != client.Public || declared.WithoutPKCE != client.WithoutPKCE || declared.BesideOwnLogin != client.BesideOwnLogin || !maps.Equal(declared.Environment, client.Environment) ||
			(declared.Configuration == nil) != (client.Configuration == nil) {
			return false
		}
		if declared.Configuration != nil && (declared.Configuration.Target != client.Configuration.Target || declared.Configuration.Body != client.Configuration.Body) {
			return false
		}
		callbacks := declared.CallbackURLs
		if declared.CallbackPath != "" {
			callbacks = []string{"{{origin}}" + declared.CallbackPath}
		}
		if !slices.Equal(callbacks, client.CallbackURLs) {
			return false
		}
	}
	if extension := component.HomeAssistantOIDC; extension != nil {
		declared := traits.BundledPlugin
		if declared == nil || declared.Kind != "hass-oidc" || declared.Version != extension.Version || declared.SHA256 != extension.SHA256 ||
			!maps.Equal(declared.Artifacts, map[string]string{
				"patch": extension.Patch, "patchSHA256": extension.PatchSHA256,
				"aiofilesSHA256": extension.AiofilesSHA256, "joserfcSHA256": extension.JoseRFCSHA256,
			}) {
			return false
		}
	}
	if plugin := component.JellyfinSSOPlugin; plugin != nil {
		declared := traits.BundledPlugin
		if declared == nil || declared.Kind != "jellyfin-sso" || declared.Version != plugin.Version || declared.SHA256 != plugin.SHA256 {
			return false
		}
	}
	if notify := component.HomeAssistantNotify; notify != nil {
		declared := traits.HomeAssistantNotify
		if declared == nil || declared.SettingRef != notify.SettingRef || declared.Target != notify.Target {
			return false
		}
	}
	return true
}
