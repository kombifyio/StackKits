package providerexecutor

import (
	"context"
	"strings"
	"time"
)

// sealReceiptEnvelope normalizes and hashes one structurally valid receipt. It stays
// private because sealing alone cannot prove that a sequence > 1 entry follows
// the durable ledger head; public mutation paths must use InitialReceipt,
// AssembleReceipt, or DenyReceipt.
func sealReceiptEnvelope(ctx context.Context, command Command, receipt Receipt, verifier EvidenceVerifier) (Receipt, error) {
	if err := validateContext(ctx); err != nil {
		return Receipt{}, err
	}
	if err := preflightReceiptBounds(receipt); err != nil {
		return Receipt{}, err
	}
	if err := validateReceiptUTF8(receipt); err != nil {
		return Receipt{}, err
	}
	receipt = normalizeReceipt(receipt)
	if receipt.APIVersion == "" {
		receipt.APIVersion = APIVersion
	}
	digest, err := ComputeReceiptDigest(receipt)
	if err != nil {
		return Receipt{}, err
	}
	receipt.ReceiptDigest = digest
	if err := receipt.ValidateFor(ctx, command, verifier); err != nil {
		return Receipt{}, err
	}
	return receipt, nil
}

// InitialReceipt creates the coordinator-owned head of a new lifecycle chain.
// It is the only valid sequence-1 receipt. Homelab persists it before
// calling an Executor, then passes it to the executor as read-only execution
// context in an ExecutionRequest. The executor never mutates the ledger head.
func InitialReceipt(command Command, issuedAt time.Time) (Receipt, error) {
	receipt := Receipt{
		APIVersion:             APIVersion,
		OperationID:            command.OperationID,
		Operation:              command.Operation,
		TenantID:               command.TenantID,
		LeaseID:                command.LeaseID,
		LeaseRevision:          command.LeaseRevision,
		RuntimeServerID:        command.RuntimeServerID,
		ResourceGenerationID:   command.ResourceGenerationID,
		IdempotencyKey:         command.IdempotencyKey,
		ProviderID:             command.ProviderID,
		AdapterID:              command.AdapterID,
		CapabilitySnapshotHash: command.CapabilitySnapshotHash,
		CommandDigest:          command.CommandDigest,
		DesiredSpecHash:        command.DesiredSpecHash,
		Sequence:               1,
		Status:                 StatusPending,
		Phase:                  PhaseRequested,
		PhaseEnteredAt:         issuedAt,
		IssuedAt:               issuedAt,
	}
	return sealReceiptEnvelope(context.Background(), command, receipt, nil)
}

// Validate confirms that a coordinator is giving an adapter one sealed command
// and the current, valid receipt from that command's ledger chain.
func (request ExecutionRequest) Validate(ctx context.Context, verifier EvidenceVerifier) error {
	if err := validateContext(ctx); err != nil {
		return err
	}
	if err := request.Command.Validate(); err != nil {
		return err
	}
	return request.Previous.ValidateFor(ctx, request.Command, verifier)
}

// AssembleReceipt has no storage side effect. It lets Homelab's coordinator
// turn an adapter result into the next immutable receipt using the coordinator
// ledger head. Callers must persist the result only after this function
// succeeds; it seals and validates the candidate and its append transition.
func AssembleReceipt(ctx context.Context, request ExecutionRequest, result ExecutionResult, issuedAt time.Time, verifier EvidenceVerifier) (Receipt, error) {
	if err := request.Validate(ctx, verifier); err != nil {
		return Receipt{}, err
	}
	if err := validateAdapterExecutionResult(result); err != nil {
		return Receipt{}, err
	}
	return assembleReceipt(ctx, request, result, issuedAt, verifier)
}

// DenyReceipt creates the only valid denied entry without invoking an
// Executor. The durable head must still be pending/requested, proving that
// admission stopped before provider-side-effect custody began.
func DenyReceipt(ctx context.Context, request ExecutionRequest, reason Reason, issuedAt time.Time, verifier EvidenceVerifier) (Receipt, error) {
	if err := preflightReceiptBounds(Receipt{Reason: &reason}); err != nil {
		return Receipt{}, err
	}
	if err := request.Validate(ctx, verifier); err != nil {
		return Receipt{}, err
	}
	if request.Previous.Phase != PhaseRequested || request.Previous.Status != StatusPending {
		return Receipt{}, invalidReceipt("denial requires the pending/requested ledger head")
	}
	normalizedReasonCode := strings.TrimSpace(reason.Code)
	if !validCode(reason.Code) || IsProviderReasonCode(normalizedReasonCode) {
		return Receipt{}, invalidReceipt("denial requires a non-provider admission or policy reason code")
	}
	return assembleReceipt(ctx, request, ExecutionResult{
		Status: StatusDenied,
		Phase:  PhaseDenied,
		Reason: &reason,
	}, issuedAt, verifier)
}

