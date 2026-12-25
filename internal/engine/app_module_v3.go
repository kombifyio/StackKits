package engine

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/load"
	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/enteorigins"
	"github.com/kombifyio/stackkits/internal/originca"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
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
	// ServicePort is the TCP port of an entry a health command observes; the
	// node binds it on loopback only.
	ServicePort int `json:"servicePort,omitempty"`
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
	// OwnerSource names the owner-custodied host source the plan may bind here
	// read-only instead of the named volume ("media-library").
	OwnerSource string `json:"ownerSource,omitempty"`
	// SelfPath also mounts the volume at its own host path in every component
	// that mounts it; the node adapter binds it.
	SelfPath bool `json:"selfPath,omitempty"`
}

// AppModuleV3OwnerSourceMediaLibrary is the owner's media library.
const AppModuleV3OwnerSourceMediaLibrary = "media-library"

// AppModuleV3Companion is the wiring of a component to one selected add-on
// workload of the same node. SecretEnvironment names the add-on's own custody
// slots; TrustedAuthorities are the internal hosts the add-on calls this
// application by.
type AppModuleV3Companion struct {
	WorkloadRef        string            `json:"workloadRef"`
	AlternativeRef     string            `json:"alternativeRef"`
	Environment        map[string]string `json:"environment"`
	SecretEnvironment  map[string]string `json:"secretEnvironment"`
	TrustedAuthorities []string          `json:"trustedAuthorities"`
}

// AppModuleV3CommandOption appends arguments to the command unless the owner
// enabled the setting or, with UnlessAccelerated, selected a GPU profile.
type AppModuleV3CommandOption struct {
	Arguments         []string `json:"arguments"`
	UnlessSetting     string   `json:"unlessSetting,omitempty"`
	UnlessAccelerated bool     `json:"unlessAccelerated,omitempty"`
}

// AppModuleV3SettingVariant is what one value of an owner setting changes in a
// component. An empty Value matches every value the owner set; Default marks
// the variant of an unset setting.
type AppModuleV3SettingVariant struct {
	SettingRef        string            `json:"settingRef"`
	Value             string            `json:"value,omitempty"`
	Default           bool              `json:"default,omitempty"`
	Arguments         []string          `json:"arguments,omitempty"`
	Environment       map[string]string `json:"environment,omitempty"`
	ValueEnvironment  string            `json:"valueEnvironment,omitempty"`
	SecretEnvironment map[string]string `json:"secretEnvironment,omitempty"`
	Egress            bool              `json:"egress,omitempty"`
}

// AppModuleV3OfflineModel is the import command of a Full Local run and the
// target of the read-only model directory it imports.
type AppModuleV3OfflineModel struct {
	Command []string `json:"command"`
	Target  string   `json:"target"`
}

// AppModuleV3AcceleratorProfile is the GPU grant of one selectable
// accelerator profile and the image variant it runs, if any.
type AppModuleV3AcceleratorProfile struct {
	Access string            `json:"access"`
	Image  *AppModuleV3Image `json:"image,omitempty"`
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
	// Encoding is the form the image reads: a bcrypt verifier
	// ("bcrypt-base64") or the value under Key in a YAML file ("yaml"), which
	// PathEnvironment then references. Empty is the value itself.
	Encoding string `json:"encoding,omitempty"`
	Key      string `json:"key,omitempty"`
}

// PathValue is what PathEnvironment carries.
func (f AppModuleV3SecretFile) PathValue() string {
	if f.Encoding == "yaml" {
		return "!" + f.Target + " " + f.Key
	}
	return f.Target
}

// AppModuleV3Accelerator is one GPU grant.
type AppModuleV3Accelerator struct {
	Access     string `json:"access"`
	ProfileRef string `json:"profileRef"`
}

