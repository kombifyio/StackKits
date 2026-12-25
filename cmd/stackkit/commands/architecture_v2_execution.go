package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeapply"
	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/agentsurface"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/kombifyio/stackkits/internal/applyoutcome"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/hostpreflight"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/runtimeobservation"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
	"github.com/kombifyio/stackkits/internal/workloadremoval"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

type architectureV2ExecutionMode string

const (
	architectureV2Generate architectureV2ExecutionMode = "generate"
	architectureV2Plan     architectureV2ExecutionMode = "plan"
	architectureV2Apply    architectureV2ExecutionMode = "apply"
	architectureV2Verify   architectureV2ExecutionMode = "verify"
	architectureV2Prepare  architectureV2ExecutionMode = "prepare"
	architectureV2Remove   architectureV2ExecutionMode = "remove"
	architectureV2Upgrade  architectureV2ExecutionMode = "upgrade"
	architectureV2Cluster  architectureV2ExecutionMode = "cluster join-token"
	architectureV2Status   architectureV2ExecutionMode = "status"
	architectureV2Validate architectureV2ExecutionMode = "validate"
	architectureV2AppAdd   architectureV2ExecutionMode = "app add"
	architectureV2AddonAdd architectureV2ExecutionMode = "addon add"
	architectureV2AddonRm  architectureV2ExecutionMode = "addon remove"
	architectureV2AddonLs  architectureV2ExecutionMode = "addon list"
)

type architectureV2ExecutionCLIOptions struct {
	inventoryPath     string
	planPath          string
	manifestPath      string
	stackSpecData     []byte
	inventoryData     []byte
	receiptPath       string
	expectedPlanHash  string
	localSiteRef      string
	localNodeRef      string
	localChannelRef   string
	outputRoot        string
	context           context.Context
	inventoryReadOnly bool

	// keepStoredSpec generates exactly the stored setup. An application
	// transfer binds its admitted candidate to the generated plan; the next
	// ordinary generate opens the applications away from home.
	keepStoredSpec bool

	// runtimeInventoryData is the Inventory as it stands on this host. The
	// execution channels are bound from it, so the digest of the operations
	// executable is always checked against the current one, also when
	// inventoryData reads as the generated or an earlier plan recorded it.
	runtimeInventoryData []byte

	// retainMeasuredCapacity reads a removal's or a verify's RAM, CPU and disk
	// facts from the generated plan (see measuredCapacityFacts). Apply measures
	// them fresh.
	retainMeasuredCapacity bool
	inspectionSink         func(generationartifact.PlanInspection) error
	verifiedPlanSink       func(generationartifact.VerifiedPlan) error
	applySink              func(architectureV2ApplyCommandResult) error
	afterApply             func(func() error)
	verifySink             func(architectureV2VerifyReport) error
	verifyOffline          bool
	httpProbe              bool
	driftObservation       bool
	legacyPlanFile         string
	workloadRef            string
	workloadRefs           []string
	dataDisposition        string
	homeGrantPath          string // a Cloud member's Home-signed removal grant
	memberGranted          bool   // the member verified that grant first
	removalJSON            bool
	removalOutput          io.Writer
	removalSink            func(workloadremoval.Result) error
	removalEvidenceJSON    bool
	removalEvidenceSink    func(workloadremoval.Evidence) error
	preflightPolicy        string
	// executionScope is the host scope of a multi-host Apply, derived from the
	// same local custody the product authority is composed from.
	executionScope *generationartifact.ApplyExecutionScope
	// requireAppliedTarget refuses a plan whose generation target Apply
	// refuses. Apply always checks it.
	requireAppliedTarget bool
}

type architectureV2ExecutionAuthority interface {
	ResolveCurrent(architecturev2.ResolveInput) (architecturev2.CurrentResolution, error)
	AuthorizeGeneration(architecturev2.GenerationAuthorizationInput) (architecturev2.GenerationAuthorization, error)
	VerifyCanonicalPlan([]byte) (generationartifact.VerifiedPlan, error)
	ReadCanonicalPlan(string) (generationartifact.VerifiedPlan, error)
	PersistCanonicalPlan(string, []byte) (generationartifact.VerifiedPlan, error)
}

type architectureV2ProductApplyAuthority interface {
	architectureV2ExecutionAuthority
	ExecuteProductApply(context.Context, architecturev2.ProductApplyInput) (architecturev2.VerifiedApplyResult, error)
	ReconcileProductApply(context.Context, architecturev2.ProductApplyReconcileInput) (architecturev2.VerifiedApplyResult, error)
}

type architectureV2ProductVerifyAuthority interface {
	VerifyProductApplyResult(architecturev2.ProductApplyResultVerificationInput) (architecturev2.VerifiedApplyResult, error)
}

type architectureV2AppliedRuntimeCustody interface {
	LoadAppliedRuntimeRequest(context.Context, string) (runtimeexecutor.ExecutionRequest, error)
}

type architectureV2ExecutionGate struct {
	newAuthority       func() (architectureV2ExecutionAuthority, error)
	newApplyAuthority  func(string, architectureV2ExecutionCLIOptions) (architectureV2ExecutionAuthority, error)
	newVerifyAuthority func(string, architectureV2ExecutionCLIOptions) (architectureV2ExecutionAuthority, error)
	newRegistry        func() (*architecturev2renderer.Registry, error)
	versions           generationartifact.ComponentVersions
	now                func() time.Time
	removeCompose      func(context.Context, string, workloadremoval.Request) (workloadremoval.Result, error)
	removeMarketplace  func(context.Context, string, workloadremoval.Request) (workloadremoval.Result, error)
	removeCore         func(context.Context, string, workloadremoval.Request) (workloadremoval.Result, error)
}

func newArchitectureV2ExecutionGate() architectureV2ExecutionGate {
	componentVersion := architectureV2ComponentVersion(version)
	return architectureV2ExecutionGate{
		newAuthority: func() (architectureV2ExecutionAuthority, error) {
			return architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
		},
		newApplyAuthority:  newArchitectureV2ProductRuntimeAuthority,
		newVerifyAuthority: newArchitectureV2ProductVerifyAuthority,
		newRegistry:        architecturev2renderer.NewProductRegistry,
		versions: generationartifact.ComponentVersions{
			CLI:       componentVersion,
			Generator: componentVersion,
			Runtime:   componentVersion,
		},
		now: time.Now,
	}
}

// architectureV2ComponentVersion models a development build explicitly as a
// SemVer pre-release. It intentionally remains below the 0.6.0 release
// minimum; tests and release builds provide their actual component version.
func architectureV2ComponentVersion(buildVersion string) string {
	normalized := strings.TrimSpace(buildVersion)
	normalized = strings.TrimPrefix(normalized, "v")
	if normalized == "dev" || normalized == "" {
		return "0.6.0-dev"
	}
	return normalized
}

// preflight handles every classified StackSpec: v2 continues through the
// governed path, v1 stops at the migration boundary. It reports false only when
// no readable StackSpec exists.
func (g architectureV2ExecutionGate) preflight(wd, requestedSpecPath string, mode architectureV2ExecutionMode, options architectureV2ExecutionCLIOptions) (bool, error) {
	rawSpec, sourceVersion, handled, err := classifyArchitectureV2ExecutionSpec(wd, requestedSpecPath)
	if err != nil || !handled {
		return handled, err
	}
	if sourceVersion == stackspecmigration.SourceVersionV1 {

		return true, g.rejectV1Execution(rawSpec, mode)
	}
	return true, g.preflightV2(wd, rawSpec, mode, options)
}

// admitCommandBeforeDeployObservability is the lightweight root boundary for
// commands whose real versioned preflight lives in RunE. It classifies intent
// only; CUE resolution, plan/artifact verification, and execution remain owned
// by the command after logging starts.
func admitCommandBeforeDeployObservability(cmd *cobra.Command) error {
	if cmd == nil {
		return nil
	}
	if commandActsOnApplications(cmd) {
		if cmd == removeCmd {
			adoptConventionalInstallerWorkspace(getWorkDir())
		}
		// Whole-deployment removal needs only Docker access, so custody this
		// account cannot read stops it. Every other command meets that custody
		// again before it acts.
		if err := opentofu.RequireNoRetiredPlatform(getWorkDir()); err != nil && (cmd == removeCmd || !errors.Is(err, os.ErrPermission)) {
			return err
		}
	}
	if commandDisablesDeployObservability(cmd) {
		return nil
	}
	switch cmd {
	case generateCmd:
		if err := admitLifecycleMutationBeforeObservability(
			getWorkDir(), "generate", true,
		); err != nil {
			return err
		}
	case verifyCmd:
		if err := admitLifecycleMutationBeforeObservability(
			getWorkDir(), "verify", false,
		); err != nil {
			return err
		}
	}

	if cmd == verifyCmd && verifyOffline {
		return nil
	}
	if cmd == removeCmd && strings.TrimSpace(removeWorkloadRef) == "" && !removeJSON && !removeTerminalEvidenceJSON {
		return nil
	}
	mode, native := map[*cobra.Command]architectureV2ExecutionMode{
		generateCmd: architectureV2Generate,
		planCmd:     architectureV2Plan,
		validateCmd: architectureV2Validate,
		verifyCmd:   architectureV2Verify,
		prepareCmd:  architectureV2Prepare,
		removeCmd:   architectureV2Remove,
	}[cmd]
	if !native {
		return nil
	}
	if err := requireNativeV2StackSpec(getWorkDir(), specFile, mode); err != nil {
		return err
	}
	rawSpec, sourceVersion, handled, err := classifyArchitectureV2ExecutionSpec(getWorkDir(), specFile)
	if err != nil {
		return err
	}
	if !handled {
		return fmt.Errorf("%s: required local StackSpec could not be classified before deploy observability", mode)
	}
	if sourceVersion == stackspecmigration.SourceVersionV1 {
		return newArchitectureV2ExecutionGate().rejectV1Execution(rawSpec, mode)
	}
	if !sourceVersion.IsV2() {
		return fmt.Errorf("%s: required local StackSpec has unsupported version %q", mode, sourceVersion)
	}
	return nil
}

// commandActsOnApplications reports whether a command changes the applications
// of this server or reads their custody to do so. Read-only catalog, status and
// release listings stay available.
func commandActsOnApplications(cmd *cobra.Command) bool {
	path := strings.Fields(cmd.CommandPath())
	if len(path) < 2 {
		return false
	}
	switch path[1] {
	case "generate", "apply", "prepare", "remove", "upgrade", "backup", "service", "app", "application", "setup", "advanced", "addon":
		return true
	case "kit":
		return len(path) > 2 && path[2] == "upgrade"
	case "use-cases":
		return len(path) > 2 && slices.Contains([]string{"add", "configure", "pick", "upgrade"}, path[2])
	}
	return false
}

// unclassifiedStackSpecError explains why no execution authority admits the
// requested StackSpec: it is missing, or present but not classifiable.
func unclassifiedStackSpecError(wd, requestedSpecPath string, mode architectureV2ExecutionMode) error {
	if err := requireNativeV2StackSpec(wd, requestedSpecPath, mode); err != nil {
		return err
	}
	return fmt.Errorf(
		"%s: StackSpec %s exists but could not be classified for execution; repair the file or recreate it with stackkit init",
		mode, requestedSpecPath,
	)
}

