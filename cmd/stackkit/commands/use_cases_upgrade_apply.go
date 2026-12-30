package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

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
	VerifiedRuntime *verifiedApplicationRuntime `json:"verified_runtime,omitempty"`
	APIVersion      string                      `json:"apiVersion"`
	Outcome         string                      `json:"update_outcome"`
	Reason          string                      `json:"reason_code,omitempty"`
	Message         string                      `json:"message,omitempty"`
	OperationID     string                      `json:"operation_id,omitempty"`
	WorkloadRef     string                      `json:"workload_ref,omitempty"`
	State           applicationrelease.State    `json:"operation_state,omitempty"`
	Tested          *bool                       `json:"target_tested,omitempty"`
	Prior           *applicationUpdateRelease   `json:"prior,omitempty"`
	Target          *applicationUpdateRelease   `json:"target,omitempty"`
	NextSteps       []string                    `json:"next_steps,omitempty"`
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
	// ComponentRef and DatabaseProduct name the companion database or cache
	// the operation moves; prior and target are then its versions.
	// DatabaseVerification counts what was compared when its data was
	// imported into the new version.
	ComponentRef         string                                   `json:"component_ref,omitempty"`
	DatabaseProduct      string                                   `json:"database_product,omitempty"`
	DatabaseVerification *applicationrelease.DatabaseVerification `json:"database_verification,omitempty"`
	// Lifecycle is the account of the application setup after the change.
	Lifecycle *lifecycleTiersReport `json:"lifecycle,omitempty"`
}

func applicationUpdateResultFor(record applicationrelease.Record, outcome, reason, message string) applicationUpdateResult {
	tested := !record.TargetUntested
	capabilityID := ""
	if record.Managed != nil {
		capabilityID = record.Managed.CapabilityID
	}
	return applicationUpdateResult{
		ComponentRef: record.ComponentRef, DatabaseProduct: record.DatabaseProduct, DatabaseVerification: record.DatabaseVerification,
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
		if result.State == applicationrelease.StateAbandoned {
			printSuccess("%s", result.Message)
			return nil
		}
		printSuccess("Returned %s to %s with its checkpoint data; the rollback is finalized", result.WorkloadRef, result.Prior.Version)
		return nil
	}
	if result.Outcome == updateOutcomeRefused && result.State == applicationrelease.StateAbandoned {
		printInfo("The update did not start: its data could not be saved first. %s runs %s unchanged.", result.WorkloadRef, result.Prior.Version)
	}
	printInfo("Update outcome: %s (%s)", result.Outcome, result.Reason)
	for _, step := range result.NextSteps {
		printInfo("Next: %s", step)
	}
	return cause
}

