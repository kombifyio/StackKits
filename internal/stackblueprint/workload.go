package stackblueprint

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/usecasecatalog"
)

func sortedIDs(ids []string) []string {
	copyIDs := append([]string{}, ids...)
	slices.Sort(copyIDs)
	return copyIDs
}

func projectWorkload(source usecasecatalog.AuthoringWorkload, intent desiredIntent, primary bool) (Workload, error) {
	data, err := architecturev2.EmbeddedCatalogWorkload(source.ID)
	if err != nil {
		return Workload{}, err
	}
	body, err := json.Marshal(data)
	if err != nil {
		return Workload{}, err
	}
	var contract struct {
		SupportedSiteKinds []string
		ExclusiveNode      bool
		Alternatives       []struct {
			ID    string
			Setup struct{ Mode string }
		}
	}
	if err := json.Unmarshal(body, &contract); err != nil {
		return Workload{}, err
	}
	setup := make(map[string]string, len(contract.Alternatives))
	for _, alternative := range contract.Alternatives {
		setup[alternative.ID] = alternative.Setup.Mode
	}
	desired, selected := intent.Workloads[source.ID]
	result := Workload{
		Required: primary && selected, DefaultAlternative: source.DefaultAlternative,
		SupportedSiteKinds: sortedIDs(contract.SupportedSiteKinds), ExclusiveNode: contract.ExclusiveNode,
		Alternatives: make(map[string]Alternative),
	}
	for _, candidate := range source.Alternatives {
		alternative := Alternative{Realization: "install", SetupMode: setup[candidate.ID], Modules: make(map[string]Module)}
		var choice *WorkloadChoice
		if selected && desired.Alternative == candidate.ID {
			choice = &WorkloadChoice{
				Alternative: candidate.ID, SetupLevel: desired.BootstrapLevel,
				RequiresRoles:   sortedIDs(desired.Placement.RequiresRoles),
				ComputeProfiles: make(map[string]string), AcceleratorProfiles: make(map[string]string),
			}
		}
		for _, module := range candidate.Modules {
			projected, err := projectModule(module)
			if err != nil {
				return Workload{}, err
			}
			alternative.Modules[module.ID] = projected
			if choice == nil {
				continue
			}
			profiles := intent.Modules[module.ID]
			if profiles.ComputeProfile != "" {
				choice.ComputeProfiles[module.ID] = profiles.ComputeProfile
			}
			if profiles.AcceleratorProfile != "" {
				if !slices.Contains(module.AcceleratorProfiles, profiles.AcceleratorProfile) {
					return Workload{}, fmt.Errorf("module %s selects an accelerator profile outside the released portable catalog", module.ID)
				}
				choice.AcceleratorProfiles[module.ID] = profiles.AcceleratorProfile
			}
		}
		result.Alternatives[candidate.ID] = alternative
		if choice != nil {
			result.Choice = choice
		}
	}
	if selected && result.Choice == nil {
		return Workload{}, fmt.Errorf("workload %s selects an alternative outside the released portable catalog", source.ID)
	}
	return result, nil
}

func projectModule(module usecasecatalog.AuthoringModule) (Module, error) {
	raw, err := architecturev2.EmbeddedCatalogModule(module.ID)
	if err != nil {
		return Module{}, err
	}
	selectorJSON, err := json.Marshal(raw["nodeSelection"])
	if err != nil {
		return Module{}, err
	}
	selector := struct {
		Authority           string
		ControlPlaneMembers string
		RequiredRoles       []string
	}{Authority: "any", ControlPlaneMembers: "any"}
	if err := json.Unmarshal(selectorJSON, &selector); err != nil {
		return Module{}, err
	}
	defaultProfile, _ := raw["defaultComputeProfile"].(string)
	result := Module{
		RequiredRoles: sortedIDs(selector.RequiredRoles), AuthoritySite: selector.Authority,
		ControlPlaneMembers: selector.ControlPlaneMembers, DefaultComputeProfile: defaultProfile,
		ComputeProfiles: make(map[string]ComputeProfile),
	}
	for _, id := range module.ComputeProfiles {
		profile := ComputeProfile{}
		if floor := module.ComputeProfileFacts[id].HostFloor; floor != nil {
			profile.MinimumResources = &MinimumResources{
				CPUCores: floor.MinCPUCores, RAMGB: floor.MinRAMGB, StorageGB: floor.MinStorageGB,
				AMD64MicroarchitectureLevel: floor.MinAMD64MicroarchitectureLevel,
				Architectures:               sortedIDs(floor.AllowedArchitectures),
			}
		}
		result.ComputeProfiles[id] = profile
	}
	return result, nil
}