// AppModuleV3Traits are the governed trait families.
type AppModuleV3Traits struct {
	HostNetwork  bool `json:"hostNetwork,omitempty"`
	LANListeners []struct {
		Port       int    `json:"port"`
		Protocol   string `json:"protocol"`
		SettingRef string `json:"settingRef,omitempty"`
	} `json:"lanListeners,omitempty"`
	PublishedPorts []struct {
		HostPort      int    `json:"hostPort"`
		ContainerPort int    `json:"containerPort"`
		Protocol      string `json:"protocol"`
		HostIP        string `json:"hostIP,omitempty"`
	} `json:"publishedPorts,omitempty"`
	DevicePassthrough []struct {
		Target     string `json:"target"`
		SettingRef string `json:"settingRef"`
	} `json:"devicePassthrough,omitempty"`
	Accelerator *AppModuleV3Accelerator `json:"accelerator,omitempty"`
	// AcceleratorProfiles are the selectable grants; none is the CPU run.
	AcceleratorProfiles map[string]AppModuleV3AcceleratorProfile `json:"acceleratorProfiles,omitempty"`
	SandboxRuntime      *struct {
		Runtime      string            `json:"runtime"`
		CompanionEnv map[string]string `json:"companionEnv,omitempty"`
	} `json:"sandboxRuntime,omitempty"`
	HostKernelCapabilities []string `json:"hostKernelCapabilities,omitempty"`
	PeerNetworks           []struct {
		WorkloadRef string `json:"workloadRef"`
		NetworkRef  string `json:"networkRef"`
		SettingRef  string `json:"settingRef,omitempty"`
	} `json:"peerNetworks,omitempty"`
	BundledPlugin *struct {
		Kind      string            `json:"kind"`
		Version   string            `json:"version"`
		SHA256    string            `json:"sha256"`
		Artifacts map[string]string `json:"artifacts,omitempty"`
	} `json:"bundledPlugin,omitempty"`
	ACMETLSALPNPort      int  `json:"acmeTLSALPNPort,omitempty"`
	RouteHostLoopback    bool `json:"routeHostLoopback,omitempty"`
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
	ID               string                     `json:"id"`
	Role             string                     `json:"role"`
	Lifecycle        string                     `json:"lifecycle"`
	HealthFailure    string                     `json:"healthFailure"`
	EnabledBySetting string                     `json:"enabledBySetting,omitempty"`
	Image            AppModuleV3Image           `json:"image"`
	PullPolicy       string                     `json:"pullPolicy,omitempty"`
	Restart          string                     `json:"restart,omitempty"`
	Runtime          string                     `json:"runtime,omitempty"`
	Command          []string                   `json:"command,omitempty"`
	CommandOptions   []AppModuleV3CommandOption `json:"commandOptions,omitempty"`
	// SettingVariants change the component by the value of an owner setting;
	// OfflineModel replaces the command of a Full Local run.
	SettingVariants      []AppModuleV3SettingVariant `json:"settingVariants,omitempty"`
	OfflineModel         *AppModuleV3OfflineModel    `json:"offlineModel,omitempty"`
	Entrypoint           []string                    `json:"entrypoint,omitempty"`
	Init                 *bool                       `json:"init,omitempty"`
	StopSignal           string                      `json:"stopSignal,omitempty"`
	DependsOn            []string                    `json:"dependsOn"`
	DependsOnConditions  map[string]string           `json:"dependsOnConditions,omitempty"`
	Environment          map[string]string           `json:"environment"`
	SecretEnvironment    map[string]string           `json:"secretEnvironment"`
	EnvironmentFromRoute map[string]string           `json:"environmentFromRoute,omitempty"`
	// OwnerEnvironment maps a variable to a field of the owner's identity
	// ("email"), which the node adapter binds from custody at Apply.
	OwnerEnvironment map[string]string `json:"ownerEnvironment,omitempty"`
	// SettingEnvironment names the variables whose values the plan computed
	// from the owner's settings.
	SettingEnvironment []string `json:"settingEnvironment,omitempty"`
	// RestoreActivationEnvironment names variables that are "true" only when
	// restore activation created the container.
	RestoreActivationEnvironment []string                `json:"restoreActivationEnvironment,omitempty"`
	Companions                   []AppModuleV3Companion  `json:"companions,omitempty"`
	SecretFiles                  []AppModuleV3SecretFile `json:"secretFiles"`
	Volumes                      []AppModuleV3Volume     `json:"volumes"`
	Networks                     []string                `json:"networks"`
	Egress                       bool                    `json:"egress"`
	Health                       AppModuleV3Health       `json:"health"`
	Resources                    *AppModuleV3Resources   `json:"resources,omitempty"`
	// ResourcesFromComputeProfile takes the ceiling from the plan's selected
	// compute profile; Resources then states the default profile's.
	ResourcesFromComputeProfile bool                 `json:"resourcesFromComputeProfile,omitempty"`
	Security                    *AppModuleV3Security `json:"security,omitempty"`
	Logging                     *AppModuleV3Logging  `json:"logging,omitempty"`
	DNS                         []string             `json:"dns,omitempty"`
	ExtraHosts                  []string             `json:"extraHosts,omitempty"`
	MACAddress                  string               `json:"macAddress,omitempty"`
	Labels                      map[string]string    `json:"labels"`
	Traits                      AppModuleV3Traits    `json:"traits"`
}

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
		{TraitPeerNetworks, len(traits.PeerNetworks) != 0},
		{TraitBundledPlugin, traits.BundledPlugin != nil},
		{TraitACMETLSALPN, traits.ACMETLSALPNPort != 0},
		{TraitRouteHostLoopback, traits.RouteHostLoopback},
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

