package servicecontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/logging"
)

func (c *Controller) Mutate(ctx context.Context, action, serviceKey string, ownerApproved bool) (Result, error) {
	return c.MutateExpectedPlan(ctx, action, serviceKey, ownerApproved, "")
}

// MutateExpectedPlan runs a service mutation under the workspace lifecycle lock
// and, when expectedPlanHash is set for a restart, refuses before restarting if
// the applied plan hash differs.
func (c *Controller) MutateExpectedPlan(ctx context.Context, action, serviceKey string, ownerApproved bool, expectedPlanHash string) (Result, error) {
	result, err := c.validateMutateRequest(ctx, action, serviceKey, ownerApproved, expectedPlanHash)
	if err != nil {
		return result, err
	}
	err = lifecyclemutation.WithIdleMutation(c.workspace, lifecyclemutation.JoinRequest{}, func() error {
		var err error
		result, err = c.mutateLocked(ctx, result, expectedPlanHash)
		return err
	})
	return result, err
}

// MutateLocked runs a service mutation while the caller already holds the
// workspace lifecycle mutation lock (lifecyclemutation.WithIdleMutation).
func (c *Controller) MutateLocked(ctx context.Context, action, serviceKey string, ownerApproved bool, expectedPlanHash string) (Result, error) {
	result, err := c.validateMutateRequest(ctx, action, serviceKey, ownerApproved, expectedPlanHash)
	if err != nil {
		return result, err
	}
	return c.mutateLocked(ctx, result, expectedPlanHash)
}

func (c *Controller) validateMutateRequest(ctx context.Context, action, serviceKey string, ownerApproved bool, expectedPlanHash string) (Result, error) {
	result := Result{APIVersion: ResultAPIVersion, Action: strings.ToLower(strings.TrimSpace(action)), ServiceKey: normalizeServiceKey(serviceKey), Retryable: false}
	if ctx == nil || c == nil || c.runner == nil || c.signer == nil || c.now == nil || c.verifyPlan == nil {
		return result, &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "service runtime is not initialized"}
	}
	if !ownerApproved {
		return result, &Error{ReasonCode: ReasonOwnerApproval, Message: "service mutation requires explicit owner approval"}
	}
	if result.Action != ActionStart && result.Action != ActionStop && result.Action != ActionRestart {
		return result, &Error{ReasonCode: "unknown_action", Message: "unsupported service action " + result.Action}
	}
	if expectedPlanHash != "" {
		if result.Action != ActionRestart {
			return result, &Error{ReasonCode: ReasonInvalidExpectedPlanHash, Message: "expected-plan-hash is only supported for service restart"}
		}
		if !cursorPattern.MatchString(expectedPlanHash) {
			return result, &Error{ReasonCode: ReasonInvalidExpectedPlanHash, Message: "expected-plan-hash must be a lowercase sha256 digest"}
		}
	}
	return result, nil
}

// mutateLocked keeps admission and actual runtime completion in the same
// lifecycle critical section as a manager handover, for both CLI and API.
func (c *Controller) mutateLocked(ctx context.Context, result Result, expectedPlanHash string) (Result, error) {
	authority, err := c.authority()
	if err != nil {
		return result, err
	}
	if expectedPlanHash != "" && authority.PlanHash != expectedPlanHash {
		return result, &Error{
			ReasonCode: ReasonRestartPlanChanged,
			Message:    "the applied plan changed after this restart was approved",
		}
	}
	definition, ok := authority.Services[result.ServiceKey]
	if !ok {
		return result, &Error{ReasonCode: ReasonUnknownService, Message: "unknown managed service " + result.ServiceKey}
	}
	if !slices.Contains(definition.AllowedActions, result.Action) {
		if result.Action == ActionStop && definition.Critical {
			return result, &Error{ReasonCode: ReasonCriticalControlPlane, Message: "service stop denied: critical control-plane service"}
		}
		return result, &Error{ReasonCode: "unknown_action", Message: "service action is not declared by the ResolvedPlan"}
	}
	state, err := c.loadMutationState(authority, result.ServiceKey, result.Action)
	if err != nil {
		return result, err
	}
	target, err := c.runtimeTarget(definition, authority)
	if err != nil {
		return result, err
	}
	desired := DesiredRunning
	if existing, exists := state.Services[result.ServiceKey]; exists {
		desired = existing.State
	}
	if result.Action == ActionStop {
		desired = DesiredStopped
	} else if result.Action == ActionStart {
		desired = DesiredRunning
	}
	result.DesiredState = desired
	args := mutationArgs(result.Action, definition.ComponentRefs)
	actionOutput, err := c.runner.Run(ctx, runtimeCommand(target, args, definition.ComponentRefs))
	if err != nil {
		return result, &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "service action failed: " + logging.RedactText(err.Error())}
	}
	observed := strings.TrimSpace(actionOutput.ObservedState)
	if target.Adapter == "compose" || target.Adapter == applicationComposeAdapter {
		observed, err = c.observe(ctx, target, definition.ComponentRefs)
		if err != nil {
			return result, err
		}
	} else if observed != DesiredRunning && observed != DesiredStopped {
		return result, &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "service adapter returned no bounded observed state"}
	}
	result.ObservedState = observed
	result.OperationRef = strings.TrimSpace(actionOutput.OperationRef)
	if result.Action == ActionStart || result.Action == ActionStop {
		state.Revision++
		state.Services[result.ServiceKey] = DesiredService{State: desired, ChangedAt: c.now().UTC(), Binding: &DesiredServiceBinding{PlanHash: authority.PlanHash, ServiceContractHash: authority.ServiceContractHash}}
		state.UpdatedAt = c.now().UTC()
		if err := c.persistState(&state); err != nil {
			return result, err
		}
	}
	result.Revision = state.Revision
	result.Checks = []Check{{Name: "owner_approval", Status: "ok"}, {Name: "runtime_action", Status: "ok"}, {Name: "runtime_observation", Status: "ok", Detail: observed}}
	result.EvidenceRef, err = c.persistEvidence(result)
	if err != nil {
		return result, err
	}
	if err := c.updateAccessManifest(result.ServiceKey, definition.AllowedActions, result.DesiredState, result.EvidenceRef); err != nil {
		return result, err
	}
	return result, nil
}

