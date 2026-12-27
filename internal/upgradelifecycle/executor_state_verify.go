package upgradelifecycle

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

func (store ExecutorStateStore) Load(workspaceRoot, snapshotID string) (ExecutorStateSnapshot, error) {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return ExecutorStateSnapshot{}, err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return ExecutorStateSnapshot{}, err
	}
	defer func() { _ = transaction.Close() }()
	lock, err := transaction.TryAcquireOutputLock(executorStateRoot)
	if err != nil {
		return ExecutorStateSnapshot{}, fmt.Errorf("executor state: acquire store lock: %w", err)
	}
	defer func() { _ = lock.Release() }()
	return store.loadWithTransaction(workspaceRoot, transaction, snapshotID)
}

func (store ExecutorStateStore) loadWithTransaction(
	workspaceRoot string,
	transaction *confinedfs.Transaction,
	snapshotID string,
) (ExecutorStateSnapshot, error) {
	snapshotPath, err := executorStateSnapshotPath(snapshotID)
	if err != nil {
		return ExecutorStateSnapshot{}, err
	}
	raw, info, err := transaction.ReadStableBounded(snapshotPath, executorStateMaxSnapshotBytes)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return ExecutorStateSnapshot{}, fmt.Errorf("executor state: read bounded snapshot: %w", err)
	}
	var snapshot ExecutorStateSnapshot
	if err := decodeExactJSON(raw, &snapshot); err != nil {
		return ExecutorStateSnapshot{}, fmt.Errorf("executor state: decode snapshot: %w", err)
	}
	if snapshot.ID != snapshotID {
		return ExecutorStateSnapshot{}, errors.New("executor state: snapshot content address differs from requested ID")
	}
	operation, exists, err := readExecutorStateOperation(transaction, snapshot.OperationID)
	if err != nil || !exists {
		return ExecutorStateSnapshot{}, errors.New("executor state: snapshot is not committed by an operation marker")
	}
	if operation.OperationID != snapshot.OperationID ||
		operation.RequestHash != snapshot.RequestHash ||
		operation.SnapshotID != snapshot.ID {
		return ExecutorStateSnapshot{}, errors.New("executor state: operation marker differs from snapshot")
	}
	if err := store.verifySnapshot(workspaceRoot, transaction, snapshot, true); err != nil {
		return ExecutorStateSnapshot{}, err
	}
	canonical, err := resolvedplan.CanonicalJSON(snapshot)
	if err != nil || !bytes.Equal(raw, canonical) {
		return ExecutorStateSnapshot{}, errors.New("executor state: snapshot is not canonical")
	}
	return snapshot, nil
}

func (store ExecutorStateStore) Verify(workspaceRoot string, snapshot ExecutorStateSnapshot) error {
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { _ = transaction.Close() }()
	lock, err := transaction.TryAcquireOutputLock(executorStateRoot)
	if err != nil {
		return fmt.Errorf("executor state: acquire store lock: %w", err)
	}
	defer func() { _ = lock.Release() }()
	operation, exists, err := readExecutorStateOperation(transaction, snapshot.OperationID)
	if err != nil || !exists ||
		operation.OperationID != snapshot.OperationID ||
		operation.RequestHash != snapshot.RequestHash ||
		operation.SnapshotID != snapshot.ID {
		return errors.New("executor state: snapshot is not committed by its operation marker")
	}
	return store.verifySnapshot(workspaceRoot, transaction, snapshot, true)
}

