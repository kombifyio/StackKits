package providerexecutor

func preflightCommandBounds(command Command) error {
	for _, field := range []struct {
		name  string
		value string
		limit int
	}{
		{"api_version", command.APIVersion, maxIdentifierBytes},
		{"operation_id", command.OperationID, maxIdentifierBytes},
		{"operation", string(command.Operation), maxIdentifierBytes},
		{"tenant_id", command.TenantID, maxIdentifierBytes},
		{"lease_id", command.LeaseID, maxIdentifierBytes},
		{"runtime_server_id", command.RuntimeServerID, maxIdentifierBytes},
		{"target_kind", string(command.TargetKind), maxIdentifierBytes},
		{"isolation_class", string(command.IsolationClass), maxIdentifierBytes},
		{"resource_generation_id", command.ResourceGenerationID, maxIdentifierBytes},
		{"idempotency_key", command.IdempotencyKey, maxIdentifierBytes},
		{"provider_id", command.ProviderID, maxIdentifierBytes},
		{"adapter_id", command.AdapterID, maxIdentifierBytes},
		{"custody_ref", command.CustodyRef, maxLookupRefBytes},
		{"custody_hash", command.CustodyHash, maxDigestBytes},
		{"connection_ref", command.ConnectionRef, maxLookupRefBytes},
		{"connection_hash", command.ConnectionHash, maxDigestBytes},
		{"capability_snapshot_hash", command.CapabilitySnapshotHash, maxDigestBytes},
		{"execution_profile_hash", command.ExecutionProfileHash, maxDigestBytes},
		{"resource_graph_hash", command.ResourceGraphHash, maxDigestBytes},
		{"desired_spec_ref", command.DesiredSpecRef, maxLookupRefBytes},
		{"desired_spec_hash", command.DesiredSpecHash, maxDigestBytes},
		{"command_digest", command.CommandDigest, maxDigestBytes},
	} {
		if len(field.value) > field.limit {
			return invalidCommand("%s exceeds %d bytes", field.name, field.limit)
		}
	}
	return preflightTargetBounds(command.Targets)
}

func preflightTargetBounds(targets []ResourceTarget) error {
	if len(targets) > MaxTargets {
		return invalidCommand("resource targets must not exceed %d", MaxTargets)
	}
	for i, target := range targets {
		for _, field := range []struct {
			name  string
			value string
			limit int
		}{
			{"binding_id", target.BindingID, maxIdentifierBytes},
			{"kind", target.Kind, maxIdentifierBytes},
			{"native_ref", target.NativeRef, maxIdentifierBytes},
			{"parent_binding_id", target.ParentBindingID, maxIdentifierBytes},
			{"ownership_hash", target.OwnershipHash, maxDigestBytes},
			{"disposition", string(target.Disposition), maxIdentifierBytes},
		} {
			if len(field.value) > field.limit {
				return invalidCommand("targets[%d].%s exceeds %d bytes", i, field.name, field.limit)
			}
		}
	}
	return nil
}

