package engine

import (
	"path"
	"reflect"
	"slices"
	"strings"
)

// validateAppModuleVolumes checks the decoded projection before Compose can
// alias two different owners or a snapshot can silently omit their data.
func validateAppModuleVolumes(module AppModuleV3, fieldPath string) error {
	owners := make(map[AppModuleV3VolumeSource]AppModuleV3Volume)
	names := make(map[string]AppModuleV3VolumeSource)
	var expected []AppModuleV3VolumeSource
	for _, component := range module.Components {
		field := fieldPath + ".components." + component.ID + ".volumes"
		ids, targets := map[string]bool{}, map[string]bool{}
		for _, volume := range component.Volumes {
			if !path.IsAbs(volume.Target) || path.Clean(volume.Target) != volume.Target || strings.ContainsAny(volume.Target, ":$\x00\r\n") {
				return fail(ErrInvalidModule, field, "volume %q requires a literal, canonical mount target", volume.ID)
			}
			if ids[volume.ID] || targets[volume.Target] {
				return fail(ErrInvalidModule, field, "duplicate volume ID or mount target %q at %q", volume.ID, volume.Target)
			}
			ids[volume.ID], targets[volume.Target] = true, true
			source := volume.source(component.ID)
			name := source.composeName()
			if other, ok := names[name]; ok && other != source {
				return fail(ErrInvalidModule, field, "different volume owners resolve to Compose volume %q", name)
			}
			names[name] = source
			if volume.SharedFrom != nil {
				continue
			}
			owners[source] = volume
			if volume.Backup {
				if volume.Class != "persistent" {
					return fail(ErrInvalidModule, field, "only persistent volumes may be backed up")
				}
				expected = append(expected, source)
			}
		}
	}
	for _, component := range module.Components {
		for _, volume := range component.Volumes {
			if volume.SharedFrom == nil {
				continue
			}
			owner, ok := owners[*volume.SharedFrom]
			// The two admitted Home Assistant helpers get their socket
			// mounts on the entry component only when enabled at render time.
			if !ok && module.ModuleRef == "stackkits-home-assistant-runtime" &&
				volume.SharedFrom.ComponentRef == module.EntryComponent &&
				(volume.SharedFrom.VolumeRef == HomeAssistantLANDiscoverySocketVolumeID ||
					volume.SharedFrom.VolumeRef == HomeAssistantHomeKitSocketVolumeID) {
				continue
			}
			if !ok || owner.Class != volume.Class || owner.Backup != volume.Backup {
				return fail(ErrInvalidModule, fieldPath+".components."+component.ID+".volumes", "shared mount %q must match its owner's storage class and backup policy", volume.ID)
			}
		}
	}
	var actual []AppModuleV3VolumeSource
	if module.Backup != nil {
		actual = module.Backup.Volumes
	}
	if !slices.Equal(actual, expected) {
		return fail(ErrInvalidModule, fieldPath+".backup.volumes", "must list each backed volume once in component declaration order")
	}
	if len(expected) > 0 && (module.Backup.HookRef == "" || module.Backup.ProbeRef == "") {
		return fail(ErrInvalidModule, fieldPath+".backup", "backed volumes require a registered snapshot hook and probe")
	}
	return nil
}

