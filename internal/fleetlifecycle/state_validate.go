package fleetlifecycle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

func validateState(
	workspace string,
	transaction *confinedfs.Transaction,
	state State,
) error {
	if state.APIVersion != StateAPIVersion || state.Kind != "FleetMutationState" ||
		state.WorkspaceHash != workspaceDigest(workspace) ||
		strings.TrimSpace(state.StackID) == "" || len(state.Operations) > 256 {
		return errors.New("fleet lifecycle state is incomplete")
	}
	if len(state.Operations) == 0 {
		return errors.New("persisted fleet lifecycle state contains no operations")
	}
	if state.OwnerRef == "" || state.Signature.OwnerRef != state.OwnerRef ||
		state.StateDigest != stateDigest(state) {
		return errors.New("fleet lifecycle state digest or Owner identity is invalid")
	}
	signing, err := stateSigningBytes(state)
	if err != nil {
		return err
	}
	if err := localevidence.VerifyOwnerLifecycleMutation(
		workspace, signing, state.Signature,
	); err != nil {
		return fmt.Errorf("verify fleet lifecycle state Owner signature: %w", err)
	}
	previous := ""
	for index := range state.Operations {
		record := state.Operations[index]
		if err := validateMutationRecord(record, state); err != nil {
			return fmt.Errorf("fleet mutation record %d: %w", index, err)
		}
		if record.PreviousDigest != previous ||
			record.Digest != mutationRecordDigest(record) {
			return fmt.Errorf("fleet mutation record %d digest chain is invalid", index)
		}
		if err := validateOperationEvidence(workspace, transaction, record); err != nil {
			return fmt.Errorf("fleet mutation record %d evidence: %w", index, err)
		}
		previous = record.Digest
	}
	current := state.Operations[len(state.Operations)-1]
	if state.CurrentOperation != current.ID {
		return errors.New("fleet lifecycle current operation differs from history")
	}
	switch current.Status {
	case StatusSucceeded:
		if state.CurrentPlanHash != current.Authority.TargetPlanHash {
			return errors.New("successful fleet lifecycle state does not advance to target plan")
		}
	case StatusRecovered, StatusRunning, StatusRecoveryRequired:
		if state.CurrentPlanHash != current.Authority.CurrentPlanHash {
			return errors.New("incomplete fleet lifecycle state lost current plan authority")
		}
	}
	return nil
}

func validateMutationRecord(record MutationRecord, state State) error {
	if !operationIDPattern.MatchString(record.ID) ||
		record.Authority.StackID != state.StackID ||
		record.Authority.FleetRef != state.FleetRef ||
		record.OwnerRef != state.OwnerRef ||
		record.Attempt == 0 || record.StartedAt.IsZero() ||
		record.UpdatedAt.IsZero() || record.CurrentPhase == "" ||
		!validMutationStatus(record.Status) ||
		!digestPattern.MatchString(record.Authority.CurrentPlanHash) ||
		!digestPattern.MatchString(record.Authority.TargetPlanHash) ||
		!digestPattern.MatchString(record.Authority.ContractDigest) {
		return errors.New("record is incomplete")
	}
	if err := validatePreparedAuthority(record.Checkpoint, record.Recovery); err != nil {
		return err
	}
	for index, phase := range record.Phases {
		if phase.Sequence != uint64(index+1) || phase.Phase == "" ||
			phase.Status != "succeeded" || !digestPattern.MatchString(phase.Digest) ||
			strings.TrimSpace(phase.Ref) == "" {
			return errors.New("phase history is invalid")
		}
	}
	if record.RecoveryEvidence != nil &&
		(record.RecoveryEvidence.Sequence != uint64(len(record.Phases)+1) ||
			record.RecoveryEvidence.Phase != "recovery" ||
			record.RecoveryEvidence.Status != "recovered" ||
			!digestPattern.MatchString(record.RecoveryEvidence.Digest)) {
		return errors.New("recovery evidence is invalid")
	}
	switch record.Status {
	case StatusRunning:
		if record.LastError != "" || !record.CompletedAt.IsZero() {
			return errors.New("running record has terminal fields")
		}
	case StatusRecoveryRequired:
		if strings.TrimSpace(record.LastError) == "" || !record.CompletedAt.IsZero() {
			return errors.New("recovery-required record lacks a diagnostic")
		}
	case StatusSucceeded:
		if record.CompletedAt.IsZero() || record.LastError != "" ||
			record.RecoveryEvidence != nil {
			return errors.New("successful record has invalid terminal fields")
		}
	case StatusRecovered:
		if record.CompletedAt.IsZero() || record.RecoveryEvidence == nil ||
			strings.TrimSpace(record.LastError) == "" {
			return errors.New("recovered record lacks recovery closure")
		}
	}
	return nil
}

