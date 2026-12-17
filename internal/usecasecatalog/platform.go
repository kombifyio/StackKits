package usecasecatalog

import (
	"fmt"
	"slices"
)

const PlatformSchema = "stackkits-platform-catalog/v1"

type PlatformCatalog struct {
	APIVersion string                   `json:"apiVersion"`
	Entries    map[string]PlatformEntry `json:"entries"`
}

type PlatformEntry struct {
	ID               string           `json:"id"`
	DisplayName      string           `json:"displayName"`
	Description      string           `json:"description"`
	Layer            string           `json:"layer"`
	Required         bool             `json:"required"`
	EnabledByDefault bool             `json:"enabledByDefault"`
	Kits             []string         `json:"kits"`
	Default          PlatformOption   `json:"default"`
	Alternatives     []PlatformOption `json:"alternatives"`
	Docs             string           `json:"docs,omitempty"`
}

type PlatformOption struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Note        string `json:"note,omitempty"`
	Realization string `json:"realization"`
	Pending     string `json:"pending,omitempty"`
	WorkloadRef string `json:"workloadRef,omitempty"`
	ModuleRef   string `json:"moduleRef,omitempty"`
	AddonRef    string `json:"addonRef,omitempty"`
	Activation  string `json:"activation,omitempty"`
}

func (c PlatformCatalog) Select(kit, id, value string) (PlatformOption, error) {
	entry, ok := c.Entries[id]
	if !ok || !slices.Contains(entry.Kits, kit) {
		return PlatformOption{}, fmt.Errorf("platform service %q is unavailable for %s", id, kit)
	}
	for _, option := range append([]PlatformOption{entry.Default}, entry.Alternatives...) {
		if option.ID != value {
			continue
		}
		if option.Realization != "install" {
			return PlatformOption{}, fmt.Errorf("%s=%s is recorded only: %s", id, value, option.Pending)
		}
		return option, nil
	}
	return PlatformOption{}, fmt.Errorf("unknown option %q for platform service %q", value, id)
}
