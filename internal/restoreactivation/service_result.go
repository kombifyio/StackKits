package restoreactivation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

func signResult(
	workspace string,
	authority Authority,
	safetySnapshotID, status string,
	verification LiveVerification,
) (Result, error) {
	result := Result{
		APIVersion: ResultAPIVersion, OperationID: authority.OperationID,
		RestoreResultID:  authority.RestoreResultID,
		SafetySnapshotID: safetySnapshotID, PlanHash: authority.PlanHash,
		ManagedVolumeSetHash: authority.ManagedVolumeSetHash,
		Status:               status, Verification: verification,
	}
	canonical, err := canonicalUnsignedResult(result)
	if err != nil {
		return Result{}, err
	}
	sign := localevidence.SignOwnerRestoreActivation
	if lifecyclemutation.IsTransferActivationOperation(result.OperationID) {
		sign = localevidence.SignTransferActivation
	}
	result.Signature, err = sign(workspace, canonical)
	if err != nil {
		return Result{}, err
	}
	return result, nil
}

func canonicalUnsignedResult(result Result) ([]byte, error) {
	result.Signature = localevidence.OwnerRestoreActivationSignature{}
	return json.Marshal(result)
}

func VerifyResult(workspace string, result Result) error {
	if result.APIVersion != ResultAPIVersion ||
		!activationOperationPattern.MatchString(result.OperationID) ||
		result.RestoreResultID == "" || result.SafetySnapshotID == "" ||
		result.PlanHash == "" || result.ManagedVolumeSetHash == "" ||
		(result.Status != "activated" && result.Status != "recovered") {
		return errors.New("restoreactivation: result is incomplete")
	}
	if result.Verification.OwnerRef != result.Signature.OwnerRef ||
		result.Verification.PlanHash != result.PlanHash ||
		!result.Verification.ServicesVerified {
		return errors.New("restoreactivation: result verification differs from its signed authority")
	}
	canonical, err := canonicalUnsignedResult(result)
	if err != nil {
		return err
	}
	if lifecyclemutation.IsTransferActivationOperation(result.OperationID) {
		return localevidence.VerifyTransferActivation(workspace, canonical, result.Signature)
	}
	return localevidence.VerifyOwnerRestoreActivation(
		workspace, canonical, result.Signature,
	)
}

func bindResultAuthority(result Result, authority Authority, safetySnapshotID, status string) error {
	if result.OperationID != authority.OperationID || result.RestoreResultID != authority.RestoreResultID ||
		result.SafetySnapshotID != safetySnapshotID || result.PlanHash != authority.PlanHash ||
		result.ManagedVolumeSetHash != authority.ManagedVolumeSetHash || result.Status != status ||
		result.Signature.OwnerRef != authority.OwnerRef {
		return errors.New("restoreactivation: persisted result differs from the terminal journal authority")
	}
	return nil
}

// A finalizer can commit only part of a multi-application operation before
// failing. Its retry must carry the original signed evidence, including the
// original verification timestamp, so those committed transitions remain valid.
func resultForFinalization(workspace string, authority Authority, safetySnapshotID, status string, verification LiveVerification) (Result, error) {
	result, err := ReadResult(workspace, authority.OperationID)
	if errors.Is(err, errResultNotFound) {
		return signResult(workspace, authority, safetySnapshotID, status, verification)
	}
	if err != nil {
		return Result{}, err
	}
	if err := bindResultAuthority(result, authority, safetySnapshotID, status); err != nil {
		return Result{}, err
	}
	return result, nil
}

// ReadResult reads the canonical persisted result and verifies its local Owner signature.
// Callers must additionally bind it to their current Plan and operation evidence.
func ReadResult(workspace, operationID string) (Result, error) {
	if !activationOperationPattern.MatchString(operationID) {
		return Result{}, errors.New("restoreactivation: result operation ID is invalid")
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = transaction.Close() }()
	name := filepath.ToSlash(filepath.Join(resultRoot, operationID+".json"))
	exists, _, err := transaction.Exists(name)
	if err != nil {
		return Result{}, err
	}
	if !exists {
		return Result{}, errResultNotFound
	}
	raw, info, err := transaction.ReadStable(name)
	if err != nil {
		return Result{}, fmt.Errorf("restoreactivation: read persisted result: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Result{}, errors.New("restoreactivation: persisted result is not a regular file")
	}
	var result Result
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return Result{}, fmt.Errorf("restoreactivation: decode terminal result: %w", err)
	}
	canonical, err := json.MarshalIndent(result, "", "  ")
	if err != nil || !bytes.Equal(raw, canonical) {
		return Result{}, errors.New("restoreactivation: terminal result is not canonical")
	}
	if result.OperationID != operationID {
		return Result{}, errors.New("restoreactivation: terminal result operation differs from request")
	}
	if err := VerifyResult(workspace, result); err != nil {
		return Result{}, err
	}
	return result, nil
}

func persistResult(workspace string, result Result) error {
	if err := VerifyResult(workspace, result); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	if err := transaction.MkdirAll(resultEvidenceRoot, 0o700); err != nil {
		_ = transaction.Close()
		return err
	}
	evidenceRef, _, err := ResultEvidence(workspace, result)
	if err != nil {
		_ = transaction.Close()
		return err
	}
	if err := transaction.WriteFileExclusive(evidenceRef, encoded, 0o600); err != nil {
		existing, info, readErr := transaction.ReadStable(evidenceRef)
		if readErr != nil || !info.Mode().IsRegular() || !bytes.Equal(existing, encoded) {
			_ = transaction.Close()
			return fmt.Errorf("restoreactivation: persist content-addressed result: %w", err)
		}
	}
	if err := transaction.Close(); err != nil {
		return err
	}
	view, err := root.View(".")
	if err != nil {
		return err
	}
	name := filepath.ToSlash(filepath.Join(resultRoot, result.OperationID+".json"))
	_, err = view.WriteAtomic0600(name, encoded)
	return err
}

// ResultEvidence returns the immutable owner-custody location and digest of
// the exact signed activation result bytes persisted by the service.
func ResultEvidence(workspace string, result Result) (string, string, error) {
	if err := VerifyResult(workspace, result); err != nil {
		return "", "", err
	}
	encoded, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", "", err
	}
	digest := sha256.Sum256(encoded)
	digestText := "sha256:" + hex.EncodeToString(digest[:])
	ref := filepath.ToSlash(filepath.Join(
		resultEvidenceRoot, strings.TrimPrefix(digestText, "sha256:")+".json",
	))
	return ref, digestText, nil
}
