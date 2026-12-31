package backupexec

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/docker"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// QuiesceMount is the immutable Docker mount identity retained in the
// snapshot operation journal before any container is stopped.
type QuiesceMount struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	RW          bool   `json:"rw"`
	Propagation string `json:"propagation"`
}

// QuiesceContainer is the Docker identity needed to stop and restore one
// container without falling back to a mutable name lookup.
type QuiesceContainer struct {
	RestartPolicy        string         `json:"restartPolicy,omitempty"`
	MarketplaceService   string         `json:"marketplaceService,omitempty"`
	MarketplaceComponent string         `json:"marketplaceComponent,omitempty"`
	ID                   string         `json:"id"`
	Name                 string         `json:"name"`
	Status               string         `json:"status"`
	Running              bool           `json:"running"`
	Paused               bool           `json:"paused"`
	Restarting           bool           `json:"restarting"`
	ExitCode             int            `json:"exitCode"`
	OOMKilled            bool           `json:"oomKilled"`
	Error                string         `json:"error,omitempty"`
	StopSignal           string         `json:"stopSignal,omitempty"`
	WorkloadRef          string         `json:"workloadRef,omitempty"`
	SiteRef              string         `json:"siteRef,omitempty"`
	NodeRef              string         `json:"nodeRef,omitempty"`
	ComposeProject       string         `json:"composeProject,omitempty"`
	ComposeService       string         `json:"composeService,omitempty"`
	ComponentRef         string         `json:"componentRef,omitempty"`
	Lifecycle            string         `json:"lifecycle,omitempty"`
	Image                string         `json:"image,omitempty"`
	StopOrder            int            `json:"stopOrder,omitempty"`
	Mounts               []QuiesceMount `json:"mounts"`
	// Docker's record of the last start and the last stop. A start keeps the
	// stop before it.
	StartedAt  time.Time `json:"-"`
	FinishedAt time.Time `json:"-"`
}

// ContainerQuiescer is the narrow Docker control boundary used by the local
// backup lifecycle. Implementations must use the policy's fixed local daemon;
// no caller supplied socket or container command crosses this interface.
type ContainerQuiescer interface {
	ManagedContainers(context.Context) ([]QuiesceContainer, error)
	InspectContainer(context.Context, string) (QuiesceContainer, error)
	StopContainer(context.Context, string) error
	StartContainer(context.Context, string) error
}

type dockerQuiesceClient interface {
	ListContainers(context.Context, bool) ([]docker.ContainerInfo, error)
	InspectContainer(context.Context, string) (*docker.ContainerInfo, error)
	StopContainer(context.Context, string) error
	StopContainerWithTimeout(context.Context, string, time.Duration) error
	StartContainer(context.Context, string) error
}

type dockerQuiesceClientFactory func(time.Duration) dockerQuiesceClient

// ApplicationContainerCustodyVerifier is the adapter-owned identity boundary
// for a selected Standalone-Compose graph. It must return one exact Docker
// daemon identity per policy component after checking the persisted Compose
// artifact. Health/readiness is deliberately outside this callback so stopped
// containers remain addressable during snapshot recovery.
type ApplicationContainerCustodyVerifier func(context.Context, localbackuppolicy.ApplicationRuntime) (map[string]string, error)

// ErrApplicationAbsent is the verifier's answer for an application this server
// runs nothing of: no container of its project exists. Nothing writes to its
// volumes then, so they are read as they are. It never stops the backup of the
// rest of the home.
var ErrApplicationAbsent = errors.New("the application has no container on this server")

type dockerV2Quiescer struct {
	storeSelections        []localbackuppolicy.MarketplaceService
	storeObserve           func(context.Context, localbackuppolicy.MarketplaceService) (QuiesceContainer, error)
	newClient              dockerQuiesceClientFactory
	managed                map[string]struct{}
	applicationVolumes     map[string]struct{}
	applicationVolumePaths []string
	applicationGraphs      map[string]dockerApplicationGraph
	applicationCustody     ApplicationContainerCustodyVerifier
	applicationControl     func(context.Context, localbackuppolicy.ApplicationRuntime, string, string) (bool, error)
	initErr                error
}

type dockerApplicationGraph struct {
	runtime        localbackuppolicy.ApplicationRuntime
	components     map[string]localbackuppolicy.ApplicationRuntimeComponent
	stopOrder      map[string]int
	selectedVolume map[string]map[string]string
	// unlisted is the component without data that the graph may have left out
	// (localbackuppolicy.ApplicationRuntime.UnlistedComponent). It keeps
	// running during a snapshot.
	unlisted string
}

const (
	quiesceStopGrace   = 20 * time.Second
	quiesceStopTimeout = quiesceStopGrace + 60*time.Second
	// quiesceStartTimeout is longer than a quick call: right after a snapshot
	// the disk is busy. A database whose start was ended after 30 seconds
	// stayed stopped on a real server.
	quiesceStartTimeout = 2 * time.Minute
)

