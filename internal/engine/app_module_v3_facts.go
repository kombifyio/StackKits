package engine

import (
	"fmt"
	"io/fs"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// AppModuleCatalogFacts is the complete, deterministic catalog and planner
// projection derived directly from one validated #AppModuleV3 declaration.
// Every fact — settings, capabilities, minimum functional setup level,
// effects, aggregated resources, volume persistence contract, route contract
// and lifecycle operations — has #AppModuleV3 as its single source of truth.
type AppModuleCatalogFacts struct {
	ModuleRef          string                       `json:"moduleRef"`
	WorkloadRef        string                       `json:"workloadRef"`
	AlternativeRef     string                       `json:"alternativeRef"`
	DisplayName        string                       `json:"displayName"`
	Description        string                       `json:"description,omitempty"`
	Release            string                       `json:"release"`
	EntryComponent     string                       `json:"entryComponent"`
	SupportedSiteKinds []string                     `json:"supportedSiteKinds"`
	MinFunctionalLevel string                       `json:"minFunctionalLevel"`
	Settings           []AppModuleV3Setting         `json:"settings"`
	Capabilities       AppModuleV3Capabilities      `json:"capabilities"`
	Effects            AppModuleV3Effects           `json:"effects"`
	Resources          AppModuleResourceSummary     `json:"resources"`
	Lifecycle          AppModuleLifecycleOperations `json:"lifecycle"`
	Route              *AppModuleV3Route            `json:"route,omitempty"`
	SecretSlots        []string                     `json:"secretSlots"`
	Volumes            []AppModuleVolumeFact        `json:"volumes"`
	ComponentIDs       []string                     `json:"componentIds"`
}

// AppModuleResourceSummary aggregates declared per-component resource bounds.
type AppModuleResourceSummary struct {
	TotalMemoryLimitBytes       int64                           `json:"totalMemoryLimitBytes"`
	TotalMemoryReservationBytes int64                           `json:"totalMemoryReservationBytes"`
	TotalCPUs                   float64                         `json:"totalCpus"`
	ByComponent                 map[string]AppModuleV3Resources `json:"byComponent"`
}

// AppModuleLifecycleOperations summarizes the closed lifecycle hooks and
// setup/personalization operations declared by an #AppModuleV3 module.
type AppModuleLifecycleOperations struct {
	MinFunctionalLevel         string   `json:"minFunctionalLevel"`
	RequiredSafetyInit         []string `json:"requiredSafetyInit"`
	OptionalAppsetupRef        string   `json:"optionalAppsetupRef,omitempty"`
	OptionalPersonalizationRef string   `json:"optionalPersonalizationRef,omitempty"`
	SetupMode                  string   `json:"setupMode,omitempty"`
	SetupActionRefs            []string `json:"setupActionRefs,omitempty"`
	BackupHookRef              string   `json:"backupHookRef,omitempty"`
	BackupProbeRef             string   `json:"backupProbeRef,omitempty"`
	BackupVolumeRefs           []string `json:"backupVolumeRefs,omitempty"`
	ConfigRendererRefs         []string `json:"configRendererRefs,omitempty"`
}

// AppModuleVolumeFact records one persistent/cache/ephemeral container volume
// with its canonical Compose volume name so migrations preserve installed data.
type AppModuleVolumeFact struct {
	ComponentID       string `json:"componentId"`
	VolumeID          string `json:"volumeId"`
	ComposeVolumeName string `json:"composeVolumeName"`
	Target            string `json:"target"`
	Class             string `json:"class"`
	Backup            bool   `json:"backup"`
	ReadOnly          bool   `json:"readOnly"`
	OwnerSource       string `json:"ownerSource,omitempty"`
	SharedFrom        string `json:"sharedFrom,omitempty"`
}

// EmbeddedAppModuleRefs returns every embedded #AppModuleV3 module reference
// in sorted deterministic order.
func EmbeddedAppModuleRefs() []string {
	entries, err := fs.ReadDir(embeddedAppModuleFiles, "appmodules")
	if err != nil {
		return nil
	}
	refs := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if ref, ok := strings.CutSuffix(entry.Name(), ".json"); ok && ref != "" {
			refs = append(refs, ref)
		}
	}
	sort.Strings(refs)
	return refs
}

