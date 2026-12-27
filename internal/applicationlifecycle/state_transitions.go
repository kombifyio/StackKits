package applicationlifecycle

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

func (store Store) Transition(contract Contract, request TransitionRequest) (State, error) {
	if request.Status == StatusRunning {
		// Resuming an operation makes this process its owner: hold the lease
		// before it is running again, and fail closed while another live
		// process holds it.
		if err := store.ensureOperationLease(request.ID); err != nil {
			return State{}, err
		}
	}
	state, err := store.transitionRecorded(contract, request)
	if err != nil && request.Status == StatusRunning {
		store.releaseOperationLease(request.ID)
	}
	if err == nil && request.Status != StatusRunning {
		// An outcome is recorded: this process no longer owns a running
		// operation for this workload.
		store.releaseOperationLease(request.ID)
	}
	return state, err
}

func (store Store) transitionRecorded(contract Contract, request TransitionRequest) (State, error) {
	return store.mutate(contract, func(state *State) error {
		index := operationIndex(*state, request.ID)
		if index < 0 {
			return errors.New("application lifecycle operation was not found")
		}
		operation := state.Operations[index]
		if index != len(state.Operations)-1 || state.CurrentOperation != operation.ID {
			return errors.New("only the current application lifecycle operation may transition")
		}
		if operation.Authority != authorityFromContract(contract) || state.Authority != operation.Authority {
			return errors.New("application lifecycle operation belongs to different ResolvedPlan authority")
		}
		if operation.Status == StatusRecoveryRequired && request.Status == StatusRunning &&
			request.ConfirmManualRecovery && operation.Stage == "setup" && operation.OperationRef == setupOperationRef {
			// Explicit manual recovery confirmation (--confirm-manual-recovery)
			// re-opens the recovery-required setup operation into running so
			// dispatch guards, signed setup result sealing, and terminal
			// transitions succeed cleanly under a live operation lease.
		} else if err := validateTransition(operation.Status, request.Status); err != nil {
			return err
		}
		if request.DataDeleted && (operation.Stage != "remove" || request.Status != StatusSucceeded) {
			return errors.New("deleted-data disposition requires a successful workload removal")
		}
		now := normalizedNow(request.Now)
		operation.DataDeleted = request.DataDeleted
		operation.Status = request.Status
		operation.UpdatedAt = now
		operation.Evidence = sortedUniqueEvidence(request.Evidence)
		operation.LastError = strings.TrimSpace(request.LastError)
		operation.RecoveryRef = strings.TrimSpace(request.RecoveryRef)
		switch request.Status {
		case StatusRunning:
			operation.Attempt++
			operation.CompletedAt = time.Time{}
			operation.Evidence = []Evidence{}
			operation.LastError = ""
			operation.RecoveryRef = ""
		case StatusSucceeded, StatusRecovered:
			if err := validateCompletedEvidence(contract.Stages[operation.Stage], operation.Evidence); err != nil {
				return err
			}
			operation.CompletedAt = now
		case StatusFailed:
			if operation.LastError == "" {
				return errors.New("failed application lifecycle operation requires a diagnostic")
			}
			operation.CompletedAt = now
		case StatusBootstrapDegraded:
			if operation.LastError == "" {
				return errors.New("bootstrap_degraded application lifecycle operation requires a diagnostic")
			}
			operation.CompletedAt = now
		case StatusSkippedCleanRollout:
			operation.CompletedAt = now
		case StatusRecoveryRequired:
			if operation.LastError == "" || operation.RecoveryRef == "" {
				return errors.New("recovery-required operation needs a diagnostic and recovery reference")
			}
		}
		if request.Status != StatusSucceeded && request.Status != StatusRecovered {
			if err := validatePartialEvidence(contract.Stages[operation.Stage], operation.Evidence); err != nil {
				return err
			}
		}
		operation.Digest = operationDigest(operation)
		state.Operations[index] = operation
		return nil
	})
}

func validateTransition(from, to string) error {
	allowed := false
	switch from {
	case StatusRunning:
		allowed = to == StatusSucceeded || to == StatusFailed || to == StatusBootstrapDegraded || to == StatusSkippedCleanRollout || to == StatusRecoveryRequired
	case StatusFailed:
		allowed = to == StatusRunning || to == StatusRecoveryRequired
	case StatusBootstrapDegraded:
		allowed = to == StatusRunning || to == StatusRecoveryRequired
	case StatusSkippedCleanRollout:
		allowed = to == StatusRunning
	case StatusRecoveryRequired:
		allowed = to == StatusSucceeded || to == StatusRecovered
	case StatusRecovered:
		allowed = to == StatusRunning
	}
	if !allowed {
		return fmt.Errorf("application lifecycle transition %s -> %s is not allowed", from, to)
	}
	return nil
}

// RecordBootstrapDegraded records a Tier-2 automatic app personalization
// degradation for the current Plan without disturbing Core/Tier-1 runtime
// state. The application stays private/setup-pending behind Access Gate until
// retried via `stackkit retry-appsetup` or `stackkit setup`.
func (store Store) RecordBootstrapDegraded(contract Contract, reason string, now time.Time) (State, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "Tier-2 automatic app personalization did not complete; application remains private behind Access Gate"
	}
	return store.recordTier2SetupStatus(contract, StatusBootstrapDegraded, reason, now)
}

