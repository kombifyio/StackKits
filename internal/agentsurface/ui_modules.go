package agentsurface

import (
	"fmt"
	"regexp"
	"strings"
)

const (
	UIModuleSurfaceDashboard = "dashboard"
	UIModuleSurfaceA2UICard  = "a2ui_card"

	uiModuleMaxBindings   = 16
	uiModuleMaxSlots      = 32
	uiModuleMaxActions    = 16
	uiModuleMaxResourceID = 64
	uiModuleMaxSurfaces   = 3
	uiModuleMaxActuators  = 6
)

// UIModule is one first-party kombify UI module unlocked with a use case's
// agent surface (kombify.capability-ui-modules.v1). It never carries
// executable UI: moduleType stays in the closed first-party allowlist.
type UIModule struct {
	ID                  string              `json:"id"`
	Surface             string              `json:"surface"`
	ModuleType          string              `json:"moduleType"`
	TargetDashboard     string              `json:"targetDashboard,omitempty"`
	AutoPlace           string              `json:"autoPlace"`
	Primary             bool                `json:"primary"`
	DefaultSize         string              `json:"defaultSize,omitempty"`
	TitleKey            string              `json:"titleKey,omitempty"`
	Surfaces            []string            `json:"surfaces,omitempty"`
	DataBinding         UIModuleDataBinding `json:"dataBinding"`
	Actions             []UIModuleAction    `json:"actions,omitempty"`
	StatusOnlyActuators []string            `json:"statusOnlyActuators,omitempty"`
}

type UIModuleDataBinding struct {
	Mode                   string                `json:"mode"`
	Source                 string                `json:"source"`
	ResourceIDs            []string              `json:"resourceIds,omitempty"`
	InternalPath           string                `json:"internalPath,omitempty"`
	MediaDelivery          string                `json:"mediaDelivery,omitempty"`
	MCPResourceURI         string                `json:"mcpResourceUri,omitempty"`
	ReadOperationID        string                `json:"readOperationId,omitempty"`
	Slots                  []UIModuleSlotMapping `json:"slots,omitempty"`
	RefreshIntervalSeconds int                   `json:"refreshIntervalSeconds,omitempty"`
}

type UIModuleSlotMapping struct {
	Slot          string `json:"slot"`
	FieldPath     string `json:"fieldPath"`
	ValueType     string `json:"valueType"`
	Unit          string `json:"unit,omitempty"`
	LabelKey      string `json:"labelKey,omitempty"`
	EmptyBehavior string `json:"emptyBehavior,omitempty"`
}

// UIModuleAction is one reversible action binding. Exactly one of TargetID or
// TargetFieldPath is set; labels and icons are always renderer-derived.
type UIModuleAction struct {
	ActionType      string `json:"actionType"`
	LabelSource     string `json:"labelSource"`
	TargetID        string `json:"targetId,omitempty"`
	TargetFieldPath string `json:"targetFieldPath,omitempty"`
	OperationID     string `json:"operationId,omitempty"`
}

var (
	uiModuleIDPattern             = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,127}$`)
	uiModuleMessageKeyPattern     = regexp.MustCompile(`^[a-z][a-z0-9._-]{1,127}$`)
	uiModuleSlotPattern           = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
	uiModuleFieldPathPattern      = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*(\.[a-zA-Z_][a-zA-Z0-9_]*){0,7}$`)
	uiModuleInternalPathPattern   = regexp.MustCompile(`^/[a-zA-Z0-9/_-]{1,200}$`)
	uiModuleMCPResourceURIPattern = regexp.MustCompile("^[a-z][a-z0-9+.-]{1,31}://[^\\s<>\"{}|\\\\^`]{1,256}$")
	uiModuleOperationIDPattern    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)
	uiModuleUnitPattern           = regexp.MustCompile(`^[A-Za-z0-9%°/._-]{1,24}$`)
	uiModuleHighRiskPattern       = regexp.MustCompile(`^(lock|alarm_control_panel|alarm|cover\.gate|gate|garage|siren|disarm|security_panel|door_lock)(\.|:|_|-|$)`)
)