func validateAppModuleV3Component(module AppModuleV3, component AppModuleV3Component, path string) error {
	if err := validateNativeSecretReader(component, path); err != nil {
		return err
	}
	for _, slot := range component.SecretEnvironment {
		if _, ok := module.Secrets[slot]; !ok {
			return fail(ErrInvalidModule, path+".secretEnvironment", "references undeclared secret slot %q", slot)
		}
	}
	for _, file := range component.SecretFiles {
		if _, ok := module.Secrets[file.Slot]; !ok {
			return fail(ErrInvalidModule, path+".secretFiles", "references undeclared secret slot %q", file.Slot)
		}
		if volumeOwnsPath(component.Volumes, file.Target) {
			return fail(ErrInvalidModule, path+".secretFiles", "a secret file must stay outside the workload volumes")
		}
	}
	for name := range component.Labels {
		if strings.HasPrefix(name, "io.stackkit.") || strings.HasPrefix(name, "traefik.") {
			return fail(ErrInvalidModule, path+".labels", "label %q is owned by the renderer", name)
		}
	}
	for _, source := range component.EnvironmentFromRoute {
		_, subdomain, sibling := strings.Cut(source, "/")
		shared := slices.Contains([]string{"https-base-url", "https-base-url-list", "route-host"}, source)
		if module.Route == nil || (!sibling && !shared && component.ID != module.EntryComponent) ||
			(sibling && !slices.Contains(module.Route.CompanionSubdomains, subdomain)) {
			return fail(ErrInvalidModule, path+".environmentFromRoute", "%q is bound by the routed entry component only, or needs a declared companion subdomain", source)
		}
	}
	for name, field := range component.OwnerEnvironment {
		if _, conflict := component.Environment[name]; conflict || field != "email" {
			return fail(ErrInvalidModule, path+".ownerEnvironment", "%s conflicts with a declared variable or names no owner field", name)
		}
	}
	for _, companion := range component.Companions {
		if component.ID != module.EntryComponent {
			return fail(ErrInvalidModule, path+".companions", "only the entry component is wired to a companion")
		}
		for name := range companion.SecretEnvironment {
			if _, conflict := companion.Environment[name]; conflict {
				return fail(ErrInvalidModule, path+".companions", "companion %s binds %s twice", companion.WorkloadRef, name)
			}
		}
	}
	if err := validateAppModuleV3SettingVariants(module, component, path+".settingVariants"); err != nil {
		return err
	}
	if model := component.OfflineModel; model != nil && (component.Lifecycle != "one-shot" || len(model.Command) == 0 ||
		volumeOwnsPath(component.Volumes, model.Target) || !TraitAdmitted(TraitOfflineModel, module.ModuleRef, component.ID)) {
		return fail(ErrInvalidModule, path+".offlineModel", "an offline model import is not admitted for %s/%s", module.ModuleRef, component.ID)
	}
	if component.EnabledBySetting == HomeAssistantHomeKitSettingRef &&
		(module.ModuleRef != "stackkits-home-assistant-runtime" || component.ID != HomeAssistantHomeKitComponentID) {
		return fail(ErrInvalidModule, path+".enabledBySetting", "setting %q is reserved for stackkits-home-assistant-runtime/%s", HomeAssistantHomeKitSettingRef, HomeAssistantHomeKitComponentID)
	}
	if security := component.Security; security != nil {
		// The workload Compose model has no tmpfs, shm_size or ulimits keys
		// yet: the Stage 2 native digest marshals the whole service model, so
		// a new model key would replace every native container. Generic
		// security.readOnly also stays closed; only the strict HomeKit Bridge
		// companion is admitted.
		if len(security.Tmpfs) != 0 || security.ShmSize != "" || len(security.Ulimits) != 0 {
			return fail(ErrInvalidModule, path+".security", "tmpfs, shmSize and ulimits have no workload Compose model key yet")
		}
		if security.ReadOnly != nil && !admittedAppModuleV3ReadOnly(module.ModuleRef, component.ID, *security.ReadOnly) {
			return fail(ErrInvalidModule, path+".security.readOnly", "security.readOnly is admitted only for the governed Home Assistant companions")
		}
	}
	traits := component.Traits
	checks := []struct {
		trait    string
		declared bool
	}{
		{TraitHostNetwork, traits.HostNetwork},
		{TraitLANListeners, len(traits.LANListeners) != 0},
		{TraitPublishedPorts, len(traits.PublishedPorts) != 0},
		{TraitDevicePassthrough, len(traits.DevicePassthrough) != 0},
		{TraitAccelerator, traits.Accelerator != nil || len(traits.AcceleratorProfiles) != 0},
		{TraitSandboxRuntime, traits.SandboxRuntime != nil},
		{TraitHostKernelCapabilities, len(traits.HostKernelCapabilities) != 0},
		{TraitBundledPlugin, traits.BundledPlugin != nil},
		{TraitACMETLSALPN, traits.ACMETLSALPNPort != 0},
		{TraitRouteHostLoopback, traits.RouteHostLoopback},
		{TraitDockerLifecycleOwner, traits.DockerLifecycleOwner},
		{TraitOwnHostSSH, traits.OwnHostSSH},
	}
	for _, check := range checks {
		if check.declared && !TraitAdmitted(check.trait, module.ModuleRef, component.ID) {
			return fail(ErrInvalidModule, path+".traits."+check.trait, "trait is not admitted for %s/%s", module.ModuleRef, component.ID)
		}
	}
	if requiredRuntime := RequiredSandboxRuntime(module.ModuleRef, component.ID); requiredRuntime != "" {
		if traits.SandboxRuntime == nil || traits.SandboxRuntime.Runtime != requiredRuntime {
			return fail(ErrInvalidModule, path+".traits.sandboxRuntime", "%s/%s must declare sandboxRuntime %q", module.ModuleRef, component.ID, requiredRuntime)
		}
	}
	if requiredCaps := RequiredHostKernelCapabilities(module.ModuleRef, component.ID); len(requiredCaps) > 0 {
		if !slices.Equal(traits.HostKernelCapabilities, requiredCaps) {
			return fail(ErrInvalidModule, path+".traits.hostKernelCapabilities", "%s/%s must declare exact hostKernelCapabilities %v", module.ModuleRef, component.ID, requiredCaps)
		}
	}
	if traits.BundledPlugin != nil {
		want := map[string]string{"stackkits-home-assistant-runtime": "hass-oidc", "stackkits-jellyfin-runtime": "jellyfin-sso"}[module.ModuleRef]
		if traits.BundledPlugin.Kind != want {
			return fail(ErrInvalidModule, path+".traits.bundledPlugin", "plugin %q is not the module's governed plugin", traits.BundledPlugin.Kind)
		}
	}
	if traits.HostNetwork && (len(component.Networks) != 0 || component.Egress || len(traits.PeerNetworks) != 0 ||
		len(traits.PublishedPorts) != 0 || len(traits.LANListeners) != 0 || component.ID == module.EntryComponent) {
		return fail(ErrInvalidModule, path+".traits.hostNetwork", "a host-network component joins no network and publishes nothing")
	}
	for _, volume := range component.Volumes {
		if volume.OwnerSource != "" && (volume.OwnerSource != AppModuleV3OwnerSourceMediaLibrary || !TraitAdmitted(TraitOwnerMediaLibrary, module.ModuleRef, component.ID) ||
			!volume.ReadOnly || volume.Backup || volume.SharedFrom != nil) {
			return fail(ErrInvalidModule, path+".volumes", "owner source %q of volume %q is not an admitted read-only library", volume.OwnerSource, volume.ID)
		}
		if volume.SelfPath && (!traits.DockerLifecycleOwner || volume.SharedFrom != nil || volume.OwnerSource != "" || volume.ReadOnly) {
			return fail(ErrInvalidModule, path+".volumes", "only the Docker lifecycle owner declares the writable self-path volume %q", volume.ID)
		}
		if volume.SharedFrom == nil {
			continue
		}
		if !governedAppModuleV3SharedVolume(module.ModuleRef, component.ID, volume) {
			return fail(ErrInvalidModule, path+".volumes", "shared volume %q is not admitted for %s/%s", volume.ID, module.ModuleRef, component.ID)
		}
	}
	if traits.HostNetwork && module.ModuleRef == "stackkits-home-assistant-runtime" && component.ID == HomeAssistantMatterComponentID {
		wantVolumes := []AppModuleV3Volume{
			{ID: "data", Target: "/data", Class: "persistent", Backup: true},
			{ID: HomeAssistantMatterSocketVolumeID, Target: HomeAssistantMatterSocketDir, Class: "cache", Backup: false},
		}
		_, hasPort := component.Environment["PORT"]
		if component.EnabledBySetting != HomeAssistantMatterServerSettingRef ||
			!slices.Equal(component.DependsOn, []string{HomeAssistantMatterSocketInitID}) ||
			component.Environment["LISTEN_ADDRESS"] != HomeAssistantMatterSocketPath ||
			hasPort ||
			component.Environment["DISABLE_DASHBOARD"] != "true" ||
			component.Environment["STORAGE_PATH"] != "/data" ||
			!reflect.DeepEqual(component.Volumes, wantVolumes) ||
			len(component.SecretEnvironment) != 0 || len(component.SecretFiles) != 0 ||
			len(traits.DevicePassthrough) != 0 || traits.Accelerator != nil {
			return fail(ErrInvalidModule, path+".traits.hostNetwork", "Matter Server must be opt-in, depend on matter-socket-init, disable its dashboard, bind only %s with no TCP PORT, declare /data and /run/matter-server volumes, and carry no secrets or host devices", HomeAssistantMatterSocketPath)
		}
	}
	if module.ModuleRef == "stackkits-home-assistant-runtime" && component.ID == HomeAssistantMatterSocketInitID {
		wantVolumes := []AppModuleV3Volume{{
			ID: HomeAssistantMatterSocketVolumeID, Target: HomeAssistantMatterSocketDir, Class: "cache", Backup: false,
			SharedFrom: &AppModuleV3VolumeSource{ComponentRef: HomeAssistantMatterComponentID, VolumeRef: HomeAssistantMatterSocketVolumeID},
		}}
		if component.EnabledBySetting != HomeAssistantMatterServerSettingRef ||
			component.Role != "database-init" || component.Lifecycle != "one-shot" ||
			traits.HostNetwork || !slices.Equal(component.Networks, []string{"home-assistant-internal"}) ||
			len(component.DependsOn) != 0 || component.Egress ||
			!slices.Equal(component.Command, HomeAssistantMatterSocketInitCommand) ||
			!reflect.DeepEqual(component.Volumes, wantVolumes) ||
			len(component.Environment) != 0 || len(component.SecretEnvironment) != 0 || len(component.SecretFiles) != 0 ||
			len(traits.DevicePassthrough) != 0 || traits.Accelerator != nil {
			return fail(ErrInvalidModule, path, "Matter socket initializer differs from the closed private socket ownership contract")
		}
	}
	if module.ModuleRef == EntePhotosModuleRef && component.ID == EntePhotosMuseumComponentID {
		if component.Environment[EntePhotosDisableRegistrationEnvVar] != "false" {
			return fail(ErrInvalidModule, path+".environment."+EntePhotosDisableRegistrationEnvVar, "Ente Museum must declare %s=false by default", EntePhotosDisableRegistrationEnvVar)
		}
	}
	if !traits.HostNetwork && len(component.Networks) == 0 {
		return fail(ErrInvalidModule, path+".networks", "a component joins at least one project network")
	}
	return nil
}

