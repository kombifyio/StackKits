package commands

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
)

var errBootstrapWorkloadOwnerStopped = errors.New("the owner stopped this service")

const (
	defaultWorkloadGateReadinessWindow = 30 * time.Second
	defaultWorkloadGateProbeInterval   = 2 * time.Second
	maxWorkloadGateProbeInterval       = 5 * time.Second
)

type workloadGateReadinessPolicy struct {
	window   time.Duration
	interval time.Duration
	now      func() time.Time
	sleep    func(ctx context.Context, d time.Duration) error
}

func defaultWorkloadGateReadinessPolicy() workloadGateReadinessPolicy {
	return workloadGateReadinessPolicy{
		window:   defaultWorkloadGateReadinessWindow,
		interval: defaultWorkloadGateProbeInterval,
		now:      time.Now,
		sleep: func(ctx context.Context, d time.Duration) error {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		},
	}
}

func checkAppliedWorkloadGate(ctx context.Context, authority nativeV2AppliedAuthority, workload string, lockWait *time.Duration) (bool, error) {
	workspace := authority.WorkspaceRoot
	var gateErr error
	var isolated bool
	err := waitForNodeWriter(ctx, workload, lockWait, func() error {
		return withLifecycleMutation(workspace, "setup", func() error {
			return withArchitectureV2OutputLock(workspace, authority.OutputRoot, func(tx *confinedfs.Transaction, _ *confinedfs.OutputLock) error {
				probeCtx, cancel := context.WithTimeout(ctx, automaticOwnerSetupTimeout)
				defer cancel()
				if err := verifyNativeV2AppliedAuthorityUnchanged(probeCtx, tx, authority, nativeV2InspectionOptions{requireApply: true, ownerSetup: true}); err != nil {
					gateErr = fmt.Errorf("verify applied authority before service gate: %w", err)
					return nil
				}
				deployment, err := nativeAppliedWorkloadDeployment(authority, workload)
				if err != nil {
					gateErr = err
					return nil
				}
				planPath := filepath.Join(authority.OutputRoot, ".stackkit", "resolved-plan.json")
				controller, err := servicecontrol.NewOSController(workspace, planPath, authority.Plan)
				if err != nil {
					gateErr = err
					return nil
				}
				stopped, err := controller.WorkloadStoppedByOwner(workload)
				if err != nil {
					gateErr = err
					return nil
				}
				if stopped {
					gateErr = errBootstrapWorkloadOwnerStopped
					return nil
				}
				isolated, gateErr = evaluateWorkloadGateWithReadiness(
					probeCtx,
					defaultWorkloadGateReadinessPolicy(),
					func(obsCtx context.Context) error {
						return observeAppliedWorkloadGate(obsCtx, workspace, deployment)
					},
					func(_ context.Context) error {
						stopCtx, stop := context.WithTimeout(ctx, automaticOwnerSetupTimeout)
						defer stop()
						return controller.IsolateWorkloadLocked(stopCtx, workload, deployment.NodeRef, deployment.ModuleRef, authority.Plan.Binding().PlanHash)
					},
				)
				return nil
			})
		})
	})
	return isolated, errors.Join(err, gateErr)
}

func evaluateWorkloadGateWithReadiness(
	ctx context.Context,
	policy workloadGateReadinessPolicy,
	observe func(context.Context) error,
	isolate func(context.Context) error,
) (bool, error) {
	defaults := defaultWorkloadGateReadinessPolicy()
	if policy.window < 0 {
		policy.window = 0
	}
	if policy.interval <= 0 {
		policy.interval = defaults.interval
	}
	if policy.now == nil {
		policy.now = defaults.now
	}
	if policy.sleep == nil {
		policy.sleep = defaults.sleep
	}
	deadline := policy.now().Add(policy.window)
	delay := policy.interval
	var gateErr error
	for {
		gateErr = observe(ctx)
		if gateErr == nil {
			return false, nil
		}
		if errors.Is(gateErr, confinedfs.ErrOutputLockBusy) || ctx.Err() != nil {
			return false, gateErr
		}
		if workloadGateDeterministicDrift(gateErr) {
			break
		}
		now := policy.now()
		if policy.window <= 0 || !now.Before(deadline) {
			break
		}
		wait := delay
		if remaining := deadline.Sub(now); wait > remaining {
			wait = remaining
		}
		if sleepErr := policy.sleep(ctx, wait); sleepErr != nil {
			return false, gateErr
		}
		if delay < maxWorkloadGateProbeInterval {
			delay = min(delay*2, maxWorkloadGateProbeInterval)
		}
	}
	if ctx.Err() != nil || !workloadGateProvesDrift(gateErr) {
		return false, gateErr
	}
	if err := isolate(ctx); err != nil {
		return false, errors.Join(gateErr, fmt.Errorf("verify service isolation: %w", err))
	}
	return true, gateErr
}

// workloadGateDeterministicDrift identifies non-transient structural or policy
// drift that does not depend on startup readiness and authorizes immediate
// workload isolation.
func workloadGateDeterministicDrift(err error) bool {
	var drift architectureV2DriftCarrier
	if !errors.As(err, &drift) {
		return false
	}
	switch drift.DriftCode() {
	case "standalone-compose-service-set-changed", "standalone-compose-image-changed",
		"standalone-compose-route-changed", "coolify-service-recipe-changed":
		return true
	default:
		return false
	}
}

// A readback error only authorizes isolation when the runtime observer
// positively identified a difference in the applied service.
func workloadGateProvesDrift(err error) bool {
	if workloadGateDeterministicDrift(err) {
		return true
	}
	var drift architectureV2DriftCarrier
	if errors.As(err, &drift) && drift.DriftCode() == "standalone-compose-health-changed" {
		return true
	}
	return errors.Is(err, nativehost.ErrWorkloadHealthProbeRejected)
}

