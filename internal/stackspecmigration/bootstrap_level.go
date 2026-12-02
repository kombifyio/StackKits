package stackspecmigration

import (
	"encoding/json"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// Bootstrap-level cutover (ADR-0055 §2-§3, D-2026-11-02-01). A StackSpec v2
// authored before the cutover carries install.platform.setupPolicy.
// applicationDefault and no install.bootstrapLevel; the cutover CLI refuses it.
// This bounded v2-to-v2 transform is the only path across: it never invents a
// higher level than the spec's previous behaviour and never runs implicitly.
const (
	BootstrapLevelMigrationStatusMigrated       = "migrated"
	BootstrapLevelMigrationStatusAlreadyCurrent = "already-current"
	bootstrapLevelSourceUpgradeMigrated         = "upgrade_migrated"
)

// BootstrapLevelMigration is the result of one transform. Spec is the
// migrated (not yet CUE-normalized) v2 document; callers validate it with the
// embedded authority before persisting it.
type BootstrapLevelMigration struct {
	Status                     string         `json:"status"`
	InstallMode                string         `json:"installMode"`
	PreviousApplicationDefault string         `json:"previousApplicationDefault,omitempty"`
	BootstrapLevel             string         `json:"bootstrapLevel"`
	BootstrapLevelSource       string         `json:"bootstrapLevelSource"`
	Spec                       map[string]any `json:"-"`
}

// MigrateBootstrapLevel maps a pre-cutover StackSpec v2 onto the required
// install.bootstrapLevel:
//
//   - install.mode bare, or applicationDefault manual  -> clean
//   - applicationDefault on-demand, automatic, omitted -> identity
//
// both tagged bootstrapLevelSource upgrade_migrated, and removes
// install.platform.setupPolicy.applicationDefault. A spec that already carries
// install.bootstrapLevel is returned unchanged (already-current) as long as it
// carries no applicationDefault next to it.
func MigrateBootstrapLevel(raw []byte) (BootstrapLevelMigration, error) {
	document, err := Read(raw)
	if err != nil {
		return BootstrapLevelMigration{}, err
	}
	if !document.Version.IsV2() {
		return BootstrapLevelMigration{}, fmt.Errorf("--bootstrap-level migrates a StackSpec v2 only; migrate a v1 StackSpec with `stackkit migrate --complete-with` first")
	}
	var spec map[string]any
	if err := yaml.Unmarshal(document.Raw, &spec); err != nil {
		return BootstrapLevelMigration{}, fmt.Errorf("decode StackSpec v2: %w", err)
	}
	spec, err = jsonObject(spec)
	if err != nil {
		return BootstrapLevelMigration{}, err
	}
	install, _ := spec["install"].(map[string]any)
	if install == nil {
		return BootstrapLevelMigration{}, fmt.Errorf("StackSpec v2 has no install intent")
	}
	mode, _ := install["mode"].(string)
	if strings.TrimSpace(mode) == "" {
		mode = "bootstrapped"
	}
	var setupPolicy map[string]any
	if platform, _ := install["platform"].(map[string]any); platform != nil {
		setupPolicy, _ = platform["setupPolicy"].(map[string]any)
	}
	previous, hasPrevious := "", false
	if setupPolicy != nil {
		var raw any
		if raw, hasPrevious = setupPolicy["applicationDefault"]; hasPrevious {
			value, ok := raw.(string)
			if !ok {
				return BootstrapLevelMigration{}, fmt.Errorf("install.platform.setupPolicy.applicationDefault must be a string")
			}
			previous = strings.TrimSpace(value)
		}
	}
	if current, exists := install["bootstrapLevel"]; exists {
		if hasPrevious {
			return BootstrapLevelMigration{}, fmt.Errorf("StackSpec carries both install.bootstrapLevel and the retired install.platform.setupPolicy.applicationDefault; remove the retired field")
		}
		level, _ := current.(string)
		source, _ := install["bootstrapLevelSource"].(string)
		if source == "" {
			source = "explicit_stack_override"
		}
		return BootstrapLevelMigration{Status: BootstrapLevelMigrationStatusAlreadyCurrent, InstallMode: mode, BootstrapLevel: level, BootstrapLevelSource: source, Spec: spec}, nil
	}
	level := ""
	switch {
	case mode == "bare":
		level = "clean"
	case previous == "manual":
		level = "clean"
	case previous == "", previous == "on-demand", previous == "automatic":
		level = "identity"
	default:
		return BootstrapLevelMigration{}, fmt.Errorf("install.platform.setupPolicy.applicationDefault %q is not manual, on-demand or automatic; refusing to guess a bootstrap level", previous)
	}
	if hasPrevious {
		delete(setupPolicy, "applicationDefault")
	}
	install["bootstrapLevel"] = level
	install["bootstrapLevelSource"] = bootstrapLevelSourceUpgradeMigrated
	return BootstrapLevelMigration{
		Status:                     BootstrapLevelMigrationStatusMigrated,
		InstallMode:                mode,
		PreviousApplicationDefault: previous,
		BootstrapLevel:             level,
		BootstrapLevelSource:       bootstrapLevelSourceUpgradeMigrated,
		Spec:                       spec,
	}, nil
}

// jsonObject round-trips a YAML-decoded document through JSON so every
// nested value has its JSON shape.
func jsonObject(value map[string]any) (map[string]any, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode StackSpec v2 as JSON: %w", err)
	}
	var object map[string]any
	if err := json.Unmarshal(encoded, &object); err != nil {
		return nil, fmt.Errorf("decode StackSpec v2 JSON: %w", err)
	}
	return object, nil
}