var (
	uiModuleSurfaces = stringSet(UIModuleSurfaceDashboard, UIModuleSurfaceA2UICard)

	uiModuleDefaultSizes = stringSet("S", "M", "L", "compact", "wide", "large")

	uiModuleChatSurfaces = stringSet("companion_studio", "floating_panel", "mobile_companion")

	uiModuleStatusOnlyActuatorTypes = stringSet(
		"lock", "alarm_control_panel", "gate", "garage", "siren", "security_panel",
	)

	uiModuleDashboardTypes = stringSet(
		"smart_home.room", "media.stage", "feed.alerts", "monitoring.status",
		"paperwork.household", "ai.budgets", "companion.omnibar",
		"primitive.value", "primitive.list", "primitive.toggle_group",
		"primitive.note", "primitive.app_link",
	)

	uiModuleA2UITypes = stringSet(
		"a2ui.summary", "a2ui.artifact", "a2ui.status_card", "a2ui.metric_card",
		"a2ui.list_card", "a2ui.action_card", "a2ui.media_card", "a2ui.device_card",
	)

	uiModuleTargetDashboards = stringSet("household", "media", "monitoring")

	uiModuleAutoPlacePolicies = stringSet("auto_with_undo", "picker_only")

	uiModuleDataSources = stringSet(
		"home.state", "media.space", "notifications.feed", "monitoring.fleet",
		"paperwork.household", "paperwork.lists", "ai.budgets", "static.note",
		"internal.route", "connector.resource", "connector.tool_read",
	)

	uiModuleSlotValueTypes = stringSet(
		"string", "number", "boolean", "enum", "timestamp", "duration",
		"list_item", "status_badge",
	)

	uiModuleEmptyBehaviors = stringSet("hide", "dash", "zero")

	uiModuleMediaDeliveries = stringSet("none", "direct_origin_or_signed_edge")

	uiModuleActionTypes = stringSet(
		"light.toggle", "light.brightness", "switch.toggle", "scene.activate",
		"climate.set_temperature", "media.play_pause", "media.volume",
		"media.announce", "toggle.set",
	)

	// uiModuleReadOnlyTypes accept no actions[]: the renderer has nothing
	// reversible to bind, and high-risk actuators stay status-only.
	uiModuleReadOnlyTypes = stringSet(
		"primitive.value", "primitive.list", "primitive.note", "primitive.app_link",
		"monitoring.status", "feed.alerts", "paperwork.household", "ai.budgets",
		"a2ui.summary", "a2ui.artifact", "a2ui.status_card", "a2ui.metric_card",
		"a2ui.list_card",
	)
)

func stringSet(values ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for _, value := range values {
		out[value] = struct{}{}
	}
	return out
}

