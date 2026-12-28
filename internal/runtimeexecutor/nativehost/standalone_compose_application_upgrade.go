package nativehost

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// ApplicationMajorUpgrade identifies the installed Compose file and data
// whose prior state the signed release transaction must be able to restore.
type ApplicationMajorUpgrade struct {
	Project, SiteRef, NodeRef string
	PriorImage, ComposeDigest string
	Volumes                   []string
}

// ApplicationUpgradeAuthority is supplied by the release command boundary.
// An adapter without this authority can never admit a major data migration.
type ApplicationUpgradeAuthority func(context.Context, ApplicationMajorUpgrade) error

type applicationEntryTarget struct {
	workload, module, entry, site, node string
	ref, digest, adapter                string
	reinstall                           func([]string) (bool, error)
	render                              func() ([]architecturev2renderer.ApplicationDeliveryComponentDescriptor, error)
}

// applicationDataVolumes resolves shared mounts to the volume of their owner.
func applicationDataVolumes(components []architecturev2renderer.ApplicationDeliveryComponentDescriptor) (backed []string, uncovered bool) {
	volumes := map[string]bool{}
	for _, component := range components {
		if component.DockerLifecycleOwner {
			// Its daemon socket and workloads are outside the volume graph.
			uncovered = true
		}
		for _, volume := range component.Volumes {
			if volume.HostPath != "" {
				uncovered = uncovered || volume.Backup || !volume.ReadOnly
				continue
			}
			if volume.SharedFromComponent != "" {
				continue
			}
			if !volume.Backup {
				uncovered = true
				continue
			}
			volumes[volume.ComposeName(component.ID)] = true
		}
	}
	return slices.Sorted(maps.Keys(volumes)), uncovered
}

// Only ordinary named volumes and read-only files can participate in
// this recovery contract. A writable bind or an anonymous volume cannot
// be restored by a checkpoint of project-owned named volumes.
func hasUncoveredApplicationMount(document standaloneComposeDocument) bool {
	for _, options := range document.Volumes {
		if len(options) != 0 {
			return true
		}
	}
	for _, service := range document.Services {
		for _, raw := range service.Volumes {
			var source string
			switch mount := raw.(type) {
			case string:
				parts := strings.Split(mount, ":")
				if len(parts) < 2 || len(parts) > 3 || parts[0] == "" || parts[1] == "" {
					return true
				}
				if len(parts) == 3 && parts[2] == "ro" {
					continue
				}
				source = parts[0]
			case map[string]any:
				if mount["type"] == "tmpfs" {
					continue
				}
				if mount["type"] == "bind" && mount["read_only"] == true {
					continue
				}
				if mount["type"] != "volume" {
					return true
				}
				source, _ = mount["source"].(string)
			default:
				return true
			}
			if _, ok := document.Volumes[source]; !ok || source == "" {
				return true
			}
		}
	}
	return false
}

// A single integer or malformed dotted release is ambiguous. Hyphenated
// calendar dates and commit tags have no numeric release order.
var numericApplicationTag = regexp.MustCompile("^v?[0-9]+([.]|$)")

func (target applicationEntryTarget) restoredBy(record applicationrelease.Record, previous string) bool {
	return record.State == applicationrelease.StateRolledBack && record.ComponentRef == "" &&
		record.WorkloadRef == target.workload && record.ModuleRef == target.module && record.NodeRef == target.node &&
		record.ComposeProject == localbackuppolicy.StandaloneComposeProjectName(target.workload, target.node) &&
		record.EntryComponent == target.entry && record.PriorImage.Ref == target.ref && record.PriorImage.Digest == target.digest &&
		record.TargetImage.Ref+"@"+record.TargetImage.Digest == previous
}

