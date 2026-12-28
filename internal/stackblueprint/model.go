package stackblueprint

import (
	"fmt"
	"slices"
)

type Blueprint struct {
	APIVersion     string           `json:"apiVersion"`
	Kind           string           `json:"kind"`
	CatalogDigest  string           `json:"catalogDigest"`
	Intent         string           `json:"intent"`
	FrozenDefaults FrozenDefaults   `json:"frozenDefaults"`
	Groups         map[string]Group `json:"groups"`
	// RoleConstraints is absent unless the shared home needs a role set beyond
	// its kit's own nodes, or its author requires separation.
	RoleConstraints *RoleConstraints `json:"roleConstraints,omitempty"`
}

// RoleConstraints permits role co-location or requires role separation.
type RoleConstraints struct {
	CoLocation [][]string `json:"coLocation,omitempty"`
	Separation [][]string `json:"separation,omitempty"`
}

type FrozenDefaults struct {
	BootstrapLevel string `json:"bootstrapLevel"`
}

type Group struct {
	SetupLevel             string                      `json:"setupLevel"`
	Workloads              map[string]Workload         `json:"workloads"`
	Preferences            map[string]any              `json:"preferences"`
	Configuration          map[string]Setting          `json:"configuration"`
	Templates              map[string]Template         `json:"templates"`
	CapabilityRequirements map[string]Capability       `json:"capabilityRequirements"`
	CapabilityBundles      map[string]CapabilityBundle `json:"capabilityBundles"`
}

type Workload struct {
	Required           bool                   `json:"required"`
	Choice             *WorkloadChoice        `json:"choice,omitempty"`
	DefaultAlternative string                 `json:"defaultAlternative,omitempty"`
	SupportedSiteKinds []string               `json:"supportedSiteKinds"`
	ExclusiveNode      bool                   `json:"exclusiveNode"`
	Alternatives       map[string]Alternative `json:"alternatives"`
}

type WorkloadChoice struct {
	Alternative         string            `json:"alternative"`
	SetupLevel          string            `json:"setupLevel,omitempty"`
	RequiresRoles       []string          `json:"requiresRoles"`
	ComputeProfiles     map[string]string `json:"computeProfiles"`
	AcceleratorProfiles map[string]string `json:"acceleratorProfiles,omitempty"`
}

type Alternative struct {
	Realization string            `json:"realization"`
	SetupMode   string            `json:"setupMode,omitempty"`
	Modules     map[string]Module `json:"modules"`
}

type Module struct {
	RequiredRoles         []string                  `json:"requiredRoles"`
	AuthoritySite         string                    `json:"authoritySite"`
	ControlPlaneMembers   string                    `json:"controlPlaneMembers"`
	DefaultComputeProfile string                    `json:"defaultComputeProfile,omitempty"`
	ComputeProfiles       map[string]ComputeProfile `json:"computeProfiles"`
}

type ComputeProfile struct {
	MinimumResources *MinimumResources `json:"minimumResources,omitempty"`
}

type MinimumResources struct {
	CPUCores                    *float64 `json:"cpuCores,omitempty"`
	RAMGB                       *float64 `json:"ramGB,omitempty"`
	StorageGB                   *float64 `json:"storageGB,omitempty"`
	AMD64MicroarchitectureLevel *float64 `json:"amd64MicroarchitectureLevel,omitempty"`
	Architectures               []string `json:"architectures,omitempty"`
}

type Setting struct {
	Type        string                   `json:"type"`
	Realization string                   `json:"realization"`
	Workload    string                   `json:"workload,omitempty"`
	Default     any                      `json:"default"`
	Options     map[string]SettingOption `json:"options,omitempty"`
}

type SettingOption struct {
	Realization         string `json:"realization"`
	MinimumMemoryGB     int    `json:"minimumMemoryGB,omitempty"`
	RequiresAccelerator bool   `json:"requiresAccelerator"`
}

func (s Setting) accepts(value any) bool {
	switch value := value.(type) {
	case bool:
		return s.Type == "toggle"
	case string:
		_, declared := s.Options[value]
		return s.Type == "choice" && declared
	default:
		return false
	}
}

type Template struct {
	Alternative string         `json:"alternative"`
	Settings    map[string]any `json:"settings"`
}

type Capability struct {
	Required            bool                        `json:"required"`
	EnabledByDefault    bool                        `json:"enabledByDefault"`
	Requires            []string                    `json:"requires"`
	RequiresAccelerator bool                        `json:"requiresAccelerator"`
	DefaultOption       string                      `json:"defaultOption"`
	Options             map[string]CapabilityOption `json:"options"`
}