// Only a confirmed failure starts automatic recovery. Killing Apply at its
// deadline does not prove that the work it started on the node has stopped.
func applyApplicationRelease(ctx, command context.Context, cmd *cobra.Command, o useCaseUpgradeOptions, record applicationrelease.Record, prepared *preparedGeneration, failure error) error {
	executable, err := os.Executable()
	if err != nil {
		return writeApplicationRollbackFailure(cmd, o, record, updateFailedRollback, err)
	}
	reason := updateFailedCheckpoint
	if failure != nil {
		reason = databaseMoveReason(failure)
	}
	if failure == nil && record.State == applicationrelease.StateCheckpointed {
		reason, failure = applicationReleaseConverge(ctx, executable, prepared)
		if failure == nil && applicationReleaseTestFault(record) != "" {
			// A fixture capability fails the update after the target release
			// passed its live verify, so the real rollback runs from here.
			reason, failure = updateTestFaultInjected, fmt.Errorf("test fault %s of capability %s: the update is failed after its live verify passed", applicationReleaseTestFault(record), record.Managed.CapabilityID)
		}
		if failure == nil {
			proof, err := verifyAppliedAutomaticTarget(command, record)
			if err != nil {
				// A missing or replaced container is ambiguous. Retain the
				// checkpoint rather than overwriting a possible owner change.
				held := applicationUpdateResultFor(record, "outcome_unknown", "runtime_unverified", err.Error())
				return writeApplicationUpdateResult(cmd, o, held, err)
			}
			lifecycle := followReleaseChange(command, getWorkDir())
			result := applicationUpdateResultFor(record, updateOutcomeUpdated, "", "")
			result.VerifiedRuntime, result.Lifecycle = proof, lifecycle
			accepts := "; the next update of " + record.WorkloadRef + " accepts it too"
			if record.ComponentRef != "" {
				accepts = "; an update of " + record.WorkloadRef + " waits for it"
			}
			result.NextSteps = []string{
				"stackkit use-cases upgrade " + record.UseCaseRef + " --rollback " + record.OperationID + " --apply --owner-approve (return to " + record.PriorRelease + " with its checkpoint data)",
				"stackkit use-cases upgrade --finalize " + record.OperationID + " --owner-approve (accept and remove the retained data" + accepts + ")",
			}
			return writeApplicationUpdateResult(cmd, o, result, nil)
		}
	}
	if failure == nil {
		failure = fmt.Errorf("release operation %s is %s", record.OperationID, record.State)
	}
	var child *exec.ExitError
	interrupted := errors.As(failure, &child) && !child.Exited()
	// The checkpoint runs only in containers this command names, and the
	// rollback removes them before it touches a volume. Generation runs in this
	// process and verification only reads. A deadline in any of them leaves
	// nothing running on the node; only Apply may still work there.
	if reason != updateFailedApply && command.Err() == nil {
		interrupted = false
	} else if ctx.Err() != nil || command.Err() != nil || (interrupted && (!o.automatic || reason != updateFailedApply || record.RunningIntent == nil)) {
		return writeApplicationRollbackFailure(cmd, o, record, reason, fmt.Errorf("update interrupted, automatic rollback not started: %w", failure))
	}
	rolled, end, err := completeApplicationRollback(command, record, executable, reason, interrupted)
	if err != nil {
		if errors.Is(err, errReleasePackage) {
			return writeApplicationUpdateResult(cmd, o, applicationUpdateResultFor(record, "outcome_unknown", updateRefusedPackage, err.Error()), err)
		}
		if errors.Is(err, errReleaseRecoveryHeld) {
			return writeApplicationUpdateResult(cmd, o, applicationUpdateResultFor(record, "outcome_unknown", "recovery_held", err.Error()), err)
		}
		return writeApplicationRollbackFailure(cmd, o, record, reason, errors.Join(failure, fmt.Errorf("rollback: %w", err)))
	}
	outcome := updateOutcomeRolledBack
	if rolled.State == applicationrelease.StateAbandoned && !o.automatic && record.ComponentRef == "" {
		// No restore point could be made, so the new version never started: the
		// application only paused. An automatic update keeps its outcome, because
		// Homelab holds back a repetition only after one that is not a refusal.
		outcome = updateOutcomeRefused
	}
	result := applicationUpdateResultFor(rolled, outcome, reason, failure.Error())
	result.VerifiedRuntime, result.Lifecycle = end.runtime, end.lifecycle
	return writeApplicationUpdateResult(cmd, o, result, failure)
}

// applicationReleaseConverge installs a prepared generation and brings the node
// to it. Each step takes the lifecycle lock. The caller supplies the deadline
// of the phase being run, so rollback never reuses the target's shorter budget.
func applicationReleaseConverge(ctx context.Context, executable string, prepared *preparedGeneration) (string, error) {
	wd := getWorkDir()
	if err := prepared.install(ctx, wd); err != nil {
		return updateFailedGenerate, err
	}
	runner := upgradelifecycle.ExecRunner{}
	for _, step := range []struct {
		reason string
		args   []string
	}{
		// The set-up steps after an Apply resolve the plan several times. They
		// belong to no application and must not use up the time of the update.
		{updateFailedApply, []string{"apply", "--auto-approve", "--defer-follow-up"}},
		{updateFailedVerify, []string{"verify"}},
	} {
		// Without time for the step nothing of it was started.
		if err := ctx.Err(); err != nil {
			return updateRefusedTime, err
		}
		if _, err := runner.Run(ctx, executable, append(publicUpgradeCommandPrefix(wd, specFile), step.args...), wd); err != nil {
			return step.reason, err
		}
	}
	return "", nil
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
	// A stopping Guard does not end the way back halfway; an interrupt does.
	terminated := make(chan os.Signal, 1)
	signal.Notify(terminated, syscall.SIGTERM)
	defer signal.Stop(terminated)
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
	executable, err := os.Executable()
	if err != nil {
		return writeApplicationUpdateResult(cmd, o, applicationUpdateResultFor(record, updateOutcomeRefused, updateRefusedRollback, err.Error()), err)
	}
	rolled, end, err := completeApplicationRollback(ctx, record, executable, updateRollbackRequested, false)
	if err != nil {
		if errors.Is(err, errReleasePackage) {
			return writeApplicationUpdateResult(cmd, o, applicationUpdateResultFor(record, updateOutcomeRefused, updateRefusedPackage, err.Error()), err)
		}
		return writeApplicationRollbackFailure(cmd, o, record, updateFailedRollback, err)
	}
	message := ""
	if rolled.State == applicationrelease.StateAbandoned {
		message = "The incomplete checkpoint was released and the unchanged application restarted."
	}
	result := applicationUpdateResultFor(rolled, updateOutcomeRolledBack, updateRollbackRequested, message)
	result.VerifiedRuntime, result.Lifecycle = end.runtime, end.lifecycle
	return writeApplicationUpdateResult(cmd, o, result, nil)
}

