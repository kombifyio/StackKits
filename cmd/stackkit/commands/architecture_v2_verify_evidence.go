package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const (
	ownerApplyResultReceiptAPIVersion = "stackkit.apply-result-receipt/v1"
	ownerApplyResultReceiptKind       = "OwnerSignedApplyResultReceipt"
	architectureV2ApplyEvidenceRoot   = ".stackkit/evidence/apply"
)

type ownerApplyResultReceipt struct {
	APIVersion string                                  `json:"apiVersion"`
	Kind       string                                  `json:"kind"`
	ResultHash string                                  `json:"resultHash"`
	Signature  localevidence.OwnerApplyResultSignature `json:"signature"`
}

func newOwnerApplyResultReceipt(workspaceRoot string, result architecturev2.VerifiedApplyResult) (ownerApplyResultReceipt, []byte, error) {
	canonicalResult, err := result.Canonical()
	if err != nil {
		return ownerApplyResultReceipt{}, nil, err
	}
	return newOwnerApplyResultReceiptForCanonical(workspaceRoot, canonicalResult, result.ResultHash())
}

func newOwnerApplyResultReceiptForCanonical(workspaceRoot string, canonicalResult []byte, resultHash string) (ownerApplyResultReceipt, []byte, error) {
	signature, err := localevidence.SignOwnerApplyResult(workspaceRoot, canonicalResult)
	if err != nil {
		return ownerApplyResultReceipt{}, nil, fmt.Errorf("sign canonical Architecture v2 Apply result: %w", err)
	}
	receipt := ownerApplyResultReceipt{
		APIVersion: ownerApplyResultReceiptAPIVersion, Kind: ownerApplyResultReceiptKind,
		ResultHash: resultHash, Signature: signature,
	}
	canonicalReceipt, err := resolvedplan.CanonicalJSON(receipt)
	if err != nil {
		return ownerApplyResultReceipt{}, nil, err
	}
	return receipt, canonicalReceipt, nil
}

const (
	memberApplyResultReceiptAPIVersion = "stackkit.member-apply-result-receipt/v1"
	memberApplyResultReceiptKind       = "MemberSignedApplyResultReceipt"
)

// memberApplyResultReceipt authenticates an Apply result produced on a Fleet
// member with its Home-certified member evidence key.
type memberApplyResultReceipt struct {
	APIVersion string                                `json:"apiVersion"`
	Kind       string                                `json:"kind"`
	ResultHash string                                `json:"resultHash"`
	Signature  localevidence.MemberEvidenceSignature `json:"signature"`
}

func newMemberApplyResultReceipt(key localevidence.MemberEvidenceKey, canonicalResult []byte, resultHash string) ([]byte, error) {
	signature, err := localevidence.SignMemberApplyResult(key, canonicalResult)
	if err != nil {
		return nil, fmt.Errorf("sign canonical Architecture v2 Apply result with the member evidence key: %w", err)
	}
	return resolvedplan.CanonicalJSON(memberApplyResultReceipt{
		APIVersion: memberApplyResultReceiptAPIVersion, Kind: memberApplyResultReceiptKind,
		ResultHash: resultHash, Signature: signature,
	})
}

// verifyMemberApplyResultReceipt accepts a member-signed result only under a
// valid Home-issued certificate for this member's exact tuple and plan.
func verifyMemberApplyResultReceipt(workspaceRoot string, canonicalResult, canonicalReceipt []byte, resultHash string) error {
	var receipt memberApplyResultReceipt
	decoder := json.NewDecoder(bytes.NewReader(canonicalReceipt))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&receipt); err != nil {
		return fmt.Errorf("decode member-signed Apply result receipt: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("member-signed Apply result receipt contains multiple JSON values")
	}
	want, err := resolvedplan.CanonicalJSON(receipt)
	if err != nil || !bytes.Equal(want, canonicalReceipt) || receipt.ResultHash != resultHash {
		return errors.New("member-signed Apply result receipt is malformed or not canonical")
	}
	evidence, err := fleetmember.LoadMemberEvidence(workspaceRoot, time.Now())
	if err != nil {
		return fmt.Errorf("verify member-signed Apply result receipt: %w", err)
	}
	if err := localevidence.VerifyMemberApplyResult(canonicalResult, receipt.Signature, evidence.Public); err != nil {
		return fmt.Errorf("verify member-signed Apply result receipt: %w", err)
	}
	return nil
}

