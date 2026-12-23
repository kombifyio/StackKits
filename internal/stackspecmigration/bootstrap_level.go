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
	Status                     string `json:"status"`
	InstallMode                string `json:"installMode"`
	PreviousApplicationDefault string `json:"previousApplicationDefault,omitempty"`
	BootstrapLevel             string `json:"bootstrapLevel"`
	BootstrapLevelSource       string `json:"bootstrapLevelSource"`
	// SignInPolicies are the access policies moved from privilege identity to
	// sign-in, sorted.
	SignInPolicies []string       `json:"signInPolicies,omitempty"`
	Spec           map[string]any `json:"-"`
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
//
// A spec of that age can also still name the Cloud Kit's sign-in routes
// identity administration; the migrated spec carries the owner's opt-in for
// them over to privilege sign-in (MigrateSignInPolicies).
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
	migration, err := migrateBootstrapLevel(spec)
	if err == nil && migration.Status == BootstrapLevelMigrationStatusMigrated {
		migration.SignInPolicies = MigrateSignInPolicies(migration.Spec)
	}
	return migration, err
}

// migrateBootstrapLevel applies the level mapping to spec in place.
func migrateBootstrapLevel(spec map[string]any) (BootstrapLevelMigration, error) {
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
			// Only the values the retired contract allowed, exactly as stored,
			// under every install.mode.
			if value != "manual" && value != "on-demand" && value != "automatic" {
				return BootstrapLevelMigration{}, fmt.Errorf("install.platform.setupPolicy.applicationDefault %q is not manual, on-demand or automatic; refusing to guess a bootstrap level", value)
			}
			previous = value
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
	// The migration writes the source itself. A stored source without a level
	// is a defect of the document, not something to overwrite.
	if _, hasSource := install["bootstrapLevelSource"]; hasSource {
		return BootstrapLevelMigration{}, fmt.Errorf("StackSpec carries install.bootstrapLevelSource without install.bootstrapLevel; remove the source")
	}
	level := "identity"
	if mode == "bare" || previous == "manual" {
		level = "clean"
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
