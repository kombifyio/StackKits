package architecturev2

import (
	"fmt"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/usecasecatalog"
)

// Declared public Configure descriptors enforce their types and bounds. Other
// existing CLI JSON inputs retain their CUE-owned validation contract.
func validatePublicConfigurationSettings(catalog resolvedplan.Catalog, workloadID, alternativeID string, settings map[string]any) error {
	if len(settings) == 0 {
		return nil
	}
	var application map[string]any
	moduleRef := ""
	for _, workload := range catalog.Workloads {
		metadata, _ := workload["metadata"].(map[string]any)
		if metadata["id"] != workloadID {
			continue
		}
		alternatives, _ := workload["alternatives"].([]any)
		for _, raw := range alternatives {
			alternative, _ := raw.(map[string]any)
			if alternative["id"] != alternativeID {
				continue
			}
			moduleRef, _ = alternative["moduleRef"].(string)
			application = alternative
		}
	}
	if raw, selected := settings[resolvedplan.ComponentReleaseSetting]; selected {
		choice, ok := resolvedplan.CatalogComponentReleaseChoice(catalog, moduleRef)
		override, decoded := resolvedplan.DecodeComponentReleaseSetting(raw)
		if !ok {
			return resolveError(ErrInvalidStackSpec, fmt.Sprintf("%s admits no release choice", workloadID), nil)
		}
		if !decoded {
			return resolveError(ErrInvalidStackSpec, fmt.Sprintf("the release setting of %s requires exactly {version, ref, digest, tested}", workloadID), nil)
		}
		if _, err := resolvedplan.EvaluateComponentRelease(choice, override); err != nil {
			return resolveError(ErrInvalidStackSpec, fmt.Sprintf("release of %s: %v", workloadID, err), nil)
		}
	}
	if raw, selected := settings[resolvedplan.ComponentReleasesSetting]; selected {
		if err := resolvedplan.CheckComponentReleases(resolvedplan.CatalogCompanionReleases(catalog, moduleRef), raw); err != nil {
			return resolveError(ErrInvalidStackSpec, fmt.Sprintf("the %s setting of %s: %v", resolvedplan.ComponentReleasesSetting, workloadID, err), nil)
		}
	}
	if key, err := usecasecatalog.CheckConfigurationSettings(application, settings); err != nil {
		return resolveError(ErrInvalidStackSpec, fmt.Sprintf("setting %q of %s %v", key, workloadID, err), nil)
	}
	return nil
}
