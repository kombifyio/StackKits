package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/databasemigration"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// `use-cases upgrade <slug> --component <id>` moves one companion database or
// cache of the application instead of its entry image. It is the same signed
// operation: checkpoint, intent, generate, apply, verify, rollback, finalize.
// Between the checkpoint and the intent, a version that does not open the
// prior data gets a compared import of it (internal/databasemigration).

const (
	updateRefusedNoComponent        = "component_not_movable"
	updateRefusedDatabaseVersion    = "database_version_unconfirmed"
	updateRefusedDatabaseVolume     = "database_volume_unconfirmed"
	updateRefusedDatabaseImage      = "image_unavailable"
	updateRefusedDatabaseTransition = "database_move_unsupported"
)

// A dump, an import and two full comparisons take longer than an image swap.
// The recovery share still copies the retained volumes back and starts the
// prior version. A managed caller bounds the command from outside.
const (
	databaseMoveTimeout  = 3 * time.Hour
	databaseMoveRecovery = 30 * time.Minute
)

// databaseRelease is one companion database or cache of the selected
// application, read from the applied plan.
type databaseRelease struct {
	component  string
	product    resolvedplan.CompanionProduct
	defaultPin architecturev2renderer.WorkloadRelease
	current    architecturev2renderer.WorkloadRelease
	// volumes are the named volumes the plan declares for the component.
	volumes []databaseReleaseVolume
}

type databaseReleaseVolume struct {
	ID    string `json:"id"`
	Class string `json:"class"`
}

func selectDatabaseRelease(plan generationartifact.VerifiedPlan, selected releaseWorkload, component string) (databaseRelease, error) {
	pin, movable := architecturev2renderer.WorkloadCompanionDefaults(selected.module)[component]
	if !movable {
		return databaseRelease{}, refuseUpdate(updateRefusedNoComponent, "%s has no companion database or cache %q with an official image that can move on its own", selected.workload, component)
	}
	product, _ := resolvedplan.CompanionImageProduct(pin.Ref)
	if !databasemigration.Supported(product) {
		return databaseRelease{}, refuseUpdate(updateRefusedNoComponent, "%s of %s is %s, which moves only with a StackKits release", component, selected.workload, product)
	}
	var document struct {
		Modules []struct {
			ID      string `json:"id"`
			Runtime struct {
				Components []struct {
					ID    string `json:"id"`
					Image struct {
						Ref    string `json:"ref"`
						Digest string `json:"digest"`
					} `json:"image"`
					Volumes []databaseReleaseVolume `json:"volumes"`
				} `json:"components"`
			} `json:"runtime"`
		} `json:"modules"`
	}
	if err := json.Unmarshal(plan.Canonical(), &document); err != nil {
		return databaseRelease{}, err
	}
	for _, module := range document.Modules {
		if module.ID != selected.module {
			continue
		}
		for _, declared := range module.Runtime.Components {
			if declared.ID != component {
				continue
			}
			return databaseRelease{
				component: component, product: product, defaultPin: pin, volumes: declared.Volumes,
				current: architecturev2renderer.WorkloadRelease{Release: imageReleaseTag(declared.Image.Ref), Ref: declared.Image.Ref, Digest: declared.Image.Digest},
			}, nil
		}
	}
	return databaseRelease{}, refuseUpdate(updateRefusedNoComponent, "%s does not run %s", selected.workload, component)
}

// databaseUpdateTarget resolves --to and --digest into the exact override of
// the component. The catalog tests no database releases, so the digest is
// always required and the target always untested.
func databaseUpdateTarget(selected releaseWorkload, database databaseRelease, o useCaseUpgradeOptions) (resolvedplan.ComponentReleaseOverride, error) {
	var none resolvedplan.ComponentReleaseOverride
	if o.digest == "" {
		return none, refuseUpdate(updateRefusedUntestedNoDigest, "--component needs --digest sha256:... of the exact image")
	}
	target := resolvedplan.CompanionReleaseOverride{Version: o.to, Ref: strings.TrimSuffix(database.defaultPin.Ref, ":"+database.defaultPin.Release) + ":" + o.to, Digest: o.digest}
	state, err := resolvedplan.EvaluateCompanionRelease(database.defaultPin.Ref, target)
	if err != nil {
		return none, refuseUpdate(updateRefusedInvalidRelease, "%s of %s: %v", database.component, selected.workload, err)
	}
	if state != resolvedplan.ComponentReleaseApplied {
		return none, refuseUpdate(updateRefusedSuperseded, "%s %s is not after the StackKits default %s of %s", database.component, target.Version, database.defaultPin.Release, selected.workload)
	}
	if later, comparable := resolvedplan.CompanionReleaseLater(target.Version, database.current.Release); !comparable || !later {
		return none, refuseUpdate(updateRefusedNotNewer, "%s %s is not later than the running %s; return with stackkit use-cases upgrade --rollback <operation-id> of the change that left it", database.component, target.Version, database.current.Release)
	}
	return resolvedplan.ComponentReleaseOverride{Version: target.Version, Ref: target.Ref, Digest: target.Digest}, nil
}