// requireNativeV2StackSpec prevents commands from interpreting a missing intent
// document as permission to act on defaults. A lifecycle begins from an
// explicitly initialized v2 StackSpec or, for managed apply, from the
// separately verified fetch flow.
func requireNativeV2StackSpec(wd, requestedSpecPath string, mode architectureV2ExecutionMode) error {

	loader := config.NewLoader(wd)
	resolvedPath, displayPath, _, err := loader.ResolveStackSpecPathForRead(requestedSpecPath)
	if err != nil {
		return fmt.Errorf("%s: resolve required StackSpec v2: %w", mode, err)
	}
	info, err := os.Stat(resolvedPath)
	if err == nil {
		if info.IsDir() {
			return fmt.Errorf("%s: required StackSpec v2 path %s is a directory", mode, displayPath)
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return fmt.Errorf("%s: inspect required StackSpec v2 %s: %w", mode, displayPath, err)
	}
	return missingNativeStackSpecError(wd, displayPath, mode)
}

// admitApplyBeforeDeployObservability classifies local intent before the root
// command creates deploy logs, rollout receipts, or telemetry.
func admitApplyBeforeDeployObservability(wd, requestedSpecPath string) error {
	if err := admitLifecycleMutationBeforeObservability(
		wd, "apply", true,
	); err != nil {
		return err
	}

	if err := requireNativeV2StackSpec(wd, requestedSpecPath, architectureV2Apply); err != nil {
		return err
	}

	rawSpec, sourceVersion, handled, err := classifyArchitectureV2ExecutionSpec(wd, requestedSpecPath)
	if err != nil {
		return err
	}
	if !handled {
		return fmt.Errorf("apply: required local StackSpec could not be classified before deploy observability")
	}
	if sourceVersion == stackspecmigration.SourceVersionV1 {
		return newArchitectureV2ExecutionGate().rejectV1Execution(rawSpec, architectureV2Apply)
	}
	if !sourceVersion.IsV2() {
		return fmt.Errorf("apply: required local StackSpec has unsupported version %q", sourceVersion)
	}
	return nil
}

func classifyArchitectureV2ExecutionSpec(wd, requestedSpecPath string) ([]byte, stackspecmigration.SourceVersion, bool, error) {
	loader := config.NewLoader(wd)
	specPath, _, _, err := loader.ResolveStackSpecPathForRead(requestedSpecPath)
	if err != nil {
		return nil, "", false, nil
	}
	rawSpec, err := os.ReadFile(specPath) // #nosec G304 -- This reads the active StackSpec selected by the local CLI workspace loader.
	if err != nil {
		return nil, "", false, nil
	}

	document, readErr := stackspecmigration.Read(rawSpec)
	if readErr != nil {
		if claimsNonLegacyAPIVersion(rawSpec) {
			return nil, "", true, fmt.Errorf("architecture v2 execution classification: %w", readErr)
		}
		return nil, "", true, fmt.Errorf("StackSpec execution classification: %w", readErr)
	}
	if document.Version == stackspecmigration.SourceVersionV1 {
		return rawSpec, document.Version, true, nil
	}
	if !document.Version.IsV2() || document.V2 == nil {
		return nil, "", true, fmt.Errorf("architecture v2 execution classification returned no canonical v2 identity")
	}
	if err := runtimeprofile.AdmitSpec(document.V2.DataProfile); err != nil {
		return nil, "", true, err
	}
	return rawSpec, document.Version, true, nil
}

func (g architectureV2ExecutionGate) rejectV1Execution(rawSpec []byte, mode architectureV2ExecutionMode) error {
	if g.newAuthority == nil {
		return fmt.Errorf("architecture v2 execution authority is not configured")
	}
	authority, err := g.newAuthority()
	if err != nil {
		return err
	}
	_, err = authority.ResolveCurrent(architecturev2.ResolveInput{StackSpec: rawSpec})
	if err == nil {
		return fmt.Errorf("StackSpec v1 unexpectedly resolved for %s execution; refusing legacy fallback", mode)
	}
	var migrationErr *architecturev2.ResolveError
	if !errors.As(err, &migrationErr) || (migrationErr.Code != architecturev2.ErrMigrationRequired && migrationErr.Code != architecturev2.ErrMigrationBlocked) {
		return err
	}
	return &architecturev2.ResolveError{
		Code: migrationErr.Code,
		Message: fmt.Sprintf(
			"StackSpec v1 is readable only through the migration adapter and cannot enter %s; persist a completed v2 StackSpec with stackkit migrate --complete-with <explicit-v2> --spec-output <stack-spec-v2.json>, then retry with --spec <stack-spec-v2.json>",
			mode,
		),
		Report: migrationErr.Report,
		Cause:  migrationErr.Cause,
	}
}

func (g architectureV2ExecutionGate) preflightV2(wd string, rawSpec []byte, mode architectureV2ExecutionMode, options architectureV2ExecutionCLIOptions) (returnErr error) {
	if mode == architectureV2Apply {
		releaseRILApply, err := runtimeprofile.BeginRILAuthorityApply()
		if err != nil {
			return fmt.Errorf("acquire RIL applied-profile activation lock: %w", err)
		}
		defer releaseRILApply()
	}
	inventory, inventoryPath, err := locateArchitectureV2Inventory(wd, options.inventoryPath)
	if err != nil {
		return err
	}
	ctx := options.context
	if ctx == nil {
		ctx = context.Background()
	}
	inventory, persistPath, err := attestLocalInventoryFacts(ctx, wd, rawSpec, inventory, inventoryPath, options, observeLocalInventory)
	if err != nil {
		return err
	}
	// Inspection still needs fresh host facts to verify the applied plan.
	// Never replace the inventory while merely observing an installation.
	if persistPath != "" && !options.inventoryReadOnly {
		if err := persistInventoryDocument(persistPath, inventory); err != nil {
			return err
		}
	}
	options.inventoryData = append([]byte(nil), inventory...)
	options.runtimeInventoryData = append([]byte(nil), inventory...)
	if options.inventoryPath != "" && strings.TrimSpace(lifecycleJoinOperation) != "" {
		// A lifecycle operation hands its children the Inventory an earlier plan
		// sealed. That document decides what is resolved; the operations
		// executable it names may have been updated since.
		if options.runtimeInventoryData, _, err = withCurrentOperationsDigests(wd, options.runtimeInventoryData); err != nil {
			return err
		}
	}
	options.stackSpecData = append([]byte(nil), rawSpec...)
	if mode == architectureV2Apply {
		if err := refuseUnqualifiedAcceleratorHost(ctx, wd, rawSpec, options); err != nil {
			return err
		}
		if err := refuseUnpreparedSandboxHost(ctx, wd, rawSpec, options); err != nil {
			return err
		}
		if err := refuseUnpreparedHostKernelCapabilities(ctx, wd, rawSpec, options); err != nil {
			return err
		}
	}
	switch mode {
	case architectureV2Generate:
		printInfo("Resolving the current plan before generation.")
	case architectureV2Apply:
		printInfo("Resolving the current plan before Apply.")
	}
	authority, err := g.openV2Authority(wd, mode, options)
	if err != nil {
		return err
	}
	if closer, ok := authority.(interface{ Close() error }); ok {
		defer func() { returnErr = errors.Join(returnErr, closer.Close()) }()
	}
	if mode == architectureV2Apply {
		if local, localErr := loadArchitectureV2LocalExecution(wd, time.Now()); localErr == nil {
			options.executionScope = local.scope
		}
	}
	resolve := func(spec []byte) (architecturev2.CurrentResolution, architecturev2.Result, generationartifact.VerifiedPlan, error) {
		resolution, err := authority.ResolveCurrent(architecturev2.ResolveInput{StackSpec: spec, Inventory: inventory})
		if err != nil {
			return architecturev2.CurrentResolution{}, architecturev2.Result{}, generationartifact.VerifiedPlan{}, err
		}
		result, err := resolution.Result()
		if err != nil {
			return architecturev2.CurrentResolution{}, architecturev2.Result{}, generationartifact.VerifiedPlan{}, err
		}
		plan, err := authority.VerifyCanonicalPlan(result.CanonicalPlan)
		return resolution, result, plan, err
	}
	currentResolution, resolved, current, err := resolve(rawSpec)
	if err != nil {
		return err
	}
	// A home that is reached from outside serves its applications there, also
	// when its setup was written before that. Generate resolves the plan for
	// it; every other command follows the plan that was generated. An upgrade
	// restores the prior release only over the unchanged setup, so its Generate
	// leaves the file alone and its Apply stores it.
	storedSpec, storeSpec := rawSpec, false
	if served, changed := intentServedAwayFromHome(nil, wd, rawSpec); changed && !options.keepStoredSpec {
		resolution, result, plan, servedErr := resolve(served)
		if servedErr == nil && (mode == architectureV2Generate || generatedPlanUses(authority, wd, options, plan)) {
			currentResolution, resolved, current, rawSpec, storeSpec = resolution, result, plan, served, true
			options.stackSpecData = append([]byte(nil), served...)
		} else {
			if servedErr != nil && mode == architectureV2Generate {
				printWarning("The applications of this homelab stay at home: its setup does not resolve with them open away from home. %v", servedErr)
			}
			if currentResolution, resolved, current, err = resolve(rawSpec); err != nil {
				return err
			}
		}
	}
	if mode == architectureV2Apply || options.requireAppliedTarget {
		target, err := upgradelifecycle.GenerationTargetForPlan(current)
		if err != nil {
			return err
		}
		if err := opentofu.RequireAppliedGenerationTarget(target); err != nil {
			return err
		}
	}
	defaultPlanPath, defaultManifestPath, defaultReceiptPath := current.MetadataPaths(wd)
	planPath := architectureV2MetadataPath(wd, options.planPath, defaultPlanPath)
	if mode == architectureV2Generate {
		planPath, err = architectureV2CanonicalMetadataPath(wd, options.planPath, defaultPlanPath, "resolved plan")
		if err != nil {
			return err
		}
		if err := validateArchitectureV2GenerateOptions(wd, options, current.OutputRoot()); err != nil {
			return err
		}
		if _, err := authority.PersistCanonicalPlan(planPath, resolved.CanonicalPlan); err != nil {
			return fmt.Errorf("persist current canonical ResolvedPlan for generation: %w", err)
		}
	}
	execute := func(transaction *confinedfs.Transaction, outputLock *confinedfs.OutputLock) error {
		persisted, err := authority.ReadCanonicalPlan(planPath)
		if err != nil {
			var planError *generationartifact.Error
			// Compatible compiler releases pass ReadCanonicalPlan. Only an
			// unsupported compiler namespace reaches this actionable path.
			var stale *resolvedplan.CompilerVersionMismatchError
			if errors.As(err, &stale) {
				if older, comparable := stale.PlanCompilerOlder(); older && comparable {
					return actionableerror.WithDiagnostic("stored_plan_regenerate_required", err)
				}
				return actionableerror.WithDiagnostic("stored_plan_upgrade_required", err)
			}
			if errors.As(err, &planError) && planError.Code == generationartifact.ErrInvalidPlan {
				return actionableerror.WithDiagnostic("stored_plan_invalid", err)
			}
			return err
		}
		if mode != architectureV2Generate {
			// Disk usage can change merely from writing generated artifacts. Keep
			// fresh admission separate from the exact generated input identity.
			options.retainMeasuredCapacity = mode == architectureV2Remove || mode == architectureV2Verify
			stableInventory, changed, err := inventoryForGeneratedPlan(wd, rawSpec, inventory, options, persisted)
			if err != nil {
				return err
			}
			if changed {
				currentResolution, err = authority.ResolveCurrent(architecturev2.ResolveInput{StackSpec: rawSpec, Inventory: stableInventory})
				if err != nil {
					return err
				}
				resolved, err = currentResolution.Result()
				if err != nil {
					return err
				}
				// Recovery must re-resolve the same generated input identity.
				// Fresh host admission still uses the independently observed plan.
				options.inventoryData = append([]byte(nil), stableInventory...)
			}
		}
		// A Cloud member that took Home's plan update but has not applied it
		// yet removes what its last Apply runs: its spec already names the
		// updated plan, the generated plan and the Apply the previous one.
		// The removal checks Home's grant against the held admission and the
		// last Apply instead.
		memberRemoval := false
		if mode == architectureV2Remove {
			if memberRemoval, err = localevidence.IsFleetMember(wd); err != nil {
				return err
			}
		}
		currentCanonical := resolved.CanonicalPlan
		if memberRemoval {
			// The persisted plan stands for the current one only under the
			// same output root; every other execution check still runs
			// against it.
			if persisted.OutputRoot() != current.OutputRoot() {
				return fmt.Errorf("member removal: the generated plan (%s) and the updated plan (%s) use different output roots; apply the plan first", persisted.OutputRoot(), current.OutputRoot())
			}
			currentCanonical = persisted.Canonical()
		} else if err := persisted.VerifyCurrentResolution(resolved.CanonicalPlan); err != nil {
			return err
		}
		if err := persisted.VerifyCompatibility(g.versions); err != nil {
			return err
		}
		if mode == architectureV2Apply || mode == architectureV2Verify {
			if err := requireArchitectureV2MemberPlan(wd, persisted); err != nil {
				return err
			}
		}
		// Mutating modes reach execute only while the lifecycle and exact
		// output-root locks are held. Keep the caller's admitted plan identity
		// at this boundary so PLAN -> APPLY cannot mutate a newly resolved plan
		// after an orchestrator approved an older one.
		if mode == architectureV2Apply {
			if err := current.RequireReady(generationartifact.ExecutionPhaseApply); err != nil {
				return err
			}
			if err := persisted.RequireExpectedPlanHash(options.expectedPlanHash); err != nil {
				return err
			}
			if err := servicecontrol.RequireApplyStartAllowed(wd, persisted); err != nil {
				return err
			}
		}
		if mode == architectureV2Verify && strings.TrimSpace(options.expectedPlanHash) != "" {
			if err := persisted.RequireExpectedPlanHash(options.expectedPlanHash); err != nil {
				return fmt.Errorf("verify expected plan: %w", err)
			}
		}
		if mode == architectureV2Apply || mode == architectureV2Remove {
			if err := validateArchitectureV2ApplyOptions(options); err != nil {
				return err
			}
		}
		if mode == architectureV2Apply {
			now := time.Now
			if g.now != nil {
				now = g.now
			}
			// A target without an execution channel would be refused at
			// recovery preparation; refuse before any host preparation.
			bound, scope, err := architectureV2ExecutionChannelBinder(wd, options, now().UTC())
			if err != nil {
				return err
			}
			if err := persisted.RequireExecutionChannels(scope, bound); err != nil {
				return err
			}
			canonicalPlan, err := resolvedplan.DecodeCanonicalPlan(persisted.Canonical())
			if err != nil {
				return fmt.Errorf("decode verified canonical plan for external host freshness: %w", err)
			}
			if err := resolvedplan.ValidateHostConformanceReceiptsForApply(canonicalPlan, now().UTC()); err != nil {
				return err
			}
			if err := maybePrepareCloudExecutionChannelBeforeApply(options.context, wd, canonicalPlanKitSlug(canonicalPlan), architectureV2DispatchedLocalChannel(options)); err != nil {
				return err
			}
			// Admit the host before anything is mutated. This runs inside the
			// lifecycle and output locks but ahead of every executor, so a
			// device that cannot run the kit is refused while the workspace is
			// still untouched.
			if err := admitApplyHost(
				options, canonicalPlan, wd,
				persisted.ApplyRequirements(), persisted.Binding().PlanHash, now().UTC(),
			); err != nil {
				return err
			}
		}
		phase := architectureV2ReadinessPhase(mode)
		if err := persisted.RequireReady(phase); err != nil {
			return err
		}
		if storeSpec && mode == architectureV2Apply {
			if err := storeIntentServedAwayFromHome(wd, storedSpec, rawSpec); err != nil {
				return err
			}
		}
		return g.continueV2Execution(wd, mode, options, authority, currentResolution, persisted, currentCanonical, defaultManifestPath, defaultReceiptPath, transaction, outputLock)
	}
	if mode == architectureV2Generate {
		return withLifecycleMutation(wd, "generate", func() error {
			if err := execute(nil, nil); err != nil || !storeSpec || strings.TrimSpace(lifecycleJoinOperation) != "" {
				return err
			}
			return storeIntentServedAwayFromHome(wd, storedSpec, rawSpec)
		})
	}
	if mode == architectureV2Verify {
		return withLifecycleJoinIfPresent(wd, "verify", func() error {
			return withArchitectureV2ReadOnlyOutput(
				wd, current.OutputRoot(), func() error { return execute(nil, nil) },
			)
		})
	}
	if mode == architectureV2Plan {
		return withArchitectureV2ReadOnlyOutput(wd, current.OutputRoot(), func() error { return execute(nil, nil) })
	}
	operation := "apply"
	if mode == architectureV2Remove {
		operation = "remove"
	}
	return withLifecycleMutation(wd, operation, func() error {
		return withArchitectureV2OutputLock(wd, current.OutputRoot(), func(transaction *confinedfs.Transaction, outputLock *confinedfs.OutputLock) error {
			if err := architecturev2.RequireNoPendingOutputTransaction(transaction, current.OutputRoot()); err != nil {
				return err
			}
			return execute(transaction, outputLock)
		})
	})
}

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
func (g architectureV2ExecutionGate) installV2Generation(wd string, authority architectureV2ExecutionAuthority, current architecturev2.CurrentResolution, install func(architecturev2.GenerationAuthorization, architecturev2renderer.InstallOptions) error) (returnErr error) {
	workspaceRoot, err := filepath.Abs(wd)
	if err != nil {
		return fmt.Errorf("resolve architecture v2 generation workspace: %w", err)
	}
	workspaceRoot = filepath.Clean(workspaceRoot)
	authorization, err := authority.AuthorizeGeneration(architecturev2.GenerationAuthorizationInput{
		Current:       current,
		WorkspaceRoot: workspaceRoot,
		Versions:      g.versions,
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

func (g architectureV2ExecutionGate) verifyV2Generation(wd string, mode architectureV2ExecutionMode, options architectureV2ExecutionCLIOptions, authority architectureV2ExecutionAuthority, current architecturev2.CurrentResolution, persisted generationartifact.VerifiedPlan, currentCanonical []byte, defaultManifestPath, defaultReceiptPath string, transaction *confinedfs.Transaction, outputLock *confinedfs.OutputLock) (returnErr error) {
	if options.verifiedPlanSink != nil {
		if err := options.verifiedPlanSink(persisted); err != nil {
			return err
		}
	}
	manifestPath, err := architectureV2CanonicalMetadataPath(wd, options.manifestPath, defaultManifestPath, "artifact manifest")
	if err != nil {
		return err
	}
	receiptPath, err := architectureV2CanonicalMetadataPath(wd, options.receiptPath, defaultReceiptPath, "generation receipt")
	if err != nil {
		return err
	}
	manifest, err := generationartifact.ReadManifest(manifestPath)
	if err != nil {
		return err
	}
	receipt, err := generationartifact.ReadReceipt(receiptPath)
	if err != nil {
		return err
	}
	input := generationartifact.ExecutionGateInput{
		CurrentCanonical: currentCanonical,
		Plan:             persisted,
		Phase:            architectureV2ReadinessPhase(mode),
		Versions:         g.versions,
		Root:             wd,
		Manifest:         manifest,
		Receipt:          receipt,
	}
	if mode == architectureV2Plan {
		inspection, err := generationartifact.InspectExecution(input)
		if err != nil {
			return err
		}
		bound, scope, err := architectureV2ExecutionChannelBinder(wd, options, time.Now().UTC())
		if err != nil {
			return err
		}
		inspection = inspection.WithApplyBlockers(persisted.ExecutionChannelBlockers(scope, bound))
		if options.inspectionSink != nil {
			return options.inspectionSink(inspection)
		}
		return nil
	}
	if err := generationartifact.VerifyExecution(input); err != nil {
		return err
	}
	if mode == architectureV2Remove {
		return g.removeV2Workload(
			wd, options, authority, persisted, manifest, receipt, transaction,
		)
	}
	if mode == architectureV2Verify {
		if g.newVerifyAuthority == nil {
			return generationartifact.VerifierNotImplemented(persisted.Binding().Renderer)
		}
		rawVerifyAuthority, err := g.newVerifyAuthority(wd, options)
		if err != nil {
			return err
		}
		if closer, ok := rawVerifyAuthority.(interface{ Close() error }); ok {
			defer func() { _ = closer.Close() }()
		}
		verifyAuthority, ok := rawVerifyAuthority.(architectureV2ProductVerifyAuthority)
		if !ok {
			return generationartifact.VerifierNotImplemented(persisted.Binding().Renderer)
		}
		result, err := readCurrentArchitectureV2ApplyResult(wd, persisted.Binding(), func(data []byte) (architecturev2.VerifiedApplyResult, error) {
			return verifyAuthority.VerifyProductApplyResult(architecturev2.ProductApplyResultVerificationInput{
				Plan: persisted, Manifest: manifest, Receipt: receipt, Versions: g.versions, Result: data,
			})
		})
		if err != nil {
			return err
		}
		if expected := strings.TrimSpace(options.expectedPlanHash); expected != "" && result.Summary().PlanHash != expected {
			return errors.New("verify: applied result does not match expected plan hash")
		}
		verifyContext := options.context
		if verifyContext == nil {
			verifyContext = context.Background()
		}
		configuredRuntime, processRuntime, err := architectureV2ConfiguredStandardRuntimeFromInventory(options)
		if err != nil {
			return err
		}
		owner, runtime, localOwners, err := verifyArchitectureV2HostState(
			verifyContext, wd, persisted, manifest, options.verifyOffline, processRuntime, result.Summary(),
			func() (runtimeexecutor.ExecutionRequest, error) {
				custody, ok := rawVerifyAuthority.(architectureV2AppliedRuntimeCustody)
				if !ok {
					return runtimeexecutor.ExecutionRequest{}, errors.New("Architecture v2 local Verify requires applied runtime request custody")
				}
				requestDigest, digestErr := architectureV2SharedRequestDigest(result)
				if digestErr != nil {
					return runtimeexecutor.ExecutionRequest{}, digestErr
				}
				if requestDigest == "" {
					return runtimeexecutor.ExecutionRequest{}, errors.New("verified Product Apply result has no applied runtime request custody")
				}
				return custody.LoadAppliedRuntimeRequest(verifyContext, requestDigest)
			},
		)
		var appliedCustodyErr *architectureV2AppliedRequestError
		if errors.As(err, &appliedCustodyErr) {
			return appliedCustodyErr.err
		}
		verifyLocal, custodyErr := loadArchitectureV2LocalExecution(wd, time.Now())
		if custodyErr != nil {
			return localApplyCustodyError(custodyErr)
		}
		if verifyLocal.member != nil && !processRuntime && !localOwners {
			return errors.New("member Verify requires the shared Inventory execution channels the Home owner admitted")
		}
		verifyObservedAt, verifyObservationRunID := historicalRuntimeObservationIdentity(result.Summary().AppliedAt)
		observationSource, observationLive := runtimeobservation.SourceVerifiedApplyEvidence, false
		var cloudVerify *nativehost.CloudCoreVerifyObservation
		var linkVerify *nativehost.FederationLinkVerification
		if runtime != nil && runtime.cloud != nil {
			now := time.Now
			if g.now != nil {
				now = g.now
			}
			verifyObservedAt = now().UTC()
			verifyObservationRunID = runtimeObservationRunID(verifyObservedAt)
			observationSource, observationLive, cloudVerify = runtimeobservation.SourceLocalRuntime, true, runtime.cloud
			linkVerify = runtime.FederationLink
		}
		access, accessErr := readArchitectureV2AccessSummary(wd, persisted, result.Summary())
		if accessErr != nil {
			return accessErr
		}
		observations, observationErr := buildArchitectureV2RuntimeObservations(architectureV2RuntimeObservationInput{
			Plan: persisted, Access: access, Phase: runtimeobservation.PhaseVerify,
			Source: observationSource, Live: observationLive,
			ObservedAt: verifyObservedAt, RunID: verifyObservationRunID,
			Apply: result.Summary(), Outcomes: result.ObservationSummary(),
			FallbackSiteRef: verifyLocal.binding.SiteRef, FallbackNodeRef: verifyLocal.binding.NodeRef,
			FallbackChannelRef: verifyLocal.binding.ChannelRef,
			RolloutEvidence:    rolloutRecorder != nil || deployLog != nil,
			AccessEvidence:     access != nil,
			CloudVerify:        cloudVerify,
			LinkVerify:         linkVerify,
			ConfiguredRuntime:  configuredRuntime,
			Context:            verifyContext,
			HTTPProbe:          options.httpProbe,
			HTTPClient:         httpProbeClientForWorkspace(wd),
		})
		if observationErr != nil {
			return observationErr
		}
		if processRuntime && !localOwners && runtime != nil {
			runtime.ServiceCount, runtime.ProbeCount = runtimeObservationCounts(observations)
			runtime.ExecutionMode = runtimeObservationExecutionMode(observations, runtimeObservationProcessChannelRefs(configuredRuntime))
		}
		report := architectureV2VerifyReport{
			SchemaVersion: "stackkit.verify-result/v1", Offline: options.verifyOffline,
			PlanHash: persisted.Binding().PlanHash, Apply: result.Summary(),
			Owner: owner, Runtime: runtime, Observations: observations,
		}
		if err != nil {
			var drift architectureV2DriftCarrier
			if options.driftObservation && errors.As(err, &drift) {
				return &architectureV2DriftDetectedError{
					Verification: report,
					Differences: []architectureV2DriftDifference{{
						Subject: drift.DriftSubject(), Code: drift.DriftCode(),
						ProjectRef: drift.DriftProjectRef(),
					}},
				}
			}
			return err
		}
		statePlan := persisted
		if architectureV2ModernPlan(persisted) {
			// A Modern plan spans hosts; this one holds only its own roots.
			if statePlan, err = verifyLocal.scopedPlan(persisted); err != nil {
				return err
			}
		}
		openTofuState, stateErr := verifyArchitectureV2OpenTofuState(
			verifyContext, wd, statePlan, runtime, options.verifyOffline,
		)
		if stateErr != nil {
			return stateErr
		}
		report.OpenTofuState = openTofuState
		if options.verifySink != nil {
			if err := options.verifySink(report); err != nil {
				return err
			}
		}
		// Every caller gets the failure; one that shows the complete report
		// matches *architectureV2VerifyIncompleteError.
		return architectureV2ModernVerifyFailure(report)
	}
	if mode != architectureV2Apply {
		return generationartifact.ExecutorNotImplemented(persisted.Binding().Renderer)
	}
	if transaction == nil || outputLock == nil {
		return fmt.Errorf("architecture v2 Apply requires the held workspace transaction and output lock")
	}
	applyAuthority, ok := authority.(architectureV2ProductApplyAuthority)
	if !ok {
		return generationartifact.ExecutorNotImplemented(persisted.Binding().Renderer)
	}
	executionContext := options.context
	if executionContext == nil {
		executionContext = context.Background()
	}
	executionContext = applyOwnerProgressContext(executionContext)
	now := time.Now
	if g.now != nil {
		now = g.now
	}
	local, err := loadArchitectureV2LocalExecution(wd, now().UTC())
	if err != nil {
		return localApplyCustodyError(err)
	}
	scopedPersisted, err := local.scopedPlan(persisted)
	if err != nil {
		return err
	}
	// Admit the complete selected local ordinary batch before manager custody,
	// lifecycle Begin or dispatch. Children borrow this exact lease. Platform
	// owners retain their own admission, and unrelated roots are not discovered.
	roots, err := architectureV2SelectedLocalGenericApplyRoots(scopedPersisted, local.binding)
	if err != nil {
		return err
	}
	executionContext, releaseAdmission, err := opentofu.AdmitSelectedGenericOperation(executionContext, wd, roots)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, releaseAdmission()) }()
	if err := requireAppliedWorkloadManagers(wd, scopedPersisted, local.binding); err != nil {
		return err
	}
	options.executionScope = local.scope
	checkpoint, err := openApplyCheckpoint(wd, transaction, persisted.Binding().PlanHash, roots, local.binding.NodeRef)
	if err != nil {
		return err
	}
	if err := checkpoint.bindReleaseProgress(persisted); err != nil {
		return err
	}
	if checkpoint, err = checkpoint.restartIfExpired(executionContext, now().UTC()); err != nil {
		return err
	}
	executionContext = checkpoint.context(executionContext)
	applyInput := architecturev2.ProductApplyInput{
		Current: current, Workspace: transaction, OutputLock: outputLock, Versions: g.versions,
	}
	lifecycleStartedAt := now().UTC()
	var lifecycleRuns []architectureV2ApplicationLifecycleRun
	if strings.TrimSpace(lifecycleJoinOperation) == "" {
		lifecycleRuns, err = beginArchitectureV2HostApplicationLifecycles(
			wd, persisted, scopedPersisted, "install", "stackkit.apply", lifecycleStartedAt,
			holdsExclusiveApplyLocks(transaction, outputLock, persisted.OutputRoot()),
		)
		if err != nil {
			return err
		}
	}
	canonicalPlan, err := resolvedplan.DecodeCanonicalPlan(persisted.Canonical())
	if err != nil {
		return fmt.Errorf("decode verified canonical plan: %w", err)
	}
	stopProgress := startApplyProgressHeartbeat(0)
	defer stopProgress()
	if err := runtimeprofile.InvalidateRILAuthority(); err != nil {
		return fmt.Errorf("invalidate RIL applied-profile authority before Product Apply: %w", err)
	}
	var result architecturev2.VerifiedApplyResult
	if len(checkpoint.previous) > 0 {
		result, err = applyAuthority.ReconcileProductApply(executionContext, architecturev2.ProductApplyReconcileInput{Current: current, Workspace: transaction, OutputLock: outputLock, Versions: g.versions, RequestDigest: checkpoint.RequestDigest})
	} else {
		result, err = executeArchitectureV2ProductApply(
			executionContext,
			applyAuthority,
			applyInput,
			architecturev2.ResolveInput{StackSpec: options.stackSpecData, Inventory: options.inventoryData},
		)
	}
	if err != nil {
		// The durable journal knows which units ran, which failed, and which
		// were never attempted. Report that instead of one opaque error, so an
		// operator is not left guessing what is running on the host.
		ledger := reportApplyLedgerForFailure(options, persisted, err, now().UTC())
		if proofErr := checkpoint.retainFailedReleaseApply(executionContext, persisted, err, ledger); proofErr != nil {
			err = errors.Join(err, fmt.Errorf("retain failed release apply: %w", proofErr))
		}
		// A home whose core runs goes on to its Cloud server although one
		// application is unfinished: the names there must not wait for it.
		if local.member == nil && ledger != nil && ledger.Overall == applyledger.OverallCompletedDegraded {
			if namesErr := publishCloudServerNames(executionContext, wd, persisted.Canonical()); namesErr != nil {
				err = errors.Join(err, namesErr)
			}
		}
		return failArchitectureV2ApplicationLifecycles(
			wd, lifecycleRuns, "Product Apply failed before owner evidence was persisted", now().UTC(), err,
		)
	}
	persistedResult, err := persistArchitectureV2ApplyResult(transaction, result, local)
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns,
			"Product Apply completed but its owner evidence could not be persisted",
			"urn:stackkit:apply-result:"+result.ResultHash(), now().UTC(), err,
		)
	}
	access, err := buildArchitectureV2AccessSummary(persisted, result.Summary())
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Product Apply completed but its service access manifest could not be projected",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	attachAccessClientTrust(wd, access)
	attachAccessSignInSite(wd, access)
	if err := writeAccessSummary(wd, access); err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Product Apply completed but its service access manifest could not be persisted",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	defaultServicePlanPath, _, _ := persisted.MetadataPaths(wd)
	servicePlanPath := architectureV2MetadataPath(wd, options.planPath, defaultServicePlanPath)
	serviceController, err := servicecontrol.NewOSController(wd, servicePlanPath, persisted)
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Product Apply completed but service desired-state authority was unavailable",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	if err := bindAppliedCoolifySources(executionContext, wd, transaction, persisted, manifest, result, serviceController); err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(wd, lifecycleRuns, "Product Apply completed but its Coolify source binding was unavailable", persistedResult.ResultPath, now().UTC(), err)
	}
	if err := serviceController.ReconcileAfterApply(executionContext); err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Product Apply completed but durable service desired state could not be reconciled",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	localBinding := local.binding
	configuredRuntime, _, err := architectureV2ConfiguredStandardRuntimeFromInventory(options)
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Product Apply completed but its configured runtime could not be projected",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	observations, err := buildArchitectureV2RuntimeObservations(architectureV2RuntimeObservationInput{
		Plan: persisted, Access: access, Phase: runtimeobservation.PhaseApply,
		Source: runtimeobservation.SourceLocalRuntime, Live: true, ObservedAt: result.Summary().AppliedAt,
		RunID: runtimeObservationRunID(result.Summary().AppliedAt), Apply: result.Summary(),
		Outcomes:        result.ObservationSummary(),
		FallbackSiteRef: localBinding.SiteRef, FallbackNodeRef: localBinding.NodeRef,
		FallbackChannelRef: localBinding.ChannelRef,
		RolloutEvidence:    rolloutRecorder != nil || deployLog != nil,
		AccessEvidence:     true,
		ProcessChannelRefs: runtimeObservationProcessChannelRefs(configuredRuntime),
		ConfiguredRuntime:  configuredRuntime,
	})
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Product Apply completed but its versioned runtime observation could not be projected",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	defaultPlanPath, _, _ := persisted.MetadataPaths(wd)
	planPath := architectureV2MetadataPath(wd, options.planPath, defaultPlanPath)
	planRef, err := architectureV2WorkspaceEvidenceRef(wd, planPath)
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Product Apply evidence is outside owner workspace custody",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	generationReceiptRef, err := architectureV2WorkspaceEvidenceRef(wd, receiptPath)
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Generation receipt evidence is outside owner workspace custody",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	generationReceiptHash, err := receipt.Hash()
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Generation receipt evidence could not be content-addressed",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	if err := succeedArchitectureV2ApplicationLifecycles(
		wd,
		lifecycleRuns,
		[]applicationlifecycle.Evidence{
			{Kind: "resolved-plan", Ref: planRef, Digest: persisted.Binding().PlanHash},
			{Kind: "generation-receipt", Ref: generationReceiptRef, Digest: generationReceiptHash},
			{Kind: "apply-result", Ref: persistedResult.ResultPath, Digest: result.ResultHash()},
			{
				Kind: "owner-observation", Ref: persistedResult.OwnerReceiptPath,
				Digest: persistedResult.OwnerReceiptDigest,
			},
		},
		now().UTC(),
	); err != nil {
		return err
	}
	rolloutEvent("architecture_v2.apply", "succeeded", "native Architecture v2 Apply result persisted", map[string]string{
		"result_hash": result.ResultHash(), "result_path": persistedResult.ResultPath,
	})
	ledger := scopeApplyLedger(options, applyledger.Applied(persisted.ApplyRequirements(), persisted.Binding().PlanHash, result.Summary().AppliedAt))
	persistApplyLedger(ledger)
	if local.member == nil && planServesAwayFromHome(persisted.Canonical()) {
		if err := identity.RecordHomeServedAway(wd, now()); err != nil {
			printWarning("The Hub cannot tell that the applications now open away from home too: %v", err)
		}
	}
	if local.member == nil {
		if err := publishCloudServerNames(executionContext, wd, persisted.Canonical()); err != nil {
			return err
		}
	}
	receiptKind := "owner-apply-result-receipt"
	if local.member != nil {
		receiptKind = "member-apply-result-receipt"
	}
	applyOutput := architectureV2ApplyCommandResult{
		SchemaVersion: "stackkit.apply-result/v2", Status: string(ledger.Overall), Apply: result.Summary(), Observations: observations,
		EvidenceLinks: []runtimeobservation.EvidenceLink{
			{Kind: "apply-result", Ref: persistedResult.ResultPath, Digest: result.ResultHash()},
			{Kind: receiptKind, Ref: persistedResult.OwnerReceiptPath, Digest: persistedResult.OwnerReceiptDigest},
		},
		Outcomes:       &ledger,
		ExecutionScope: local.scope,
	}
	if runtimeprofile.RILCanonicalWorkspace(wd) {
		if err := g.publishRILAppliedProfile(wd, options, canonicalPlan, persisted, manifest, receipt, result, persistedResult, planPath, manifestPath, receiptPath); err != nil {
			return fmt.Errorf("publish RIL applied-profile authority: %w", err)
		}
	}
	if options.applySink != nil {
		applyOutput.Checkpoint = checkpoint.resumeReport()
		if err := options.applySink(applyOutput); err != nil {
			return err
		}
		return checkpoint.finish(options.afterApply)
	}
	printSuccess("Architecture v2 Apply completed: %s", result.ResultHash())
	if access.SecondDevice != nil {
		fmt.Printf("Second device (same home network): %s\nOpen this setup page first; it needs no DNS or CA setup. Follow its device-specific DNS and certificate steps. Compare Owner CA %s before approving trust.\n", access.SecondDevice.SetupURL, access.ClientTrust.CAFingerprint)
		fmt.Printf("Linux adapter SHA-256 (compare the downloaded file before sudo): %s\n", access.ClientTrust.LinuxProfileSHA256)
	}
	if access.ClientTrust != nil && access.ClientTrust.LinuxProfilePath != "" {
		fmt.Printf("Client trust: copy %s to a Linux NetworkManager client, review CA %s, then run sudo sh enroll-linux.sh --approve.\n", filepath.Join(wd, access.ClientTrust.LinuxProfilePath), access.ClientTrust.CAFingerprint)
	}
	if local.member != nil {
		printArchitectureV2MemberSignIn(wd, local.member.Custody)
	} else {
		printStackKitsMCPAccess(wd, access)
	}
	return checkpoint.finish(options.afterApply)
}

