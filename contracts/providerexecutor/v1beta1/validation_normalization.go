package providerexecutor

import (
	"reflect"
	"sort"
	"strings"
	"unicode/utf8"
)

func isCanonicalCommand(command Command) bool {
	return reflect.DeepEqual(command, normalizeCommand(command))
}

func isCanonicalReceipt(receipt Receipt) bool {
	return reflect.DeepEqual(receipt, normalizeReceipt(receipt))
}

func normalizeCommand(command Command) Command {
	command.APIVersion = strings.TrimSpace(command.APIVersion)
	command.OperationID = strings.TrimSpace(command.OperationID)
	command.Operation = Operation(strings.TrimSpace(string(command.Operation)))
	command.TenantID = strings.TrimSpace(command.TenantID)
	command.LeaseID = strings.TrimSpace(command.LeaseID)
	command.RuntimeServerID = strings.TrimSpace(command.RuntimeServerID)
	command.TargetKind = TargetKind(strings.TrimSpace(string(command.TargetKind)))
	command.IsolationClass = IsolationClass(strings.TrimSpace(string(command.IsolationClass)))
	command.ResourceGenerationID = normalizeResourceGenerationID(command.ResourceGenerationID)
	command.IdempotencyKey = strings.TrimSpace(command.IdempotencyKey)
	command.ProviderID = strings.TrimSpace(command.ProviderID)
	command.AdapterID = strings.TrimSpace(command.AdapterID)
	command.CustodyRef = strings.TrimSpace(command.CustodyRef)
	command.CustodyHash = strings.TrimSpace(strings.ToLower(command.CustodyHash))
	command.ConnectionRef = strings.TrimSpace(command.ConnectionRef)
	command.ConnectionHash = strings.TrimSpace(strings.ToLower(command.ConnectionHash))
	command.CapabilitySnapshotHash = strings.TrimSpace(strings.ToLower(command.CapabilitySnapshotHash))
	command.ExecutionProfileHash = strings.TrimSpace(strings.ToLower(command.ExecutionProfileHash))
	command.ResourceGraphHash = strings.TrimSpace(strings.ToLower(command.ResourceGraphHash))
	command.DesiredSpecRef = strings.TrimSpace(command.DesiredSpecRef)
	command.DesiredSpecHash = strings.TrimSpace(strings.ToLower(command.DesiredSpecHash))
	command.CommandDigest = strings.TrimSpace(strings.ToLower(command.CommandDigest))
	command.RequestedAt = command.RequestedAt.UTC()
	command.Targets = append([]ResourceTarget(nil), command.Targets...)
	for i := range command.Targets {
		target := &command.Targets[i]
		target.BindingID = strings.TrimSpace(target.BindingID)
		target.Kind = strings.TrimSpace(target.Kind)
		target.NativeRef = strings.TrimSpace(target.NativeRef)
		target.ParentBindingID = strings.TrimSpace(target.ParentBindingID)
		target.OwnershipHash = strings.TrimSpace(strings.ToLower(target.OwnershipHash))
		target.Disposition = ResourceDisposition(strings.TrimSpace(string(target.Disposition)))
	}
	sort.Slice(command.Targets, func(i, j int) bool { return command.Targets[i].BindingID < command.Targets[j].BindingID })
	return command
}

