package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/load"
	"github.com/kombifyio/stackkits/internal/enteorigins"
	"gopkg.in/yaml.v3"
)

// AppModuleV3APIVersion identifies an #AppModuleV3 declaration.
const AppModuleV3APIVersion = "stackkit.app-module/v3"

// AppModuleV3Field is the module package field holding the declaration.
const AppModuleV3Field = "AppModuleV3"

const (
	// EntePhotosModuleRef identifies the Ente Photos workload module.
	EntePhotosModuleRef = enteorigins.ModuleRef
	// EntePhotosMuseumComponentID identifies the Ente Museum API container.
	EntePhotosMuseumComponentID = "ente-museum"
	// EntePhotosDisableRegistrationSettingRef is the governed boolean workload
	// setting that locks down new account registration after initial enrollment.
	EntePhotosDisableRegistrationSettingRef = "disable-registration"
	// EntePhotosDisableRegistrationEnvVar is the Museum environment variable
	// mapped from Viper key internal.disable-registration.
	EntePhotosDisableRegistrationEnvVar = "ENTE_INTERNAL_DISABLE_REGISTRATION"
)

// AppModuleV3 is the decoded foundation.#AppModuleV3 value
// (foundation/app_module_v3.cue). Field names follow the CUE export.
type AppModuleV3 struct {
	APIVersion     string                           `json:"apiVersion"`
	ModuleRef      string                           `json:"moduleRef"`
	WorkloadRef    string                           `json:"workloadRef"`
	AlternativeRef string                           `json:"alternativeRef"`
	Release        string                           `json:"release"`
	EntryComponent string                           `json:"entryComponent"`
	Delivery       AppModuleV3Delivery              `json:"delivery"`
	Lifecycle      AppModuleV3Lifecycle             `json:"lifecycle"`
	Route          *AppModuleV3Route                `json:"route,omitempty"`
	Secrets        map[string]AppModuleV3SecretSlot `json:"secrets"`
	ConfigFiles    []AppModuleV3ConfigFile          `json:"configFiles"`
	Backup         *AppModuleV3Backup               `json:"backup,omitempty"`
	Networks       map[string]AppModuleV3Network    `json:"networks"`
	Components     []AppModuleV3Component           `json:"components"`
}

// AppModuleV3Delivery is the delivery contract.
type AppModuleV3Delivery struct {
	Contract        string `json:"contract"`
	ManagedBy       string `json:"managedBy"`
	ResourcePrefix  string `json:"resourcePrefix"`
	NoWait          bool   `json:"noWait"`
	AdoptNoRecreate bool   `json:"adoptNoRecreate"`
}

// Delivery contracts.
const (
	DeliveryOpenTofuStage1 = "opentofu-stage1"
	DeliveryCompose        = "compose"
)

// AppModuleV3Lifecycle is the three-tier lifecycle.
type AppModuleV3Lifecycle struct {
	RequiredSafetyInit         []string `json:"requiredSafetyInit"`
	OptionalAppsetupRef        string   `json:"optionalAppsetupRef,omitempty"`
	OptionalPersonalizationRef string   `json:"optionalPersonalizationRef,omitempty"`
}

// AppModuleV3Route is the governed service endpoint of the entry component.
type AppModuleV3Route struct {
	ServiceRef          string   `json:"serviceRef"`
	TargetPort          int      `json:"targetPort"`
	UpstreamProtocol    string   `json:"upstreamProtocol"`
	IngressAuth         string   `json:"ingressAuth"`
	HealthRef           string   `json:"healthRef"`
	RequiredPrivilege   string   `json:"requiredPrivilege"`
	AllowedExposures    []string `json:"allowedExposures"`
	CompanionSubdomains []string `json:"companionSubdomains,omitempty"`
}

// AppModuleV3SecretSlot is one opaque custody secret slot.
type AppModuleV3SecretSlot struct {
	Purpose string `json:"purpose"`
}

// AppModuleV3ConfigFile is one generated, read-only configuration file.
type AppModuleV3ConfigFile struct {
	ComponentRef      string `json:"componentRef"`
	Target            string `json:"target"`
	ConfigRendererRef string `json:"configRendererRef"`
}

// AppModuleV3Backup declares backup coverage, hook and probe.
type AppModuleV3Backup struct {
	Volumes []struct {
		ComponentRef string `json:"componentRef"`
		VolumeRef    string `json:"volumeRef"`
	} `json:"volumes"`
	HookRef  string `json:"hookRef,omitempty"`
	ProbeRef string `json:"probeRef,omitempty"`
}

// AppModuleV3Network is one project network.
type AppModuleV3Network struct {
	Internal bool `json:"internal"`
}

// AppModuleV3Image pins one image.
type AppModuleV3Image struct {
	Ref    string `json:"ref"`
	Digest string `json:"digest"`
}

