package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	goruntime "runtime"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// startApplicationReleaseCheckpoint admits and prepares a release change while
// the application runs, and stops it only once nothing but the retained copy,
// Apply and verification can still fail.
func startApplicationReleaseCheckpoint(ctx context.Context, slug string, o useCaseUpgradeOptions) (applicationrelease.Record, *preparedGeneration, error) {
	wd := getWorkDir()
	applied, err := inspectNativeV2AppliedAuthority(ctx, wd, specFile)
	if err != nil {
		return applicationrelease.Record{}, nil, fmt.Errorf("a release change starts from the current applied plan: %w", err)
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	workloads, err := service.SelectedApplicationWorkloads(applied.Plan, slug)
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	selected, err := selectReleaseWorkload(applied.Plan, workloads)
	if err != nil {
		return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedNoReleaseChoice, "%v", err)
	}
	from := selected.current
	var target resolvedplan.ComponentReleaseOverride
	var database databaseRelease
	if o.component == "" {
		target, err = releaseUpdateTarget(selected, o)
	} else if database, err = selectDatabaseRelease(applied.Plan, selected, o.component); err == nil {
		from = database.current
		target, err = databaseUpdateTarget(selected, database, o)
	}
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	replaced, err := replaceableApplicationRelease(wd, selected.workload, o.component)
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	specPath, _, _, err := config.NewLoader(wd).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	raw, err := os.ReadFile(specPath) // #nosec G304 -- This reads the active StackSpec selected by the local CLI workspace loader.
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	current, err := service.ValidateStackSpec(raw)
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	if o.expectedHash != "" && o.expectedHash != current.SpecHash {
		return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedIntent, "expected spec hash does not match current intent; current spec hash: %s", current.SpecHash)
	}
	// The signed intent names a platform manifest, not just an index in
	// the plan. Sample Docker after grant verification and sample it again
	// inside the lifecycle lock. Never reuse the first measurement.
	var prior automaticReleaseBaseline
	resolveInstalled := func() (string, error) {
		authority, err := restoreactivation.DeriveApplicationReleaseAuthority(wd, applied.Plan, applied.Manifest, applied.Lineage, "inspect-update", selected.workload)
		if err != nil || len(authority.ComposeRuntimes) != 1 {
			return "", errors.New("no unique application project")
		}
		planPath, _, _ := applied.Plan.MetadataPaths(wd)
		live, err := installedForAutomaticUpdate(ctx, wd, planPath, applied.Plan, authority.ComposeRuntimes[0].Project, selected)
		if err != nil {
			return "", err
		}
		if prior.project != "" && prior != live {
			return "", errors.New("the running application or owner intent changed during admission")
		}
		prior = live
		return live.runtime.PlatformManifestDigest, nil
	}
	admit := func() (*applicationrelease.ManagedAuthority, error) {
		return admitApplicationReleaseIntent(wd, current.CanonicalStackSpec, applied.Plan, slug, target, o, resolveInstalled)
	}
	managed, err := admit()
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	settings := map[string]any{resolvedplan.ComponentReleaseSetting: target.Setting()}
	if o.component != "" {
		releases, err := componentReleasesWith(current.CanonicalStackSpec, selected.workload, o.component, target)
		if err != nil {
			return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedIntent, "%v", err)
		}
		settings = map[string]any{resolvedplan.ComponentReleasesSetting: releases}
	}
	candidate, err := service.MaterializeUseCaseChange(current.CanonicalStackSpec, selected.workload, architecturev2.UseCaseChange{Settings: settings}, false)
	if err != nil {
		return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedIntent, "%v", err)
	}
	// An untested tag is re-resolved now, for this node's platform: a moved
	// tag or a missing platform refuses before the application is stopped.
	if !target.Tested {
		if err := nativehost.ResolveApplicationReleaseDigest(ctx, target.Ref, target.Digest, goruntime.GOOS, goruntime.GOARCH); err != nil {
			if errors.Is(err, nativehost.ErrApplicationReleaseDigestMismatch) {
				return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedDigestMismatch, "%v", err)
			}
			return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedRegistry, "%v", err)
		}
	}
	imported := false
	if o.component != "" {
		if imported, err = prepareDatabaseRelease(ctx, wd, applied, selected, database, target); err != nil {
			return applicationrelease.Record{}, nil, err
		}
	}
	record := applicationrelease.Record{
		OperationID: "release." + selected.workload + "." + time.Now().UTC().Format("20060102T150405Z"),
		State:       applicationrelease.StateCheckpointStarted, UseCaseRef: slug, WorkloadRef: selected.workload, ModuleRef: selected.module,
		EntryComponent: selected.entry, NodeRef: applied.Owner.Binding.NodeRef,
		ComponentRef: o.component, DatabaseProduct: string(database.product),
		PriorRelease: from.Release, PriorImage: applicationrelease.Image{Ref: from.Ref, Digest: from.Digest},
		TargetRelease: target.Version, TargetImage: applicationrelease.Image{Ref: target.Ref, Digest: target.Digest}, TargetUntested: !target.Tested, Managed: managed,
		PriorSpecHash: current.SpecHash, TargetSpecHash: candidate.SpecHash, PriorSpec: current.CanonicalStackSpec, TargetSpec: candidate.CanonicalStackSpec,
	}
	if o.automatic {
		// The signed target digest identifies the immutable OCI content.
		// Resolve its platform once before taking the mutation lock.
		manifest, err := nativehost.ResolvePlatformManifestDigest(ctx, target.Ref, target.Digest, goruntime.GOOS, goruntime.GOARCH)
		if err != nil {
			return applicationrelease.Record{}, nil, refuseUpdate(updateRefusedRegistry, "cannot verify the target platform manifest: %v", err)
		}
		record.RunningIntent = &applicationrelease.ReleaseIntent{ServiceKey: prior.intent.ServiceKey, Revision: prior.intent.Revision, Digest: prior.intent.Digest}
		record.PriorImage.PlatformManifestDigest = prior.runtime.PlatformManifestDigest
		record.TargetImage.PlatformManifestDigest = manifest
	}
	prepared, err := prepareForwardRelease(ctx, wd, record)
	if err != nil {
		return applicationrelease.Record{}, nil, err
	}
	record, err = checkpointApplicationRelease(ctx, service, specPath, record, func(record applicationrelease.Record) (applicationrelease.Record, error) {
		open, found, err := applicationrelease.OpenFor(wd, selected.workload)
		if err != nil {
			return record, err
		} else if found && open.OperationID != replaced {
			return record, fmt.Errorf("release operation %s now governs %s", open.OperationID, selected.workload)
		}
		// The intent switch at the end compares the exact prior spec hash, so a
		// concurrent change of intent refuses the checkpoint. Reuse the
		// admitted plan and check its binding again before automatic work.
		authority, err := restoreactivation.DeriveApplicationReleaseAuthority(wd, applied.Plan, applied.Manifest, applied.Lineage, record.OperationID, selected.workload)
		if err != nil {
			return record, err
		}
		record.ComposeProject, record.PlanHash, record.KopiaHelperImage = authority.ComposeRuntimes[0].Project, authority.PlanHash, authority.KopiaHelperImage
		for _, volume := range authority.VolumeDetails {
			record.Volumes = append(record.Volumes, applicationrelease.Volume{ComponentRef: volume.ComponentRef, LogicalName: volume.LogicalName, ComposeProject: volume.ComposeProject, LiveName: volume.LiveName, RollbackName: volume.RollbackName})
		}
		if record.ComponentRef != "" {
			if record, err = databaseReleaseVolumes(record, database.volumes, imported); err != nil {
				return record, err
			}
			// The way back starts the prior version from this file at once.
			compose := path.Join(".stackkit/runtime/applications", record.ComposeProject, "compose.yaml")
			if record.RuntimeFiles, err = applicationrelease.CaptureRuntimeFiles(wd, []string{compose}); err != nil {
				return record, err
			}
		}
		// The Marketplace Coolify keeps APP_KEY, database credentials, its API
		// token and server identity in private runtime files beside its
		// database volume; both move back together on a rollback.
		if selected.module == architecturev2renderer.MarketplaceCoolifyModuleRef {
			if record.RuntimeFiles, err = applicationrelease.CaptureRuntimeFiles(wd, marketplaceReleaseRuntimeFiles()); err != nil {
				return record, err
			}
		}
		if err := requireApplicationReleaseSpecHash(service, specPath, record.PriorSpecHash); err != nil {
			return record, err
		}
		if record.Managed != nil {
			required := applicationReleaseNeedsServer(applied)
			record.RequiresLocalServer = &required
			if err := checkForwardApplicationRelease(ctx, wd, record); err != nil {
				return record, err
			}
		}
		if o.automatic {
			if err := requireNoInterruptedApply(wd); err != nil {
				return record, refuseUpdate(updateRefusedIntent, "%v", err)
			}
			// A registry lookup or lock wait can consume the window. Verify
			// the same grant, current trust and clock at the first mutation,
			// which may be accepting the previous checkpoint.
			planPath, _, _ := applied.Plan.MetadataPaths(wd)
			latest, err := service.ReadCanonicalPlan(planPath)
			if err != nil || latest.Binding() != applied.Plan.Binding() {
				return record, refuseUpdate(updateRefusedIntent, "the applied plan changed or could not be verified before the automatic update")
			}
			confirmed, err := admit()
			if err != nil {
				return record, err
			}
			if confirmed == nil || managed == nil || *confirmed != *managed || prior.project != record.ComposeProject {
				return record, refuseUpdate(updateRefusedIntent, "automatic update authority changed before the checkpoint")
			}
		}
		if found {
			// The admitted forward change accepts the applied release it moves
			// from. Only once everything this checkpoint derives is in hand and
			// the intent is still the one it was admitted on is the replaced
			// operation's retained data removed, before this checkpoint
			// retains the data of the running release.
			if err := acceptReplacedApplicationRelease(ctx, wd, open); err != nil {
				return record, err
			}
		}
		return record, nil
	})
	return record, prepared, err
}
