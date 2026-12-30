package restoreactivation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/ownappfirewall"
)

func (runtime *dockerRuntime) Inspect(ctx context.Context, authority Authority) error {
	if err := runtime.verifyCompose(authority); err != nil {
		return err
	}
	expected := make(map[string]string, len(authority.VolumeDetails)+1)
	projects := make(map[string]string, len(authority.VolumeDetails)+1)
	for _, volume := range authority.VolumeDetails {
		expected[volume.LiveName] = volume.LogicalName
		project := volume.ComposeProject
		if project == "" {
			project = authority.ComposeProject
		}
		projects[volume.LiveName] = project
	}
	stagingLogical := strings.TrimPrefix(
		authority.StagingVolume, authority.ComposeProject+"_",
	)
	if stagingLogical == authority.StagingVolume || stagingLogical == "" {
		return errors.New("restoreactivation: staging volume is outside the Compose project")
	}
	expected[authority.StagingVolume] = stagingLogical
	projects[authority.StagingVolume] = authority.ComposeProject
	for name, logical := range expected {
		output, err := runtime.docker(ctx, "volume", "inspect", name)
		if err != nil {
			return fmt.Errorf("restoreactivation: inspect Docker volume %s: %w", name, err)
		}
		var inspected []struct {
			Name   string            `json:"Name"`
			Driver string            `json:"Driver"`
			Labels map[string]string `json:"Labels"`
		}
		if err := json.Unmarshal(output, &inspected); err != nil || len(inspected) != 1 {
			return fmt.Errorf("restoreactivation: Docker volume %s inspection is invalid", name)
		}
		volume := inspected[0]
		if volume.Name != name || volume.Driver != "local" ||
			volume.Labels["com.docker.compose.project"] != projects[name] ||
			volume.Labels["com.docker.compose.volume"] != logical {
			return fmt.Errorf("restoreactivation: Docker volume %s is not owned by the verified Compose project", name)
		}
	}
	return nil
}

func (runtime *dockerRuntime) ValidateStaging(ctx context.Context, authority Authority) error {
	paths := make([]string, 0, len(authority.VolumeDetails))
	for _, volume := range authority.VolumeDetails {
		relative, err := stagingVolumeRelativePath(authority, volume)
		if err != nil {
			return err
		}
		paths = append(paths, relative)
	}
	args := []string{
		"run", "--name", helperName(authority, "staging"),
		"--label", "io.stackkit.restore.operation=" + authority.OperationID,
		"--label", "io.stackkit.restore.plan=" + authority.PlanHash,
		"--rm", "--network", "none", "--read-only",
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--mount", "type=volume,src=" + authority.StagingVolume + ",dst=/staging,readonly",
		"--entrypoint", "/bin/sh",
		authority.KopiaHelperImage,
		"-ceu", stagingValidationScript, "--", "/staging",
	}
	args = append(args, paths...)
	if _, err := runtime.docker(ctx, args...); err != nil {
		return fmt.Errorf("restoreactivation: validate exact staged volume set: %w", err)
	}
	return nil
}

func (runtime *dockerRuntime) Stop(ctx context.Context, authority Authority) error {
	if err := runtime.verifyCompose(authority); err != nil {
		return err
	}
	// Killing the Docker CLI does not guarantee that its daemon-side helper
	// stopped copying. End only helpers bound to this exact operation before
	// any resumed copy or service restart can touch the same volumes.
	if err := runtime.stopCopyHelpers(ctx, authority); err != nil {
		return err
	}
	runtimes := authorityComposeRuntimes(authority)
	for index := len(runtimes) - 1; index >= 0; index-- {
		composePath, err := runtime.verifiedComposeRuntimePath(runtimes[index])
		if err != nil {
			return err
		}
		prefix, err := runtime.composeRuntimeArgs(runtimes[index], composePath)
		if err != nil {
			return err
		}
		// The firewall watcher of an own project restarts failed services; it
		// must not start one again while its volumes are replaced.
		if err = ownappfirewall.HoldProject(runtimes[index].Project + "_private"); err != nil {
			return err
		}
		if _, err = runtime.docker(
			ctx, append(prefix, "stop", "--timeout", "60")...,
		); err != nil {
			return wrapDocker("stop verified Compose runtime "+runtimes[index].Project, err)
		}
	}
	return nil
}

