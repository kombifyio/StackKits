package nativehost

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"os"
	"path/filepath"
	"slices"
	"strconv"
)

func (o *osStandaloneComposeWorkloadOperations) persist(project standaloneComposeProject) error {
	return o.persistFiles(project, standaloneComposeProjectFiles(project))
}

// standaloneComposeProjectFiles are the governed Compose project files of one
// prepared project by project-relative name: compose.yaml, the private .env
// and every configuration file.
func standaloneComposeProjectFiles(project standaloneComposeProject) map[string][]byte {
	files := map[string][]byte{"compose.yaml": project.compose, standaloneComposeEnvFile: project.environment}
	for name, content := range project.configFiles {
		files[name] = content
	}
	return files
}

// persistFiles installs the given project files atomically and owner-only;
// only the public CA bundle is readable by a container user.
func (o *osStandaloneComposeWorkloadOperations) persistFiles(project standaloneComposeProject, files map[string][]byte) error {
	if err := os.MkdirAll(project.directory, 0o700); err != nil {
		return fmt.Errorf("create standalone Compose runtime directory: %w", err)
	}
	if err := os.Chmod(project.directory, 0o700); err != nil {
		return fmt.Errorf("restrict standalone Compose runtime directory: %w", err)
	}
	root, err := confinedfs.Open(project.directory)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	if len(project.configFiles) > 0 {
		if err := os.MkdirAll(filepath.Join(project.directory, "files"), 0o700); err != nil {
			return fmt.Errorf("create standalone Compose config directory: %w", err)
		}
	}
	readable := standaloneComposeReadableConfigFiles(project.bundle)
	for name, content := range files {
		write := view.WriteAtomic0600
		if readable[name] {
			write = view.WriteAtomic0644
		}
		result, err := write(name, content)
		if err != nil {
			return fmt.Errorf("persist private standalone Compose %s: %w", name, err)
		}
		if !result.Installed || !result.FileSynced {
			return errors.New("standalone Compose persistence did not prove an installed private artifact")
		}
		if _, bundle := homeCABundle(content); bundle {
			if _, err := view.WriteAtomic0600(installedRootsRecord(name), installedRootsDigest(content)); err != nil {
				return fmt.Errorf("record the installed CA bundle %s: %w", name, err)
			}
		}
	}
	return nil
}

// standaloneComposeReadableConfigFiles are the project files a container user
// other than root must read: the CA bundle holds public certificates only,
// and an image that drops to an unprivileged user (Paperless runs its web
// server as uid 1000) cannot open an owner-only bind mount. The 0700 project
// directory still keeps host users out.
func standaloneComposeReadableConfigFiles(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) map[string]bool {
	readable := map[string]bool{}
	for _, component := range bundle.Components {
		// The image of an own application chooses the user that reads them.
		for _, file := range component.OwnConfigFiles {
			readable[ownConfigFileName(component.ID, file.Path)] = true
		}
	}
	if gameNode, ok := architecturev2renderer.GameNodeModuleFor(bundle.ModuleRef); ok && gameNode.ReadableConfigFiles {
		for _, file := range bundle.ConfigFiles {
			readable[architecturev2renderer.StandaloneComposeConfigRelPath(file.Path)] = true
		}
	}
	for _, component := range bundle.Components {
		for target := range component.SettingFiles {
			readable[architecturev2renderer.StandaloneComposeConfigRelPath(target)] = true
		}
		if access := component.HomeIdentityAccess; access != nil {
			readable[architecturev2renderer.StandaloneComposeConfigRelPath(access.CABundleTarget)] = true
		}
	}
	if standaloneComposeHomeCore(bundle.Route.CoreModuleRef) &&
		(bundle.ModuleRef == "stackkits-woodpecker-runtime" || bundle.ModuleRef == "stackkits-gitea-runtime" || bundle.ModuleRef == "stackkits-forgejo-runtime") {
		readable[architecturev2renderer.StandaloneComposeConfigRelPath(devCIFabricTrustCABundleTarget)] = true
	}
	return readable
}

// StandaloneComposeDriftError reports an observed difference between the
// running workload and the authorized rendering: a persisted project file, or
// a complete Compose status readback that proves a changed service set, image
// pin, container health or route. It is drift, not a failed observation: the
// caller reports it as a typed difference, and a reconcile restores the
// authorized workload by re-applying it. An unreadable status is never drift.
type StandaloneComposeDriftError struct {
	projectRef string
	// code is empty for a changed project file.
	code string
	// detail names only authorized component IDs and is already bounded.
	detail string
}

func (err *StandaloneComposeDriftError) Error() string {
	if err.detail != "" {
		return "standalone Compose runtime differs from the authorized workload: " + err.detail
	}
	return "standalone Compose runtime differs from the authorized workload"
}

func (err *StandaloneComposeDriftError) DriftSubject() string { return "runtime-configuration" }

func (err *StandaloneComposeDriftError) DriftCode() string {
	if err.code != "" {
		return err.code
	}
	return "standalone-compose-runtime-changed"
}

