package nativehost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/docker"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"gopkg.in/yaml.v3"
)

// The core Compose definition is rendered from the plan, and an own application
// is not in the plan. Its volumes reach the backup component through this
// second Compose file, which adds read-only mounts and nothing else. The core
// definition keeps its rendered bytes: an Apply starts the backup component
// from it alone, and the backup baseline that ends every Apply adds the mounts
// again.
const ownApplicationBackupOverlay = "own-application-backup.yaml"

// ownApplicationBackupUpArgs recreates the backup component and no other
// service, from the image the core already runs.
var ownApplicationBackupUpArgs = []string{"up", "-d", "--no-deps", "--wait", "--wait-timeout", "120", "--no-build", "--pull", "never", localbackuppolicy.ServiceRef}

var ownApplicationBackupVolume = regexp.MustCompile(`^stackkit-own-[a-z][a-z0-9-]*_[a-z0-9][a-z0-9_.-]*$`)

type ownApplicationBackupDocker interface {
	ResolveComposeServiceContainer(context.Context, string, string) (*docker.ContainerInfo, error)
	InspectVolume(context.Context, string) (docker.VolumeInfo, error)
}

type ownApplicationBackupRuntime struct {
	workspaceRoot string
	core          ownApplicationCore
	docker        ownApplicationBackupDocker
	runner        basementCoreProcessRunner
	environment   func(string) ([]string, error)
}

// ReconcileOwnApplicationBackupMounts gives the backup component of the
// installed core read-only access to exactly these volumes of own applications, beside
// the sources of the core itself. It leaves a component that already has them
// alone. No volume at all returns the component to its rendered definition.
func ReconcileOwnApplicationBackupMounts(ctx context.Context, workspaceRoot string, volumes []string) error {
	core, err := installedOwnApplicationCore(workspaceRoot)
	if err != nil {
		return err
	}
	runtime := ownApplicationBackupRuntime{
		workspaceRoot: workspaceRoot, core: core, docker: docker.NewLocalClient(), runner: osBasementCoreProcessRunner{},
		environment: localevidence.ComposeInterpolationEnvironment,
	}
	if core.project == ownApplicationCloudCore.project {
		runtime.runner = osCloudCoreProcessRunner{}
	}
	return runtime.reconcile(ctx, volumes)
}

func (r ownApplicationBackupRuntime) reconcile(ctx context.Context, volumes []string) error {
	want := slices.Clone(volumes)
	slices.Sort(want)
	if len(slices.Compact(slices.Clone(want))) != len(want) {
		return errors.New("an own application volume is listed twice for the backup")
	}
	for _, name := range want {
		if !ownApplicationBackupVolume.MatchString(name) {
			return fmt.Errorf("%q is no volume of an own application", name)
		}
	}
	relative := ".stackkit/runtime/" + r.core.runtime
	directory := filepath.Join(r.workspaceRoot, filepath.FromSlash(relative))
	overlay := filepath.Join(directory, ownApplicationBackupOverlay)
	_, err := os.Lstat(overlay)
	if errors.Is(err, os.ErrNotExist) && len(want) == 0 {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("the backup sources of own applications are unavailable")
	}
	container, err := r.docker.ResolveComposeServiceContainer(ctx, r.core.project, localbackuppolicy.ServiceRef)
	if err != nil {
		return fmt.Errorf("observe the backup component: %w", err)
	}
	mounted := slices.Equal(ownApplicationBackupMounts(container), want)
	if mounted && len(want) != 0 {
		return nil
	}
	compose := filepath.Join(directory, "compose.yaml")
	args := []string{"compose", "--project-name", r.core.project, "-f", compose}
	if len(want) != 0 {
		// Docker creates the missing source of a bind mount as an empty
		// directory, and the backup would then hold nothing without a word.
		for _, name := range want {
			volume, err := r.docker.InspectVolume(ctx, name)
			if err != nil || volume.Driver != "local" || volume.Mountpoint != "/var/lib/docker/volumes/"+name+"/_data" {
				return fmt.Errorf("the data volume %s of an own application is missing or stored elsewhere; the backup cannot read it", name)
			}
		}
		if err := r.write(relative, want); err != nil {
			return err
		}
		args = append(args, "-f", overlay)
	}
	if !mounted {
		environment, err := r.environment(r.workspaceRoot)
		if err != nil {
			return err
		}
		if _, err := r.runner.Run(ctx, append(args, ownApplicationBackupUpArgs...), directory, environment); err != nil {
			return fmt.Errorf("recreate the backup component with the volumes of own applications: %w", err)
		}
		container, err = r.docker.ResolveComposeServiceContainer(ctx, r.core.project, localbackuppolicy.ServiceRef)
		if err != nil {
			return fmt.Errorf("observe the backup component: %w", err)
		}
		if !slices.Equal(ownApplicationBackupMounts(container), want) {
			return errors.New("the backup component did not get exactly the volumes of own applications")
		}
	}
	if len(want) == 0 {
		if err := os.Remove(overlay); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.New("the backup sources of own applications could not be cleared")
		}
	}
	return nil
}