func validateNativeSecretReader(c AppModuleV3Component, path string) error {
	if c.NativeSecretReader == "" {
		return nil
	}
	field := path + ".nativeSecretReader"
	if c.NativeSecretReader != NativeSecretFileSuffix && c.NativeSecretReader != NativeSecretEnvFile {
		return fail(ErrInvalidModule, field, "unknown file-based secret reader")
	}
	if len(c.SecretEnvironment) == 0 {
		return fail(ErrInvalidModule, field, "a file reader requires a secret environment binding")
	}
	// A setting or companion can introduce either the file input or the
	// conflicting variable. Validate both directions before selection.
	check := func(inputs map[string]string, source *AppModuleV3SettingVariant) error {
		for name := range inputs {
			variable := c.NativeSecretReader.FileVariable(name)
			if nativeFileVariableBound(c, variable, source) {
				return fail(ErrInvalidModule, field, "file variable %s is already bound", variable)
			}
		}
		return nil
	}
	if err := check(c.SecretEnvironment, nil); err != nil {
		return err
	}
	for _, peer := range c.Companions {
		if err := check(peer.SecretEnvironment, nil); err != nil {
			return err
		}
	}
	for i := range c.SettingVariants {
		v := &c.SettingVariants[i]
		if err := check(v.SecretEnvironment, v); err != nil {
			return err
		}
	}
	return nil
}

