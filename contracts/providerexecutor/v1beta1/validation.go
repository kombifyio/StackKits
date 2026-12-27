package providerexecutor

import (
	"crypto/sha256"
	"errors"
)

const (
	custodyRefScheme     = "custody"
	connectionRefScheme  = "provider-connection"
	desiredSpecRefScheme = "desired-spec"
	evidenceRefScheme    = "provider-evidence"
	attestationRefScheme = "provider-attestation"

	maxIdentifierBytes = 512
	maxLookupRefBytes  = 2048
	maxDigestBytes     = len(digestPrefix) + sha256.Size*2
)

// Validation errors classify rejected commands, receipts, replays, and
// unproven absence claims.
var (
	ErrInvalidCommand       = errors.New("providerexecutor: invalid command")
	ErrInvalidReceipt       = errors.New("providerexecutor: invalid receipt")
	ErrIdempotencyConflict  = errors.New("providerexecutor: idempotency conflict")
	ErrAbsenceProofRequired = errors.New("providerexecutor: provider-native absence proof required")
)

// SealCommand normalizes a command, derives its operation ID and digest, and
// validates the resulting immutable envelope.
func SealCommand(command Command) (Command, error) {
	if err := preflightCommandBounds(command); err != nil {
		return Command{}, err
	}
	if err := validateCommandUTF8(command); err != nil {
		return Command{}, err
	}
	command = normalizeCommand(command)
	if command.APIVersion == "" {
		command.APIVersion = APIVersion
	}
	if command.OperationID == "" {
		command.OperationID = ComputeOperationID(
			command.TenantID,
			command.LeaseID,
			command.ResourceGenerationID,
			command.Operation,
			command.IdempotencyKey,
		)
	}
	resourceGraphHash, err := ComputeResourceGraphHash(command.Targets)
	if err != nil {
		return Command{}, err
	}
	command.ResourceGraphHash = resourceGraphHash
	digest, err := ComputeCommandDigest(command)
	if err != nil {
		return Command{}, err
	}
	command.CommandDigest = digest
	if err := command.Validate(); err != nil {
		return Command{}, err
	}
	return command, nil
}