// AppModuleV3VolumeSource names another component's volume mounted by this
// component within the same workload.
type AppModuleV3VolumeSource struct {
	ComponentRef string `json:"componentRef"`
	VolumeRef    string `json:"volumeRef"`
}

// AppModuleV3Volume is one container mount.
type AppModuleV3Volume struct {
	ID         string                   `json:"id"`
	Target     string                   `json:"target"`
	Class      string                   `json:"class"`
	Backup     bool                     `json:"backup"`
	ReadOnly   bool                     `json:"readOnly"`
	SharedFrom *AppModuleV3VolumeSource `json:"sharedFrom,omitempty"`
}

// AppModuleV3Health is the component health contract.
type AppModuleV3Health struct {
	Kind          string   `json:"kind"`
	Path          string   `json:"path,omitempty"`
	Port          int      `json:"port,omitempty"`
	Command       []string `json:"command,omitempty"`
	Interval      string   `json:"interval,omitempty"`
	Timeout       string   `json:"timeout,omitempty"`
	Retries       int      `json:"retries,omitempty"`
	StartPeriod   string   `json:"startPeriod,omitempty"`
	StartInterval string   `json:"startInterval,omitempty"`
}

// AppModuleV3Resources is the measured per-container ceiling.
type AppModuleV3Resources struct {
	MemoryLimit       string  `json:"memoryLimit,omitempty"`
	MemoryReservation string  `json:"memoryReservation,omitempty"`
	CPUs              float64 `json:"cpus,omitempty"`
}

// AppModuleV3Security types every retained container hardening field.
type AppModuleV3Security struct {
	CapDrop      []string          `json:"capDrop,omitempty"`
	CapAdd       []string          `json:"capAdd,omitempty"`
	SecurityOpt  []string          `json:"securityOpt,omitempty"`
	Sysctls      map[string]string `json:"sysctls,omitempty"`
	Tmpfs        []string          `json:"tmpfs,omitempty"`
	User         string            `json:"user,omitempty"`
	ReadOnly     *bool             `json:"readOnly,omitempty"`
	ShmSize      string            `json:"shmSize,omitempty"`
	Ulimits      map[string]any    `json:"ulimits,omitempty"`
	PidsLimit    int               `json:"pidsLimit,omitempty"`
	MemLimit     string            `json:"memLimit,omitempty"`
	MemswapLimit string            `json:"memswapLimit,omitempty"`
	CPUs         float64           `json:"cpus,omitempty"`
	OOMScoreAdj  *int              `json:"oomScoreAdj,omitempty"`
}

// AppModuleV3Logging overrides the bounded default log policy.
type AppModuleV3Logging struct {
	Driver  string            `json:"driver"`
	Options map[string]string `json:"options"`
}

// AppModuleV3SecretFile delivers a custody secret as a 0400 file.
type AppModuleV3SecretFile struct {
	Slot            string `json:"slot"`
	Target          string `json:"target"`
	PathEnvironment string `json:"pathEnvironment"`
	UID             int    `json:"uid"`
	GID             int    `json:"gid"`
}

// AppModuleV3Traits are the governed trait families.
type AppModuleV3Traits struct {
	HostNetwork  bool `json:"hostNetwork,omitempty"`
	LANListeners []struct {
		Port       int    `json:"port"`
		Protocol   string `json:"protocol"`
		SettingRef string `json:"settingRef"`
	} `json:"lanListeners,omitempty"`
	PublishedPorts []struct {
		HostPort      int    `json:"hostPort"`
		ContainerPort int    `json:"containerPort"`
		Protocol      string `json:"protocol"`
		HostIP        string `json:"hostIP,omitempty"`
	} `json:"publishedPorts,omitempty"`
	DevicePassthrough []struct {
		HostPath   string `json:"hostPath"`
		Target     string `json:"target"`
		SettingRef string `json:"settingRef"`
	} `json:"devicePassthrough,omitempty"`
	Accelerator *struct {
		Access     string `json:"access"`
		ProfileRef string `json:"profileRef"`
	} `json:"accelerator,omitempty"`
	SandboxRuntime *struct {
		Runtime      string            `json:"runtime"`
		CompanionEnv map[string]string `json:"companionEnv,omitempty"`
	} `json:"sandboxRuntime,omitempty"`
	HostKernelCapabilities []string `json:"hostKernelCapabilities,omitempty"`
	PeerNetworks           []struct {
		WorkloadRef string `json:"workloadRef"`
		NetworkRef  string `json:"networkRef"`
	} `json:"peerNetworks,omitempty"`
	BundledPlugin *struct {
		Kind      string            `json:"kind"`
		Version   string            `json:"version"`
		SHA256    string            `json:"sha256"`
		Artifacts map[string]string `json:"artifacts,omitempty"`
	} `json:"bundledPlugin,omitempty"`
	DockerLifecycleOwner bool `json:"dockerLifecycleOwner,omitempty"`
	OwnHostSSH           bool `json:"ownHostSSH,omitempty"`

	HomeIdentityAccess *struct {
		CABundleTarget      string   `json:"caBundleTarget"`
		CABundleEnvironment []string `json:"caBundleEnvironment"`
	} `json:"homeIdentityAccess,omitempty"`
	PocketIDClient *struct {
		PublicClient  bool              `json:"publicClient"`
		CallbackPath  string            `json:"callbackPath,omitempty"`
		CallbackURLs  []string          `json:"callbackURLs,omitempty"`
		Environment   map[string]string `json:"environment"`
		Configuration *struct {
			Target string `json:"target"`
			Body   string `json:"body"`
		} `json:"configuration,omitempty"`
	} `json:"pocketIDClient,omitempty"`
	HomeAssistantNotify *struct {
		SettingRef string `json:"settingRef"`
		Target     string `json:"target"`
	} `json:"homeAssistantNotify,omitempty"`
}