func (runtime *dockerRuntime) PrepareRollback(
	ctx context.Context,
	authority Authority,
	volume Volume,
) error {
	if err := requireAuthorityVolume(authority, volume); err != nil {
		return err
	}
	if _, err := runtime.docker(
		ctx, "volume", "create", "--driver", "local",
		"--label", "io.stackkit.restore.operation="+authority.OperationID,
		"--label", "io.stackkit.restore.source="+volume.LiveName,
		"--label", "io.stackkit.restore.role=rollback",
		volume.RollbackName,
	); err != nil {
		return wrapDocker("create rollback volume", err)
	}
	if err := runtime.inspectRollback(ctx, authority, volume); err != nil {
		return err
	}
	return runtime.copyVolume(
		ctx, authority, volume, volume.LiveName, "/", volume.RollbackName,
	)
}

func (runtime *dockerRuntime) ActivateVolume(
	ctx context.Context,
	authority Authority,
	volume Volume,
) error {
	if err := requireAuthorityVolume(authority, volume); err != nil {
		return err
	}
	relative, err := stagingVolumeRelativePath(authority, volume)
	if err != nil {
		return err
	}
	return runtime.copyVolume(
		ctx, authority, volume, authority.StagingVolume,
		"/"+relative, volume.LiveName,
	)
}

func stagingVolumeRelativePath(authority Authority, volume Volume) (string, error) {
	if path.Dir(authority.StagingPath) != "/restore-staging" {
		return "", errors.New("restoreactivation: staged result root is not governed")
	}
	stagingLeaf := path.Base(authority.StagingPath)
	if len(stagingLeaf) != 64 {
		return "", errors.New("restoreactivation: staged result identity is invalid")
	}
	liveRelative := strings.TrimPrefix(volume.StagingPath, authority.StagingPath+"/")
	if liveRelative == volume.StagingPath || liveRelative == "" ||
		strings.HasPrefix(liveRelative, "/") || strings.Contains(liveRelative, "..") {
		return "", errors.New("restoreactivation: staged volume path is outside the signed restore root")
	}
	return path.Join(stagingLeaf, liveRelative), nil
}

func (runtime *dockerRuntime) RestoreVolume(
	ctx context.Context,
	authority Authority,
	volume Volume,
) error {
	if err := requireAuthorityVolume(authority, volume); err != nil {
		return err
	}
	if err := runtime.inspectRollback(ctx, authority, volume); err != nil {
		return err
	}
	return runtime.copyVolume(
		ctx, authority, volume, volume.RollbackName, "/", volume.LiveName,
	)
}

func (runtime *dockerRuntime) Start(ctx context.Context, authority Authority) error {
	if err := runtime.verifyCompose(authority); err != nil {
		return err
	}
	for _, composeRuntime := range authorityComposeRuntimes(authority) {
		composePath, err := runtime.verifiedComposeRuntimePath(composeRuntime)
		if err != nil {
			return err
		}
		prefix, err := runtime.composeRuntimeArgs(composeRuntime, composePath)
		if err != nil {
			return err
		}
		start := append(prefix, "up", "-d")
		if composeRuntime.Execution == nativeDockerExecution {
			// Compose starts the provider's existing containers in dependency
			// order. `up` would replace them and strand the owning root's state.
			start = append(prefix, "start")
		}
		if len(composeRuntime.Readiness) == 0 {
			start = append(start, "--wait", "--wait-timeout", "600")
		}
		// Wrapper workloads declaring the restore-activation variable are
		// recreated with side effects held. Native restart cannot rewrite the
		// provider-owned environment; native admission excludes those workloads.
		var extra []string
		if composeRuntime.Execution == "" {
			extra = []string{architecturev2renderer.RestoreActivationComposeVariable + "=true"}
		}
		if _, err = runtime.dockerWithEnvironment(ctx, extra, start...); err != nil {
			return wrapDocker("start verified Compose runtime "+composeRuntime.Project, err)
		}
		if err = ownappfirewall.ReleaseProject(composeRuntime.Project + "_private"); err != nil {
			return err
		}
		if len(composeRuntime.Readiness) != 0 {
			if err := runtime.waitForBlockingComposeReadiness(ctx, prefix, composeRuntime); err != nil {
				return err
			}
		}
	}
	return nil
}