func assembleReceipt(ctx context.Context, request ExecutionRequest, result ExecutionResult, issuedAt time.Time, verifier EvidenceVerifier) (Receipt, error) {
	command := request.Command
	previous := request.Previous
	if previous.Sequence >= MaxJSONSafeInteger {
		return Receipt{}, invalidReceipt("receipt sequence exhausted JSON-safe integer range")
	}
	phaseEnteredAt := issuedAt
	if result.Phase == previous.Phase {
		phaseEnteredAt = previous.PhaseEnteredAt
	}
	receipt := Receipt{
		APIVersion:             APIVersion,
		OperationID:            command.OperationID,
		Operation:              command.Operation,
		TenantID:               command.TenantID,
		LeaseID:                command.LeaseID,
		LeaseRevision:          command.LeaseRevision,
		RuntimeServerID:        command.RuntimeServerID,
		ResourceGenerationID:   command.ResourceGenerationID,
		IdempotencyKey:         command.IdempotencyKey,
		ProviderID:             command.ProviderID,
		AdapterID:              command.AdapterID,
		CapabilitySnapshotHash: command.CapabilitySnapshotHash,
		CommandDigest:          command.CommandDigest,
		DesiredSpecHash:        command.DesiredSpecHash,
		Sequence:               previous.Sequence + 1,
		PreviousReceiptDigest:  previous.ReceiptDigest,
		Status:                 result.Status,
		Phase:                  result.Phase,
		PhaseEnteredAt:         phaseEnteredAt,
		Resources:              result.Resources,
		Reason:                 result.Reason,
		IssuedAt:               issuedAt,
	}
	sealed, err := sealReceiptEnvelope(ctx, command, receipt, verifier)
	if err != nil {
		return Receipt{}, err
	}
	if err := validateAppendChain(command, previous, sealed); err != nil {
		return Receipt{}, err
	}
	return sealed, nil
}

// ValidateFor verifies receipt identity, graph integrity, lifecycle semantics,
// and attested provider-native evidence for every claimed absence.
func (receipt Receipt) ValidateFor(ctx context.Context, command Command, verifier EvidenceVerifier) error {
	if err := validateContext(ctx); err != nil {
		return err
	}
	if err := command.Validate(); err != nil {
		return err
	}
	if err := preflightReceiptBounds(receipt); err != nil {
		return err
	}
	if err := validateReceiptUTF8(receipt); err != nil {
		return err
	}
	if !isCanonicalReceipt(receipt) {
		return invalidReceipt("receipt must be canonical; seal it before validation or persistence")
	}
	if receipt.APIVersion != APIVersion || receipt.OperationID != command.OperationID ||
		receipt.Operation != command.Operation || receipt.TenantID != command.TenantID ||
		receipt.LeaseID != command.LeaseID || receipt.LeaseRevision != command.LeaseRevision ||
		receipt.RuntimeServerID != command.RuntimeServerID ||
		receipt.ResourceGenerationID != command.ResourceGenerationID ||
		receipt.IdempotencyKey != command.IdempotencyKey || receipt.ProviderID != command.ProviderID ||
		receipt.AdapterID != command.AdapterID ||
		receipt.CapabilitySnapshotHash != command.CapabilitySnapshotHash ||
		receipt.CommandDigest != command.CommandDigest {
		return invalidReceipt("receipt identity does not match command")
	}
	if receipt.DesiredSpecHash != command.DesiredSpecHash {
		return invalidReceipt("desired_spec_hash does not match command")
	}
	if receipt.IssuedAt.IsZero() || receipt.IssuedAt.Before(command.RequestedAt) {
		return invalidReceipt("issued_at must be at or after requested_at")
	}
	if receipt.PhaseEnteredAt.IsZero() || receipt.PhaseEnteredAt.Before(command.RequestedAt) || receipt.PhaseEnteredAt.After(receipt.IssuedAt) {
		return invalidReceipt("phase_entered_at must be within command and receipt time bounds")
	}
	if !validJSONInteger(receipt.LeaseRevision) {
		return invalidReceipt("lease_revision must be between 1 and %d", MaxJSONSafeInteger)
	}
	if !validJSONInteger(receipt.Sequence) {
		return invalidReceipt("sequence must be between 1 and %d", MaxJSONSafeInteger)
	}
	if receipt.Sequence == 1 && receipt.PreviousReceiptDigest != "" {
		return invalidReceipt("first receipt must not have previous_receipt_digest")
	}
	if receipt.Sequence > 1 && !validDigest(receipt.PreviousReceiptDigest) {
		return invalidReceipt("previous_receipt_digest required after first receipt")
	}
	if receipt.Sequence == 1 && (receipt.Status != StatusPending || receipt.Phase != PhaseRequested || len(receipt.Resources) != 0) {
		return invalidReceipt("first receipt must be pending/requested without resource bindings")
	}
	if receipt.Sequence == 1 && !receipt.PhaseEnteredAt.Equal(receipt.IssuedAt) {
		return invalidReceipt("first receipt phase_entered_at must equal issued_at")
	}
	if receipt.Sequence > 1 && receipt.Phase == PhaseRequested {
		return invalidReceipt("requested phase is reserved for the first receipt")
	}
	if !validStatus(receipt.Status) || !phaseAllowedForOperation(receipt.Operation, receipt.Phase) {
		return invalidReceipt("invalid status or phase")
	}
	if err := validateStatusPhase(receipt); err != nil {
		return err
	}
	// Plan is a read-only operation. It never authorizes provider resource
	// creation, even when the adapter reports pending, denied, or failed.
	if command.Operation == OperationPlan && len(receipt.Resources) != 0 {
		return invalidReceipt("plan receipts must not contain resource bindings")
	}
	if err := validateResourceGraph(ctx, command, receipt, verifier); err != nil {
		return err
	}
	// Observe, reconcile, and decommission act only on an already-authorized
	// target graph. Intermediate and failed receipts may retain a subset (for
	// example when a provider call stops part-way through), but they must never
	// introduce a new cleanup handle outside that command scope.
	if receipt.Sequence > 1 && targetBoundOperation(command.Operation) {
		if err := validateTargetSubset(command.Targets, receipt.Resources); err != nil {
			return err
		}
	}
	if err := validateOperationResult(command, receipt); err != nil {
		return err
	}
	expected, err := ComputeReceiptDigest(receipt)
	if err != nil {
		return err
	}
	if receipt.ReceiptDigest != expected {
		return invalidReceipt("receipt_digest mismatch")
	}
	return nil
}
