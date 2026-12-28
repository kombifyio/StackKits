package commands

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/docker"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

// A missing Compose file is not proof of a first install. Check the latest
// signed Apply once per command, even when several new apps are selected.
// A remote placement does not imply a missing project on this machine.
func standaloneApplicationReleaseAuthority(workspace, command string) nativehost.ApplicationReleaseAuthority {
	installed := sync.OnceValues(func() (map[string]bool, error) {
		root, err := confinedfs.Open(workspace)
		if err != nil {
			return nil, err
		}
		defer func() { _ = root.Close() }()
		record, _, _, err := readNewestSignedApply(workspace, root)
		if errors.Is(err, errNoRetainedApply) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		local, err := nativeRemovalLocalBinding(workspace)
		if err != nil {
			return nil, err
		}
		projects := make(map[string]bool)
		for _, workload := range record.Workloads {
			for _, placement := range workload.Placements {
				if placement.SiteRef == local.SiteRef && placement.NodeRef == local.NodeRef {
					projects[workload.WorkloadRef+"/"+placement.NodeRef] = true
				}
			}
		}
		return projects, nil
	})
	return nativehost.ApplicationReleaseAuthority{
		Installed: func(workload, node string) (bool, error) {
			projects, err := installed()
			return projects[workload+"/"+node], err
		},
		Deleted: func(workload, node string, volumes []string) (bool, error) {
			return applicationDataDeleted(workspace, workload, node, volumes)
		},
		Upgrade: publicApplicationUpgradeAuthority(workspace, command),
	}
}

// Only the target children of the owner-approved release transaction have a
// staged data return. Recheck the checkpoint before replacing the old plan
// and again at the actual application start, including OpenTofu execution.
func publicApplicationUpgradeAuthority(workspace, command string) nativehost.ApplicationUpgradeAuthority {
	return func(ctx context.Context, change nativehost.ApplicationMajorUpgrade) error {
		join, err := currentLifecycleMutationJoin(command)
		if err != nil {
			return err
		}
		record, room, err := lifecyclemutation.InspectApplicationUpgrade(workspace, join)
		if err != nil {
			return err
		}
		store := upgradelifecycle.ExecutorStateStore{}
		snapshot, err := store.Load(workspace, record.Checkpoint.ExecutorStateSnapshotID)
		if err != nil {
			return err
		}
		if err := validateExplicitRecoveryAuthority(record, snapshot); err != nil {
			return err
		}
		owner, err := localevidence.LoadOwnerCustody(workspace)
		if err != nil {
			return err
		}
		if owner.OwnerRef != record.OwnerRef || owner.Binding.SiteRef != change.SiteRef || owner.Binding.NodeRef != change.NodeRef {
			return errors.New("application release checkpoint differs from the node owner")
		}
		staged, err := backuplifecycle.LoadRestoreResultForOperation(workspace, "restore-"+record.OperationID)
		if err != nil {
			return err
		}
		err = store.WithRuntimeCustody(ctx, workspace, snapshot.ID, func(ctx context.Context, custody upgradelifecycle.MaterializedRuntimeCustody) error {
			graph := custody.Graph()
			if graph.OperationID != record.OperationID || graph.PlanBinding != snapshot.Lineage.Binding || graph.ManifestHash != snapshot.Lineage.ManifestHash {
				return errors.New("application recovery graph differs from its signed checkpoint")
			}
			// A class-based backup may have staged only part of the graph.
			// Use precisely the selection the recovery command can put back.
			authority, err := custody.BindRestore(staged)
			if err != nil {
				return err
			}
			authority, err = publicUpgradeReturnAuthority(authority, graph)
			if err != nil {
				return err
			}
			if err := applicationUpgradeCoverage(graph, authority, snapshot.RuntimeOpenTofu, change); err != nil {
				return err
			}
			// Reserve the remaining target transitions through commit-started
			// before checking the return budget, including interrupted replays.
			transitions := 4
			if record.Phase == lifecyclemutation.PhaseTargetGenerateStarted {
				transitions += 2
			}
			if err := requirePublicUpgradeReturnRoom(room-transitions, len(authority.Volumes)); err != nil {
				return err
			}
			runtime, err := restoreactivation.NewDockerRuntime(workspace)
			if err != nil {
				return err
			}
			return runtime.Inspect(ctx, authority)
		})
		if err != nil {
			return err
		}
		// The prior tag may no longer be downloadable. Docker resolves the
		// recorded repository and manifest digest, never a mutable tag.
		ref, digest, ok := strings.Cut(change.PriorImage, "@")
		if !ok || !sha256DigestPattern.MatchString(digest) {
			return errors.New("application recovery image is not pinned")
		}
		client := docker.NewLocalClient(docker.WithTimeout(publicUpgradeImageQuery))
		id, err := queryPublicUpgradeDocker(ctx, client, "image", "inspect", "--format", "{{.Id}}", publicUpgradeImageRepository(ref)+"@"+digest)
		if err != nil || !sha256DigestPattern.MatchString(strings.TrimSpace(string(id))) {
			return errors.New("application recovery image is unavailable locally")
		}
		return nil
	}
}

func applicationUpgradeComposePath(project string) string {
	return path.Join(".stackkit", "runtime", "applications", project, "compose.yaml")
}

// The digest is computed on the same bytes from which the adapter read the
// prior image and volume names. Equal volume counts alone are insufficient.
func applicationUpgradeCoverage(graph restoreactivation.RuntimeRecoveryGraph, staged restoreactivation.Authority, roots []upgradelifecycle.ExecutorStateOpenTofuRoot, change nativehost.ApplicationMajorUpgrade) error {
	found := false
	for _, runtime := range graph.ComposeRuntimes {
		if runtime.Project != change.Project {
			continue
		}
		if found || runtime.Path != applicationUpgradeComposePath(change.Project) || runtime.Digest != change.ComposeDigest {
			return errors.New("application Compose file differs from its upgrade checkpoint")
		}
		// The rollback writes the prior Compose file and environment from
		// this exact OpenTofu root before starting the recovered release.
		if !slices.ContainsFunc(roots, func(root upgradelifecycle.ExecutorStateOpenTofuRoot) bool {
			return root.Compose.Path == runtime.Path && root.Compose.SHA256 == runtime.Digest &&
				runtime.EnvironmentPath != "" && root.Environment.Path == runtime.EnvironmentPath &&
				root.Environment.SHA256 == runtime.EnvironmentDigest
		}) {
			return errors.New("application has no restorable runtime root")
		}
		found = true
	}
	var volumes []string
	for _, volume := range graph.VolumeDetails {
		if volume.ComposeProject == change.Project {
			if volume.LiveName != change.Project+"_"+volume.LogicalName || !slices.Contains(graph.Volumes, volume.LiveName) ||
				!slices.Contains(staged.Volumes, volume.LiveName) {
				return errors.New("application volume differs from its recovery binding")
			}
			volumes = append(volumes, volume.LogicalName)
		}
	}
	slices.Sort(volumes)
	if !found || len(volumes) == 0 || !slices.Equal(volumes, change.Volumes) {
		return errors.New("application data is not covered by the upgrade checkpoint")
	}
	return nil
}
