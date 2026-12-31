package backupexec

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/docker"
	"github.com/kombifyio/stackkits/internal/ownappfirewall"
)

// ManagedContainers returns every governed Core writer and every container in
// a selected application graph. Graph containers are included even without a
// persistent volume so dependent application services cannot keep writing while
// a database volume is snapshotted. Stopped containers are retained so a
// paused/restarting target cannot be silently ignored during validation.
func (q *dockerV2Quiescer) ManagedContainers(ctx context.Context) ([]QuiesceContainer, error) {
	if err := q.validateStoreSources(ctx); err != nil {
		return nil, err
	}
	client, err := q.client(ctx)
	if err != nil {
		return nil, err
	}
	admittedIDs, err := q.applicationContainerIDs(ctx)
	if err != nil {
		return nil, err
	}
	listed, err := client.ListContainers(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("list Docker containers for snapshot quiescence: %w", err)
	}
	observed := make([]QuiesceContainer, 0)
	seen := make(map[string]struct{}, len(listed))
	seenGraphComponents := make(map[string]map[string]string, len(q.applicationGraphs))
	for _, listedContainer := range listed {
		if strings.TrimSpace(listedContainer.ID) == "" {
			return nil, fmt.Errorf("Docker container listing contains an empty identity")
		}
		container, err := q.inspectWithClient(ctx, client, listedContainer.ID)
		if err != nil {
			return nil, err
		}
		if graph, exists := q.applicationGraphs[container.ComposeProject]; exists && graph.unlisted != "" && container.ComposeService == graph.unlisted &&
			admittedIDs[container.ComposeProject][graph.unlisted] != container.ID {
			return nil, fmt.Errorf("Docker container %q is not the adapter-admitted identity for Compose component %q in project %q", container.ID, graph.unlisted, container.ComposeProject)
		}
		container, include, err := q.classifyContainer(container)
		if err != nil {
			return nil, err
		}
		if container.ComponentRef != "" {
			if expectedID := admittedIDs[container.ComposeProject][container.ComponentRef]; expectedID != container.ID {
				return nil, fmt.Errorf("Docker container %q is not the adapter-admitted identity for Compose component %q in project %q", container.ID, container.ComponentRef, container.ComposeProject)
			}
		}
		if !include {
			continue
		}
		if _, duplicate := seen[container.ID]; duplicate {
			return nil, fmt.Errorf("Docker container %q appears more than once during snapshot quiescence", container.ID)
		}
		seen[container.ID] = struct{}{}
		if container.ComposeProject != "" {
			services := seenGraphComponents[container.ComposeProject]
			if services == nil {
				services = make(map[string]string)
				seenGraphComponents[container.ComposeProject] = services
			}
			if previousID, duplicate := services[container.ComponentRef]; duplicate {
				return nil, fmt.Errorf("selected Compose graph component %q in project %q has multiple Docker containers (%q and %q)", container.ComponentRef, container.ComposeProject, previousID, container.ID)
			}
			services[container.ComponentRef] = container.ID
		}
		observed = append(observed, container)
	}
	for project, graph := range q.applicationGraphs {
		if _, present := admittedIDs[project]; !present {
			// ErrApplicationAbsent: a container that appeared since was refused above.
			continue
		}
		seenServices := seenGraphComponents[project]
		for componentRef := range graph.components {
			if _, exists := seenServices[componentRef]; !exists {
				return nil, fmt.Errorf("selected Compose graph component %q in project %q has no exact Docker container", componentRef, project)
			}
		}
	}
	slices.SortFunc(observed, func(left, right QuiesceContainer) int {
		leftGraph := left.ComponentRef != ""
		rightGraph := right.ComponentRef != ""
		if leftGraph != rightGraph {
			if leftGraph {
				return -1
			}
			return 1
		}
		if leftGraph && left.ComposeProject != right.ComposeProject {
			return strings.Compare(left.ComposeProject, right.ComposeProject)
		}
		if leftGraph && left.StopOrder != right.StopOrder {
			if left.StopOrder < right.StopOrder {
				return -1
			}
			return 1
		}
		if leftGraph && left.ComponentRef != right.ComponentRef {
			return strings.Compare(left.ComponentRef, right.ComponentRef)
		}
		return strings.Compare(left.ID, right.ID)
	})
	return observed, nil
}