// printStackKitsMCPAccess tells the owner where the Core's MCP endpoint and
// its apply-minted token are. It prints the token's location, never its value.
func printStackKitsMCPAccess(wd string, access *accessSummary) {
	tokenPath, err := localevidence.StackKitServerMCPTokenPath(wd)
	if err != nil {
		return
	}
	if _, err := os.Stat(tokenPath); err != nil {
		return
	}
	endpoint := "POST /mcp on the base host"
	if access != nil && strings.TrimSpace(access.HubURL) != "" {
		endpoint = strings.TrimRight(access.HubURL, "/") + "/mcp"
	}
	printInfo("StackKits MCP: %s (send the token from %s as 'Authorization: Bearer <token>')", endpoint, tokenPath)
}

func (g architectureV2ExecutionGate) removeV2Workload(
	wd string,
	options architectureV2ExecutionCLIOptions,
	authority architectureV2ExecutionAuthority,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	receipt generationartifact.GenerationReceipt,
	transaction *confinedfs.Transaction,
) error {
	workloadRef := strings.TrimSpace(options.workloadRef)
	if transaction == nil {
		return errors.New("architecture v2 workload removal requires the held lifecycle transaction")
	}
	verifyAuthority, ok := authority.(architectureV2ProductVerifyAuthority)
	if !ok {
		return errors.New("architecture v2 workload removal requires Product Apply verification authority")
	}
	applied, err := readCurrentArchitectureV2ApplyResult(
		wd,
		plan.Binding(),
		func(data []byte) (architecturev2.VerifiedApplyResult, error) {
			return verifyAuthority.VerifyProductApplyResult(architecturev2.ProductApplyResultVerificationInput{
				Plan: plan, Manifest: manifest, Receipt: receipt, Versions: g.versions, Result: data,
			})
		},
	)
	if err != nil {
		if workloadRef != "" {
			return fmt.Errorf("verify current Product Apply before workload removal: %w", err)
		}
		return removeLabeledDockerResources(wd, options.context, err)
	}
	if workloadRef != "" {
		now := time.Now
		if g.now != nil {
			now = g.now
		}
		member, err := verifyMemberRemovalGrant(wd, options, applied.Summary().AppliedAt, now().UTC())
		if err != nil {
			return err
		}
		options.memberGranted = member
	}
	if len(options.workloadRefs) > 0 {
		prepared := make([]preparedArchitectureV2WorkloadRemoval, 0, len(options.workloadRefs))
		for _, ref := range options.workloadRefs {
			one := options
			one.workloadRef, one.workloadRefs = ref, nil
			ready, err := g.prepareAppliedV2WorkloadRemoval(wd, one, authority, plan, applied)
			if err != nil {
				return fmt.Errorf("preflight selected use-case workload %s before any removal: %w", ref, err)
			}
			prepared = append(prepared, ready)
		}
		for index, ref := range options.workloadRefs {
			one := options
			one.workloadRef, one.workloadRefs = ref, nil
			ready := prepared[index]
			if err := g.executeNativeWorkloadRemoval(wd, one, plan, transaction, ready.rootRequest, ready.placement, ready.configured); err != nil {
				return fmt.Errorf("remove selected use-case workload %s: %w", ref, err)
			}
		}
		return nil
	}
	if workloadRef == "" {
		if options.removalJSON || options.removalEvidenceJSON {
			return errors.New("architecture v2 whole-deployment remove cannot emit --json or --terminal-evidence-json; pass --workload for one result")
		}
		refs := orderedRemovalWorkloadRefs(applied.Summary().AppliedWorkloads)
		if len(refs) == 0 {
			return removeLabeledDockerResources(wd, options.context, errors.New("applied result has no workloads"))
		}
		for _, ref := range refs {
			one := options
			one.workloadRef = ref
			printInfo("Removing workload %s", ref)
			if removeErr := g.removeOneAppliedV2Workload(wd, one, authority, plan, transaction, applied); removeErr != nil {
				return fmt.Errorf("remove workload %s: %w", ref, removeErr)
			}
		}
		return nil
	}
	return g.removeOneAppliedV2Workload(wd, options, authority, plan, transaction, applied)
}