func preflightReceiptBounds(receipt Receipt) error {
	if len(receipt.Resources) > MaxResources {
		return invalidReceipt("resources must not exceed %d", MaxResources)
	}
	for _, field := range []struct {
		name  string
		value string
		limit int
	}{
		{"api_version", receipt.APIVersion, maxIdentifierBytes},
		{"operation_id", receipt.OperationID, maxIdentifierBytes},
		{"operation", string(receipt.Operation), maxIdentifierBytes},
		{"tenant_id", receipt.TenantID, maxIdentifierBytes},
		{"lease_id", receipt.LeaseID, maxIdentifierBytes},
		{"runtime_server_id", receipt.RuntimeServerID, maxIdentifierBytes},
		{"resource_generation_id", receipt.ResourceGenerationID, maxIdentifierBytes},
		{"idempotency_key", receipt.IdempotencyKey, maxIdentifierBytes},
		{"provider_id", receipt.ProviderID, maxIdentifierBytes},
		{"adapter_id", receipt.AdapterID, maxIdentifierBytes},
		{"capability_snapshot_hash", receipt.CapabilitySnapshotHash, maxDigestBytes},
		{"command_digest", receipt.CommandDigest, maxDigestBytes},
		{"desired_spec_hash", receipt.DesiredSpecHash, maxDigestBytes},
		{"previous_receipt_digest", receipt.PreviousReceiptDigest, maxDigestBytes},
		{"status", string(receipt.Status), maxIdentifierBytes},
		{"phase", string(receipt.Phase), maxIdentifierBytes},
		{"receipt_digest", receipt.ReceiptDigest, maxDigestBytes},
	} {
		if len(field.value) > field.limit {
			return invalidReceipt("%s exceeds %d bytes", field.name, field.limit)
		}
	}
	if receipt.Reason != nil && len(receipt.Reason.Code) > 160 {
		return invalidReceipt("reason.code exceeds 160 bytes")
	}
	totalEvidence := 0
	for i, resource := range receipt.Resources {
		if len(resource.Evidence) > MaxEvidencePerResource {
			return invalidReceipt("resources[%d].evidence must not exceed %d entries", i, MaxEvidencePerResource)
		}
		if len(resource.Evidence) > MaxEvidencePerReceipt-totalEvidence {
			return invalidReceipt("receipt evidence must not exceed %d entries", MaxEvidencePerReceipt)
		}
		totalEvidence += len(resource.Evidence)
		for _, field := range []struct {
			name  string
			value string
			limit int
		}{
			{"binding_id", resource.BindingID, maxIdentifierBytes},
			{"kind", resource.Kind, maxIdentifierBytes},
			{"native_ref", resource.NativeRef, maxIdentifierBytes},
			{"parent_binding_id", resource.ParentBindingID, maxIdentifierBytes},
			{"ownership_hash", resource.OwnershipHash, maxDigestBytes},
			{"disposition", string(resource.Disposition), maxIdentifierBytes},
			{"observation", string(resource.Observation), maxIdentifierBytes},
			{"cleanup", string(resource.Cleanup), maxIdentifierBytes},
		} {
			if len(field.value) > field.limit {
				return invalidReceipt("resources[%d].%s exceeds %d bytes", i, field.name, field.limit)
			}
		}
		for j, evidence := range resource.Evidence {
			for _, field := range []struct {
				name  string
				value string
				limit int
			}{
				{"ref", evidence.Ref, maxLookupRefBytes},
				{"digest", evidence.Digest, maxDigestBytes},
				{"source", string(evidence.Source), maxIdentifierBytes},
				{"operation_id", evidence.OperationID, maxIdentifierBytes},
				{"runtime_server_id", evidence.RuntimeServerID, maxIdentifierBytes},
				{"provider_id", evidence.ProviderID, maxIdentifierBytes},
				{"capability_snapshot_hash", evidence.CapabilitySnapshotHash, maxDigestBytes},
				{"binding_id", evidence.BindingID, maxIdentifierBytes},
				{"native_ref_hash", evidence.NativeRefHash, maxDigestBytes},
				{"connection_hash", evidence.ConnectionHash, maxDigestBytes},
				{"execution_profile_hash", evidence.ExecutionProfileHash, maxDigestBytes},
				{"resource_graph_hash", evidence.ResourceGraphHash, maxDigestBytes},
				{"subject_hash", evidence.SubjectHash, maxDigestBytes},
				{"observation", string(evidence.Observation), maxIdentifierBytes},
				{"attestation_ref", evidence.AttestationRef, maxLookupRefBytes},
				{"attestation_digest", evidence.AttestationDigest, maxDigestBytes},
			} {
				if len(field.value) > field.limit {
					return invalidReceipt("resources[%d].evidence[%d].%s exceeds %d bytes", i, j, field.name, field.limit)
				}
			}
		}
	}
	return nil
}

func validateTargets(targets []ResourceTarget) error {
	if len(targets) > MaxTargets {
		return invalidCommand("resource targets must not exceed %d", MaxTargets)
	}
	seen := make(map[string]bool, len(targets))
	parents := make(map[string]string, len(targets))
	for _, target := range targets {
		if err := validateIdentifier("target.binding_id", target.BindingID); err != nil {
			return err
		}
		if seen[target.BindingID] {
			return invalidCommand("duplicate target binding_id %q", target.BindingID)
		}
		seen[target.BindingID] = true
		parents[target.BindingID] = target.ParentBindingID
		if err := validateIdentifier("target.kind", target.Kind); err != nil {
			return err
		}
		if err := validateIdentifier("target.native_ref", target.NativeRef); err != nil {
			return err
		}
		if !validDigest(target.OwnershipHash) {
			return invalidCommand("target.ownership_hash must be a sha256 digest")
		}
		if target.Disposition != DispositionDelete {
			return invalidCommand("target.disposition must be %q", DispositionDelete)
		}
	}
	for bindingID, parentID := range parents {
		if parentID != "" && !seen[parentID] {
			return invalidCommand("target %q has unknown parent %q", bindingID, parentID)
		}
	}
	if cycle := findParentCycle(parents); cycle != "" {
		return invalidCommand("target graph contains a cycle at %q", cycle)
	}
	return nil
}