func (q *dockerV2Quiescer) verifyApplicationContainerIdentity(ctx context.Context, container QuiesceContainer) error {
	if container.ComponentRef == "" {
		return nil
	}
	admitted, err := q.applicationContainerIDs(ctx)
	if err != nil {
		return err
	}
	if admitted[container.ComposeProject][container.ComponentRef] != container.ID {
		return fmt.Errorf("Docker container %q is not the adapter-admitted identity for Compose component %q in project %q", container.ID, container.ComponentRef, container.ComposeProject)
	}
	return nil
}

func (q *dockerV2Quiescer) InspectContainer(ctx context.Context, id string) (QuiesceContainer, error) {
	for _, selected := range q.storeSelections {
		if selected.ExpectedGeneration.ContainerID == id {
			if err := q.validateStoreSources(ctx); err != nil {
				return QuiesceContainer{}, err
			}
		}
	}
	client, err := q.client(ctx)
	if err != nil {
		return QuiesceContainer{}, err
	}
	container, err := q.inspectWithClient(ctx, client, id)
	if err != nil {
		return QuiesceContainer{}, err
	}
	classified, _, err := q.classifyContainer(container)
	if err != nil {
		return QuiesceContainer{}, err
	}
	if err := q.verifyApplicationContainerIdentity(ctx, classified); err != nil {
		return QuiesceContainer{}, err
	}
	return classified, nil
}

func (q *dockerV2Quiescer) StopContainer(ctx context.Context, id string) error {
	client, err := q.client(ctx)
	if err != nil {
		return err
	}
	container, err := q.inspectWithClient(ctx, client, id)
	if err != nil {
		return err
	}
	container, _, err = q.classifyContainer(container)
	if err != nil {
		return err
	}
	if container.MarketplaceService != "" {
		return fmt.Errorf("Store component control requires its durable Coolify-owned handle; Docker fallback is denied")
	}
	if err := q.verifyApplicationContainerIdentity(ctx, container); err != nil {
		return err
	}
	if container.Paused || container.Restarting {
		return fmt.Errorf("Docker container %q is paused or restarting", container.ID)
	}
	if !container.Running {
		return nil
	}
	if _, ok := dockerStopSignal(container.StopSignal); !ok {
		return fmt.Errorf("Docker container %q has an unsupported stop signal", container.ID)
	}
	if graph, ok := q.applicationGraphs[container.ComposeProject]; ok && graph.runtime.Firewalled {
		// Without this the watcher could take the stop for a failure and start
		// the service again while its data is copied. StartContainer resumes it.
		if err := ownappfirewall.Hold(container.ComposeProject+"_private", container.ID); err != nil {
			return err
		}
	}
	controlled := false
	if q.applicationControl != nil && container.ComponentRef != "" {
		controlled, err = q.applicationControl(ctx, q.applicationGraphs[container.ComposeProject].runtime, container.ComponentRef, "stop")
		if err != nil {
			return err
		}
	}
	if !controlled {
		stopClient, err := q.clientWithCap(ctx, quiesceStopTimeout)
		if err != nil {
			return err
		}
		if err := stopClient.StopContainerWithTimeout(ctx, container.ID, quiesceStopGrace); err != nil {
			return fmt.Errorf("stop Docker container %q: %w", container.ID, err)
		}
	}
	stopped, err := q.inspectWithClient(ctx, client, container.ID)
	if err != nil {
		return err
	}
	stopped, _, err = q.classifyContainer(stopped)
	if err != nil {
		return err
	}
	if err := q.verifyApplicationContainerIdentity(ctx, stopped); err != nil {
		return err
	}
	// Docker keeps OOMKilled set for the rest of a container's run once any
	// process in its memory cgroup is OOM-killed, while the container itself
	// keeps running (Immich machine learning loses a model worker to its
	// memory limit and respawns it). That earlier kill says nothing about this
	// stop; only an OOM kill first seen after the stop makes it unclean.
	observed := stopped
	if container.OOMKilled {
		observed.OOMKilled = false
	}
	if err := validateCleanDockerStop(observed, container.StopSignal); err != nil {
		return fmt.Errorf("Docker container %q did not reach a clean stopped state: %w", container.ID, err)
	}
	return nil
}

