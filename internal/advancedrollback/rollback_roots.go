package advancedrollback

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/terramatehost"
	"github.com/kombifyio/stackkits/internal/tofu"
)

// forceUnchanged turns every applied stack whose files already equal the
// checkpoint into a restored one that keeps its files.
func forceUnchanged(request Request, steps []Step, results map[string]StepResult) bool {
	captured := make(map[string]bool, len(request.TargetRoots))
	for _, root := range request.TargetRoots {
		captured[root.RuntimeRoot] = true
	}
	inTarget := make(map[string]bool, len(request.Target))
	for _, stack := range request.Target {
		inTarget[stack.RuntimeRoot] = true
	}
	changed := false
	for index, step := range steps {
		if step.Action != ActionUnchanged || step.Role == hostRole || !captured[step.RuntimeRoot] || (len(inTarget) > 0 && !inTarget[step.RuntimeRoot]) {
			continue
		}
		if applied, err := hasAppliedRoot(request.WorkspaceRoot, step.RuntimeRoot); err != nil || !applied {
			continue
		}
		steps[index].Action = ActionRestored
		results[step.RuntimeRoot] = StepResult{FilesRestored: true}
		changed = true
	}
	return changed
}

// RootsUnchanged reports whether every captured root of a checkpoint still
// holds exactly the files the checkpoint captured. It only reads.
func RootsUnchanged(workspaceRoot string, roots []TargetRoot) (bool, error) {
	for _, root := range roots {
		equal, err := rootEquals(workspaceRoot, root.RuntimeRoot, root.Files)
		if err != nil || !equal {
			return false, err
		}
	}
	return true, nil
}

// Materialize places scaffolding only for steps that will still execute.
// Admission is reacquired after Prepare and held through these writes. It is
// released before executor-state recovery and its governed child handoff.
func Materialize(request Request, journal Journal, current *terramatehost.Layout, target terramatehost.Layout) (returnErr error) {
	admission, err := acquireGenericRollbackAdmission(request, journal.Steps)
	if err != nil {
		return err
	}
	defer func() {
		if request.Admission == nil {
			returnErr = errors.Join(returnErr, admission.Close())
		}
	}()
	roots := make([]string, 0, len(journal.Steps))
	for _, step := range journal.Steps {
		previous := journal.Results[step.RuntimeRoot]
		if step.Action == ActionUnchanged || previous.Status == StackConverged || previous.Status == StackSkipped {
			continue
		}
		if step.Role != hostRole {
			exists, err := directoryExists(request.WorkspaceRoot, step.RuntimeRoot)
			if err != nil {
				return err
			}
			// Only the executor creates an identified root. Scaffolding must
			// not turn an absent root into an existing, unmarked one before
			// checkpoint recovery rechecks destination custody.
			if !exists {
				continue
			}
		}
		roots = append(roots, step.RuntimeRoot)
	}
	if current != nil {
		if _, err := terramatehost.MaterializeRoots(request.WorkspaceRoot, *current, roots, admission); err != nil {
			return err
		}
	}
	_, err = terramatehost.MaterializeRoots(request.WorkspaceRoot, target, roots, admission)
	return err
}

// currentExecutionNative reports whether the workload root's executor marker
// records a native Docker-provider execution.
func currentExecutionNative(workspaceRoot, runtimeRoot string) bool {
	absolute, err := confinedFile(workspaceRoot, runtimeRoot, false)
	if err != nil {
		return false
	}
	marker, err := opentofu.ReadRootMarker(absolute)
	return err == nil && marker.Execution == opentofu.RootExecutionNativeDocker
}

func rootFilePaths(runtimeRoot string) (state, config, lock, compose, environment string) {
	parent := path.Dir(runtimeRoot)
	return path.Join(runtimeRoot, opentofu.StateFile),
		path.Join(runtimeRoot, opentofu.ConfigFile),
		path.Join(runtimeRoot, opentofu.LockFile),
		path.Join(parent, opentofu.ComposeFile),
		path.Join(parent, opentofu.EnvFile)
}

func hasAppliedRoot(workspaceRoot, runtimeRoot string) (bool, error) {
	state, config, _, _, _ := rootFilePaths(runtimeRoot)
	for _, relative := range []string{config, state} {
		absolute, err := confinedFile(workspaceRoot, relative, false)
		if err != nil {
			return false, err
		}
		info, err := os.Lstat(absolute)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil || !info.Mode().IsRegular() {
			return false, fmt.Errorf("%s must be a regular file", relative)
		}
	}
	return true, nil
}

func directoryExists(workspaceRoot, runtimeRoot string) (bool, error) {
	absolute, err := confinedFile(workspaceRoot, runtimeRoot, false)
	if err != nil {
		return false, err
	}
	info, err := os.Lstat(absolute)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("%s must be a plain directory", runtimeRoot)
	}
	return true, nil
}