// A verified reinstallation has no prior companion data either. Only the
// combination of signed deletion and live absence can yield reinstall=true.
func (target applicationEntryTarget) checkMajorUpgrade(ctx context.Context, prior *applicationComposeCustody, record applicationrelease.Record, open bool,
	components []architecturev2renderer.ApplicationDeliveryComponentDescriptor, authorize ApplicationUpgradeAuthority,
) (reinstall bool, err error) {
	previous := prior.images[target.entry]
	if previous == target.ref+"@"+target.digest {
		return false, nil
	}
	from, to := persistedImageTag(previous), componentImageTag(target.ref)
	unknown := &ApplicationReleaseSafetyError{reason: applicationReleaseUnknown, workload: target.workload}
	before, beforeOK := resolvedplan.ComponentReleaseCore(from)
	after, afterOK := resolvedplan.ComponentReleaseCore(to)
	ref, digest, pinned := strings.Cut(previous, "@")
	if !beforeOK || !afterOK {
		if beforeOK || afterOK || from == "" || to == "" || numericApplicationTag.MatchString(from) || numericApplicationTag.MatchString(to) ||
			!pinned || !validCoreHostBootstrapDigest(digest) || !validCoreHostBootstrapDigest(target.digest) {
			return false, unknown
		}
		// Commit and build identifiers have no numeric release order.
		return false, nil
	}
	if slices.Compare(before[:], after[:]) > 0 {
		if open && target.restoredBy(record, previous) {
			return false, nil
		}
		return false, &ApplicationReleaseSafetyError{reason: applicationReleaseDowngradeUnrestored, workload: target.workload, from: from, to: to, choice: open || len(architecturev2renderer.AdmittedWorkloadReleases(target.module)) > 1}
	}
	if resolvedplan.SameReleaseMajor(before[0], after[0]) {
		return false, nil
	}
	if open {
		return false, &ApplicationReleaseSafetyError{reason: applicationReleaseOperationOpen, workload: target.workload, from: record.OperationID, to: to}
	}
	// A major requires an exact, pinned predecessor on the same release
	// line. Numeric same-major tags, including tag-only custody and registry
	// moves, do not need this additional proof.
	if _, comparable := resolvedplan.ComponentReleaseLater(to, from); !comparable ||
		!pinned || !validCoreHostBootstrapDigest(digest) || !validCoreHostBootstrapDigest(target.digest) ||
		strings.TrimSuffix(ref, ":"+from) != strings.TrimSuffix(target.ref, ":"+to) {
		return false, unknown
	}
	if target.render != nil {
		var err error
		components, err = target.render()
		if err != nil {
			unknown.cause = err
			return false, unknown
		}
	}
	// Only the new Kit's exact default can introduce a major.
	_, atDefault, known := architecturev2renderer.WorkloadEntryImageRelease(target.module, target.ref, target.digest)
	if !known || !atDefault || !resolvedplan.StableComponentRelease(to) || !resolvedplan.StableComponentRelease(from) || len(components) == 0 {
		return false, unknown
	}
	// A Kit recovery graph covers the local standalone adapter only.
	// Generate and Apply must make the same decision for managed services.
	unavailable := &ApplicationReleaseSafetyError{reason: applicationReleaseUncovered, workload: target.workload, from: from, to: to}
	volumes, uncovered := applicationDataVolumes(components)
	if uncovered || prior.uncoveredMount || !slices.Equal(volumes, prior.volumes) {
		return false, unavailable
	}
	if len(volumes) == 0 {
		// No volumes alone does not establish a stateless workload.
		module, declared, err := engine.EmbeddedAppModuleV3(target.module)
		if err != nil || !declared || module.Effects == nil || module.Effects.PersistentBackup || len(module.Effects.DataClasses) > 0 {
			return false, unavailable
		}
		return false, nil
	}
	if target.adapter != "" && target.adapter != standaloneComposeAdapterRef {
		return false, unavailable
	}
	if target.reinstall != nil {
		empty, err := target.reinstall(volumes)
		if err != nil {
			unknown.cause = err
			return false, unknown
		}
		if empty {
			return true, nil
		}
	}
	hold := &ApplicationReleaseSafetyError{reason: applicationReleaseMajorRequiresUpgrade, workload: target.workload, from: from, to: to}
	if authorize == nil {
		return false, hold
	}
	request := ApplicationMajorUpgrade{
		Project: localbackuppolicy.StandaloneComposeProjectName(target.workload, target.node),
		SiteRef: target.site, NodeRef: target.node, PriorImage: previous,
		ComposeDigest: prior.composeDigest, Volumes: slices.Clone(prior.volumes),
	}
	if err := authorize(ctx, request); err != nil {
		hold.cause = err
		return false, hold
	}
	return false, nil
}