func verifyOwnerApplyResultReceipt(workspaceRoot string, canonicalResult, canonicalReceipt []byte, resultHash string) error {
	var kind struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(canonicalReceipt, &kind); err == nil && kind.Kind == memberApplyResultReceiptKind {
		return verifyMemberApplyResultReceipt(workspaceRoot, canonicalResult, canonicalReceipt, resultHash)
	}
	var receipt ownerApplyResultReceipt
	decoder := json.NewDecoder(bytes.NewReader(canonicalReceipt))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&receipt); err != nil {
		return fmt.Errorf("decode owner-signed Apply result receipt: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("owner-signed Apply result receipt contains multiple JSON values")
	}
	want, err := resolvedplan.CanonicalJSON(receipt)
	if err != nil || !bytes.Equal(want, canonicalReceipt) ||
		receipt.APIVersion != ownerApplyResultReceiptAPIVersion ||
		receipt.Kind != ownerApplyResultReceiptKind || receipt.ResultHash != resultHash {
		return errors.New("owner-signed Apply result receipt is malformed or not canonical")
	}
	if err := localevidence.VerifyOwnerApplyResult(workspaceRoot, canonicalResult, receipt.Signature); err != nil {
		return fmt.Errorf("verify owner-signed Apply result receipt: %w", err)
	}
	return nil
}

// loadArchitectureV2AppliedRuntimeRequest reads the sealed runtime request of
// the current verified Product Apply result from the read-only verify authority.
func loadArchitectureV2AppliedRuntimeRequest(
	ctx context.Context,
	workspaceRoot string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
) (runtimeexecutor.ExecutionRequest, error) {
	_, _, receiptPath := plan.MetadataPaths(workspaceRoot)
	receipt, err := generationartifact.ReadReceipt(receiptPath)
	if err != nil {
		return runtimeexecutor.ExecutionRequest{}, err
	}
	gate := newArchitectureV2ExecutionGate()
	raw, err := gate.newVerifyAuthority(workspaceRoot, architectureV2ExecutionCLIOptions{})
	if err != nil {
		return runtimeexecutor.ExecutionRequest{}, err
	}
	if closer, ok := raw.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}
	verifyAuthority, verifies := raw.(architectureV2ProductVerifyAuthority)
	custody, holdsCustody := raw.(architectureV2AppliedRuntimeCustody)
	if !verifies || !holdsCustody {
		return runtimeexecutor.ExecutionRequest{}, errors.New("Architecture v2 verify authority has no applied runtime request custody")
	}
	result, err := readCurrentArchitectureV2ApplyResult(workspaceRoot, plan.Binding(), func(data []byte) (architecturev2.VerifiedApplyResult, error) {
		return verifyAuthority.VerifyProductApplyResult(architecturev2.ProductApplyResultVerificationInput{
			Plan: plan, Manifest: manifest, Receipt: receipt, Versions: gate.versions, Result: data,
		})
	})
	if err != nil {
		return runtimeexecutor.ExecutionRequest{}, err
	}
	requestDigest, err := architectureV2SharedRequestDigest(result)
	if err != nil {
		return runtimeexecutor.ExecutionRequest{}, err
	}
	if requestDigest == "" {
		return runtimeexecutor.ExecutionRequest{}, errors.New("verified Product Apply result has no applied runtime request custody")
	}
	return custody.LoadAppliedRuntimeRequest(ctx, requestDigest)
}

func readCurrentArchitectureV2ApplyResult(
	workspaceRoot string,
	binding generationartifact.PlanBinding,
	verify func([]byte) (architecturev2.VerifiedApplyResult, error),
) (architecturev2.VerifiedApplyResult, error) {
	if verify == nil {
		return architecturev2.VerifiedApplyResult{}, errors.New("Architecture v2 Apply result verifier is required")
	}
	return readCurrentArchitectureV2ApplyEvidence(workspaceRoot, binding, func(raw []byte) (architecturev2.VerifiedApplyResult, currentApplyEvidenceIdentity, error) {
		verified, err := verify(raw)
		if err != nil {
			return architecturev2.VerifiedApplyResult{}, currentApplyEvidenceIdentity{}, err
		}
		summary := verified.Summary()
		return verified, currentApplyEvidenceIdentity{ResultHash: verified.ResultHash(), AppliedAt: summary.AppliedAt}, nil
	})
}

type currentApplyEvidenceIdentity struct {
	ResultHash string
	AppliedAt  time.Time
}