// ValidateUIModules is the fail-closed admission check for one capability
// bundle's uiModules[]: allowlists, cross-entry uniqueness and the
// security-only rules that a JSON Schema cannot express per bundle.
func ValidateUIModules(modules []UIModule) error {
	if len(modules) > uiModuleMaxBindings {
		return fmt.Errorf("uiModules has %d entries, want at most %d", len(modules), uiModuleMaxBindings)
	}
	ids := make(map[string]int, len(modules))
	primaries := make(map[string]string, len(modules))
	for i, module := range modules {
		where := fmt.Sprintf("uiModules[%d]", i)
		if module.ID != "" {
			where = fmt.Sprintf("uiModules[%d] (%s)", i, module.ID)
		}
		if !uiModuleIDPattern.MatchString(module.ID) {
			return fmt.Errorf("%s: id %q does not match %s", where, module.ID, uiModuleIDPattern)
		}
		if previous, duplicate := ids[module.ID]; duplicate {
			return fmt.Errorf("%s: duplicate id %q (also uiModules[%d])", where, module.ID, previous)
		}
		ids[module.ID] = i

		if _, ok := uiModuleSurfaces[module.Surface]; !ok {
			return fmt.Errorf("%s: unknown surface %q", where, module.Surface)
		}
		switch module.Surface {
		case UIModuleSurfaceDashboard:
			if _, ok := uiModuleDashboardTypes[module.ModuleType]; !ok {
				return fmt.Errorf("%s: moduleType %q is not a dashboard module", where, module.ModuleType)
			}
			if _, ok := uiModuleTargetDashboards[module.TargetDashboard]; !ok {
				return fmt.Errorf("%s: dashboard module requires targetDashboard household|media|monitoring, got %q", where, module.TargetDashboard)
			}
			if _, ok := uiModuleAutoPlacePolicies[module.AutoPlace]; !ok {
				return fmt.Errorf("%s: unknown autoPlace %q", where, module.AutoPlace)
			}
			if len(module.Surfaces) > 0 {
				return fmt.Errorf("%s: surfaces is only allowed for a2ui_card", where)
			}
			if module.Primary {
				if module.AutoPlace != "auto_with_undo" {
					return fmt.Errorf("%s: primary module requires autoPlace auto_with_undo, got %q", where, module.AutoPlace)
				}
				if previous, taken := primaries[module.TargetDashboard]; taken {
					return fmt.Errorf("%s: targetDashboard %q already has primary module %q", where, module.TargetDashboard, previous)
				}
				primaries[module.TargetDashboard] = module.ID
			}
		case UIModuleSurfaceA2UICard:
			if _, ok := uiModuleA2UITypes[module.ModuleType]; !ok {
				return fmt.Errorf("%s: moduleType %q is not an A2UI live card", where, module.ModuleType)
			}
			if module.TargetDashboard != "" {
				return fmt.Errorf("%s: a2ui_card forbids targetDashboard, got %q", where, module.TargetDashboard)
			}
			if module.AutoPlace != "picker_only" {
				return fmt.Errorf("%s: a2ui_card requires autoPlace picker_only, got %q", where, module.AutoPlace)
			}
			if module.Primary {
				return fmt.Errorf("%s: a2ui_card cannot be primary", where)
			}
			if err := validateUIModuleChatSurfaces(module); err != nil {
				return fmt.Errorf("%s: %w", where, err)
			}
		}

		if module.DefaultSize != "" {
			if _, ok := uiModuleDefaultSizes[module.DefaultSize]; !ok {
				return fmt.Errorf("%s: unknown defaultSize %q", where, module.DefaultSize)
			}
		}
		if module.TitleKey != "" && !uiModuleMessageKeyPattern.MatchString(module.TitleKey) {
			return fmt.Errorf("%s: titleKey %q does not match %s", where, module.TitleKey, uiModuleMessageKeyPattern)
		}
		if err := validateUIModuleDataBinding(module); err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}

		if _, readOnly := uiModuleReadOnlyTypes[module.ModuleType]; readOnly && len(module.Actions) > 0 {
			return fmt.Errorf("%s: read-only moduleType %q accepts no actions", where, module.ModuleType)
		}
		if len(module.Actions) > uiModuleMaxActions {
			return fmt.Errorf("%s: %d actions, want at most %d", where, len(module.Actions), uiModuleMaxActions)
		}
		for j, action := range module.Actions {
			if err := validateUIModuleAction(action); err != nil {
				return fmt.Errorf("%s.actions[%d]: %w", where, j, err)
			}
		}

		if len(module.StatusOnlyActuators) > uiModuleMaxActuators {
			return fmt.Errorf("%s: %d statusOnlyActuators, want at most %d", where, len(module.StatusOnlyActuators), uiModuleMaxActuators)
		}
		seenActuators := make(map[string]struct{}, len(module.StatusOnlyActuators))
		for _, actuator := range module.StatusOnlyActuators {
			if _, ok := uiModuleStatusOnlyActuatorTypes[actuator]; !ok {
				return fmt.Errorf("%s: unknown statusOnlyActuator %q", where, actuator)
			}
			if _, duplicate := seenActuators[actuator]; duplicate {
				return fmt.Errorf("%s: duplicate statusOnlyActuator %q", where, actuator)
			}
			seenActuators[actuator] = struct{}{}
		}
	}
	return nil
}