// restoreRoot writes the checkpoint payload first and the state last, the
// order executor-state recovery uses. When targetMirror is set, stackkit.tofurc
// is bound to that verified offline provider mirror so the following readonly
// init resolves the checkpoint's pinned providers offline. A recreated root
// must still hold the executor's root marker: the runtime executor, not the
// rollback, creates roots.
func restoreRoot(workspaceRoot, runtimeRoot string, files RootFiles, targetMirror string) error {
	if err := opentofu.RequireGenericRestoreAdmission(workspaceRoot, []string{runtimeRoot}); err != nil {
		return err
	}
	marker, err := confinedFile(workspaceRoot, path.Join(runtimeRoot, opentofu.MarkerFile), false)
	if err != nil {
		return err
	}
	if info, statErr := os.Lstat(marker); statErr != nil || !info.Mode().IsRegular() {
		return errors.New("the runtime root has no executor root marker; the runtime executor must materialize the root before it can be restored")
	}
	state, config, lock, compose, environment := rootFilePaths(runtimeRoot)
	type rootWrite struct {
		path string
		data []byte
		mode os.FileMode
	}
	writes := make([]rootWrite, 0, 6)
	if files.HasEnvironment {
		writes = append(writes, rootWrite{environment, files.Environment, 0o600})
	}
	if files.HasCompose {
		writes = append(writes, rootWrite{compose, files.Compose, 0o600})
	}
	if files.HasLock {
		writes = append(writes, rootWrite{lock, files.Lock, 0o640})
	}
	if targetMirror != "" {
		writes = append(writes, rootWrite{path.Join(runtimeRoot, opentofu.CLIConfigFile), tofu.OfflineCLIConfig(targetMirror), 0o600})
	}
	writes = append(writes, rootWrite{config, files.Config, 0o640}, rootWrite{state, files.State, 0o600})
	for _, write := range writes {
		absolute, err := confinedFile(workspaceRoot, write.path, false)
		if err != nil {
			return err
		}
		if err := writeAtomic(absolute, write.data, write.mode); err != nil {
			return err
		}
	}
	return nil
}

// bindRootProviderMirror rewrites stackkit.tofurc in runtimeRoot to mirror so
// an offline OpenTofu command (init/destroy/apply) resolves providers from the
// verified mirror that matches that root's pinned lock.
func bindRootProviderMirror(workspaceRoot, runtimeRoot, mirror string) error {
	if err := opentofu.RequireGenericRestoreAdmission(workspaceRoot, []string{runtimeRoot}); err != nil {
		return err
	}
	absolute, err := confinedFile(workspaceRoot, path.Join(runtimeRoot, opentofu.CLIConfigFile), false)
	if err != nil {
		return err
	}
	return writeAtomic(absolute, tofu.OfflineCLIConfig(mirror), 0o600)
}

// keptComposeFile holds a workload's Compose file while its root is destroyed.
const keptComposeFile = opentofu.ComposeFile + ".kept"

// workloadProject is the project directory of a workload root, or "".
func workloadProject(runtimeRoot string) string {
	project := path.Dir(runtimeRoot)
	if path.Dir(project) != path.Join(".stackkit", "runtime", opentofu.ApplicationsDir) {
		return ""
	}
	return project
}

// keepComposeFile copies a workload's Compose file before `tofu destroy`,
// because the wrapper root owns the file and deletes it. The file says which
// release wrote the data volumes, which stay; without it a later installation
// refuses them. A repeat after the file is gone keeps the first copy.
func keepComposeFile(workspaceRoot, runtimeRoot string) error {
	project := workloadProject(runtimeRoot)
	if project == "" {
		return nil
	}
	source, err := confinedFile(workspaceRoot, path.Join(project, opentofu.ComposeFile), false)
	if err != nil {
		return err
	}
	info, err := os.Lstat(source)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%s must be a regular file", path.Join(project, opentofu.ComposeFile))
	}
	compose, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("read the Compose file of %s: %w", project, err)
	}
	return writeAtomic(filepath.Join(filepath.Dir(source), keptComposeFile), compose, 0o600)
}

// removeRoot deletes a destroyed stack's runtime root and, for a workload or
// module stack, its project directory with the .env too. Data volumes are
// Docker objects and stay, and with them a workload's Compose file, as after a
// removal that keeps the data.
func removeRoot(workspaceRoot, runtimeRoot string) error {
	if project := workloadProject(runtimeRoot); project != "" {
		return removeWorkloadProject(workspaceRoot, project)
	}
	if parent := path.Dir(runtimeRoot); path.Dir(parent) == path.Join(".stackkit", "runtime", opentofu.ModulesDir) {
		return removeDirectory(workspaceRoot, parent)
	}
	return removeDirectory(workspaceRoot, runtimeRoot)
}

// removeWorkloadProject empties a workload's project directory except for its
// Compose file. The root goes last: until then a repeated rollback destroys it
// again. A root without a state may stand beside the Compose file of an earlier
// installation, so that file stays then too.
func removeWorkloadProject(workspaceRoot, project string) error {
	exists, err := directoryExists(workspaceRoot, project)
	if err != nil || !exists {
		return err
	}
	absolute, err := confinedFile(workspaceRoot, project, false)
	if err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(absolute, keptComposeFile), filepath.Join(absolute, opentofu.ComposeFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("put back the Compose file of %s: %w", project, err)
	}
	entries, err := os.ReadDir(absolute)
	if err != nil {
		return fmt.Errorf("list %s: %w", project, err)
	}
	kept := false
	for _, entry := range entries {
		switch entry.Name() {
		case opentofu.ComposeFile:
			kept = true
		case opentofu.RootDirName:
		default:
			if err := os.RemoveAll(filepath.Join(absolute, entry.Name())); err != nil {
				return fmt.Errorf("remove %s: %w", path.Join(project, entry.Name()), err)
			}
		}
	}
	if err := removeDirectory(workspaceRoot, path.Join(project, opentofu.RootDirName)); err != nil || kept {
		return err
	}
	return removeDirectory(workspaceRoot, project)
}

func removeDirectory(workspaceRoot, target string) error {
	exists, err := directoryExists(workspaceRoot, target)
	if err != nil || !exists {
		return err
	}
	absolute, err := confinedFile(workspaceRoot, target, false)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(absolute); err != nil {
		return fmt.Errorf("remove %s: %w", filepath.ToSlash(target), err)
	}
	return nil
}
