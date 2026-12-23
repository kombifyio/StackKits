package restoreactivation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// RetiredApplicationRuntime is what a completed move away left of one
// application on this server, as the signed removal of that move recorded it.
type RetiredApplicationRuntime struct {
	ComposeProject, WorkingDir string
	Volumes                    []RetiredApplicationVolume
}

// RetiredApplicationVolume is the exact Docker identity of one retained data
// volume. A volume created again under the same name has another CreatedAt.
type RetiredApplicationVolume struct {
	Name, LogicalName, Driver, CreatedAt, Mountpoint, Scope string
	Options                                                 map[string]string
}

// RequireApplicationTransferTargetAbsentOrRetired is
// RequireApplicationTransferTargetAbsent for a server the application comes back
// to. For the workloads in retired it accepts exactly what the completed move
// away left: the rendered directory, the Compose networks and the data volumes
// with the recorded identity. It changes nothing.
func RequireApplicationTransferTargetAbsentOrRetired(ctx context.Context, workspace string, policy localbackuppolicy.Policy, workloads []string, retired map[string]RetiredApplicationRuntime, closure ...[]localbackuppolicy.ApplicationRuntime) error {
	if err := RequireRetiredApplicationsAtRest(ctx, workspace, retired); err != nil {
		return err
	}
	return requireApplicationTransferTargetAbsent(ctx, workspace, policy, workloads, false, retired, closure...)
}

// RequireRetiredApplicationsAtRest refuses leftovers of a completed move that
// are more or other than its signed removal recorded, or that anything on this
// server still uses.
func RequireRetiredApplicationsAtRest(ctx context.Context, workspace string, retired map[string]RetiredApplicationRuntime) error {
	if len(retired) == 0 {
		return nil
	}
	r, err := NewDockerRuntime(workspace)
	if err != nil {
		return err
	}
	_, err = r.(*dockerRuntime).retiredVolumesAtRest(ctx, retired)
	return err
}

// ClearRetiredApplicationRuntimes removes the superseded data volumes and the
// Compose networks a completed move away left, and moves the rendered
// directories to .stackkit/runtime/retired-transfers. The caller has verified
// the returning archive, which holds the newer data; its source keeps that data
// until this server activated it. A repeated run continues an interrupted one.
func ClearRetiredApplicationRuntimes(ctx context.Context, workspace, transferID string, retired map[string]RetiredApplicationRuntime) error {
	if len(retired) == 0 {
		return nil
	}
	r, err := NewDockerRuntime(workspace)
	if err != nil {
		return err
	}
	runtime := r.(*dockerRuntime)
	volumes, err := runtime.retiredVolumesAtRest(ctx, retired)
	if err != nil {
		return err
	}
	for _, volume := range volumes {
		// Docker itself refuses a volume any container still references.
		if _, err := runtime.docker(ctx, "volume", "rm", volume); err != nil {
			return wrapDocker("remove superseded volume "+volume, err)
		}
	}
	projects := make([]string, 0, len(retired))
	for _, workload := range slices.Sorted(maps.Keys(retired)) {
		project := retired[workload].ComposeProject
		projects = append(projects, project)
		networks, err := runtime.docker(ctx, "network", "ls", "-q", "--filter", "label=com.docker.compose.project="+project)
		if err != nil {
			return err
		}
		for _, network := range strings.Fields(string(networks)) {
			if _, err := runtime.docker(ctx, "network", "rm", network); err != nil {
				return wrapDocker("remove retired network of "+project, err)
			}
		}
	}
	return setAsideRenderedRuntimes(workspace, "retired-transfers", transferID, projects)
}