func validateOperationEvidence(
	workspace string,
	transaction *confinedfs.Transaction,
	record MutationRecord,
) error {
	previous := ""
	records := append([]PhaseRecord(nil), record.Phases...)
	if record.RecoveryEvidence != nil {
		records = append(records, *record.RecoveryEvidence)
	}
	for _, pointer := range records {
		exists, info, err := transaction.Exists(pointer.Ref)
		if err != nil || !exists {
			if err != nil {
				return err
			}
			return errors.New("immutable phase evidence is missing")
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 1<<20 {
			return errors.New("immutable phase evidence file is invalid")
		}
		if err := backupcustody.RequirePrivatePath(
			filepath.Join(workspace, filepath.FromSlash(pointer.Ref)), false,
		); err != nil {
			return err
		}
		raw, _, err := transaction.ReadStable(pointer.Ref)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(raw)
		digest := "sha256:" + hex.EncodeToString(sum[:])
		if digest != pointer.Digest {
			return errors.New("immutable phase evidence digest differs from state")
		}
		var evidence PhaseEvidence
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&evidence); err != nil {
			return err
		}
		if evidence.APIVersion != PhaseEvidenceAPIVersion ||
			evidence.OperationID != record.ID ||
			evidence.Sequence != pointer.Sequence ||
			evidence.Phase != pointer.Phase ||
			evidence.Status != pointer.Status ||
			!reflectMutationAuthority(evidence.Authority, record.Authority) ||
			evidence.Checkpoint != record.Checkpoint ||
			evidence.Recovery != record.Recovery ||
			evidence.PreviousEvidenceDigest != previous ||
			evidence.Signature.OwnerRef != record.OwnerRef {
			return errors.New("immutable phase evidence differs from operation authority")
		}
		signing, err := phaseSigningBytes(evidence)
		if err != nil {
			return err
		}
		if err := localevidence.VerifyOwnerLifecycleMutation(
			workspace, signing, evidence.Signature,
		); err != nil {
			return err
		}
		canonical, err := resolvedplan.CanonicalJSON(evidence)
		if err != nil || !bytes.Equal(raw, canonical) {
			return errors.New("immutable phase evidence is not canonical")
		}
		previous = digest
	}
	return nil
}

func persistPhaseEvidence(
	workspace string,
	transaction *confinedfs.Transaction,
	view confinedfs.View,
	record MutationRecord,
	phase, status string,
	artifact ArtifactEvidence,
	recordedAt time.Time,
) (PhaseEvidence, string, string, error) {
	operationRoot := evidenceRoot + "/" + record.ID
	if err := transaction.MkdirAll(operationRoot, 0o700); err != nil {
		return PhaseEvidence{}, "", "", err
	}
	if err := backupcustody.ProtectPrivatePath(
		filepath.Join(workspace, filepath.FromSlash(operationRoot)), true,
	); err != nil {
		return PhaseEvidence{}, "", "", err
	}
	sequence := uint64(len(record.Phases) + 1)
	previous := ""
	if len(record.Phases) > 0 {
		previous = record.Phases[len(record.Phases)-1].Digest
	}
	evidence := PhaseEvidence{
		APIVersion:  PhaseEvidenceAPIVersion,
		OperationID: record.ID, Sequence: sequence, Phase: phase, Status: status,
		Authority: record.Authority, Checkpoint: record.Checkpoint,
		Recovery: record.Recovery, Artifact: artifact,
		PreviousEvidenceDigest: previous, RecordedAt: recordedAt,
	}
	signing, err := phaseSigningBytes(evidence)
	if err != nil {
		return PhaseEvidence{}, "", "", err
	}
	evidence.Signature, err = localevidence.SignOwnerLifecycleMutation(workspace, signing)
	if err != nil {
		return PhaseEvidence{}, "", "", err
	}
	raw, err := resolvedplan.CanonicalJSON(evidence)
	if err != nil {
		return PhaseEvidence{}, "", "", err
	}
	sum := sha256.Sum256(raw)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	ref := fmt.Sprintf(
		"%s/%020d-%s.json",
		operationRoot, sequence, strings.TrimPrefix(digest, "sha256:"),
	)
	result, err := view.WriteAtomic0600NoReplace(ref, raw)
	if err != nil || !result.Installed || !result.FileSynced {
		if err == nil {
			err = errors.New("immutable phase evidence was not installed and synced")
		}
		return PhaseEvidence{}, "", "", fmt.Errorf("persist fleet phase evidence: %w", err)
	}
	if err := backupcustody.ProtectPrivatePath(
		filepath.Join(workspace, filepath.FromSlash(ref)), false,
	); err != nil {
		return PhaseEvidence{}, "", "", err
	}
	return evidence, ref, digest, nil
}