func (q *dockerV2Quiescer) StartContainer(ctx context.Context, id string) error {
	client, err := q.client(ctx)
	if err != nil {
		return err
	}
	container, err := q.inspectWithClient(ctx, client, id)
	if err != nil {
		return err
	}
	container, _, err = q.classifyContainer(container)
	if err != nil {
		return err
	}
	if container.MarketplaceService != "" {
		return fmt.Errorf("Store component control requires its durable Coolify-owned handle; Docker fallback is denied")
	}
	if err := q.verifyApplicationContainerIdentity(ctx, container); err != nil {
		return err
	}
	if container.Paused || container.Restarting {
		return fmt.Errorf("Docker container %q is paused or restarting", container.ID)
	}
	if container.Lifecycle == "one-shot" {
		return fmt.Errorf("Docker one-shot container %q cannot be restarted by snapshot recovery", container.ID)
	}
	if container.Running {
		if graph, ok := q.applicationGraphs[container.ComposeProject]; ok && graph.runtime.Firewalled {
			return ownappfirewall.VerifyRunning(ctx, container.ComposeProject+"_private", container.ID, graph.runtime.FirewallRulesetDigest)
		}
		return nil
	}
	controlled := false
	if graph, ok := q.applicationGraphs[container.ComposeProject]; ok && graph.runtime.Firewalled {
		if err = ownappfirewall.Resume(ctx, container.ComposeProject+"_private", container.ID, graph.runtime.FirewallRulesetDigest); err != nil {
			return err
		}
		controlled = true
	}
	if !controlled && q.applicationControl != nil && container.ComponentRef != "" {
		controlled, err = q.applicationControl(ctx, q.applicationGraphs[container.ComposeProject].runtime, container.ComponentRef, "start")
		if err != nil {
			return err
		}
	}
	// startUnknown holds a start whose CLI was killed at its bound. The daemon
	// may still have applied it, so the start is never repeated blindly; the
	// state check below decides with a fresh bounded client. Only the exact
	// container, verified and running stably, settles it; anything else fails
	// with the unknown outcome kept in the chain.
	var startUnknown error
	if !controlled {
		startClient, err := q.clientWithCap(ctx, quiesceStartTimeout)
		if err != nil {
			return err
		}
		if err := startClient.StartContainer(ctx, container.ID); err != nil {
			if !errors.Is(err, docker.ErrCommandBoundEnded) {
				return fmt.Errorf("start Docker container %q: %w", container.ID, err)
			}
			startUnknown = fmt.Errorf("start Docker container %q: %w", container.ID, err)
			if client, err = q.client(ctx); err != nil {
				return errors.Join(startUnknown, err)
			}
		}
	}
	unknownOutcome := func(err error) error {
		if startUnknown == nil {
			return err
		}
		return errors.Join(startUnknown, err)
	}
	started, err := q.inspectWithClient(ctx, client, container.ID)
	if err != nil {
		return unknownOutcome(err)
	}
	started, _, err = q.classifyContainer(started)
	if err != nil {
		return unknownOutcome(err)
	}
	if err := q.verifyApplicationContainerIdentity(ctx, started); err != nil {
		return unknownOutcome(err)
	}
	if !started.Running || started.Paused || started.Restarting {
		return unknownOutcome(fmt.Errorf("Docker container %q did not reach a stable running state", container.ID))
	}
	// After an unknown outcome only the exact canonical identity in Docker's
	// own running status settles the start; a prefix match or a running flag
	// beside another status is not that container's completed start.
	if startUnknown != nil && (!canonicalContainerID.MatchString(container.ID) || started.ID != container.ID || started.Status != "running") {
		return unknownOutcome(fmt.Errorf("Docker container %q is not observed as the exact running container", container.ID))
	}
	return nil
}