func validateUIModuleChatSurfaces(module UIModule) error {
	if len(module.Surfaces) == 0 {
		return nil
	}
	if len(module.Surfaces) > uiModuleMaxSurfaces {
		return fmt.Errorf("%d surfaces, want at most %d", len(module.Surfaces), uiModuleMaxSurfaces)
	}
	seen := make(map[string]struct{}, len(module.Surfaces))
	for _, surface := range module.Surfaces {
		if _, ok := uiModuleChatSurfaces[surface]; !ok {
			return fmt.Errorf("unknown chat surface %q", surface)
		}
		if _, duplicate := seen[surface]; duplicate {
			return fmt.Errorf("duplicate chat surface %q", surface)
		}
		seen[surface] = struct{}{}
	}
	return nil
}

func validateUIModuleDataBinding(module UIModule) error {
	binding := module.DataBinding
	if binding.Mode != "model_free" {
		return fmt.Errorf("dataBinding.mode must be model_free, got %q", binding.Mode)
	}
	if _, ok := uiModuleDataSources[binding.Source]; !ok {
		return fmt.Errorf("dataBinding.source %q is not a model-free source", binding.Source)
	}

	if len(binding.ResourceIDs) > uiModuleMaxResourceID {
		return fmt.Errorf("dataBinding.resourceIds has %d entries, want at most %d", len(binding.ResourceIDs), uiModuleMaxResourceID)
	}
	seen := make(map[string]struct{}, len(binding.ResourceIDs))
	for _, resourceID := range binding.ResourceIDs {
		if resourceID == "" || len(resourceID) > 160 || strings.ContainsAny(resourceID, " \t\r\n") {
			return fmt.Errorf("dataBinding.resourceIds entry %q must be 1-160 non-space characters", resourceID)
		}
		switch resourceID {
		case "*", "**", "all", "ALL":
			return fmt.Errorf("dataBinding.resourceIds entry %q is a wildcard", resourceID)
		}
		if _, duplicate := seen[resourceID]; duplicate {
			return fmt.Errorf("dataBinding.resourceIds entry %q is duplicated", resourceID)
		}
		seen[resourceID] = struct{}{}
	}

	if binding.InternalPath != "" {
		if strings.HasPrefix(binding.InternalPath, "//") || !uiModuleInternalPathPattern.MatchString(binding.InternalPath) {
			return fmt.Errorf("dataBinding.internalPath %q is not a relative internal route", binding.InternalPath)
		}
	}
	if binding.MediaDelivery != "" {
		if _, ok := uiModuleMediaDeliveries[binding.MediaDelivery]; !ok {
			return fmt.Errorf("dataBinding.mediaDelivery %q is not allowed", binding.MediaDelivery)
		}
	}
	if binding.MCPResourceURI != "" {
		if err := validateMCPResourceURI(binding.MCPResourceURI); err != nil {
			return err
		}
	}
	if binding.ReadOperationID != "" && !uiModuleOperationIDPattern.MatchString(binding.ReadOperationID) {
		return fmt.Errorf("dataBinding.readOperationId %q does not match %s", binding.ReadOperationID, uiModuleOperationIDPattern)
	}
	if binding.RefreshIntervalSeconds != 0 && (binding.RefreshIntervalSeconds < 15 || binding.RefreshIntervalSeconds > 86400) {
		return fmt.Errorf("dataBinding.refreshIntervalSeconds %d must be 15..86400", binding.RefreshIntervalSeconds)
	}

	if len(binding.Slots) > uiModuleMaxSlots {
		return fmt.Errorf("dataBinding.slots has %d entries, want at most %d", len(binding.Slots), uiModuleMaxSlots)
	}
	for j, slot := range binding.Slots {
		slotWhere := fmt.Sprintf("dataBinding.slots[%d]", j)
		if !uiModuleSlotPattern.MatchString(slot.Slot) {
			return fmt.Errorf("%s: slot %q does not match %s", slotWhere, slot.Slot, uiModuleSlotPattern)
		}
		if !uiModuleFieldPathPattern.MatchString(slot.FieldPath) {
			return fmt.Errorf("%s: fieldPath %q does not match %s", slotWhere, slot.FieldPath, uiModuleFieldPathPattern)
		}
		if _, ok := uiModuleSlotValueTypes[slot.ValueType]; !ok {
			return fmt.Errorf("%s: unknown valueType %q", slotWhere, slot.ValueType)
		}
		if slot.Unit != "" && !uiModuleUnitPattern.MatchString(slot.Unit) {
			return fmt.Errorf("%s: unit %q does not match %s", slotWhere, slot.Unit, uiModuleUnitPattern)
		}
		if slot.LabelKey != "" && !uiModuleMessageKeyPattern.MatchString(slot.LabelKey) {
			return fmt.Errorf("%s: labelKey %q does not match %s", slotWhere, slot.LabelKey, uiModuleMessageKeyPattern)
		}
		if slot.EmptyBehavior != "" {
			if _, ok := uiModuleEmptyBehaviors[slot.EmptyBehavior]; !ok {
				return fmt.Errorf("%s: unknown emptyBehavior %q", slotWhere, slot.EmptyBehavior)
			}
		}
	}

	switch binding.Source {
	case "connector.resource", "connector.tool_read":
		if len(binding.Slots) == 0 {
			return fmt.Errorf("dataBinding.source %s requires at least one slot", binding.Source)
		}
	}
	if binding.Source == "connector.tool_read" && binding.ReadOperationID == "" {
		return fmt.Errorf("dataBinding.source connector.tool_read requires readOperationId")
	}
	if binding.Source == "internal.route" && binding.InternalPath == "" {
		return fmt.Errorf("dataBinding.source internal.route requires internalPath")
	}
	if binding.Source == "connector.resource" && binding.MCPResourceURI == "" {
		return fmt.Errorf("dataBinding.source connector.resource requires mcpResourceUri")
	}
	if module.ModuleType == "primitive.app_link" {
		if binding.Source != "internal.route" {
			return fmt.Errorf("primitive.app_link requires dataBinding.source internal.route, got %q", binding.Source)
		}
		if binding.InternalPath == "" {
			return fmt.Errorf("primitive.app_link requires dataBinding.internalPath")
		}
	}
	return nil
}