// AllEmbeddedAppModules decodes and returns every embedded #AppModuleV3
// declaration in deterministic moduleRef order.
func AllEmbeddedAppModules() ([]AppModuleV3, error) {
	refs := EmbeddedAppModuleRefs()
	modules := make([]AppModuleV3, 0, len(refs))
	for _, ref := range refs {
		module, ok, err := EmbeddedAppModuleV3(ref)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fail(ErrInvalidModule, "appModuleV3."+ref, "embedded module disappeared")
		}
		modules = append(modules, module)
	}
	return modules, nil
}

// ComputeAppModuleV3Effects deterministically computes the effects footprint of
// module from its components, route, backup, and catalog metadata.
func ComputeAppModuleV3Effects(module AppModuleV3) AppModuleV3Effects {
	effects := AppModuleV3Effects{
		PeerNetworks:     []string{},
		PersistentBackup: module.Backup != nil && len(module.Backup.Volumes) > 0,
		MaxExposure:      "none",
		DataClasses:      []string{},
	}
	peerSet := map[string]struct{}{}
	hasPersistent := false
	for _, component := range module.Components {
		if component.Egress {
			effects.Egress = true
		}
		if component.Traits.HostNetwork {
			effects.HostNetwork = true
		}
		if len(component.Traits.LANListeners) > 0 {
			effects.LANListeners = true
		}
		if len(component.Traits.PublishedPorts) > 0 {
			effects.PublishedPorts = true
		}
		if len(component.Traits.DevicePassthrough) > 0 {
			effects.DevicePassthrough = true
		}
		if component.Traits.Accelerator != nil || len(component.Traits.AcceleratorProfiles) > 0 {
			effects.Accelerator = true
		}
		if component.Traits.SandboxRuntime != nil {
			effects.SandboxRuntime = true
		}
		if len(component.Traits.HostKernelCapabilities) > 0 {
			effects.HostKernelCapabilities = true
		}
		for _, peer := range component.Traits.PeerNetworks {
			peerSet[peer.WorkloadRef+"/"+peer.NetworkRef] = struct{}{}
		}
		for _, volume := range component.Volumes {
			if volume.Class == "persistent" {
				hasPersistent = true
			}
		}
	}
	if len(peerSet) > 0 {
		effects.PeerNetworks = make([]string, 0, len(peerSet))
		for peer := range peerSet {
			effects.PeerNetworks = append(effects.PeerNetworks, peer)
		}
		sort.Strings(effects.PeerNetworks)
	}
	if module.Route != nil {
		switch {
		case slices.Contains(module.Route.AllowedExposures, "public"):
			effects.MaxExposure = "public"
		case slices.Contains(module.Route.AllowedExposures, "remote-private"):
			effects.MaxExposure = "remote-private"
		case slices.Contains(module.Route.AllowedExposures, "local"):
			effects.MaxExposure = "local"
		}
	}
	switch {
	case module.Catalog != nil && len(module.Catalog.DataClasses) > 0:
		effects.DataClasses = slices.Clone(module.Catalog.DataClasses)
	case module.Catalog != nil && module.Catalog.DataBinding == "none":
		effects.DataClasses = []string{}
	case module.Route != nil && module.Route.RequiredPrivilege == "vault":
		effects.DataClasses = []string{"secret"}
	case hasPersistent:
		effects.DataClasses = []string{"personal"}
	}
	return effects
}