// retiredVolumesAtRest returns the retained volumes that still exist, after it
// proved that they are the recorded ones, that the projects own no other volume
// and no container, and that no container of another project has them mounted.
func (runtime *dockerRuntime) retiredVolumesAtRest(ctx context.Context, retired map[string]RetiredApplicationRuntime) ([]string, error) {
	listed, err := runtime.docker(ctx, "volume", "ls", "--format", "{{.Name}}")
	if err != nil {
		return nil, err
	}
	existing := strings.Fields(string(listed))
	var present []RetiredApplicationVolume
	for _, workload := range slices.Sorted(maps.Keys(retired)) {
		left := retired[workload]
		if !strings.HasPrefix(left.ComposeProject, "stackkit-"+workload+"-") || left.WorkingDir == "" {
			return nil, fmt.Errorf("the earlier move of %s recorded another runtime", workload)
		}
		for _, filter := range []string{
			"label=com.docker.compose.project=" + left.ComposeProject,
			"label=com.docker.compose.project.working_dir=" + left.WorkingDir,
		} {
			containers, err := runtime.docker(ctx, "ps", "-aq", "--filter", filter)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(string(containers)) != "" {
				return nil, errors.New("receiving workload already owns containers")
			}
		}
		owned, err := runtime.docker(ctx, "volume", "ls", "-q", "--filter", "label=com.docker.compose.project="+left.ComposeProject)
		if err != nil {
			return nil, err
		}
		for _, name := range strings.Fields(string(owned)) {
			if !slices.ContainsFunc(left.Volumes, func(v RetiredApplicationVolume) bool { return v.Name == name }) {
				return nil, fmt.Errorf("data volume %s is not one the earlier move of %s left here", name, workload)
			}
		}
		for _, volume := range left.Volumes {
			if !slices.Contains(existing, volume.Name) {
				continue
			}
			if err := runtime.requireRetiredVolume(ctx, left.ComposeProject, volume); err != nil {
				return nil, err
			}
			present = append(present, volume)
		}
	}
	if err := runtime.requireVolumesUnmounted(ctx, present); err != nil {
		return nil, err
	}
	names := make([]string, len(present))
	for i, volume := range present {
		names[i] = volume.Name
	}
	return names, nil
}

func (runtime *dockerRuntime) requireRetiredVolume(ctx context.Context, project string, want RetiredApplicationVolume) error {
	raw, err := runtime.docker(ctx, "volume", "inspect", want.Name)
	if err != nil {
		return err
	}
	var observed []struct {
		Name, Driver, CreatedAt, Mountpoint, Scope string
		Labels, Options                            map[string]string
	}
	if err := json.Unmarshal(raw, &observed); err != nil || len(observed) != 1 {
		return errors.New("invalid retained volume observation")
	}
	got := observed[0]
	if want.CreatedAt == "" || want.Mountpoint == "" || got.Name != want.Name || got.Driver != want.Driver ||
		got.CreatedAt != want.CreatedAt || got.Mountpoint != want.Mountpoint || got.Scope != want.Scope ||
		len(got.Options) != 0 || len(want.Options) != 0 ||
		got.Labels["com.docker.compose.project"] != project || got.Labels["com.docker.compose.volume"] != want.LogicalName {
		return fmt.Errorf("data volume %s is not the one the earlier move left here", want.Name)
	}
	return nil
}

// requireVolumesUnmounted also finds a container that binds the volume directory
// by path, as the backup service does. Docker does not count that as a use, and
// the container would keep reading the removed directory instead of the new one.
func (runtime *dockerRuntime) requireVolumesUnmounted(ctx context.Context, volumes []RetiredApplicationVolume) error {
	if len(volumes) == 0 {
		return nil
	}
	listed, err := runtime.docker(ctx, "ps", "-aq", "--no-trunc")
	if err != nil {
		return err
	}
	ids := strings.Fields(string(listed))
	if len(ids) == 0 {
		return nil
	}
	raw, err := runtime.docker(ctx, append([]string{"inspect"}, ids...)...)
	if err != nil {
		return err
	}
	var containers []struct {
		Name   string
		Mounts []struct{ Name, Source string }
	}
	if err := json.Unmarshal(raw, &containers); err != nil || len(containers) != len(ids) {
		return errors.New("invalid container observation")
	}
	for _, container := range containers {
		for _, mount := range container.Mounts {
			for _, volume := range volumes {
				if mount.Name == volume.Name || mount.Source == volume.Mountpoint || strings.HasPrefix(mount.Source, volume.Mountpoint+"/") {
					return fmt.Errorf("container %s still uses data volume %s that an earlier move left here: settle that move with stackkit apply before the application comes back", strings.TrimPrefix(container.Name, "/"), volume.Name)
				}
			}
		}
	}
	return nil
}