func removeLabeledDockerResources(wd string, ctx context.Context, reason error) error {
	printWarning("No verified Product Apply evidence in %s (%v); removing Docker resources labeled by StackKits", wd, reason)
	if ctx == nil {
		ctx = context.Background()
	}
	if err := dockerFallbackCleanup(ctx, false, false); err != nil {
		return fmt.Errorf("remove labeled Docker resources: %w", err)
	}
	cleanupFiles(wd, false)
	removeCoreMCPCredentials(wd)
	printSuccess("Removed labeled Docker resources in %s", wd)
	return nil
}

func orderedRemovalWorkloadRefs(workloads []architecturev2.AppliedWorkloadIdentity) []string {
	seen := map[string]bool{}
	refs := make([]string, 0, len(workloads))
	for i := len(workloads) - 1; i >= 0; i-- {
		ref := strings.TrimSpace(workloads[i].WorkloadRef)
		if ref == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		refs = append(refs, ref)
	}
	return refs
}

func (g architectureV2ExecutionGate) removeOneAppliedV2Workload(
	wd string,
	options architectureV2ExecutionCLIOptions,
	authority architectureV2ExecutionAuthority,
	plan generationartifact.VerifiedPlan,
	transaction *confinedfs.Transaction,
	applied architecturev2.VerifiedApplyResult,
) error {
	ready, err := g.prepareAppliedV2WorkloadRemoval(wd, options, authority, plan, applied)
	if errors.Is(err, errNoLocalWorkloadPlacement) {
		if absent, absentErr := reportMemberWorkloadAbsent(wd, options); absent || absentErr != nil {
			return absentErr
		}
	}
	if err != nil {
		return err
	}
	return g.executeNativeWorkloadRemoval(wd, options, plan, transaction, ready.rootRequest, ready.placement, ready.configured)
}

