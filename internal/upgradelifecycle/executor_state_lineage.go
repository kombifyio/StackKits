package upgradelifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localbackupruntime"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

func verifyExecutorStateSnapshotAnchor(
	workspaceRoot, ownerRef, coreModuleRef string,
	lineage backuplifecycle.AuthorityLineage,
	anchor backuplifecycle.SnapshotAnchor,
) error {
	owner, err := localevidence.LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return fmt.Errorf("executor state: load Owner authority for snapshot anchor: %w", err)
	}
	runtimeBinding, err := localevidence.LoadOwnerRuntimeBinding(workspaceRoot)
	if err != nil {
		return fmt.Errorf("executor state: load current Owner runtime binding: %w", err)
	}
	return verifyExecutorStateSnapshotAnchorWithAuthority(
		workspaceRoot, ownerRef, coreModuleRef, lineage, anchor, owner, runtimeBinding, nil,
	)
}

// verifyRetainedExecutorStateSnapshotAnchor verifies a checkpoint's anchor.
// Its lineage may name the binding digest of an older release; only then is
// the Owner binding the checkpoint retained read and verified for
// OwnerBindingMatchesLineage. A capture verifies before its blobs exist and
// always matches the live binding directly.
func verifyRetainedExecutorStateSnapshotAnchor(
	workspaceRoot string,
	transaction *confinedfs.Transaction,
	snapshot ExecutorStateSnapshot,
) error {
	owner, err := localevidence.LoadOwnerCustody(workspaceRoot)
	if err != nil {
		return fmt.Errorf("executor state: load Owner authority for snapshot anchor: %w", err)
	}
	runtimeBinding, err := localevidence.LoadOwnerRuntimeBinding(workspaceRoot)
	if err != nil {
		return fmt.Errorf("executor state: load current Owner runtime binding: %w", err)
	}
	var checkpointed *localevidence.OwnerRuntimeBinding
	for _, artifact := range snapshot.Artifacts {
		if artifact.ID != OwnerRuntimeBindingArtifactID ||
			localevidence.OwnerRuntimeBindingDigest(runtimeBinding) == snapshot.Lineage.OwnerBindingDigest {
			continue
		}
		raw, readErr := readExecutorStateRecoveryBlob(transaction, artifact)
		if readErr != nil {
			return readErr
		}
		retained, parseErr := localevidence.ParseOwnerRuntimeBinding(workspaceRoot, raw)
		if parseErr != nil {
			return fmt.Errorf("executor state: verify retained Owner runtime binding: %w", parseErr)
		}
		checkpointed = &retained
	}
	return verifyExecutorStateSnapshotAnchorWithAuthority(
		workspaceRoot, snapshot.OwnerRef, snapshot.CoreModuleRef, snapshot.Lineage,
		snapshot.KopiaSnapshotAnchor, owner, runtimeBinding, checkpointed,
	)
}

// OwnerRuntimeBindingArtifactID is the checkpoint artifact that retains the
// Owner runtime binding the lineage was sealed from.
const OwnerRuntimeBindingArtifactID = "owner-runtime-binding"

// OwnerBindingMatchesLineage accepts the current Owner runtime binding when
// its digest is the lineage's. Lineage sealed by v0.54.19 or earlier names the
// incarnation digest of the binding the checkpoint retained; a later Apply
// that replaced PocketID re-signed the binding with a new incarnation. Such a
// lineage is accepted only when the retained binding hashes to it and names
// the same owner identity as the current binding.
func OwnerBindingMatchesLineage(
	current localevidence.OwnerRuntimeBinding,
	lineageDigest string,
	checkpointed *localevidence.OwnerRuntimeBinding,
) bool {
	if localevidence.OwnerRuntimeBindingDigest(current) == lineageDigest {
		return true
	}
	return checkpointed != nil &&
		localevidence.IncarnationOwnerRuntimeBindingDigest(*checkpointed) == lineageDigest &&
		localevidence.OwnerRuntimeBindingDigest(*checkpointed) == localevidence.OwnerRuntimeBindingDigest(current)
}

