package engine

import (
	"bytes"
	"crypto/sha256"
	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/load"
	"embed"
	"encoding/json"
	"fmt"
	"github.com/kombifyio/stackkits/internal/enteorigins"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
)

// LoadAppModuleV3 evaluates the CUE package in moduleDir (relative to
// repoRoot, the CUE module root), validates its AppModuleV3 field concretely
// against foundation.#AppModuleV3 and decodes it strictly.
func LoadAppModuleV3(repoRoot, moduleDir string) (AppModuleV3, error) {
	exported, err := ExportAppModulesV3(repoRoot, moduleDir)
	if err != nil {
		return AppModuleV3{}, err
	}
	return DecodeAppModuleV3(exported[0])
}

// ExportAppModulesV3 evaluates the CUE packages in moduleDirs together, so
// the foundation package they share is built once, and returns the concrete
// JSON export of each package's AppModuleV3 field in argument order. A package
// with a second declaration names its field, as "modules/immich#AppModuleV3Lite".
func ExportAppModulesV3(repoRoot string, moduleDirs ...string) ([][]byte, error) {
	fields := make([]string, len(moduleDirs))
	packages := make([]int, len(moduleDirs))
	var arguments []string
	for index, moduleDir := range moduleDirs {
		directory, field, named := strings.Cut(moduleDir, "#")
		if !named {
			field = AppModuleV3Field
		}
		argument := "./" + filepath.ToSlash(filepath.Clean(directory))
		fields[index], packages[index] = field, slices.Index(arguments, argument)
		if packages[index] < 0 {
			packages[index] = len(arguments)
			arguments = append(arguments, argument)
		}
	}
	instances := load.Instances(arguments, &load.Config{Dir: repoRoot})
	if len(instances) != len(arguments) || len(moduleDirs) == 0 {
		return nil, fail(ErrInvalidModule, "appModuleV3", "expected %d CUE instances, got %d", len(arguments), len(instances))
	}
	context := cuecontext.New()
	exported := make([][]byte, len(moduleDirs))
	for index, moduleDir := range moduleDirs {
		instance := instances[packages[index]]
		path := "appModuleV3." + filepath.ToSlash(moduleDir)
		if err := instance.Err; err != nil {
			return nil, wrap(ErrInvalidModule, path, "load module package", err)
		}
		value := context.BuildInstance(instance)
		if err := value.Err(); err != nil {
			return nil, wrap(ErrInvalidModule, path, "build module package", err)
		}
		declaration := value.LookupPath(cue.ParsePath(fields[index]))
		if !declaration.Exists() {
			return nil, fail(ErrInvalidModule, path, "module declares no %s", fields[index])
		}
		if err := declaration.Validate(cue.Concrete(true)); err != nil {
			return nil, wrap(ErrInvalidModule, path, "declaration is not concrete and valid", err)
		}
		raw, err := declaration.MarshalJSON()
		if err != nil {
			return nil, wrap(ErrInvalidModule, path, "export declaration", err)
		}
		exported[index] = raw
	}
	return exported, nil
}

// EmbeddedAppModuleV3Dir holds the generated declaration of every workload
// module whose production Compose renders from #AppModuleV3, one file per
// module reference. Bundlegen exports them from modules/<slug>/module.cue.
const EmbeddedAppModuleV3Dir = "internal/engine/appmodules"

//go:embed appmodules/*.json
var embeddedAppModuleFiles embed.FS

var embeddedAppModules sync.Map // moduleRef -> func() (AppModuleV3, error)

// EmbeddedAppModuleV3 returns the declaration of a workload module whose
// production Compose renders from its #AppModuleV3 declaration. ok is false
// for a module without one. The result is decoded once per process and shared;
// callers must not modify it.
func EmbeddedAppModuleV3(moduleRef string) (module AppModuleV3, ok bool, err error) {
	raw, err := embeddedAppModuleFiles.ReadFile("appmodules/" + moduleRef + ".json")
	if err != nil {
		return AppModuleV3{}, false, nil
	}
	once, _ := embeddedAppModules.LoadOrStore(moduleRef, sync.OnceValues(func() (AppModuleV3, error) {
		module, err := DecodeAppModuleV3(raw)
		if err == nil && module.ModuleRef != moduleRef {
			err = fail(ErrInvalidModule, "appModuleV3."+moduleRef, "embedded declaration names module %s", module.ModuleRef)
		}
		return module, err
	}))
	module, err = once.(func() (AppModuleV3, error))()
	return module, true, err
}

// DecodeAppModuleV3 decodes an exported declaration strictly and validates
// the Go-side rules the CUE schema cannot express (closed registries, trait
// admission, route and lifecycle coherence).
func DecodeAppModuleV3(raw []byte) (AppModuleV3, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var module AppModuleV3
	if err := decoder.Decode(&module); err != nil {
		return AppModuleV3{}, wrap(ErrInvalidModule, "appModuleV3", "decode closed declaration", err)
	}
	if err := ValidateAppModuleV3(module); err != nil {
		return AppModuleV3{}, err
	}
	return module, nil
}

