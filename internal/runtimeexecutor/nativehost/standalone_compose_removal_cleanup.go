package nativehost

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localorigin"
	"github.com/kombifyio/stackkits/pkg/workloadremoval"
)

func standaloneComposeRejectUnsafeDelete(disposition string, hostPaths []standaloneComposeOwnedVolume) error {
	if disposition != workloadremoval.DataDispositionDelete || len(hostPaths) == 0 {
		return nil
	}
	names := make([]string, 0, len(hostPaths))
	for _, volume := range hostPaths {
		names = append(names, volume.Key+"="+volume.HostPath)
	}
	sort.Strings(names)
	return fmt.Errorf("cannot delete bind-mounted host-path data %s; named-volume deletion does not remove host media. Remove the workload with data retained and manage host media separately", strings.Join(names, ", "))
}

func (r standaloneComposeRemover) stopAndRemoveContainers(
	ctx context.Context,
	present []standaloneComposePresentContainer,
) error {
	for _, container := range present {
		if _, err := r.dockerCLI().Run(ctx, []string{"stop", container.ID}); err != nil {
			absent, absentErr := r.containerIDAbsent(ctx, container.ID)
			if absentErr != nil {
				return fmt.Errorf("stop standalone Compose container: %w", errors.Join(err, absentErr))
			}
			if !absent {
				return fmt.Errorf("stop standalone Compose container: %w", err)
			}
			continue
		}
		if _, err := r.dockerCLI().Run(ctx, []string{"rm", container.ID}); err != nil {
			absent, absentErr := r.containerIDAbsent(ctx, container.ID)
			if absentErr != nil {
				return fmt.Errorf("remove standalone Compose container: %w", errors.Join(err, absentErr))
			}
			if !absent {
				return fmt.Errorf("remove standalone Compose container: %w", err)
			}
		}
	}
	return nil
}

func (r standaloneComposeRemover) verifyAdmittedContainersAbsent(
	ctx context.Context,
	project standaloneComposeProject,
	present []standaloneComposePresentContainer,
) error {
	for _, container := range present {
		absent, err := r.containerIDAbsent(ctx, container.ID)
		if err != nil {
			return err
		}
		if !absent {
			return errors.New("admitted standalone Compose container is still present after removal")
		}
	}
	statuses, err := r.readComposeStatuses(ctx, project)
	if err != nil {
		return err
	}
	if len(statuses) != 0 {
		return errors.New("standalone Compose project has replacement containers after admitted identity removal")
	}
	return nil
}

func (r standaloneComposeRemover) containerIDAbsent(ctx context.Context, id string) (bool, error) {
	raw, err := r.dockerCLI().Run(ctx, []string{"ps", "-aq", "--no-trunc", "--filter", "id=" + id})
	if err != nil {
		return false, fmt.Errorf("observe admitted container absence: %w", err)
	}
	observed := strings.Fields(string(raw))
	for _, actual := range observed {
		if actual != id {
			return false, errors.New("container absence readback escaped the exact identity filter")
		}
	}
	return len(observed) == 0, nil
}

func (r standaloneComposeRemover) deleteOwnedVolumes(
	ctx context.Context,
	project standaloneComposeProject,
	custody map[string]dockerVolumeInspect,
) error {
	keys := make([]string, 0, len(custody))
	for key := range custody {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		expected := custody[key]
		fresh, err := r.inspectVolume(ctx, expected.Name)
		if err != nil {
			present, presentErr := r.volumeNamePresent(ctx, expected.Name)
			if presentErr != nil {
				return fmt.Errorf("refresh owned standalone Compose volume %q before deletion: %w", key, presentErr)
			}
			if !present {
				continue
			}
			return fmt.Errorf("refresh owned standalone Compose volume %q before deletion: %w", key, err)
		}
		if err := verifyAdmittedLocalVolume(project, key, fresh); err != nil {
			return err
		}
		if fresh.Name != expected.Name || fresh.Driver != expected.Driver ||
			fresh.CreatedAt != expected.CreatedAt || fresh.Mountpoint != expected.Mountpoint ||
			fresh.Scope != expected.Scope || !maps.Equal(normalizedVolumeOptions(fresh.Options), normalizedVolumeOptions(expected.Options)) {
			return errors.New("standalone Compose volume identity differs from admitted custody")
		}
		if _, err := r.dockerCLI().Run(ctx, []string{"volume", "rm", fresh.Name}); err != nil {
			present, presentErr := r.volumeNamePresent(ctx, fresh.Name)
			if presentErr != nil {
				return fmt.Errorf("delete owned standalone Compose volume %q: %w", key, presentErr)
			}
			if !present {
				continue
			}
			return fmt.Errorf("delete owned standalone Compose volume %q: %w", key, err)
		}
	}
	for _, key := range keys {
		if err := r.deleteRetainedCopies(ctx, custody[key].Name); err != nil {
			return err
		}
	}
	return forgetDeletedApplicationAccounts(r.ops.workspaceRoot, project)
}

// forgetDeletedApplicationAccounts follows the deletion of an application's
// data: the accounts went with it, so the gate keeps no password of them.
func forgetDeletedApplicationAccounts(workspace string, project standaloneComposeProject) error {
	if application := accessgatetable.PersonApplicationSignIn(project.bundle.Route.ModuleRef); application != "" {
		return localevidence.ForgetApplicationAccounts(workspace, application, "")
	}
	return nil
}

// deleteRetainedCopies deletes what an update, a restore or the data checkpoint
// of a tag update kept beside the live volume. The person asked for the data to go, and a copy
// of a password vault or of somebody's files is that data.
func (r standaloneComposeRemover) deleteRetainedCopies(ctx context.Context, live string) error {
	raw, err := r.dockerCLI().Run(ctx, []string{"volume", "ls", "--filter", retainedCopyFilter + live, "--format", "{{.Name}}"})
	if err != nil {
		return fmt.Errorf("list the retained copies of %q: %w", live, err)
	}
	for _, name := range strings.Fields(string(raw)) {
		if !strings.HasPrefix(name, live+"-rollback-") && !strings.HasPrefix(name, live+"-checkpoint-") {
			return fmt.Errorf("volume %q names %q as its source but is not one of its retained copies", name, live)
		}
		if _, err := r.dockerCLI().Run(ctx, []string{"volume", "rm", name}); err != nil {
			return fmt.Errorf("delete the retained copy %q: %w", name, err)
		}
	}
	return nil
}

// retainedCopyFilter is the label internal/restoreactivation puts on every
// copy of a live volume.
const retainedCopyFilter = "label=io.stackkit.restore.source="

func (r standaloneComposeRemover) withdrawOrigin(request workloadremoval.Request, project standaloneComposeProject) error {
	if project.bundle.Route.ServiceRef == "" {
		return nil
	}
	custody, err := r.loadVolumeCustody(request, project)
	if err != nil {
		return err
	}
	return localorigin.WithdrawBackend(r.ops.workspaceRoot, localorigin.Backend{
		ModuleRef: project.bundle.ModuleRef, UnitRef: project.unitRef, InstanceRef: project.bundle.InstanceRef,
		NodeRef: project.bundle.NodeRef, ServiceRef: project.bundle.Route.ServiceRef, ContainerID: custody.EntryContainerID,
	})
}
