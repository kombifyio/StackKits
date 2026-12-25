package advancedrollback

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/terramatehost"
	"github.com/kombifyio/stackkits/internal/terramatestackgraph"
)

// Request is one coordinated rollback of the local host to one verified
// checkpoint.
type Request struct {
	// Admission is borrowed through pre-child lifecycle preparation. Execute
	// reacquires after the governed child has performed its normal admission.
	Admission            *opentofu.GenericRestoreAdmission
	WorkspaceRoot        string
	RollbackID           string
	TargetSnapshotID     string
	ChangeSetID          string
	LifecycleOperationID string
	// Current are the local stacks of the current generation, Target those
	// of the checkpoint, each in host run order.
	Current []Stack
	Target  []Stack
	// TargetRoots are the verified OpenTofu roots of the checkpoint.
	TargetRoots []TargetRoot
	// RecreateRoots re-verifies checkpoint custody and establishes ordinary
	// executor ownership and runnable stacks for the exact pending roots. It
	// runs under the complete batch lease, after regeneration and before engines.
	RecreateRoots func(context.Context, *opentofu.GenericRestoreAdmission, []string) error
	Tools         terramatehost.Tools
	// Environment adds process environment for one stack's OpenTofu run,
	// such as the Compose interpolation environment of a Core payload.
	Environment func(Stack) ([]string, error)
	// Native runs the native Apply side steps around a restored or
	// recreated stack's forced apply, the steps the runtime executor runs
	// around its own `tofu apply`; nil runs none.
	Native  NativeSteps
	Timeout time.Duration
	// Reconverge distrusts what an earlier run or the files alone say about the
	// running stacks: a stack whose files equal the checkpoint is forced to
	// converge like a restored one, and a journal of this operation whose
	// stacks had converged converges them again. Checkpoint files a stack
	// already holds are never written twice.
	Reconverge bool
	// Event receives `stack` progress with the per-stack status.
	Event func(phase, status string, attributes map[string]string)
	Now   func() time.Time
}

// NativeSteps binds a stack to the native Apply side steps a Compose payload
// cannot express. Prepare runs after the checkpoint files are written and
// before the forced apply; the returned completion (nil for a stack without
// side steps) runs after the apply and before the convergence plan. A
// failure of either fails the stack, and a resumed rollback repeats both.
type NativeSteps interface {
	Prepare(ctx context.Context, stack Stack) (complete func(context.Context) error, err error)
}

func (request Request) now() time.Time {
	if request.Now != nil {
		return request.Now().UTC()
	}
	return time.Now().UTC()
}

// Prepare returns the journal of the requested lifecycle operation's rollback
// to the target checkpoint (resumed), or plans a new rollback and persists its
// journal before any runtime side effect. The plan is computed once: a resumed
// rollback executes the original plan, so a stack destroyed by the first
// invocation is never classified again. Only one lifecycle operation is active
// at a time, so a journal another operation left behind is replaced.
func Prepare(request Request) (_ Journal, _ bool, returnErr error) {
	existing, found, err := LoadJournal(request.WorkspaceRoot, request.TargetSnapshotID)
	if err != nil {
		return Journal{}, false, err
	}
	admission, err := acquireGenericRollbackAdmission(request, existing.Steps)
	if err != nil {
		return Journal{}, false, err
	}
	defer func() {
		if request.Admission == nil {
			returnErr = errors.Join(returnErr, admission.Close())
		}
	}()
	if found && existing.InProgress() && request.LifecycleOperationID == "" {
		return existing, true, nil
	}
	if found && existing.LifecycleOperationID == request.LifecycleOperationID && existing.LifecycleOperationID != "" {
		if request.Reconverge && reconverge(request, &existing) {
			existing.UpdatedAt = request.now()
			if err := SaveJournal(request.WorkspaceRoot, existing); err != nil {
				return Journal{}, false, err
			}
		}
		return existing, true, nil
	}
	if strings.TrimSpace(request.RollbackID) == "" || strings.TrimSpace(request.LifecycleOperationID) == "" {
		return Journal{}, false, &Error{Code: ErrInvalid, Detail: "rollback and lifecycle operation IDs are required"}
	}
	steps, err := Plan(request)
	if err != nil {
		return Journal{}, false, err
	}
	results := map[string]StepResult{}
	if request.Reconverge {
		forceUnchanged(request, steps, results)
	}
	now := request.now()
	journal := Journal{
		SchemaVersion: JournalSchemaVersion, RollbackID: request.RollbackID,
		TargetSnapshotID: request.TargetSnapshotID, ChangeSetID: request.ChangeSetID,
		LifecycleOperationID: request.LifecycleOperationID, Status: journalRunning,
		Steps: steps, Results: results, CreatedAt: now, UpdatedAt: now,
	}
	if err := SaveJournal(request.WorkspaceRoot, journal); err != nil {
		return Journal{}, false, err
	}
	return journal, false, nil
}