// applicationRollbackEnd is what a finished rollback proved and set up again.
type applicationRollbackEnd struct {
	runtime   *verifiedApplicationRuntime
	lifecycle *lifecycleTiersReport
}

// Requested and automatic rollback take the same path. A rolled-back record
// already has its original data, even when restarting the prior release failed.
// The prior application starts first; its plan and the apply receipt follow.
func completeApplicationRollback(ctx context.Context, record applicationrelease.Record, executable, reason string, interrupted bool) (applicationrelease.Record, applicationRollbackEnd, error) {
	var end applicationRollbackEnd
	if err := ctx.Err(); err != nil {
		return record, end, err
	}
	wd := getWorkDir()
	if record.State != applicationrelease.StateRolledBack {
		rolled, abandoned, err := rollbackApplicationRelease(ctx, wd, record.OperationID, record.State, interrupted)
		if err != nil || abandoned {
			return rolled, end, err
		}
		record = rolled
	} else if err := checkApplicationReleasePackage(ctx, wd, record); err != nil {
		return record, end, err
	}
	if injectedRollbackFault(record, reason) {
		return record, end, fmt.Errorf("test fault %s of capability %s: the prior release was not applied", applicationrelease.TestFaultRollback, record.Managed.CapabilityID)
	}
	resumed := resumePriorApplication(ctx, wd, record)
	prior, err := prepareActiveGeneration(ctx, wd)
	if err == nil {
		_, err = applicationReleaseConverge(ctx, executable, prior)
	}
	if err != nil {
		return record, end, errors.Join(err, resumed)
	}
	awaitApplicationHealth(ctx, record, record.PriorImage)
	finalized, proof, err := finalizeApplicationRelease(ctx, wd, record.OperationID)
	end.runtime = proof
	if err == nil {
		end.lifecycle = followReleaseChange(ctx, wd)
	}
	return finalized, end, err
}

// followReleaseChange runs the set-up steps its Apply left out, after the change
// is recorded: its outcome does not wait for them. With little time left the
// next Apply runs them, and the timer the backup.
func followReleaseChange(ctx context.Context, wd string) *lifecycleTiersReport {
	if deadline, bounded := ctx.Deadline(); bounded && time.Until(deadline) < 5*time.Minute {
		printWarning("the local backup, the network watch and the application owners follow this change with the next `stackkit apply`")
		return nil
	}
	lifecycle, err := followConvergedApply(ctx, wd)
	if err != nil {
		printWarning("Application update post-apply outcome could not be completed: %v", err)
	}
	return lifecycle
}

// A failed write can return an empty record. Keep the operation identity
// and report only a state read back from the signed journal after the error.
func writeApplicationRollbackFailure(cmd *cobra.Command, o useCaseUpgradeOptions, record applicationrelease.Record, reason string, cause error) error {
	stored, err := applicationrelease.Read(getWorkDir(), record.OperationID)
	if err == nil {
		record = stored
	} else {
		record.State = ""
		cause = errors.Join(cause, errors.New("release state could not be verified, check the operation before continuing"))
	}
	result := applicationUpdateResultFor(record, updateOutcomeRollbackFailed, reason, cause.Error())
	result.NextSteps = []string{"stackkit use-cases upgrade --status " + record.OperationID}
	if err == nil && record.Open() {
		warning := "Confirm the previous work has stopped before retrying."
		if record.State == applicationrelease.StateCheckpointed || record.State == applicationrelease.StateRollbackStarted {
			warning += " Restoring the checkpoint discards later writes."
		}
		standing := applicationReleaseStandingOf(cmd.Context(), record)
		if !o.json {
			printInfo("%s %s", standing.Message, warning)
		}
		result.Message = standing.Message + " " + warning + " " + result.Message
		result.NextSteps = append(result.NextSteps, standing.Next...)
	}
	return writeApplicationUpdateResult(cmd, o, result, cause)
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
		overrides = append(overrides, databaseReleaseOverrides(workload.ID, workload.Alternative.ModuleRef, workload.Settings)...)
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
		name := entry["workloadRef"]
		if component, ok := entry["componentRef"]; ok {
			name = fmt.Sprintf("%v %v", name, component)
		}
		printInfo("%v: %v %v (default %v)", name, entry["version"], entry["state"], entry["defaultRelease"])
	}
	return nil
}