type preparedArchitectureV2WorkloadRemoval struct {
	rootRequest runtimeexecutor.ExecutionRequest
	placement   workloadremoval.AppliedPlacement
	configured  *architectureV2ConfiguredStandardRuntime
}

func (g architectureV2ExecutionGate) prepareAppliedV2WorkloadRemoval(wd string, options architectureV2ExecutionCLIOptions, authority architectureV2ExecutionAuthority, plan generationartifact.VerifiedPlan, applied architecturev2.VerifiedApplyResult) (preparedArchitectureV2WorkloadRemoval, error) {
	var ready preparedArchitectureV2WorkloadRemoval
	workloadRef := strings.TrimSpace(options.workloadRef)
	if workloadRef == "" {
		return ready, errors.New("architecture v2 remove requires one exact ResolvedPlan workload ref")
	}
	sharedRequestDigest, err := architectureV2SharedRequestDigest(applied)
	if err != nil {
		return ready, err
	}
	if sharedRequestDigest == "" {
		return ready, errors.New("current Product Apply result has no sealed runtime request custody")
	}
	custody, ok := authority.(architectureV2AppliedRuntimeCustody)
	if !ok {
		return ready, errors.New("architecture v2 workload removal requires applied runtime request custody")
	}
	ctx := options.context
	if ctx == nil {
		ctx = context.Background()
	}
	rootRequest, err := custody.LoadAppliedRuntimeRequest(ctx, sharedRequestDigest)
	if err != nil {
		return ready, err
	}
	configured, _, err := architectureV2ConfiguredStandardRuntimeFromInventory(options)
	if err != nil {
		return ready, err
	}
	var placement workloadremoval.AppliedPlacement
	if workloadRef == "marketplace" {
		placement, err = appliedMarketplaceRemovalPlacement(applied, rootRequest, options)
	} else {
		placement, err = appliedWorkloadRemovalPlacement(applied, rootRequest.RequestDigest, workloadRef, options)
	}
	if err != nil {
		return ready, err
	}
	if _, err := validateNativeWorkloadRemovalTarget(wd, options, plan, rootRequest, placement, configured); err != nil {
		return ready, err
	}
	return preparedArchitectureV2WorkloadRemoval{rootRequest: rootRequest, placement: placement, configured: configured}, nil
}

type architectureV2WorkloadRemovalKind string

const (
	architectureV2WorkloadRemovalStandaloneCompose architectureV2WorkloadRemovalKind = "standalone-compose"
	architectureV2WorkloadRemovalMarketplace       architectureV2WorkloadRemovalKind = "marketplace"
	architectureV2WorkloadRemovalBasementCore      architectureV2WorkloadRemovalKind = "basement-core"
	architectureV2WorkloadRemovalCoolify           architectureV2WorkloadRemovalKind = "coolify"
)

func (g architectureV2ExecutionGate) executeNativeWorkloadRemoval(
	wd string,
	options architectureV2ExecutionCLIOptions,
	plan generationartifact.VerifiedPlan,
	transaction *confinedfs.Transaction,
	rootRequest runtimeexecutor.ExecutionRequest,
	placement workloadremoval.AppliedPlacement,
	configured *architectureV2ConfiguredStandardRuntime,
) error {
	removalKind, err := validateNativeWorkloadRemovalTarget(wd, options, plan, rootRequest, placement, configured)
	if err != nil {
		return err
	}
	return g.executeValidatedNativeWorkloadRemoval(wd, options, plan, transaction, rootRequest, placement, removalKind)
}

func validateNativeWorkloadRemovalTarget(wd string, options architectureV2ExecutionCLIOptions, plan generationartifact.VerifiedPlan, rootRequest runtimeexecutor.ExecutionRequest, placement workloadremoval.AppliedPlacement, configured *architectureV2ConfiguredStandardRuntime) (architectureV2WorkloadRemovalKind, error) {
	selected, err := workloadremoval.SelectAppliedWorkloadPlacement(rootRequest, placement)
	if err != nil {
		return "", err
	}
	target := selected.RuntimeTargets[0]
	if err := requireArchitectureV2RemovalCapability(plan, target); err != nil {
		return "", err
	}
	// The channel this process owns (--local-* or a member's custody binding)
	// is removed here, as Apply runs it here.
	ownChannel := target.ExecutionChannelRef != "" && target.ExecutionChannelRef == strings.TrimSpace(options.localChannelRef) &&
		len(target.SiteRefs) == 1 && target.SiteRefs[0] == strings.TrimSpace(options.localSiteRef) &&
		len(target.NodeRefs) == 1 && target.NodeRefs[0] == strings.TrimSpace(options.localNodeRef)
	processChannel := architectureV2TargetUsesProcessChannel(target, configured) && !ownChannel
	removalKind, err := architectureV2WorkloadRemovalDispatch(target, processChannel)
	if err != nil {
		if options.dataDisposition == workloadremoval.DataDispositionDelete {
			return "", fmt.Errorf("--delete-data requires canonical native workload removal: %w", err)
		}
		return "", err
	}
	binding, err := nativeRemovalLocalBinding(wd)
	if err != nil {
		return "", fmt.Errorf("load native removal owner placement: %w", err)
	}
	if len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 ||
		target.SiteRefs[0] != binding.SiteRef || target.NodeRefs[0] != binding.NodeRef ||
		target.ExecutionChannelRef != binding.ChannelRef {
		return "", errors.New("native removal target differs from this workspace's local owner placement")
	}
	return removalKind, nil
}