func normalizeReceipt(receipt Receipt) Receipt {
	receipt.APIVersion = strings.TrimSpace(receipt.APIVersion)
	receipt.OperationID = strings.TrimSpace(receipt.OperationID)
	receipt.Operation = Operation(strings.TrimSpace(string(receipt.Operation)))
	receipt.TenantID = strings.TrimSpace(receipt.TenantID)
	receipt.LeaseID = strings.TrimSpace(receipt.LeaseID)
	receipt.RuntimeServerID = strings.TrimSpace(receipt.RuntimeServerID)
	receipt.ResourceGenerationID = normalizeResourceGenerationID(receipt.ResourceGenerationID)
	receipt.IdempotencyKey = strings.TrimSpace(receipt.IdempotencyKey)
	receipt.ProviderID = strings.TrimSpace(receipt.ProviderID)
	receipt.AdapterID = strings.TrimSpace(receipt.AdapterID)
	receipt.CapabilitySnapshotHash = strings.TrimSpace(strings.ToLower(receipt.CapabilitySnapshotHash))
	receipt.CommandDigest = strings.TrimSpace(strings.ToLower(receipt.CommandDigest))
	receipt.DesiredSpecHash = strings.TrimSpace(strings.ToLower(receipt.DesiredSpecHash))
	receipt.PreviousReceiptDigest = strings.TrimSpace(strings.ToLower(receipt.PreviousReceiptDigest))
	receipt.Status = Status(strings.TrimSpace(string(receipt.Status)))
	receipt.Phase = Phase(strings.TrimSpace(string(receipt.Phase)))
	receipt.PhaseEnteredAt = receipt.PhaseEnteredAt.UTC()
	receipt.IssuedAt = receipt.IssuedAt.UTC()
	receipt.ReceiptDigest = strings.TrimSpace(strings.ToLower(receipt.ReceiptDigest))
	receipt.Resources = append([]ResourceBinding(nil), receipt.Resources...)
	for i := range receipt.Resources {
		resource := &receipt.Resources[i]
		resource.BindingID = strings.TrimSpace(resource.BindingID)
		resource.Kind = strings.TrimSpace(resource.Kind)
		resource.NativeRef = strings.TrimSpace(resource.NativeRef)
		resource.ParentBindingID = strings.TrimSpace(resource.ParentBindingID)
		resource.OwnershipHash = strings.TrimSpace(strings.ToLower(resource.OwnershipHash))
		resource.Disposition = ResourceDisposition(strings.TrimSpace(string(resource.Disposition)))
		resource.Observation = ObservationState(strings.TrimSpace(string(resource.Observation)))
		resource.Cleanup = CleanupState(strings.TrimSpace(string(resource.Cleanup)))
		resource.Evidence = append([]Evidence(nil), resource.Evidence...)
		for j := range resource.Evidence {
			resource.Evidence[j] = normalizeEvidence(resource.Evidence[j])
		}
		sort.Slice(resource.Evidence, func(i, j int) bool { return resource.Evidence[i].Ref < resource.Evidence[j].Ref })
	}
	sort.Slice(receipt.Resources, func(i, j int) bool { return receipt.Resources[i].BindingID < receipt.Resources[j].BindingID })
	if receipt.Reason != nil {
		copyReason := *receipt.Reason
		copyReason.Code = strings.TrimSpace(copyReason.Code)
		receipt.Reason = &copyReason
	}
	return receipt
}

func normalizeEvidence(evidence Evidence) Evidence {
	evidence.Ref = strings.TrimSpace(evidence.Ref)
	evidence.Digest = strings.TrimSpace(strings.ToLower(evidence.Digest))
	evidence.Source = EvidenceSource(strings.TrimSpace(string(evidence.Source)))
	evidence.OperationID = strings.TrimSpace(evidence.OperationID)
	evidence.RuntimeServerID = strings.TrimSpace(evidence.RuntimeServerID)
	evidence.ProviderID = strings.TrimSpace(evidence.ProviderID)
	evidence.CapabilitySnapshotHash = strings.TrimSpace(strings.ToLower(evidence.CapabilitySnapshotHash))
	evidence.BindingID = strings.TrimSpace(evidence.BindingID)
	evidence.NativeRefHash = strings.TrimSpace(strings.ToLower(evidence.NativeRefHash))
	evidence.ConnectionHash = strings.TrimSpace(strings.ToLower(evidence.ConnectionHash))
	evidence.ExecutionProfileHash = strings.TrimSpace(strings.ToLower(evidence.ExecutionProfileHash))
	evidence.ResourceGraphHash = strings.TrimSpace(strings.ToLower(evidence.ResourceGraphHash))
	evidence.SubjectHash = strings.TrimSpace(strings.ToLower(evidence.SubjectHash))
	evidence.Observation = ObservationState(strings.TrimSpace(string(evidence.Observation)))
	evidence.AttestationRef = strings.TrimSpace(evidence.AttestationRef)
	evidence.AttestationDigest = strings.TrimSpace(strings.ToLower(evidence.AttestationDigest))
	evidence.CollectedAt = evidence.CollectedAt.UTC()
	return evidence
}

