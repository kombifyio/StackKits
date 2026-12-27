package providerexecutor

import (
	"context"
	"fmt"
	"time"
)

func validateResourceGraph(ctx context.Context, command Command, receipt Receipt, verifier EvidenceVerifier) error {
	if len(receipt.Resources) > MaxResources {
		return invalidReceipt("resources must not exceed %d", MaxResources)
	}
	seen := make(map[string]bool, len(receipt.Resources))
	parents := make(map[string]string, len(receipt.Resources))
	evidenceRefs := make(map[string]bool)
	evidenceDigests := make(map[string]bool)
	attestationRefs := make(map[string]bool)
	attestationDigests := make(map[string]bool)
	totalEvidence := 0
	for _, resource := range receipt.Resources {
		if len(resource.Evidence) > MaxEvidencePerResource {
			return invalidReceipt("resource %q evidence must not exceed %d entries", resource.BindingID, MaxEvidencePerResource)
		}
		totalEvidence += len(resource.Evidence)
		if totalEvidence > MaxEvidencePerReceipt {
			return invalidReceipt("receipt evidence must not exceed %d entries", MaxEvidencePerReceipt)
		}
		if err := validateIdentifier("resource.binding_id", resource.BindingID); err != nil {
			return invalidReceipt("%v", err)
		}
		if seen[resource.BindingID] {
			return invalidReceipt("duplicate resource binding_id %q", resource.BindingID)
		}
		seen[resource.BindingID] = true
		parents[resource.BindingID] = resource.ParentBindingID
		if err := validateIdentifier("resource.kind", resource.Kind); err != nil {
			return invalidReceipt("%v", err)
		}
		if err := validateIdentifier("resource.native_ref", resource.NativeRef); err != nil {
			return invalidReceipt("%v", err)
		}
		if !validDigest(resource.OwnershipHash) || resource.Disposition != DispositionDelete {
			return invalidReceipt("resource %q has invalid ownership or disposition", resource.BindingID)
		}
		if !validObservationCleanup(resource.Observation, resource.Cleanup) {
			return invalidReceipt("resource %q has invalid observation-cleanup combination %q/%q", resource.BindingID, resource.Observation, resource.Cleanup)
		}
		target := targetFromResource(resource)
		for _, evidence := range resource.Evidence {
			if err := validateEvidence(ctx, command, receipt, target, resource, evidence, verifier); err != nil {
				return err
			}
			if evidenceRefs[evidence.Ref] || evidenceDigests[evidence.Digest] ||
				attestationRefs[evidence.AttestationRef] || attestationDigests[evidence.AttestationDigest] {
				return invalidReceipt("evidence and attestations must be unique within a receipt")
			}
			evidenceRefs[evidence.Ref] = true
			evidenceDigests[evidence.Digest] = true
			attestationRefs[evidence.AttestationRef] = true
			attestationDigests[evidence.AttestationDigest] = true
		}
		if observation, ok, err := latestDefinitiveObservation(resource.Evidence); err != nil {
			return err
		} else if ok && resource.Observation != observation {
			return invalidReceipt("resource %q observation %q does not match latest definitive evidence %q", resource.BindingID, resource.Observation, observation)
		}
		if resource.Observation == ObservationAbsent && !hasDefinitiveAbsenceEvidence(resource.Evidence) {
			return fmt.Errorf("%w: resource %q", ErrAbsenceProofRequired, resource.BindingID)
		}
	}
	for bindingID, parentID := range parents {
		if parentID != "" && !seen[parentID] {
			return invalidReceipt("resource %q has unknown parent %q", bindingID, parentID)
		}
	}
	if cycle := findParentCycle(parents); cycle != "" {
		return invalidReceipt("resource graph contains a cycle at %q", cycle)
	}
	return nil
}

func validateEvidence(ctx context.Context, command Command, receipt Receipt, target ResourceTarget, resource ResourceBinding, evidence Evidence, verifier EvidenceVerifier) error {
	if err := validateLookupRef("evidence.ref", evidence.Ref, evidenceRefScheme); err != nil {
		return invalidReceipt("%v", err)
	}
	if err := validateLookupRef("evidence.attestation_ref", evidence.AttestationRef, attestationRefScheme); err != nil {
		return invalidReceipt("%v", err)
	}
	if !validDigest(evidence.Digest) || !validDigest(evidence.AttestationDigest) ||
		!validObservation(evidence.Observation) || evidence.CollectedAt.IsZero() || !evidence.Definitive {
		return invalidReceipt("invalid or non-definitive evidence envelope")
	}
	if evidence.CollectedAt.Before(command.RequestedAt) || evidence.CollectedAt.After(receipt.IssuedAt) {
		return invalidReceipt("evidence collected_at must be within command and receipt time bounds")
	}
	if evidence.OperationID != command.OperationID || evidence.LeaseRevision != command.LeaseRevision ||
		evidence.RuntimeServerID != command.RuntimeServerID || evidence.ProviderID != command.ProviderID ||
		evidence.CapabilitySnapshotHash != command.CapabilitySnapshotHash ||
		evidence.BindingID != resource.BindingID ||
		evidence.NativeRefHash != ComputeNativeRefHash(resource.NativeRef) ||
		evidence.ConnectionHash != command.ConnectionHash ||
		evidence.ExecutionProfileHash != command.ExecutionProfileHash ||
		evidence.ResourceGraphHash != command.ResourceGraphHash ||
		evidence.SubjectHash != ComputeEvidenceSubjectHash(command, target, evidence.Observation) {
		return invalidReceipt("evidence binding does not match command and resource")
	}
	switch evidence.Source {
	case EvidenceSourceProviderAPI, EvidenceSourceProviderEvent:
	case EvidenceSourceAdapter:
		if evidence.Observation == ObservationAbsent {
			return fmt.Errorf("%w: adapter evidence cannot prove resource %q absent", ErrAbsenceProofRequired, resource.BindingID)
		}
	default:
		return invalidReceipt("invalid evidence source %q", evidence.Source)
	}
	if evidence.Observation == ObservationAbsent {
		if isNilEvidenceVerifier(verifier) {
			return fmt.Errorf("%w: evidence verifier required for resource %q", ErrAbsenceProofRequired, resource.BindingID)
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%w: evidence verification context: %w", ErrAbsenceProofRequired, err)
		}
		if err := verifier.VerifyEvidence(ctx, command, target, evidence); err != nil {
			return fmt.Errorf("%w: resource %q: %v", ErrAbsenceProofRequired, resource.BindingID, err)
		}
	}
	return nil
}

