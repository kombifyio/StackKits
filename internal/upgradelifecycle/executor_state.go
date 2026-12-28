package upgradelifecycle

import (
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const (
	ExecutorStateSnapshotAPIVersion            = "stackkit.executor-state-snapshot/v1"
	executorStateOperationAPIVersion           = "stackkit.executor-state-operation/v1"
	executorStateRoot                          = ".stackkit/upgrades/executor-state"
	executorStateMaxSnapshotBytes              = 1 << 20
	executorStateMaxBlobBytes                  = 512 << 20
	executorStateStandaloneComposeIDPrefix     = "standalone-compose-"
	executorStateStandaloneEnvironmentIDPrefix = "standalone-env-"
	executorStateStandaloneConfigIDPrefix      = "standalone-config-"
)

var (
	errExecutorStateSnapshotMetadataLimit = errors.New("executor state: snapshot metadata exceeds its bounded read contract")
	executorStateOperationPattern         = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	executorStateIDPattern                = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	executorStateModePattern              = regexp.MustCompile(`^0[0-7]{3}$`)
	executorStateVersionPattern           = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z][0-9A-Za-z.-]*)?$`)
)

type ExecutorStateRelease struct {
	// Authority is empty for a verified installed release and
	// ExecutorStateReleaseRunningExecutable for the running executable.
	Authority              string                `json:"authority,omitempty"`
	Kit                    string                `json:"kit"`
	Version                string                `json:"version"`
	Channel                releaseindex.Channel  `json:"channel"`
	Platform               releaseindex.Platform `json:"platform"`
	ArchiveSHA256          string                `json:"archiveSha256"`
	SBOMSHA256             string                `json:"sbomSha256"`
	AttestationSHA256      string                `json:"attestationSha256"`
	TrustedRootSHA256      string                `json:"trustedRootSha256"`
	IndexSHA256            string                `json:"indexSha256"`
	IndexAttestationSHA256 string                `json:"indexAttestationSha256"`
	AttestationIssuer      string                `json:"attestationIssuer"`
	CertificateIdentity    string                `json:"certificateIdentity"`
	AttestationSubject     string                `json:"attestationSubject"`
	PredicateType          string                `json:"predicateType"`
}

type ExecutorStateBlobInput struct {
	ID   string
	Path string
	Mode string
	Data []byte
}

type ExecutorStateBlob struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Mode   string `json:"mode"`
	SHA256 string `json:"sha256"`
}

type ExecutorStateExecutableInput struct {
	Blob ExecutorStateBlobInput
	// Server is the release's stackkit-server. The v2 Core stages it from
	// beside the executing stackkit, so a recovery Apply needs it too.
	// Releases that predate the Core server ship none.
	Server *ExecutorStateBlobInput
}

type ExecutorStateExecutable struct {
	Version string             `json:"version"`
	Blob    ExecutorStateBlob  `json:"blob"`
	Server  *ExecutorStateBlob `json:"server,omitempty"`
}

type ExecutorStateCaptureInput struct {
	OperationID           string
	GenerationTarget      string
	CoreModuleRef         string
	CoreComposeArtifactID string
	CorePolicyArtifactID  string
	Release               releaseindex.VerifiedInstallation
	// RunningRelease replaces Release when the prior release is the running
	// executable and no workspace release cache holds it.
	RunningRelease *RunningExecutableRelease
	Executable     ExecutorStateExecutableInput
	Lineage        backuplifecycle.AuthorityLineage
	StackSpec      ExecutorStateBlobInput
	Inventory      *ExecutorStateBlobInput
	Artifacts      []ExecutorStateBlobInput
	RuntimeCompose ExecutorStateBlobInput
	// RuntimeOpenTofu replaces RuntimeCompose when the generation target
	// executes OpenTofu (opentofu or terramate).
	RuntimeOpenTofu     []ExecutorStateOpenTofuRootInput
	KopiaSnapshotAnchor backuplifecycle.SnapshotAnchor
}

type executorStateCaptureInput = ExecutorStateCaptureInput

type verifiedExecutorStateCaptureToken struct{}

// VerifiedExecutorStateCapture is an immutable authority handle created only
// after re-verifying the exact current Plan/Generation/Apply/Owner/Backup
// closure. No package outside upgradelifecycle can invoke state persistence
// from caller-assembled inputs.
type VerifiedExecutorStateCapture struct {
	token   *verifiedExecutorStateCaptureToken
	input   executorStateCaptureInput
	release ExecutorStateRelease
}

type ExecutorStateSnapshot struct {
	APIVersion            string                                    `json:"apiVersion"`
	ID                    string                                    `json:"id"`
	RequestHash           string                                    `json:"requestHash"`
	OwnerRef              string                                    `json:"ownerRef"`
	OperationID           string                                    `json:"operationId"`
	GenerationTarget      string                                    `json:"generationTarget"`
	CoreModuleRef         string                                    `json:"coreModuleRef,omitempty"`
	CoreComposeArtifactID string                                    `json:"coreComposeArtifactId,omitempty"`
	CorePolicyArtifactID  string                                    `json:"corePolicyArtifactId,omitempty"`
	Release               ExecutorStateRelease                      `json:"release"`
	Executable            ExecutorStateExecutable                   `json:"executable"`
	Lineage               backuplifecycle.AuthorityLineage          `json:"lineage"`
	StackSpec             ExecutorStateBlob                         `json:"stackSpec"`
	Inventory             *ExecutorStateBlob                        `json:"inventory,omitempty"`
	Artifacts             []ExecutorStateBlob                       `json:"artifacts"`
	RuntimeCompose        ExecutorStateBlob                         `json:"runtimeCompose,omitzero"`
	RuntimeOpenTofu       []ExecutorStateOpenTofuRoot               `json:"runtimeOpenTofu,omitempty"`
	OpenTofuLockVersion   int                                       `json:"openTofuLockVersion,omitempty"`
	KopiaSnapshotAnchor   backuplifecycle.SnapshotAnchor            `json:"kopiaSnapshotAnchor"`
	CapturedAt            time.Time                                 `json:"capturedAt"`
	Signature             localevidence.OwnerExecutorStateSignature `json:"signature"`
}

type executorStateOperation struct {
	APIVersion  string `json:"apiVersion"`
	OperationID string `json:"operationId"`
	RequestHash string `json:"requestHash"`
	SnapshotID  string `json:"snapshotId"`
}

type ExecutorStateStore struct {
	Now func() time.Time
	// Attestations, when set, lets read-only rollback custody and recreation
	// verify a checkpoint's prior release archive in workspace release custody
	// offline when that checkpoint pins a different OpenTofu provider set than
	// the running CLI.
	Attestations releaseindex.AttestationVerifier
}

func (store ExecutorStateStore) Capture(
	workspaceRoot string,
	verified VerifiedExecutorStateCapture,
) (ExecutorStateSnapshot, error) {
	if verified.token == nil {
		return ExecutorStateSnapshot{}, errors.New("executor state: verified current-state authority is required")
	}
	input := verified.input
	owner, err := localevidence.LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return ExecutorStateSnapshot{}, fmt.Errorf("executor state: verify local Owner custody: %w", err)
	}
	if err := verifyExecutorStateSnapshotAnchor(
		workspaceRoot, owner.OwnerRef, input.CoreModuleRef, input.Lineage, input.KopiaSnapshotAnchor,
	); err != nil {
		return ExecutorStateSnapshot{}, err
	}
	release := verified.release
	if err := validateExecutorStateRelease(release); err != nil {
		return ExecutorStateSnapshot{}, errors.New("executor state: verified current-state release authority is required")
	}
	snapshot, payloads, err := prepareExecutorStateSnapshot(owner.OwnerRef, release, input)
	if err != nil {
		return ExecutorStateSnapshot{}, err
	}
	snapshot.RequestHash, err = executorStateRequestHash(snapshot)
	if err != nil {
		return ExecutorStateSnapshot{}, err
	}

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
	view, err := root.View(".")
	if err != nil {
		return ExecutorStateSnapshot{}, err
	}

	existing, exists, err := readExecutorStateOperation(transaction, input.OperationID)
	if err != nil {
		return ExecutorStateSnapshot{}, err
	}
	if exists {
		if existing.RequestHash != snapshot.RequestHash {
			return ExecutorStateSnapshot{}, errors.New("executor state: operation ID is already bound to a different recovery request")
		}
		loaded, err := store.loadWithTransaction(workspaceRoot, transaction, existing.SnapshotID)
		if err != nil {
			return ExecutorStateSnapshot{}, err
		}
		if loaded.RequestHash != existing.RequestHash || loaded.OperationID != existing.OperationID {
			return ExecutorStateSnapshot{}, errors.New("executor state: operation journal differs from its snapshot")
		}
		return loaded, nil
	}

	now := store.Now
	if now == nil {
		now = time.Now
	}
	snapshot.CapturedAt = now().UTC()
	if snapshot.CapturedAt.IsZero() {
		return ExecutorStateSnapshot{}, errors.New("executor state: capture time is required")
	}
	snapshot.ID, err = executorStateSnapshotID(snapshot)
	if err != nil {
		return ExecutorStateSnapshot{}, err
	}
	signingBytes, err := executorStateSigningBytes(snapshot)
	if err != nil {
		return ExecutorStateSnapshot{}, err
	}
	snapshot.Signature, err = localevidence.SignOwnerExecutorState(workspaceRoot, signingBytes)
	if err != nil {
		return ExecutorStateSnapshot{}, err
	}
	if err := store.verifySnapshot(workspaceRoot, transaction, snapshot, false); err != nil {
		return ExecutorStateSnapshot{}, err
	}

	for _, payload := range payloads {
		if err := persistExecutorStateBlob(transaction, view, payload.identity, payload.data); err != nil {
			return ExecutorStateSnapshot{}, err
		}
	}
	canonical, err := resolvedplan.CanonicalJSON(snapshot)
	if err != nil {
		return ExecutorStateSnapshot{}, err
	}
	snapshotPath, err := executorStateSnapshotPath(snapshot.ID)
	if err != nil {
		return ExecutorStateSnapshot{}, err
	}
	if err := persistExecutorStateCAS(transaction, view, snapshotPath, canonical); err != nil {
		return ExecutorStateSnapshot{}, err
	}
	if err := store.verifySnapshot(workspaceRoot, transaction, snapshot, true); err != nil {
		return ExecutorStateSnapshot{}, err
	}
	operation := executorStateOperation{
		APIVersion:  executorStateOperationAPIVersion,
		OperationID: input.OperationID,
		RequestHash: snapshot.RequestHash,
		SnapshotID:  snapshot.ID,
	}
	canonicalOperation, err := resolvedplan.CanonicalJSON(operation)
	if err != nil {
		return ExecutorStateSnapshot{}, err
	}
	if err := persistExecutorStateCAS(transaction, view, executorStateOperationPath(input.OperationID), canonicalOperation); err != nil {
		return ExecutorStateSnapshot{}, err
	}
	committed, exists, err := readExecutorStateOperation(transaction, input.OperationID)
	if err != nil || !exists || committed != operation {
		return ExecutorStateSnapshot{}, errors.New("executor state: committed operation marker does not verify")
	}
	if err := store.verifySnapshot(workspaceRoot, transaction, snapshot, true); err != nil {
		return ExecutorStateSnapshot{}, err
	}
	return snapshot, nil
}