// AppModuleV3Component is one container.
type AppModuleV3Component struct {
	ID                   string                  `json:"id"`
	Role                 string                  `json:"role"`
	Lifecycle            string                  `json:"lifecycle"`
	HealthFailure        string                  `json:"healthFailure"`
	EnabledBySetting     string                  `json:"enabledBySetting,omitempty"`
	Image                AppModuleV3Image        `json:"image"`
	PullPolicy           string                  `json:"pullPolicy,omitempty"`
	Restart              string                  `json:"restart,omitempty"`
	Runtime              string                  `json:"runtime,omitempty"`
	Command              []string                `json:"command,omitempty"`
	Entrypoint           []string                `json:"entrypoint,omitempty"`
	Init                 *bool                   `json:"init,omitempty"`
	StopSignal           string                  `json:"stopSignal,omitempty"`
	DependsOn            []string                `json:"dependsOn"`
	DependsOnConditions  map[string]string       `json:"dependsOnConditions,omitempty"`
	Environment          map[string]string       `json:"environment"`
	SecretEnvironment    map[string]string       `json:"secretEnvironment"`
	EnvironmentFromRoute map[string]string       `json:"environmentFromRoute,omitempty"`
	SecretFiles          []AppModuleV3SecretFile `json:"secretFiles"`
	Volumes              []AppModuleV3Volume     `json:"volumes"`
	Networks             []string                `json:"networks"`
	Egress               bool                    `json:"egress"`
	Health               AppModuleV3Health       `json:"health"`
	Resources            *AppModuleV3Resources   `json:"resources,omitempty"`
	Security             *AppModuleV3Security    `json:"security,omitempty"`
	Logging              *AppModuleV3Logging     `json:"logging,omitempty"`
	DNS                  []string                `json:"dns,omitempty"`
	ExtraHosts           []string                `json:"extraHosts,omitempty"`
	MACAddress           string                  `json:"macAddress,omitempty"`
	Labels               map[string]string       `json:"labels"`
	Traits               AppModuleV3Traits       `json:"traits"`
}

