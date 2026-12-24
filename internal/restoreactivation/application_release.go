package restoreactivation

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// DeriveApplicationReleaseAuthority narrows restore authority to one
// standalone Compose application, or the native Marketplace installation, and
// its governed persistent volumes for a scoped release change, against the current applied plan. Its rollback
// volumes are bound to the operation, so the release rollback rebuilds the
// same authority from its signed record without the plan the target release
// generated.
func DeriveApplicationReleaseAuthority(workspace string, plan generationartifact.VerifiedPlan, manifest generationartifact.ArtifactManifest, lineage backuplifecycle.AuthorityLineage, operation, workload string) (Authority, error) {
	if !activationOperationPattern.MatchString(operation) || !portableNamePattern.MatchString(workload) {
		return Authority{}, errors.New("restoreactivation: invalid release operation or workload")
	}
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return Authority{}, err
	}
	graph, err := DeriveRuntimeRecoveryGraph(workspace, plan, manifest, operation)
	if err != nil {
		return Authority{}, err
	}
	if lineage.Binding != plan.Binding() || lineage.ManifestHash != graph.ManifestHash {
		return Authority{}, errors.New("restoreactivation: release change requires the current applied Plan")
	}
	root, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(graph.CorePolicyPath)))
	if err != nil {
		return Authority{}, err
	}
	if runtimeFileDigest(root) != graph.CorePolicyDigest {
		return Authority{}, errors.New("restoreactivation: backup policy differs from verified generation")
	}
	policy, err := localbackuppolicy.Decode(root)
	if err != nil {
		return Authority{}, err
	}
	if _, err := ApplicationTransferPersistentWorkloads(policy, []string{workload}); err != nil {
		return Authority{}, errors.New("restoreactivation: the application has no governed persistent data to retain")
	}
	runtime, err := applicationReleaseRuntime(workspace, plan, manifest, operation, workload)
	if err != nil {
		return Authority{}, err
	}
	var details []Volume
	for _, declared := range policy.Source.ApplicationVolumes {
		if declared.WorkloadRef != workload {
			continue
		}
		index := slices.IndexFunc(graph.VolumeDetails, func(v Volume) bool { return v.LiveName == declared.VolumeName })
		if index < 0 || graph.VolumeDetails[index].ComposeProject != runtime.Project {
			return Authority{}, errors.New("restoreactivation: application volume is outside its runtime authority")
		}
		details = append(details, graph.VolumeDetails[index])
	}
	sortVolumesByLiveName(details)
	names := make([]string, len(details))
	for i, v := range details {
		names[i] = v.LiveName
	}
	hash, err := resolvedplan.CanonicalSHA256(names)
	if err != nil {
		return Authority{}, err
	}
	return Authority{OperationID: operation, RenderTarget: graph.RenderTarget, OwnerRef: owner.OwnerRef, PlanHash: graph.PlanHash, ManifestHash: graph.ManifestHash, ApplyResultHash: lineage.ApplyResultHash, ManagedVolumeSetHash: hash, StackID: graph.StackID, ComposeProject: graph.ComposeProject, ComposePath: graph.ComposePath, ComposeDigest: graph.ComposeDigest, ComposeRuntimes: []ComposeRuntime{runtime}, KopiaHelperImage: graph.KopiaHelperImage, StagingVolume: graph.StagingVolume, Volumes: names, VolumeDetails: details}, nil
}

// applicationReleaseRuntime binds the one Compose runtime a release change
// holds. A curated application is its standalone Compose bundle; the
// Marketplace is its native node installation (fixed project
// stackkit-marketplace), whose Coolify database, Redis and storage volumes
// form the retained data and whose private runtime files the caller retains
// beside them.
func applicationReleaseRuntime(workspace string, plan generationartifact.VerifiedPlan, manifest generationartifact.ArtifactManifest, operation, workload string) (ComposeRuntime, error) {
	if workload == "marketplace" {
		marketplace, err := DeriveMarketplaceRuntimeCustody(workspace, plan, manifest, operation)
		if err != nil {
			return ComposeRuntime{}, err
		}
		if marketplace == nil || marketplace.Runtime.Project != localbackuppolicy.MarketplaceComposeProject {
			return ComposeRuntime{}, errors.New("restoreactivation: the Marketplace release change requires its applied native installation")
		}
		for _, file := range marketplace.Files {
			clear(file.Data)
		}
		return marketplace.Runtime, nil
	}
	custody, err := ApplicationTransferRuntimeCustody(workspace, plan, manifest, []string{workload})
	if err != nil {
		return ComposeRuntime{}, err
	}
	if len(custody) != 1 {
		return ComposeRuntime{}, errors.New("restoreactivation: a release change covers exactly one Compose project")
	}
	return custody[0].Runtime, nil
}