func (err *StandaloneComposeDriftError) DriftProjectRef() string { return err.projectRef }

// DriftDetail names what differs, for a report that lists the workload itself.
func (err *StandaloneComposeDriftError) DriftDetail() string {
	if err.detail != "" {
		return err.detail
	}
	return "its project files were changed"
}

// verifyPersisted requires the installed project files to be exactly the
// authorized ones. The exact file an earlier release wrote for an own
// application is replaced: it states the same workload, and the current file is
// what makes it run.
func (o *osStandaloneComposeWorkloadOperations) verifyPersisted(project standaloneComposeProject) error {
	earlier, err := matchPersistedFiles(project)
	if err != nil || !earlier {
		return err
	}
	return o.persistFiles(project, map[string][]byte{"compose.yaml": project.compose})
}

// matchPersistedFiles compares the installed project files with the authorized
// ones and changes nothing. earlier reports the file of an earlier release.
func matchPersistedFiles(project standaloneComposeProject) (earlier bool, _ error) {
	files := standaloneComposeProjectFiles(project)
	err := verifyPersistedFiles(project, files)
	var drift *StandaloneComposeDriftError
	if project.earlierCompose == nil || !errors.As(err, &drift) {
		return false, err
	}
	for _, compose := range project.earlierCompose {
		files["compose.yaml"] = compose
		if verifyPersistedFiles(project, files) == nil {
			return true, nil
		}
	}
	return false, err
}

func verifyPersistedFiles(project standaloneComposeProject, files map[string][]byte) error {
	root, err := confinedfs.Open(project.directory)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { _ = transaction.Close() }()
	for name, expected := range files {
		actual, info, err := transaction.ReadStable(name)
		if err != nil || info == nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("standalone Compose runtime custody is unavailable")
		}
		if !bytes.Equal(actual, expected) {
			if recorded, _, err := transaction.ReadStable(installedRootsRecord(name)); err == nil && olderPublicRoots(actual, recorded, expected) {
				continue
			}
			return &StandaloneComposeDriftError{projectRef: project.name}
		}
	}
	return nil
}

// standaloneComposeRecreateArgs recreates one service without its
// dependencies, so a game node's Wings reads its converged configuration.
func standaloneComposeRecreateArgs(project standaloneComposeProject, service string) []string {
	return []string{
		"compose", "--project-name", project.name, "--env-file", filepath.Join(project.directory, ".env"),
		"-f", filepath.Join(project.directory, "compose.yaml"), "up", "-d", "--no-deps", "--force-recreate", service,
	}
}

func standaloneComposeProjectName(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) string {
	return "stackkit-" + bundle.WorkloadRef + "-" + bundle.NodeRef
}

func standaloneComposeProjectDirectory(workspaceRoot, name string) string {
	return filepath.Join(workspaceRoot, ".stackkit", "runtime", "applications", name)
}

func standaloneComposeArgs(project standaloneComposeProject, operation string) []string {
	physicalProject := project.name
	if project.runtimeProject != "" {
		physicalProject = project.runtimeProject
	}
	prefix := []string{
		"compose", "--project-name", physicalProject, "--env-file", filepath.Join(project.directory, ".env"),
		"-f", filepath.Join(project.directory, "compose.yaml"),
	}
	switch operation {
	case "create":
		return append(append(prefix, "create", "--no-build", "--pull", "never"), ownApplicationServiceNames(project.bundle)...)
	case "up":
		// The adapter owns the project: a component the bundle no longer
		// declares (an optional component the owner turned off, such as the
		// kombify AI connector) is removed, never left running.
		args := append(prefix, "up", "-d", "--remove-orphans")
		for _, component := range project.bundle.Components {
			if component.HealthFailure == "degraded" {
				return args
			}
		}
		return append(args, "--wait", "--wait-timeout", "600")
	case "ps":
		return append(prefix, "ps", "--all", "--no-trunc", "--format", "json")
	case "port":
		port := project.entry.HealthPort
		if port == 0 {
			port = project.bundle.ServicePort
		}
		return append(prefix, "port", project.bundle.EntryComponent, strconv.Itoa(port))
	default:
		return nil
	}
}

// standaloneComposeDockerRootArgs is a read-only non-Compose query the
// runner admits: the daemon's data root for the game node's self-path volume.
var standaloneComposeDockerRootArgs = []string{"info", "--format", "{{.DockerRootDir}}"}

// fullLocalComposeUpArgs adds the fixed offline policy after the native runner
// has admitted its process contract. It covers initial starts and individual
// service recreations without widening either runner's accepted commands.
func fullLocalComposeUpArgs(args []string, operationIndex int) []string {
	if !runtimeprofile.FullLocal() || len(args) <= operationIndex || args[0] != "compose" || args[operationIndex] != "up" {
		return args
	}
	return slices.Insert(slices.Clone(args), operationIndex+1, "--pull", "never")
}