// DeriveAppModuleCatalogFacts derives catalog facts directly from a validated
// #AppModuleV3 declaration without consulting legacy catalog mirrors.
func DeriveAppModuleCatalogFacts(module AppModuleV3) AppModuleCatalogFacts {
	displayName := module.AlternativeRef
	description := ""
	siteKinds := []string{"home", "cloud"}
	if module.Catalog != nil {
		if module.Catalog.DisplayName != "" {
			displayName = module.Catalog.DisplayName
		}
		description = module.Catalog.Description
		if len(module.Catalog.SupportedSiteKinds) > 0 {
			siteKinds = slices.Clone(module.Catalog.SupportedSiteKinds)
		}
	}
	minLevel := module.Lifecycle.MinFunctionalLevel
	if minLevel == "" {
		minLevel = "clean"
	}
	effects := ComputeAppModuleV3Effects(module)

	capabilities := AppModuleV3Capabilities{
		Required:          slices.Clone(module.Capabilities.Required),
		Provided:          slices.Clone(module.Capabilities.Provided),
		Conflicts:         slices.Clone(module.Capabilities.Conflicts),
		RequiresWorkloads: slices.Clone(module.Capabilities.RequiresWorkloads),
	}
	if len(capabilities.Required) == 0 {
		capabilities.Required = []string{"runtime-paas", "service-catalog"}
		if len(effects.DataClasses) > 0 || effects.PersistentBackup {
			capabilities.Required = append(capabilities.Required, "storage-data-policy", "backup-core")
		}
	}
	if capabilities.Provided == nil {
		capabilities.Provided = []string{}
	}
	if capabilities.Conflicts == nil {
		capabilities.Conflicts = []string{}
	}
	if capabilities.RequiresWorkloads == nil {
		capabilities.RequiresWorkloads = []AppModuleV3WorkloadRequirement{}
	}

	resources := AppModuleResourceSummary{
		ByComponent: make(map[string]AppModuleV3Resources, len(module.Components)),
	}
	componentIDs := make([]string, 0, len(module.Components))
	var volumes []AppModuleVolumeFact
	for _, component := range module.Components {
		componentIDs = append(componentIDs, component.ID)
		if component.Resources != nil {
			resources.ByComponent[component.ID] = *component.Resources
			if limitBytes, err := ParseAppModuleByteSize(component.Resources.MemoryLimit); err == nil {
				resources.TotalMemoryLimitBytes += limitBytes
			}
			if resBytes, err := ParseAppModuleByteSize(component.Resources.MemoryReservation); err == nil {
				resources.TotalMemoryReservationBytes += resBytes
			}
			resources.TotalCPUs += component.Resources.CPUs
		}
		for _, volume := range component.Volumes {
			source := volume.source(component.ID)
			sharedFrom := ""
			if volume.SharedFrom != nil {
				sharedFrom = source.ComponentRef + "/" + source.VolumeRef
			}
			volumes = append(volumes, AppModuleVolumeFact{
				ComponentID:       component.ID,
				VolumeID:          volume.ID,
				ComposeVolumeName: source.composeName(),
				Target:            volume.Target,
				Class:             volume.Class,
				Backup:            volume.Backup,
				ReadOnly:          volume.ReadOnly,
				OwnerSource:       volume.OwnerSource,
				SharedFrom:        sharedFrom,
			})
		}
	}
	resources.TotalCPUs = math.Round(resources.TotalCPUs*1000) / 1000

	lifecycle := AppModuleLifecycleOperations{
		MinFunctionalLevel:         minLevel,
		RequiredSafetyInit:         slices.Clone(module.Lifecycle.RequiredSafetyInit),
		OptionalAppsetupRef:        module.Lifecycle.OptionalAppsetupRef,
		OptionalPersonalizationRef: module.Lifecycle.OptionalPersonalizationRef,
		SetupMode:                  module.Lifecycle.SetupMode,
		SetupActionRefs:            slices.Clone(module.Lifecycle.SetupActionRefs),
	}
	if lifecycle.RequiredSafetyInit == nil {
		lifecycle.RequiredSafetyInit = []string{}
	}
	if module.Backup != nil {
		lifecycle.BackupHookRef = module.Backup.HookRef
		lifecycle.BackupProbeRef = module.Backup.ProbeRef
		for _, vol := range module.Backup.Volumes {
			lifecycle.BackupVolumeRefs = append(lifecycle.BackupVolumeRefs, vol.ComponentRef+"/"+vol.VolumeRef)
		}
		sort.Strings(lifecycle.BackupVolumeRefs)
	}
	if len(module.ConfigFiles) > 0 {
		seen := map[string]struct{}{}
		for _, file := range module.ConfigFiles {
			if _, ok := seen[file.ConfigRendererRef]; !ok {
				seen[file.ConfigRendererRef] = struct{}{}
				lifecycle.ConfigRendererRefs = append(lifecycle.ConfigRendererRefs, file.ConfigRendererRef)
			}
		}
		sort.Strings(lifecycle.ConfigRendererRefs)
	}

	secretSlots := make([]string, 0, len(module.Secrets))
	for slot := range module.Secrets {
		secretSlots = append(secretSlots, slot)
	}
	sort.Strings(secretSlots)

	settings := slices.Clone(module.Settings)
	if settings == nil {
		settings = []AppModuleV3Setting{}
	}

	var routeCopy *AppModuleV3Route
	if module.Route != nil {
		r := *module.Route
		r.AllowedExposures = slices.Clone(r.AllowedExposures)
		r.CompanionSubdomains = slices.Clone(r.CompanionSubdomains)
		routeCopy = &r
	}

	return AppModuleCatalogFacts{
		ModuleRef:          module.ModuleRef,
		WorkloadRef:        module.WorkloadRef,
		AlternativeRef:     module.AlternativeRef,
		DisplayName:        displayName,
		Description:        description,
		Release:            module.Release,
		EntryComponent:     module.EntryComponent,
		SupportedSiteKinds: siteKinds,
		MinFunctionalLevel: minLevel,
		Settings:           settings,
		Capabilities:       capabilities,
		Effects:            effects,
		Resources:          resources,
		Lifecycle:          lifecycle,
		Route:              routeCopy,
		SecretSlots:        secretSlots,
		Volumes:            volumes,
		ComponentIDs:       componentIDs,
	}
}

