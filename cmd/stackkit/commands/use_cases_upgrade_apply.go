package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
	"github.com/spf13/cobra"
)

type applicationUpdateRelease struct {
	Version string `json:"version"`
	Ref     string `json:"ref"`
	Digest  string `json:"digest"`
}

// applicationUpdateResult is the outcome of `use-cases upgrade --apply`.
type applicationUpdateResult struct {
	APIVersion  string                    `json:"apiVersion"`
	Outcome     string                    `json:"update_outcome"`
	Reason      string                    `json:"reason_code,omitempty"`
	Message     string                    `json:"message,omitempty"`
	OperationID string                    `json:"operation_id,omitempty"`
	WorkloadRef string                    `json:"workload_ref,omitempty"`
	State       applicationrelease.State  `json:"operation_state,omitempty"`
	Tested      *bool                     `json:"target_tested,omitempty"`
	Prior       *applicationUpdateRelease `json:"prior,omitempty"`
	Target      *applicationUpdateRelease `json:"target,omitempty"`
	NextSteps   []string                  `json:"next_steps,omitempty"`
	// PriorSpecHash and TargetSpecHash are the desired-intent hashes before
	// and after the release override; the outcome names which one is in
	// effect (target when updated, prior when rolled back).
	PriorSpecHash  string `json:"prior_spec_hash,omitempty"`
	TargetSpecHash string `json:"target_spec_hash,omitempty"`
	// CapabilityID names the Homelab capability that admitted the change on
	// a managed node.
	CapabilityID string `json:"capability_id,omitempty"`
	// OpenOperationID and OpenOperationState name the release operation that
	// still governs the application when it refuses a new change
	// (reason_code release_operation_open).
	OpenOperationID    string                   `json:"open_operation_id,omitempty"`
	OpenOperationState applicationrelease.State `json:"open_operation_state,omitempty"`
}

func applicationUpdateResultFor(record applicationrelease.Record, outcome, reason, message string) applicationUpdateResult {
	tested := !record.TargetUntested
	capabilityID := ""
	if record.Managed != nil {
		capabilityID = record.Managed.CapabilityID
	}
	return applicationUpdateResult{
		PriorSpecHash: record.PriorSpecHash, TargetSpecHash: record.TargetSpecHash, CapabilityID: capabilityID,
		Outcome: outcome, Reason: reason, Message: message,
		OperationID: record.OperationID, WorkloadRef: record.WorkloadRef, State: record.State, Tested: &tested,
		Prior:  &applicationUpdateRelease{Version: record.PriorRelease, Ref: record.PriorImage.Ref, Digest: record.PriorImage.Digest},
		Target: &applicationUpdateRelease{Version: record.TargetRelease, Ref: record.TargetImage.Ref, Digest: record.TargetImage.Digest},
	}
}

// writeApplicationUpdateResult reports the outcome; cause is the error the
// command returns for every outcome but updated and a requested rollback that
// completed.
func writeApplicationUpdateResult(cmd *cobra.Command, o useCaseUpgradeOptions, result applicationUpdateResult, cause error) error {
	result.APIVersion = applicationUpdateResultVersion
	if o.json {
		status := "success"
		if cause != nil {
			status = "failed"
		}
		if err := writeCommandResultStatus(cmd, cmd.CommandPath(), status, result); err != nil {
			return errors.Join(cause, err)
		}
		return cause
	}
	if result.Outcome == updateOutcomeUpdated {
		printSuccess("Updated %s from %s to %s", result.WorkloadRef, result.Prior.Version, result.Target.Version)
		for _, step := range result.NextSteps {
			printInfo("Next: %s", step)
		}
		return nil
	}
	if cause == nil {
		printSuccess("Returned %s to %s with its checkpoint data; the rollback is finalized", result.WorkloadRef, result.Prior.Version)
		return nil
	}
	printInfo("Update outcome: %s (%s)", result.Outcome, result.Reason)
	return cause
}

// applyApplicationRelease converges the node on a completed checkpoint:
// generate, apply and live verify run as child invocations of this CLI, each
// taking the lifecycle lock itself. A failure rolls back to the prior release
// and data, converges again and finalizes the rollback.
func applyApplicationRelease(ctx context.Context, cmd *cobra.Command, o useCaseUpgradeOptions, record applicationrelease.Record, checkpointFailure error) error {
	converge, err := applicationReleaseConverge(ctx)
	if err != nil {
		return writeApplicationUpdateResult(cmd, o, applicationUpdateResultFor(record, updateOutcomeRollbackFailed, updateFailedRollback, err.Error()), err)
	}
	if checkpointFailure == nil && record.State == applicationrelease.StateCheckpointed {
		reason, failure := converge()
		if failure == nil && applicationReleaseTestFault(record) != "" {
			// A fixture capability fails the update after the target release
			// passed its live verify, so the real rollback runs from here.
			reason, failure = updateTestFaultInjected, fmt.Errorf("test fault %s of capability %s: the update is failed after its live verify passed", applicationReleaseTestFault(record), record.Managed.CapabilityID)
		}
		if failure == nil {
			result := applicationUpdateResultFor(record, updateOutcomeUpdated, "", "")
			result.NextSteps = []string{
				"stackkit use-cases upgrade " + record.UseCaseRef + " --rollback " + record.OperationID + " --apply --owner-approve (return to " + record.PriorRelease + " with its checkpoint data)",
				"stackkit use-cases upgrade --finalize " + record.OperationID + " --owner-approve (accept and remove the retained data; the next update of " + record.WorkloadRef + " accepts it too)",
			}
			return writeApplicationUpdateResult(cmd, o, result, nil)
		}
		return rollbackFailedApplicationUpdate(ctx, cmd, o, record, reason, failure, converge)
	}
	if checkpointFailure == nil {
		checkpointFailure = fmt.Errorf("release operation %s is %s", record.OperationID, record.State)
	}
	return rollbackFailedApplicationUpdate(ctx, cmd, o, record, updateFailedCheckpoint, checkpointFailure, converge)
}