// NewDockerV2Quiescer returns the rootful, local Docker controller governed by
// the same source policy as the native Kopia executor.
func NewDockerV2Quiescer(source localbackuppolicy.Source) ContainerQuiescer {
	return dockerV2QuiescerForSource(func(timeout time.Duration) dockerQuiesceClient {
		return docker.NewLocalClient(docker.WithTimeout(timeout))
	}, source)
}

// NewDockerV2QuiescerWithApplicationCustody is the production constructor for
// a source containing Standalone-Compose applications. The caller must pass
// the already admitted adapter authority; a nil verifier deliberately rejects
// application quiescence rather than treating mutable Docker labels as a
// substitute for persisted Compose custody.
func NewDockerV2QuiescerWithApplicationCustody(source localbackuppolicy.Source, verifier ApplicationContainerCustodyVerifier) ContainerQuiescer {
	return dockerV2QuiescerForSourceWithApplicationCustody(func(timeout time.Duration) dockerQuiesceClient {
		return docker.NewLocalClient(docker.WithTimeout(timeout))
	}, source, verifier)
}

func dockerV2QuiescerForSource(newClient dockerQuiesceClientFactory, source localbackuppolicy.Source) ContainerQuiescer {
	return dockerV2QuiescerForSourceWithApplicationCustody(newClient, source, nil)
}

func dockerV2QuiescerForSourceWithApplicationCustody(newClient dockerQuiesceClientFactory, source localbackuppolicy.Source, verifier ApplicationContainerCustodyVerifier) ContainerQuiescer {
	return dockerV2QuiescerForSelectedRuntimeGraphs(newClient, source, verifier, nil)
}

func dockerV2QuiescerForSelectedRuntimeGraphs(newClient dockerQuiesceClientFactory, source localbackuppolicy.Source, verifier ApplicationContainerCustodyVerifier, selected []localbackuppolicy.ApplicationRuntime) ContainerQuiescer {
	managed := make(map[string]struct{}, len(source.ManagedVolumeNames))
	for _, name := range source.ManagedVolumeNames {
		managed[name] = struct{}{}
	}
	applicationVolumes := make(map[string]struct{}, len(source.ApplicationVolumes))
	for _, application := range source.ApplicationVolumes {
		applicationVolumes[application.VolumeName] = struct{}{}
	}
	if err := localbackuppolicy.ValidateSourceProjection(source); err != nil {
		return &dockerV2Quiescer{newClient: newClient, managed: managed, applicationVolumes: applicationVolumes, initErr: err}
	}
	if selected != nil {
		source.ApplicationRuntimes = selected
	}
	if len(source.ApplicationRuntimes) > 0 && verifier == nil {
		return &dockerV2Quiescer{
			newClient: newClient, managed: managed, applicationVolumes: applicationVolumes,
			initErr: fmt.Errorf("selected Standalone-Compose application graph has no adapter-owned container custody verifier"),
		}
	}
	graphs := make(map[string]dockerApplicationGraph, len(source.ApplicationRuntimes))
	for _, runtime := range source.ApplicationRuntimes {
		if runtime.Retained {
			continue
		}
		order, err := localbackuppolicy.ApplicationRuntimeStopOrder(runtime)
		if err != nil {
			return &dockerV2Quiescer{newClient: newClient, managed: managed, applicationVolumes: applicationVolumes, initErr: err}
		}
		components := make(map[string]localbackuppolicy.ApplicationRuntimeComponent, len(runtime.Components))
		stopOrder := make(map[string]int, len(order))
		for _, component := range runtime.Components {
			components[component.ComponentRef] = component
		}
		for index, componentRef := range order {
			stopOrder[componentRef] = index
		}
		selectedVolume := make(map[string]map[string]string)
		for _, application := range source.ApplicationVolumes {
			if application.ComposeProject != runtime.ComposeProject {
				continue
			}
			volumes := selectedVolume[application.ComponentRef]
			if volumes == nil {
				volumes = make(map[string]string)
				selectedVolume[application.ComponentRef] = volumes
			}
			volumes[application.VolumeName] = application.Target
		}
		unlisted, _ := runtime.UnlistedComponent()
		graphs[runtime.ComposeProject] = dockerApplicationGraph{
			runtime: runtime, components: components, stopOrder: stopOrder,
			selectedVolume: selectedVolume, unlisted: unlisted,
		}
	}
	return &dockerV2Quiescer{
		newClient: newClient, managed: managed, applicationVolumes: applicationVolumes,
		applicationGraphs: graphs, applicationCustody: verifier,
		storeSelections: append([]localbackuppolicy.MarketplaceService(nil), source.MarketplaceServices...),
	}
}