// ParseAppModuleByteSize converts a Compose byte-size literal ("512m", "3g")
// to bytes. Empty returns 0 without error.
func ParseAppModuleByteSize(raw string) (int64, error) {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return 0, nil
	}
	multiplier := int64(1)
	switch {
	case strings.HasSuffix(raw, "gb"):
		multiplier = 1 << 30
		raw = strings.TrimSuffix(raw, "gb")
	case strings.HasSuffix(raw, "g"):
		multiplier = 1 << 30
		raw = strings.TrimSuffix(raw, "g")
	case strings.HasSuffix(raw, "mb"):
		multiplier = 1 << 20
		raw = strings.TrimSuffix(raw, "mb")
	case strings.HasSuffix(raw, "m"):
		multiplier = 1 << 20
		raw = strings.TrimSuffix(raw, "m")
	case strings.HasSuffix(raw, "kb"):
		multiplier = 1 << 10
		raw = strings.TrimSuffix(raw, "kb")
	case strings.HasSuffix(raw, "k"):
		multiplier = 1 << 10
		raw = strings.TrimSuffix(raw, "k")
	case strings.HasSuffix(raw, "b"):
		raw = strings.TrimSuffix(raw, "b")
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("invalid byte size %q", raw)
	}
	return value * multiplier, nil
}