func validateAppModuleV3SettingVariants(module AppModuleV3, component AppModuleV3Component, path string) error {
	values, defaults := map[string][]string{}, map[string]bool{}
	for _, variant := range component.SettingVariants {
		// An empty value answers every value, so it stands alone.
		earlier := values[variant.SettingRef]
		if slices.Contains(earlier, variant.Value) || slices.Contains(earlier, "") || variant.Value == "" && (len(earlier) != 0 || variant.Default) ||
			variant.Default && defaults[variant.SettingRef] {
			return fail(ErrInvalidModule, path, "setting %q has two answers for one value or an ambiguous default", variant.SettingRef)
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
	// AdditionalHosts are the service's non-primary addresses
	// (#ServiceRouteAddressV1); each joins the primary host rule.
	AdditionalHosts []string
	// LANGateSession routes the LAN listener through the Access Gate alone
	// (#ResolvedServiceRouteV2.lanSignIn).
	LANGateSession bool
	// LANForwardAuthMiddleware is the owned zone's own TinyAuth middleware
	// (#ResolvedServiceRouteV2.lanSignInZone); empty for the primary zone.
	LANForwardAuthMiddleware string
	// Embed lets kombify.io dashboards frame the application
	// (catalog presentation `embed: "allowed"`).
	Embed bool
}

// ApplicationEmbedFrameAncestors is the Content-Security-Policy a route of an
// embeddable application answers with: only the application itself and
// kombify.io dashboards may frame it.
const ApplicationEmbedFrameAncestors = "frame-ancestors 'self' https://kombify.io https://*.kombify.io"

// AppModuleRenderContext is the plan-bound input of one render. It carries
// no workspace path and no secret material.
type AppModuleRenderContext struct {
	NodeRef string
	Route   *AppModuleRoute
	// EntryImage is the plan's admitted entry release override; nil runs the
	// declared pin.
	EntryImage *AppModuleV3Image
	// CompanionImages are the plan's admitted later versions of companion
	// databases and caches by component. Every other component keeps its
	// declaration.
	CompanionImages map[string]AppModuleV3Image
	// EnabledSettings are the owner-enabled workload settings (LAN rights,
	// device passthrough, notify).
	EnabledSettings map[string]bool
	// Settings are the values of the owner's settings that select a declared
	// variant; an absent one runs the declared default.
	Settings map[string]string
	// OfflineModels are the host directories of the offline bundle's models by
	// component. With one the workload runs Full Local: nothing keeps egress.
	OfflineModels map[string]string
	// Companions are the selected add-on workloads of this node, by workload
	// and alternative.
	Companions []AppModuleCompanion
	// AcceleratorProfile is the selected GPU profile; empty is the CPU run.
	AcceleratorProfile string
	// SettingEnvironment are the values the plan computed from the owner's
	// settings, by component and variable.
	SettingEnvironment map[string]map[string]string
	// ProfileResources are the selected compute profile's ceilings by component.
	ProfileResources map[string]AppModuleV3Resources
	// DevicePaths are the owner-chosen host devices by setting; OwnerSources
	// are the owner-custodied host directories by source name.
	DevicePaths, OwnerSources map[string]string
	// HomeKitBridgeIP is the opt-in private RFC 1918 IPv4 address for Home
	// Assistant's private HomeKit Bridge companion (homekit-bridge-lan).
	HomeKitBridgeIP string
	// OriginServed is the host fact that a delivered origin or public-names
	// certificate already covers the route host (no ACME resolver label).
	OriginServed bool
}

// AppModuleCompanion identifies one selected add-on workload.
type AppModuleCompanion struct {
	WorkloadRef    string
	AlternativeRef string
}

// RestoreActivationComposeVariable is the Compose interpolation variable that
// restore activation sets to "true" when it starts a restored workload. Every
// other start leaves it false.
const RestoreActivationComposeVariable = "STACKKIT_RESTORE_ACTIVATION"

// AppModuleCompanionSecretSlot is the workload secret slot that carries an
// add-on's secret; it names the add-on so it never collides with the
// application's own slots.
func AppModuleCompanionSecretSlot(workloadRef, slot string) string { return workloadRef + "-" + slot }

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
	companionsApplied := 0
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
		component, trustedAuthorities = appModuleWithCompanions(component, ctx.Companions)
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
			value, err := appModuleRouteValue(source, *ctx.Route, trustedAuthorities...)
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

// appModuleWithSettings applies the variant each of the owner's settings
// selects. A value no variant answers is refused. The declaration stays
// untouched.
func appModuleWithSettings(component AppModuleV3Component, settings map[string]string) (AppModuleV3Component, error) {
	if len(component.SettingVariants) == 0 {
		return component, nil
	}
	environment, secrets := maps.Clone(component.Environment), maps.Clone(component.SecretEnvironment)
	command, answered := slices.Clone(component.Command), map[string]bool{}
	for _, variant := range component.SettingVariants {
		if value := settings[variant.SettingRef]; value != "" {
			matches := variant.Value == "" || variant.Value == value
			answered[variant.SettingRef] = answered[variant.SettingRef] || matches
			if !matches {
				continue
			}
		} else if !variant.Default {
			continue
		}
		command = append(command, variant.Arguments...)
		maps.Copy(environment, variant.Environment)
		if variant.ValueEnvironment != "" {
			environment[variant.ValueEnvironment] = settings[variant.SettingRef]
		}
		maps.Copy(secrets, variant.SecretEnvironment)
		component.Egress = component.Egress || variant.Egress
	}
	for setting, matched := range answered {
		if !matched {
			return component, fmt.Errorf("setting %q has no declared variant for the owner's value", setting)
		}
	}
	component.Command, component.Environment, component.SecretEnvironment = command, environment, secrets
	return component, nil
}

// appModuleWithCompanions adds the wiring of every selected companion to a
// component and returns the internal hosts the companions call it by. The
// declaration stays untouched.
func appModuleWithCompanions(component AppModuleV3Component, selected []AppModuleCompanion) (AppModuleV3Component, []string) {
	var authorities []string
	environment, secrets := maps.Clone(component.Environment), maps.Clone(component.SecretEnvironment)
	for _, companion := range component.Companions {
		if !slices.Contains(selected, AppModuleCompanion{WorkloadRef: companion.WorkloadRef, AlternativeRef: companion.AlternativeRef}) {
			continue
		}
		for name, value := range companion.Environment {
			environment[name] = value
		}
		for name, slot := range companion.SecretEnvironment {
			secrets[name] = AppModuleCompanionSecretSlot(companion.WorkloadRef, slot)
		}
		authorities = append(authorities, companion.TrustedAuthorities...)
	}
	component.Environment, component.SecretEnvironment = environment, secrets
	return component, authorities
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
	case "stackkits-basement-core-lite-runtime":
		return "stackkit-basement-core", nil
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
	return coreModuleRef == "stackkits-basement-core-lite-runtime"
}

// appModuleRouteValue derives a route-bound variable value. A source is
// "https-root-url" (origin, path and a trailing slash), "https-base-url" (the
// same without that slash), "https-base-url-list" (the base URL as a JSON
// list), "https-origin" and "https-authority" (host and
// non-default port), "https-trusted-origins" (the base URL, then the origin of
// every additional address, comma-separated), "https-trusted-authorities" (the
// authority of every address, then the internal companion hosts,
// space-separated), "route-host", or "https-companion-origin/<subdomain>" and
// "companion-host/<subdomain>" of a declared companion subdomain.
func appModuleRouteValue(source string, route AppModuleRoute, companionHosts ...string) (string, error) {
	kind, subdomain, _ := strings.Cut(source, "/")
	switch kind {
	case "https-base-url-list":
		value, err := appModuleRouteValue("https-base-url", route)
		if err != nil {
			return "", err
		}
		return `["` + value + `"]`, nil
	case "https-trusted-origins", "https-trusted-authorities":
		primary := "https-base-url"
		if kind == "https-trusted-authorities" {
			primary = "https-authority"
		}
		value, err := appModuleRouteValue(primary, route)
		if err != nil {
			return "", err
		}
		values := []string{value}
		for _, host := range route.AdditionalHosts {
			address := route
			address.Host, address.Path = host, ""
			if value, err = appModuleRouteValue(primary, address); err != nil {
				return "", err
			}
			values = append(values, value)
		}
		if kind == "https-trusted-authorities" {
			return strings.Join(append(values, companionHosts...), " "), nil
		}
		return strings.Join(values, ","), nil
	case "https-companion-origin", "companion-host":
		origins, err := enteorigins.DeriveHosts(route.Host)
		if err != nil {
			return "", err
		}
		for _, sibling := range origins.Siblings() {
			if sibling.Suffix != subdomain {
				continue
			}
			if kind == "companion-host" {
				return sibling.Host, nil
			}
			return "https://" + sibling.Host, nil
		}
		return "", fmt.Errorf("companion subdomain %q is not governed", subdomain)
	case "https-root-url", "https-base-url", "https-origin", "https-authority":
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
		if source == "https-base-url" {
			u.Path = strings.TrimRight(route.Path, "/")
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
func appModuleHostRule(hosts []string, path string) string {
	if len(hosts) == 0 {
		return "PathPrefix(`" + path + "`)"
	}
	rule := "Host(`" + hosts[0] + "`)"
	if len(hosts) > 1 {
		for _, host := range hosts[1:] {
			rule += " || Host(`" + host + "`)"
		}
		rule = "(" + rule + ")"
	}
	if path != "" && path != "/" {
		rule += " && PathPrefix(`" + path + "`)"
	}
	return rule
}

func appModuleRouteLabels(module AppModuleV3, route AppModuleRoute, routingNetwork string, originServed bool) (map[string]string, error) {
	endpoint := module.Route
	router := "stackkit-" + endpoint.ServiceRef
	var primaryHosts, acmeAdditionalHosts []string
	if route.Host != "" {
		primaryHosts = append(primaryHosts, route.Host)
		splitACME := !HomeCore(route.CoreModuleRef) && route.TLSRequired && route.TLSIssuerRef != "" &&
			originServed && originca.ManagedHost(route.Host)
		for _, host := range route.AdditionalHosts {
			if splitACME && !originca.ManagedHost(host) {
				acmeAdditionalHosts = append(acmeAdditionalHosts, host)
				continue
			}
			primaryHosts = append(primaryHosts, host)
		}
	}
	rule := appModuleHostRule(primaryHosts, route.Path)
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
		if len(acmeAdditionalHosts) != 0 {
			acmeRouter := router + "-acme"
			labels["traefik.http.routers."+acmeRouter+".entrypoints"] = entrypoint
			labels["traefik.http.routers."+acmeRouter+".rule"] = appModuleHostRule(acmeAdditionalHosts, route.Path)
			labels["traefik.http.routers."+acmeRouter+".tls"] = "true"
			labels["traefik.http.routers."+acmeRouter+".tls.certresolver"] = "stackkits"
			labels["traefik.http.routers."+acmeRouter+".middlewares"] = "stackkit-access-gate-remote@docker"
			labels["traefik.http.routers."+acmeRouter+".service"] = router
		}
	} else {
		if endpoint.IngressAuth == "forward-auth" && route.LANGateSession {
			labels["traefik.http.routers."+router+".middlewares"] = "stackkit-access-gate-lan@docker"
		} else if endpoint.IngressAuth == "forward-auth" {
			forwardAuth := "stackkit-forward-auth@docker"
			if route.LANForwardAuthMiddleware != "" {
				forwardAuth = route.LANForwardAuthMiddleware
			}
			labels["traefik.http.routers."+router+".middlewares"] = "stackkit-access-gate-lan@docker," + forwardAuth
			// The gate behind this router admits user routes only, so the
			// router renders for every privilege, as production does.
			if route.Host != "" && appModuleKombifySessionEligible(module.ModuleRef) {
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
			// CI token exchange, token-authenticated API and Git smart HTTP
			// reach the forge through the LAN Access Gate without the
			// interactive sign-in.
			if route.Host != "" && (module.ModuleRef == "stackkits-gitea-runtime" || module.ModuleRef == "stackkits-forgejo-runtime") {
				forgeAPIRouter := router + "-forge-api"
				labels["traefik.http.routers."+forgeAPIRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+forgeAPIRouter+".rule"] = rule + " && ((Method(`POST`) && Path(`/login/oauth/access_token`)) || (HeaderRegexp(`Authorization`,`.+`) && (PathPrefix(`/api/v1/`) || PathRegexp(`/info/refs$`) || PathRegexp(`/git-upload-pack$`))))"
				labels["traefik.http.routers."+forgeAPIRouter+".priority"] = "1500"
				labels["traefik.http.routers."+forgeAPIRouter+".middlewares"] = "stackkit-access-gate-lan@docker"
				labels["traefik.http.routers."+forgeAPIRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+forgeAPIRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+forgeAPIRouter+".tls.certresolver"] = "stackkits"
					}
				}
			}
			// Signed forge webhooks reach the CI server the same way.
			if route.Host != "" && module.ModuleRef == "stackkits-woodpecker-runtime" {
				webhookRouter := router + "-webhook"
				labels["traefik.http.routers."+webhookRouter+".entrypoints"] = entrypoint
				labels["traefik.http.routers."+webhookRouter+".rule"] = rule + " && Method(`POST`) && Path(`/api/hook`)"
				labels["traefik.http.routers."+webhookRouter+".priority"] = "1500"
				labels["traefik.http.routers."+webhookRouter+".middlewares"] = "stackkit-access-gate-lan@docker"
				labels["traefik.http.routers."+webhookRouter+".service"] = router
				if route.TLSRequired {
					labels["traefik.http.routers."+webhookRouter+".tls"] = "true"
					if route.TLSIssuerRef != "" && !originServed {
						labels["traefik.http.routers."+webhookRouter+".tls.certresolver"] = "stackkits"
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
	accessgatetable.AddAppAddressRouters(labels, module.ModuleRef, router)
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
	accessgatetable.AddFirstPageRouters(labels, module.ModuleRef)
	if accessgatetable.ApplicationToolPage(module.ModuleRef) {
		appModuleResponseHeaderLabels(labels, router, "tool-frame", map[string]string{
			"X-Frame-Options": accessgatetable.ApplicationToolFrameOptions,
		})
	} else if route.Embed {
		appModuleResponseHeaderLabels(labels, router, "embed", map[string]string{
			"Content-Security-Policy": ApplicationEmbedFrameAncestors, "X-Frame-Options": "",
		})
	}
	return labels, nil
}

// appModuleResponseHeaderLabels sets response headers on every router of the
// route: the kombify.io frame policy of an embeddable application, or the frame
// refusal of an administrator tool. The headers middleware runs after the
// Access Gate and TinyAuth.
func appModuleResponseHeaderLabels(labels map[string]string, router, name string, headers map[string]string) {
	middleware := router + "-" + name
	for header, value := range headers {
		labels["traefik.http.middlewares."+middleware+".headers.customresponseheaders."+header] = value
	}
	routers := make([]string, 0, 4)
	for key := range labels {
		if name, found := strings.CutPrefix(key, "traefik.http.routers."); found {
			if name, found = strings.CutSuffix(name, ".rule"); found {
				routers = append(routers, name)
			}
		}
	}
	for _, name := range routers {
		key := "traefik.http.routers." + name + ".middlewares"
		if chain := labels[key]; chain != "" {
			labels[key] = chain + "," + middleware + "@docker"
		} else {
			labels[key] = middleware + "@docker"
		}
	}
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
	if slices.Contains(gameNodeSharedVolumes[moduleRef][componentID], volume.SharedFrom.ComponentRef+"/"+volume.SharedFrom.VolumeRef) {
		return !volume.ReadOnly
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
	if moduleRef == "stackkits-home-assistant-runtime" &&
		componentID == HomeAssistantLANDiscoveryComponentID &&
		volume.ID == HomeAssistantLANDiscoverySocketVolumeID &&
		volume.Target == HomeAssistantLANDiscoverySocketDir &&
		volume.Class == "cache" &&
		!volume.Backup &&
		!volume.ReadOnly &&
		volume.SharedFrom.ComponentRef == "home-assistant" &&
		volume.SharedFrom.VolumeRef == HomeAssistantLANDiscoverySocketVolumeID {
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
