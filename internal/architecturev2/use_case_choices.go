package architecturev2

import (
	"fmt"
	"slices"

	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/internal/usecasecatalog"
)

// UseCaseChoice is a catalog recommendation, before resolving a user's
// placement and capacity. Add-ons have their own choices and cannot replace
// the parent application. Recorded preferences are deliberately absent.
type UseCaseChoice struct {
	ID          string                     `json:"id"`
	Title       string                     `json:"title"`
	Description string                     `json:"description"`
	MainUseCase usecasecatalog.MainUseCase `json:"mainUseCase"`
	WorkloadChoice
	AddOns       []WorkloadChoice   `json:"addOns,omitempty"`
	Capabilities []CapabilityChoice `json:"capabilities,omitempty"`
}

type CapabilityOptionChoice struct {
	usecasecatalog.CapabilityOption
	InitialRoute *InitialRouteSupport `json:"initialRoute,omitempty"`
}

type CapabilityChoice struct {
	ID                  string                  `json:"id"`
	Name                string                  `json:"name"`
	Help                string                  `json:"help,omitempty"`
	Required            bool                    `json:"required"`
	EnabledByDefault    bool                    `json:"enabledByDefault"`
	Requires            []string                `json:"requires"`
	RequiresAccelerator bool                    `json:"requiresAccelerator"`
	Default             CapabilityOptionChoice  `json:"default"`
	Alternative         *CapabilityOptionChoice `json:"alternative,omitempty"`
}

// Options returns the default and, when declared, the alternative.
func (c CapabilityChoice) Options() []CapabilityOptionChoice {
	if c.Alternative == nil {
		return []CapabilityOptionChoice{c.Default}
	}
	return []CapabilityOptionChoice{c.Default, *c.Alternative}
}

// WorkloadChoice lists the applications of one workload. Recommended is empty
// when the catalog names no default application; WorkloadRef is empty too when
// the use case has no application of its own and is chosen through its add-ons.
type WorkloadChoice struct {
	WorkloadRef        string              `json:"workloadRef"`
	Recommended        string              `json:"recommended"`
	SupportedSiteKinds []string            `json:"supportedSiteKinds"`
	ExclusiveNode      bool                `json:"exclusiveNode,omitempty"`
	Alternatives       []ApplicationChoice `json:"alternatives"`
}

type ApplicationChoice struct {
	ID               string               `json:"id"`
	Name             string               `json:"name"`
	SetupMode        string               `json:"setupMode"`
	RequiredSettings []string             `json:"requiredSettings,omitempty"`
	External         bool                 `json:"external,omitempty"`
	InitialRoute     *InitialRouteSupport `json:"initialRoute,omitempty"`
}

func findWorkloadAlternative(contract map[string]any, alternativeID string) map[string]any {
	raw, _ := contract["alternatives"].([]any)
	for _, item := range raw {
		alt, _ := item.(map[string]any)
		if alt["id"] == alternativeID {
			return alt
		}
	}
	return nil
}