func (q *dockerV2Quiescer) applicationContainerIDs(ctx context.Context) (map[string]map[string]string, error) {
	if len(q.applicationGraphs) == 0 {
		return nil, nil
	}
	if q.applicationCustody == nil {
		return nil, fmt.Errorf("selected Standalone-Compose application graph has no adapter-owned container custody verifier")
	}
	admitted := make(map[string]map[string]string, len(q.applicationGraphs))
	for project, graph := range q.applicationGraphs {
		ids, err := q.applicationCustody(ctx, graph.runtime)
		if errors.Is(err, ErrApplicationAbsent) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("verify adapter-owned Docker custody for Compose project %q: %w", project, err)
		}
		expected := len(graph.components)
		if _, present := ids[graph.unlisted]; present && graph.unlisted != "" {
			expected++
		}
		if len(ids) != expected {
			return nil, fmt.Errorf("adapter-owned Docker custody for Compose project %q does not contain exactly one identity per selected component", project)
		}
		seenIDs := make(map[string]string, len(ids))
		for componentRef := range graph.components {
			id := strings.TrimSpace(ids[componentRef])
			if id == "" {
				return nil, fmt.Errorf("adapter-owned Docker custody for Compose component %q in project %q has no exact container identity", componentRef, project)
			}
			if previous, duplicate := seenIDs[id]; duplicate {
				return nil, fmt.Errorf("adapter-owned Docker custody maps Compose components %q and %q in project %q to the same container", previous, componentRef, project)
			}
			seenIDs[id] = componentRef
		}
		for componentRef := range ids {
			if _, exists := graph.components[componentRef]; !exists && (graph.unlisted == "" || componentRef != graph.unlisted) {
				return nil, fmt.Errorf("adapter-owned Docker custody contains unselected Compose component %q in project %q", componentRef, project)
			}
		}
		admitted[project] = ids
	}
	return admitted, nil
}

func (q *dockerV2Quiescer) hasWritableManagedMount(mounts []QuiesceMount) bool {
	for _, mount := range mounts {
		if mount.Type == "volume" && mount.RW {
			if _, ok := q.managed[mount.Name]; ok {
				return true
			}
		}
	}
	return false
}

func (q *dockerV2Quiescer) hasApplicationVolumeMount(mounts []QuiesceMount) bool {
	for _, mount := range mounts {
		if mount.Type == "bind" && mount.RW && len(q.applicationVolumePaths) > 0 {
			bind, err := filepath.EvalSymlinks(mount.Source)
			if err != nil || !filepath.IsAbs(bind) {
				return true
			}
			bind = path.Clean(filepath.ToSlash(bind))
			for _, selected := range q.applicationVolumePaths {
				within := func(child, parent string) bool {
					return child == parent || strings.HasPrefix(child, strings.TrimSuffix(parent, "/")+"/")
				}
				if within(bind, selected) || within(selected, bind) {
					return true
				}
			}
		}
		if mount.Type == "volume" {
			if _, ok := q.applicationVolumes[mount.Name]; ok {
				return true
			}
		}
	}
	return false
}

// NewDockerV2TransferQuiescer retains the valid persistent source projection
// while quiescing the separately verified complete selected native graph.
func NewDockerV2TransferQuiescer(source localbackuppolicy.Source, selected []localbackuppolicy.ApplicationRuntime, verifier ApplicationContainerCustodyVerifier) (ContainerQuiescer, error) {
	canonical, err := localbackuppolicy.CanonicalApplicationTransferRuntimes(selected)
	if err != nil || len(canonical) == 0 || verifier == nil {
		return nil, fmt.Errorf("transfer quiescence requires validated selected runtime custody: %w", err)
	}
	for _, runtime := range canonical {
		if runtime.RuntimeAdapterRef != "" && runtime.RuntimeAdapterRef != "standalone-compose" {
			return nil, fmt.Errorf("transfer quiescence requires native runtime")
		}
	}
	q := dockerV2QuiescerForSelectedRuntimeGraphs(func(timeout time.Duration) dockerQuiesceClient {
		return docker.NewLocalClient(docker.WithTimeout(timeout))
	}, source, verifier, canonical)
	concrete := q.(*dockerV2Quiescer)
	if concrete.initErr != nil {
		return nil, concrete.initErr
	}
	concrete.managed = map[string]struct{}{}
	concrete.applicationVolumes = map[string]struct{}{}
	concrete.applicationVolumePaths = nil
	concrete.storeSelections = nil
	for _, v := range source.ApplicationVolumes {
		if slices.ContainsFunc(canonical, func(g localbackuppolicy.ApplicationRuntime) bool {
			return g.WorkloadRef == v.WorkloadRef && g.ComposeProject == v.ComposeProject
		}) {
			concrete.managed[v.VolumeName] = struct{}{}
			concrete.applicationVolumes[v.VolumeName] = struct{}{}
			hostPath, err := filepath.EvalSymlinks(filepath.FromSlash(path.Join(source.HostPath, v.VolumeName, "_data")))
			if err != nil {
				return nil, fmt.Errorf("selected application volume host path cannot be authenticated: %w", err)
			}
			concrete.applicationVolumePaths = append(concrete.applicationVolumePaths, path.Clean(filepath.ToSlash(hostPath)))
		}
	}
	return q, nil
}
