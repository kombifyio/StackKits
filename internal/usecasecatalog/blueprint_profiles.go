package usecasecatalog

import (
	"fmt"
	"slices"
)

// BlueprintProfile is a named set of use cases one person starts together; the
// projection of foundation.#UseCaseBlueprintProfile. It carries goals only.
// AllGoals selects every application use case the release offers and leaves
// Goals empty.
type BlueprintProfile struct {
	ID                string   `json:"id"`
	Goals             []string `json:"goals"`
	AllGoals          bool     `json:"allGoals,omitempty"`
	StandardGoals     []string `json:"standardGoals"`
	Expansion         []string `json:"expansion"`
	AllowedExpansion  []string `json:"allowedExpansion"`
	BlueprintGoals    []string `json:"blueprintGoals"`
	OptionalWorkloads []string `json:"optionalWorkloads,omitempty"`
}

// validateBlueprintProfiles closes the profiles over the catalog. CUE already
// checks the goal joins. Only workloads whose defaults were admitted by
// authoringWorkloadFromCatalog can be included in a portable document.
func validateBlueprintProfiles(profiles []BlueprintProfile, useCases []UseCase) error {
	if len(profiles) == 0 {
		return fmt.Errorf("the use-case catalog declares no blueprint profiles")
	}
	applications := make(map[string]UseCase)
	for _, entry := range useCases {
		if entry.Layer == "application" {
			applications[entry.ID] = entry
		}
	}
	for _, profile := range profiles {
		for _, goal := range slices.Concat(profile.Goals, profile.StandardGoals, profile.Expansion, profile.AllowedExpansion, profile.BlueprintGoals) {
			if _, present := applications[goal]; !present {
				return fmt.Errorf("blueprint profile %s names %q, which is not an application use case", profile.ID, goal)
			}
		}
		for _, goal := range profile.BlueprintGoals {
			if useCase := applications[goal]; useCase.WorkloadRef == "" || useCase.DefaultAlternative == "" {
				return fmt.Errorf("blueprint profile %s has no installable default for %s", profile.ID, goal)
			}
		}
		for _, ref := range profile.OptionalWorkloads {
			if !slices.ContainsFunc(profile.BlueprintGoals, func(goal string) bool {
				return slices.ContainsFunc(applications[goal].AddOns, func(workload AuthoringWorkload) bool { return workload.ID == ref && workload.DefaultAlternative != "" })
			}) {
				return fmt.Errorf("blueprint profile %s optional workload %q is not an add-on of its blueprint goals", profile.ID, ref)
			}
		}
	}
	return nil
}
