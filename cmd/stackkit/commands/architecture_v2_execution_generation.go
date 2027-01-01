package commands

import (
	"context"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/internal/agentsurface"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// generatedPlanUses reports whether the generated plan was resolved from the
// same setup as plan.
func generatedPlanUses(authority architectureV2ExecutionAuthority, wd string, options architectureV2ExecutionCLIOptions, plan generationartifact.VerifiedPlan) bool {
	defaultPlanPath, _, _ := plan.MetadataPaths(wd)
	generated, err := authority.ReadCanonicalPlan(architectureV2MetadataPath(wd, options.planPath, defaultPlanPath))
	return err == nil && generated.Binding().SpecHash == plan.Binding().SpecHash
}

func (g architectureV2ExecutionGate) openV2Authority(wd string, mode architectureV2ExecutionMode, options architectureV2ExecutionCLIOptions) (architectureV2ExecutionAuthority, error) {
	newAuthority := g.newAuthority
	if (mode == architectureV2Apply || mode == architectureV2Remove) && g.newApplyAuthority != nil {
		return g.newApplyAuthority(wd, options)
	}
	if newAuthority == nil {
		return nil, fmt.Errorf("architecture v2 execution authority is not configured")
	}
	return newAuthority()
}

// withArchitectureV2ReadOnlyOutput rejects an incomplete output transaction
// without creating a lock or any other workspace entry. A concurrent atomic
// generation swap can make the subsequent closed-tree verification fail, but
// cannot make inspection authorize or report unverified bytes.
func withArchitectureV2ReadOnlyOutput(wd, outputRoot string, execute func() error) (returnErr error) {
	root, err := confinedfs.Open(wd)
	if err != nil {
		return &architecturev2renderer.Error{Code: architecturev2renderer.ErrOutputTransaction, Path: wd, Message: "open held workspace for architecture v2 read-only inspection", Err: err}
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return &architecturev2renderer.Error{Code: architecturev2renderer.ErrOutputTransaction, Path: wd, Message: "begin held workspace transaction for architecture v2 read-only inspection", Err: err}
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	if err := architecturev2.RequireNoPendingOutputTransaction(transaction, outputRoot); err != nil {
		return err
	}
	if execute == nil {
		return &architecturev2renderer.Error{Code: architecturev2renderer.ErrOutputTransaction, Path: outputRoot, Message: "architecture v2 read-only inspection callback is required"}
	}
	return execute()
}

// withArchitectureV2OutputLock serializes mutating executor/verifier handoff
// against generation for the same governed output root. The held-root lock is
// deliberately nonblocking so an operator receives an immediate diagnostic.
func withArchitectureV2OutputLock(wd, outputRoot string, execute func(*confinedfs.Transaction, *confinedfs.OutputLock) error) (returnErr error) {
	root, err := confinedfs.Open(wd)
	if err != nil {
		return &architecturev2renderer.Error{Code: architecturev2renderer.ErrOutputTransaction, Path: wd, Message: "open held workspace for architecture v2 output lock", Err: err}
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	if err := opentofu.RequireNoRetiredPlatform(wd); err != nil && !errors.Is(err, os.ErrPermission) {
		return err
	}
	// Every CLI writer holds the unified node action_lease first, so the
	// host-exec spool consumer and the watchdog never change the node while
	// an apply, restore, transfer or setup runs (ADR-0054 §1, ADR-0051).
	releaseLease, err := holdCLINodeLease(wd)
	if err != nil {
		code := architecturev2renderer.ErrOutputTransaction
		message := "acquire the node action_lease"
		if errors.Is(err, confinedfs.ErrOutputLockBusy) {
			code = architecturev2renderer.ErrOutputBusy
			message = "another writer is changing this node; retry when it finishes"
		}
		return &architecturev2renderer.Error{Code: code, Path: wd, Message: message, Err: err}
	}
	defer func() { returnErr = errors.Join(returnErr, releaseLease()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return &architecturev2renderer.Error{Code: architecturev2renderer.ErrOutputTransaction, Path: wd, Message: "begin held workspace transaction for architecture v2 output lock", Err: err}
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	lock, err := transaction.TryAcquireOutputLock(outputRoot)
	if err != nil {
		code := architecturev2renderer.ErrOutputTransaction
		message := "acquire architecture v2 output transaction lock"
		if errors.Is(err, confinedfs.ErrOutputLockBusy) {
			code = architecturev2renderer.ErrOutputBusy
			message = "another process owns the architecture v2 output transaction"
		}
		return &architecturev2renderer.Error{Code: code, Path: filepath.Join(wd, filepath.FromSlash(outputRoot)), Message: message, Err: err}
	}
	defer func() { returnErr = errors.Join(returnErr, lock.Release()) }()
	if execute == nil {
		return &architecturev2renderer.Error{Code: architecturev2renderer.ErrOutputTransaction, Path: outputRoot, Message: "architecture v2 output transaction callback is required"}
	}
	return execute(transaction, lock)
}

func architectureV2ReadinessPhase(mode architectureV2ExecutionMode) generationartifact.ExecutionPhase {
	if mode == architectureV2Apply || mode == architectureV2Remove {
		return generationartifact.ExecutionPhaseApply
	}
	return generationartifact.ExecutionPhaseGeneration
}

func (g architectureV2ExecutionGate) continueV2Execution(wd string, mode architectureV2ExecutionMode, options architectureV2ExecutionCLIOptions, authority architectureV2ExecutionAuthority, current architecturev2.CurrentResolution, persisted generationartifact.VerifiedPlan, currentCanonical []byte, defaultManifestPath, defaultReceiptPath string, transaction *confinedfs.Transaction, outputLock *confinedfs.OutputLock) error {
	switch mode {
	case architectureV2Generate:
		if err := g.generateV2(wd, options.context, authority, current); err != nil {
			return err
		}
		return persistGeneratedEmergencyExportContract(wd, persisted.OutputRoot())
	case architectureV2Plan, architectureV2Apply, architectureV2Verify, architectureV2Remove:
		return g.verifyV2Generation(wd, mode, options, authority, current, persisted, currentCanonical, defaultManifestPath, defaultReceiptPath, transaction, outputLock)
	default:
		return fmt.Errorf("unsupported architecture v2 execution mode %q", mode)
	}
}

func (g architectureV2ExecutionGate) generateV2(wd string, renderContext context.Context, authority architectureV2ExecutionAuthority, current architecturev2.CurrentResolution) error {
	if g.newRegistry == nil {
		return fmt.Errorf("architecture v2 renderer registry is not configured")
	}
	if renderContext == nil {
		renderContext = context.Background()
	}
	if err := g.installV2Generation(wd, authority, current, func(authorization architecturev2.GenerationAuthorization, options architecturev2renderer.InstallOptions) error {
		registry, err := g.newRegistry()
		if err != nil {
			return err
		}
		_, err = authorization.RenderAndInstall(renderContext, registry, options)
		return err
	}); err != nil {
		return err
	}
	printSuccess("Deployment artifacts are ready")
	return nil
}

// installV2Generation authorizes the current resolution against its persisted
// plan, installs its artifacts and writes the agent-surface handoff.
func (g architectureV2ExecutionGate) installV2Generation(wd string, authority architectureV2ExecutionAuthority, current architecturev2.CurrentResolution, install func(architecturev2.GenerationAuthorization, architecturev2renderer.InstallOptions) error) error {
	return g.installV2Output(wd, authority, current, false, install)
}

// installV2GenerationWithPlan replaces the saved plan in the same swap as its
// artifacts. The caller has compared the two plans.
func (g architectureV2ExecutionGate) installV2GenerationWithPlan(wd string, authority architectureV2ExecutionAuthority, current architecturev2.CurrentResolution, install func(architecturev2.GenerationAuthorization, architecturev2renderer.InstallOptions) error) error {
	return g.installV2Output(wd, authority, current, true, install)
}

func (g architectureV2ExecutionGate) installV2Output(wd string, authority architectureV2ExecutionAuthority, current architecturev2.CurrentResolution, planWithOutput bool, install func(architecturev2.GenerationAuthorization, architecturev2renderer.InstallOptions) error) (returnErr error) {
	workspaceRoot, err := filepath.Abs(wd)
	if err != nil {
		return fmt.Errorf("resolve architecture v2 generation workspace: %w", err)
	}
	workspaceRoot = filepath.Clean(workspaceRoot)
	authorization, err := authority.AuthorizeGeneration(architecturev2.GenerationAuthorizationInput{
		Current:       current,
		WorkspaceRoot: workspaceRoot,
		Versions:      g.versions,

		PlanWithOutput: planWithOutput,
	})
	if err != nil {
		return err
	}
	defer func() {
		returnErr = errors.Join(returnErr, authorization.Close())
	}()

	now := time.Now
	if g.now != nil {
		now = g.now
	}
	if err := install(authorization, architecturev2renderer.InstallOptions{
		WorkspaceRoot: workspaceRoot,
		GeneratedAt:   now().UTC().Format(time.RFC3339Nano),
	}); err != nil {
		return err
	}
	specPath := specFile
	if specPath == "" {
		specPath = "stack-spec.yaml"
	}
	if !filepath.IsAbs(specPath) {
		specPath = filepath.Join(workspaceRoot, specPath)
	}
	if err := agentsurface.WriteWorkspaceFromSpec(workspaceRoot, specPath); err != nil {
		return fmt.Errorf("write agent-surface handoff: %w", err)
	}
	return nil
}

func validateArchitectureV2GenerateOptions(wd string, options architectureV2ExecutionCLIOptions, governedOutputRoot string) error {
	if strings.TrimSpace(options.outputRoot) == "" {
		return nil
	}
	requested, err := filepath.Abs(resolvePathFromWorkDir(wd, options.outputRoot))
	if err != nil {
		return fmt.Errorf("resolve requested architecture v2 output root: %w", err)
	}
	governed, err := filepath.Abs(filepath.Join(wd, filepath.FromSlash(governedOutputRoot)))
	if err != nil {
		return fmt.Errorf("resolve governed architecture v2 output root: %w", err)
	}
	requested = filepath.Clean(requested)
	governed = filepath.Clean(governed)
	equal := requested == governed
	if runtime.GOOS == "windows" {
		equal = strings.EqualFold(requested, governed)
	}
	if !equal {
		return fmt.Errorf("architecture v2 --output must resolve to governed ResolvedPlan outputRoot %s", governedOutputRoot)
	}
	return nil
}
