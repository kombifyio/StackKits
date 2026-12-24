package architecturev2

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeapply"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
)

// ProductApplyRecoveryExpired reports whether an interrupted Apply can no
// longer be continued at the given instant. Its evidence is valid for minutes,
// so a slow failure is usually past it when the owner retries.
func (j *ProductApplyFileJournal) ProductApplyRecoveryExpired(ctx context.Context, requestDigest string, at time.Time) (bool, error) {
	_, _, capsule, err := j.loadProductApplyRecovery(ctx, requestDigest)
	if err != nil {
		return false, err
	}
	validUntil, err := time.Parse(time.RFC3339Nano, capsule.ValidUntil)
	if err != nil {
		return false, err
	}
	return !at.Before(validUntil), nil
}

// InspectFailedApplicationApply observes a settled target-only failure. The
// caller holds the lifecycle lock and separately binds the request, checkpoint
// and target plan to the signed application-release operation. This method
// neither reserves nor replays an Apply. It does not prove OS children exited.
func (j *ProductApplyFileJournal) InspectFailedApplicationApply(ctx context.Context, plan generationartifact.VerifiedPlan, requestDigest, workload string) error {
	return j.inspectApplicationApply(ctx, plan, requestDigest, workload, false)
}

// InspectInterruptedApplicationApply observes an Apply that a power cut, a
// reboot or a kill ended: its record is bound to the plan like a settled one,
// but work is left unfinished or canceled. The journal cannot say how far the
// unfinished work came, so the caller separately proves that the target never
// ran. An Apply that ended by itself is refused here.
func (j *ProductApplyFileJournal) InspectInterruptedApplicationApply(ctx context.Context, plan generationartifact.VerifiedPlan, requestDigest, workload string) error {
	return j.inspectApplicationApply(ctx, plan, requestDigest, workload, true)
}