func hasDefinitiveAbsenceEvidence(evidence []Evidence) bool {
	for _, item := range evidence {
		if item.Observation == ObservationAbsent && item.Definitive &&
			(item.Source == EvidenceSourceProviderAPI || item.Source == EvidenceSourceProviderEvent) {
			return true
		}
	}
	return false
}

func hasDefinitiveAbsenceEvidenceAtOrAfter(evidence []Evidence, notBefore time.Time) bool {
	for _, item := range evidence {
		if item.Observation == ObservationAbsent && item.Definitive && !item.CollectedAt.Before(notBefore) &&
			(item.Source == EvidenceSourceProviderAPI || item.Source == EvidenceSourceProviderEvent) {
			return true
		}
	}
	return false
}

func hasDefinitiveEvidence(evidence []Evidence, observation ObservationState) bool {
	for _, item := range evidence {
		if item.Observation == observation && item.Definitive {
			return true
		}
	}
	return false
}

// latestDefinitiveObservation returns the observation at the latest evidence
// collection timestamp. Equal timestamps with conflicting observations are
// intentionally rejected: a ledger cannot safely choose a current state from
// an ambiguous observation race.
func latestDefinitiveObservation(evidence []Evidence) (ObservationState, bool, error) {
	var latest Evidence
	found := false
	for _, item := range evidence {
		if !item.Definitive {
			continue
		}
		if !found || item.CollectedAt.After(latest.CollectedAt) {
			latest, found = item, true
			continue
		}
		if item.CollectedAt.Equal(latest.CollectedAt) && item.Observation != latest.Observation {
			return "", false, invalidReceipt("conflicting definitive evidence shares collected_at %s", item.CollectedAt.Format(time.RFC3339Nano))
		}
	}
	if !found {
		return "", false, nil
	}
	return latest.Observation, true, nil
}

func targetFromResource(resource ResourceBinding) ResourceTarget {
	return ResourceTarget{
		BindingID:       resource.BindingID,
		Kind:            resource.Kind,
		NativeRef:       resource.NativeRef,
		ParentBindingID: resource.ParentBindingID,
		OwnershipHash:   resource.OwnershipHash,
		Disposition:     resource.Disposition,
	}
}

func validateGraphContinuity(previous, next []ResourceBinding) error {
	nextByID := make(map[string]ResourceBinding, len(next))
	for _, resource := range next {
		nextByID[resource.BindingID] = resource
	}
	for _, prior := range previous {
		current, ok := nextByID[prior.BindingID]
		if !ok || !sameResourceIdentity(targetFromResource(prior), current) {
			return invalidReceipt("resource graph continuity lost binding %q", prior.BindingID)
		}
		currentEvidence := make(map[Evidence]bool, len(current.Evidence))
		for _, evidence := range current.Evidence {
			currentEvidence[normalizeEvidence(evidence)] = true
		}
		for _, evidence := range prior.Evidence {
			if !currentEvidence[normalizeEvidence(evidence)] {
				return invalidReceipt("resource graph continuity lost evidence for binding %q", prior.BindingID)
			}
		}
	}
	return nil
}

func findParentCycle(parents map[string]string) string {
	const (
		unseen = iota
		visiting
		done
	)
	state := make(map[string]int, len(parents))
	for start := range parents {
		if state[start] != unseen {
			continue
		}
		path := make([]string, 0, len(parents))
		current := start
		for steps := 0; current != "" && steps <= len(parents); steps++ {
			switch state[current] {
			case visiting:
				return current
			case done:
				current = ""
				continue
			}
			state[current] = visiting
			path = append(path, current)
			current = parents[current]
		}
		if current != "" {
			// Parent maps are validated as closed before this helper is called.
			// Keep the traversal fail-closed even if this helper is reused.
			return current
		}
		for _, bindingID := range path {
			state[bindingID] = done
		}
	}
	return ""
}
