package commands

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kombifyio/stackkits/internal/advanceddrift"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/terramatehost"
	"github.com/kombifyio/stackkits/internal/terramatestackgraph"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

// Per-stack drift (docs/ARCHITECTURE.md "Advanced drift per stack (Stage 1)"):
// under the `terramate` generation target the drift report adds one
// `stacks[]` entry per stack of the local host project next to the unchanged
// native drift fields.

var loadAdvancedDriftLayout = loadCurrentAdvancedDriftLayout

// loadCurrentAdvancedDriftLayout renders the verified plan and derives the
// local host layout (Site and node of the local Owner or member custody; a
// one-host graph needs neither).
func loadCurrentAdvancedDriftLayout(
	ctx context.Context, workspace string, observation architectureV2DriftObservation,
) (terramatehost.Layout, error) {
	if len(observation.Plan.Canonical()) == 0 {
		return terramatehost.Layout{}, errors.New("per-stack drift requires the verified canonical ResolvedPlan")
	}
	registry, err := architecturev2renderer.NewProductRegistry()
	if err != nil {
		return terramatehost.Layout{}, err
	}
	rendered, err := architecturev2renderer.RenderVerifiedPlan(ctx, observation.Plan, registry)
	if err != nil {
		return terramatehost.Layout{}, fmt.Errorf("render the verified plan for per-stack drift: %w", err)
	}
	// A Fleet member holds no Owner custody; its own binding names its host.
	var siteRef, nodeRef string
	if signer, err := localevidence.LoadLocalSigner(workspace); err == nil {
		siteRef, nodeRef = signer.Binding.SiteRef, signer.Binding.NodeRef
	}
	return terramatehost.PlanFromArtifacts(rendered.Artifacts(), siteRef, nodeRef)
}

// attachAdvancedStackDrift adds the per-stack section to a drift report of a
// `terramate` plan and emits one advanced.drift.stack rollout event per
// stack. Reports of every other target stay byte-identical.
func attachAdvancedStackDrift(
	ctx context.Context, workspace string,
	observation architectureV2DriftObservation, report *driftReport,
) error {
	return attachAdvancedStackDriftWithAdmission(ctx, workspace, observation, report, nil)
}

func attachAdvancedStackDriftWithAdmission(ctx context.Context, workspace string,
	observation architectureV2DriftObservation, report *driftReport, admission *opentofu.GenericRestoreAdmission,
) error {
	if observation.GenerationTarget != terramatestackgraph.GenerationTarget {
		return nil
	}
	layout, err := loadAdvancedDriftLayout(ctx, workspace, observation)
	if err != nil {
		return err
	}
	tools, toolsErr := terramatehost.PackagedTools()
	stacks, err := advanceddrift.Detect(ctx, advanceddrift.Request{
		WorkspaceRoot: workspace, Layout: layout, Tools: tools, ToolsErr: toolsErr, Admission: admission,
		RemoteOwnedModules: architectureV2RemoteOwnedModules(workspace),
		Event: func(stack advanceddrift.Stack) {
			rolloutEvent(advanceddrift.EventPhase, stack.Status,
				"advanced drift stack "+stack.StackID+" "+stack.Status,
				advanceddrift.EventAttributes(stack))
		},
	})
	if err != nil {
		return fmt.Errorf("detect per-stack drift: %w", err)
	}
	report.Mode = "advanced"
	report.StackID = layout.Manifest.StackID
	report.DetectedAt = time.Now().UTC().Format(time.RFC3339)
	report.Stacks = stacks
	report.Status = advanceddrift.OverallStatus(report.HasDrift, stacks, architectureV2RemoteOwnedModules(workspace))
	return nil
}

// admitCurrentDrift resolves the whole destination set without a live read.
// Current runtime roots are also discovered by the shared admission boundary.
func admitCurrentDrift(ctx context.Context, workspace, specPath string) (context.Context, func() error, error) {
	plan, err := currentGenericRuntimePlan(workspace, specPath)
	if err != nil {
		return ctx, nil, err
	}
	target, err := upgradelifecycle.GenerationTargetForPlan(plan)
	if err != nil {
		return ctx, nil, err
	}
	if plan, err = architectureV2LocalPlan(workspace, plan); err != nil {
		return ctx, nil, err
	}
	expected, err := expectedArchitectureV2OpenTofuStateRoots(workspace, plan, target)
	if err != nil {
		return ctx, nil, err
	}
	roots := make([]string, 0, len(expected))
	for _, item := range expected {
		roots = append(roots, item.Root)
	}
	return opentofu.AdmitGenericOperation(ctx, workspace, roots)
}

// detectCurrentDriftReport observes the current local state and builds the
// complete drift report, including the per-stack section.
func detectCurrentDriftReport(ctx context.Context, workspace string) (_ driftReport, returnErr error) {
	ctx, release, err := admitCurrentDrift(ctx, workspace, specFile)
	if err != nil {
		return driftReport{}, err
	}
	defer func() { returnErr = errors.Join(returnErr, release()) }()
	observation, err := observeArchitectureV2Drift(ctx, workspace, specFile)
	if err != nil {
		return driftReport{}, fmt.Errorf("detect Architecture v2 drift: %w", err)
	}
	report, err := newDriftReport(observation)
	if err != nil {
		return driftReport{}, err
	}
	if err := attachAdvancedStackDrift(ctx, workspace, observation, &report); err != nil {
		return driftReport{}, err
	}
	return report, nil
}

// observeAdvancedReconcileDrift is the pre-reconcile drift report of an
// Advanced reconcile. Its per-stack plans read OpenTofu state, so they run
// under the exclusive lifecycle lock, as in `stackkit drift detect`.
func observeAdvancedReconcileDrift(ctx context.Context, admission *opentofu.GenericRestoreAdmission) (driftReport, error) {
	workspace := getWorkDir()
	ctx = admission.Context(ctx)
	observation, err := observeArchitectureV2Drift(ctx, workspace, specFile)
	if err != nil {
		return driftReport{}, fmt.Errorf("detect Architecture v2 drift: %w", err)
	}
	report, err := newDriftReport(observation)
	if err != nil {
		return driftReport{}, err
	}
	err = withLifecycleMutation(workspace, "drift-reconcile", func() error {
		return attachAdvancedStackDriftWithAdmission(ctx, workspace, observation, &report, admission)
	})
	return report, err
}

// advancedDriftReconcileResult is the Advanced reconcile result: the
// unchanged stackkit.advanced-mutation/v1 fields plus the post-reconcile
// drift report.
type advancedDriftReconcileResult struct {
	advancedMutationResult
	DriftReport *driftReport `json:"driftReport,omitempty"`
}
