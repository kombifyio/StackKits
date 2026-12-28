package stackspeccompletion

import (
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/pkg/models"
)

func validateCandidateSource(candidate map[string]any) *stackspecmigration.Blocker {
	value, exists := candidate["source"]
	if !exists {
		return nil
	}
	source, ok := value.(map[string]any)
	if !ok || len(source) != 1 || stringValue(source["kind"]) != "native-v2" {
		return &stackspecmigration.Blocker{
			Code:    "completion.candidate-source-forbidden",
			Field:   "completion.source",
			Message: "operator completion input may omit source or declare only the exact native-v2 draft source; migration lineage is synthesized by the adapter",
			RequiredInputs: []string{
				"source omitted", "source.kind=native-v2 without ref or migration",
			},
		}
	}
	return nil
}

func validateLegacySourceRef(raw string) *stackspecmigration.Blocker {
	ref := strings.TrimSpace(raw)
	valid := ref != "" && ref == raw && !strings.ContainsAny(ref, "\\?#") &&
		!strings.Contains(ref, "://") && !strings.HasPrefix(ref, "/") &&
		!strings.Contains(ref, ":") && path.Clean(ref) == ref && ref != "." && ref != ".." &&
		!strings.HasPrefix(ref, "../")
	if valid {
		return nil
	}
	return &stackspecmigration.Blocker{
		Code:           "completion.legacy-source-ref-invalid",
		Field:          "legacySourceRef",
		Message:        "legacySourceRef must be a portable, normalized relative POSIX path without traversal, URI, query, fragment, drive, or backslash syntax",
		RequiredInputs: []string{"portable relative legacy StackSpec reference"},
	}
}

func completionActionSatisfied(code string) bool {
	switch code {
	case "projection.complete-v2-spec":
		return true
	default:
		return false
	}
}

func completionWarningActionSatisfied(code string) bool {
	switch code {
	case "context.deprecated", "context.missing":
		return true
	default:
		return false
	}
}

func completionCanResolve(blockers []stackspecmigration.Blocker, target stackspecmigration.KitProfile) bool {
	if len(blockers) == 0 {
		return true
	}
	for _, blocker := range blockers {
		switch blocker.Code {
		case "modern.topology-required", "cloud.home-requires-modern":
			if target != stackspecmigration.KitProfileModern {
				return false
			}
		case "ha.availability-contract-required":
			// A complete candidate must prove the add-on below.
		default:
			return false
		}
	}
	return true
}

