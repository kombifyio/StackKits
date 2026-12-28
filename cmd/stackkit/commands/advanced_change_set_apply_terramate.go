package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/kombifyio/stackkits/internal/advancedrollback"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/terramatehost"
	"github.com/kombifyio/stackkits/internal/terramatestackgraph"
	"github.com/kombifyio/stackkits/internal/workloadremoval"
)

// advancedTerramateFailedPhase marks a change set whose post-apply Terramate
// orchestration failed; the rollback path runs exactly as for a failed
// target generate, apply or verify.
const advancedTerramateFailedPhase = "advanced-terramate"

// advancedChangeSetRolloutPrefix names the rollout events of the Terramate
// orchestration: advanced.change-set.materialize-host, .run-order, .converge.
const advancedChangeSetRolloutPrefix = "advanced.change-set."

// advancedTerramateOrchestration runs the Terramate step of a change-set
// apply (docs/ARCHITECTURE.md "Advanced change sets through Terramate
// (Stage 1)"). The skeleton stays generate, plan, apply, verify through the
// installed release; after apply and before verify the parent materializes
// the local host project, proves the Terramate run order equals the graph and
// runs a detailed-exitcode `tofu plan` through `terramate run` in every
// affected local stack root. Exit 2 means the apply did not converge: the
// change set fails with advanced_change_set_not_converged and rolls back.
type advancedTerramateOrchestration struct {
	tools    terramatehost.Tools
	report   *terramatehost.Report
	rollback *advancedrollback.Report
	// reconcile are the stacks an Advanced drift reconcile forces to
	// re-converge; reconciled records the outcome per forced stack.
	reconcile  []string
	reconciled []terramatehost.StackResult
	removed    []workloadremoval.Evidence
}

// forceConverge re-converges the drifted stacks of an Advanced drift
// reconcile before the target generate (docs/ARCHITECTURE.md "Advanced drift
// per stack (Stage 1)"). Runtime drift leaves the desired state unchanged,
// so the target apply alone plans a no-op for the containers, and its health
// observation would fail on a stopped container: each drifted stack's wrapper
// `_up` trigger is replaced first, which runs `docker compose up` against the
// applied payload and rewrites an edited payload file.
func (orchestration *advancedTerramateOrchestration) forceConverge(
	ctx context.Context, workspace string, verified verifiedAdvancedMutation,
) error {
	if orchestration == nil || len(orchestration.reconcile) == 0 {
		return nil
	}
	if verified.baselineLayout == nil {
		return errors.New("advanced drift reconcile requires the applied Terramate host layout")
	}
	environment := advancedRollbackStackEnvironment(workspace)
	results, err := terramatehost.ForceConverge(ctx, terramatehost.ReconcileRequest{
		WorkspaceRoot: workspace, Layout: *verified.baselineLayout,
		Stacks: orchestration.reconcile, Tools: orchestration.tools,
		Environment: func(stack terramatestackgraph.Stack) ([]string, error) {
			return environment(advancedrollback.Stack{ID: stack.ID, Role: string(stack.Role), RuntimeRoot: stack.RuntimeRoot})
		},
		// One stack's apply may first download its images.
		Timeout: publicUpgradeImageLimit,
		Event: func(phase, status string, attributes map[string]string) {
			attributes["changeSetId"] = verified.record.ChangeSetID
			rolloutEvent(advancedChangeSetRolloutPrefix+phase, status, "advanced change-set "+phase+" "+status, attributes)
		},
	})
	orchestration.reconciled = results
	return err
}