var errApplyEvidenceOtherGeneration = errors.New("Apply evidence belongs to another generation")

// Both current execution verification and original-program history use the
// same content-addressed store, Owner/member receipt gate and latest-time rule.
// The visitor's result cannot escape this function before receipt verification.
func readCurrentArchitectureV2ApplyEvidence[T any](
	workspaceRoot string,
	binding generationartifact.PlanBinding,
	inspect func([]byte) (T, currentApplyEvidenceIdentity, error),
) (result T, returnErr error) {
	var zero T

	if inspect == nil {
		return zero, errors.New("Architecture v2 Apply result verifier is required")
	}
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return zero, fmt.Errorf("open workspace for Apply result verification: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return zero, fmt.Errorf("begin Apply result verification transaction: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()

	directory := path.Join(architectureV2ApplyEvidenceRoot, "results")
	entries, err := transaction.Walk(directory)
	if err != nil {
		return zero, fmt.Errorf("read Architecture v2 Apply results: %w", err)
	}
	if len(entries) < 2 {
		return zero, errors.New("Architecture v2 verification requires at least one persisted Apply result")
	}
	// Retained results are authoritative lifecycle/checkpoint evidence. Selection
	// scans that history linearly rather than rejecting a long-lived workspace.
	var (
		selected     T
		selectedAt   time.Time
		selectedHash string
		found        int
	)
	for _, entry := range entries[1:] {
		if !entry.Info.Mode().IsRegular() || path.Dir(entry.Path) != directory ||
			!strings.HasSuffix(path.Base(entry.Path), ".json") {
			return zero, fmt.Errorf("Architecture v2 Apply result directory contains an unsupported entry %q", entry.Path)
		}
		raw, _, err := transaction.ReadStable(entry.Path)
		if err != nil {
			return zero, err
		}
		var probe struct {
			Binding generationartifact.PlanBinding `json:"binding"`
		}
		if err := json.Unmarshal(raw, &probe); err != nil {
			return zero, fmt.Errorf("decode Apply result binding %q: %w", entry.Path, err)
		}
		if probe.Binding != binding {
			continue
		}
		verified, metadata, err := inspect(raw)
		if architecturev2.IsOtherGenerationApplyResult(err) || errors.Is(err, errApplyEvidenceOtherGeneration) {
			// Recorded for an earlier generation of this plan: regenerating
			// it (a coordinated rollback to a checkpoint regenerates the
			// checkpoint plan) wrote a new receipt, and the Apply that
			// followed recorded the result that binds to it.
			continue
		}
		if err != nil {
			return zero, fmt.Errorf("verify current Apply result %q: %w", entry.Path, err)
		}
		wantName := strings.TrimPrefix(metadata.ResultHash, "sha256:") + ".json"
		if path.Base(entry.Path) != wantName {
			return zero, fmt.Errorf("Apply result %q is not stored at its content address", entry.Path)
		}
		receiptPath := path.Join(architectureV2ApplyEvidenceRoot, "receipts", wantName)
		canonicalReceipt, receiptInfo, err := transaction.ReadStable(receiptPath)
		if err != nil {
			return zero, fmt.Errorf("read owner-signed Apply result receipt %q: %w", receiptPath, err)
		}
		if !receiptInfo.Mode().IsRegular() {
			return zero, fmt.Errorf("owner-signed Apply result receipt %q is not a regular file", receiptPath)
		}
		if err := verifyOwnerApplyResultReceipt(workspaceRoot, raw, canonicalReceipt, metadata.ResultHash); err != nil {
			return zero, fmt.Errorf("verify Apply result receipt %q: %w", receiptPath, err)
		}
		if metadata.AppliedAt.IsZero() {
			return zero, fmt.Errorf("Apply result %q has no verified Apply time", entry.Path)
		}
		found++
		if selectedAt.IsZero() || metadata.AppliedAt.After(selectedAt) {
			selected, selectedAt, selectedHash = verified, metadata.AppliedAt, metadata.ResultHash
		} else if metadata.AppliedAt.Equal(selectedAt) && metadata.ResultHash != selectedHash {
			return zero, fmt.Errorf("multiple current Apply results share the latest Apply time")
		}
	}
	if found == 0 {
		return zero, errors.New("no persisted Apply result matches the current ResolvedPlan and generation; run `stackkit apply` first")
	}
	return selected, nil
}