func validateUIModuleAction(action UIModuleAction) error {
	if _, ok := uiModuleActionTypes[action.ActionType]; !ok {
		return fmt.Errorf("unknown actionType %q", action.ActionType)
	}
	if action.LabelSource != "renderer_derived" {
		return fmt.Errorf("labelSource must be renderer_derived, got %q", action.LabelSource)
	}
	hasTargetID := action.TargetID != ""
	hasFieldPath := action.TargetFieldPath != ""
	if hasTargetID == hasFieldPath {
		return fmt.Errorf("exactly one of targetId or targetFieldPath is required")
	}
	if hasTargetID {
		if len(action.TargetID) > 160 {
			return fmt.Errorf("targetId %q is longer than 160 characters", action.TargetID)
		}
		if uiModuleHighRiskPattern.MatchString(action.TargetID) {
			return fmt.Errorf("high-risk actuator %q is status-only", action.TargetID)
		}
	}
	if hasFieldPath && !uiModuleFieldPathPattern.MatchString(action.TargetFieldPath) {
		return fmt.Errorf("targetFieldPath %q does not match %s", action.TargetFieldPath, uiModuleFieldPathPattern)
	}
	if action.OperationID != "" && !uiModuleOperationIDPattern.MatchString(action.OperationID) {
		return fmt.Errorf("operationId %q does not match %s", action.OperationID, uiModuleOperationIDPattern)
	}
	return nil
}

func validateMCPResourceURI(uri string) error {
	if !uiModuleMCPResourceURIPattern.MatchString(uri) {
		return fmt.Errorf("dataBinding.mcpResourceUri %q does not match %s", uri, uiModuleMCPResourceURIPattern)
	}
	lower := strings.ToLower(uri)
	for _, scheme := range []string{"javascript:", "data:", "file:"} {
		if strings.HasPrefix(lower, scheme) {
			return fmt.Errorf("dataBinding.mcpResourceUri %q uses forbidden scheme %s", uri, scheme)
		}
	}
	for _, forbidden := range []string{"onrender.com", "/api/media/proxy", "media-proxy", "media_proxy"} {
		if strings.Contains(lower, forbidden) {
			return fmt.Errorf("dataBinding.mcpResourceUri %q targets a Render/Cloud media proxy", uri)
		}
	}
	return nil
}
