package commands

import (
	"errors"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/workloadremoval"
)

// An interrupted removal reuses its current lifecycle operation under exactly
// the same plan authority. Fresh owner authorization still precedes each
// dispatch, and the runtime rechecks original removal custody.
func beginOrResumeArchitectureV2Removal(workspace string, plan generationartifact.VerifiedPlan, workload string, now time.Time) ([]architectureV2ApplicationLifecycleRun, bool, error) {
	resolved, err := resolvedplan.DecodeCanonicalPlan(plan.Canonical())
	if err != nil {
		return nil, false, err
	}
	contract, err := applicationlifecycle.ContractFromResolvedPlan(resolved, workload)
	if err != nil {
		return nil, false, err
	}
	store := applicationlifecycle.Store{Workspace: workspace}
	state, err := store.Load(contract)
	if err != nil {
		return nil, false, err
	}
	current := applicationLifecycleOperation(state, state.CurrentOperation)
	// A backup that a power loss ended leaves the application as it was. The new
	// operation records it as interrupted and still refuses while it runs.
	endedBackup := current != nil && current.Status == applicationlifecycle.StatusRunning && current.Stage == "backup"
	if current != nil && !endedBackup && (current.Status == applicationlifecycle.StatusRunning || current.Status == applicationlifecycle.StatusRecoveryRequired) {
		expected := applicationlifecycle.Authority{
			PlanHash: contract.PlanHash, LifecycleContractHash: contract.ContractHash,
			LifecycleVersion: contract.Version, PackageRef: contract.PackageRef,
		}
		if current.Stage != "remove" || current.OperationRef != "stackkit.remove" || current.Authority != expected ||
			!slices.Contains(contract.Stages["remove"].Operations, "stackkit.remove") {
			return nil, false, errors.New("unfinished lifecycle must be recovered under its original operation and plan authority")
		}
		if current.Status == applicationlifecycle.StatusRunning {
			// Resume the removal as its owner; refuses while another live
			// process still runs it.
			if err := store.ClaimRunningOperation(contract, current.ID); err != nil {
				return nil, false, err
			}
		}
		return []architectureV2ApplicationLifecycleRun{{Contract: contract, OperationID: current.ID}}, true, nil
	}
	runs, err := beginArchitectureV2ApplicationLifecycles(workspace, plan, "remove", "stackkit.remove", workload, now)
	return runs, false, err
}

const immichFirstOwnerCheckpointAction = "immich-admin-sign-up"

func nativeOwnerCheckpointScope(deployment nativehost.SelectedPaaSWorkloadDeployment, action, subject string) applicationlifecycle.SetupOperationScope {
	return applicationlifecycle.SetupOperationScope{
		SiteRef: deployment.SiteRef, NodeRef: deployment.NodeRef, WorkloadRef: deployment.WorkloadRef,
		ActionRef: action, TargetRef: deployment.InstanceRef, SubjectKey: subject,
	}
}

func retireDeletedWorkloadSetup(workspace string, request workloadremoval.Request, evidence workloadremoval.Evidence, now time.Time) error {
	if evidence.Authority.DataDisposition != workloadremoval.DataDispositionDelete {
		return nil
	}
	if len(request.Applied.RuntimeTargets) != 1 {
		return errors.New("retiring setup requires one verified removal target")
	}
	target := request.Applied.RuntimeTargets[0]
	deployment := nativehost.SelectedPaaSWorkloadDeployment{
		SiteRef: evidence.Authority.SiteRef, NodeRef: evidence.Authority.NodeRef,
		WorkloadRef: evidence.Authority.WorkloadRef, InstanceRef: evidence.Authority.InstanceRef,
	}
	var action, subject string
	switch target.ModuleRef {
	case "stackkits-immich-runtime":
		action, subject = immichFirstOwnerCheckpointAction, "first-administrator"
	case "stackkits-vaultwarden-runtime":
		action, subject = applicationlifecycle.VaultOwnerInviteActionRef, "local-owner"
	default:
		return nil
	}
	store := applicationlifecycle.Store{Workspace: workspace}
	return store.RetireSetupCheckpoint(nativeOwnerCheckpointScope(deployment, action, subject), now)
}