func validateExplicitCompletion(candidate map[string]any, target stackspecmigration.KitProfile, legacy *models.StackSpec) *stackspecmigration.Blocker {
	required := []string{
		"apiVersion", "kind", "metadata", "kit", "install", "generation",
		"system", "storage", "network", "sites", "nodes", "controlPlane",
		"capabilities", "addons", "access", "availability", "partitionPolicy",
		"workloads", "modules", "routes", "data",
	}
	missing := missingFields(candidate, required)
	if runtime := nestedString(candidate, "install", "runtime"); runtime == "docker" {
		if _, exists := candidate["container"]; !exists {
			missing = append(missing, "container")
		}
	}
	if target == stackspecmigration.KitProfileBasement || target == stackspecmigration.KitProfileModern {
		if _, exists := candidate["deviceEnrollment"]; !exists {
			missing = append(missing, "deviceEnrollment")
		}
	}
	if target == stackspecmigration.KitProfileModern {
		if _, exists := candidate["bridge"]; !exists {
			missing = append(missing, "bridge")
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return &stackspecmigration.Blocker{
			Code:           "completion.explicit-intent-incomplete",
			Field:          "completion",
			Message:        "completion candidate omits explicit topology, identity, data, exposure, or lifecycle decisions",
			RequiredInputs: missing,
		}
	}
	if legacy != nil && strings.EqualFold(strings.TrimSpace(legacy.StackKit), stackspecmigration.LegacyHAKitSlug) {
		return validateExplicitHA(candidate)
	}
	return nil
}

func validateExplicitHA(candidate map[string]any) *stackspecmigration.Blocker {
	availability := objectValue(candidate["availability"])
	ha := objectValue(objectValue(candidate["addons"])["ha"])
	requiredAvailability := []string{"enabled", "mode", "rpoSeconds", "rtoSeconds", "failureDomainSpread", "fencing"}
	missing := missingFields(availability, requiredAvailability)
	if enabled, _ := availability["enabled"].(bool); !enabled {
		missing = append(missing, "availability.enabled=true")
	}
	if enabled, _ := ha["enabled"].(bool); !enabled {
		missing = append(missing, "addons.ha.enabled=true")
	}
	controlPlane := objectValue(candidate["controlPlane"])
	mode := stringValue(controlPlane["mode"])
	if mode != "warm-standby" && mode != "quorum" {
		missing = append(missing, "controlPlane.mode=warm-standby|quorum")
	}
	members := stringList(controlPlane["members"])
	minimumMembers := 2
	if mode == "quorum" {
		minimumMembers = 3
	}
	if len(members) < minimumMembers {
		missing = append(missing, fmt.Sprintf("controlPlane.members(minItems=%d)", minimumMembers))
	}
	nodesByID := make(map[string]map[string]any)
	for _, node := range objectList(candidate["nodes"]) {
		nodesByID[stringValue(node["id"])] = node
	}
	failureDomains := make(map[string]struct{})
	for _, member := range members {
		node, exists := nodesByID[member]
		if !exists {
			missing = append(missing, "nodes[id="+member+"]")
			continue
		}
		if !containsString(stringList(node["roles"]), "controller") {
			missing = append(missing, "nodes[id="+member+"].roles contains controller")
		}
		domain := stringValue(node["failureDomain"])
		if domain == "" {
			missing = append(missing, "nodes[id="+member+"].failureDomain")
			continue
		}
		failureDomains[domain] = struct{}{}
	}
	spread, spreadSet := intValue(availability["failureDomainSpread"])
	if spreadSet && spread > len(failureDomains) {
		missing = append(missing, fmt.Sprintf("%d unique control-plane failure domains", spread))
	}
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	return &stackspecmigration.Blocker{
		Code:           "completion.ha-intent-incomplete",
		Field:          "completion.availability",
		Message:        "legacy ha-kit completion requires explicit HA add-on, objectives, topology and fencing intent",
		RequiredInputs: missing,
	}
}

func stringList(value any) []string {
	raw, _ := value.([]any)
	result := make([]string, 0, len(raw))
	for _, item := range raw {
		if text, ok := item.(string); ok {
			result = append(result, text)
		}
	}
	return result
}

func containsString(values []string, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}

func intValue(value any) (int, bool) {
	switch number := value.(type) {
	case json.Number:
		parsed, err := number.Int64()
		return int(parsed), err == nil
	case float64:
		return int(number), number == float64(int(number))
	case int:
		return number, true
	default:
		return 0, false
	}
}

func validateProjectionBindings(candidate map[string]any, projection stackspecmigration.NormalizedArchitecture) *stackspecmigration.Blocker {
	sites := objectList(candidate["sites"])
	if len(sites) != 1 {
		return bindingBlocker("completion.site-binding-mismatch", "completion.sites", "completion must preserve the projection's single Site binding", []string{projection.PrimarySite.ID})
	}
	if stringValue(sites[0]["id"]) != projection.PrimarySite.ID || stringValue(sites[0]["kind"]) != string(projection.PrimarySite.Kind) {
		return bindingBlocker("completion.site-binding-mismatch", "completion.sites[0]", "completion Site does not match the deterministic legacy projection", []string{projection.PrimarySite.ID, string(projection.PrimarySite.Kind)})
	}
	if authority := nestedString(candidate, "controlPlane", "authoritySiteRef"); authority != projection.AuthoritySiteRef {
		return bindingBlocker("completion.authority-binding-mismatch", "completion.controlPlane.authoritySiteRef", "completion authority does not match the deterministic legacy projection", []string{projection.AuthoritySiteRef})
	}
	for _, node := range objectList(candidate["nodes"]) {
		if stringValue(node["siteRef"]) != projection.NodeDefaults.SiteRef {
			return bindingBlocker("completion.node-site-binding-mismatch", "completion.nodes", "completion node locality does not match the deterministic legacy projection", []string{projection.NodeDefaults.SiteRef})
		}
		if projection.NodeDefaults.HardwareProfile != "" && nestedString(node, "hardware", "profile") != projection.NodeDefaults.HardwareProfile {
			return bindingBlocker("completion.hardware-binding-mismatch", "completion.nodes[*].hardware.profile", "completion hardware does not preserve the legacy Pi projection", []string{projection.NodeDefaults.HardwareProfile})
		}
	}
	return nil
}

func validateAmbiguousBindings(candidate map[string]any, target stackspecmigration.KitProfile, legacy *models.StackSpec) *stackspecmigration.Blocker {
	if target == stackspecmigration.KitProfileModern {
		if blocker := validateModernTopology(candidate); blocker != nil {
			return blocker
		}
	}
	if legacy == nil {
		return bindingBlocker("completion.legacy-missing", "legacy", "completion requires a losslessly read legacy StackSpec", []string{"v1 StackSpec"})
	}
	expectedKind, hardwareProfile, contextSet := legacyContextBinding(legacy.Context)
	if !contextSet {
		if target == stackspecmigration.KitProfileCloud {
			expectedKind = stackspecmigration.SiteKindCloud
		} else if target == stackspecmigration.KitProfileBasement {
			expectedKind = stackspecmigration.SiteKindHome
		}
	}
	if expectedKind != "" && !containsSiteKind(candidate, expectedKind) {
		return bindingBlocker("completion.context-site-binding-mismatch", "completion.sites", "completion topology discards the locality mapped from legacy context", []string{string(expectedKind)})
	}
	if target != stackspecmigration.KitProfileModern && expectedKind != siteKindForTarget(target) {
		return bindingBlocker("completion.context-target-conflict", "completion.sites", "legacy context locality conflicts with the explicit target KitProfile", []string{string(expectedKind), string(target)})
	}
	if hardwareProfile != "" && !preservesLegacyHardware(candidate, expectedKind, hardwareProfile, legacy.Nodes) {
		return bindingBlocker("completion.hardware-binding-mismatch", "completion.nodes[*].hardware.profile", "completion topology does not preserve the legacy Pi hardware binding", []string{hardwareProfile})
	}
	return nil
}

func validateModernTopology(candidate map[string]any) *stackspecmigration.Blocker {
	if !containsSiteKind(candidate, stackspecmigration.SiteKindHome) || !containsSiteKind(candidate, stackspecmigration.SiteKindCloud) {
		return bindingBlocker("completion.modern-sites-incomplete", "completion.sites", "Modern completion requires explicit home and cloud Sites", []string{"sites[kind=home]", "sites[kind=cloud]"})
	}
	authority := nestedString(candidate, "controlPlane", "authoritySiteRef")
	for _, site := range objectList(candidate["sites"]) {
		if stringValue(site["id"]) == authority && stringValue(site["kind"]) == string(stackspecmigration.SiteKindHome) {
			return nil
		}
	}
	return bindingBlocker("completion.modern-home-authority-required", "completion.controlPlane.authoritySiteRef", "Modern completion requires a home Site as control authority", []string{"home authority Site"})
}

func preservesLegacyHardware(candidate map[string]any, siteKind stackspecmigration.SiteKind, profile string, legacyNodes []models.NodeSpec) bool {
	nodes := objectList(candidate["nodes"])
	sites := siteKindsByID(candidate)
	if len(legacyNodes) > 0 {
		byID := make(map[string]map[string]any, len(nodes))
		for _, node := range nodes {
			byID[stringValue(node["id"])] = node
		}
		for _, legacyNode := range legacyNodes {
			node, exists := byID[strings.TrimSpace(legacyNode.Name)]
			if !exists || sites[stringValue(node["siteRef"])] != siteKind || nestedString(node, "hardware", "profile") != profile {
				return false
			}
		}
		return true
	}
	for _, node := range nodes {
		if sites[stringValue(node["siteRef"])] == siteKind && nestedString(node, "hardware", "profile") == profile {
			return true
		}
	}
	return false
}
