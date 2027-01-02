package usecasecatalog

import (
	"encoding/json"
	"slices"
)

const (
	UseCaseSchema       = "stackkits-use-case-catalog/v1"
	EvidenceSchema      = "stackkits-use-case-evidence/v1"
	CompatibilitySchema = "stackkits-compatibility/v1"
)

type Component struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
	Kind string `json:"kind"`
	// Realization is derived for alternative components only: "install" when
	// the use case's Architecture v2 workload admits the alternative, so the
	// pinned release can install it; "recorded" when the choice is kept as the
	// owner's target preference for a later release. Never authored.
	Realization string `json:"realization,omitempty"`
}

type UseCaseLoad struct {
	Residency string `json:"residency"`
	Baseline  string `json:"baseline"`
	Burst     string `json:"burst"`
}

// UseCaseComputeTierFit is the Unifier-readable surface of one package on one
// install.computeTier graph. Apply does not read it.
type UseCaseComputeTierFit struct {
	Included   bool         `json:"included"`
	Functions  []string     `json:"functions,omitempty"`
	Load       *UseCaseLoad `json:"load,omitempty"`
	ModuleSlug string       `json:"moduleSlug,omitempty"`
	Reason     string       `json:"reason,omitempty"`
	Notes      []string     `json:"notes,omitempty"`
}

// SettingOption is one choice of a choice-kind setting.
type SettingOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Note string `json:"note,omitempty"`
	// Realization overrides the setting's realization for this option.
	Realization string `json:"realization,omitempty"`
	// MinMemoryGB is the server memory this option needs to run well.
	MinMemoryGB int `json:"minMemoryGb,omitempty"`
	// NeedsAccelerator marks an option that needs a GPU in practice.
	NeedsAccelerator bool `json:"needsAccelerator,omitempty"`
}

// Setting is a decision an operator makes about a use case before install;
// the projection of foundation.#UseCaseSetting. `Default` is a string for
// choice and text settings and a bool for toggles, exactly as declared.
type Setting struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Kind        string          `json:"kind"`
	Group       string          `json:"group"`
	Depth       string          `json:"depth"`
	Help        string          `json:"help,omitempty"`
	Options     []SettingOption `json:"options,omitempty"`
	Default     any             `json:"default"`
	Placeholder string          `json:"placeholder,omitempty"`
	Realization string          `json:"realization"`
	// WorkloadRef names the Architecture v2 application workload a toggle
	// selects in the StackSpec when it is on; such a setting installs.
	WorkloadRef string `json:"workloadRef,omitempty"`
	// AcceleratorProfileOf names the Architecture v2 module whose accelerator
	// profile a non-default option selects; the default option selects none.
	AcceleratorProfileOf string `json:"acceleratorProfileOf,omitempty"`
}

// CapabilityOption is one tool that can realize a capability module; the
// projection of foundation.#UseCaseCapabilityOption. An installing option
// names the Architecture v2 workload alternative that realizes it; a recorded
// option is planned and refused by authoring.
type CapabilityOption struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Note        string `json:"note,omitempty"`
	Realization string `json:"realization"`
	// Pending names what a recorded option waits for; authoring repeats it
	// in the refusal so the owner learns the exact blocker.
	Pending        string `json:"pending,omitempty"`
	WorkloadRef    string `json:"workloadRef,omitempty"`
	AlternativeRef string `json:"alternativeRef,omitempty"`
	// AlternativeRefs lists every alternative of WorkloadRef that installs
	// this tool; AlternativeRef is the one used unless another capability of
	// the use case decides the workload. Empty means only AlternativeRef.
	AlternativeRefs []string `json:"alternativeRefs,omitempty"`
}

// InstallsWith reports whether the option's tool is part of the named
// alternative of its workload.
func (o CapabilityOption) InstallsWith(alternativeRef string) bool {
	return o.AlternativeRef == alternativeRef || slices.Contains(o.AlternativeRefs, alternativeRef)
}

