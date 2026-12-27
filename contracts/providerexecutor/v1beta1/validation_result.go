package providerexecutor

import (
	"context"
	"fmt"
	"strings"
)

// ValidateAppend verifies a receipt before appending it after previous. It
// enforces hash-chain, sequence, time, phase-transition, and resource-graph
// continuity in addition to the standalone receipt invariants.
func ValidateAppend(ctx context.Context, command Command, previous, next Receipt, verifier EvidenceVerifier) error {
	if err := previous.ValidateFor(ctx, command, verifier); err != nil {
		return err
	}
	if err := next.ValidateFor(ctx, command, verifier); err != nil {
		return err
	}
	return validateAppendChain(command, previous, next)
}

func validateAppendChain(command Command, previous, next Receipt) error {
	previous = normalizeReceipt(previous)
	next = normalizeReceipt(next)
	if next.Sequence != previous.Sequence+1 {
		return invalidReceipt("sequence must increase by exactly one")
	}
	if next.PreviousReceiptDigest != previous.ReceiptDigest {
		return invalidReceipt("previous_receipt_digest does not match prior receipt")
	}
	if next.IssuedAt.Before(previous.IssuedAt) {
		return invalidReceipt("issued_at must be monotone")
	}
	if next.Phase == previous.Phase {
		if !next.PhaseEnteredAt.Equal(previous.PhaseEnteredAt) {
			return invalidReceipt("same-phase append must retain phase_entered_at")
		}
	} else if !next.PhaseEnteredAt.Equal(next.IssuedAt) {
		return invalidReceipt("phase transition must set phase_entered_at to issued_at")
	}
	if next.Phase == previous.Phase &&
		(previous.Status != StatusPending || next.Status != StatusPending) {
		return invalidReceipt("same-phase transitions require pending status on both receipts")
	}
	if err := ValidateTransition(command.Operation, previous.Phase, next.Phase); err != nil {
		return invalidReceipt("%v", err)
	}
	if err := validateGraphContinuity(previous.Resources, next.Resources); err != nil {
		return err
	}
	if command.Operation == OperationDecommission && previous.Phase == PhaseAbsencePending && next.Phase == PhaseAbsent {
		for _, resource := range next.Resources {
			if !hasDefinitiveAbsenceEvidenceAtOrAfter(resource.Evidence, previous.PhaseEnteredAt) {
				return fmt.Errorf("%w: resource %q has no provider-native absence evidence collected after absence_pending began", ErrAbsenceProofRequired, resource.BindingID)
			}
		}
	}
	return nil
}

func validateOperationResult(command Command, receipt Receipt) error {
	if receipt.Status != StatusSucceeded {
		return nil
	}
	switch command.Operation {
	case OperationPlan:
		if receipt.Phase != PhasePlanned || len(receipt.Resources) != 0 {
			return invalidReceipt("successful plan must be planned without resource bindings")
		}
	case OperationProvision:
		if receipt.Phase != PhasePresent || len(receipt.Resources) == 0 {
			return invalidReceipt("successful provision must retain a present resource graph")
		}
		if err := requireUniformObservation(receipt.Resources, ObservationPresent); err != nil {
			return err
		}
	case OperationReconcile, OperationStart, OperationStop, OperationWake, OperationBackup, OperationRestore:
		if receipt.Phase != PhasePresent {
			return invalidReceipt("successful %s must be in present phase", command.Operation)
		}
		if err := validateExactTargetCoverage(command.Targets, receipt.Resources); err != nil {
			return err
		}
		if err := requireUniformObservation(receipt.Resources, ObservationPresent); err != nil {
			return err
		}
	case OperationObserve:
		if receipt.Phase != PhasePresent && receipt.Phase != PhaseAbsent {
			return invalidReceipt("successful observe must resolve presence or absence")
		}
		if err := validateExactTargetCoverage(command.Targets, receipt.Resources); err != nil {
			return err
		}
		want := ObservationPresent
		if receipt.Phase == PhaseAbsent {
			want = ObservationAbsent
		}
		if err := requireUniformObservation(receipt.Resources, want); err != nil {
			return err
		}
		for _, resource := range receipt.Resources {
			if !hasDefinitiveEvidence(resource.Evidence, want) {
				return invalidReceipt("observed resource %q requires definitive evidence", resource.BindingID)
			}
		}
	case OperationDecommission:
		if receipt.Phase != PhaseAbsent {
			return invalidReceipt("successful decommission must be in absent phase")
		}
		if err := validateExactTargetCoverage(command.Targets, receipt.Resources); err != nil {
			return err
		}
		if err := requireUniformObservation(receipt.Resources, ObservationAbsent); err != nil {
			return err
		}
		for _, resource := range receipt.Resources {
			if resource.Cleanup != CleanupComplete {
				return invalidReceipt("decommissioned resource %q must have complete cleanup", resource.BindingID)
			}
		}
	}
	return nil
}

