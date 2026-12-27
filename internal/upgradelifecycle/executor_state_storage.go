package upgradelifecycle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

func executorStateStandaloneComposeID(project string) string {
	return executorStateStandaloneComposeIDPrefix + project
}

func executorStateStandaloneEnvironmentID(project string) string {
	return executorStateStandaloneEnvironmentIDPrefix + project
}

func executorStateStandaloneConfigID(project, relativePath string) string {
	sum := sha256.Sum256([]byte(relativePath))
	return executorStateStandaloneConfigIDPrefix + project + "-" + hex.EncodeToString(sum[:8])
}

func executorStateStandaloneEnvironmentBlob(id, relativePath, mode string) bool {
	if !strings.HasPrefix(id, executorStateStandaloneEnvironmentIDPrefix) {
		return false
	}
	project := strings.TrimPrefix(id, executorStateStandaloneEnvironmentIDPrefix)
	if !executorStateIDPattern.MatchString(project) || strings.Contains(project, "/") || mode != "0600" || !executorStateIDPattern.MatchString(id) {
		return false
	}
	wantPath := path.Join(".stackkit", "runtime", "applications", project, ".env")
	return filepathToSlash(relativePath) == wantPath
}

func validExecutorStateDigest(value string) bool {
	if !strings.HasPrefix(value, "sha256:") || len(value) != 71 {
		return false
	}
	decoded, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil && len(decoded) == sha256.Size && value == strings.ToLower(value)
}

func executorStateBlobPath(digest string) (string, error) {
	if !validExecutorStateDigest(digest) {
		return "", errors.New("executor state: invalid blob digest")
	}
	return path.Join(executorStateRoot, "blobs", strings.TrimPrefix(digest, "sha256:")), nil
}

// SnapshotInventoryBlobPath returns the content-addressed Inventory captured
// by a verified executor-state snapshot. Callers must load or verify the
// snapshot before handing this path to a release CLI.
func SnapshotInventoryBlobPath(snapshot ExecutorStateSnapshot) (string, error) {
	if snapshot.Inventory == nil {
		return "", nil
	}
	return executorStateBlobPath(snapshot.Inventory.SHA256)
}

// SnapshotRuntimeComposeBlobPath returns the original, signed runtime Compose
// definition. During an upgrade, target Generate may replace the active file
// before Apply checks whether the old runtime owns its published ports.
func SnapshotRuntimeComposeBlobPath(snapshot ExecutorStateSnapshot) (string, error) {
	profile, err := currentStateCoreProfileForCapture(ExecutorStateCaptureInput{
		GenerationTarget:      snapshot.GenerationTarget,
		CoreModuleRef:         snapshot.CoreModuleRef,
		CoreComposeArtifactID: snapshot.CoreComposeArtifactID,
		CorePolicyArtifactID:  snapshot.CorePolicyArtifactID,
	})
	if err != nil {
		return "", err
	}
	if executorStateTargetExecutesOpenTofu(snapshot.GenerationTarget) {
		for _, root := range snapshot.RuntimeOpenTofu {
			if root.ModuleRef == profile.ModuleRef {
				return executorStateBlobPath(root.Compose.SHA256)
			}
		}
		return "", errors.New("executor state: prior Core OpenTofu root is not governed")
	}
	if snapshot.RuntimeCompose.Path != profile.RuntimeComposePath {
		return "", errors.New("executor state: prior runtime Compose path is not governed")
	}
	return executorStateBlobPath(snapshot.RuntimeCompose.SHA256)
}

func executorStateSnapshotPath(snapshotID string) (string, error) {
	if !validExecutorStateDigest(snapshotID) {
		return "", errors.New("executor state: invalid snapshot ID")
	}
	return path.Join(executorStateRoot, "snapshots", strings.TrimPrefix(snapshotID, "sha256:")+".json"), nil
}

func executorStateOperationPath(operationID string) string {
	return path.Join(executorStateRoot, "operations", operationID+".json")
}