// componentReleasesWith returns the setting of the current StackSpec with one
// component moved: an authoring change replaces a setting as a whole.
func componentReleasesWith(canonicalSpec []byte, workload, component string, target resolvedplan.ComponentReleaseOverride) (map[string]any, error) {
	var document struct {
		Workloads map[string]struct {
			Settings map[string]any `json:"settings"`
		} `json:"workloads"`
	}
	if err := json.Unmarshal(canonicalSpec, &document); err != nil {
		return nil, err
	}
	merged := map[string]any{}
	if raw, present := document.Workloads[workload].Settings[resolvedplan.ComponentReleasesSetting]; present {
		overrides, ok := resolvedplan.DecodeComponentReleasesSetting(raw)
		if !ok {
			return nil, fmt.Errorf("the %s setting of %s is invalid", resolvedplan.ComponentReleasesSetting, workload)
		}
		for id, override := range overrides {
			merged[id] = override.Setting()
		}
	}
	merged[component] = resolvedplan.CompanionReleaseOverride{Version: target.Version, Ref: target.Ref, Digest: target.Digest}.Setting()
	return merged, nil
}

// prepareDatabaseRelease does everything a move needs from outside before the
// application stops: the new image is on the node, both images say which
// version they are, and the node runs the version the plan names. It reports
// whether the prior data needs an import.
func prepareDatabaseRelease(ctx context.Context, wd string, applied nativeV2AppliedAuthority, selected releaseWorkload, database databaseRelease, target resolvedplan.ComponentReleaseOverride) (bool, error) {
	authority, err := restoreactivation.DeriveApplicationReleaseAuthority(wd, applied.Plan, applied.Manifest, applied.Lineage, "inspect-update", selected.workload)
	if err != nil {
		return false, err
	}
	image, running, err := nativehost.PersistedApplicationEntryImage(wd, authority.ComposeRuntimes[0].Project, database.component)
	if err != nil {
		return false, refuseUpdate(updateRefusedDatabaseVersion, "%v", err)
	}
	if !running || image != database.current.Ref+"@"+database.current.Digest {
		return false, refuseUpdate(updateRefusedDatabaseVersion, "%s does not run the applied %s; run stackkit apply first", database.component, database.current.Release)
	}
	if err := databasemigration.NewDocker().Pull(ctx, databasemigration.Image{Ref: target.Ref, Digest: target.Digest}); err != nil {
		return false, refuseUpdate(updateRefusedDatabaseImage, "%v", err)
	}
	_, required, err := databaseMove(ctx, database.product, applicationrelease.Image{Ref: database.current.Ref, Digest: database.current.Digest}, applicationrelease.Image{Ref: target.Ref, Digest: target.Digest})
	return required, err
}

// databaseMove reads the versions of both images and whether the prior data
// needs an import.
func databaseMove(ctx context.Context, product resolvedplan.CompanionProduct, from, to applicationrelease.Image) (databasemigration.Move, bool, error) {
	docker := databasemigration.NewDocker()
	move := databasemigration.Move{Product: product, From: databasemigration.Image{Ref: from.Ref, Digest: from.Digest}, To: databasemigration.Image{Ref: to.Ref, Digest: to.Digest}}
	var err error
	if move.FromVersion, err = docker.Version(ctx, product, move.From); err != nil {
		return move, false, refuseUpdate(updateRefusedDatabaseVersion, "%v", err)
	}
	if move.ToVersion, err = docker.Version(ctx, product, move.To); err != nil {
		return move, false, refuseUpdate(updateRefusedDatabaseVersion, "%v", err)
	}
	required, err := databasemigration.RequiresImport(product, move.FromVersion, move.ToVersion)
	if err != nil {
		return move, false, refuseUpdate(updateRefusedDatabaseTransition, "%v", err)
	}
	return move, required, nil
}

// databaseReleaseVolumes completes the checkpoint of a component move: its own
// named volumes are retained too when they are only a cache, because a later
// version may write a file the earlier one does not read.
func databaseReleaseVolumes(record applicationrelease.Record, volumes []databaseReleaseVolume, imported bool) (applicationrelease.Record, error) {
	if len(record.Volumes) == 0 {
		return record, errors.New("the application has no governed volume to retain")
	}
	suffix, bound := strings.CutPrefix(record.Volumes[0].RollbackName, record.Volumes[0].LiveName)
	if !bound || suffix == "" {
		return record, errors.New("the retained volume of the application is not bound to this operation")
	}
	for _, declared := range volumes {
		live := record.ComposeProject + "_" + record.ComponentRef + "-" + declared.ID
		retained := false
		for _, volume := range record.Volumes {
			retained = retained || volume.LiveName == live
		}
		if !retained {
			record.Volumes = append(record.Volumes, applicationrelease.Volume{ComponentRef: record.ComponentRef, LogicalName: declared.ID, ComposeProject: record.ComposeProject, LiveName: live, RollbackName: live + suffix})
		}
	}
	if imported {
		if _, err := databaseReleaseLiveVolume(record); err != nil {
			return record, err
		}
	}
	return record, nil
}

