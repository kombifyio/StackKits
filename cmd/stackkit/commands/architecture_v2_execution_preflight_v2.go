package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
	"gopkg.in/yaml.v3"
	"strings"
	"time"
)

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
	inventory, inventoryPath, err := locateArchitectureV2Inventory(wd, options.inventoryPath)
	if err != nil {
		return err
	}
	ctx := options.context
	if ctx == nil {
		ctx = context.Background()
	}
	attestedInventory, persistPath, err := attestLocalInventoryFacts(ctx, wd, rawSpec, inventory, inventoryPath, options, observeLocalInventory)
	if err != nil {
		if mode == architectureV2Apply {
			// Local observation reads node and Site references from the candidate.
			// If it could not bind those references, prefer the resolver's diagnostic.
			candidateErr := g.admitApplyCandidate(rawSpec, inventory)
			for _, issue := range architecturev2.CandidateIssues(candidateErr) {
				if strings.HasPrefix(issue.Path, "spec.") || issue.Code == string(architecturev2.ErrInvalidStackSpec) {
					return candidateErr
				}
			}
			if len(architecturev2.CandidateIssues(err)) != 0 {
				return &applyCandidateRejection{err}
			}
		}
		return err
	}
	inventory = attestedInventory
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
		// Refuse an independent apply on a local-only child zone before any
		// lock, custody or container mutation: a child zone below lab.home
		// exists only for a server joined to the lab.home Authority.
		if err := admitLocalChildZoneBeforeApply(wd, rawSpec); err != nil {
			return err
		}
		// Resolve the candidate before acquiring the activation lock, opening
		// Apply custody, writing Inventory or initializing rollout observation.
		if err := g.admitApplyCandidate(rawSpec, inventory); err != nil {
			return err
		}
		releaseRILApply, err := runtimeprofile.BeginRILAuthorityApply()
		if err != nil {
			return fmt.Errorf("acquire RIL applied-profile activation lock: %w", err)
		}
		defer releaseRILApply()
		if options.beforeApplyMutation != nil {
			options.beforeApplyMutation()
		}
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
	// Inspection observes fresh facts without replacing the held Inventory.
	// Plan, Verify and drift detection also run beside a restored older release,
	// whose closed schema rejects facts it does not know.
	inspects := mode == architectureV2Plan || mode == architectureV2Verify
	if persistPath != "" && !options.inventoryReadOnly && !inspects {
		if err := persistInventoryDocument(persistPath, inventory); err != nil {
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
	// A home that is reached from outside serves its applications there, also
	// when its setup was written before that. Generate resolves the plan for
	// it; every other command follows the plan that was generated. An upgrade
	// restores the prior release only over the unchanged setup, so its Generate
	// leaves the file alone and its Apply stores it.
	storedSpec, storeSpec := rawSpec, false
	authorityService, _ := authority.(*architecturev2.Service)
	served, servedChanged := rawSpec, false
	if !options.keepStoredSpec {
		served, servedChanged = intentServedAwayFromHome(authorityService, wd, rawSpec)
	}
	var (
		currentResolution architecturev2.CurrentResolution
		resolved          architecturev2.Result
		current           generationartifact.VerifiedPlan
	)
	if servedChanged && mode == architectureV2Generate {
		resolution, result, plan, servedErr := resolve(served)
		if servedErr == nil {
			currentResolution, resolved, current, rawSpec, storeSpec = resolution, result, plan, served, true
			options.stackSpecData = append([]byte(nil), served...)
		} else {
			printWarning("The applications of this homelab stay at home: its setup does not resolve with them open away from home. %v", servedErr)
			if currentResolution, resolved, current, err = resolve(rawSpec); err != nil {
				return err
			}
		}
	} else {
		currentResolution, resolved, current, err = resolve(rawSpec)
		if err != nil {
			return err
		}
		if servedChanged {
			resolution, result, plan, servedErr := resolve(served)
			if servedErr == nil && generatedPlanUses(authority, wd, options, plan) {
				currentResolution, resolved, current, rawSpec, storeSpec = resolution, result, plan, served, true
				options.stackSpecData = append([]byte(nil), served...)
			} else if servedErr == nil {
				// resolve(served) succeeded and advanced the generation epoch;
				// re-issue currentResolution for rawSpec only when that happened.
				if currentResolution, resolved, current, err = resolve(rawSpec); err != nil {
					return err
				}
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
	if mode == architectureV2Apply {
		if err := requireApplyRoot(current.ApplyRequirements(), options.executionScope); err != nil {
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
			// Keep the installed plan intact until the upgrade has proved
			// its prior data and the child has claimed the exact signed phase.
			authorize := standaloneApplicationReleaseAuthority(wd, "generate")
			if err := nativehost.RequireApplicationReleaseGeneration(ctx, wd, current, authorize); err != nil {
				return err
			}
			if _, err := authority.PersistCanonicalPlan(planPath, resolved.CanonicalPlan); err != nil {
				return fmt.Errorf("persist current canonical ResolvedPlan for generation: %w", err)
			}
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

// The read-only authority is independent of Apply's journal and node custody.
// The runtime authority subsequently seals the plan itself for authorization.
func (g architectureV2ExecutionGate) admitApplyCandidate(spec, inventory []byte) error {
	if g.newApplyAuthority == nil {
		return nil // An already bound authority handles resolution for this gate.
	}
	authority, err := g.newAuthority()
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(inventory)) == 0 {
		if service, ok := authority.(*architecturev2.Service); ok {
			if _, err := service.ValidateCandidate(architecturev2.ResolveInput{StackSpec: spec}); err != nil {
				if len(architecturev2.CandidateIssues(err)) != 0 {
					return &applyCandidateRejection{err}
				}
				return err
			}
			return nil
		}
	}
	if _, err := authority.ResolveCurrent(architecturev2.ResolveInput{StackSpec: spec, Inventory: inventory}); err != nil {
		if len(architecturev2.CandidateIssues(err)) != 0 {
			return &applyCandidateRejection{err}
		}
		return err
	}
	return nil
}

type applyCandidateRejection struct{ error }

func (e *applyCandidateRejection) Unwrap() error { return e.error }

// admitLocalChildZoneBeforeApply refuses an independent apply on a local-only
// child zone (<child>.lab.home) before the server joins the lab.home Authority
// and binds its TinyAuth client.
func admitLocalChildZoneBeforeApply(wd string, rawSpec []byte) error {
	addr, err := localevidence.LocalIdentityRuntimeAddress(wd)
	if err != nil && !errors.Is(err, localevidence.ErrBasementRuntimeCustodyMissing) {
		return fmt.Errorf("verify local identity before apply: %w", err)
	}
	if err == nil {
		if err := localevidence.RequireJoinedCoreForLocalChildZone(wd, addr.Domain); err != nil {
			return err
		}
	}
	var spec struct {
		Network struct {
			Domain struct {
				Base string `yaml:"base"`
			} `yaml:"domain"`
		} `yaml:"network"`
	}
	if err := yaml.Unmarshal(rawSpec, &spec); err != nil {
		return fmt.Errorf("read the deployment domain before apply: %w", err)
	}
	domain := strings.TrimSuffix(strings.TrimSpace(spec.Network.Domain.Base), ".")
	if resolvedplan.IsLocalOnlyChildZone(domain) && !strings.EqualFold(domain, strings.TrimSuffix(strings.TrimSpace(addr.Domain), ".")) {
		return errors.New("the local child zone must match the initialized Basement before apply")
	}
	return localevidence.RequireJoinedCoreForLocalChildZone(wd, domain)
}