// WorkloadStoppedByOwner reads signed desired state before a service gate.
func (c *Controller) WorkloadStoppedByOwner(workload string) (bool, error) {
	return workloadStopped(c.workspace, c.signer, workload)
}

// WorkloadStoppedByOwner reads the same signed state without a controller. A
// stop counts until the owner starts the application again.
func WorkloadStoppedByOwner(workspace, workload string) (bool, error) {
	return workloadStopped(workspace, ownerSigner{}, workload)
}

func workloadStopped(workspace string, verifier signer, workload string) (bool, error) {
	state, exists, err := readSignedStateIfExists(workspace, verifier)
	if err != nil || !exists {
		return false, err
	}
	desired, exists := state.Services[workload]
	if !exists || desired.State == DesiredRunning {
		return false, nil
	}
	if desired.State != DesiredStopped {
		return false, errors.New("desired workload service state is malformed")
	}
	return true, nil
}

// IsolateWorkloadLocked stops one gated workload through its exact applied
// service binding and verifies the stop. The caller holds the node lifecycle
// and output locks. This temporary safety stop does not write owner intent.
func (c *Controller) IsolateWorkloadLocked(ctx context.Context, workload, node, module, planHash string) error {
	authority, err := c.authority()
	if err != nil {
		return err
	}
	definition, ok := authority.Services[workload]
	if !ok || definition.Critical || !slices.Contains(definition.AllowedActions, ActionStop) ||
		definition.RuntimeRef != workload+"-"+node || definition.ModuleID != module ||
		authority.PlanHash != planHash {
		return errors.New("mandatory gate isolation requires the exact applied, stoppable workload service")
	}
	target, err := c.runtimeTarget(definition, authority)
	if err != nil {
		return err
	}
	if definition.Adapter == applicationComposeAdapter {
		observed, err := c.observe(ctx, target, definition.ComponentRefs)
		if err == nil && observed == DesiredStopped {
			return nil
		}
	}
	output, err := c.runner.Run(ctx, runtimeCommand(target, mutationArgs(ActionStop, definition.ComponentRefs), definition.ComponentRefs))
	if err != nil {
		return err
	}
	observed := output.ObservedState
	if target.Adapter == applicationComposeAdapter {
		observed, err = c.observe(ctx, target, definition.ComponentRefs)
		if err != nil {
			return err
		}
	}
	if observed != DesiredStopped {
		return errors.New("mandatory gate isolation could not verify the workload stopped")
	}
	return nil
}

func (c *Controller) updateAccessManifest(serviceKey string, allowedActions []string, desiredState, evidenceRef string) error {
	path := filepath.Join(c.workspace, ".stackkit", "access.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "read access manifest: " + err.Error()}
	}
	var manifest map[string]any
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return &Error{ReasonCode: ReasonRuntimeUnavailable, Message: "decode access manifest: " + err.Error()}
	}
	services, _ := manifest["services"].([]any)
	for _, item := range services {
		service, _ := item.(map[string]any)
		if normalizeServiceKey(fmt.Sprint(service["key"])) != serviceKey {
			continue
		}
		service["desiredState"] = desiredState
		service["allowedActions"] = append([]string(nil), allowedActions...)
		service["evidenceRef"] = evidenceRef
	}
	updated, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	updated = append(updated, '\n')
	return writePrivateAtomic(c.workspace, filepath.ToSlash(filepath.Join(".stackkit", "access.json")), updated)
}

func mutationArgs(action string, components []string) []string {
	switch action {
	case ActionStart:
		return append([]string{"start"}, components...)
	case ActionStop:
		return append([]string{"stop", "--timeout", "60"}, components...)
	default:
		return append([]string{"restart", "--timeout", "60"}, components...)
	}
}