// Capability is an independently selectable capability module of a use case;
// the projection of foundation.#UseCaseCapabilityModule.
type Capability struct {
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	Help                string            `json:"help,omitempty"`
	Required            bool              `json:"required"`
	EnabledByDefault    bool              `json:"enabledByDefault"`
	Requires            []string          `json:"requires"`
	RequiresAccelerator bool              `json:"requiresAccelerator"`
	Default             CapabilityOption  `json:"default"`
	Alternative         *CapabilityOption `json:"alternative,omitempty"`
}

// Options returns the default and, when declared, the alternative.
func (c Capability) Options() []CapabilityOption {
	if c.Alternative == nil {
		return []CapabilityOption{c.Default}
	}
	return []CapabilityOption{c.Default, *c.Alternative}
}

// Bundle groups capability modules of a use case under one customer-facing
// choice; the projection of foundation.#UseCaseBundle. Turning a bundle on
// selects Defaults through the ordinary capability authoring.
type Bundle struct {
	ID                    string   `json:"id"`
	Name                  string   `json:"name"`
	Help                  string   `json:"help,omitempty"`
	Examples              []string `json:"examples,omitempty"`
	Capabilities          []string `json:"capabilities"`
	Defaults              []string `json:"defaults"`
	Required              bool     `json:"required"`
	EnabledByDefault      bool     `json:"enabledByDefault"`
	Advanced              bool     `json:"advanced"`
	RecommendsAccelerator bool     `json:"recommendsAccelerator"`
	RequiresSandbox       bool     `json:"requiresSandbox"`
}

// Copy is customer copy in both product languages; the projection of
// foundation.#UseCaseCopy. Consumers show the page locale's text and fall
// back to En.
type Copy struct {
	De string `json:"de"`
	En string `json:"en"`
}

// Template is a ready-made start for one use case; the projection of
// foundation.#UseCaseTemplate. It only sets start values: the backend
// alternative, some declared settings and the preselected first steps.
type Template struct {
	ID          string         `json:"id"`
	Label       Copy           `json:"label"`
	Summary     Copy           `json:"summary"`
	Alternative string         `json:"alternative"`
	Settings    map[string]any `json:"settings,omitempty"`
	FirstSteps  []string       `json:"firstSteps,omitempty"`
	Recommended bool           `json:"recommended,omitempty"`
}

// FirstStep is one task right after the rollout that gets a use case into
// real use; the projection of foundation.#UseCaseFirstStep. Kind is a closed
// vocabulary, Completion names the derived predicate that ticks it off.
type FirstStep struct {
	ID           string   `json:"id"`
	Kind         string   `json:"kind"`
	Label        Copy     `json:"label"`
	Summary      Copy     `json:"summary"`
	Alternatives []string `json:"alternatives"`
	Agent        bool     `json:"agent"`
	Optional     bool     `json:"optional"`
	Completion   string   `json:"completion"`
	Source       string   `json:"source,omitempty"`
}

// MainUseCase is the owner-accepted main use case a catalog entry is grouped
// under; CUE constrains the id and derives the title.
type MainUseCase struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type AuthoringModule struct {
	ID                  string   `json:"id"`
	ComputeProfiles     []string `json:"computeProfiles"`
	StorageProfiles     []string `json:"storageProfiles,omitempty"`
	AcceleratorProfiles []string `json:"acceleratorProfiles,omitempty"`
	// ComputeProfileFacts carries the declared numeric footprint of each
	// profile in ComputeProfiles, keyed by profile ID, so Homelab can size a
	// selection without evaluating CUE. Recommendation stays with Homelab.
	ComputeProfileFacts map[string]ComputeProfileFacts `json:"computeProfileFacts,omitempty"`
	// AcceleratorProfileFacts is the device demand of each accelerator
	// profile the module declares; absent when it declares none.
	AcceleratorProfileFacts map[string]AcceleratorProfileFacts `json:"acceleratorProfileFacts,omitempty"`
	// CloudEligible is true when the module may run on the Cloud site of a
	// Modern Homelab: any authority site, any control-plane membership, the
	// cloud site kind, no endpoint bound to the control authority site and no
	// secret slot (CloudIneligibility). Absent means false.
	CloudEligible bool `json:"cloudEligible,omitempty"`
	// MemoryLimits are the components whose limit the workload setting
	// `memoryLimit.<componentId>` may raise, with default and maximum. Only
	// an alternative the native Compose adapter delivers lists them.
	MemoryLimits []CatalogMemoryLimit `json:"memoryLimits,omitempty"`
}