// HoldApplicationProject stops every container of one Compose project and any
// copy helper still bound to the operation. It reads only Docker labels, so a
// rollback can hold the application whichever release last rendered it.
func HoldApplicationProject(ctx context.Context, workspace string, authority Authority, project string) error {
	runtime, err := newReleaseDockerRuntime(workspace)
	if err != nil {
		return err
	}
	if err := runtime.stopCopyHelpers(ctx, authority); err != nil {
		return err
	}
	ids, err := runtime.projectContainers(ctx, project, false)
	if err != nil || len(ids) == 0 {
		return err
	}
	_, err = runtime.docker(ctx, append([]string{"stop", "--time", "60"}, ids...)...)
	return wrapDocker("stop application project "+project, err)
}

const (
	resumePatience = 5 * time.Minute
	resumeInterval = 15 * time.Second
	// resumeCallLimit ends one Compose call. Compose waits without a limit for a
	// dependency that restarts for ever and so never becomes unhealthy.
	resumeCallLimit = 10 * time.Minute
	// resumeSettled is how long a started container runs before it counts.
	resumeSettled = 10 * time.Second
)

// ResumeApplicationProject starts the held containers of one Compose project
// unchanged, in the dependency order their labels carry: a one-shot runs again,
// as at every `docker compose up`, but only once the database it needs is
// healthy, and the application waits for it. Compose refuses the whole project
// when one container of that order is gone, such as an exited one-shot that
// `docker system prune` removed; then the containers that exist are started.
func ResumeApplicationProject(ctx context.Context, workspace, project string) error {
	runtime, err := newReleaseDockerRuntime(workspace)
	if err != nil {
		return err
	}
	ids, err := runtime.projectContainers(ctx, project, true)
	if err != nil || len(ids) == 0 {
		return err
	}
	refused := runtime.startProject(ctx, project, "start")
	if refused == nil || ctx.Err() != nil {
		return refused
	}
	if err := runtime.startExistingContainers(ctx, project, ids); err != nil {
		return errors.Join(refused, err)
	}
	return nil
}

// projectContainer is one existing container of a Compose project.
type projectContainer struct {
	ID      string            `json:"id"`
	Labels  map[string]string `json:"labels"`
	Restart string            `json:"restart"`
	State   struct {
		Status    string
		ExitCode  int
		StartedAt time.Time
		Health    *struct{ Status string }
	} `json:"state"`
}

const projectContainerFormat = `{"id":{{json .Id}},"labels":{{json .Config.Labels}},"restart":{{json .HostConfig.RestartPolicy.Name}},"state":{{json .State}}}`

func (c projectContainer) service() string { return c.Labels["com.docker.compose.service"] }

func (c projectContainer) oneShot() bool {
	lifecycle := c.Labels["io.stackkit.lifecycle"]
	return lifecycle == "one-shot" || lifecycle == "" && (c.Restart == "" || c.Restart == "no")
}

func (c projectContainer) runs() bool {
	return c.State.Status == "running" && (c.State.Health == nil || c.State.Health.Status != "unhealthy") && time.Since(c.State.StartedAt) >= resumeSettled
}

func (runtime *dockerRuntime) inspectContainers(ctx context.Context, ids []string) ([]projectContainer, error) {
	output, err := runtime.docker(ctx, append([]string{"inspect", "--type", "container", "--format", projectContainerFormat}, ids...)...)
	if err != nil {
		return nil, wrapDocker("inspect application project containers", err)
	}
	var containers []projectContainer
	for line := range strings.Lines(string(output)) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var container projectContainer
		if err := json.Unmarshal([]byte(line), &container); err != nil {
			return nil, wrapDocker("inspect application project containers", err)
		}
		containers = append(containers, container)
	}
	return containers, nil
}

// startExistingContainers starts what exists, a dependency before what needs
// it, and returns only once every container that has to run does. A one-shot
// that has done its work is left: nothing waits for it here, and it must not run
// beside the application.
func (runtime *dockerRuntime) startExistingContainers(ctx context.Context, project string, ids []string) error {
	containers, err := runtime.inspectContainers(ctx, ids)
	if err != nil {
		return err
	}
	args := []string{"start"}
	var required []string
	for _, container := range inDependencyOrder(containers) {
		if !container.oneShot() {
			required = append(required, container.ID)
		} else if container.State.Status == "exited" && container.State.ExitCode == 0 {
			continue
		}
		args = append(args, container.ID)
	}
	if len(required) == 0 {
		return errors.New("restoreactivation: application project " + project + " has no container left that runs it")
	}
	if _, err := runtime.docker(ctx, args...); err != nil {
		return wrapDocker("start the existing containers of "+project, err)
	}
	for patience := time.Now().Add(resumePatience); ; {
		containers, err := runtime.inspectContainers(ctx, required)
		if err != nil {
			return err
		}
		index := slices.IndexFunc(containers, func(container projectContainer) bool { return !container.runs() })
		if index < 0 {
			return nil
		}
		if time.Now().After(patience) {
			return errors.New("restoreactivation: " + containers[index].service() + " of " + project + " was started but does not run")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(resumeSettled / 2):
		}
	}
}

