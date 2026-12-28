package stackblueprint

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/usecasecatalog"
	"gopkg.in/yaml.v3"
)

const maxStackSpecBytes = 1 << 20

// desiredIntent reads only the native fields used in the portable projection.
// None of its map keys or values are copied without catalog admission.
type desiredIntent struct {
	Workloads map[string]struct {
		Alternative    string
		BootstrapLevel string `yaml:"bootstrapLevel"`
		Settings       map[string]any
		Placement      struct {
			RequiresRoles []string `yaml:"requiresRoles"`
		}
	}
	Modules map[string]struct {
		ComputeProfile     string `yaml:"computeProfile"`
		AcceleratorProfile string `yaml:"acceleratorProfile"`
	}
	// Nodes contributes role sets only. Node identity never travels.
	Nodes []struct{ Roles []string }
}

// ExportFile reads one regular desired StackSpec file. Callers choose the
// workspace filesystem so remote tools can keep reads inside their root.
func ExportFile(workspace fs.FS, path, release string) ([]byte, error) {
	data, err := readRegular(workspace, path, maxStackSpecBytes)
	if err != nil {
		return nil, err
	}
	return Export(data, release)
}

// ReadFile validates a bounded blueprint file in a caller-chosen filesystem.
func ReadFile(workspace fs.FS, path string) (Blueprint, error) {
	data, err := readRegular(workspace, path, MaxBytes)
	if err != nil {
		return Blueprint{}, err
	}
	return Parse(data)
}

func readRegular(workspace fs.FS, path string, limit int) ([]byte, error) {
	info, err := fs.Stat(workspace, path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular file")
	}
	if info.Size() > int64(limit) {
		return nil, fmt.Errorf("file exceeds %d bytes", limit)
	}
	file, err := workspace.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, fmt.Errorf("file exceeds %d bytes", limit)
	}
	return data, nil
}

// Export validates native desired intent and produces canonical portable JSON.
// It never consults observed inventory, applied state, or local configuration
// stores. Only values admitted by the embedded release catalog can travel.
func Export(data []byte, release string) ([]byte, error) {
	if len(data) > maxStackSpecBytes {
		return nil, fmt.Errorf("StackSpec exceeds %d bytes", maxStackSpecBytes)
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(release))
	if err != nil {
		return nil, err
	}
	validation, err := service.ValidateStackSpec(data)
	if err != nil {
		return nil, errors.New("blueprint export requires valid native StackSpec desired intent; use stackkit validate for details")
	}
	var intent desiredIntent
	if yaml.Unmarshal(data, &intent) != nil {
		return nil, errors.New("StackSpec portable choices have an invalid shape")
	}

	// The catalog validation may supply schema defaults. Read the owner's
	// recorded choices from the original document, then freeze the governed
	// stack setup default from the canonical form.
	var normalized struct {
		Install struct {
			BootstrapLevel string `json:"bootstrapLevel"`
		} `json:"install"`
	}
	if err := json.Unmarshal(validation.CanonicalStackSpec, &normalized); err != nil {
		return nil, err
	}
	_, catalog, err := architecturev2.EmbeddedBlueprintCatalog()
	if err != nil {
		return nil, err
	}
	digest, err := CatalogDigest()
	if err != nil {
		return nil, err
	}
	return projectBlueprint(digest, catalog, intent, normalized.Install.BootstrapLevel)
}

// projectBlueprint is the sole portable projection for a household and an
// official profile. Both are validated against the same embedded catalog.
func projectBlueprint(digest string, catalog []usecasecatalog.UseCase, intent desiredIntent, level string) ([]byte, error) {
	blueprint := Blueprint{
		APIVersion: APIVersion, Kind: "StackBlueprint", CatalogDigest: digest, Intent: "recorded-desired",
		FrozenDefaults: FrozenDefaults{BootstrapLevel: level},
		Groups:         make(map[string]Group),
	}
	for _, entry := range catalog {
		group, selected, err := projectGroup(entry, intent, blueprint.FrozenDefaults.BootstrapLevel)
		if err != nil {
			return nil, fmt.Errorf("export use case %s: %w", entry.ID, err)
		}
		if selected {
			blueprint.Groups[entry.ID] = group
		}
	}
	blueprint.RoleConstraints = exportedRoleConstraints(blueprint, intent)
	body, err := json.MarshalIndent(blueprint, "", "  ")
	if err != nil {
		return nil, err
	}
	body = append(body, '\n')
	if _, err := Parse(body); err != nil {
		return nil, err
	}
	return body, nil
}

// exportedRoleConstraints permits the role sets the shared home itself runs on
// one node, when a selected application needs a role beyond a kit's basic
// controller and worker. Every other export carries no constraint.
func exportedRoleConstraints(blueprint Blueprint, intent desiredIntent) *RoleConstraints {
	needed := map[string]bool{}
	for _, group := range blueprint.Groups {
		for _, workload := range group.Workloads {
			for _, role := range workload.neededRoles() {
				needed[role] = role != "controller" && role != "worker"
			}
		}
	}
	var sets [][]string
	for _, node := range intent.Nodes {
		roles := sortedIDs(node.Roles)
		if len(roles) > 1 && slices.ContainsFunc(roles, func(role string) bool { return needed[role] }) &&
			!slices.ContainsFunc(sets, func(set []string) bool { return slices.Equal(set, roles) }) {
			sets = append(sets, roles)
		}
	}
	if len(sets) == 0 {
		return nil
	}
	slices.SortFunc(sets, slices.Compare)
	return &RoleConstraints{CoLocation: sets}
}