// ResourceBudget is a declared resource envelope. Undeclared axes stay absent,
// never zero (ADR-0039).
type ResourceBudget struct {
	CPUCores  *float64 `json:"cpuCores,omitempty"`
	RAMGB     *float64 `json:"ramGB,omitempty"`
	StorageGB *float64 `json:"storageGB,omitempty"`
}

// HostFloor is the minimum a node must attest before the profile applies.
type HostFloor struct {
	MinCPUCores                    *float64 `json:"minCpuCores,omitempty"`
	MinRAMGB                       *float64 `json:"minRamGB,omitempty"`
	MinStorageGB                   *float64 `json:"minStorageGB,omitempty"`
	MinAMD64MicroarchitectureLevel *float64 `json:"minAMD64MicroarchitectureLevel,omitempty"`
	AllowedArchitectures           []string `json:"allowedArchitectures,omitempty"`
}

// ComputeProfileFacts projects one module compute profile's declared facts.
// Provenance is carried verbatim when the source declares it.
type ComputeProfileFacts struct {
	Maturity      string          `json:"maturity"`
	Executable    bool            `json:"executable"`
	Realization   string          `json:"realization,omitempty"`
	HostFloor     *HostFloor      `json:"hostFloor,omitempty"`
	Reservation   *ResourceBudget `json:"reservation,omitempty"`
	Recommended   *ResourceBudget `json:"recommended,omitempty"`
	Headroom      *ResourceBudget `json:"headroom,omitempty"`
	Architectures []string        `json:"architectures,omitempty"`
	Provenance    json.RawMessage `json:"provenance,omitempty"`
	MeasuredRef   string          `json:"measuredRef,omitempty"`
}

// AcceleratorProfileFacts projects one accelerator profile's device demand.
type AcceleratorProfileFacts struct {
	Vendor         string          `json:"vendor"`
	Access         string          `json:"access"`
	MinVramGiB     *float64        `json:"minVramGiB,omitempty"`
	MinDriverMajor *float64        `json:"minDriverMajor,omitempty"`
	Maturity       string          `json:"maturity"`
	Reservation    *ResourceBudget `json:"reservation,omitempty"`
}

// ConfigurationSetting is one typed owner setting of an application; the
// projection of foundation.#PublicConfigurationSettingV1. Default is what the
// application runs with while the owner set nothing.
type ConfigurationSetting struct {
	Key          string            `json:"key"`
	Type         string            `json:"type"`
	Label        string            `json:"label"`
	Help         string            `json:"help,omitempty"`
	Default      any               `json:"default,omitempty"`
	Options      []any             `json:"options,omitempty"`
	OptionLabels map[string]string `json:"optionLabels,omitempty"`
	Min          *float64          `json:"min,omitempty"`
	Max          *float64          `json:"max,omitempty"`
	Step         *float64          `json:"step,omitempty"`
	Unit         string            `json:"unit,omitempty"`
	MaxLength    int               `json:"maxLength,omitempty"`
	Pattern      string            `json:"pattern,omitempty"`
	Format       string            `json:"format,omitempty"`
	Widens       string            `json:"widens,omitempty"`
}

type ConfigurationInputs struct {
	Settings   []ConfigurationSetting `json:"settings"`
	SecretRefs []string               `json:"secretRefs"`
	// NotApplicable says why an application without settings has none.
	NotApplicable *NotApplicable `json:"notApplicable,omitempty"`
	// allowed also names the settings the compiler interprets without a field.
	allowed []string
}

// NotApplicable is the projection of foundation.#UseCaseNotApplicable.
type NotApplicable struct {
	Reason string `json:"reason"`
}

type AuthoringAlternative struct {
	Configuration             *ConfigurationInputs `json:"configuration,omitempty"`
	ID                        string               `json:"id"`
	Name                      string               `json:"name"`
	Modules                   []AuthoringModule    `json:"modules"`
	ProvidesRuntimeAdapterRef string               `json:"providesRuntimeAdapterRef,omitempty"`
	SignIn                    *AlternativeSignIn   `json:"signIn,omitempty"`
}

