package stackspecmigration

import (
	"fmt"

	"github.com/kombifyio/stackkits/internal/stackspecretired"
	"gopkg.in/yaml.v3"
)

// Bootstrap-level cutover (ADR-0055 §2-§3, D-2026-11-02-01). A StackSpec v2
// authored before the cutover carries install.platform.setupPolicy.
// applicationDefault and no install.bootstrapLevel; the cutover CLI refuses it.
// This bounded v2-to-v2 transform is the only path across: it never invents a
// higher level than the spec's previous behaviour and never runs implicitly.
const (
	BootstrapLevelMigrationStatusMigrated       = stackspecretired.BootstrapLevelMigrationStatusMigrated
	BootstrapLevelMigrationStatusAlreadyCurrent = stackspecretired.BootstrapLevelMigrationStatusAlreadyCurrent
)

// BootstrapLevelMigration is the result of one transform.
type BootstrapLevelMigration = stackspecretired.BootstrapLevelMigration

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
	spec, err = stackspecretired.JSONObject(spec)
	if err != nil {
		return BootstrapLevelMigration{}, err
	}
	migration, err := stackspecretired.MigrateBootstrapLevel(spec)
	if err == nil && migration.Status == BootstrapLevelMigrationStatusMigrated {
		migration.SignInPolicies = MigrateSignInPolicies(migration.Spec)
	}
	return migration, err
}
