// Package stackspecretired replaces the StackSpec v2 settings a later release
// retired. It works on decoded documents only and stays free of the legacy v1
// model, so the plan compiler and the renderer can depend on it;
// internal/stackspecmigration owns reading and migrating stored documents.
package stackspecretired

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	BootstrapLevelMigrationStatusMigrated       = "migrated"
	BootstrapLevelMigrationStatusAlreadyCurrent = "already-current"
	bootstrapLevelSourceUpgradeMigrated         = "upgrade_migrated"

	retiredLANStepDownField    = "lanStepDown"
	retiredApplicationDefault  = "install.platform.setupPolicy.applicationDefault"
	missingBootstrapLevelField = "install.bootstrapLevel"

	// The Workbench host read its archive with a release read credential until
	// it started from the public archive. Authoring wrote that required slot
	// into every StackSpec that selected the alternative.
	retiredReleaseTokenWorkload    = "dev-workbench"
	retiredReleaseTokenAlternative = "workbench-host"
	retiredReleaseTokenSlot        = "release-token"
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

// WithoutRetiredSettings returns a copy of spec without
// access.<policy>.lanStepDown and with install.bootstrapLevel in place of
// install.platform.setupPolicy.applicationDefault (the same mapping as
// MigrateBootstrapLevel), and the replaced fields, sorted. A retired setting
// whose stored value its own contract never allowed is refused.
func WithoutRetiredSettings(spec map[string]any) (map[string]any, []string, error) {
	current, err := JSONObject(spec)
	if err != nil {
		return nil, nil, err
	}
	var fields []string
	access, _ := current["access"].(map[string]any)
	for ref, raw := range access {
		policy, _ := raw.(map[string]any)
		value, stored := policy[retiredLANStepDownField]
		if !stored {
			continue
		}
		if _, valid := value.(bool); !valid {
			return nil, nil, fmt.Errorf("access.%s.%s must be a boolean", ref, retiredLANStepDownField)
		}
		delete(policy, retiredLANStepDownField)
		fields = append(fields, "access."+ref+"."+retiredLANStepDownField)
	}
	install, _ := current["install"].(map[string]any)
	platform, _ := install["platform"].(map[string]any)
	setupPolicy, _ := platform["setupPolicy"].(map[string]any)
	levelField := missingBootstrapLevelField
	if _, retired := setupPolicy["applicationDefault"]; retired {
		levelField = retiredApplicationDefault
	}
	migration, err := MigrateBootstrapLevel(current)
	if err != nil {
		return nil, nil, err
	}
	if migration.Status == BootstrapLevelMigrationStatusMigrated {
		fields = append(fields, levelField)
	}
	slices.Sort(fields)
	return migration.Spec, fields, nil
}

// RetiredWorkloadSecretSlot reports whether slot is a secret input of the
// workload's selected alternative that a later release retired. The only one is
// release-token of the workbench-host alternative of dev-workbench; no other
// workload, alternative or slot is retired.
func RetiredWorkloadSecretSlot(workload, alternative, slot string) bool {
	return workload == retiredReleaseTokenWorkload && alternative == retiredReleaseTokenAlternative && slot == retiredReleaseTokenSlot
}

// WithoutRetiredWorkloadInputs returns the stored selection of one workload
// (spec.workloads.<workload>) without the inputs a later release retired, and
// the StackSpec fields it left out, sorted. The stored selection is never
// changed, so the document and its hashes stay as they are; custody that still
// holds a value for a retired slot is not touched.
func WithoutRetiredWorkloadInputs(workload string, selection map[string]any) (map[string]any, []string) {
	alternative, _ := selection["alternative"].(string)
	refs, _ := selection["secretRefs"].(map[string]any)
	var fields []string
	for slot := range refs {
		if RetiredWorkloadSecretSlot(workload, alternative, slot) {
			fields = append(fields, "workloads."+workload+".secretRefs."+slot)
		}
	}
	if len(fields) == 0 {
		return selection, nil
	}
	current := maps.Clone(selection)
	kept := maps.Clone(refs)
	maps.DeleteFunc(kept, func(slot string, _ any) bool { return RetiredWorkloadSecretSlot(workload, alternative, slot) })
	// A selection without secret inputs carries no secretRefs member.
	delete(current, "secretRefs")
	if len(kept) > 0 {
		current["secretRefs"] = kept
	}
	slices.Sort(fields)
	return current, fields
}

// RetiredWorkloadInputFields names every field WithoutRetiredWorkloadInputs
// leaves out of the workload selections of spec, sorted.
func RetiredWorkloadInputFields(spec map[string]any) []string {
	workloads, _ := spec["workloads"].(map[string]any)
	var fields []string
	for workload, raw := range workloads {
		selection, _ := raw.(map[string]any)
		_, retired := WithoutRetiredWorkloadInputs(workload, selection)
		fields = append(fields, retired...)
	}
	slices.Sort(fields)
	return fields
}

// MigrateBootstrapLevel applies the bootstrap-level mapping to spec in place. The
// rules are documented on stackspecmigration.MigrateBootstrapLevel, which reads
// the stored document first.
func MigrateBootstrapLevel(spec map[string]any) (BootstrapLevelMigration, error) {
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

// JSONObject round-trips a YAML-decoded document through JSON so every
// nested value has its JSON shape.
func JSONObject(value map[string]any) (map[string]any, error) {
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