func (j *ProductApplyFileJournal) inspectApplicationApply(ctx context.Context, plan generationartifact.VerifiedPlan, requestDigest, workload string, interrupted bool) error {
	if ctx == nil || ctx.Err() != nil || strings.TrimSpace(workload) == "" || workload != strings.TrimSpace(workload) {
		return errors.New("failed application Apply inspection requires a live context and workload")
	}
	_, _, capsule, err := j.loadProductApplyRecovery(ctx, requestDigest)
	if err != nil {
		return err
	}
	if capsule.Shared.RequestDigest != requestDigest || capsule.Request.Binding != plan.Binding() || capsule.Shared.PlanHash != plan.Binding().PlanHash {
		return errors.New("failed application Apply capsule does not bind the target plan")
	}
	equal, err := canonicalProductApplyRecoveryEqual(capsule.Request.Requirements, plan.ApplyRequirements())
	if err != nil || !equal {
		return errors.New("failed application Apply requirements differ from the target plan")
	}
	equal, err = confinedfs.OutputLockRootsEqual(capsule.OutputRoot, plan.OutputRoot())
	if err != nil || !equal {
		return errors.New("failed application Apply output root differs from the target plan")
	}
	// Validate exact requirement/instance membership against the capsule, not
	// just a label reported by an aggregate channel operation.
	targets := make(map[string]string, len(capsule.Shared.RuntimeTargets))
	for _, target := range capsule.Shared.RuntimeTargets {
		if target.RequirementID == "" || target.InstanceRef == "" || targets[target.RequirementID] != "" {
			return errors.New("failed application Apply has ambiguous runtime requirements")
		}
		targets[target.RequirementID] = target.InstanceRef
	}
	owners := make(map[string]string, len(plan.ApplyRequirements().RuntimeInstances))
	for _, target := range plan.ApplyRequirements().RuntimeInstances {
		if _, present := targets[target.ID]; present {
			if targets[target.ID] != target.InstanceRef || owners[target.ID] != "" {
				return errors.New("failed application Apply requirement identity differs")
			}
			owners[target.ID] = target.WorkloadRef
		}
	}
	if len(owners) != len(targets) || len(targets) == 0 {
		return errors.New("failed application Apply requirements are incomplete")
	}
	j.mu.RLock()
	defer j.mu.RUnlock()
	if j.root == nil {
		return errors.New("Product Apply journal is closed")
	}
	tx, err := j.root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	if err := validateProductApplyJournalDirectories(tx); err != nil {
		return err
	}
	failed, cut := false, false
	visited := make(map[string]bool)
	var inspect func(string, int, *runtimeapply.Step, runtimeapply.StepState) (bool, error)
	inspect = func(id string, depth int, parent *runtimeapply.Step, parentState runtimeapply.StepState) (bool, error) {
		if ctx.Err() != nil || depth > 3 || visited[id] {
			return false, errors.New("failed application Apply journal is cyclic, too deep or interrupted")
		}
		path, _, err := productApplyJournalPaths(id)
		if err != nil {
			return false, err
		}
		record, found, err := j.readProductApplyJournalRecord(tx, path)
		if err != nil || !found {
			return found, err
		}
		visited[id] = true
		if record.Operation.OperationID != id || record.Operation.ParentRequestDigest != id || record.Operation.PlanHash != plan.Binding().PlanHash {
			return true, errors.New("failed application Apply journal operation differs from its request or plan")
		}
		if parent == nil {
			if err := runtimeapply.ValidateOperationForRequest(capsule.Shared, record.Operation); err != nil {
				return true, err
			}
			cut = record.Snapshot.State == runtimeapply.OperationRunning
			if record.Snapshot.State != runtimeapply.OperationReconcileRequired && !(interrupted && cut) {
				return true, errors.New("target Apply does not require reconciliation")
			}
		} else if err := verifyReleaseChild(*parent, record.Operation); err != nil {
			return true, err
		}
		unsettled := interrupted && record.Snapshot.State == runtimeapply.OperationRunning
		if record.Snapshot.State != runtimeapply.OperationCompleted && record.Snapshot.State != runtimeapply.OperationReconcileRequired && !unsettled {
			return true, errors.New("failed application Apply journal operation is not settled")
		}
		if parent != nil && ((parentState == runtimeapply.StepSucceeded && record.Snapshot.State != runtimeapply.OperationCompleted) || (parentState == runtimeapply.StepFailed && record.Snapshot.State != runtimeapply.OperationReconcileRequired && !unsettled)) {
			return true, errors.New("failed application Apply child contradicts its parent state")
		}
		for i, step := range record.Operation.Steps {
			state := record.Snapshot.Steps[i]
			if interrupted {
				if state.State == runtimeapply.StepCompensated {
					return true, errors.New("interrupted application Apply has compensated work")
				}
				cut = cut || state.FailureCode == runtimeapply.FailureCancelled
				if _, err := inspect(step.RequestDigest, depth+1, &step, state.State); err != nil {
					return true, err
				}
				continue
			}
			if state.State != runtimeapply.StepSucceeded && state.State != runtimeapply.StepFailed {
				return true, errors.New("failed application Apply has unfinished or unknown work")
			}
			if state.State == runtimeapply.StepFailed && (state.FailureCode == runtimeapply.FailureCancelled || len(step.Runtime) == 0) {
				return true, errors.New("failed application Apply has cancelled or unowned work")
			}
			child, err := inspect(step.RequestDigest, depth+1, &step, state.State)
			if err != nil {
				return true, err
			}
			if state.State == runtimeapply.StepFailed && !child {
				if len(step.Runtime) != 1 || owners[step.Runtime[0].RequirementID] != workload {
					return true, errors.New("failed Apply has an ambiguous or unrelated failed step")
				}
				failed = true
			}
		}
		return true, nil
	}
	found, err := inspect(requestDigest, 0, nil, "")
	if err != nil {
		return err
	}
	if interrupted {
		if !found || !cut {
			return errors.New("the Apply journal is missing or was not interrupted")
		}
		return nil
	}
	if !found || !failed {
		return errors.New("incomplete Apply journal or no failure for the selected workload")
	}
	return nil
}

// The journal decoder already rejects duplicate requirements. Require the
// complete runtime and health sets of the parent step in each nested record.
func verifyReleaseChild(parent runtimeapply.Step, operation runtimeapply.Operation) error {
	if operation.Executor != parent.Executor || operation.ManifestHash != parent.ManifestHash || operation.GenerationReceiptHash != parent.GenerationReceiptHash || operation.RequirementsHash != parent.RequirementsHash || operation.EvidenceBundleHash != parent.EvidenceBundleHash {
		return errors.New("failed application Apply child differs from its parent step")
	}
	runtimes, health := 0, 0
	for _, step := range operation.Steps {
		for _, target := range step.Runtime {
			if !slices.Contains(parent.Runtime, target) {
				return errors.New("foreign child runtime requirement")
			}
			runtimes++
		}
		for _, item := range step.Health {
			if !slices.Contains(parent.Health, item) {
				return errors.New("foreign child health requirement")
			}
			health++
		}
	}
	if runtimes != len(parent.Runtime) || health != len(parent.Health) {
		return errors.New("incomplete child Apply journal")
	}
	return nil
}