// forceUnchanged turns every applied stack whose files already equal the
// checkpoint into a restored one that keeps its files.
func forceUnchanged(request Request, steps []Step, results map[string]StepResult) bool {
	captured := make(map[string]bool, len(request.TargetRoots))
	for _, root := range request.TargetRoots {
		captured[root.RuntimeRoot] = true
	}
	changed := false
	for index, step := range steps {
		if step.Action != ActionUnchanged || step.Role == hostRole || !captured[step.RuntimeRoot] {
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

// reconverge reopens a journal for one more convergence of its stacks. A
// journal still in progress keeps the stacks it already converged, so a
// rollback that is interrupted again and again still ends.
func reconverge(request Request, journal *Journal) bool {
	changed := forceUnchanged(request, journal.Steps, journal.Results)
	if journal.InProgress() {
		return changed
	}
	journal.Status = journalRunning
	for _, step := range journal.Steps {
		result := journal.Results[step.RuntimeRoot]
		if result.Status == StackConverged && step.Action != ActionDestroyed {
			journal.Results[step.RuntimeRoot] = StepResult{FilesRestored: result.FilesRestored}
		}
	}
	return true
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

// Plan decides one action per local stack. Stacks of the current graph run
// first in reverse run order, so every dependent is destroyed or restored
// before the stacks it runs after; stacks only the checkpoint has are
// recreated afterwards in run order, because they run after the restored
// cores.
func Plan(request Request) ([]Step, error) {
	targetRoots := make(map[string]RootFiles, len(request.TargetRoots))
	for _, root := range request.TargetRoots {
		targetRoots[root.RuntimeRoot] = root.Files
	}
	inTarget := make(map[string]bool, len(request.Target))
	for _, stack := range request.Target {
		inTarget[stack.RuntimeRoot] = true
	}
	inCurrent := make(map[string]bool, len(request.Current))
	steps := make([]Step, 0, len(request.Current)+len(request.Target))
	for index := len(request.Current) - 1; index >= 0; index-- {
		stack := request.Current[index]
		inCurrent[stack.RuntimeRoot] = true
		step := Step{StackID: stack.ID, Role: stack.Role, RuntimeRoot: stack.RuntimeRoot, Action: ActionUnchanged}
		files, captured := targetRoots[stack.RuntimeRoot]
		switch {
		case stack.Role == hostRole:
			// The host pre-step owns no root and is never destroyed: it is
			// reconciled to its baseline, whatever the checkpoint's graph
			// held (a checkpoint older than the host stack has none).
			step.Action = ActionRestored
		case !inTarget[stack.RuntimeRoot]:
			// Added after the checkpoint: tear it down if anything of it
			// exists on disk.
			exists, err := directoryExists(request.WorkspaceRoot, stack.RuntimeRoot)
			if err != nil {
				return nil, err
			}
			if exists {
				step.Action = ActionDestroyed
			}
		case !captured:
			// The checkpoint's graph has the stack but captured no root
			// (a root the executor had not materialized yet). The stack is
			// left alone: destroying it would stop a runtime the checkpoint
			// ran natively.
		default:
			applied, err := hasAppliedRoot(request.WorkspaceRoot, stack.RuntimeRoot)
			if err != nil {
				return nil, err
			}
			if !applied {
				step.Action = ActionRecreated
				break
			}
			equal, err := rootEquals(request.WorkspaceRoot, stack.RuntimeRoot, files)
			if err != nil {
				return nil, err
			}
			if !equal {
				step.Action = ActionRestored
			}
		}
		if err := validateStep(step); err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	for _, stack := range request.Target {
		if inCurrent[stack.RuntimeRoot] {
			continue
		}
		if _, captured := targetRoots[stack.RuntimeRoot]; !captured {
			continue
		}
		step := Step{StackID: stack.ID, Role: stack.Role, RuntimeRoot: stack.RuntimeRoot, Action: ActionRecreated}
		if err := validateStep(step); err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return steps, nil
}

// Execute runs the journal's plan, persisting each step's outcome. Steps a
// previous invocation already converged are skipped. The first failing step
// stops the rollback; the journal stays in progress so a second invocation
// resumes at that step.
func Execute(ctx context.Context, request Request, journal Journal, resumed bool) (out Report, returnErr error) {
	// Re-admit resumed journals too, before any earlier stack is changed.
	admission, err := acquireGenericRollbackAdmission(request, journal.Steps)
	if err != nil {
		result := report(journal, resumed)
		result.Status = StatusFailed
		return result, err
	}
	ctx = admission.Context(ctx)
	defer func() {
		if request.Admission == nil {
			returnErr = errors.Join(returnErr, admission.Close())
		}
		if returnErr != nil {
			out.Status = StatusFailed
		}
	}()
	targetRoots := make(map[string]RootFiles, len(request.TargetRoots))
	for _, root := range request.TargetRoots {
		targetRoots[root.RuntimeRoot] = root.Files
	}
	// Recreated roots cannot wait for joined Apply: this execution precedes it.
	// Prepare all selected roots before the first engine, then persist restoration
	// before an interrupted engine can advance their state.
	var recreated []string
	for _, step := range journal.Steps {
		previous := journal.Results[step.RuntimeRoot]
		if step.Action != ActionRecreated || previous.Status == StackConverged || previous.Status == StackSkipped {
			continue
		}
		exists, err := directoryExists(request.WorkspaceRoot, step.RuntimeRoot)
		if err != nil {
			return report(journal, resumed), err
		}
		if !previous.FilesRestored || !exists {
			recreated = append(recreated, step.RuntimeRoot)
		}
	}
	if len(recreated) > 0 {
		if request.RecreateRoots == nil {
			return report(journal, resumed), &Error{Code: ErrInvalid, Detail: "recreated roots require verified checkpoint executor ownership"}
		}
		if err := request.RecreateRoots(ctx, admission, recreated); err != nil {
			return report(journal, resumed), err
		}
		for _, root := range recreated {
			result := journal.Results[root]
			result.FilesRestored = true
			journal.Results[root] = result
		}
		journal.UpdatedAt = request.now()
		if err := SaveJournal(request.WorkspaceRoot, journal); err != nil {
			return report(journal, resumed), err
		}
	}
	emit := request.Event
	if emit == nil {
		emit = func(string, string, map[string]string) {}
	}
	var failure error
	for _, step := range journal.Steps {
		previous := journal.Results[step.RuntimeRoot]
		if previous.Status == StackConverged || previous.Status == StackSkipped {
			continue
		}
		if failure != nil {
			break
		}
		result := runStep(ctx, request, &journal, step, targetRoots, admission)
		journal.Results[step.RuntimeRoot] = result
		journal.UpdatedAt = request.now()
		if err := SaveJournal(request.WorkspaceRoot, journal); err != nil {
			return report(journal, resumed), err
		}
		attributes := map[string]string{
			"rollbackId": journal.RollbackID, "stackId": step.StackID, "role": step.Role,
			"action": step.Action, "runtimeRoot": step.RuntimeRoot,
			"durationMs": strconv.FormatInt(result.DurationMS, 10),
		}
		if result.PlanExitCode != nil {
			attributes["planExitCode"] = strconv.Itoa(*result.PlanExitCode)
		}
		emit("stack", result.Status, attributes)
		if result.Status == StackFailed {
			failure = &Error{Code: ErrNotConverged, Stacks: []string{step.StackID}, Detail: result.Detail}
		}
	}
	if failure != nil {
		return report(journal, resumed), failure
	}
	journal.Status = journalConverged
	journal.UpdatedAt = request.now()
	if err := SaveJournal(request.WorkspaceRoot, journal); err != nil {
		return report(journal, resumed), err
	}
	return report(journal, resumed), nil
}

// AcquireAdmission admits persisted resume destinations as well as both layouts
// before a controller begins or transitions its persistent lifecycle mutation.
func AcquireAdmission(request Request) (*opentofu.GenericRestoreAdmission, error) {
	journal, _, err := LoadJournal(request.WorkspaceRoot, request.TargetSnapshotID)
	if err != nil {
		return nil, err
	}
	return acquireGenericRollbackAdmission(request, journal.Steps)
}

// Admission covers the complete batch before its first side effect, including
// roots only the checkpoint or a resumed journal names.
func acquireGenericRollbackAdmission(request Request, steps []Step) (*opentofu.GenericRestoreAdmission, error) {
	roots := make([]string, 0, len(request.Current)+len(request.Target)+len(request.TargetRoots)+len(steps))
	for _, stacks := range [][]Stack{request.Current, request.Target} {
		for _, stack := range stacks {
			if stack.Role != hostRole {
				roots = append(roots, stack.RuntimeRoot)
			}
		}
	}
	for _, root := range request.TargetRoots {
		roots = append(roots, root.RuntimeRoot)
	}
	for _, step := range steps {
		if step.Role != hostRole {
			roots = append(roots, step.RuntimeRoot)
		}
	}
	if request.Admission != nil {
		if err := request.Admission.CheckRoots(request.WorkspaceRoot, roots); err != nil {
			return nil, err
		}
		return request.Admission, nil
	}
	admission, err := opentofu.AcquireGenericRestoreAdmission(request.WorkspaceRoot, roots)
	if err != nil {
		return nil, &Error{Code: ErrInvalid, Detail: "admit coordinated rollback destinations", Err: err}
	}
	return admission, nil
}

func report(journal Journal, resumed bool) Report {
	result := Report{
		SchemaVersion: ResultSchemaVersion, RollbackID: journal.RollbackID,
		TargetSnapshotID: journal.TargetSnapshotID, ChangeSetID: journal.ChangeSetID,
		LifecycleOperationID: journal.LifecycleOperationID, Resumed: resumed,
		Order: make([]string, 0, len(journal.Steps)), Stacks: make([]StackReport, 0, len(journal.Steps)),
		SealStatus: SealNotAttempted, Status: StatusConverged,
	}
	for _, step := range journal.Steps {
		outcome, ran := journal.Results[step.RuntimeRoot]
		if !ran {
			outcome.Status = StackPending
		}
		if outcome.Status != StackConverged && outcome.Status != StackSkipped {
			result.Status = StatusFailed
		}
		result.Order = append(result.Order, step.StackID)
		result.Stacks = append(result.Stacks, StackReport{
			StackID: step.StackID, Role: step.Role, RuntimeRoot: step.RuntimeRoot, Action: step.Action,
			Status: outcome.Status, PlanExitCode: outcome.PlanExitCode, DurationMS: outcome.DurationMS,
			Detail: outcome.Detail,
		})
	}
	return result
}

func runStep(ctx context.Context, request Request, journal *Journal, step Step, targetRoots map[string]RootFiles, admission *opentofu.GenericRestoreAdmission) StepResult {
	started := time.Now()
	// A retried step keeps only the fact that its checkpoint files are
	// already written, so the forced apply does not clobber state a
	// previous attempt advanced.
	result := StepResult{FilesRestored: journal.Results[step.RuntimeRoot].FilesRestored}
	finish := func(status, detail string) StepResult {
		result.Status = status
		result.Detail = detail
		result.DurationMS = time.Since(started).Milliseconds()
		return result
	}
	stack := Stack{ID: step.StackID, Role: step.Role, RuntimeRoot: step.RuntimeRoot}
	if step.Role == hostRole {
		return runHostStep(ctx, request, step, result, finish)
	}
	var environment []string
	if request.Environment != nil && step.Action != ActionUnchanged {
		var err error
		if environment, err = request.Environment(stack); err != nil {
			return finish(StackFailed, "resolve the stack environment: "+err.Error())
		}
	}
	run := func(args ...string) (terramatehost.StackTofuResult, error) {
		return terramatehost.RunStackTofu(ctx, terramatehost.StackTofuRequest{
			WorkspaceRoot: request.WorkspaceRoot, Tools: request.Tools, RuntimeRoot: step.RuntimeRoot,
			Env: environment, Timeout: request.Timeout,
		}, args...)
	}
	switch step.Action {
	case ActionUnchanged:
		return finish(StackSkipped, "")
	case ActionDestroyed:
		applied, err := hasAppliedRoot(request.WorkspaceRoot, step.RuntimeRoot)
		if err != nil {
			return finish(StackFailed, err.Error())
		}
		if applied {
			if detail := ensureInitialized(request.WorkspaceRoot, step.RuntimeRoot, run); detail != "" {
				return finish(StackFailed, detail)
			}
			// A native root forgets its data volumes (`destroy = false`);
			// the flag keeps that successful destroy from exiting 1.
			destroyed, err := run("destroy", "-auto-approve", "-input=false", "-no-color", "-suppress-forget-errors")
			if err != nil || destroyed.ExitCode != 0 {
				return finish(StackFailed, commandDetail("tofu destroy", destroyed, err))
			}
		}
		if err := removeRoot(request.WorkspaceRoot, step.RuntimeRoot); err != nil {
			return finish(StackFailed, err.Error())
		}
		return finish(StackConverged, "")
	case ActionRestored, ActionRecreated:
		files, captured := targetRoots[step.RuntimeRoot]
		if !captured {
			return finish(StackFailed, "the target checkpoint has no captured root for this stack")
		}
		targetNative, err := architecturev2renderer.NativeDockerRootConfig(files.Config)
		if err != nil {
			return finish(StackFailed, "read the checkpoint root: "+err.Error())
		}
		currentNative := currentExecutionNative(request.WorkspaceRoot, step.RuntimeRoot)
		if !result.FilesRestored {
			// A native Docker-provider root on either side is left with a
			// forget-safe destroy of the current root before the checkpoint
			// files are written: the restored state does not track the
			// containers a newer revision created, so they would block the
			// restored ones by name, and a wrapper and a native root never
			// own the same containers at once. Data volumes stay.
			if step.Action == ActionRestored && (targetNative || currentNative) {
				if detail := ensureInitialized(request.WorkspaceRoot, step.RuntimeRoot, run); detail != "" {
					return finish(StackFailed, detail)
				}
				left, err := run("destroy", "-auto-approve", "-input=false", "-no-color", "-suppress-forget-errors")
				if err != nil || left.ExitCode != 0 {
					return finish(StackFailed, commandDetail("tofu destroy of the current root", left, err))
				}
			}
			if err := restoreRoot(request.WorkspaceRoot, step.RuntimeRoot, files); err != nil {
				return finish(StackFailed, err.Error())
			}
			result.FilesRestored = true
			journal.Results[step.RuntimeRoot] = result
			if err := SaveJournal(request.WorkspaceRoot, *journal); err != nil {
				return finish(StackFailed, err.Error())
			}
		}
		if err := admission.AlignRestoredWorkloadRoot(step.RuntimeRoot); err != nil {
			return finish(StackFailed, "align the restored workload root: "+err.Error())
		}
		applyArgs, err := terramatehost.ForcedApplyArgs(files.Config)
		if err != nil {
			return finish(StackFailed, err.Error())
		}
		if targetNative || currentNative {
			// The restored lock can name other providers than the ones the
			// root was initialized with.
			initialized, err := run("init", "-input=false", "-lockfile=readonly", "-no-color")
			if err != nil || initialized.ExitCode != 0 {
				return finish(StackFailed, commandDetail("tofu init", initialized, err))
			}
		} else if detail := ensureInitialized(request.WorkspaceRoot, step.RuntimeRoot, run); detail != "" {
			return finish(StackFailed, detail)
		}
		var complete func(context.Context) error
		if request.Native != nil {
			if complete, err = request.Native.Prepare(ctx, stack); err != nil {
				return finish(StackFailed, "prepare the native side steps: "+err.Error())
			}
		}
		// Restored state and payload plan as a no-op even when newer
		// containers still run, so a wrapper trigger is replaced
		// explicitly: its create-time provisioner runs `up` against the
		// restored payload. A native root converges with a plain apply.
		applied, err := run(applyArgs...)
		if err != nil || applied.ExitCode != 0 {
			return finish(StackFailed, commandDetail("tofu "+strings.Join(applyArgs, " "), applied, err))
		}
		if complete != nil {
			if err := complete(ctx); err != nil {
				return finish(StackFailed, "complete the native side steps: "+err.Error())
			}
		}
		planned, err := run("plan", "-detailed-exitcode", "-input=false", "-no-color")
		if err != nil {
			return finish(StackFailed, commandDetail("tofu plan", planned, err))
		}
		code := planned.ExitCode
		result.PlanExitCode = &code
		if code != 0 {
			return finish(StackFailed, fmt.Sprintf("tofu plan -detailed-exitcode exited %d after the forced apply", code))
		}
		return finish(StackConverged, "")
	default:
		return finish(StackFailed, "unknown action "+step.Action)
	}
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

func commandDetail(command string, result terramatehost.StackTofuResult, err error) string {
	detail := command
	if err != nil {
		detail += ": " + err.Error()
	} else {
		detail += fmt.Sprintf(" exited %d", result.ExitCode)
		if result.Detail != "" {
			detail += ": " + result.Detail
		}
	}
	return detail
}

func ensureInitialized(
	workspaceRoot, runtimeRoot string,
	run func(...string) (terramatehost.StackTofuResult, error),
) string {
	root, err := confinedFile(workspaceRoot, path.Join(runtimeRoot, ".terraform"), false)
	if err != nil {
		return err.Error()
	}
	if info, statErr := os.Lstat(root); statErr == nil && info.IsDir() {
		return ""
	}
	initialized, err := run("init", "-input=false", "-lockfile=readonly", "-no-color")
	if err != nil || initialized.ExitCode != 0 {
		return commandDetail("tofu init", initialized, err)
	}
	return ""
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

func rootEquals(workspaceRoot, runtimeRoot string, files RootFiles) (bool, error) {
	state, config, lock, compose, environment := rootFilePaths(runtimeRoot)
	expected := []struct {
		path    string
		data    []byte
		present bool
	}{
		{state, files.State, true}, {config, files.Config, true}, {lock, files.Lock, files.HasLock},
		{compose, files.Compose, files.HasCompose}, {environment, files.Environment, files.HasEnvironment},
	}
	for _, file := range expected {
		if !file.present {
			continue
		}
		absolute, err := confinedFile(workspaceRoot, file.path, false)
		if err != nil {
			return false, err
		}
		current, err := os.ReadFile(absolute)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("read %s: %w", file.path, err)
		}
		if !bytes.Equal(current, file.data) {
			return false, nil
		}
	}
	return true, nil
}

// restoreRoot writes the checkpoint payload first and the state last, the
// order executor-state recovery uses. A recreated root must still hold the
// executor's root marker: the runtime executor, not the rollback, creates
// roots.
func restoreRoot(workspaceRoot, runtimeRoot string, files RootFiles) error {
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
	writes := make([]rootWrite, 0, 5)
	if files.HasEnvironment {
		writes = append(writes, rootWrite{environment, files.Environment, 0o600})
	}
	if files.HasCompose {
		writes = append(writes, rootWrite{compose, files.Compose, 0o600})
	}
	if files.HasLock {
		writes = append(writes, rootWrite{lock, files.Lock, 0o640})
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

// removeRoot deletes a destroyed stack's runtime root and, for a workload or
// module stack, its project directory (Compose file and .env) too. Data
// volumes are Docker objects and stay.
func removeRoot(workspaceRoot, runtimeRoot string) error {
	target := runtimeRoot
	parent := path.Dir(runtimeRoot)
	switch path.Dir(parent) {
	case path.Join(".stackkit", "runtime", opentofu.ApplicationsDir),
		path.Join(".stackkit", "runtime", opentofu.ModulesDir):
		target = parent
	}
	absolute, err := confinedFile(workspaceRoot, target, false)
	if err != nil {
		return err
	}
	info, err := os.Lstat(absolute)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s must be a plain directory", target)
	}
	if err := os.RemoveAll(absolute); err != nil {
		return fmt.Errorf("remove %s: %w", filepath.ToSlash(target), err)
	}
	return nil
}

// hostRole is the role of the host pre-step stack (owner decision O1).
const hostRole = "host"

// runHostStep reconciles the host pre-step through the pinned StackKits CLI:
// repair, then the verify loop as the convergence proof, in place of the
// forced apply and detailed-exitcode plan of an OpenTofu root.
func runHostStep(
	ctx context.Context, request Request, step Step, result StepResult,
	finish func(status, detail string) StepResult,
) StepResult {
	restored, err := terramatehost.RestoreHostStep(ctx, request.WorkspaceRoot, request.Tools, request.Timeout, terramatestackgraph.Stack{
		ID: step.StackID, Role: terramatestackgraph.RoleHost, RuntimeRoot: step.RuntimeRoot,
	})
	if err != nil {
		return finish(StackFailed, err.Error())
	}
	result.PlanExitCode = restored.PlanExitCode
	if restored.Status != terramatehost.StackConverged {
		return finish(StackFailed, restored.Detail)
	}
	return finish(StackConverged, "")
}