// EmbeddedUseCaseChoices returns the same alternatives and default that the
// authoring path will select for each workload. An empty kit includes all kits.
func EmbeddedUseCaseChoices(kit string) ([]UseCaseChoice, error) {
	authority, err := loadEmbeddedAuthority()
	if err != nil {
		return nil, err
	}
	var groups map[string][]string
	var selectedAccess map[string]any
	if kit != "" {
		definition, ok := authority.definitions[stackspecmigration.KitProfile(kit)]
		if !ok {
			return nil, fmt.Errorf("unknown StackKit %q", kit)
		}
		groups = pickerWorkloadGroups(definition)
		if authoring, ok := definition["authoring"].(map[string]any); ok {
			selectedAccess, _ = authoring["selectedWorkloadAccess"].(map[string]any)
		}
	}
	routeSupportForAlt := func(workloadID string, alt map[string]any) *InitialRouteSupport {
		if kit == "" || alt == nil {
			return nil
		}
		external := externalControlPlaneOnly(alt)
		moduleRef, _ := alt["moduleRef"].(string)
		var endpoint map[string]any
		if module := authority.modulesByID[moduleRef]; module != nil {
			endpoint = selectedWorkloadServiceEndpoint(module, alt)
		}
		support := evaluateInitialWorkloadRoute(selectedAccess, workloadID, moduleRef, endpoint, external)
		return &support
	}
	capabilityOptionChoice := func(option usecasecatalog.CapabilityOption) CapabilityOptionChoice {
		choice := CapabilityOptionChoice{CapabilityOption: option}
		if kit == "" || option.WorkloadRef == "" {
			return choice
		}
		contract := authority.workloadsByID[option.WorkloadRef]
		refs := slices.Clone(option.AlternativeRefs)
		if option.AlternativeRef != "" && !slices.Contains(refs, option.AlternativeRef) {
			refs = append([]string{option.AlternativeRef}, refs...)
		}
		var fallback *InitialRouteSupport
		for _, altRef := range refs {
			support := routeSupportForAlt(option.WorkloadRef, findWorkloadAlternative(contract, altRef))
			if support == nil {
				continue
			}
			if support.Status != InitialRouteUnsupported {
				choice.InitialRoute = support
				return choice
			}
			if fallback == nil {
				fallback = support
			}
		}
		choice.InitialRoute = fallback
		return choice
	}
	admitted := func(ref string) bool {
		return groups == nil || (!slices.Contains(groups["forbidden"], ref) &&
			(slices.Contains(groups["required"], ref) || slices.Contains(groups["optional"], ref) || slices.Contains(groups["defaults"], ref)))
	}
	// A use case without an application of its own, such as the public
	// Automation entry, is listed while the kit admits one of its add-ons.
	listed := func(ref string, addOns []usecasecatalog.AuthoringWorkload) bool {
		return admitted(ref) || authority.workloadsByID[ref] == nil &&
			slices.ContainsFunc(addOns, func(addOn usecasecatalog.AuthoringWorkload) bool { return admitted(addOn.ID) })
	}
	cases := authority.pickerUseCases
	result := make([]UseCaseChoice, 0, len(cases))
	for _, entry := range cases {
		// Planned intents remain discoverable in the catalog but have no application to recommend.
		if entry.Layer == "platform" || entry.Planned != nil {
			continue
		}
		ref := entry.WorkloadRef
		if ref == "" {
			ref = entry.ID
		}
		if !listed(ref, entry.AddOns) {
			continue
		}
		names := map[string]string{}
		for _, component := range entry.Components {
			names[component.ID] = component.Name
		}
		// Capability labels describe a product within a composite workload
		// (e.g. Open WebUI), even when the workload has a different ID.
		for _, capability := range entry.Capabilities {
			for _, option := range capability.Options() {
				if option.Realization == "install" && len(option.AlternativeRefs) == 0 && names[option.AlternativeRef] == "" {
					names[option.AlternativeRef] = option.Name
				}
			}
		}
		choices := func(id string) (WorkloadChoice, error) {
			contract := authority.workloadsByID[id]
			if contract == nil {
				return WorkloadChoice{SupportedSiteKinds: []string{}, Alternatives: []ApplicationChoice{}}, nil
			}
			recommended, _ := contract["defaultAlternative"].(string)
			raw, _ := contract["alternatives"].([]any)
			exclusive, _ := contract["exclusiveNode"].(bool)
			out := WorkloadChoice{WorkloadRef: id, Recommended: recommended, SupportedSiteKinds: planStrings(contract["supportedSiteKinds"]), ExclusiveNode: exclusive}
			hasDefault := false
			for _, item := range raw {
				alt, _ := item.(map[string]any)
				key, _ := alt["id"].(string)
				setup, _ := alt["setup"].(map[string]any)
				mode, _ := setup["mode"].(string)
				name := names[key]
				if name == "" {
					name = key
				}
				if key == "" {
					return out, fmt.Errorf("workload %q has an unnamed alternative", id)
				}
				hasDefault = hasDefault || recommended == key
				inputs, _ := alt["inputs"].(map[string]any)
				settings, _ := inputs["settings"].(map[string]any)
				out.Alternatives = append(out.Alternatives, ApplicationChoice{
					ID: key, Name: name, SetupMode: mode, RequiredSettings: planStrings(settings["requiredRefs"]),
					External:     externalControlPlaneOnly(alt),
					InitialRoute: routeSupportForAlt(id, alt),
				})
			}
			if recommended != "" && !hasDefault {
				return out, fmt.Errorf("workload %q names a default it does not offer", id)
			}
			return out, nil
		}
		primary, err := choices(ref)
		if err != nil {
			return nil, err
		}
		row := UseCaseChoice{ID: entry.ID, Title: entry.Title, Description: entry.Description, MainUseCase: entry.MainUseCase, WorkloadChoice: primary}
		for _, addon := range entry.AddOns {
			if !admitted(addon.ID) {
				continue
			}
			option, err := choices(addon.ID)
			if err != nil {
				return nil, err
			}
			row.AddOns = append(row.AddOns, option)
		}
		// Capabilities have a separate option space, including planned tools.
		// List only authorable ones and keep their dependency information.
		for _, capability := range entry.Capabilities {
			if capability.Default.Realization != "install" || !admitted(capability.Default.WorkloadRef) {
				continue
			}
			capChoice := CapabilityChoice{
				ID:                  capability.ID,
				Name:                capability.Name,
				Help:                capability.Help,
				Required:            capability.Required,
				EnabledByDefault:    capability.EnabledByDefault,
				Requires:            capability.Requires,
				RequiresAccelerator: capability.RequiresAccelerator,
				Default:             capabilityOptionChoice(capability.Default),
			}
			if alt := capability.Alternative; alt != nil && alt.Realization == "install" && admitted(alt.WorkloadRef) {
				altChoice := capabilityOptionChoice(*alt)
				capChoice.Alternative = &altChoice
			}
			row.Capabilities = append(row.Capabilities, capChoice)
		}
		result = append(result, row)
	}
	return result, nil
}
