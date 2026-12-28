package stackblueprint

import (
	"fmt"
	"io/fs"
	"slices"
)

const BindingAPIVersion = "stackkit.binding/v1"

// Binding holds the receiving household's local decisions for one blueprint.
type Binding struct {
	APIVersion          string                       `json:"apiVersion"`
	Kind                string                       `json:"kind"`
	Kit                 string                       `json:"kit"`
	Name                string                       `json:"name,omitempty"`
	Domain              string                       `json:"domain,omitempty"`
	Timezone            string                       `json:"timezone,omitempty"`
	Locale              string                       `json:"locale,omitempty"`
	SetupLevel          string                       `json:"setupLevel,omitempty"`
	WorkloadSetupLevels map[string]string            `json:"workloadSetupLevels,omitempty"`
	Nodes               map[string]BoundNode         `json:"nodes"`
	Placements          map[string]string            `json:"placements"`
	Storage             map[string]string            `json:"storage"`
	Capabilities        []string                     `json:"capabilities"`
	CredentialSlots     map[string]map[string]string `json:"credentialSlots"`
	CoLocations         []CoLocation                 `json:"coLocations"`
	Omit                Omissions                    `json:"omit"`
	Consents            []string                     `json:"consents"`
}

type BoundNode struct {
	Site  string   `json:"site,omitempty"`
	Roles []string `json:"roles"`
}

type CoLocation struct {
	Node      string   `json:"node"`
	Roles     []string `json:"roles"`
	Confirmed bool     `json:"confirmed"`
}

type Omissions struct {
	Roles       []string `json:"roles"`
	Groups      []string `json:"groups"`
	Workloads   []string `json:"workloads"`
	Preferences []string `json:"preferences"`
}

// ParseBinding decodes a binding and fills every container, so the repair
// patches of a preview always apply to the binding the preview returns.
func ParseBinding(data []byte) (Binding, error) {
	var binding Binding
	if err := parseDocument(data, "foundation/deployment_binding.cue", "DeploymentBinding", &binding); err != nil {
		return Binding{}, err
	}
	fill(&binding.Nodes)
	fill(&binding.Placements)
	fill(&binding.Storage)
	fill(&binding.CredentialSlots)
	for id, node := range binding.Nodes {
		node.Roles = uniqueSorted(node.Roles)
		binding.Nodes[id] = node
	}
	if binding.CoLocations == nil {
		binding.CoLocations = []CoLocation{}
	}
	for index := range binding.CoLocations {
		binding.CoLocations[index].Roles = uniqueSorted(binding.CoLocations[index].Roles)
	}
	for _, list := range []*[]string{
		&binding.Capabilities, &binding.Consents, &binding.Omit.Roles, &binding.Omit.Groups,
		&binding.Omit.Workloads, &binding.Omit.Preferences,
	} {
		*list = uniqueSorted(*list)
	}
	return binding, nil
}

// ReadBindingFile reads one regular binding file from a caller-chosen root.
func ReadBindingFile(workspace fs.FS, path string) (Binding, error) {
	data, err := readRegular(workspace, path, MaxBytes)
	if err != nil {
		return Binding{}, fmt.Errorf("read DeploymentBinding: %w", err)
	}
	return ParseBinding(data)
}

func (b Binding) confirms(node string, roles []string) bool {
	return slices.ContainsFunc(b.CoLocations, func(entry CoLocation) bool {
		return entry.Confirmed && entry.Node == node && subset(roles, entry.Roles)
	})
}

func fill[K comparable, V any](target *map[K]V) {
	if *target == nil {
		*target = map[K]V{}
	}
}

func uniqueSorted(values []string) []string { return slices.Compact(sortedIDs(values)) }

func subset(values, of []string) bool {
	return !slices.ContainsFunc(values, func(value string) bool { return !slices.Contains(of, value) })
}
