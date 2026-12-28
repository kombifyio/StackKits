package fleetlifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

func reflectMutationAuthority(left, right MutationAuthority) bool {
	return left == right
}

func refreshMutationRecord(state *State, record *MutationRecord) {
	index := len(state.Operations) - 1
	record.Digest = mutationRecordDigest(*record)
	state.Operations[index] = *record
	state.UpdatedAt = record.UpdatedAt
}

func currentMutation(state State) *MutationRecord {
	if len(state.Operations) == 0 {
		return nil
	}
	return &state.Operations[len(state.Operations)-1]
}

func mutationRecordDigest(record MutationRecord) string {
	record.Digest = ""
	raw, _ := resolvedplan.CanonicalJSON(record)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func stateDigest(state State) string {
	state.StateDigest = ""
	state.Signature = localevidence.OwnerLifecycleMutationSignature{}
	raw, _ := resolvedplan.CanonicalJSON(state)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func stateSigningBytes(state State) ([]byte, error) {
	state.Signature = localevidence.OwnerLifecycleMutationSignature{}
	return resolvedplan.CanonicalJSON(state)
}

func phaseSigningBytes(evidence PhaseEvidence) ([]byte, error) {
	evidence.Signature = localevidence.OwnerLifecycleMutationSignature{}
	return resolvedplan.CanonicalJSON(evidence)
}

func workspaceDigest(workspace string) string {
	absolute, _ := filepath.Abs(filepath.Clean(workspace))
	sum := sha256.Sum256([]byte(absolute))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func normalizedMutationTime(now time.Time) time.Time {
	if now.IsZero() {
		return time.Now().UTC()
	}
	return now.UTC()
}

func validMutationStatus(status string) bool {
	return status == StatusRunning || status == StatusRecoveryRequired ||
		status == StatusSucceeded || status == StatusRecovered
}
