package architecturev2

import (
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/internal/productkits"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
)

func validateInitialAuthoringContractVersion(authoring map[string]any, profile stackspecmigration.KitProfile) (string, error) {
	contractVersion, ok := authoring["contractVersion"].(string)
	if !ok || contractVersion != initialAuthoringContractVersion {
		return "", resolveError(
			ErrAuthorityLoad,
			fmt.Sprintf("%s Definition authoring.contractVersion is %v, want exact supported version %s", profile, authoring["contractVersion"], initialAuthoringContractVersion),
			nil,
		)
	}
	return contractVersion, nil
}

func isCanonicalProductKitProfile(profile stackspecmigration.KitProfile) bool {
	return productkits.IsActive(string(profile))
}

func validateDefinitionProfile(definition resolvedplan.KitDefinition, profile stackspecmigration.KitProfile) error {
	if definition == nil {
		return resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition is nil", profile), nil)
	}
	metadata, ok := definition["metadata"].(map[string]any)
	if !ok || metadata == nil {
		return resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition has no metadata object", profile), nil)
	}
	slug, ok := metadata["slug"].(string)
	if !ok || slug != string(profile) {
		return resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition metadata.slug is %v", profile, metadata["slug"]), nil)
	}
	return nil
}

func decodeRequiredInitialOverrides(authoring map[string]any, profile stackspecmigration.KitProfile) ([]string, error) {
	raw, exists := authoring["requiredOverrides"]
	if !exists {
		return nil, resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition authoring.requiredOverrides is missing", profile), nil)
	}
	var values []string
	switch typed := raw.(type) {
	case []any:
		values = make([]string, 0, len(typed))
		for index, value := range typed {
			path, ok := value.(string)
			if !ok || strings.TrimSpace(path) == "" {
				return nil, resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition authoring.requiredOverrides[%d] is not a non-empty string", profile, index), nil)
			}
			values = append(values, path)
		}
	case []string:
		values = append([]string(nil), typed...)
	default:
		return nil, resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition authoring.requiredOverrides is not a list", profile), nil)
	}

	seen := make(map[string]struct{}, len(values))
	for _, path := range values {
		if path != initialOverrideMetadataName && path != initialOverrideNetworkDomainBase {
			return nil, resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition requires unsupported init override %q", profile, path), nil)
		}
		if _, duplicate := seen[path]; duplicate {
			return nil, resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition repeats init override %q", profile, path), nil)
		}
		seen[path] = struct{}{}
	}
	return values, nil
}

func applyInstallComputeTier(spec map[string]any, definition resolvedplan.KitDefinition, computeTier string) error {
	computeTier = strings.TrimSpace(computeTier)
	if computeTier == "" {
		return nil
	}
	switch computeTier {
	case installComputeTierStandard, installComputeTierLow, installComputeTierHigh:
	default:
		return resolveError(ErrInvalidStackSpec, fmt.Sprintf("install.computeTier %q is not a declared product graph", computeTier), nil)
	}
	graph, declared := kitComputeTierGraph(definition, computeTier)
	if !declared {
		if computeTier == installComputeTierStandard {
			if err := setNestedString(spec, computeTier, "install", "computeTier"); err != nil {
				return resolveError(ErrAuthorityLoad, "apply install.computeTier override: "+err.Error(), err)
			}
			return nil
		}
		return resolveError(ErrInvalidStackSpec, fmt.Sprintf("install.computeTier %q has no declared kit graph", computeTier), nil)
	}
	if err := setNestedString(spec, computeTier, "install", "computeTier"); err != nil {
		return resolveError(ErrAuthorityLoad, "apply install.computeTier override: "+err.Error(), err)
	}
	if graph.platformManagement == "standalone" {
		if err := setNestedString(spec, "standalone", "install", "platform", "management"); err != nil {
			return resolveError(ErrAuthorityLoad, "apply install.platform.management override: "+err.Error(), err)
		}
		if err := setNestedBool(spec, true, "install", "platform", "fallbackAllowed"); err != nil {
			return resolveError(ErrAuthorityLoad, "apply install.platform.fallbackAllowed override: "+err.Error(), err)
		}
	}
	if len(graph.enableCapabilities) > 0 {
		if err := appendNestedStringList(spec, graph.enableCapabilities, "capabilities", "enable"); err != nil {
			return resolveError(ErrAuthorityLoad, "apply computeTier enableCapabilities: "+err.Error(), err)
		}
	}
	return nil
}