// inDependencyOrder orders containers by the depends_on label Compose writes
// ("service:condition:restart", separated by commas).
func inDependencyOrder(containers []projectContainer) []projectContainer {
	var ordered []projectContainer
	for rest := slices.Clone(containers); len(rest) > 0; {
		index := slices.IndexFunc(rest, func(container projectContainer) bool {
			return !slices.ContainsFunc(strings.Split(container.Labels["com.docker.compose.depends_on"], ","), func(dependency string) bool {
				needed, _, _ := strings.Cut(dependency, ":")
				return slices.ContainsFunc(rest, func(other projectContainer) bool { return other.ID != container.ID && other.service() == needed })
			})
		})
		index = max(index, 0) // A circle has no order; Compose never writes one.
		ordered = append(ordered, rest[index])
		rest = slices.Delete(rest, index, index+1)
	}
	return ordered
}

// ReturnApplicationComponent creates the removed container of a moved component
// again from the project's restored Compose file and starts the project in
// dependency order. No other container is replaced.
func ReturnApplicationComponent(ctx context.Context, workspace, project string) error {
	runtime, err := newReleaseDockerRuntime(workspace)
	if err != nil {
		return err
	}
	if _, err := runtime.projectContainers(ctx, project, true); err != nil {
		return err
	}
	directory := filepath.Join(runtime.workspace, ".stackkit", "runtime", "applications", project)
	return runtime.startProject(ctx, project, "--env-file", filepath.Join(directory, ".env"), "-f", filepath.Join(directory, "compose.yaml"),
		"up", "-d", "--no-build", "--pull", "never", "--no-recreate")
}

// startProject repeats a start while a dependency is still unhealthy. On a slow
// server its first health checks can fail; the container keeps starting.
func (runtime *dockerRuntime) startProject(ctx context.Context, project string, args ...string) error {
	for patience := time.Now().Add(resumePatience); ; {
		call, cancel := context.WithTimeout(ctx, resumeCallLimit)
		_, err := runtime.docker(call, append([]string{"compose", "--project-name", project}, args...)...)
		cancel()
		if err == nil || !strings.Contains(err.Error(), "is unhealthy") || time.Now().After(patience) {
			return wrapDocker("start application project "+project, err)
		}
		select {
		case <-ctx.Done():
			return wrapDocker("start application project "+project, err)
		case <-time.After(resumeInterval):
		}
	}
}

// RemoveApplicationComponent removes the stopped container of one component of
// a held Compose project together with its anonymous volumes. Named volumes
// stay, and the next Apply creates the container again.
func RemoveApplicationComponent(ctx context.Context, workspace, project, component string) error {
	runtime, err := newReleaseDockerRuntime(workspace)
	if err != nil {
		return err
	}
	if !portableNamePattern.MatchString(component) {
		return errors.New("restoreactivation: invalid application component")
	}
	ids, err := runtime.projectContainers(ctx, project, true, "label=com.docker.compose.service="+component)
	if err != nil || len(ids) == 0 {
		return err
	}
	// Without --force a container that runs again is never removed.
	_, err = runtime.docker(ctx, append([]string{"rm", "--volumes"}, ids...)...)
	return wrapDocker("remove application component "+component, err)
}

func newReleaseDockerRuntime(workspace string) (*dockerRuntime, error) {
	runtime, err := NewDockerRuntime(workspace)
	if err != nil {
		return nil, err
	}
	return runtime.(*dockerRuntime), nil
}

func (runtime *dockerRuntime) projectContainers(ctx context.Context, project string, all bool, filters ...string) ([]string, error) {
	if !portableNamePattern.MatchString(strings.TrimPrefix(project, "stackkit-")) || !strings.HasPrefix(project, "stackkit-") {
		return nil, errors.New("restoreactivation: invalid application project")
	}
	args := []string{"ps", "-q", "--no-trunc", "--filter", "label=com.docker.compose.project=" + project}
	for _, filter := range filters {
		args = append(args, "--filter", filter)
	}
	if all {
		args = append(args, "--all")
	}
	output, err := runtime.docker(ctx, args...)
	if err != nil {
		return nil, wrapDocker("list application project containers", err)
	}
	return strings.Fields(string(output)), nil
}

// DigestRetainedVolume reads the operation-bound retained copy of one volume
// back, read-only, as the same file-tree digest DigestVolume gives the live one.
func DigestRetainedVolume(ctx context.Context, workspace string, authority Authority, volume Volume) (backuplifecycle.VolumeReadback, error) {
	if err := requireAuthorityVolume(authority, volume); err != nil {
		return backuplifecycle.VolumeReadback{}, err
	}
	runtime, err := newReleaseDockerRuntime(workspace)
	if err != nil {
		return backuplifecycle.VolumeReadback{}, err
	}
	if err := runtime.inspectRollback(ctx, authority, volume); err != nil {
		return backuplifecycle.VolumeReadback{}, err
	}
	retained := volume
	retained.LiveName, retained.RollbackName = volume.RollbackName, volume.LiveName
	view := authority
	view.VolumeDetails = []Volume{retained}
	return runtime.DigestVolume(ctx, view, retained, false)
}