func (g architectureV2ExecutionGate) executeValidatedNativeWorkloadRemoval(wd string, options architectureV2ExecutionCLIOptions, plan generationartifact.VerifiedPlan, transaction *confinedfs.Transaction, rootRequest runtimeexecutor.ExecutionRequest, placement workloadremoval.AppliedPlacement, removalKind architectureV2WorkloadRemovalKind) error {
	disposition := strings.TrimSpace(options.dataDisposition)
	if disposition == "" {
		disposition = workloadremoval.DataDispositionRetain
	}
	now := time.Now
	if g.now != nil {
		now = g.now
	}
	requestedAt := now().UTC()
	validUntil := requestedAt.Add(5 * time.Minute)
	authorizationBytes, err := workloadremoval.AuthorizationBytesForPlacement(rootRequest, placement, disposition, requestedAt, validUntil)
	if err != nil {
		return err
	}
	member, err := localevidence.IsFleetMember(wd)
	if err != nil {
		return err
	}
	if member && !options.memberGranted {
		return fleetmember.ErrWorkloadRemovalRequired
	}
	if member && removalKind != architectureV2WorkloadRemovalStandaloneCompose && removalKind != architectureV2WorkloadRemovalBasementCore {
		return fmt.Errorf("a Cloud member removes standalone Compose applications and its own core only, not a %s workload", removalKind)
	}
	if !member && options.homeGrantPath != "" {
		return errors.New("--home-authorization is for a Cloud member; this workspace holds its own Owner custody")
	}
	signature, err := localevidence.SignLocalLifecycleMutation(wd, authorizationBytes)
	if err != nil {
		return fmt.Errorf("sign workload-removal Owner authorization: %w", err)
	}
	if err := localevidence.VerifyLocalLifecycleMutation(wd, authorizationBytes, signature); err != nil {
		return fmt.Errorf("verify workload-removal Owner authorization: %w", err)
	}
	request, err := workloadremoval.SealRequestForPlacement(
		rootRequest, placement, disposition, requestedAt, validUntil,
		workloadremoval.OwnerAuthorization{
			OwnerRef: signature.OwnerRef, KeyID: signature.KeyID, Value: signature.Value,
		},
	)
	if err != nil {
		return err
	}
	// The kit-core workload is not an application: the plan carries no
	// application lifecycle for it, and its removal is idempotent and
	// re-entrant, so a retry needs no recovery record.
	var lifecycleRuns []architectureV2ApplicationLifecycleRun
	resumed := false
	if removalKind != architectureV2WorkloadRemovalBasementCore {
		lifecycleRuns, resumed, err = beginOrResumeArchitectureV2Removal(wd, plan, request.WorkloadRef, requestedAt)
		if err != nil {
			return err
		}
	}
	ctx := options.context
	if ctx == nil {
		ctx = context.Background()
	}
	remove := g.removeCompose
	if remove == nil {
		remove = nativehost.RemoveStandaloneComposeWorkload
	}
	if removalKind == architectureV2WorkloadRemovalMarketplace {
		remove = g.removeMarketplace
		if remove == nil {
			remove = nativehost.RemoveMarketplaceWorkload
		}
	}
	if removalKind == architectureV2WorkloadRemovalCoolify {
		remove = nativehost.RemoveCoolifyWorkload
	}
	if removalKind == architectureV2WorkloadRemovalBasementCore {
		remove = g.removeCore
		if remove == nil {
			remove = removeBasementCoreWorkload
		}
	}
	result, err := remove(ctx, wd, request)
	if err != nil {
		var progress *nativehost.RemovalProgressError
		if resumed || (errors.As(err, &progress) && progress.Progressed) {
			return requireArchitectureV2ApplicationLifecycleRecovery(
				wd, lifecycleRuns,
				"workload removal mutated runtime state but did not finish",
				"urn:stackkit:removal-progress:"+request.RequestDigest, now().UTC(), err,
			)
		}
		return failArchitectureV2ApplicationLifecycles(
			wd, lifecycleRuns, "workload removal failed before owner evidence was persisted", now().UTC(), err,
		)
	}
	evidence, err := workloadremoval.NewEvidence(request, result)
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns,
			"workload removal completed but its terminal evidence was invalid",
			"urn:stackkit:removal-result:"+result.ResultDigest, now().UTC(), err,
		)
	}
	requestPath, resultPath, evidencePath, err := persistArchitectureV2Removal(transaction, request, result, evidence)
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns,
			"workload removal completed but its owner evidence could not be persisted",
			"urn:stackkit:removal-result:"+result.ResultDigest, now().UTC(), err,
		)
	}
	if err := succeedArchitectureV2ApplicationLifecycles(
		wd,
		lifecycleRuns,
		[]applicationlifecycle.Evidence{{
			Kind: "removal-result", Ref: resultPath, Digest: result.ResultDigest,
		}},
		now().UTC(),
	); err != nil {
		return err
	}
	if options.removalEvidenceSink != nil {
		if err := options.removalEvidenceSink(evidence); err != nil {
			return err
		}
	} else if options.removalSink != nil {
		if err := options.removalSink(result); err != nil {
			return err
		}
	} else if options.removalEvidenceJSON {
		canonical, _ := evidence.Canonical()
		if _, err := os.Stdout.Write(canonical); err != nil {
			return err
		}
	} else if options.removalJSON {
		canonical, _ := result.Canonical()
		fmt.Fprintln(os.Stdout, string(canonical))
	} else {
		printSuccess("Architecture v2 workload %s removed (%s): %s", request.WorkloadRef, request.DataDisposition, result.ResultDigest)
	}
	rolloutEvent("architecture_v2.remove", "succeeded", "native Architecture v2 workload removal result persisted", map[string]string{
		"workload_ref": request.WorkloadRef, "request_path": requestPath, "result_path": resultPath,
		"evidence_path": evidencePath,
		"result_hash":   result.ResultDigest,
	})
	return nil
}

// removeBasementCoreWorkload routes the applied Basement or Cloud core to the owner of its unit:
// the native Compose project, or the OpenTofu or Terramate root that wraps it.
func removeBasementCoreWorkload(ctx context.Context, workspace string, request workloadremoval.Request) (workloadremoval.Result, error) {
	if len(request.Applied.RuntimeTargets) == 1 {
		switch request.Applied.RuntimeTargets[0].UnitRef {
		case opentofu.UnitRef, opentofu.TerramateUnitRef:
			return opentofu.RemoveBasementCoreWorkload(ctx, workspace, request)
		}
	}
	return nativehost.RemoveBasementCoreWorkload(ctx, workspace, request)
}

func architectureV2TargetUsesProcessChannel(target runtimeexecutor.RuntimeTarget, configured *architectureV2ConfiguredStandardRuntime) bool {
	if configured == nil || target.ExecutionChannelRef == "" || len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 {
		return false
	}
	for _, binding := range configured.bindings {
		if binding.ChannelRef == target.ExecutionChannelRef && binding.SiteRef == target.SiteRefs[0] && binding.NodeRef == target.NodeRefs[0] {
			return true
		}
	}
	return false
}

func architectureV2WorkloadRemovalDispatch(
	target runtimeexecutor.RuntimeTarget,
	processChannel bool,
) (architectureV2WorkloadRemovalKind, error) {
	adapterID, moduleRef := "", ""
	if target.RuntimeAdapter != nil {
		adapterID = target.RuntimeAdapter.ID
		moduleRef = target.RuntimeAdapter.ModuleRef
	}
	if processChannel {
		if adapterID == "" {
			adapterID = target.ExecutionChannelRef
		}
		return "", fmt.Errorf("applied execution channel %q does not admit data-disposition-aware workload removal; keep or delete was not sent", adapterID)
	}
	if adapterID == "standalone-compose" && moduleRef == "stackkits-standalone-compose-runtime" {
		return architectureV2WorkloadRemovalStandaloneCompose, nil
	}
	if adapterID == "coolify" && moduleRef == "stackkits-coolify-runtime" {
		return architectureV2WorkloadRemovalCoolify, nil
	}
	if architectureV2MarketplaceRemovalTarget(target) {
		return architectureV2WorkloadRemovalMarketplace, nil
	}
	if _, ok := nativehost.BasementCoreRemovalUnit(target); ok {
		return architectureV2WorkloadRemovalBasementCore, nil
	}
	if adapterID != "" {
		return "", fmt.Errorf("applied runtime owner %q does not admit data-disposition-aware workload removal; keep or delete was not sent", adapterID)
	}
	return "", errors.New("applied workload has no local standalone Compose removal owner")
}

func appliedWorkloadRemovalPlacement(applied architecturev2.VerifiedApplyResult, appliedRequestDigest, workloadRef string, options architectureV2ExecutionCLIOptions) (workloadremoval.AppliedPlacement, error) {
	summary := applied.Summary()
	if summary.AppliedRequestDigest != appliedRequestDigest {
		return workloadremoval.AppliedPlacement{}, errors.New("verified Apply result does not match runtime request custody")
	}
	candidate := workloadremoval.AppliedPlacement{
		AppliedRequestDigest: appliedRequestDigest, WorkloadRef: workloadRef,
		SiteRef: strings.TrimSpace(options.localSiteRef), NodeRef: strings.TrimSpace(options.localNodeRef),
		ExecutionChannelRef: strings.TrimSpace(options.localChannelRef),
	}
	if candidate.SiteRef == "" || candidate.NodeRef == "" || candidate.ExecutionChannelRef == "" {
		return workloadremoval.AppliedPlacement{}, errors.New("workload removal requires one explicit local Site, node, and execution channel")
	}
	matches := 0
	for _, workload := range summary.AppliedWorkloads {
		if workload.WorkloadRef != workloadRef {
			continue
		}
		for _, placement := range workload.Placements {
			// A node this process applied locally has no external host binding, so
			// its Apply result records no execution channel. The explicit local
			// channel then stands in for it, and executeNativeWorkloadRemoval
			// still requires it to equal this workspace's Owner binding before
			// any signature or effect.
			if placement.SiteRef == candidate.SiteRef && placement.NodeRef == candidate.NodeRef &&
				(placement.ExecutionChannelRef == candidate.ExecutionChannelRef || placement.ExecutionChannelRef == "") {
				candidate.RequirementID, candidate.InstanceRef = workload.RequirementID, workload.InstanceRef
				matches++
			}
		}
	}
	if matches == 0 {
		return workloadremoval.AppliedPlacement{}, noLocalWorkloadPlacement{fmt.Sprintf("applied workload %q has 0 exact local placements; one is required", workloadRef)}
	}
	if matches != 1 {
		return workloadremoval.AppliedPlacement{}, fmt.Errorf("applied workload %q has %d exact local placements; one is required", workloadRef, matches)
	}
	return candidate, nil
}

func architectureV2SharedRequestDigest(result architecturev2.VerifiedApplyResult) (string, error) {
	canonical, err := result.Canonical()
	if err != nil {
		return "", err
	}
	var envelope struct {
		SharedRequestDigest string `json:"sharedRequestDigest"`
	}
	if err := json.Unmarshal(canonical, &envelope); err != nil {
		return "", fmt.Errorf("decode verified Product Apply request custody: %w", err)
	}
	return strings.TrimSpace(envelope.SharedRequestDigest), nil
}