// RecordSkippedCleanRollout records that Clean Rollout explicitly skipped
// Tier-2 automatic app personalization, keeping the application private behind
// Access Gate for its own first-run wizard.
func (store Store) RecordSkippedCleanRollout(contract Contract, reason string, now time.Time) (State, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "Clean Rollout skipped Tier-2 automatic app personalization; application remains private behind Access Gate for its own first-run wizard"
	}
	return store.recordTier2SetupStatus(contract, StatusSkippedCleanRollout, reason, now)
}

// NeedsAppSetupRetry reports whether the workload's latest current-authority
// setup operation is in a retryable degraded or failed state.
func (store Store) NeedsAppSetupRetry(contract Contract) (bool, Operation, error) {
	state, err := store.Load(contract)
	if err != nil {
		return false, Operation{}, err
	}
	authority := authorityFromContract(contract)
	for index := len(state.Operations) - 1; index >= 0; index-- {
		op := state.Operations[index]
		if op.DataDeleted {
			return true, Operation{}, nil
		}
		if op.Stage != "setup" || op.OperationRef != "stackkit.setup" || op.Authority != authority {
			continue
		}
		if op.Status == StatusBootstrapDegraded || op.Status == StatusFailed {
			return true, op, nil
		}
		return false, op, nil
	}
	return false, Operation{}, nil
}

func (store Store) recordTier2SetupStatus(contract Contract, targetStatus, note string, now time.Time) (State, error) {
	now = normalizedNow(now)
	state, err := store.Load(contract)
	if err != nil {
		return State{}, err
	}
	authority := authorityFromContract(contract)
	if current := currentOperation(state); current != nil &&
		current.Stage == "setup" && current.OperationRef == "stackkit.setup" && current.Authority == authority {
		switch current.Status {
		case StatusRunning:
			return store.Transition(contract, TransitionRequest{
				ID:        current.ID,
				Status:    targetStatus,
				LastError: note,
				Now:       now,
			})
		case StatusFailed, StatusBootstrapDegraded, StatusSkippedCleanRollout:
			if _, err := store.Transition(contract, TransitionRequest{ID: current.ID, Status: StatusRunning, Now: now}); err != nil {
				return State{}, err
			}
			return store.Transition(contract, TransitionRequest{
				ID:        current.ID,
				Status:    targetStatus,
				LastError: note,
				Now:       now,
			})
		}
	}
	opID, err := NewOperationID("stackkit.setup")
	if err != nil {
		return State{}, err
	}
	if _, err := store.Begin(contract, BeginRequest{
		ID:           opID,
		Stage:        "setup",
		OperationRef: "stackkit.setup",
		Now:          now,
	}); err != nil {
		return State{}, err
	}
	return store.Transition(contract, TransitionRequest{
		ID:        opID,
		Status:    targetStatus,
		LastError: note,
		Now:       now,
	})
}

func sortedUniqueEvidence(values []Evidence) []Evidence {
	seen := make(map[string]struct{}, len(values))
	result := make([]Evidence, 0, len(values))
	for _, value := range values {
		value.Kind = strings.TrimSpace(value.Kind)
		value.Ref = strings.TrimSpace(value.Ref)
		value.Digest = strings.TrimSpace(value.Digest)
		key := value.Kind + "\x00" + value.Ref + "\x00" + value.Digest
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, value)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Kind != result[j].Kind {
			return result[i].Kind < result[j].Kind
		}
		if result[i].Ref != result[j].Ref {
			return result[i].Ref < result[j].Ref
		}
		return result[i].Digest < result[j].Digest
	})
	return result
}

func validateCompletedEvidence(stage StageContract, evidence []Evidence) error {
	if err := validatePartialEvidence(stage, evidence); err != nil {
		return err
	}
	if len(evidence) != len(stage.Evidence) {
		return fmt.Errorf("completed application lifecycle stage %q requires its exact evidence set", stage.Name)
	}
	have := make(map[string]struct{}, len(evidence))
	for _, item := range evidence {
		have[item.Kind] = struct{}{}
	}
	for _, kind := range stage.Evidence {
		if _, ok := have[kind]; !ok {
			return fmt.Errorf("completed application lifecycle stage %q is missing %q evidence", stage.Name, kind)
		}
	}
	return nil
}

func validatePartialEvidence(stage StageContract, evidence []Evidence) error {
	allowed := make(map[string]struct{}, len(stage.Evidence))
	for _, kind := range stage.Evidence {
		allowed[kind] = struct{}{}
	}
	seen := make(map[string]struct{}, len(evidence))
	for _, item := range evidence {
		if _, ok := allowed[item.Kind]; !ok {
			return fmt.Errorf("application lifecycle stage %q does not admit %q evidence", stage.Name, item.Kind)
		}
		if _, duplicate := seen[item.Kind]; duplicate {
			return fmt.Errorf("application lifecycle stage %q contains duplicate %q evidence", stage.Name, item.Kind)
		}
		seen[item.Kind] = struct{}{}
		if item.Ref == "" || len(item.Ref) > 1024 || strings.ContainsAny(item.Ref, "\x00\r\n") {
			return fmt.Errorf("application lifecycle %q evidence reference is invalid", item.Kind)
		}
		if !digestPattern.MatchString(item.Digest) {
			return fmt.Errorf("application lifecycle %q evidence digest is invalid", item.Kind)
		}
	}
	return nil
}