type CapabilityOption struct {
	Realization        string   `json:"realization"`
	Workload           string   `json:"workload,omitempty"`
	DefaultAlternative string   `json:"defaultAlternative,omitempty"`
	Alternatives       []string `json:"alternatives"`
}

type CapabilityBundle struct {
	Capabilities          []string `json:"capabilities"`
	Defaults              []string `json:"defaults"`
	Required              bool     `json:"required"`
	EnabledByDefault      bool     `json:"enabledByDefault"`
	RequiresSandbox       bool     `json:"requiresSandbox"`
	RecommendsAccelerator bool     `json:"recommendsAccelerator"`
}

func (b Blueprint) validateReferences() error {
	for id, group := range b.Groups {
		if err := group.validateReferences(id); err != nil {
			return fmt.Errorf("group %q: %w", id, err)
		}
	}
	return nil
}

func (g Group) validateReferences(id string) error {
	hasSelection := false
	for ref, workload := range g.Workloads {
		if workload.DefaultAlternative != "" && workload.Alternatives[workload.DefaultAlternative].Realization != "install" {
			return fmt.Errorf("workload %q has an unavailable default alternative", ref)
		}
		if workload.Choice == nil {
			if workload.Required {
				return fmt.Errorf("required workload %q lacks a desired choice", ref)
			}
			continue
		}
		hasSelection = true
		alternative := workload.Alternatives[workload.Choice.Alternative]
		if alternative.Realization != "install" {
			return fmt.Errorf("workload %q lacks an installable desired alternative", ref)
		}
		for moduleID, profile := range workload.Choice.ComputeProfiles {
			if _, ok := alternative.Modules[moduleID].ComputeProfiles[profile]; !ok {
				return fmt.Errorf("workload %q selects an undeclared compute profile", ref)
			}
		}
		for moduleID := range workload.Choice.AcceleratorProfiles {
			if _, ok := alternative.Modules[moduleID]; !ok {
				return fmt.Errorf("workload %q selects an accelerator profile for a module outside its alternative", ref)
			}
		}
	}
	if !hasSelection {
		return fmt.Errorf("group lacks a desired workload choice")
	}
	for settingID, setting := range g.Configuration {
		if !setting.accepts(setting.Default) {
			return fmt.Errorf("setting %q has an undeclared default", settingID)
		}
		if setting.Workload != "" {
			if _, ok := g.Workloads[setting.Workload]; !ok {
				return fmt.Errorf("setting %q references an undeclared workload", settingID)
			}
		}
	}
	for settingID, value := range g.Preferences {
		if !g.Configuration[settingID].accepts(value) {
			return fmt.Errorf("preference %q is undeclared or has an invalid value", settingID)
		}
	}
	for templateID, template := range g.Templates {
		if _, ok := g.Workloads[id].Alternatives[template.Alternative]; !ok {
			return fmt.Errorf("template %q has an undeclared alternative", templateID)
		}
		for settingID, value := range template.Settings {
			if !g.Configuration[settingID].accepts(value) {
				return fmt.Errorf("template %q uses an undeclared setting or invalid value", templateID)
			}
		}
	}
	return g.validateCapabilities()
}

func (g Group) validateCapabilities() error {
	for id, capability := range g.CapabilityRequirements {
		if _, ok := capability.Options[capability.DefaultOption]; !ok {
			return fmt.Errorf("capability %q has an undeclared default option", id)
		}
		for _, required := range capability.Requires {
			if _, ok := g.CapabilityRequirements[required]; !ok {
				return fmt.Errorf("capability %q requires an undeclared capability", id)
			}
		}
		for _, option := range capability.Options {
			if option.Realization == "recorded" {
				continue
			}
			alternatives := g.Workloads[option.Workload].Alternatives
			if alternatives[option.DefaultAlternative].Realization != "install" {
				return fmt.Errorf("capability %q has an unavailable workload alternative", id)
			}
			for _, ref := range option.Alternatives {
				if alternatives[ref].Realization != "install" {
					return fmt.Errorf("capability %q includes an unavailable workload alternative", id)
				}
			}
		}
	}
	for id, bundle := range g.CapabilityBundles {
		for _, ref := range bundle.Capabilities {
			if _, ok := g.CapabilityRequirements[ref]; !ok {
				return fmt.Errorf("bundle %q includes an undeclared capability", id)
			}
		}
		for _, ref := range bundle.Defaults {
			if !slices.Contains(bundle.Capabilities, ref) {
				return fmt.Errorf("bundle %q has a default outside its capabilities", id)
			}
		}
	}
	return nil
}