func (r ownApplicationBackupRuntime) write(relative string, volumes []string) error {
	mounts := make([]string, 0, len(volumes))
	for _, name := range volumes {
		mounts = append(mounts, ownApplicationBackupBind(name))
	}
	raw, err := yaml.Marshal(map[string]any{"services": map[string]any{localbackuppolicy.ServiceRef: map[string]any{"volumes": mounts}}})
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(r.workspaceRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	view, err := root.View(relative)
	if err != nil {
		return err
	}
	_, err = view.WriteAtomic0600(ownApplicationBackupOverlay, raw)
	return err
}

// OwnApplicationBackupBinds are the read-only mounts this second Compose file
// adds to the backup component. A home whose own applications keep no data has
// none.
func OwnApplicationBackupBinds(workspaceRoot string) ([]string, error) {
	core, err := installedOwnApplicationCore(workspaceRoot)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(workspaceRoot, ".stackkit", "runtime", core.runtime, ownApplicationBackupOverlay)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("the backup sources of own applications are unavailable")
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- The fixed Compose file StackKits writes below the local workspace.
	if err != nil {
		return nil, errors.New("the backup sources of own applications are unavailable")
	}
	var overlay struct {
		Services map[string]struct {
			Volumes []string `yaml:"volumes"`
		} `yaml:"services"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	err = decoder.Decode(&overlay)
	component, exists := overlay.Services[localbackuppolicy.ServiceRef]
	if err != nil || !exists || len(overlay.Services) != 1 {
		return nil, errors.New("the backup sources of own applications are not in the form StackKits writes them")
	}
	for _, bind := range component.Volumes {
		name, _, _ := strings.Cut(strings.TrimPrefix(bind, "/var/lib/docker/volumes/"), "/")
		if !ownApplicationBackupVolume.MatchString(name) || bind != ownApplicationBackupBind(name) {
			return nil, errors.New("the backup sources of own applications are not in the form StackKits writes them")
		}
	}
	return component.Volumes, nil
}

func ownApplicationBackupBind(volume string) string {
	return "/var/lib/docker/volumes/" + volume + "/_data:" + localbackuppolicy.SourcePath + "/" + volume + "/_data:ro"
}

// ownApplicationBackupMounts are the volumes of own applications the component
// reads, sorted. The backup itself compares every attachment of the component
// with the governed policy before it uses it.
func ownApplicationBackupMounts(container *docker.ContainerInfo) []string {
	var names []string
	for _, bind := range container.HostConfig.Binds {
		name, _, _ := strings.Cut(strings.TrimPrefix(bind, "/var/lib/docker/volumes/"), "/")
		if ownApplicationBackupVolume.MatchString(name) && bind == ownApplicationBackupBind(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// validOwnApplicationBackupArgs admits the recreation of the backup component
// from the core definition and this file.
func validOwnApplicationBackupArgs(core ownApplicationCore, args []string, directory string) bool {
	return len(args) > 7 && slices.Equal(args[:4], []string{"compose", "--project-name", core.project, "-f"}) &&
		args[4] == filepath.Join(directory, "compose.yaml") && args[5] == "-f" && args[6] == filepath.Join(directory, ownApplicationBackupOverlay) &&
		slices.Equal(args[7:], ownApplicationBackupUpArgs)
}

// ownApplicationBackupConfigFilesExact admits the backup component that was
// started with the volumes of own applications.
func ownApplicationBackupConfigFilesExact(project, service, raw, composePath string) bool {
	return slices.ContainsFunc(ownApplicationCores, func(core ownApplicationCore) bool { return core.project == project }) &&
		service == localbackuppolicy.ServiceRef &&
		raw == composePath+","+filepath.Join(filepath.Dir(composePath), ownApplicationBackupOverlay)
}
