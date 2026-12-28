package stackblueprint

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/usecasecatalog"
)

// Profile lists the released profiles, or projects the selected profile into
// a portable document. This has no access to the caller's deployed home.
// Applying the profile still needs the ordinary local preview and approval.
func Profile(id, level string, optional []string) ([]byte, error) {
	_, catalog, err := architecturev2.EmbeddedBlueprintPicker()
	if err != nil {
		return nil, err
	}
	digest, err := CatalogDigest()
	if err != nil {
		return nil, err
	}
	if len(catalog.BlueprintProfiles) == 0 {
		return nil, fmt.Errorf("this release has no blueprint profiles")
	}
	if id == "" {
		if len(optional) != 0 {
			return nil, fmt.Errorf("optional workloads require a profile")
		}
		index := struct {
			APIVersion    string                            `json:"apiVersion"`
			CatalogDigest string                            `json:"catalogDigest"`
			Profiles      []usecasecatalog.BlueprintProfile `json:"profiles"`
		}{"stackkit.blueprint-profiles/v1", digest, catalog.BlueprintProfiles}
		raw, err := json.MarshalIndent(index, "", "  ")
		if err != nil {
			return nil, err
		}
		return append(raw, '\n'), nil
	}
	index := slices.IndexFunc(catalog.BlueprintProfiles, func(entry usecasecatalog.BlueprintProfile) bool { return entry.ID == id })
	if index < 0 {
		return nil, fmt.Errorf("this release has no blueprint profile %q", id)
	}
	if setupRank(level) < 0 {
		return nil, fmt.Errorf("choose clean, identity or tailored for the setup level")
	}
	profile := catalog.BlueprintProfiles[index]
	requested := map[string]bool{}
	for _, ref := range optional {
		if requested[ref] || !slices.Contains(profile.OptionalWorkloads, ref) {
			return nil, fmt.Errorf("unknown or repeated optional workload %q for profile %s", ref, id)
		}
		requested[ref] = true
	}
	// The catalog owns the default alternatives. Selection never infers
	// setup permission from the requirements of a chosen add-on.
	workloads := map[string]any{}
	for _, goal := range profile.BlueprintGoals {
		i := slices.IndexFunc(catalog.UseCases, func(entry usecasecatalog.UseCase) bool { return entry.ID == goal })
		if i < 0 {
			return nil, fmt.Errorf("profile %s requires unavailable use case %s", id, goal)
		}
		entry := catalog.UseCases[i]
		if entry.WorkloadRef == "" || entry.DefaultAlternative == "" {
			return nil, fmt.Errorf("profile %s has no default application for %s", id, goal)
		}
		workloads[entry.WorkloadRef] = map[string]any{"alternative": entry.DefaultAlternative}
		for _, addOn := range entry.AddOns {
			if requested[addOn.ID] {
				if addOn.DefaultAlternative == "" {
					return nil, fmt.Errorf("profile %s has no default application for %s", id, addOn.ID)
				}
				workloads[addOn.ID] = map[string]any{"alternative": addOn.DefaultAlternative}
				delete(requested, addOn.ID)
			}
		}
	}
	if len(requested) != 0 || len(workloads) == 0 {
		return nil, fmt.Errorf("profile %s has an incomplete release catalog", id)
	}
	intent := decodeIntent(map[string]any{"workloads": workloads})
	if len(intent.Workloads) != len(workloads) {
		return nil, fmt.Errorf("profile %s contains invalid choices", id)
	}
	return projectBlueprint(digest, catalog.UseCases, intent, level)
}