// restoreAdvancedReconcileRuntimeFiles rewrites the governed runtime files of
// every local stack an Advanced drift reconcile forces (docs/ARCHITECTURE.md
// "Advanced drift per stack (Stage 1)") with the bytes Apply writes, before
// the reconcile's mandatory rollback checkpoint: the checkpoint's Kopia
// snapshot quiesces every selected workload through a custody check that
// refuses a runtime Compose file or .env differing from the authorized
// workload, and its executor-state capture binds every root to its governed
// bytes. A Core root gets its governed main.tf and the Compose payload it
// embeds, a workload root its Compose project files and the main.tf rendered
// around them. Contract roots of edge and federation owners run no Compose
// project and are left to the forced convergence. Nothing but files is
// written; a stack whose drift is not in its files (a stopped container) has
// nothing to restore and is forced as before.
func restoreAdvancedReconcileRuntimeFiles(
	ctx context.Context, workspace string, verified verifiedAdvancedMutation, stacks []string, admission *opentofu.GenericRestoreAdmission,
) ([]restoredRuntimeFile, error) {
	if len(stacks) == 0 {
		return nil, nil
	}
	layout := verified.baselineLayout
	if layout == nil {
		return nil, errors.New("advanced drift reconcile requires the applied Terramate host layout")
	}
	// Selection reads executor custody, so lock/admit every current root and
	// every selected destination before inspecting markers or repairing files.
	var destinations []string
	for _, id := range layout.Host.RunOrder {
		stack, found := layout.Stack(id)
		if found && slices.Contains(stacks, id) && stack.Role != "host" &&
			stack.SiteRef == layout.Host.SiteRef && stack.NodeRef == layout.Host.NodeRef {
			destinations = append(destinations, stack.RuntimeRoot)
		}
	}
	if err := admission.CheckRoots(workspace, destinations); err != nil {
		return nil, err
	}
	var repairs []opentofu.RuntimeRootRestore
	stackIDs := make(map[string]string)
	for _, id := range layout.Host.RunOrder {
		stack, found := layout.Stack(id)
		if !slices.Contains(stacks, id) || !found || stack.Role == "host" ||
			stack.SiteRef != layout.Host.SiteRef || stack.NodeRef != layout.Host.NodeRef {
			continue
		}
		marker, err := opentofu.ReadRootMarker(filepath.Join(workspace, filepath.FromSlash(stack.RuntimeRoot)))
		if os.IsNotExist(err) {
			// No executor marker: leave an admitted absent/prepared root to
			// its normal governed convergence, without manufacturing files.
			continue
		}
		if err != nil {
			return nil, err
		}
		repair := opentofu.RuntimeRootRestore{RuntimeRoot: stack.RuntimeRoot}
		switch marker.Kind {
		case "":
			config, governed := verified.baselineArtifacts[stack.Artifacts.OpenTofu]
			if !governed {
				return nil, fmt.Errorf("the applied generation has no governed OpenTofu root for stack %s", id)
			}
			repair.CoreConfig = config
		case opentofu.RootKindWorkload:
			repair.WorkloadBundle, err = advancedRollbackWorkloadBundle(verified.baselineArtifacts, marker.ModuleRef, marker.InstanceRef)
			if err != nil {
				return nil, err
			}
		default:
			continue
		}
		repairs = append(repairs, repair)
		stackIDs[stack.RuntimeRoot] = id
	}
	files, err := admission.RestoreRuntimeRootFiles(ctx, repairs)
	restored := make([]restoredRuntimeFile, 0, len(files))
	for _, file := range files {
		restored = append(restored, restoredRuntimeFile{StackID: stackIDs[file.RuntimeRoot], RuntimeFileRestore: file.RuntimeFileRestore})
	}
	if err != nil {
		return restored, fmt.Errorf("restore governed reconcile runtime files: %w", err)
	}
	return restored, nil
}

// convergeStacks are the stacks whose convergence plan proves the mutation:
// the change set's affected stacks plus the stacks a reconcile forced, in
// graph run order.
func (orchestration *advancedTerramateOrchestration) convergeStacks(
	layout terramatehost.Layout, affected []string,
) ([]string, error) {
	if len(orchestration.reconcile) == 0 {
		return affected, nil
	}
	order := layout.Host.RunOrder
	stacks := make([]string, 0, len(affected)+len(orchestration.reconcile))
	for _, id := range order {
		if slices.Contains(affected, id) || slices.Contains(orchestration.reconcile, id) {
			stacks = append(stacks, id)
		}
	}
	return stacks, nil
}

// coordinatedRollback wraps the coordinated rollback of a failed change set
// and keeps its stackkit.rollback-result/v1 report. A mutation without
// Terramate orchestration has none.
func (orchestration *advancedTerramateOrchestration) coordinatedRollback(
	run func() (*advancedrollback.Report, error),
) func() error {
	if orchestration == nil {
		return nil
	}
	return func() error {
		report, err := run()
		orchestration.rollback = report
		return err
	}
}

func (orchestration *advancedTerramateOrchestration) step(
	workspace string, verified verifiedAdvancedMutation,
) func(context.Context) error {
	if orchestration == nil {
		return nil
	}
	return func(ctx context.Context) error {
		binding := verified.admission.owner.Binding
		layout, err := terramatehost.PlanFromArtifacts(
			verified.candidate.Artifacts(), binding.SiteRef, binding.NodeRef,
		)
		if err != nil {
			return err
		}
		stacks, err := orchestration.convergeStacks(layout, verified.record.AffectedStacks)
		if err != nil {
			return err
		}
		retired, err := retiredWorkloadRoots(workspace, binding)
		if err != nil {
			return err
		}
		report, err := terramatehost.Converge(ctx, terramatehost.ConvergeRequest{
			WorkspaceRoot: workspace, ChangeSetID: verified.record.ChangeSetID, Layout: layout,
			ExpectedManifestSHA256: verified.record.TerramateHostManifestSHA256,
			AffectedStacks:         stacks, Tools: orchestration.tools, Timeout: publicUpgradeCheckLimit,
			RemoteOwnedModules: architectureV2RemoteOwnedModules(workspace), RetiredRoots: retired,
			Event: func(phase, status string, attributes map[string]string) {
				if attributes == nil {
					attributes = map[string]string{}
				}
				attributes["changeSetId"] = verified.record.ChangeSetID
				rolloutEvent(advancedChangeSetRolloutPrefix+phase, status, "advanced change-set "+phase+" "+status, attributes)
			},
		})
		orchestration.report = &report
		return err
	}
}