// applicationReleaseConverge returns the generate, apply and live verify of
// this node as child invocations of this CLI, each taking the lifecycle lock
// itself; it reports the reason code of the step that failed.
func applicationReleaseConverge(ctx context.Context) (func() (string, error), error) {
	wd := getWorkDir()
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	runner := upgradelifecycle.ExecRunner{}
	return func() (string, error) {
		for _, step := range []struct {
			reason string
			args   []string
		}{
			{updateFailedGenerate, []string{"generate"}},
			{updateFailedApply, []string{"apply", "--auto-approve"}},
			{updateFailedVerify, []string{"verify"}},
		} {
			if _, err := runner.Run(ctx, executable, append(publicUpgradeCommandPrefix(wd, specFile), step.args...), wd); err != nil {
				return step.reason, err
			}
		}
		return "", nil
	}, nil
}

// runApplicationReleaseRollbackApply runs a requested rollback to its end:
// the prior release and its checkpoint data return, generate, apply and live
// verify start the prior release, and the rollback is finalized. A rollback
// whose data is already restored (rolled-back, the prior release not yet
// applied) only converges and finalizes; a checkpoint that never completed is
// released. The result is stackkit.application-update-result/v1 with
// update_outcome rolled_back (reason_code rollback_requested), rollback_failed
// or refused.
func runApplicationReleaseRollbackApply(cmd *cobra.Command, slug string, o useCaseUpgradeOptions) error {
	ctx, cancel := context.WithTimeout(cmd.Context(), applicationReleaseTimeout)
	defer cancel()
	wd := getWorkDir()
	record, err := expectApplicationReleaseUseCase(wd, strings.TrimSpace(o.rollback), slug)
	if err != nil {
		result := applicationUpdateResult{Outcome: updateOutcomeRefused, Reason: updateRefusedRollback, Message: err.Error()}
		if record.OperationID != "" {
			result = applicationUpdateResultFor(record, updateOutcomeRefused, updateRefusedRollback, err.Error())
		}
		return writeApplicationUpdateResult(cmd, o, result, err)
	}
	switch record.State {
	case applicationrelease.StateCheckpointStarted, applicationrelease.StateCheckpointed, applicationrelease.StateRollbackStarted, applicationrelease.StateRolledBack:
	default:
		err := fmt.Errorf("release operation %s is %s and has nothing to roll back", record.OperationID, record.State)
		return writeApplicationUpdateResult(cmd, o, applicationUpdateResultFor(record, updateOutcomeRefused, updateRefusedRollback, err.Error()), err)
	}
	converge, err := applicationReleaseConverge(ctx)
	if err != nil {
		return writeApplicationUpdateResult(cmd, o, applicationUpdateResultFor(record, updateOutcomeRefused, updateRefusedRollback, err.Error()), err)
	}
	if record.State != applicationrelease.StateRolledBack {
		var abandoned bool
		var rolled applicationrelease.Record
		if rolled, abandoned, err = rollbackApplicationRelease(ctx, wd, record.OperationID); err == nil {
			record = rolled
			if abandoned {
				return writeApplicationUpdateResult(cmd, o, applicationUpdateResultFor(record, updateOutcomeRolledBack, updateRollbackRequested, "the incomplete checkpoint was released; the unchanged application restarted"), nil)
			}
		}
	}
	if err == nil {
		if _, err = converge(); err == nil {
			record, err = finalizeApplicationRelease(ctx, wd, record.OperationID)
		}
	}
	if err != nil {
		result := applicationUpdateResultFor(record, updateOutcomeRollbackFailed, updateFailedRollback, err.Error())
		result.NextSteps = []string{"stackkit use-cases upgrade --status " + record.OperationID, "stackkit use-cases upgrade " + record.UseCaseRef + " --rollback " + record.OperationID + " --apply --owner-approve (repeat the rollback)"}
		return writeApplicationUpdateResult(cmd, o, result, err)
	}
	return writeApplicationUpdateResult(cmd, o, applicationUpdateResultFor(record, updateOutcomeRolledBack, updateRollbackRequested, ""), nil)
}