type authoringComputeTierGraph struct {
	platformManagement string
	enableCapabilities []string
}

func kitComputeTierGraph(definition resolvedplan.KitDefinition, tier string) (authoringComputeTierGraph, bool) {
	graphs, _ := definition["computeTierGraphs"].(map[string]any)
	if graphs == nil {
		return authoringComputeTierGraph{}, false
	}
	raw, _ := graphs[tier].(map[string]any)
	if raw == nil {
		return authoringComputeTierGraph{}, false
	}
	graph := authoringComputeTierGraph{platformManagement: strings.TrimSpace(fmt.Sprint(raw["platformManagement"]))}
	switch enable := raw["enableCapabilities"].(type) {
	case []any:
		for _, value := range enable {
			if id, ok := value.(string); ok && strings.TrimSpace(id) != "" {
				graph.enableCapabilities = append(graph.enableCapabilities, strings.TrimSpace(id))
			}
		}
	case []string:
		for _, id := range enable {
			if strings.TrimSpace(id) != "" {
				graph.enableCapabilities = append(graph.enableCapabilities, strings.TrimSpace(id))
			}
		}
	}
	return graph, graph.platformManagement != ""
}

func applyHardwareProfile(spec map[string]any, profile string) error {
	profile = strings.TrimSpace(profile)
	if profile == "" {
		return nil
	}
	switch profile {
	case "standard", "pi", "gpu", "storage":
	default:
		return resolveError(ErrInvalidStackSpec, fmt.Sprintf("nodes[0].hardware.profile %q is not a declared device class", profile), nil)
	}
	nodes, ok := spec["nodes"].([]any)
	if !ok || len(nodes) == 0 {
		return resolveError(ErrAuthorityLoad, "Definition authoring.initialSpec has no nodes to receive hardware.profile", nil)
	}
	node, ok := nodes[0].(map[string]any)
	if !ok || node == nil {
		return resolveError(ErrAuthorityLoad, "Definition authoring.initialSpec nodes[0] is not an object", nil)
	}
	hardware, _ := node["hardware"].(map[string]any)
	if hardware == nil {
		hardware = map[string]any{}
		node["hardware"] = hardware
	}
	hardware["profile"] = profile
	return nil
}

func enforceRequiredInitialOverrides(required []string, overrides AuthoringOverrides) error {
	for _, path := range required {
		var value string
		switch path {
		case initialOverrideMetadataName:
			value = overrides.Name
		case initialOverrideNetworkDomainBase:
			value = overrides.DomainBase
		default:
			return resolveError(ErrAuthorityLoad, fmt.Sprintf("unsupported required init override %q", path), nil)
		}
		if strings.TrimSpace(value) == "" {
			return resolveError(ErrInvalidStackSpec, fmt.Sprintf("required init override %s is missing", path), nil)
		}
	}
	return nil
}

// applyOwnerNtfyNotifications writes the owner's ntfy channel into
// spec.notifications. The event allowlist and server default stay with CUE.
func applyOwnerNtfyNotifications(spec map[string]any, topic, serverURL string) {
	topic = strings.TrimSpace(topic)
	if topic == "" {
		return
	}
	ntfy := map[string]any{"topic": topic}
	if serverURL = strings.TrimSpace(serverURL); serverURL != "" {
		ntfy["serverUrl"] = serverURL
	}
	spec["notifications"] = map[string]any{
		"channels": []any{map[string]any{"name": "ntfy", "type": "ntfy", "ntfy": ntfy}},
	}
}
