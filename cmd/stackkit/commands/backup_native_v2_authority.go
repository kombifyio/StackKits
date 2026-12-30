package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/runtimeobservation"
)

type nativeV2BackupAuthority struct {
	OwnerRef           string
	AuthorityRef       string
	WorkspaceRoot      string
	OutputRoot         string
	Plan               generationartifact.VerifiedPlan
	Lineage            backuplifecycle.AuthorityLineage
	PolicyDigest       string
	PolicyArtifact     []byte
	Policy             localbackuppolicy.Policy
	AppliedAuthority   *nativeV2AppliedAuthority
	HistoricalCustody  *architecturev2.HistoricalAppliedRuntimeCustody
	HistoricalPlan     generationartifact.HistoricalPlan
	HistoricalManifest generationartifact.ArtifactManifest
	// Retained is set when the last signed Apply answers instead of the current
	// generation; Plan and AppliedAuthority are then empty.
	Retained         *nativeV2RetainedApply
	HistoricalStable *publicUpgradeBridge
	// Unsettled are the own applications this backup leaves out, because their
	// last change did not finish.
	Unsettled []string
}

func inspectNativeV2BackupAuthority(ctx context.Context, workspace, requestedSpec string) (nativeV2BackupAuthority, error) {
	if err := requireModernBackupSource(workspace, requestedSpec); err != nil {
		return nativeV2BackupAuthority{}, err
	}
	// The applied inspection contains the generated one, and each resolves the
	// whole plan. The generated one runs alone only to name the reason when
	// nothing current is applied.
	applied, appliedErr := inspectNativeV2BackupAppliedAuthority(ctx, workspace, requestedSpec, modernHomeBackupAdmitted(ctx))
	current := applied
	if appliedErr != nil {
		generated, err := inspectNativeV2Authority(ctx, workspace, requestedSpec, nativeV2InspectionOptions{backup: true})
		if err != nil {
			return nativeV2BackupAuthority{}, err
		}
		current = generated
	}
	// Deny unsupported application data operations from the verified current
	// delivery contract before opening Kopia or reading a historical checkpoint.
	if err := requireNativeBackupDelivery(workspace, current.Plan, current.Owner.Binding); err != nil {
		return nativeV2BackupAuthority{}, err
	}
	if appliedErr != nil {
		return nativeV2BackupAuthority{}, appliedErr
	}
	return buildNativeV2BackupAuthorityFromApplied(workspace, applied)
}