func projectGroup(entry usecasecatalog.UseCase, intent desiredIntent, level string) (Group, bool, error) {
	_, selected := intent.Workloads[entry.WorkloadRef]
	for _, addOn := range entry.AddOns {
		if _, ok := intent.Workloads[addOn.ID]; ok {
			selected = true
		}
	}
	if !selected {
		return Group{}, false, nil
	}
	group, err := describeGroup(entry, intent, level)
	return group, err == nil, err
}

// describeGroup also describes the catalog itself when given no local choices.
func describeGroup(entry usecasecatalog.UseCase, intent desiredIntent, level string) (Group, error) {
	primary := usecasecatalog.AuthoringWorkload{
		ID: entry.WorkloadRef, DefaultAlternative: entry.DefaultAlternative, Alternatives: entry.Alternatives,
	}
	group := Group{
		SetupLevel: level, Workloads: make(map[string]Workload),
		Configuration: make(map[string]Setting), Preferences: make(map[string]any),
		Templates: make(map[string]Template), CapabilityRequirements: make(map[string]Capability),
		CapabilityBundles: make(map[string]CapabilityBundle),
	}
	for _, workload := range append([]usecasecatalog.AuthoringWorkload{primary}, entry.AddOns...) {
		if workload.ID == "" {
			continue
		}
		projected, err := projectWorkload(workload, intent, workload.ID == primary.ID)
		if err != nil {
			return Group{}, err
		}
		group.Workloads[workload.ID] = projected
	}
	if workload, ok := group.Workloads[primary.ID]; ok {
		for _, component := range entry.Components {
			if component.Role == "alternative" && component.Realization == "recorded" {
				workload.Alternatives[component.ID] = Alternative{Realization: "recorded", Modules: map[string]Module{}}
			}
		}
	}
	projectPreferences(&group, entry, intent.Workloads[primary.ID].Settings)
	projectCapabilities(&group, entry)
	return group, nil
}

func projectPreferences(group *Group, entry usecasecatalog.UseCase, values map[string]any) {
	for _, raw := range entry.Settings {
		// Closed choices and booleans can travel. Text and its default may
		// contain host addresses, paths, or other household-specific values.
		if raw.Kind != "choice" && raw.Kind != "toggle" {
			continue
		}
		setting := Setting{Type: raw.Kind, Realization: raw.Realization, Workload: raw.WorkloadRef, Default: raw.Default}
		if raw.Kind == "choice" {
			setting.Options = make(map[string]SettingOption, len(raw.Options))
			for _, option := range raw.Options {
				realization := option.Realization
				if realization == "" {
					realization = raw.Realization
				}
				setting.Options[option.ID] = SettingOption{
					Realization: realization, MinimumMemoryGB: option.MinMemoryGB, RequiresAccelerator: option.NeedsAccelerator,
				}
			}
		}
		group.Configuration[raw.ID] = setting
		if raw.WorkloadRef != "" {
			// A workload-backed selection is already explicit in Workloads.
			continue
		}
		value := values[raw.ID]
		if raw.AcceleratorProfileOf != "" {
			// Native authoring records the setting on the selected module.
			for _, workload := range group.Workloads {
				if workload.Choice == nil {
					continue
				}
				if profile, ok := workload.Choice.AcceleratorProfiles[raw.AcceleratorProfileOf]; ok {
					value = profile
					break
				}
			}
		}
		if setting.accepts(value) {
			group.Preferences[raw.ID] = value
		}
	}
	for _, raw := range entry.Templates {
		template := Template{Alternative: raw.Alternative, Settings: make(map[string]any)}
		for id, value := range raw.Settings {
			if group.Configuration[id].accepts(value) {
				template.Settings[id] = value
			}
		}
		group.Templates[raw.ID] = template
	}
}

func projectCapabilities(group *Group, entry usecasecatalog.UseCase) {
	for _, raw := range entry.Capabilities {
		capability := Capability{
			Required: raw.Required, EnabledByDefault: raw.EnabledByDefault, Requires: sortedIDs(raw.Requires),
			RequiresAccelerator: raw.RequiresAccelerator, DefaultOption: raw.Default.ID,
			Options: make(map[string]CapabilityOption),
		}
		for _, option := range raw.Options() {
			capability.Options[option.ID] = CapabilityOption{
				Realization: option.Realization, Workload: option.WorkloadRef,
				DefaultAlternative: option.AlternativeRef, Alternatives: sortedIDs(option.AlternativeRefs),
			}
		}
		group.CapabilityRequirements[raw.ID] = capability
	}
	for _, raw := range entry.Bundles {
		group.CapabilityBundles[raw.ID] = CapabilityBundle{
			Capabilities: sortedIDs(raw.Capabilities), Defaults: sortedIDs(raw.Defaults), Required: raw.Required,
			EnabledByDefault: raw.EnabledByDefault, RequiresSandbox: raw.RequiresSandbox,
			RecommendsAccelerator: raw.RecommendsAccelerator,
		}
	}
}