func persistArchitectureV2Removal(
	transaction *confinedfs.Transaction,
	request workloadremoval.Request,
	result workloadremoval.Result,
	evidence workloadremoval.Evidence,
) (string, string, string, error) {
	requestCanonical, err := request.Canonical()
	if err != nil {
		return "", "", "", err
	}
	resultCanonical, err := result.Canonical()
	if err != nil {
		return "", "", "", err
	}
	evidenceCanonical, err := evidence.Canonical()
	if err != nil {
		return "", "", "", err
	}
	requestPath := filepath.ToSlash(filepath.Join(
		".stackkit", "evidence", "removal", "requests",
		strings.TrimPrefix(request.RequestDigest, "sha256:")+".json",
	))
	resultPath := filepath.ToSlash(filepath.Join(
		".stackkit", "evidence", "removal", "results",
		strings.TrimPrefix(result.ResultDigest, "sha256:")+".json",
	))
	evidencePath := filepath.ToSlash(filepath.Join(
		".stackkit", "evidence", "removal", "terminal",
		strings.TrimPrefix(evidence.EvidenceDigest, "sha256:")+".json",
	))
	for path, data := range map[string][]byte{requestPath: requestCanonical, resultPath: resultCanonical, evidencePath: evidenceCanonical} {
		if err := transaction.MkdirAll(filepath.ToSlash(filepath.Dir(path)), 0o700); err != nil {
			return "", "", "", fmt.Errorf("create workload-removal evidence directory: %w", err)
		}
		if err := transaction.WriteFileExclusive(path, data, 0o600); err != nil {
			existing, info, readErr := transaction.ReadStable(path)
			if readErr != nil || !info.Mode().IsRegular() || !bytes.Equal(existing, data) {
				return "", "", "", fmt.Errorf("persist content-addressed workload-removal evidence: %w", err)
			}
		}
	}
	return filepath.ToSlash(requestPath), filepath.ToSlash(resultPath), filepath.ToSlash(evidencePath), nil
}

func executeArchitectureV2ProductApply(
	ctx context.Context,
	authority architectureV2ProductApplyAuthority,
	input architecturev2.ProductApplyInput,
	resolveInput architecturev2.ResolveInput,
) (architecturev2.VerifiedApplyResult, error) {
	result, err := authority.ExecuteProductApply(ctx, input)
	if err == nil {
		return result, nil
	}
	var reconcile *architecturev2.ProductApplyReconcileRequiredError
	if !errors.As(err, &reconcile) || reconcile.RequestDigest() == "" {
		return architecturev2.VerifiedApplyResult{}, err
	}
	return reconcileArchitectureV2ProductApply(ctx, authority, input, resolveInput, reconcile.RequestDigest(), err)
}

func reconcileArchitectureV2ProductApply(
	ctx context.Context,
	authority architectureV2ProductApplyAuthority,
	input architecturev2.ProductApplyInput,
	resolveInput architecturev2.ResolveInput,
	requestDigest string,
	primaryErr error,
) (architecturev2.VerifiedApplyResult, error) {
	freshCurrent, err := authority.ResolveCurrent(resolveInput)
	if err != nil {
		return architecturev2.VerifiedApplyResult{}, errors.Join(primaryErr, fmt.Errorf("refresh current resolution for Product Apply reconciliation: %w", err))
	}
	result, err := authority.ReconcileProductApply(ctx, architecturev2.ProductApplyReconcileInput{
		Current:       freshCurrent,
		Workspace:     input.Workspace,
		OutputLock:    input.OutputLock,
		Versions:      input.Versions,
		RequestDigest: requestDigest,
	})
	if err != nil {
		return architecturev2.VerifiedApplyResult{}, errors.Join(primaryErr, err)
	}
	return result, nil
}

type architectureV2PersistedApplyResult struct {
	ResultPath         string
	OwnerReceiptPath   string
	OwnerReceiptDigest string
}

func persistArchitectureV2ApplyResult(
	transaction *confinedfs.Transaction,
	result architecturev2.VerifiedApplyResult,
	local architectureV2LocalExecution,
) (architectureV2PersistedApplyResult, error) {
	canonical, err := result.Canonical()
	if err != nil {
		return architectureV2PersistedApplyResult{}, err
	}
	hash := strings.TrimPrefix(result.ResultHash(), "sha256:")
	if len(hash) != 64 {
		return architectureV2PersistedApplyResult{}, fmt.Errorf("persist Architecture v2 Apply result: invalid result hash")
	}
	directory := path.Join(architectureV2ApplyEvidenceRoot, "results")
	if err := transaction.MkdirAll(directory, 0o700); err != nil {
		return architectureV2PersistedApplyResult{}, fmt.Errorf("create Architecture v2 Apply result directory: %w", err)
	}
	resultPath := path.Join(directory, hash+".json")
	if err := transaction.WriteFileExclusive(resultPath, canonical, 0o600); err != nil {
		existing, info, readErr := transaction.ReadStable(resultPath)
		if readErr != nil || !info.Mode().IsRegular() || !bytes.Equal(existing, canonical) {
			return architectureV2PersistedApplyResult{}, fmt.Errorf("persist content-addressed Architecture v2 Apply result: %w", err)
		}
	}
	var canonicalReceipt []byte
	if local.member != nil {
		canonicalReceipt, err = newMemberApplyResultReceipt(local.member.Key, canonical, result.ResultHash())
	} else {
		_, canonicalReceipt, err = newOwnerApplyResultReceipt(transaction.Name(), result)
	}
	if err != nil {
		return architectureV2PersistedApplyResult{}, err
	}
	receiptDirectory := path.Join(architectureV2ApplyEvidenceRoot, "receipts")
	if err := transaction.MkdirAll(receiptDirectory, 0o700); err != nil {
		return architectureV2PersistedApplyResult{}, fmt.Errorf("create owner-signed Architecture v2 Apply result receipt directory: %w", err)
	}
	receiptPath := path.Join(receiptDirectory, hash+".json")
	if err := transaction.WriteFileExclusive(receiptPath, canonicalReceipt, 0o600); err != nil {
		existing, info, readErr := transaction.ReadStable(receiptPath)
		if readErr != nil || !info.Mode().IsRegular() || !bytes.Equal(existing, canonicalReceipt) {
			return architectureV2PersistedApplyResult{}, fmt.Errorf("persist owner-signed Architecture v2 Apply result receipt: %w", err)
		}
	}
	return architectureV2PersistedApplyResult{
		ResultPath: resultPath, OwnerReceiptPath: receiptPath,
		OwnerReceiptDigest: architectureV2ApplicationLifecycleDigest(canonicalReceipt),
	}, nil
}

func validateArchitectureV2ApplyOptions(options architectureV2ExecutionCLIOptions) error {
	if strings.TrimSpace(options.legacyPlanFile) != "" {
		return fmt.Errorf("architecture v2 apply does not accept an OpenTofu plan file; execution is owned by the canonical ResolvedPlan and runtime registry")
	}
	return nil
}

func architectureV2MetadataPath(wd, explicit, derived string) string {
	if strings.TrimSpace(explicit) == "" {
		return filepath.Clean(derived)
	}
	return resolvePathFromWorkDir(wd, explicit)
}

func architectureV2CanonicalMetadataPath(wd, explicit, derived, label string) (string, error) {
	canonical := filepath.Clean(derived)
	if strings.TrimSpace(explicit) == "" {
		return canonical, nil
	}
	requested := filepath.Clean(resolvePathFromWorkDir(wd, explicit))
	canonicalAbsolute, err := filepath.Abs(canonical)
	if err != nil {
		return "", fmt.Errorf("resolve canonical architecture v2 %s path %s: %w", label, canonical, err)
	}
	requestedAbsolute, err := filepath.Abs(requested)
	if err != nil {
		return "", fmt.Errorf("resolve requested architecture v2 %s path %s: %w", label, requested, err)
	}
	pathsEqual := canonicalAbsolute == requestedAbsolute
	if runtime.GOOS == "windows" {
		pathsEqual = strings.EqualFold(canonicalAbsolute, requestedAbsolute)
	}
	if !pathsEqual {
		return "", fmt.Errorf("architecture v2 %s override must resolve to canonical governed path %s", label, canonical)
	}
	return canonical, nil
}

func claimsNonLegacyAPIVersion(data []byte) bool {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return false
	}
	mapping := root.Content[0]
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value != "apiVersion" || mapping.Content[index+1].Kind != yaml.ScalarNode {
			continue
		}
		value := strings.TrimSpace(mapping.Content[index+1].Value)
		if value != "" && value != stackspecmigration.APIVersionV1 {
			return true
		}
	}
	return false
}

// canonicalPlanKitSlug reports the kit a verified plan is bound to.
func canonicalPlanKitSlug(plan resolvedplan.ResolvedPlan) string {
	kit, ok := map[string]any(plan)["kit"].(map[string]any)
	if !ok {
		return ""
	}
	slug, _ := kit["slug"].(string)
	return slug
}

func maybePrepareCloudExecutionChannelBeforeApply(ctx context.Context, workspace, kitSlug string, dispatched bool) error {
	if kitSlug != "cloud-kit" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return nativehost.PrepareCloudExecutionChannel(ctx, workspace, dispatched)
}

// architectureV2DispatchedLocalChannel reports whether this Apply arrives
// through an Inventory-declared standard execution channel for the local
// node: a digest-pinned operations process owns transport and login custody,
// as for an orchestrator's node agent. A standalone install has none.
func architectureV2DispatchedLocalChannel(options architectureV2ExecutionCLIOptions) bool {
	configured, declared, err := architectureV2ConfiguredStandardRuntimeFromInventory(options)
	return err == nil && declared && configured != nil
}

// admitApplyHost measures the target against the floor its kit declares and
// refuses before any executor runs. Under the default warn policy only a
// blocking condition stops Apply; a degraded host installs and says so.
func admitApplyHost(
	options architectureV2ExecutionCLIOptions,
	plan resolvedplan.ResolvedPlan, workspace string,
	requirements generationartifact.ApplyRequirements,
	planHash string,
	observedAt time.Time,
) error {
	policy, err := resolveHostPreflightPolicy(options.preflightPolicy)
	if err != nil {
		return err
	}
	// Resource diagnostics may be skipped; collision-critical evidence may not.
	nodeRef, _, err := localInventoryNode(workspace, options.stackSpecData, options)
	if err != nil {
		return err
	}
	listeners, err := hostpreflight.ListenersFromPlan(plan, nodeRef)
	if err != nil {
		return err
	}
	var priorCompose string
	if lifecycleJoinPhase == lifecyclemutation.PhaseTargetApplyStarted {
		join, joinErr := currentLifecycleMutationJoin("apply")
		if joinErr != nil {
			return joinErr
		}
		snapshotID, snapshotErr := lifecyclemutation.InspectUpgradeTargetApplySnapshot(workspace, join)
		if snapshotErr != nil {
			return snapshotErr
		}
		snapshot, snapshotErr := (upgradelifecycle.ExecutorStateStore{}).Load(workspace, snapshotID)
		if snapshotErr != nil {
			return snapshotErr
		}
		if snapshot.OperationID != join.OperationID {
			return errors.New("prior runtime Compose snapshot differs from admitted upgrade operation")
		}
		relative, snapshotErr := upgradelifecycle.SnapshotRuntimeComposeBlobPath(snapshot)
		if snapshotErr != nil {
			return snapshotErr
		}
		priorCompose = filepath.Join(workspace, filepath.FromSlash(relative))
	}
	executionContext := options.context
	if executionContext == nil {
		executionContext = context.Background()
	}
	report := evaluateHostPreflightForRequest(executionContext, workspace, canonicalPlanKitSlug(plan), policy, hostpreflight.ObserveRequest{
		WorkspacePath: workspace, RequiredListeners: listeners, NodeRef: nodeRef, PlanHash: planHash,
		PriorRuntimeComposePath: priorCompose,
	})
	if err := recordHostPreflight(report); err != nil {
		return err
	}
	printHostPreflightReport(report)
	if !report.Admitted {
		refusal := hostPreflightRefusal(report)
		rolloutFailure("preflight", refusal)
		reportApplyLedger(options, applyledger.Blocked(requirements, planHash, observedAt))
		return refusal
	}
	rolloutEvent("preflight", "succeeded", "host admitted", map[string]string{
		"policy": string(report.Policy), "status": string(report.Status),
	})
	return nil
}

// reportApplyLedger persists and emits one per-unit Apply account through the
// same path whether the host was blocked or execution stopped part-way.
func reportApplyLedger(options architectureV2ExecutionCLIOptions, ledger applyledger.Ledger) {
	ledger = scopeApplyLedger(options, ledger)
	persistApplyLedger(ledger)
	if options.applySink != nil {
		_ = options.applySink(architectureV2ApplyCommandResult{
			SchemaVersion: "stackkit.apply-result/v2", Status: string(ledger.Overall),
			Observations: []runtimeobservation.Observation{}, EvidenceLinks: []runtimeobservation.EvidenceLink{},
			Outcomes: &ledger,
		})
		return
	}
	printApplyLedger(ledger)
}