func rollbackFailedApplicationUpdate(ctx context.Context, cmd *cobra.Command, o useCaseUpgradeOptions, record applicationrelease.Record, reason string, failure error, converge func() (string, error)) error {
	wd := getWorkDir()
	rolled, abandoned, err := rollbackApplicationRelease(ctx, wd, record.OperationID)
	if err == nil {
		record = rolled
		switch {
		case abandoned:
		case injectedRollbackFault(record, reason):
			// A fixture capability fails the rollback of its own forced failure
			// after the prior data is restored and before the prior release is
			// applied: the record stays rolled-back and the application stays
			// stopped. A real forward failure always takes the normal recovery.
			err = fmt.Errorf("test fault %s of capability %s: the prior release was not applied", applicationrelease.TestFaultRollback, record.Managed.CapabilityID)
		default:
			if _, err = converge(); err == nil {
				record, err = finalizeApplicationRelease(ctx, wd, record.OperationID)
			}
		}
	}
	if err != nil {
		result := applicationUpdateResultFor(record, updateOutcomeRollbackFailed, reason, failure.Error()+"; rollback: "+err.Error())
		result.NextSteps = []string{"stackkit use-cases upgrade --status " + record.OperationID, "stackkit use-cases upgrade --rollback " + record.OperationID + " --owner-approve (repeat the rollback)"}
		if injectedRollbackFault(record, reason) {
			// The prior data and intent are back; only the prior release is not
			// applied yet, and a rolled-back record takes no second rollback.
			result.NextSteps = []string{
				"stackkit generate && stackkit apply --auto-approve && stackkit verify (start the prior release on the restored data)",
				"stackkit use-cases upgrade --finalize " + record.OperationID + " --owner-approve (then remove the retained data)",
			}
		}
		return writeApplicationUpdateResult(cmd, o, result, errors.Join(failure, err))
	}
	return writeApplicationUpdateResult(cmd, o, applicationUpdateResultFor(record, updateOutcomeRolledBack, reason, failure.Error()), failure)
}

// applicationReleaseTestFault is the forced-failure stage a fixture
// capability named, or "" for every real update.
func applicationReleaseTestFault(record applicationrelease.Record) string {
	if record.Managed == nil {
		return ""
	}
	return record.Managed.TestFault
}

// injectedRollbackFault reports whether this rollback follows the forced
// failure of a fixture capability whose stage is rollback.
func injectedRollbackFault(record applicationrelease.Record, reason string) bool {
	return reason == updateTestFaultInjected && applicationReleaseTestFault(record) == applicationrelease.TestFaultRollback
}

// runApplicationReleaseOverrides reports every release override of the
// applied plan and whether this release keeps it (its pin runs) or
// supersedes it (the StackKits default is at or above it).
func runApplicationReleaseOverrides(cmd *cobra.Command, o useCaseUpgradeOptions) error {
	applied, err := inspectNativeV2AppliedAuthority(cmd.Context(), getWorkDir(), specFile)
	if err != nil {
		return fmt.Errorf("release overrides are read from the current applied plan: %w", err)
	}
	var document struct {
		Workloads []struct {
			ID          string         `json:"id"`
			Settings    map[string]any `json:"settings"`
			Alternative struct {
				ModuleRef string `json:"moduleRef"`
			} `json:"alternative"`
		} `json:"workloads"`
	}
	if err := json.Unmarshal(applied.Plan.Canonical(), &document); err != nil {
		return err
	}
	overrides := []map[string]any{}
	for _, workload := range document.Workloads {
		raw, present := workload.Settings[resolvedplan.ComponentReleaseSetting]
		if !present {
			continue
		}
		entry := map[string]any{"workloadRef": workload.ID, "moduleRef": workload.Alternative.ModuleRef}
		override, ok := resolvedplan.DecodeComponentReleaseSetting(raw)
		choice, choiceOK := architecturev2renderer.WorkloadReleaseChoice(workload.Alternative.ModuleRef)
		if !ok || !choiceOK {
			entry["state"] = "invalid"
			overrides = append(overrides, entry)
			continue
		}
		entry["version"], entry["ref"], entry["digest"], entry["tested"] = override.Version, override.Ref, override.Digest, override.Tested
		entry["defaultRelease"] = choice.Admitted[0].Release
		state, err := resolvedplan.EvaluateComponentRelease(choice, override)
		switch {
		case err != nil:
			entry["state"], entry["reason"] = "invalid", err.Error()
		case state == resolvedplan.ComponentReleaseApplied:
			entry["state"] = "kept"
		default:
			entry["state"] = "superseded"
		}
		overrides = append(overrides, entry)
	}
	if o.json {
		return writeCommandResult(cmd, cmd.CommandPath(), map[string]any{"apiVersion": "stackkit.application-release-overrides/v1", "overrides": overrides})
	}
	if len(overrides) == 0 {
		printInfo("No application release overrides")
	}
	for _, entry := range overrides {
		printInfo("%s: %v %v (default %v)", entry["workloadRef"], entry["version"], entry["state"], entry["defaultRelease"])
	}
	return nil
}