func validateCommandUTF8(command Command) error {
	fields := []struct{ name, value string }{
		{"api_version", command.APIVersion},
		{"operation_id", command.OperationID},
		{"operation", string(command.Operation)},
		{"tenant_id", command.TenantID},
		{"lease_id", command.LeaseID},
		{"runtime_server_id", command.RuntimeServerID},
		{"target_kind", string(command.TargetKind)},
		{"isolation_class", string(command.IsolationClass)},
		{"resource_generation_id", command.ResourceGenerationID},
		{"idempotency_key", command.IdempotencyKey},
		{"provider_id", command.ProviderID},
		{"adapter_id", command.AdapterID},
		{"custody_ref", command.CustodyRef},
		{"custody_hash", command.CustodyHash},
		{"connection_ref", command.ConnectionRef},
		{"connection_hash", command.ConnectionHash},
		{"capability_snapshot_hash", command.CapabilitySnapshotHash},
		{"execution_profile_hash", command.ExecutionProfileHash},
		{"resource_graph_hash", command.ResourceGraphHash},
		{"desired_spec_ref", command.DesiredSpecRef},
		{"desired_spec_hash", command.DesiredSpecHash},
		{"command_digest", command.CommandDigest},
	}
	for _, field := range fields {
		if !utf8.ValidString(field.value) {
			return invalidCommand("%s must be valid UTF-8", field.name)
		}
	}
	for i, target := range command.Targets {
		for _, field := range []struct{ name, value string }{
			{"binding_id", target.BindingID},
			{"kind", target.Kind},
			{"native_ref", target.NativeRef},
			{"parent_binding_id", target.ParentBindingID},
			{"ownership_hash", target.OwnershipHash},
			{"disposition", string(target.Disposition)},
		} {
			if !utf8.ValidString(field.value) {
				return invalidCommand("targets[%d].%s must be valid UTF-8", i, field.name)
			}
		}
	}
	return nil
}

func validateReceiptUTF8(receipt Receipt) error {
	fields := []struct{ name, value string }{
		{"api_version", receipt.APIVersion},
		{"operation_id", receipt.OperationID},
		{"operation", string(receipt.Operation)},
		{"tenant_id", receipt.TenantID},
		{"lease_id", receipt.LeaseID},
		{"runtime_server_id", receipt.RuntimeServerID},
		{"resource_generation_id", receipt.ResourceGenerationID},
		{"idempotency_key", receipt.IdempotencyKey},
		{"provider_id", receipt.ProviderID},
		{"adapter_id", receipt.AdapterID},
		{"capability_snapshot_hash", receipt.CapabilitySnapshotHash},
		{"command_digest", receipt.CommandDigest},
		{"desired_spec_hash", receipt.DesiredSpecHash},
		{"previous_receipt_digest", receipt.PreviousReceiptDigest},
		{"status", string(receipt.Status)},
		{"phase", string(receipt.Phase)},
		{"receipt_digest", receipt.ReceiptDigest},
	}
	for _, field := range fields {
		if !utf8.ValidString(field.value) {
			return invalidReceipt("%s must be valid UTF-8", field.name)
		}
	}
	if receipt.Reason != nil {
		if !utf8.ValidString(receipt.Reason.Code) {
			return invalidReceipt("reason.code must be valid UTF-8")
		}
	}
	for i, resource := range receipt.Resources {
		for _, field := range []struct{ name, value string }{
			{"binding_id", resource.BindingID},
			{"kind", resource.Kind},
			{"native_ref", resource.NativeRef},
			{"parent_binding_id", resource.ParentBindingID},
			{"ownership_hash", resource.OwnershipHash},
			{"disposition", string(resource.Disposition)},
			{"observation", string(resource.Observation)},
			{"cleanup", string(resource.Cleanup)},
		} {
			if !utf8.ValidString(field.value) {
				return invalidReceipt("resources[%d].%s must be valid UTF-8", i, field.name)
			}
		}
		for j, evidence := range resource.Evidence {
			for _, field := range []struct{ name, value string }{
				{"ref", evidence.Ref},
				{"digest", evidence.Digest},
				{"source", string(evidence.Source)},
				{"operation_id", evidence.OperationID},
				{"runtime_server_id", evidence.RuntimeServerID},
				{"provider_id", evidence.ProviderID},
				{"capability_snapshot_hash", evidence.CapabilitySnapshotHash},
				{"binding_id", evidence.BindingID},
				{"native_ref_hash", evidence.NativeRefHash},
				{"connection_hash", evidence.ConnectionHash},
				{"execution_profile_hash", evidence.ExecutionProfileHash},
				{"resource_graph_hash", evidence.ResourceGraphHash},
				{"subject_hash", evidence.SubjectHash},
				{"observation", string(evidence.Observation)},
				{"attestation_ref", evidence.AttestationRef},
				{"attestation_digest", evidence.AttestationDigest},
			} {
				if !utf8.ValidString(field.value) {
					return invalidReceipt("resources[%d].evidence[%d].%s must be valid UTF-8", i, j, field.name)
				}
			}
		}
	}
	return nil
}