func requireUniformObservation(resources []ResourceBinding, want ObservationState) error {
	for _, resource := range resources {
		if resource.Observation != want {
			return invalidReceipt("resource %q observation is %q, want %q", resource.BindingID, resource.Observation, want)
		}
	}
	return nil
}

func validateExactTargetCoverage(targets []ResourceTarget, resources []ResourceBinding) error {
	if len(resources) != len(targets) {
		return invalidReceipt("resource graph must exactly cover command targets")
	}
	byBinding := make(map[string]ResourceBinding, len(resources))
	for _, resource := range resources {
		byBinding[resource.BindingID] = resource
	}
	for _, target := range targets {
		resource, ok := byBinding[target.BindingID]
		if !ok || !sameResourceIdentity(target, resource) {
			return invalidReceipt("resource %q does not exactly match its command target", target.BindingID)
		}
	}
	return nil
}

// validateTargetSubset permits partial progress for a target-bound operation,
// but never lets a receipt bind a resource not explicitly authorized by the
// command. Successful terminal operations apply the stricter exact-coverage
// rule above.
func validateTargetSubset(targets []ResourceTarget, resources []ResourceBinding) error {
	byBinding := make(map[string]ResourceTarget, len(targets))
	for _, target := range targets {
		byBinding[target.BindingID] = target
	}
	for _, resource := range resources {
		target, ok := byBinding[resource.BindingID]
		if !ok || !sameResourceIdentity(target, resource) {
			return invalidReceipt("resource %q is not an authorized command target", resource.BindingID)
		}
	}
	return nil
}

func targetBoundOperation(operation Operation) bool {
	return operation == OperationObserve || operation == OperationReconcile || operation == OperationDecommission || managedOnlyOperation(operation)
}

func sameResourceIdentity(target ResourceTarget, resource ResourceBinding) bool {
	return target.BindingID == resource.BindingID && target.Kind == resource.Kind &&
		target.NativeRef == resource.NativeRef && target.ParentBindingID == resource.ParentBindingID &&
		target.OwnershipHash == resource.OwnershipHash && target.Disposition == resource.Disposition
}

func validateStatusPhase(receipt Receipt) error {
	if receipt.Reason != nil {
		if !validCode(receipt.Reason.Code) {
			return invalidReceipt("reason code is invalid")
		}
	}
	switch receipt.Status {
	case StatusPending:
		if receipt.Phase == PhaseFailed || receipt.Phase == PhaseDenied || receipt.Phase == PhasePresent || receipt.Phase == PhaseAbsent || receipt.Phase == PhasePlanned {
			return invalidReceipt("pending status cannot use terminal phase %q", receipt.Phase)
		}
		if receipt.Reason != nil {
			return invalidReceipt("pending receipt must not contain a terminal reason")
		}
	case StatusSucceeded:
		if receipt.Reason != nil {
			return invalidReceipt("successful receipt must not contain a failure reason")
		}
	case StatusFailed:
		if receipt.Phase != PhaseFailed || receipt.Reason == nil {
			return invalidReceipt("failed receipt requires failed phase and reason")
		}
	case StatusDenied:
		if receipt.Phase != PhaseDenied || receipt.Reason == nil || len(receipt.Resources) != 0 {
			return invalidReceipt("denied receipt requires denied phase, reason, and no resource bindings")
		}
	}
	return nil
}

func validateAdapterExecutionResult(result ExecutionResult) error {
	if err := preflightReceiptBounds(Receipt{Resources: result.Resources, Reason: result.Reason}); err != nil {
		return err
	}
	if result.Status == StatusDenied {
		return invalidReceipt("executors must not return denied; admission denial must use DenyReceipt before invocation")
	}
	switch result.Status {
	case StatusPending, StatusSucceeded:
		if result.Reason != nil {
			return invalidReceipt("non-failed executor result must not contain a reason")
		}
	case StatusFailed:
		if result.Reason == nil || !IsProviderReasonCode(strings.TrimSpace(result.Reason.Code)) {
			return invalidReceipt("failed executor result requires a canonical provider reason")
		}
	default:
		return invalidReceipt("executor returned invalid status %q", result.Status)
	}
	return nil
}
