package stackblueprint

import (
	"fmt"
	"slices"
	"sync"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/usecasecatalog"
)

// CatalogDigest identifies the choices in a portable document. Changing a
// renderer, an image, a starter profile or display copy alone does not
// invalidate a saved file. Approvals and evidence bind execution separately.
func CatalogDigest() (string, error) { return portableCatalogDigest() }

// The embedded release is immutable. Cache only the resulting digest so
// callers can never modify the catalog observed by another request.
var portableCatalogDigest = sync.OnceValues(func() (string, error) {
	_, picker, err := architecturev2.EmbeddedBlueprintPicker()
	if err != nil {
		return "", err
	}
	return choicesDigest(picker)
})

type portableGroup struct {
	Primary string `json:"primary"`
	Facts   Group  `json:"facts"`
	// The bindings below determine which module receives a setting or
	// profile. They influence projection even without an explicit selection.
	ProfileTargets      map[string]map[string]string `json:"profileTargets"`
	AcceleratorSettings map[string]string            `json:"acceleratorSettings"`
	Accelerators        map[string][]string          `json:"accelerators"`
}

func choicesDigest(picker architecturev2.BlueprintPicker) (string, error) {
	// A profile is a way to choose groups. Only the resulting choices,
	// not their source menu or its defaults, travel in the document.
	groups := make(map[string]portableGroup, len(picker.UseCases))
	for _, entry := range picker.UseCases {
		if entry.WorkloadRef == "" && len(entry.AddOns) == 0 {
			continue // A planned goal cannot be exported yet.
		}
		if _, exists := groups[entry.ID]; exists {
			return "", fmt.Errorf("duplicate blueprint group %q", entry.ID)
		}
		group, err := portableGroupFacts(entry)
		if err != nil {
			return "", err
		}
		groups[entry.ID] = group
	}
	return resolvedplan.CanonicalSHA256(struct {
		Schema string                   `json:"schema"`
		Groups map[string]portableGroup `json:"groups"`
	}{"stackkit.blueprint-choices/v1", groups})
}

func portableGroupFacts(entry usecasecatalog.UseCase) (portableGroup, error) {
	facts, err := describeGroup(entry, desiredIntent{}, "")
	if err != nil {
		return portableGroup{}, err
	}
	group := portableGroup{Primary: entry.WorkloadRef, Facts: facts, ProfileTargets: map[string]map[string]string{},
		AcceleratorSettings: map[string]string{}, Accelerators: map[string][]string{}}
	for _, setting := range entry.Settings {
		if _, exported := facts.Configuration[setting.ID]; exported && setting.AcceleratorProfileOf != "" {
			group.AcceleratorSettings[setting.ID] = setting.AcceleratorProfileOf
		}
	}
	primary := usecasecatalog.AuthoringWorkload{ID: entry.WorkloadRef, Alternatives: entry.Alternatives}
	for _, source := range append([]usecasecatalog.AuthoringWorkload{primary}, entry.AddOns...) {
		if source.ID == "" {
			continue
		}
		targets, err := profileTargets(source.ID)
		if err != nil {
			return portableGroup{}, err
		}
		group.ProfileTargets[source.ID] = targets
		for _, alternative := range source.Alternatives {
			for _, module := range alternative.Modules {
				profiles := sortedIDs(module.AcceleratorProfiles)
				if prior, ok := group.Accelerators[module.ID]; ok && !slices.Equal(prior, profiles) {
					return portableGroup{}, fmt.Errorf("inconsistent accelerator choices for %q", module.ID)
				}
				group.Accelerators[module.ID] = profiles
			}
		}
	}
	return group, nil
}