// verifyExecutorStateSnapshotAnchorWithAuthority binds the anchor to the
// exact local Kopia repository of the sealed kit core (the Cloud standalone
// core writes kopia:local:cloud, the Basement core kopia:local:basement).
func verifyExecutorStateSnapshotAnchorWithAuthority(
	workspaceRoot, ownerRef, coreModuleRef string,
	lineage backuplifecycle.AuthorityLineage,
	anchor backuplifecycle.SnapshotAnchor,
	owner localevidence.OwnerCustody,
	runtimeBinding localevidence.OwnerRuntimeBinding,
	checkpointed *localevidence.OwnerRuntimeBinding,
) error {
	if err := backuplifecycle.VerifySnapshotAnchor(workspaceRoot, anchor); err != nil {
		return fmt.Errorf("executor state: verify Kopia snapshot anchor: %w", err)
	}
	persistedAnchor, err := backuplifecycle.LoadSnapshotAnchor(workspaceRoot, anchor.ID)
	if err != nil {
		return fmt.Errorf("executor state: load persisted Kopia snapshot anchor: %w", err)
	}
	if !reflect.DeepEqual(persistedAnchor, anchor) {
		return errors.New("executor state: embedded Kopia snapshot anchor differs from persisted restore anchor")
	}
	if anchor.OwnerRef != ownerRef ||
		owner.OwnerRef != ownerRef ||
		anchor.AuthorityRef != owner.Trust.HumanAuthorityRef ||
		anchor.Repository.RepositoryID != localbackupruntime.RepositoryIDForCoreModule(strings.TrimSpace(coreModuleRef)) ||
		runtimeBinding.OwnerRef != ownerRef ||
		runtimeBinding.PocketIDSubject != lineage.PocketIDSubject ||
		!OwnerBindingMatchesLineage(runtimeBinding, lineage.OwnerBindingDigest, checkpointed) ||
		!reflect.DeepEqual(anchor.Lineage, lineage) {
		return errors.New("executor state: Kopia snapshot anchor differs from Owner, authority, repository, or lineage")
	}
	return nil
}

func validateExecutorStateLineage(lineage backuplifecycle.AuthorityLineage) error {
	for _, digest := range []string{
		lineage.Binding.PlanHash, lineage.Binding.SpecHash, lineage.Binding.InventoryHash,
		lineage.Binding.DefinitionHash, lineage.Binding.Authority.CatalogHash,
		lineage.ManifestHash, lineage.GenerationReceiptHash, lineage.ApplyResultHash,
		lineage.ApplyReceiptHash, lineage.OwnerBindingDigest,
	} {
		if !validExecutorStateDigest(digest) {
			return errors.New("executor state: authority lineage contains an invalid digest")
		}
	}
	if strings.TrimSpace(lineage.PocketIDSubject) == "" ||
		strings.TrimSpace(lineage.Binding.CompilerVersion) == "" ||
		strings.TrimSpace(lineage.Binding.Renderer.ID) == "" ||
		strings.TrimSpace(lineage.Binding.Renderer.Version) == "" ||
		strings.TrimSpace(lineage.Binding.Authority.Class) == "" ||
		strings.TrimSpace(lineage.Binding.Authority.Document) == "" ||
		strings.TrimSpace(lineage.Binding.Authority.Issuer) == "" {
		return errors.New("executor state: authority lineage metadata is incomplete")
	}
	return nil
}

func executorStateRequestHash(snapshot ExecutorStateSnapshot) (string, error) {
	unsigned := snapshot
	unsigned.ID = ""
	unsigned.RequestHash = ""
	unsigned.CapturedAt = time.Time{}
	unsigned.Signature = localevidence.OwnerExecutorStateSignature{}
	canonical, err := resolvedplan.CanonicalJSON(unsigned)
	if err != nil {
		return "", err
	}
	return executorStateDigest(canonical), nil
}

func executorStateSnapshotID(snapshot ExecutorStateSnapshot) (string, error) {
	unsigned := snapshot
	unsigned.ID = ""
	unsigned.Signature = localevidence.OwnerExecutorStateSignature{}
	canonical, err := resolvedplan.CanonicalJSON(unsigned)
	if err != nil {
		return "", err
	}
	return executorStateDigest(canonical), nil
}

func executorStateSigningBytes(snapshot ExecutorStateSnapshot) ([]byte, error) {
	unsigned := snapshot
	unsigned.Signature = localevidence.OwnerExecutorStateSignature{}
	return resolvedplan.CanonicalJSON(unsigned)
}

func executorStateDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}