// LoadAppModuleV3 evaluates the CUE package in moduleDir (relative to
// repoRoot, the CUE module root), validates its AppModuleV3 field concretely
// against foundation.#AppModuleV3 and decodes it strictly.
func LoadAppModuleV3(repoRoot, moduleDir string) (AppModuleV3, error) {
	path := "appModuleV3." + filepath.ToSlash(moduleDir)
	instances := load.Instances([]string{"./" + filepath.ToSlash(filepath.Clean(moduleDir))}, &load.Config{Dir: repoRoot})
	if len(instances) != 1 {
		return AppModuleV3{}, fail(ErrInvalidModule, path, "expected one CUE instance, got %d", len(instances))
	}
	if err := instances[0].Err; err != nil {
		return AppModuleV3{}, wrap(ErrInvalidModule, path, "load module package", err)
	}
	value := cuecontext.New().BuildInstance(instances[0])
	if err := value.Err(); err != nil {
		return AppModuleV3{}, wrap(ErrInvalidModule, path, "build module package", err)
	}
	declaration := value.LookupPath(cue.ParsePath(AppModuleV3Field))
	if !declaration.Exists() {
		return AppModuleV3{}, fail(ErrInvalidModule, path, "module declares no %s", AppModuleV3Field)
	}
	if err := declaration.Validate(cue.Concrete(true)); err != nil {
		return AppModuleV3{}, wrap(ErrInvalidModule, path, "declaration is not concrete and valid", err)
	}
	raw, err := declaration.MarshalJSON()
	if err != nil {
		return AppModuleV3{}, wrap(ErrInvalidModule, path, "export declaration", err)
	}
	return DecodeAppModuleV3(raw)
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
	if entry.Health.Kind == "http" {
		if entry.Health.Port <= 0 {
			return fail(ErrInvalidModule, path+".entryComponent", "entry must declare an HTTP health port for the loopback observation")
		}
		if module.Route != nil && (module.Route.TargetPort != entry.Health.Port) {
			return fail(ErrInvalidModule, path+".route.targetPort", "route target port must be the entry health port")
		}
	} else if entry.Health.Kind != "command" || module.Route != nil {
		return fail(ErrInvalidModule, path+".entryComponent", "entry must declare an HTTP health port for routed observation (or command health for an unrouted device workload)")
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
	return nil
}

func validateAppModuleV3Component(module AppModuleV3, component AppModuleV3Component, path string) error {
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
	if len(component.EnvironmentFromRoute) != 0 && (component.ID != module.EntryComponent || module.Route == nil) {
		return fail(ErrInvalidModule, path+".environmentFromRoute", "only the routed entry component binds route values")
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
			return fail(ErrInvalidModule, path+".security.readOnly", "security.readOnly is admitted only for the governed HomeKit Bridge companion")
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
		{TraitAccelerator, traits.Accelerator != nil},
		{TraitSandboxRuntime, traits.SandboxRuntime != nil},
		{TraitHostKernelCapabilities, len(traits.HostKernelCapabilities) != 0},
		{TraitPeerNetworks, len(traits.PeerNetworks) != 0},
		{TraitBundledPlugin, traits.BundledPlugin != nil},
		{TraitDockerLifecycleOwner, traits.DockerLifecycleOwner},
		{TraitOwnHostSSH, traits.OwnHostSSH},
		{TraitStopSignal, component.StopSignal != ""},
		{TraitInit, component.Init != nil && *component.Init},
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

// AppModuleRoute is the plan's delivery route of the entry component, as
// the standalone Compose owner receives it.
type AppModuleRoute struct {
	CoreModuleRef         string
	ID                    string
	Exposure              string
	Protocol              string
	HealthGateRef         string
	BackendPoolRef        string
	Host                  string
	Path                  string
	Port                  int
	TLSRequired           bool
	TLSMode               string
	TLSMinVersion         string
	TLSProfileRef         string
	TLSIssuerRef          string
	TLSOwnerCapabilityRef string
}

// AppModuleRenderContext is the plan-bound input of one render. It carries
// no workspace path and no secret material.
type AppModuleRenderContext struct {
	NodeRef string
	Route   *AppModuleRoute
	// EnabledSettings are the owner-enabled workload settings (LAN rights,
	// device passthrough, notify).
	EnabledSettings map[string]bool
	// HomeKitBridgeIP is the opt-in private RFC 1918 IPv4 address for Home
	// Assistant's private HomeKit Bridge companion (homekit-bridge-lan).
	HomeKitBridgeIP string
	// OriginServed is the host fact that a delivered origin or public-names
	// certificate already covers the route host (no ACME resolver label).
	OriginServed bool
}

// PendingHostTrait is a declared trait the node adapter binds from workspace
// custody at Apply; the engine never renders it.
type PendingHostTrait struct {
	ComponentID string
	Trait       string
}

// AppModuleRender is the deterministic output of one render.
type AppModuleRender struct {
	ProjectName string
	Document    WorkloadComposeDocument
	Compose     []byte
	// ConfigFiles are project-relative generated files.
	ConfigFiles map[string][]byte
	// SecretVariables maps each .env interpolation variable to its slot.
	SecretVariables   map[string]string
	PendingHostTraits []PendingHostTrait
}

// Container defaults every daemon gets unless its declaration overrides
// them. They match the standalone Compose owner.
var appModuleRoleOOMScoreAdj = map[string]int{
	"database":         -500,
	"database-init":    -500,
	"cache":            -250,
	"application":      -100,
	"machine-learning": 500,
}

const (
	appModuleHealthNetwork  = "stackkit-workload-health"
	appModuleEgressNetwork  = "stackkit-workload-egress"
	appModuleRoutingNetwork = "stackkit-routing"
	appModuleRemoteListener = "io.stackkit.remote-listener"
)

// AppModuleComposeProjectName is the Compose project of a workload on a node.
func AppModuleComposeProjectName(workloadRef, nodeRef string) string {
	return "stackkit-" + workloadRef + "-" + nodeRef
}

// AppModuleSecretVariable is the .env interpolation variable of one secret.
func AppModuleSecretVariable(componentID, environmentName string) string {
	value := strings.ToUpper(componentID + "_" + environmentName)
	return "STACKKIT_SECRET_" + strings.NewReplacer("-", "_", ".", "_").Replace(value)
}

// AppModuleConfigRelPath is the project-relative path of a generated
// configuration file (architecturev2renderer.StandaloneComposeConfigRelPath).
func AppModuleConfigRelPath(containerPath string) string {
	return "files/" + strings.ReplaceAll(strings.TrimPrefix(containerPath, "/"), "/", "_")
}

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
	}
	activeComponents := make([]AppModuleV3Component, 0, len(module.Components))
	hasMatterInit, hasMatterServer, hasHomeKit := false, false, false
	for _, component := range module.Components {
		if component.EnabledBySetting != "" {
			if module.ModuleRef == "stackkits-home-assistant-runtime" && component.EnabledBySetting == HomeAssistantHomeKitSettingRef {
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
	configInput := ConfigRenderInput{RouteHost: routeHost, EnabledSettings: ctx.EnabledSettings, HomeKitBridgeIP: homeKitBridgeIP}
	for _, component := range activeComponents {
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
		for key, source := range component.EnvironmentFromRoute {
			if _, conflict := service.Environment[key]; conflict {
				return AppModuleRender{}, fail(ErrRendererFailure, componentPath+".environmentFromRoute", "%s conflicts with a declared variable", key)
			}
			if ctx.Route == nil {
				// Without a delivery route the legacy renderer binds nothing.
				continue
			}
			value, err := appModuleRouteValue(source, *ctx.Route)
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
			service.Environment[file.PathEnvironment] = file.Target
		}
		for _, volume := range component.Volumes {
			ref := component.ID + "-" + volume.ID
			if volume.SharedFrom != nil {
				if !governedAppModuleV3SharedVolume(module.ModuleRef, component.ID, volume) {
					return AppModuleRender{}, fail(ErrRendererFailure, componentPath+".volumes", "shared volume %q is not admitted", volume.ID)
				}
				ref = volume.SharedFrom.ComponentRef + "-" + volume.SharedFrom.VolumeRef
			}
			document.Volumes[ref] = map[string]any{}
			mount := ref + ":" + volume.Target
			if volume.ReadOnly {
				mount += ":ro"
			}
			service.Volumes = append(service.Volumes, mount)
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
		}
		if component.ID == module.EntryComponent {
			if component.Health.Kind == "http" && component.Health.Port > 0 {
				service.Ports = []string{fmt.Sprintf("127.0.0.1::%d", component.Health.Port)}
			}
			if ctx.Route != nil {
				document.Networks[appModuleRoutingNetwork] = WorkloadComposeNetwork{Name: routingNetwork, External: true}
				service.Networks = append(service.Networks, appModuleRoutingNetwork)
				labels, err := appModuleRouteLabels(module, *ctx.Route, routingNetwork, ctx.OriginServed)
				if err != nil {
					return AppModuleRender{}, wrap(ErrRendererFailure, componentPath+".route", "render route labels", err)
				}
				for key, value := range labels {
					service.Labels[key] = value
				}
			} else if component.Health.Kind == "http" && component.Health.Port > 0 {
				// Docker binds no published port for a container attached only
				// to internal networks; the entry gets one workload-local bridge.
				document.Networks[appModuleHealthNetwork] = WorkloadComposeNetwork{}
				service.Networks = append(service.Networks, appModuleHealthNetwork)
			}
		}
		traits := component.Traits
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
			if ctx.EnabledSettings[device.SettingRef] {
				service.Devices = append(service.Devices, device.HostPath+":"+device.Target)
			}
		}
		for _, capName := range traits.HostKernelCapabilities {
			switch capName {
			case "kvm":
				service.Devices = append(service.Devices, "/dev/kvm:/dev/kvm")
				if module.ModuleRef == "stackkits-dockur-windows-runtime" {
					service.Devices = append(service.Devices, "/dev/net/tun:/dev/net/tun")
					service.CapAdd = append(service.CapAdd, "NET_ADMIN")
				}
			case "android-binder":
				service.Devices = append(service.Devices, "/dev/binder:/dev/binder")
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
	compose, err := yaml.Marshal(document)
	if err != nil {
		return AppModuleRender{}, wrap(ErrRendererFailure, path, "marshal workload Compose definition", err)
	}
	result.Document, result.Compose = document, compose
	return result, nil
}

// RenderAppModuleV3OpenTofu wraps a render in the Stage 1 OpenTofu root of
// the module's delivery contract. The root references the private .env the
// node adapter writes beside compose.yaml, like the native executor.
func RenderAppModuleV3OpenTofu(module AppModuleV3, render AppModuleRender) ([]byte, error) {
	if module.Delivery.Contract != DeliveryOpenTofuStage1 {
		return nil, fail(ErrRendererFailure, "render."+module.ModuleRef+".delivery", "module delivery contract is %q", module.Delivery.Contract)
	}
	return RenderComposePayloadOpenTofu(ComposePayloadSpec{
		ResourcePrefix: module.Delivery.ResourcePrefix, ProjectName: render.ProjectName,
		Compose: render.Compose, EnvFile: ".env",
		NoWait: module.Delivery.NoWait, AdoptNoRecreate: module.Delivery.AdoptNoRecreate,
	})
}

func applyAppModuleSecurity(security *AppModuleV3Security, service *WorkloadComposeService) {
	if security == nil {
		return
	}
	service.CapDrop = append([]string(nil), security.CapDrop...)
	service.CapAdd = append([]string(nil), security.CapAdd...)
	service.SecurityOpt = append([]string(nil), security.SecurityOpt...)
	if len(security.Sysctls) != 0 {
		service.Sysctls = security.Sysctls
	}
	service.User = security.User
	if security.ReadOnly != nil && *security.ReadOnly {
		service.ReadOnly = true
	}
	service.PidsLimit = security.PidsLimit
	service.MemLimit = security.MemLimit
	service.MemSwapLimit = security.MemswapLimit
	if security.CPUs > 0 {
		service.CPUs = strconv.FormatFloat(security.CPUs, 'f', -1, 64)
	}
	if security.OOMScoreAdj != nil {
		score := *security.OOMScoreAdj
		service.OOMScoreAdj = &score
	}
	for _, list := range []*[]string{&service.CapDrop, &service.CapAdd, &service.SecurityOpt} {
		if len(*list) == 0 {
			*list = nil
		}
	}
}

func appModuleDeploy(declared *AppModuleV3Resources) *WorkloadComposeDeploy {
	if declared == nil {
		return nil
	}
	deploy := &WorkloadComposeDeploy{}
	if declared.MemoryLimit != "" || declared.CPUs > 0 {
		deploy.Resources.Limits = &WorkloadComposeResourceBounds{Memory: declared.MemoryLimit}
		if declared.CPUs > 0 {
			deploy.Resources.Limits.CPUs = strconv.FormatFloat(declared.CPUs, 'f', -1, 64)
		}
	}
	if declared.MemoryReservation != "" {
		deploy.Resources.Reservations = &WorkloadComposeResourceBounds{Memory: declared.MemoryReservation}
	}
	if deploy.Resources.Limits == nil && deploy.Resources.Reservations == nil {
		return nil
	}
	return deploy
}

// CoreRoutingNetwork is the external routing network a plan-bound Core owner
// provides to workload routes.
func CoreRoutingNetwork(coreModuleRef string) (string, error) {
	switch coreModuleRef {
	case "stackkits-basement-core-runtime", "stackkits-basement-core-lite-runtime":
		return "stackkit-basement-core", nil
	case "stackkits-cloud-core-runtime":
		return "stackkit-cloud-core", nil
	case "stackkits-cloud-core-standalone-runtime":
		return "stackkit-cloud-core-standalone", nil
	case "stackkits-cloud-core-joined-runtime":
		return "stackkit-cloud-core-joined", nil
	default:
		return "", fmt.Errorf("route requires a supported plan-bound core owner, got %q", coreModuleRef)
	}
}

// HomeCore reports a Core with separate LAN and remote listeners. A Cloud
// Core's only listener is public and therefore remote.
func HomeCore(coreModuleRef string) bool {
	return coreModuleRef == "stackkits-basement-core-runtime" || coreModuleRef == "stackkits-basement-core-lite-runtime"
}

// appModuleRouteValue derives a route-bound variable value.
func appModuleRouteValue(source string, route AppModuleRoute) (string, error) {
	switch source {
	case "https-root-url", "https-origin", "https-authority":
		if route.Host == "" || route.Protocol != "https" || !route.TLSRequired {
			return "", fmt.Errorf("%s requires a declared HTTPS route", source)
		}
		host := route.Host
		if route.Port != 0 && route.Port != 443 {
			host = net.JoinHostPort(host, strconv.Itoa(route.Port))
		}
		if source == "https-authority" {
			return host, nil
		}
		u := url.URL{Scheme: "https", Host: host}
		if source == "https-root-url" {
			u.Path = strings.TrimRight(route.Path, "/") + "/"
		}
		return u.String(), nil
	case "route-host":
		if route.Host == "" {
			return "", fmt.Errorf("route has no host")
		}
		return route.Host, nil
	default:
		return "", fmt.Errorf("route value source %q is not governed", source)
	}
}

func appModuleKombifySessionEligible(moduleRef string) bool {
	switch moduleRef {
	case "",
		"stackkits-vaultwarden-runtime",
		"stackkits-passbolt-runtime",
		"stackkits-coolify-runtime",
		"stackkits-runtipi-runtime",
		"stackkits-dokploy-runtime",
		"stackkits-komodo-runtime",
		"stackkits-redroid-runtime",
		"stackkits-ntfy-live-runtime":
		return false
	default:
		return true
	}
}

// appModuleRouteLabels renders the Traefik and StackKits route labels of the
// entry component. It covers the generic application route; the own
// application and multi-host companion routes stay with the standalone
// Compose owner until they migrate.
func appModuleRouteLabels(module AppModuleV3, route AppModuleRoute, routingNetwork string, originServed bool) (map[string]string, error) {
	endpoint := module.Route
	router := "stackkit-" + endpoint.ServiceRef
	rule := "PathPrefix(`" + route.Path + "`)"
	if route.Host != "" {
		rule = "Host(`" + route.Host + "`)"
		if route.Path != "" && route.Path != "/" {
			rule += " && PathPrefix(`" + route.Path + "`)"
		}
	}
	entrypoint := "web"
	if route.TLSRequired {
		entrypoint = "websecure"
	}
	labels := map[string]string{
		"traefik.enable":                                                  "true",
		"traefik.docker.network":                                          routingNetwork,
		"traefik.http.routers." + router + ".entrypoints":                 entrypoint,
		"traefik.http.routers." + router + ".rule":                        rule,
		"traefik.http.services." + router + ".loadbalancer.server.port":   strconv.Itoa(endpoint.TargetPort),
		"traefik.http.services." + router + ".loadbalancer.server.scheme": endpoint.UpstreamProtocol,
		"io.stackkit.route.id":                                            route.ID,
		"io.stackkit.route.core-module-ref":                               route.CoreModuleRef,
		"io.stackkit.route.exposure":                                      route.Exposure,
		"io.stackkit.route.protocol":                                      route.Protocol,
		"io.stackkit.route.upstream-protocol":                             endpoint.UpstreamProtocol,
		"io.stackkit.route.health-gate-ref":                               route.HealthGateRef,
		"io.stackkit.route.backend-pool-ref":                              route.BackendPoolRef,
		"io.stackkit.route.path":                                          route.Path,
		"io.stackkit.route.port":                                          strconv.Itoa(route.Port),
		"io.stackkit.route.target-port":                                   strconv.Itoa(endpoint.TargetPort),
		"io.stackkit.route.tls.required":                                  strconv.FormatBool(route.TLSRequired),
		"io.stackkit.route.tls.mode":                                      route.TLSMode,
		"io.stackkit.route.tls.min-version":                               route.TLSMinVersion,
		"io.stackkit.route.tls.profile-ref":                               route.TLSProfileRef,
		"io.stackkit.route.tls.issuer-ref":                                route.TLSIssuerRef,
		"io.stackkit.route.tls.owner-capability-ref":                      route.TLSOwnerCapabilityRef,
	}
	if route.TLSRequired {
		labels["traefik.http.routers."+router+".tls"] = "true"
		if route.TLSIssuerRef != "" && !originServed {
			labels["traefik.http.routers."+router+".tls.certresolver"] = "stackkits"
		}
	}
	if !HomeCore(route.CoreModuleRef) {
		labels["traefik.http.routers."+router+".middlewares"] = "stackkit-access-gate-remote@docker"
	} else {
		if endpoint.IngressAuth == "forward-auth" {
			labels["traefik.http.routers."+router+".middlewares"] = "stackkit-access-gate-lan@docker,stackkit-forward-auth@docker"
			if route.Host != "" && endpoint.RequiredPrivilege == "user" && appModuleKombifySessionEligible(module.ModuleRef) {
				kombifyRouter := router + "-kombify-session"
				labels["traefik.http.routers."+kombifyRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+kombifyRouter+".rule"] = rule + " && HeaderRegexp(`Cookie`,`(?:^|;\\s*)__Host-stackkit-kombify-session\\x3d`)"
				labels["traefik.http.routers."+kombifyRouter+".priority"] = "1400"
				labels["traefik.http.routers."+kombifyRouter+".middlewares"] = "stackkit-access-gate-lan-session@docker"
				labels["traefik.http.routers."+kombifyRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+kombifyRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+kombifyRouter+".tls.certresolver"] = "stackkits"
					}
				}
			}
			if route.Host != "" && module.ModuleRef == "stackkits-vaultwarden-runtime" {
				appOIDCRouter := router + "-app-oidc"
				labels["traefik.http.routers."+appOIDCRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+appOIDCRouter+".rule"] = rule + " && HeaderRegexp(`Stackkit-App-OIDC`,`.+`)"
				labels["traefik.http.routers."+appOIDCRouter+".priority"] = "1500"
				labels["traefik.http.routers."+appOIDCRouter+".middlewares"] = "stackkit-access-gate-lan@docker"
				labels["traefik.http.routers."+appOIDCRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+appOIDCRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+appOIDCRouter+".tls.certresolver"] = "stackkits"
					}
				}
			}
		}
		if route.Host != "" && (route.Exposure == "remote-private" || route.Exposure == "public") {
			remote := router + "-remote"
			labels[appModuleRemoteListener] = "true"
			labels["traefik.http.routers."+remote+".entrypoints"] = "remote"
			labels["traefik.http.routers."+remote+".rule"] = rule
			labels["traefik.http.routers."+remote+".service"] = router
		}
	}
	if module.ModuleRef == EntePhotosModuleRef {
		origins, err := enteorigins.ValidateRoute(enteorigins.RouteInput{
			Host:        route.Host,
			Path:        route.Path,
			Port:        route.Port,
			Protocol:    route.Protocol,
			Exposure:    route.Exposure,
			IngressAuth: endpoint.IngressAuth,
			TLSRequired: route.TLSRequired,
			TLSMode:     route.TLSMode,
		})
		if err != nil {
			return nil, fmt.Errorf("Ente Photos route labels: %w", err)
		}
		for _, companion := range origins.Siblings() {
			subRouter := router + "-" + companion.Suffix
			subRule := "Host(`" + companion.Host + "`)"
			labels["traefik.http.routers."+subRouter+".entrypoints"] = entrypoint
			labels["traefik.http.routers."+subRouter+".rule"] = subRule
			labels["traefik.http.routers."+subRouter+".service"] = router
			if route.TLSRequired {
				labels["traefik.http.routers."+subRouter+".tls"] = "true"
				if route.TLSIssuerRef != "" && !originServed {
					labels["traefik.http.routers."+subRouter+".tls.certresolver"] = "stackkits"
				}
			}
			if !HomeCore(route.CoreModuleRef) {
				labels["traefik.http.routers."+subRouter+".middlewares"] = "stackkit-access-gate-remote@docker"
			} else if route.Exposure == "remote-private" {
				subRemote := subRouter + "-remote"
				labels["traefik.http.routers."+subRemote+".entrypoints"] = "remote"
				labels["traefik.http.routers."+subRemote+".rule"] = subRule
				labels["traefik.http.routers."+subRemote+".service"] = router
			}
		}
	} else if len(endpoint.CompanionSubdomains) > 0 && route.Host != "" {
		prefix, rest, hasDot := strings.Cut(route.Host, ".")
		if hasDot && prefix != "" && rest != "" {
			for _, suffix := range endpoint.CompanionSubdomains {
				subHost := prefix + "-" + suffix + "." + rest
				subRouter := router + "-" + suffix
				subRule := "Host(`" + subHost + "`)"
				labels["traefik.http.routers."+subRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+subRouter+".rule"] = subRule
				labels["traefik.http.routers."+subRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+subRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+subRouter+".tls.certresolver"] = "stackkits"
					}
				}
				if !HomeCore(route.CoreModuleRef) {
					labels["traefik.http.routers."+subRouter+".middlewares"] = "stackkit-access-gate-remote@docker"
				} else if route.Exposure == "remote-private" || route.Exposure == "public" {
					subRemote := subRouter + "-remote"
					labels["traefik.http.routers."+subRemote+".entrypoints"] = "remote"
					labels["traefik.http.routers."+subRemote+".rule"] = subRule
					labels["traefik.http.routers."+subRemote+".service"] = router
				}
			}
		}
	}
	return labels, nil
}