func validateMutation(mutation Mutation) error {
	if mutation.Contract.Name != mutation.Authority.Operation ||
		!mutation.Contract.Mutation || !mutation.Contract.TargetPlanRequired ||
		!mutation.Contract.OwnerApproval.Required ||
		!mutation.Contract.RecoveryRequired ||
		mutation.Contract.Evidence.Schema != PhaseEvidenceAPIVersion ||
		!mutation.Contract.Evidence.Immutable ||
		!mutation.Contract.Evidence.LocalCustody ||
		len(mutation.Contract.Phases) < 3 ||
		strings.TrimSpace(mutation.Authority.StackID) == "" ||
		!digestPattern.MatchString(mutation.Authority.CurrentPlanHash) ||
		!digestPattern.MatchString(mutation.Authority.TargetPlanHash) ||
		!digestPattern.MatchString(mutation.Authority.CurrentSpecHash) ||
		!digestPattern.MatchString(mutation.Authority.TargetSpecHash) ||
		!digestPattern.MatchString(mutation.Authority.CurrentInventoryHash) ||
		!digestPattern.MatchString(mutation.Authority.TargetInventoryHash) {
		return errors.New("fleet mutation authority is incomplete")
	}
	digest, err := canonicalContractDigest(mutation.Contract)
	if err != nil || digest != mutation.Authority.ContractDigest {
		return errors.New("fleet mutation contract digest is invalid")
	}
	return nil
}

func validatePreparedAuthority(
	checkpoint CheckpointAuthority,
	recovery RecoveryAuthority,
) error {
	if checkpoint.Required {
		if err := validateArtifact(ArtifactEvidence{
			Ref: checkpoint.Ref, Digest: checkpoint.Digest,
		}); err != nil {
			return fmt.Errorf("fleet mutation checkpoint: %w", err)
		}
	} else if checkpoint.Ref != "" || checkpoint.Digest != "" {
		return errors.New("fleet mutation checkpoint exists when the contract forbids it")
	}
	if !recovery.Required || strings.TrimSpace(recovery.Ref) == "" ||
		len(recovery.Ref) > 1024 || strings.ContainsAny(recovery.Ref, "\x00\r\n") {
		return errors.New("fleet mutation recovery authority is invalid")
	}
	return nil
}

func validateArtifact(artifact ArtifactEvidence) error {
	artifact.Ref = strings.TrimSpace(artifact.Ref)
	artifact.Digest = strings.TrimSpace(artifact.Digest)
	if artifact.Ref == "" || len(artifact.Ref) > 1024 ||
		strings.ContainsAny(artifact.Ref, "\x00\r\n") ||
		!digestPattern.MatchString(artifact.Digest) {
		return errors.New("fleet mutation artifact evidence is invalid")
	}
	return nil
}

func currentExactMutation(
	state *State,
	mutation Mutation,
	operationID string,
) (*MutationRecord, error) {
	if state == nil || len(state.Operations) == 0 ||
		state.CurrentOperation != operationID {
		return nil, errors.New("exact current fleet mutation is required")
	}
	record := &state.Operations[len(state.Operations)-1]
	if record.ID != operationID ||
		!reflectMutationAuthority(record.Authority, mutation.Authority) {
		return nil, errors.New("fleet mutation differs from persisted authority")
	}
	return record, nil
}