// ValidateAppModuleV3 enforces the engine's admission rules.
//
//nolint:gocyclo // One closed admission boundary; every branch fails closed.
func ValidateAppModuleV3(module AppModuleV3) error {
	path := "appModuleV3." + module.ModuleRef
	if module.APIVersion != AppModuleV3APIVersion {
		return fail(ErrInvalidModule, path+".apiVersion", "must be %s", AppModuleV3APIVersion)
	}
	if module.Delivery.Contract != DeliveryOpenTofuStage1 && module.Delivery.Contract != DeliveryCompose {
		return fail(ErrInvalidModule, path+".delivery.contract", "unsupported delivery contract %q", module.Delivery.Contract)
	}
	if module.Delivery.ManagedBy != module.Delivery.Contract || !composePayloadResourcePattern.MatchString(module.Delivery.ResourcePrefix) {
		return fail(ErrInvalidModule, path+".delivery", "managedBy must equal the contract and resourcePrefix must be an HCL identifier")
	}
	if err := validateAppModuleV3Metadata(module, path); err != nil {
		return err
	}
	if ref := module.Lifecycle.OptionalAppsetupRef; ref != "" {
		if _, ok := LookupAdapter(AdapterSetup, ref); !ok {
			return fail(ErrUnknownAdapter, path+".lifecycle.optionalAppsetupRef", "%q is not a registered setup adapter", ref)
		}
	}
	if ref := module.Lifecycle.OptionalPersonalizationRef; ref != "" {
		if _, ok := LookupAdapter(AdapterPersonalize, ref); !ok {
			return fail(ErrUnknownAdapter, path+".lifecycle.optionalPersonalizationRef", "%q is not a registered personalization adapter", ref)
		}
	}
	if err := validateAppModuleV3Tailoring(module.Lifecycle, path+".lifecycle.tailoring"); err != nil {
		return err
	}
	if module.Backup != nil {
		if ref := module.Backup.HookRef; ref != "" {
			if _, ok := LookupAdapter(AdapterHook, ref); !ok {
				return fail(ErrUnknownAdapter, path+".backup.hookRef", "%q is not a registered hook adapter", ref)
			}
		}
		if ref := module.Backup.ProbeRef; ref != "" {
			if _, ok := LookupAdapter(AdapterProbe, ref); !ok {
				return fail(ErrUnknownAdapter, path+".backup.probeRef", "%q is not a registered probe adapter", ref)
			}
		}
	}
	components := map[string]AppModuleV3Component{}
	degraded := false
	for _, component := range module.Components {
		if _, duplicate := components[component.ID]; duplicate {
			return fail(ErrInvalidModule, path+".components", "duplicate component %q", component.ID)
		}
		components[component.ID] = component
		degraded = degraded || component.HealthFailure == "degraded"
	}
	if module.Delivery.NoWait != degraded {
		return fail(ErrInvalidModule, path+".delivery.noWait", "noWait must follow the degraded health failures")
	}
	entry, ok := components[module.EntryComponent]
	if !ok || entry.Lifecycle != "daemon" {
		return fail(ErrInvalidModule, path+".entryComponent", "entry must be a declared daemon")
	}
	if entry.EnabledBySetting != "" {
		return fail(ErrInvalidModule, path+".entryComponent", "entry component may not be gated by enabledBySetting")
	}
	if module.Catalog != nil && module.Catalog.RenderEntrypoint {
		// The v2 contract commits to the script. Its interpreter and flags
		// are fixed so the same digest cannot select a different command.
		cmd := entry.Entrypoint
		if len(cmd) != 3 || cmd[0] != "/bin/sh" || cmd[1] != "-ec" || strings.TrimSpace(cmd[2]) == "" {
			return fail(ErrInvalidModule, path+".entryComponent", "renderer-owned bootstrap requires the declared startup script")
		}
		boundary := module.Catalog.SchemaBoundary
		digest := fmt.Sprintf("|startup:sha256:%x|", sha256.Sum256([]byte(cmd[2])))
		if module.Catalog.SchemaFormat != "workload-bundle/v2" || strings.Count("|"+boundary, "|startup:") != 1 ||
			!strings.Contains("|"+boundary+"|", digest) {
			return fail(ErrInvalidModule, path+".catalog.schemaBoundary", "bundle must bind the exact startup script")
		}
	}
	if module.Catalog != nil && module.Catalog.ExpectedStatuses != nil {
		statuses := module.Catalog.ExpectedStatuses
		if entry.Health.Kind != "http" || len(statuses) == 0 {
			return fail(ErrInvalidModule, path+".catalog.expectedStatuses", "only HTTP probes accept a non-empty list of status codes")
		}
		for i, status := range statuses {
			if status < 100 || status > 599 || slices.Contains(statuses[:i], status) {
				return fail(ErrInvalidModule, path+".catalog.expectedStatuses", "expected unique HTTP status codes within 100..599")
			}
		}
	}
	if entry.Health.Kind == "http" {
		if entry.Health.Port <= 0 {
			return fail(ErrInvalidModule, path+".entryComponent", "entry must declare an HTTP health port for the loopback observation")
		}
		if module.Route != nil && (module.Route.TargetPort != entry.Health.Port) {
			return fail(ErrInvalidModule, path+".route.targetPort", "route target port must be the entry health port")
		}
	} else if entry.Health.Kind != "command" || module.Route != nil || module.ServicePort <= 0 {
		return fail(ErrInvalidModule, path+".entryComponent", "entry must declare an HTTP health port for routed observation (or command health and a service port for an unrouted device workload)")
	}
	if module.ServicePort != 0 && entry.Health.Kind != "command" {
		return fail(ErrInvalidModule, path+".servicePort", "only an entry a health command observes declares its service port")
	}
	if module.ModuleRef == EntePhotosModuleRef {
		if module.Route == nil {
			return fail(ErrInvalidModule, path+".route", "Ente Photos requires a declared private native route")
		}
		exposures := slices.Clone(module.Route.AllowedExposures)
		sort.Strings(exposures)
		if module.Route.ServiceRef != "photos" ||
			module.Route.IngressAuth != enteorigins.RequiredIngressAuth ||
			!slices.Equal(exposures, []string{"local", "remote-private"}) ||
			!slices.Equal(module.Route.CompanionSubdomains, []string{"accounts", "api", "s3"}) {
			return fail(ErrInvalidModule, path+".route", "Ente Photos route must declare serviceRef=photos, ingressAuth=native, allowedExposures=[local, remote-private], and companionSubdomains=[accounts, api, s3]")
		}
	}
	for _, ref := range module.Lifecycle.RequiredSafetyInit {
		if component, ok := components[ref]; !ok || component.Lifecycle == "daemon" {
			return fail(ErrInvalidModule, path+".lifecycle.requiredSafetyInit", "%q must be a declared one-shot or init-once component", ref)
		}
	}
	for index, file := range module.ConfigFiles {
		filePath := fmt.Sprintf("%s.configFiles[%d]", path, index)
		if _, ok := LookupConfigRenderer(file.ConfigRendererRef); !ok {
			return fail(ErrUnknownAdapter, filePath+".configRendererRef", "%q is not a registered config renderer", file.ConfigRendererRef)
		}
		owner, ok := components[file.ComponentRef]
		if !ok || !volumeOwnsPath(owner.Volumes, file.Target) {
			return fail(ErrInvalidModule, filePath, "config file target must lie inside a volume of its component")
		}
	}
	if module.ModuleRef == "stackkits-home-assistant-runtime" {
		initComp, hasInit := components[HomeAssistantMatterSocketInitID]
		_, hasMatter := components[HomeAssistantMatterComponentID]
		if hasInit != hasMatter {
			return fail(ErrInvalidModule, path+".components", "Matter Server requires both matter-socket-init and matter-server components")
		}
		if hasInit && initComp.Image != entry.Image {
			return fail(ErrInvalidModule, path+".components."+HomeAssistantMatterSocketInitID+".image", "Matter socket initializer must reuse the pinned Home Assistant image")
		}
		for _, vol := range entry.Volumes {
			if vol.ID == HomeAssistantHomeKitSocketVolumeID || vol.Target == HomeAssistantHomeKitSocketDir {
				return fail(ErrInvalidModule, path+".components."+entry.ID+".volumes", "HomeKit socket volume is injected only on opt-in")
			}
		}
		for index, file := range module.ConfigFiles {
			if file.ComponentRef == HomeAssistantHomeKitComponentID {
				return fail(ErrInvalidModule, fmt.Sprintf("%s.configFiles[%d]", path, index), "HomeKit Bridge companion admits no module config files")
			}
		}
		if module.Backup != nil {
			for index, vol := range module.Backup.Volumes {
				if vol.ComponentRef == HomeAssistantHomeKitComponentID || vol.VolumeRef == HomeAssistantHomeKitSocketVolumeID {
					return fail(ErrInvalidModule, fmt.Sprintf("%s.backup.volumes[%d]", path, index), "HomeKit socket volume is unbacked cache")
				}
			}
		}
		for _, vol := range entry.Volumes {
			if vol.ID == HomeAssistantLANDiscoverySocketVolumeID || vol.Target == HomeAssistantLANDiscoverySocketDir {
				return fail(ErrInvalidModule, path+".components."+entry.ID+".volumes", "the LAN discovery socket volume is injected only with its helper")
			}
		}
		if helper, declared := components[HomeAssistantLANDiscoveryComponentID]; declared {
			if err := validateHomeAssistantLANDiscoveryComponent(module, entry, helper, path+".components."+HomeAssistantLANDiscoveryComponentID); err != nil {
				return err
			}
		}
		if homeKitComp, hasHomeKit := components[HomeAssistantHomeKitComponentID]; hasHomeKit {
			if err := validateHomeAssistantHomeKitComponent(module, entry, homeKitComp, path+".components."+HomeAssistantHomeKitComponentID); err != nil {
				return err
			}
		}
	}
	for _, component := range module.Components {
		if err := validateAppModuleV3Component(module, component, path+".components."+component.ID); err != nil {
			return err
		}
	}
	return validateAppModuleVolumes(module, path)
}