func (store ExecutorStateStore) verifySnapshot(
	workspaceRoot string,
	transaction *confinedfs.Transaction,
	snapshot ExecutorStateSnapshot,
	verifyBlobs bool,
) error {
	canonical, err := resolvedplan.CanonicalJSON(snapshot)
	if err != nil {
		return err
	}
	if len(canonical) > executorStateMaxSnapshotBytes {
		return errExecutorStateSnapshotMetadataLimit
	}
	blobs := executorStateBlobs(snapshot)
	if len(blobs) > defaultMaxFiles {
		return errors.New("executor state: recovery closure contains too many blobs")
	}
	if snapshot.APIVersion != ExecutorStateSnapshotAPIVersion ||
		!executorStateOperationPattern.MatchString(snapshot.OperationID) ||
		(snapshot.GenerationTarget != executorStateTargetCompose && !executorStateTargetExecutesOpenTofu(snapshot.GenerationTarget)) ||
		snapshot.OwnerRef == "" || snapshot.CapturedAt.IsZero() ||
		snapshot.KopiaSnapshotAnchor.ID == "" {
		return errors.New("executor state: snapshot contract is incomplete")
	}
	if err := validateExecutorStateRelease(snapshot.Release); err != nil {
		return err
	}
	if err := validateExecutorStateLineage(snapshot.Lineage); err != nil {
		return err
	}
	if !executorStateVersionPattern.MatchString(snapshot.Executable.Version) ||
		snapshot.Executable.Version != snapshot.Release.Version ||
		snapshot.Executable.Blob.Path != executorStateExecutablePath(snapshot.Release.Platform) ||
		snapshot.Executable.Blob.Mode != "0755" ||
		(snapshot.Executable.Server != nil &&
			(snapshot.Executable.Server.Path != executorStateServerExecutablePath(snapshot.Release.Platform) ||
				snapshot.Executable.Server.Mode != "0755")) {
		return errors.New("executor state: executor or Owner lineage is invalid")
	}
	requestHash, err := executorStateRequestHash(snapshot)
	if err != nil || requestHash != snapshot.RequestHash {
		return errors.New("executor state: request hash does not verify")
	}
	identity, err := executorStateSnapshotID(snapshot)
	if err != nil || identity != snapshot.ID {
		return errors.New("executor state: snapshot identity does not verify")
	}
	signingBytes, err := executorStateSigningBytes(snapshot)
	if err != nil {
		return err
	}
	if err := localevidence.VerifyOwnerExecutorState(workspaceRoot, signingBytes, snapshot.Signature); err != nil {
		return fmt.Errorf("executor state: verify Owner signature: %w", err)
	}
	if snapshot.Signature.OwnerRef != snapshot.OwnerRef {
		return errors.New("executor state: signature Owner differs from snapshot")
	}
	if err := verifyRetainedExecutorStateSnapshotAnchor(workspaceRoot, transaction, snapshot); err != nil {
		return err
	}
	profile, err := currentStateCoreProfileForCapture(ExecutorStateCaptureInput{
		GenerationTarget:      snapshot.GenerationTarget,
		CoreModuleRef:         snapshot.CoreModuleRef,
		CoreComposeArtifactID: snapshot.CoreComposeArtifactID,
		CorePolicyArtifactID:  snapshot.CorePolicyArtifactID,
	})
	if err != nil {
		return err
	}
	openTofu := executorStateTargetExecutesOpenTofu(snapshot.GenerationTarget)
	if openTofu {
		if snapshot.RuntimeCompose != (ExecutorStateBlob{}) {
			return errors.New("executor state: an OpenTofu snapshot must not carry native runtime Compose")
		}
		// A missing lock is accepted only here, after identity and Owner
		// signature verification, for checkpoints signed by older releases.
		if snapshot.OpenTofuLockVersion < 0 || snapshot.OpenTofuLockVersion > 1 {
			return errors.New("executor state: unsupported OpenTofu dependency lock version")
		}
		if err := validateExecutorStateOpenTofuRoots(snapshot.RuntimeOpenTofu, snapshot.Artifacts, profile, snapshot.OpenTofuLockVersion == 1); err != nil {
			return err
		}
		if err := requireExecutorStatePolicyArtifact(snapshot.Artifacts, profile); err != nil {
			return err
		}
	} else if snapshot.RuntimeCompose.Path != profile.RuntimeComposePath || len(snapshot.RuntimeOpenTofu) != 0 || snapshot.OpenTofuLockVersion != 0 {
		return errors.New("executor state: runtime Compose path is invalid")
	}
	sourceMatches := 0
	policyMatches := 0
	seenIDs := make(map[string]struct{})
	seenPaths := make(map[string]struct{})
	for _, blob := range blobs {
		if _, duplicate := seenIDs[blob.ID]; duplicate {
			return errors.New("executor state: duplicate blob ID")
		}
		seenIDs[blob.ID] = struct{}{}
		pathKey := strings.ToLower(blob.Path)
		for existing := range seenPaths {
			if executorStatePathsCollide(existing, pathKey) {
				return errors.New("executor state: case-folded blob path hierarchy collision")
			}
		}
		seenPaths[pathKey] = struct{}{}
	}
	for _, artifact := range snapshot.Artifacts {
		if openTofu {
			break
		}
		if artifact.Path == profile.ComposeOutputRef &&
			(profile.ComposeArtifactID == "" || artifact.ID == profile.ComposeArtifactID) {
			sourceMatches++
			if artifact.SHA256 != snapshot.RuntimeCompose.SHA256 {
				return errors.New("executor state: runtime Compose differs from source artifact")
			}
		}
		if profile.PolicyArtifactID != "" && artifact.ID == profile.PolicyArtifactID {
			policyMatches++
		}
	}
	if !openTofu && sourceMatches != 1 {
		return errors.New("executor state: governed Compose source is missing or ambiguous")
	}
	if !openTofu && profile.PolicyArtifactID != "" && policyMatches != 1 {
		return errors.New("executor state: selected Core source-policy artifact is missing or ambiguous")
	}
	if !verifyBlobs {
		return nil
	}
	remaining := defaultMaxExtractBytes
	for _, blob := range blobs {
		// A zero remaining budget may still contain an empty environment file.
		// Read at most one byte in that case and reject any non-empty result.
		size, err := verifyExecutorStateBlob(transaction, blob, min(executorStateMaxBlobBytes, max(remaining, 1)))
		if err != nil {
			return err
		}
		if size > remaining {
			return errors.New("executor state: recovery closure exceeds the bounded byte budget")
		}
		remaining -= size
	}
	return nil
}

func executorStateBlobs(snapshot ExecutorStateSnapshot) []ExecutorStateBlob {
	result := []ExecutorStateBlob{snapshot.Executable.Blob, snapshot.StackSpec}
	if snapshot.Executable.Server != nil {
		result = append(result, *snapshot.Executable.Server)
	}
	if snapshot.Inventory != nil {
		result = append(result, *snapshot.Inventory)
	}
	result = append(result, snapshot.Artifacts...)
	if executorStateTargetExecutesOpenTofu(snapshot.GenerationTarget) {
		return append(result, executorStateOpenTofuBlobs(snapshot.RuntimeOpenTofu)...)
	}
	result = append(result, snapshot.RuntimeCompose)
	return result
}