func nativeFileVariableBound(c AppModuleV3Component, name string, source *AppModuleV3SettingVariant) bool {
	_, literal := c.Environment[name]
	_, slot := c.SecretEnvironment[name]
	_, owner := c.OwnerEnvironment[name]
	_, route := c.EnvironmentFromRoute[name]
	if literal || slot || owner || route || slices.Contains(c.SettingEnvironment, name) ||
		slices.Contains(c.RestoreActivationEnvironment, name) {
		return true
	}
	for _, peer := range c.Companions {
		_, literal := peer.Environment[name]
		_, slot := peer.SecretEnvironment[name]
		if literal || slot {
			return true
		}
	}
	for i := range c.SettingVariants {
		v := &c.SettingVariants[i]
		if source != nil && v != source && v.SettingRef == source.SettingRef {
			continue // Two alternatives of one setting cannot be selected together.
		}
		_, literal := v.Environment[name]
		_, slot := v.SecretEnvironment[name]
		if literal || slot || v.ValueEnvironment == name {
			return true
		}
	}
	return false
}

func validateAppModuleV3SettingVariants(module AppModuleV3, component AppModuleV3Component, path string) error {
	values, defaults, written := map[string][]string{}, map[string]bool{}, map[string]bool{}
	for _, variant := range component.SettingVariants {
		if _, declared := module.Setting(variant.SettingRef); !declared {
			return fail(ErrInvalidModule, path, "names undeclared setting %q", variant.SettingRef)
		}
		// An empty value answers every value: it never stands beside a variant
		// for one value, and two of them write different variables.
		earlier := values[variant.SettingRef]
		if variant.Value != "" && slices.Contains(earlier, variant.Value) || slices.Contains(earlier, "") != (variant.Value == "") && len(earlier) != 0 ||
			variant.Default && (variant.Value == "" || defaults[variant.SettingRef]) {
			return fail(ErrInvalidModule, path, "setting %q has two answers for one value or an ambiguous default", variant.SettingRef)
		}
		for _, name := range variant.environmentNames() {
			if variant.Value == "" && written[variant.SettingRef+" "+name] {
				return fail(ErrInvalidModule, path, "setting %q writes %s twice", variant.SettingRef, name)
			}
			written[variant.SettingRef+" "+name] = true
		}
		values[variant.SettingRef] = append(earlier, variant.Value)
		defaults[variant.SettingRef] = defaults[variant.SettingRef] || variant.Default
		if variant.ValueEnvironment != "" && variant.Value != "" {
			return fail(ErrInvalidModule, path, "setting %q binds the owner's value only in the variant for any value", variant.SettingRef)
		}
		for name, slot := range variant.SecretEnvironment {
			if _, declared := module.Secrets[slot]; !declared || component.SecretEnvironment[name] != "" {
				return fail(ErrInvalidModule, path, "setting %q binds %s twice or to an undeclared secret slot", variant.SettingRef, name)
			}
		}
	}
	return nil
}
