package engine

import (
	"github.com/kombifyio/stackkits/internal/enteorigins"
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