func composeLiteral(value string) string { return strings.ReplaceAll(value, "$", "$$") }

func composeLiteralArguments(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	result := make([]string, len(values))
	for i, value := range values {
		result[i] = composeLiteral(value)
	}
	return result
}

func governedAppModuleV3SharedVolume(moduleRef, componentID string, volume AppModuleV3Volume) bool {
	if volume.SharedFrom == nil {
		return false
	}
	if moduleRef == "stackkits-home-assistant-runtime" &&
		(componentID == "home-assistant" || componentID == HomeAssistantMatterSocketInitID) &&
		volume.ID == HomeAssistantMatterSocketVolumeID &&
		volume.Target == HomeAssistantMatterSocketDir &&
		volume.Class == "cache" &&
		!volume.Backup &&
		!volume.ReadOnly &&
		volume.SharedFrom.ComponentRef == HomeAssistantMatterComponentID &&
		volume.SharedFrom.VolumeRef == HomeAssistantMatterSocketVolumeID {
		return true
	}
	return moduleRef == "stackkits-home-assistant-runtime" &&
		componentID == HomeAssistantHomeKitComponentID &&
		volume.ID == HomeAssistantHomeKitSocketVolumeID &&
		volume.Target == HomeAssistantHomeKitSocketDir &&
		volume.Class == "cache" &&
		!volume.Backup &&
		!volume.ReadOnly &&
		volume.SharedFrom.ComponentRef == "home-assistant" &&
		volume.SharedFrom.VolumeRef == HomeAssistantHomeKitSocketVolumeID
}

func volumeOwnsPath(volumes []AppModuleV3Volume, path string) bool {
	for _, volume := range volumes {
		prefix := strings.TrimSuffix(volume.Target, "/")
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}