var canonicalContainerID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// IsSuccessfulOneShotCompletion reports the only stopped state that is safe
// to treat as already completed during recovery. It deliberately requires
// the graph-bound lifecycle marker so a Core container's exit is never
// mistaken for application initialization completion.
func IsSuccessfulOneShotCompletion(container QuiesceContainer) bool {
	return container.Lifecycle == "one-shot" && !container.Running && !container.Paused && !container.Restarting &&
		strings.EqualFold(strings.TrimSpace(container.Status), "exited") && container.ExitCode == 0 &&
		!container.OOMKilled && strings.TrimSpace(container.Error) == ""
}

func (q *dockerV2Quiescer) client(ctx context.Context) (dockerQuiesceClient, error) {
	return q.clientWithCap(ctx, QuickOperationTimeout)
}

func (q *dockerV2Quiescer) clientWithCap(ctx context.Context, timeoutCap time.Duration) (dockerQuiesceClient, error) {
	if ctx == nil {
		return nil, fmt.Errorf("snapshot quiescence context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if q == nil || q.newClient == nil {
		return nil, fmt.Errorf("Docker snapshot quiescer is not initialized")
	}
	if q.initErr != nil {
		return nil, fmt.Errorf("Docker snapshot quiescer graph is invalid: %w", q.initErr)
	}
	return q.newClient(dockerTimeout(ctx, timeoutCap)), nil
}

func (q *dockerV2Quiescer) inspectWithClient(ctx context.Context, client dockerQuiesceClient, id string) (QuiesceContainer, error) {
	if strings.TrimSpace(id) == "" {
		return QuiesceContainer{}, fmt.Errorf("Docker container identity is required")
	}
	info, err := client.InspectContainer(ctx, id)
	if err != nil {
		return QuiesceContainer{}, fmt.Errorf("inspect exact Docker container %q for snapshot quiescence: %w", id, err)
	}
	if info == nil || strings.TrimSpace(info.ID) == "" {
		return QuiesceContainer{}, fmt.Errorf("Docker inspection for %q has no exact identity", id)
	}
	if info.ID != id && !strings.HasPrefix(info.ID, id) {
		return QuiesceContainer{}, fmt.Errorf("Docker inspection identity %q differs from requested %q", info.ID, id)
	}
	return ObserveQuiesceContainer(*info)
}

// ObserveQuiesceContainer projects only identity, mounts and power. Inherited
// environment/credential values never enter backup operation evidence.
func ObserveQuiesceContainer(value docker.ContainerInfo) (QuiesceContainer, error) {
	info := &value
	name := strings.TrimPrefix(strings.TrimSpace(info.Name), "/")
	if name == "" {
		return QuiesceContainer{}, fmt.Errorf("Docker container %q has no exact name", info.ID)
	}
	mounts := make([]QuiesceMount, 0, len(info.Mounts))
	for _, mount := range info.Mounts {
		mounts = append(mounts, QuiesceMount{
			Type: mount.Type, Name: mount.Name, Source: mount.Source,
			Destination: mount.Destination, RW: mount.RW, Propagation: mount.Propagation,
		})
	}
	slices.SortFunc(mounts, func(left, right QuiesceMount) int {
		if left.Destination != right.Destination {
			return strings.Compare(left.Destination, right.Destination)
		}
		if left.Type != right.Type {
			return strings.Compare(left.Type, right.Type)
		}
		if left.Name != right.Name {
			return strings.Compare(left.Name, right.Name)
		}
		return strings.Compare(left.Source, right.Source)
	})
	labels, err := composeIdentityLabels(info)
	if err != nil {
		return QuiesceContainer{}, err
	}
	image := strings.TrimSpace(info.Config.Image)
	if image == "" {
		image = strings.TrimSpace(info.Image)
	}
	return QuiesceContainer{
		RestartPolicy: info.HostConfig.RestartPolicy.Name,
		ID:            info.ID, Name: name, Status: info.State.Status,
		Running: info.State.Running, Paused: info.State.Paused,
		Restarting: info.State.Restarting, ExitCode: info.State.ExitCode,
		OOMKilled: info.State.OOMKilled, Error: info.State.Error,
		StopSignal: info.Config.StopSignal, ComposeProject: labels["com.docker.compose.project"],
		ComposeService: labels["com.docker.compose.service"], Image: image, Mounts: mounts,
		StartedAt: info.State.StartedAt, FinishedAt: info.State.FinishedAt,
	}, nil
}

func composeIdentityLabels(info *docker.ContainerInfo) (map[string]string, error) {
	labels := make(map[string]string, 2)
	for _, key := range []string{"com.docker.compose.project", "com.docker.compose.service"} {
		listed, listedOK := info.Labels[key]
		configured, configuredOK := info.Config.Labels[key]
		if listedOK && configuredOK && listed != configured {
			return nil, fmt.Errorf("Docker container %q has conflicting Compose %s labels", info.ID, key)
		}
		if configuredOK {
			labels[key] = configured
		} else if listedOK {
			labels[key] = listed
		}
	}
	return labels, nil
}

func (q *dockerV2Quiescer) classifyContainer(container QuiesceContainer) (QuiesceContainer, bool, error) {
	for _, selected := range q.storeSelections {
		for _, mount := range container.Mounts {
			if mount.Type != "volume" || mount.Name != selected.VolumeName || !mount.RW {
				continue
			}
			if container.ID != selected.ExpectedGeneration.ContainerID || mount.Source != selected.ExpectedGeneration.VolumeMountpoint || mount.Destination != selected.ContainerTarget {
				return QuiesceContainer{}, false, fmt.Errorf("Store volume has a foreign or changed writer")
			}
			container.MarketplaceService, container.MarketplaceComponent = selected.ServiceUUID, selected.ComponentUUID
			container.ComposeProject, container.ComposeService, container.ComponentRef, container.WorkloadRef = "", "", "", ""
			container.Image, container.Lifecycle = "", ""
			return container, true, nil
		}
	}
	if graph, exists := q.applicationGraphs[container.ComposeProject]; exists {
		if container.ComposeService == "" {
			return QuiesceContainer{}, false, fmt.Errorf("Docker container %q in selected Compose project %q has no service identity", container.ID, container.ComposeProject)
		}
		component, exists := graph.components[container.ComposeService]
		if !exists && graph.unlisted != "" && container.ComposeService == graph.unlisted {
			if q.hasApplicationVolumeMount(container.Mounts) || q.hasWritableManagedMount(container.Mounts) {
				return QuiesceContainer{}, false, fmt.Errorf("Docker service %q in project %q holds a selected volume but is not named by its backup graph", container.ComposeService, container.ComposeProject)
			}
			return unselectedContainer(container), false, nil
		}
		if !exists {
			return QuiesceContainer{}, false, fmt.Errorf("Docker container %q has an unselected service %q in governed Compose project %q", container.ID, container.ComposeService, container.ComposeProject)
		}
		expectedImage := component.ImageRef + "@" + component.ImageDigest
		if component.ImageID != "" {
			expectedImage = component.ImageID
		}
		if container.Image != expectedImage {
			return QuiesceContainer{}, false, fmt.Errorf("Docker service %q in project %q has image %q instead of the selected pinned image", container.ComposeService, container.ComposeProject, container.Image)
		}
		for volumeName, target := range graph.selectedVolume[container.ComposeService] {
			mounted := false
			for _, mount := range container.Mounts {
				if mount.Type == "volume" && mount.Name == volumeName && mount.Destination == target && mount.RW {
					mounted = true
					break
				}
			}
			if !mounted {
				return QuiesceContainer{}, false, fmt.Errorf("Docker service %q in project %q does not hold selected writable volume %q at %q", container.ComposeService, container.ComposeProject, volumeName, target)
			}
		}
		container.WorkloadRef = graph.runtime.WorkloadRef
		container.SiteRef = graph.runtime.SiteRef
		container.NodeRef = graph.runtime.NodeRef
		container.ComponentRef = container.ComposeService
		container.Lifecycle = component.Lifecycle
		container.StopOrder = graph.stopOrder[container.ComponentRef]
		return container, true, nil
	}
	if q.hasApplicationVolumeMount(container.Mounts) {
		return QuiesceContainer{}, false, fmt.Errorf("Docker container %q mounts a selected application volume without exact Compose custody", container.ID)
	}
	return unselectedContainer(container), q.hasWritableManagedMount(container.Mounts), nil
}

// unselectedContainer drops the Compose labels and the image string of a
// container outside every graph. They are observations only and must not be
// mistaken for graph-bound identity in the journal.
func unselectedContainer(container QuiesceContainer) QuiesceContainer {
	container.ComposeProject = ""
	container.ComposeService = ""
	container.ComponentRef = ""
	container.Lifecycle = ""
	container.Image = ""
	return container
}

// SupportedStopSignal reports whether the snapshot owner can stop a container
// with this declared stop signal. Callers check every container before the
// first stop, so an unsupported one never leaves the graph half-stopped.
func SupportedStopSignal(signal string) bool {
	_, ok := dockerStopSignal(signal)
	return ok
}

func dockerStopSignal(signal string) (int, bool) {
	signal = strings.ToUpper(strings.TrimSpace(signal))
	if signal == "" {
		signal = "SIGTERM"
	}
	if strings.HasPrefix(signal, "SIG") {
		signal = strings.TrimPrefix(signal, "SIG")
	}
	// QUIT is nginx's graceful-stop, including the pinned Coolify image.
	// WINCH is Apache httpd's graceful-stop, declared by every php:*-apache
	// image (Nextcloud, Roundcube). Docker still escalates to SIGKILL after
	// the grace period, so the container always reaches a stopped state.
	if number, err := strconv.Atoi(signal); err == nil {
		return number, number == 2 || number == 3 || number == 15 || number == 28
	}
	switch signal {
	case "INT":
		return 2, true
	case "QUIT":
		return 3, true
	case "TERM":
		return 15, true
	case "WINCH":
		return 28, true
	default:
		return 0, false
	}
}

func validateCleanDockerStop(container QuiesceContainer, stopSignal string) error {
	if container.Running || container.Paused || container.Restarting || !strings.EqualFold(strings.TrimSpace(container.Status), "exited") {
		return fmt.Errorf("container did not reach an exited state")
	}
	if container.OOMKilled {
		return fmt.Errorf("container was OOM-killed")
	}
	if strings.TrimSpace(container.Error) != "" {
		return fmt.Errorf("container reported an exit error")
	}
	if _, ok := dockerStopSignal(stopSignal); !ok {
		return fmt.Errorf("container has an unsupported stop signal")
	}
	// docker stop completed: the process may exit 0, SIGTERM, SIGKILL after
	// grace, or an application code. OOM is rejected above. Snapshot
	// consistency is crash-consistent either way.
	return nil
}

// ValidateCleanDockerStop verifies the observed post-stop state before a
// journal retry may treat a previously running writer as crash-consistent.
// It is a Docker-level check and does not prove application or database
// shutdown semantics.
// Containers that were already stopped are excluded from the journal and do
// not need this operation result.
func ValidateCleanDockerStop(container QuiesceContainer) error {
	return validateCleanDockerStop(container, container.StopSignal)
}