func observeAppliedWorkloadGate(ctx context.Context, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment) error {
	var observer nativehost.SelectedPaaSWorkloadObserver
	var err error
	switch deployment.RuntimeAdapter.ID {
	case "coolify":
		if nativehost.GenerationTargetExecutesOpenTofu(deployment.GenerationTarget) {
			observer, err = opentofu.NewCoolifyWorkloadOperations(opentofu.Runtime{WorkspaceRoot: workspace})
		} else {
			observer, err = nativehost.NewOSCoolifyWorkloadOperations(workspace)
		}
	case "standalone-compose":
		var native nativehost.NativeWorkloadComposeOperations
		native, err = nativehost.NewOSStandaloneComposeWorkloadOperations(workspace)
		if err == nil && nativehost.GenerationTargetExecutesOpenTofu(deployment.GenerationTarget) {
			observer, err = opentofu.NewWorkloadOperations(native, opentofu.Runtime{WorkspaceRoot: workspace})
		} else {
			observer = native
		}
	default:
		return errors.New("applied workload has no mandatory gate observer")
	}
	if err != nil {
		return err
	}
	observation, err := observer.ObserveWorkload(ctx, deployment)
	if err != nil {
		return err
	}
	return nativehost.ValidateSelectedPaaSWorkloadObservation(deployment, observation)
}

// applyTailoredPersonalization runs the managed fragment adapters for the
// selected local runtime. It only uses the validated, applied BrandProjection.
func applyTailoredPersonalization(ctx context.Context, plan resolvedplan.ResolvedPlan, authority nativeV2AppliedAuthority, levels stackspecintent.AppliedBootstrapLevels, paths engine.PersonalizationPaths) []engine.PersonalizationOutcome {
	brand, err := resolvedplan.ParseBrandProjection(plan)
	if err != nil {
		return []engine.PersonalizationOutcome{{AdapterID: "brand-projection", Status: engine.PersonalizationFailed, Error: err.Error()}}
	}
	if brand == nil {
		return nil
	}
	input := engine.PersonalizationInput{Brand: brand}
	refs := make(map[string]bool)
	requirements := authority.Plan.ApplyRequirements()
	binding := authority.Owner.Binding
	for _, requirement := range requirements.RuntimeInstances {
		if !slices.Contains(requirement.SiteRefs, binding.SiteRef) || !slices.Contains(requirement.NodeRefs, binding.NodeRef) {
			continue
		}
		switch requirement.ModuleRef {
		case "stackkits-basement-core-lite-runtime", "stackkits-cloud-core-standalone-runtime":
			if levels.Install.Level == stackspecintent.BootstrapLevelTailored {
				refs[engine.PersonalizeBaseHubBranding] = true
				refs[engine.PersonalizeTinyAuthBranding] = true
			}
		case "stackkits-homepage-runtime":
			if levels.ForWorkload(requirement.WorkloadRef).Level == stackspecintent.BootstrapLevelTailored {
				refs[engine.PersonalizeHomepageTailoring] = true
			}
		case "stackkits-uptime-kuma-runtime":
			if levels.ForWorkload(requirement.WorkloadRef).Level == stackspecintent.BootstrapLevelTailored {
				refs[engine.PersonalizeUptimeKumaTailoring] = true
			}
		case "stackkits-homarr-runtime":
			if levels.ForWorkload(requirement.WorkloadRef).Level == stackspecintent.BootstrapLevelTailored {
				refs[engine.PersonalizeHomarrTailoring] = true
			}
		}
	}
	seen := make(map[string]bool)
	for _, requirement := range requirements.Workloads {
		id := requirement.ID
		if id != "" && !seen[id] && levels.ForWorkload(id).Level == stackspecintent.BootstrapLevelTailored &&
			slices.Contains(requirement.SiteRefs, binding.SiteRef) && slices.Contains(requirement.NodeRefs, binding.NodeRef) {
			input.Workloads = append(input.Workloads, engine.PersonalizationWorkload{ID: id})
			seen[id] = true
		}
	}
	sort.Slice(input.Workloads, func(i, j int) bool { return input.Workloads[i].ID < input.Workloads[j].ID })
	return runTailoredPersonalization(ctx, refs, input, paths)
}

func runTailoredPersonalization(ctx context.Context, refs map[string]bool, input engine.PersonalizationInput, paths engine.PersonalizationPaths) []engine.PersonalizationOutcome {
	var targets []engine.PersonalizationTarget
	var outcomes []engine.PersonalizationOutcome
	for _, ref := range []string{
		engine.PersonalizeBaseHubBranding, engine.PersonalizeTinyAuthBranding, engine.PersonalizeHomepageTailoring,
		engine.PersonalizeUptimeKumaTailoring, engine.PersonalizeHomarrTailoring,
	} {
		if !refs[ref] {
			continue
		}
		executor, err := engine.NewPersonalizationExecutor(ref, paths)
		if err != nil {
			outcomes = append(outcomes, engine.PersonalizationOutcome{AdapterID: ref, Status: engine.PersonalizationFailed, Error: err.Error()})
			continue
		}
		targets = append(targets, engine.PersonalizationTarget{AdapterID: ref, Executor: executor, Input: input})
	}
	var runner engine.PersonalizationRunner
	results, err := runner.Run(ctx, engine.PersonalizationBootstrapTailored, targets)
	if err != nil {
		outcomes = append(outcomes, engine.PersonalizationOutcome{AdapterID: "tailored", Status: engine.PersonalizationFailed, Error: err.Error()})
	}
	return append(outcomes, results...)
}