// databaseReleaseLiveVolume is the one volume that holds the data an import
// replaces.
func databaseReleaseLiveVolume(record applicationrelease.Record) (string, error) {
	live := ""
	for _, volume := range record.Volumes {
		if volume.ComponentRef != record.ComponentRef {
			continue
		}
		if live != "" {
			return "", refuseUpdate(updateRefusedDatabaseVolume, "%s keeps its data in more than one volume", record.ComponentRef)
		}
		live = volume.LiveName
	}
	if live == "" {
		return "", refuseUpdate(updateRefusedDatabaseVolume, "%s has no governed volume", record.ComponentRef)
	}
	return live, nil
}

// migrateDatabaseRelease brings the prior data into the target version. It
// runs under the lifecycle lock, with the application stopped and every volume
// retained and read back. The live volume changes only after the comparison
// passed and the signed record says so.
func migrateDatabaseRelease(ctx context.Context, wd string, record applicationrelease.Record) (applicationrelease.Record, error) {
	if record.ComponentRef == "" {
		return record, nil
	}
	if record.LiveDataChanging {
		return record, errors.New("the new database was already being put in place")
	}
	move, required, err := databaseMove(ctx, resolvedplan.CompanionProduct(record.DatabaseProduct), record.PriorImage, record.TargetImage)
	if err != nil || !required {
		return record, err
	}
	move.OperationID = record.OperationID
	if move.LiveVolume, err = databaseReleaseLiveVolume(record); err != nil {
		return record, err
	}
	docker := databasemigration.NewDocker()
	verification, err := docker.Import(ctx, move)
	if err != nil {
		return record, err
	}
	record.DatabaseVerification, record.LiveDataChanging = &verification, true
	if record, err = applicationrelease.Persist(wd, record); err != nil {
		return record, err
	}
	return record, docker.Promote(ctx, move)
}

// discardDatabaseMove removes what an interrupted import left: its containers
// and its staging volume, never a live or retained volume.
func discardDatabaseMove(ctx context.Context, record applicationrelease.Record) error {
	if record.ComponentRef == "" {
		return nil
	}
	return databasemigration.NewDocker().Discard(ctx, record.OperationID)
}

// dropMovedDatabaseContainer removes the stopped container of the moved
// component before its prior data returns. A cache without a named volume keeps
// its file in the container's own volume, which the prior version may not read;
// Apply creates the container again.
func dropMovedDatabaseContainer(ctx context.Context, wd string, record applicationrelease.Record) error {
	if record.ComponentRef == "" {
		return nil
	}
	return restoreactivation.RemoveApplicationComponent(ctx, wd, record.ComposeProject, record.ComponentRef)
}

// databaseMoveReason is the reason code of a failed import.
func databaseMoveReason(err error) string {
	var failed *databasemigration.Error
	if errors.As(err, &failed) {
		return failed.Reason
	}
	return updateFailedCheckpoint
}

// databaseReleaseOverrides reports every companion the applied plan moved.
func databaseReleaseOverrides(workload, module string, settings map[string]any) []map[string]any {
	raw, present := settings[resolvedplan.ComponentReleasesSetting]
	if !present {
		return nil
	}
	releases, ok := resolvedplan.DecodeComponentReleasesSetting(raw)
	if !ok {
		return []map[string]any{{"workloadRef": workload, "moduleRef": module, "state": "invalid"}}
	}
	defaults := architecturev2renderer.WorkloadCompanionDefaults(module)
	overrides := make([]map[string]any, 0, len(releases))
	for _, component := range slices.Sorted(maps.Keys(releases)) {
		release := releases[component]
		entry := map[string]any{
			"workloadRef": workload, "moduleRef": module, "componentRef": component,
			"version": release.Version, "ref": release.Ref, "digest": release.Digest, "tested": false,
		}
		pin, known := defaults[component]
		state, err := resolvedplan.EvaluateCompanionRelease(pin.Ref, release)
		switch {
		case !known:
			entry["state"], entry["reason"] = "invalid", "the module has no such movable component"
		case err != nil:
			entry["state"], entry["reason"], entry["defaultRelease"] = "invalid", err.Error(), pin.Release
		case state == resolvedplan.ComponentReleaseApplied:
			entry["state"], entry["defaultRelease"] = "kept", pin.Release
		default:
			entry["state"], entry["defaultRelease"] = "superseded", pin.Release
		}
		overrides = append(overrides, entry)
	}
	return overrides
}