// Validate checks the closed command contract and its deterministic hashes.
func (command Command) Validate() error {
	if err := preflightCommandBounds(command); err != nil {
		return err
	}
	if err := validateCommandUTF8(command); err != nil {
		return err
	}
	if !isCanonicalCommand(command) {
		return invalidCommand("command must be canonical; seal it before validation or execution")
	}
	if command.APIVersion != APIVersion {
		return invalidCommand("api_version must be %q", APIVersion)
	}
	if !validOperation(command.Operation) {
		return invalidCommand("unsupported operation %q", command.Operation)
	}
	if err := validateCommandPlacement(command); err != nil {
		return err
	}
	for _, field := range []struct{ name, value string }{
		{"tenant_id", command.TenantID},
		{"lease_id", command.LeaseID},
		{"idempotency_key", command.IdempotencyKey},
		{"provider_id", command.ProviderID},
		{"adapter_id", command.AdapterID},
	} {
		if err := validateIdentifier(field.name, field.value); err != nil {
			return err
		}
	}
	if command.OperationID != ComputeOperationID(
		command.TenantID,
		command.LeaseID,
		command.ResourceGenerationID,
		command.Operation,
		command.IdempotencyKey,
	) {
		return invalidCommand("operation_id does not match command identity")
	}
	if !validResourceGenerationID(command.ResourceGenerationID) {
		return invalidCommand("resource_generation_id must be a canonical lowercase UUID")
	}
	if !validJSONInteger(command.LeaseRevision) {
		return invalidCommand("lease_revision must be between 1 and %d", MaxJSONSafeInteger)
	}
	if !validJSONInteger(command.LedgerRevision) {
		return invalidCommand("ledger_revision must be between 1 and %d", MaxJSONSafeInteger)
	}
	if command.RequestedAt.IsZero() {
		return invalidCommand("requested_at required")
	}
	if err := validateLookupRef("custody_ref", command.CustodyRef, custodyRefScheme); err != nil {
		return err
	}
	if err := validateLookupRef("connection_ref", command.ConnectionRef, connectionRefScheme); err != nil {
		return err
	}
	for _, field := range []struct{ name, value string }{
		{"custody_hash", command.CustodyHash},
		{"connection_hash", command.ConnectionHash},
		{"capability_snapshot_hash", command.CapabilitySnapshotHash},
		{"execution_profile_hash", command.ExecutionProfileHash},
		{"resource_graph_hash", command.ResourceGraphHash},
	} {
		if !validDigest(field.value) {
			return invalidCommand("%s must be a sha256 digest", field.name)
		}
	}
	needsSpec := command.Operation == OperationPlan || command.Operation == OperationProvision ||
		command.Operation == OperationReconcile || command.Operation == OperationBackup || command.Operation == OperationRestore
	if needsSpec {
		if err := validateLookupRef("desired_spec_ref", command.DesiredSpecRef, desiredSpecRefScheme); err != nil {
			return err
		}
		if !validDigest(command.DesiredSpecHash) {
			return invalidCommand("desired_spec_hash must be a sha256 digest")
		}
	} else if command.DesiredSpecRef != "" || command.DesiredSpecHash != "" {
		return invalidCommand("desired spec is not allowed for %q", command.Operation)
	}
	needsTargets := targetBoundOperation(command.Operation)
	if needsTargets && len(command.Targets) == 0 {
		return invalidCommand("at least one resource target required for %q", command.Operation)
	}
	if !needsTargets && len(command.Targets) != 0 {
		return invalidCommand("resource targets are not allowed for %q", command.Operation)
	}
	if err := validateTargets(command.Targets); err != nil {
		return err
	}
	expectedResourceGraphHash, err := ComputeResourceGraphHash(command.Targets)
	if err != nil {
		return err
	}
	if command.ResourceGraphHash != expectedResourceGraphHash {
		return invalidCommand("resource_graph_hash does not match canonical targets")
	}
	expected, err := ComputeCommandDigest(command)
	if err != nil {
		return err
	}
	if command.CommandDigest != expected {
		return invalidCommand("command_digest mismatch")
	}
	return nil
}

func validateCommandPlacement(command Command) error {
	switch command.TargetKind {
	case "":
		if command.IsolationClass != "" || managedOnlyOperation(command.Operation) {
			return invalidCommand("isolation_class and %q require a managed_workload target", command.Operation)
		}
		return validateIdentifier("runtime_server_id", command.RuntimeServerID)
	case TargetKindManagedWorkload:
		if command.RuntimeServerID != "" || !command.IsolationClass.Valid() {
			return invalidCommand("managed_workload requires a supported isolation_class and no runtime_server_id")
		}
		switch command.Operation {
		case OperationPlan, OperationReconcile:
			return invalidCommand("%q is not supported for a managed_workload", command.Operation)
		}
		return nil
	default:
		return invalidCommand("unsupported target_kind %q", command.TargetKind)
	}
}

func managedOnlyOperation(operation Operation) bool {
	switch operation {
	case OperationStart, OperationStop, OperationWake, OperationBackup, OperationRestore:
		return true
	default:
		return false
	}
}

// ValidateReplay rejects reuse of an idempotency key for a different command.
func ValidateReplay(original, replay Command) error {
	if err := original.Validate(); err != nil {
		return err
	}
	if err := replay.Validate(); err != nil {
		return err
	}
	if original.TenantID != replay.TenantID || original.LeaseID != replay.LeaseID ||
		original.ResourceGenerationID != replay.ResourceGenerationID ||
		original.Operation != replay.Operation || original.IdempotencyKey != replay.IdempotencyKey ||
		original.OperationID != replay.OperationID || original.CommandDigest != replay.CommandDigest {
		return ErrIdempotencyConflict
	}
	return nil
}
