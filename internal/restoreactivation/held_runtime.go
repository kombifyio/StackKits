package restoreactivation

import (
	"context"
	"slices"
	"strings"
)

// A release return replaces the data of the whole home while the containers of
// the newer release still exist. These steps read Docker labels and mounts, so
// they work whichever release last rendered a project.

// HeldContainer is one container outside the home's Compose projects that a
// return stopped because it uses the returned data.
type HeldContainer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// VolumeContainers lists the running containers that mount a volume of the
// authority.
func VolumeContainers(ctx context.Context, workspace string, authority Authority) ([]HeldContainer, error) {
	runtime, err := newReleaseDockerRuntime(workspace)
	if err != nil {
		return nil, err
	}
	var found []HeldContainer
	for _, volume := range authority.VolumeDetails {
		output, err := runtime.docker(ctx, "ps", "--no-trunc", "--filter", "volume="+volume.LiveName, "--format", "{{.ID}} {{.Names}}")
		if err != nil {
			return nil, wrapDocker("list the containers that use "+volume.LiveName, err)
		}
		for _, line := range strings.Split(string(output), "\n") {
			id, names, listed := strings.Cut(strings.TrimSpace(line), " ")
			name, _, _ := strings.Cut(names, ",")
			container := HeldContainer{ID: id, Name: name}
			if listed && !slices.Contains(found, container) {
				found = append(found, container)
			}
		}
	}
	return found, nil
}

// StopContainers stops the given containers.
func StopContainers(ctx context.Context, workspace string, containers []HeldContainer) error {
	runtime, err := newReleaseDockerRuntime(workspace)
	if err != nil {
		return err
	}
	args := []string{"stop", "--time", "60"}
	for _, container := range containers {
		args = append(args, container.ID)
	}
	_, err = runtime.docker(ctx, args...)
	return wrapDocker("stop the containers that use the data", err)
}

// RestartContainers starts each given container that does not run and returns
// the ones that still do not.
func RestartContainers(ctx context.Context, workspace string, containers []HeldContainer) []HeldContainer {
	var stopped []HeldContainer
	runtime, err := newReleaseDockerRuntime(workspace)
	for _, container := range containers {
		if err == nil {
			_, startErr := runtime.docker(ctx, "start", container.ID)
			state, stateErr := runtime.docker(ctx, "inspect", "--type", "container", "--format", "{{.State.Running}}", container.ID)
			if startErr == nil && stateErr == nil && strings.TrimSpace(string(state)) == "true" {
				continue
			}
		}
		stopped = append(stopped, container)
	}
	return stopped
}

// RemoveHeldProject removes the stopped containers of one held project. Every
// volume stays. Without --force a container that runs again is never removed.
func RemoveHeldProject(ctx context.Context, workspace, project string) error {
	runtime, err := newReleaseDockerRuntime(workspace)
	if err != nil {
		return err
	}
	ids, err := runtime.projectContainers(ctx, project, true)
	if err != nil || len(ids) == 0 {
		return err
	}
	_, err = runtime.docker(ctx, append([]string{"rm"}, ids...)...)
	return wrapDocker("remove the held containers of "+project, err)
}

// StartHeldRuntime brings one runtime up from its verified Compose file, in its
// dependency order: existing containers start unchanged, missing ones are
// created. A release whose Apply was killed between removing a container and
// recording it leaves a state that already names the prior payload, so the prior
// Apply would find nothing to do and never create that container again.
func StartHeldRuntime(ctx context.Context, workspace string, held ComposeRuntime) error {
	runtime, err := newReleaseDockerRuntime(workspace)
	if err != nil {
		return err
	}
	composePath, err := runtime.verifiedComposeRuntimePath(held)
	if err != nil {
		return err
	}
	args, err := runtime.composeRuntimeArgs(held, composePath)
	if err != nil {
		return err
	}
	// Compose waits without a limit for a dependency that restarts for ever.
	call, cancel := context.WithTimeout(ctx, resumeCallLimit)
	defer cancel()
	_, err = runtime.docker(call, append(args, "up", "-d", "--no-recreate")...)
	return wrapDocker("start the prior runtime "+held.Project, err)
}