func validateAppModuleV3Metadata(module AppModuleV3, path string) error {
	if level := module.Lifecycle.MinFunctionalLevel; level != "" && level != "clean" && level != "identity" && level != "tailored" {
		return fail(ErrInvalidModule, path+".lifecycle.minFunctionalLevel", "unsupported functional level %q", level)
	}
	if mode := module.Lifecycle.SetupMode; mode != "" && mode != "manual" && mode != "automatic" && mode != "on-demand" {
		return fail(ErrInvalidModule, path+".lifecycle.setupMode", "unsupported setup mode %q", mode)
	}
	seenSettings := map[string]string{}
	for index, setting := range module.Settings {
		settingPath := fmt.Sprintf("%s.settings[%d]", path, index)
		if setting.ID == "" {
			return fail(ErrInvalidModule, settingPath+".id", "setting id is required")
		}
		if _, dup := seenSettings[setting.ID]; dup {
			return fail(ErrInvalidModule, settingPath+".id", "duplicate setting %q", setting.ID)
		}
		seenSettings[setting.ID] = setting.Type
		switch setting.Type {
		case "boolean", "string", "integer", "enum", "time-zone", "path", "ipv4", "url", "object", AppModuleSettingTypeIdentity:
		default:
			return fail(ErrInvalidModule, settingPath+".type", "unsupported setting type %q", setting.Type)
		}
		if setting.Type == "enum" && len(setting.EnumValues) == 0 {
			return fail(ErrInvalidModule, settingPath+".enumValues", "enum setting %q must declare enumValues", setting.ID)
		}
	}
	for _, component := range module.Components {
		peers := make(map[[2]string]bool)
		for _, peer := range component.Traits.PeerNetworks {
			identity := [2]string{peer.WorkloadRef, peer.NetworkRef}
			if peer.WorkloadRef == "" || peer.NetworkRef == "" || peers[identity] {
				return fail(ErrInvalidModule, path+".components."+component.ID+".peerNetworks", "each peer must name a unique workload and network")
			}
			peers[identity] = true
			if peer.SettingRef != "" && seenSettings[peer.SettingRef] != "boolean" {
				return fail(ErrInvalidModule, path+".components."+component.ID+".peerNetworks", "peer choice %q must be a declared boolean setting", peer.SettingRef)
			}
		}
	}
	for index, req := range module.Capabilities.RequiresWorkloads {
		reqPath := fmt.Sprintf("%s.capabilities.requiresWorkloads[%d]", path, index)
		if req.WorkloadRef == "" {
			return fail(ErrInvalidModule, reqPath+".workloadRef", "workloadRef is required")
		}
		if req.MinFunctionalLevel != "" && req.MinFunctionalLevel != "clean" && req.MinFunctionalLevel != "identity" && req.MinFunctionalLevel != "tailored" {
			return fail(ErrInvalidModule, reqPath+".minFunctionalLevel", "unsupported functional level %q", req.MinFunctionalLevel)
		}
	}
	if module.Effects != nil {
		want := ComputeAppModuleV3Effects(module)
		got := *module.Effects
		gotPeers := slices.Clone(got.PeerNetworks)
		sort.Strings(gotPeers)
		if got.Egress != want.Egress || got.HostNetwork != want.HostNetwork || got.LANListeners != want.LANListeners ||
			got.PublishedPorts != want.PublishedPorts || got.DevicePassthrough != want.DevicePassthrough ||
			got.Accelerator != want.Accelerator || got.SandboxRuntime != want.SandboxRuntime ||
			got.HostKernelCapabilities != want.HostKernelCapabilities ||
			!slices.Equal(gotPeers, want.PeerNetworks) ||
			got.PersistentBackup != want.PersistentBackup ||
			got.MaxExposure != want.MaxExposure ||
			!slices.Equal(got.DataClasses, want.DataClasses) {
			return fail(ErrInvalidModule, path+".effects", "declared effects diverge from the module's components, route, and backup")
		}
	}
	if module.Catalog != nil {
		if format := module.Catalog.SchemaFormat; format != "" &&
			((format != "workload-bundle/v2" && format != "workload-bundle/v3") || module.Catalog.SchemaBoundary == "" ||
				module.Catalog.AdmitsEarlierContract || len(module.ConfigFiles) > 0) {
			return fail(ErrInvalidModule, path+".catalog.schemaFormat", "a workload bundle requires its exact schema boundary and cannot omit file identity")
		}
		if module.Catalog.SchemaFormat == "workload-bundle/v3" {
			if len(module.Catalog.ComputeProfiles) == 0 || len(module.Components) != 1 || !module.Components[0].ResourcesFromComputeProfile ||
				module.Components[0].Resources == nil || module.Catalog.AllowAnyResources || !module.Catalog.ForbidAccelerator || module.Catalog.RenderEntrypoint {
				return fail(ErrInvalidModule, path+".catalog.schemaFormat", "v3 requires one compute profile consumer, exact limits, no accelerator and a declared startup")
			}
		} else if module.Catalog.ComputeProfiles != nil || module.Catalog.RetainedProfileHashes != nil {
			return fail(ErrInvalidModule, path+".catalog.computeProfiles", "compute profile bindings require the v3 workload format")
		}
		if (module.Catalog.TemplateRef == "") != (module.Catalog.TemplateVersion == "") {
			return fail(ErrInvalidModule, path+".catalog", "templateRef and templateVersion must be supplied together")
		}
		if module.Catalog.OriginSelector != "" && module.Catalog.OriginSelector != "control-authority-site" && module.Catalog.OriginSelector != "single-site" {
			return fail(ErrInvalidModule, path+".catalog.originSelector", "unsupported originSelector %q", module.Catalog.OriginSelector)
		}
		if module.Catalog.DataBinding != "" && module.Catalog.DataBinding != "workload" && module.Catalog.DataBinding != "none" {
			return fail(ErrInvalidModule, path+".catalog.dataBinding", "unsupported dataBinding %q", module.Catalog.DataBinding)
		}
	}
	return nil
}