// scopeApplyLedger records another host's runtime targets as out_of_scope
// in a host-scoped Apply instead of reporting them skipped or applied.
func scopeApplyLedger(options architectureV2ExecutionCLIOptions, ledger applyledger.Ledger) applyledger.Ledger {
	if options.executionScope == nil {
		return ledger
	}
	scope := options.executionScope
	return applyledger.WithExecutionScope(ledger, func(subject applyledger.Subject) bool {
		return architectureV2ScopeIncludesSubject(scope, subject.RuntimeOwnerRef, subject.SiteRef, subject.NodeRef)
	})
}

// reportApplyLedgerForFailure emits the per-unit account of a partial Apply
// through the machine-readable sink, and prints it for a human otherwise.
//
// It never replaces the returned error: the command still fails. What changes
// is that the caller learns which units are running on the host.
func reportApplyLedgerForFailure(
	options architectureV2ExecutionCLIOptions,
	plan generationartifact.VerifiedPlan,
	cause error,
	observedAt time.Time,
) *applyledger.Ledger {
	var reconcile *architecturev2.ProductApplyReconcileRequiredError
	if !errors.As(cause, &reconcile) {
		return nil
	}
	steps := make([]applyledger.StepOutcome, 0)
	operationID := ""
	for _, operation := range reconcile.Operations() {
		if operationID == "" {
			operationID = operation.Operation.OperationID
		}
		states := make(map[string]runtimeapply.StepSnapshot, len(operation.Snapshot.Steps))
		for _, state := range operation.Snapshot.Steps {
			states[state.StepID] = state
		}
		for _, step := range operation.Operation.Steps {
			if state, recorded := states[step.ID]; recorded {
				steps = append(steps, applyledger.StepOutcome{Step: step, State: state})
			}
		}
	}
	ledger := applyledger.FromJournal(
		plan.ApplyRequirements(), steps, plan.Binding().PlanHash, operationID, cause.Error(), observedAt,
	)
	ledger = applyledger.WithDegradedUnits(ledger, applyoutcome.DegradedUnits(cause))
	reportApplyLedger(options, ledger)
	return &ledger
}

// printApplyLedger renders the per-unit account for a human operator.
func printApplyLedger(ledger applyledger.Ledger) {
	if humanOutputSuppressed() {
		return
	}
	printInfo("Apply outcome: %s (%d applied, %d failed, %d not attempted)",
		ledger.Overall, ledger.Summary.Applied, ledger.Summary.Failed, ledger.Summary.Skipped+ledger.Summary.Unverified)
	for _, unit := range ledger.Units {
		label := unit.Subject.WorkloadRef
		if label == "" {
			label = unit.Subject.RequirementID
		}
		switch unit.Outcome {
		case applyledger.OutcomeApplied:
			printSuccess("  %s: applied", label)
		case applyledger.OutcomeDegraded:
			if unit.Failure == nil {
				printWarning("  %s: %s", label, unit.Outcome)
				continue
			}
			printWarning("  %s: degraded (%s)", label, unit.Failure.Class)
			for _, guidance := range unit.Failure.Remediation {
				printInfo("      %s", guidance)
			}
		case applyledger.OutcomeFailed:
			detail := string(unit.Outcome)
			if unit.Failure != nil {
				detail = unit.Failure.Class
			}
			printError("  %s: failed (%s)", label, detail)
			if unit.Failure != nil {
				for _, guidance := range unit.Failure.Remediation {
					printInfo("      %s", guidance)
				}
			}
		case applyledger.OutcomeOutOfScope:
			printInfo("  %s: the server %s/%s applies it", label, unit.Subject.SiteRef, unit.Subject.NodeRef)
		default:
			printWarning("  %s: %s", label, unit.Outcome)
		}
	}
	if ledger.Next != nil && ledger.Next.Command != "" {
		printInfo("  Continue with: %s", ledger.Next.Command)
	}
}

// Resolve destinations from the verified local runtime requirements and the
// same owner metadata used by production registration. Generated filenames and
// ambient root discovery cannot select owners for an ordinary Product Apply.
func architectureV2SelectedLocalGenericApplyRoots(plan generationartifact.VerifiedPlan, local localevidence.LocalBinding) ([]string, error) {
	roots := map[string]bool{}
	for _, target := range plan.ApplyRequirements().RuntimeInstances {
		if !slices.Contains(target.SiteRefs, local.SiteRef) || !slices.Contains(target.NodeRefs, local.NodeRef) {
			continue
		}
		add := func(root string, pathErr error) error {
			if pathErr != nil {
				return pathErr
			}
			if len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 {
				return fmt.Errorf("Apply runtime %s has ambiguous local destination authority", target.ID)
			}
			roots[root] = true
			return nil
		}
		if target.RuntimeAdapter != nil {
			// This is the existing ordinary operations owner registration, not
			// an adapter capability that platform owners may also implement.
			if target.RuntimeAdapter.ID == architectureV2StandaloneApplicationAdapterRef && target.RuntimeAdapter.ModuleRef == architectureV2StandaloneApplicationAdapterModuleRef && target.WorkloadRef != "" {
				if err := add(opentofu.WorkloadRootRelativePath("stackkit-" + target.WorkloadRef + "-" + local.NodeRef)); err != nil {
					return nil, err
				}
			}
			continue
		}
		for _, binding := range opentofu.DefaultModuleBindings() {
			if target.OwnerKind == "module" && target.OwnerRef == binding.ModuleRef && target.ModuleRef == binding.ModuleRef && target.ProviderRef == binding.ProviderRef && target.WorkloadRef == binding.WorkloadRef && target.RuntimeKind == "container" && target.RuntimeDelivery == "stackkit" && target.RuntimeEngine == "docker" && (target.UnitRef == opentofu.UnitRef || target.UnitRef == opentofu.TerramateUnitRef) {
				if err := add(opentofu.RootRelativePath(binding.RuntimeDir)); err != nil {
					return nil, err
				}
			}
		}
		selector := architecturev2.ProductRuntimeOwnerSelector{OwnerKind: target.OwnerKind, OwnerRef: target.OwnerRef, ProviderRef: target.ProviderRef, ModuleRef: target.ModuleRef, UnitRef: target.UnitRef, RuntimeKind: target.RuntimeKind, RuntimeDelivery: target.RuntimeDelivery, RuntimeEngine: target.RuntimeEngine, WorkloadRef: target.WorkloadRef}
		for _, owner := range architecturev2.ProductStaticRuntimeOwnerCatalog() {
			if owner.Selector != selector {
				continue
			}
			// These production registrations wrap their native operations in
			// WithProductOpenTofuContractRoot.
			switch owner.ID {
			case architecturev2.ProductRuntimeOwnerCloudPublicEdge, architecturev2.ProductRuntimeOwnerBridgeOriginMTLS, architecturev2.ProductRuntimeOwnerFederationLink, architecturev2.ProductRuntimeOwnerBridgePublication, architecturev2.ProductRuntimeOwnerFederationControlAgent:
				if err := add(opentofu.ModuleRootRelativePath(target.ModuleRef)); err != nil {
					return nil, err
				}
			}
		}
	}
	result := make([]string, 0, len(roots))
	for root := range roots {
		result = append(result, root)
	}
	slices.Sort(result)
	return result, nil
}

// publishRILAppliedProfile creates a root assertion only from the same durable,
// authenticated result and control files that Product Apply just completed.
func (g architectureV2ExecutionGate) publishRILAppliedProfile(wd string, options architectureV2ExecutionCLIOptions, plan resolvedplan.ResolvedPlan, persisted generationartifact.VerifiedPlan, manifest generationartifact.ArtifactManifest, receipt generationartifact.GenerationReceipt, result architecturev2.VerifiedApplyResult, applied architectureV2PersistedApplyResult, planPath, manifestPath, receiptPath string) error {
	profileValue := ""
	if value, ok := plan["dataProfile"]; ok {
		var valid bool
		profileValue, valid = value.(string)
		if !valid || profileValue == "" {
			return errors.New("invalid applied data profile")
		}
	}
	profile, err := runtimeprofile.Parse(profileValue)
	if err != nil {
		return err
	}
	if profile.FullLocal() {
		return nil
	}
	if value, ok := plan["loc"]; ok {
		loc, valid := value.(string)
		if !valid || loc != "hosted" {
			return nil
		}
	}
	if value, ok := plan["edition"]; ok {
		edition, valid := value.(string)
		if !valid || (edition != "selfhost-oss" && edition != "saas-standalone" && edition != "saas-embedded" && edition != "preview") {
			return nil
		}
	}
	workspace, err := filepath.Abs(wd)
	if err != nil {
		return err
	}
	workspace = filepath.Clean(workspace)
	paths := []string{planPath, manifestPath, receiptPath, filepath.Join(workspace, filepath.FromSlash(applied.ResultPath)), filepath.Join(workspace, filepath.FromSlash(applied.OwnerReceiptPath))}
	expiresAt := ""
	if localKind := localReceiptKindForRIL(applied.OwnerReceiptPath, workspace); localKind == "member" {
		paths = append(paths, filepath.Join(workspace, ".stackkit/custody/member.json"), filepath.Join(workspace, ".stackkit/custody/member-evidence-key.json"), filepath.Join(workspace, ".stackkit/custody/member-evidence-certificate.json"))
	} else {
		paths = append(paths, filepath.Join(workspace, ".stackkit/custody/owner.json"), filepath.Join(workspace, ".stackkit/custody/owner-key.json"))
	}
	raw := make([][]byte, len(paths))
	for i := range paths {
		paths[i], err = filepath.Abs(paths[i])
		if err != nil {
			return err
		}
		paths[i] = filepath.Clean(paths[i])
		raw[i], err = runtimeprofile.ReadRILEvidence(workspace, paths[i])
		if err != nil {
			return err
		}
	}
	manifestBytes, err := manifest.MarshalCanonical()
	if err != nil {
		return err
	}
	receiptBytes, err := receipt.MarshalCanonical()
	if err != nil {
		return err
	}
	if !bytes.Equal(raw[0], persisted.Canonical()) || !bytes.Equal(raw[1], manifestBytes) || !bytes.Equal(raw[2], receiptBytes) {
		return errors.New("RIL plan or generation evidence changed")
	}
	if g.newVerifyAuthority == nil {
		return errors.New("RIL result verifier unavailable")
	}
	authority, err := g.newVerifyAuthority(wd, options)
	if err != nil {
		return err
	}
	if closer, ok := authority.(interface{ Close() error }); ok {
		defer closer.Close()
	}
	verifier, ok := authority.(architectureV2ProductVerifyAuthority)
	if !ok {
		return errors.New("RIL result verifier unavailable")
	}
	verified, err := verifier.VerifyProductApplyResult(architecturev2.ProductApplyResultVerificationInput{Plan: persisted, Manifest: manifest, Receipt: receipt, Versions: g.versions, Result: raw[3]})
	if err != nil {
		return err
	}
	if verified.ResultHash() != result.ResultHash() || verified.Summary().PlanHash != persisted.Binding().PlanHash {
		return errors.New("RIL applied result binding mismatch")
	}
	if len(paths) == 8 {
		var certificate struct {
			ValidUntil time.Time `json:"validUntil"`
		}
		if err = json.Unmarshal(raw[7], &certificate); err != nil || certificate.ValidUntil.IsZero() {
			return errors.New("invalid RIL member certificate expiry")
		}
		expiresAt = certificate.ValidUntil.Format(time.RFC3339Nano)
	}
	if err = verifyOwnerApplyResultReceipt(workspace, raw[3], raw[4], verified.ResultHash()); err != nil {
		return err
	}
	return runtimeprofile.PublishRILAuthority(workspace, persisted.Binding().PlanHash, verified.ResultHash(), expiresAt, paths, raw)
}

// Identify custody before reading its complete trust chain; receipt verification
// below still decides whether the claimed kind is authentic.
func localReceiptKindForRIL(receiptPath, workspace string) string {
	raw, err := runtimeprofile.ReadRILEvidence(workspace, filepath.Join(workspace, filepath.FromSlash(receiptPath)))
	if err != nil {
		return ""
	}
	var v struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(raw, &v) == nil && v.Kind == memberApplyResultReceiptKind {
		return "member"
	}
	return "owner"
}