// AlternativeSignIn is how a person gets into the application, as its module
// declares it (#AppModuleV3). Without any of it the application has no account
// of its own and the home's own sign-in in front of it is all a person meets.
type AlternativeSignIn struct {
	// Passkey: the home sign-in opens the application.
	Passkey bool `json:"passkey,omitempty"`
	// Hub lists what the Owner reads in the Hub: "sign-in" a password, "client" a
	// key for other programs, "administration" the administration login.
	Hub []string `json:"hub,omitempty"`
	// OwnAccount is #AppModuleV3.ownAccount.
	OwnAccount string `json:"ownAccount,omitempty"`
}

type AuthoringWorkload struct {
	ExclusiveNode      bool                   `json:"exclusiveNode,omitempty"`
	ID                 string                 `json:"id"`
	DefaultAlternative string                 `json:"defaultAlternative"`
	Alternatives       []AuthoringAlternative `json:"alternatives"`
}

type UseCase struct {
	WorkloadRef  string                           `json:"workloadRef,omitempty"`
	ID           string                           `json:"id"`
	Layer        string                           `json:"layer,omitempty"`
	Title        string                           `json:"title"`
	Description  string                           `json:"description"`
	Components   []Component                      `json:"components"`
	MainUseCase  MainUseCase                      `json:"mainUseCase"`
	ComputeTiers map[string]UseCaseComputeTierFit `json:"computeTiers,omitempty"`
	Settings     []Setting                        `json:"settings,omitempty"`
	// Capabilities are the independently selectable capability modules of
	// this use case (`stackkit init --use-case-capability`).
	Capabilities []Capability `json:"capabilities,omitempty"`
	// Bundles group the capability modules for consumer surfaces.
	Bundles []Bundle `json:"bundles,omitempty"`
	// Templates are ready-made starts; FirstSteps get the use case into real
	// use after the rollout.
	Templates          []Template             `json:"templates,omitempty"`
	FirstSteps         []FirstStep            `json:"firstSteps,omitempty"`
	Docs               string                 `json:"docs,omitempty"`
	DefaultAlternative string                 `json:"defaultAlternative,omitempty"`
	Alternatives       []AuthoringAlternative `json:"alternatives,omitempty"`
	// AddOns are application workloads of this use case the owner selects in
	// addition to the primary workload, each with its own module profiles.
	AddOns []AuthoringWorkload `json:"addOns,omitempty"`
	// Planned marks a use case consumers show and let people choose as an
	// intent while nothing installs it (foundation.#UseCasePlanned).
	Planned *PlannedUseCase `json:"planned,omitempty"`
}

// PlannedUseCase is the projection of foundation.#UseCasePlanned: why nothing
// installs yet and which components may realize the use case later (candidates).
type PlannedUseCase struct {
	Reason     string   `json:"reason"`
	Candidates []string `json:"candidates"`
}

type sourceCatalog struct {
	PlatformCatalog               PlatformCatalog
	UseCases                      []UseCase
	BlueprintProfiles             []BlueprintProfile
	Packages                      map[string]map[string]any
	Workloads                     map[string]map[string]any
	AddOnWorkloads                map[string][]map[string]any
	Lifecycles                    map[string]map[string]any
	Modules                       map[string]bool
	NotApplicable                 map[string]map[string]string
	RuntimeEvidence               map[string]string
	RuntimeEvidencePresent        bool
	RuntimeEvidenceSourceMismatch bool
	OS                            []OSCompatibility
	KitCores                      []AuthoringWorkload
	moduleProfiles                map[string][]string
	catalogWorkloads              []map[string]any
	catalogModules                []map[string]any
}

func metadataID(value map[string]any) string {
	metadata, _ := value["metadata"].(map[string]any)
	return stringField(metadata, "id")
}

func stringField(value map[string]any, field string) string {
	result, _ := value[field].(string)
	return result
}

func boolField(value map[string]any, field string) bool {
	result, _ := value[field].(bool)
	return result
}