func buildNativeV2BackupAuthorityFromApplied(workspace string, applied nativeV2AppliedAuthority) (nativeV2BackupAuthority, error) {
	if err := requireNativeBackupDelivery(workspace, applied.Plan, applied.Owner.Binding); err != nil {
		return nativeV2BackupAuthority{}, err
	}
	heldRoot, err := confinedfs.Open(applied.WorkspaceRoot)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	defer heldRoot.Close()
	transaction, err := heldRoot.BeginTransaction()
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	defer transaction.Close()
	coreModuleRef, policyArtifactRequirement, err := nativeV2BackupPolicyRequirement(
		applied.Plan, applied.Owner.Binding.SiteRef, applied.Owner.Binding.NodeRef,
	)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	_, _, policy, err := readNativeV2BackupPolicyForArtifact(
		transaction, applied.Manifest, policyArtifactRequirement.ID,
	)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	if policy.Target.SiteRef != applied.Owner.Binding.SiteRef || policy.Target.NodeRef != applied.Owner.Binding.NodeRef {
		return nativeV2BackupAuthority{}, errors.New("local Kopia policy target differs from owner custody")
	}
	if policy.Source.CoreModuleRef != coreModuleRef {
		return nativeV2BackupAuthority{}, errors.New("local Kopia policy source differs from the applied Core profile")
	}
	policy, policyArtifact, policyDigest, unsettled, err := extendedBackupPolicy(workspace, policy)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	return nativeV2BackupAuthority{
		OwnerRef: applied.OwnerRef, AuthorityRef: applied.AuthorityRef, WorkspaceRoot: applied.WorkspaceRoot,
		OutputRoot: applied.OutputRoot, Plan: applied.Plan, Lineage: applied.Lineage,
		PolicyDigest: policyDigest, PolicyArtifact: policyArtifact, Policy: policy, AppliedAuthority: &applied, Unsettled: unsettled,
	}, nil
}
func currentApplyReceiptHash(
	workspace string,
	transaction *confinedfs.Transaction,
	verifiedApply architecturev2.VerifiedApplyResult,
) (string, error) {
	resultHash := verifiedApply.ResultHash()
	name := strings.TrimPrefix(resultHash, "sha256:") + ".json"
	if len(name) != 69 {
		return "", errors.New("current Apply result has an invalid content address")
	}
	receiptPath := filepath.ToSlash(filepath.Join(architectureV2ApplyEvidenceRoot, "receipts", name))
	raw, info, err := transaction.ReadStable(receiptPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 64<<10 {
		return "", errors.New("owner-signed Apply receipt is not a bounded content-addressed file")
	}
	canonicalResult, err := verifiedApply.Canonical()
	if err != nil {
		return "", err
	}
	if err := verifyOwnerApplyResultReceipt(workspace, canonicalResult, raw, resultHash); err != nil {
		return "", fmt.Errorf("verify exact owner-signed Apply receipt: %w", err)
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func workspaceRelativeBackupPath(workspace, target string) string {
	relative, err := filepath.Rel(workspace, target)
	if err != nil {
		return target
	}
	return filepath.ToSlash(relative)
}

func sameNativeV2BackupAuthority(left, right nativeV2BackupAuthority) bool {
	return left.OwnerRef == right.OwnerRef &&
		left.AuthorityRef == right.AuthorityRef &&
		left.WorkspaceRoot == right.WorkspaceRoot &&
		left.OutputRoot == right.OutputRoot &&
		bytes.Equal(left.Plan.Canonical(), right.Plan.Canonical()) &&
		left.PolicyDigest == right.PolicyDigest &&
		left.Lineage == right.Lineage &&
		bytes.Equal(left.PolicyArtifact, right.PolicyArtifact) &&
		reflect.DeepEqual(left.Policy, right.Policy) &&
		(left.Retained == nil) == (right.Retained == nil) &&
		samePublicUpgradeBridge(left.HistoricalStable, right.HistoricalStable)
}

// samePublicUpgradeBridge compares two historical upgrade bridges across a lock
// re-inspection without rejecting fresh wall-clock observation timestamps from
// repeated `verify --offline` / `verify` calls. Every authoritative plan,
// owner, apply, runtime, service, health, route, and release field stays exact.
func samePublicUpgradeBridge(left, right *publicUpgradeBridge) bool {
	if left == nil || right == nil {
		return left == right
	}
	normalizedLeft := *left
	normalizedRight := *right
	normalizedLeft.Verify = normalizeVerifyReportForAuthorityComparison(left.Verify)
	normalizedRight.Verify = normalizeVerifyReportForAuthorityComparison(right.Verify)
	normalizedLeft.LiveVerify = normalizeVerifyReportForAuthorityComparison(left.LiveVerify)
	normalizedRight.LiveVerify = normalizeVerifyReportForAuthorityComparison(right.LiveVerify)
	return reflect.DeepEqual(normalizedLeft, normalizedRight)
}

func normalizeVerifyReportForAuthorityComparison(report architectureV2VerifyReport) architectureV2VerifyReport {
	if len(report.Observations) == 0 {
		return report
	}
	observations := make([]runtimeobservation.Observation, len(report.Observations))
	for i, observation := range report.Observations {
		observation.ObservedAt = time.Time{}
		if len(observation.HTTPProbes) > 0 {
			probes := make([]runtimeobservation.HTTPProbeEvidence, len(observation.HTTPProbes))
			for j, probe := range observation.HTTPProbes {
				probe.ObservedAt = time.Time{}
				probe.ObservationRef = ""
				probe.ObservationDigest = ""
				probes[j] = probe
			}
			observation.HTTPProbes = probes
		}
		observations[i] = observation
	}
	report.Observations = observations
	return report
}
