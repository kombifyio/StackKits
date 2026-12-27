package commands

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

type publicUpgradeSuccessAuthority struct {
	APIVersion         string    `json:"apiVersion"`
	OperationID        string    `json:"operationId"`
	TargetVersion      string    `json:"targetVersion"`
	TargetArchiveHash  string    `json:"targetArchiveHash"`
	PlanHash           string    `json:"planHash"`
	ManifestHash       string    `json:"manifestHash"`
	ApplyResultHash    string    `json:"applyResultHash"`
	EvidenceBundleHash string    `json:"evidenceBundleHash"`
	OwnerRef           string    `json:"ownerRef"`
	OwnerBindingHash   string    `json:"ownerBindingHash"`
	VerifiedAt         time.Time `json:"verifiedAt"`
}

func withUpgradeTransactionLock(
	workspace string,
	execute func(*confinedfs.Transaction) error,
) (returnErr error) {
	if execute == nil {
		return errors.New("upgrade transaction callback is required")
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	if err := transaction.MkdirAll(publicUpgradeTransactionRoot, 0o700); err != nil {
		return err
	}
	lock, err := transaction.TryAcquireOutputLock(publicUpgradeTransactionRoot)
	if err != nil {
		return fmt.Errorf("acquire exclusive standard upgrade transaction lock: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, lock.Release()) }()
	return execute(transaction)
}

func commitPublicUpgradeSuccess(
	transaction *confinedfs.Transaction,
	proof publicUpgradeSuccessAuthority,
) error {
	if transaction == nil || !validPublicUpgradeSuccessProof(proof) {
		return errors.New("verified upgrade success authority is incomplete")
	}
	canonical, err := resolvedplan.CanonicalJSON(proof)
	if err != nil {
		return err
	}
	return transaction.WriteFileExclusive(
		publicUpgradeTransactionRoot+"/"+proof.OperationID+".json",
		canonical,
		0o600,
	)
}

func newPublicUpgradeSuccessProof(
	operationID string, receipt releaseindex.Receipt, target publicUpgradeExecution, verifiedAt time.Time,
) publicUpgradeSuccessAuthority {
	return publicUpgradeSuccessAuthority{
		APIVersion:         publicUpgradeTransactionAPIVersion,
		OperationID:        operationID,
		TargetVersion:      receipt.Version,
		TargetArchiveHash:  "sha256:" + receipt.ArchiveSHA256,
		PlanHash:           target.PlanHash,
		ManifestHash:       target.ManifestHash,
		ApplyResultHash:    target.ApplyResultHash,
		EvidenceBundleHash: target.EvidenceBundleHash,
		OwnerRef:           target.OwnerRef,
		OwnerBindingHash:   target.OwnerBindingHash,
		VerifiedAt:         verifiedAt,
	}
}

func persistPublicUpgradeApplicationLifecycleResult(
	workspace string,
	result publicUpgradeTransaction,
) (string, string, error) {
	canonical, err := resolvedplan.CanonicalJSON(result)
	if err != nil {
		return "", "", fmt.Errorf("canonicalize upgrade lifecycle result: %w", err)
	}
	digest := architectureV2ApplicationLifecycleDigest(canonical)
	path := filepath.ToSlash(filepath.Join(
		".stackkit", "upgrades", "results",
		strings.TrimPrefix(digest, "sha256:")+".json",
	))
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return "", "", fmt.Errorf("open upgrade lifecycle result workspace: %w", err)
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return "", "", fmt.Errorf("begin upgrade lifecycle result transaction: %w", err)
	}
	defer func() { _ = transaction.Close() }()
	if err := transaction.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", "", fmt.Errorf("create upgrade lifecycle result directory: %w", err)
	}
	if err := transaction.WriteFileExclusive(path, canonical, 0o600); err != nil {
		existing, info, readErr := transaction.ReadStable(path)
		if readErr != nil || !info.Mode().IsRegular() || !bytes.Equal(existing, canonical) {
			return "", "", fmt.Errorf("persist content-addressed upgrade lifecycle result: %w", err)
		}
	}
	absoluteRoot := filepath.Join(root.Name(), ".stackkit", "upgrades")
	if err := backupcustody.ProtectPrivatePath(absoluteRoot, true); err != nil {
		return "", "", fmt.Errorf("protect upgrade lifecycle evidence root: %w", err)
	}
	if err := backupcustody.ProtectPrivatePath(
		filepath.Join(root.Name(), filepath.FromSlash(path)), false,
	); err != nil {
		return "", "", fmt.Errorf("protect upgrade lifecycle result: %w", err)
	}
	return path, digest, nil
}

func validPublicUpgradeSuccessProof(proof publicUpgradeSuccessAuthority) bool {
	return publicUpgradeOperationIDPattern.MatchString(proof.OperationID) &&
		nativeV2BackupDigestPattern.MatchString(proof.TargetArchiveHash) &&
		nativeV2BackupDigestPattern.MatchString(proof.PlanHash) &&
		nativeV2BackupDigestPattern.MatchString(proof.ManifestHash) &&
		nativeV2BackupDigestPattern.MatchString(proof.ApplyResultHash) &&
		nativeV2BackupDigestPattern.MatchString(proof.EvidenceBundleHash) &&
		nativeV2BackupDigestPattern.MatchString(proof.OwnerBindingHash) &&
		strings.TrimSpace(proof.OwnerRef) != "" &&
		!proof.VerifiedAt.IsZero()
}

func removePublicUpgradeSuccess(
	transaction *confinedfs.Transaction,
	operationID string,
) error {
	if transaction == nil ||
		!publicUpgradeOperationIDPattern.MatchString(operationID) {
		return errors.New("remove upgrade success authority requires exact operation")
	}
	path := publicUpgradeTransactionRoot + "/" + operationID + ".json"
	exists, info, err := transaction.Exists(path)
	if err != nil || !exists {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("upgrade success authority is not a regular file")
	}
	raw, _, err := transaction.ReadStable(path)
	if err != nil {
		return err
	}
	var proof publicUpgradeSuccessAuthority
	if err := decodeUpgradeExactJSON(raw, &proof); err != nil {
		return fmt.Errorf("decode upgrade success authority before rollback: %w", err)
	}
	canonical, err := resolvedplan.CanonicalJSON(proof)
	if proof.OperationID != operationID ||
		!validPublicUpgradeSuccessProof(proof) ||
		err != nil || !bytes.Equal(raw, canonical) {
		return errors.New(
			"upgrade success authority differs from rollback operation",
		)
	}
	if err := transaction.RemoveTree(path); err != nil {
		return err
	}
	exists, _, err = transaction.Exists(path)
	if err != nil {
		return err
	}
	if exists {
		return errors.New("upgrade success authority remained after rollback cleanup")
	}
	return nil
}