func persistExecutorStateBlob(
	transaction *confinedfs.Transaction,
	view confinedfs.View,
	identity ExecutorStateBlob,
	data []byte,
) error {
	if executorStateDigest(data) != identity.SHA256 {
		return errors.New("executor state: blob bytes differ from their identity")
	}
	blobPath, err := executorStateBlobPath(identity.SHA256)
	if err != nil {
		return err
	}
	return persistExecutorStateCAS(transaction, view, blobPath, data)
}

func persistExecutorStateCAS(
	transaction *confinedfs.Transaction,
	view confinedfs.View,
	target string,
	data []byte,
) error {
	if err := transaction.MkdirAll(path.Dir(target), 0o700); err != nil {
		return err
	}
	if err := syncExecutorStateHierarchy(transaction, path.Dir(target)); err != nil {
		return err
	}
	if _, err := view.WriteAtomic0600NoReplace(target, data); err != nil {
		existing, info, readErr := transaction.ReadStable(target)
		if readErr != nil || !info.Mode().IsRegular() || !bytes.Equal(existing, data) {
			return fmt.Errorf("executor state: atomically persist immutable CAS object: %w", err)
		}
	}
	return nil
}

func syncExecutorStateHierarchy(transaction *confinedfs.Transaction, directory string) error {
	for current := directory; ; current = path.Dir(current) {
		if _, err := transaction.SyncDirectory(current); err != nil {
			return fmt.Errorf("executor state: sync immutable store hierarchy %s: %w", current, err)
		}
		if current == "." {
			return nil
		}
	}
}

func verifyExecutorStateBlob(transaction *confinedfs.Transaction, blob ExecutorStateBlob, maxBytes int64) (int64, error) {
	if !executorStateIDPattern.MatchString(blob.ID) ||
		!executorStateModePattern.MatchString(blob.Mode) {
		return 0, errors.New("executor state: blob identity is invalid")
	}
	if _, err := confinedfs.ValidatePortablePath(blob.Path); err != nil {
		return 0, fmt.Errorf("executor state: blob path: %w", err)
	}
	blobPath, err := executorStateBlobPath(blob.SHA256)
	if err != nil {
		return 0, err
	}
	raw, info, err := transaction.ReadStableBounded(blobPath, maxBytes)
	if err != nil || !info.Mode().IsRegular() ||
		(info.Size() == 0 && !executorStateStandaloneEnvironmentBlob(blob.ID, blob.Path, blob.Mode)) {
		return 0, fmt.Errorf("executor state: read bounded blob: %w", err)
	}
	if executorStateDigest(raw) != blob.SHA256 {
		return 0, errors.New("executor state: blob digest does not verify")
	}
	return int64(len(raw)), nil
}

func readExecutorStateOperation(
	transaction *confinedfs.Transaction,
	operationID string,
) (executorStateOperation, bool, error) {
	raw, _, err := transaction.ReadStable(executorStateOperationPath(operationID))
	if errors.Is(err, os.ErrNotExist) {
		return executorStateOperation{}, false, nil
	}
	if err != nil {
		return executorStateOperation{}, false, err
	}
	var operation executorStateOperation
	if err := decodeExactJSON(raw, &operation); err != nil {
		return executorStateOperation{}, false, fmt.Errorf("executor state: decode operation: %w", err)
	}
	canonical, err := resolvedplan.CanonicalJSON(operation)
	if err != nil || !bytes.Equal(raw, canonical) ||
		operation.APIVersion != executorStateOperationAPIVersion ||
		operation.OperationID != operationID ||
		!validExecutorStateDigest(operation.RequestHash) ||
		!validExecutorStateDigest(operation.SnapshotID) {
		return executorStateOperation{}, false, errors.New("executor state: operation journal is invalid")
	}
	return operation, true, nil
}

func filepathToSlash(value string) string {
	return strings.ReplaceAll(value, `\`, "/")
}
