package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/advancedcapability"
	"github.com/kombifyio/stackkits/internal/advancedchangeset"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/terramatehost"
)

// verifiedAdvancedMutation is an admission whose fresh renders matched the
// Owner-signed change set. The renders are done, so it keeps the verified
// candidate plan and releases the embedded authority and resolutions.
type verifiedAdvancedMutation struct {
	admission     advancedChangeSetAdmission
	record        advancedchangeset.Record
	digest        string
	candidate     architecturev2renderer.RenderResult
	candidatePlan generationartifact.VerifiedPlan
	baselinePlan  generationartifact.VerifiedPlan
	// baselineLayout is the local host layout of the applied generation; an
	// Advanced drift reconcile forces its drifted stacks through it before
	// the target generate replaces that generation.
	baselineLayout *terramatehost.Layout
	// baselineArtifacts are the Owner-approved baseline render's artifact
	// bytes by ID, kept for an Advanced drift reconcile only: the governed
	// runtime files it restores before its checkpoint are rendered from them.
	baselineArtifacts map[string][]byte
	// candidateBackupAuthority is the owner custody authority of the node's
	// backup target under the candidate; set with admission.candidateBackup.
	candidateBackupAuthority *backupcustody.S3TargetAuthority
}

// advancedMutationFingerprint is the comparable identity of a pre-side-effect
// verification; the locked revalidation compares against it without keeping
// the first verification's authority alive.
type advancedMutationFingerprint struct {
	admission   advancedAdmissionFingerprint
	changeSetID string
	digest      string
}

func (verified verifiedAdvancedMutation) fingerprint() advancedMutationFingerprint {
	return advancedMutationFingerprint{
		admission: verified.admission.fingerprint(), changeSetID: verified.record.ChangeSetID, digest: verified.digest,
	}
}

func verifyAdvancedMutation(
	ctx context.Context,
	workspace, capabilityPath, candidatePath, changeSetID, expectedDigest, operation string,
	now time.Time,
) (verifiedAdvancedMutation, error) {
	admission, err := admitAdvancedChangeSetOperation(
		workspace, capabilityPath, candidatePath, now, operation,
	)
	if err != nil {
		return verifiedAdvancedMutation{}, err
	}
	capabilityDigest := sha256.Sum256(admission.capabilityRaw)
	verifyOwner := func(unsigned []byte, signature advancedchangeset.OwnerSignature) error {
		return localevidence.VerifyOwnerAdvancedChangeSet(
			workspace, unsigned, localevidence.OwnerAdvancedChangeSetSignature(signature),
		)
	}
	request := advancedchangeset.VerificationRequest{
		Now:                  now,
		CapabilityID:         admission.grant.CapabilityID,
		CapabilitySHA256:     "sha256:" + hex.EncodeToString(capabilityDigest[:]),
		KeyID:                admission.grant.KeyID,
		StackID:              admission.grant.StackID,
		OwnerRef:             admission.grant.OwnerRef,
		UIManagerRef:         admission.grant.UIManagerRef,
		RILRef:               admission.grant.RILRef,
		BaselinePlanHash:     admission.baselinePlanHash,
		CandidatePlanHash:    admission.candidate.PlanHash,
		CapabilityExpiresAt:  admission.grant.ExpiresAt,
		VerifyOwnerSignature: verifyOwner,
	}
	record, raw, err := loadPinnedAdvancedChangeSet(workspace, changeSetID, expectedDigest, request)
	if err != nil {
		return verifiedAdvancedMutation{}, err
	}
	if record.Empty() && operation != advancedcapability.OperationDriftReconcileAdvanced {
		return verifiedAdvancedMutation{}, &advancedchangeset.Error{
			Code: advancedchangeset.ErrInvalid, Field: "changes",
			Detail: "an empty change set only drives drift.reconcile.advanced",
		}
	}
	baseline, candidate, err := renderAdvancedAdmission(ctx, admission)
	if err != nil {
		return verifiedAdvancedMutation{}, err
	}
	candidatePlan, err := admission.service.VerifyCanonicalPlan(admission.candidate.CanonicalPlan)
	if err != nil {
		return verifiedAdvancedMutation{}, fmt.Errorf("verify Advanced candidate lifecycle plan: %w", err)
	}
	baselineResolution, err := admission.baselineCurrent.Result()
	if err != nil {
		return verifiedAdvancedMutation{}, err
	}
	baselinePlan, err := admission.service.VerifyCanonicalPlan(baselineResolution.CanonicalPlan)
	if err != nil {
		return verifiedAdvancedMutation{}, fmt.Errorf("verify Advanced baseline removal plan: %w", err)
	}
	baselineHash, err := advancedchangeset.RenderSHA256(baseline)
	if err != nil {
		return verifiedAdvancedMutation{}, err
	}
	candidateHash, err := advancedchangeset.RenderSHA256(candidate)
	if err != nil {
		return verifiedAdvancedMutation{}, err
	}
	if record.BaselineRenderSHA256 != baselineHash ||
		record.CandidateRenderSHA256 != candidateHash {
		return verifiedAdvancedMutation{}, &advancedchangeset.Error{
			Code:   advancedchangeset.ErrStale,
			Field:  "render",
			Detail: "fresh renderer output differs from the exact Owner-approved change set",
		}
	}
	// The Terramate scope is re-derived from the fresh renders and the local
	// binding; a different stack set or host project is a stale change set.
	scope, err := advancedchangeset.DeriveTerramateScope(
		baseline.Artifacts(), candidate.Artifacts(), record.Changes,
		admission.owner.Binding.SiteRef, admission.owner.Binding.NodeRef,
	)
	if err != nil {
		return verifiedAdvancedMutation{}, err
	}
	if strings.Join(scope.AffectedStacks, ",") != strings.Join(record.AffectedStacks, ",") ||
		scope.HostManifestSHA256 != record.TerramateHostManifestSHA256 {
		return verifiedAdvancedMutation{}, &advancedchangeset.Error{
			Code:   advancedchangeset.ErrStale,
			Field:  "terramate",
			Detail: "affected stacks or the local Terramate host project differ from the Owner-approved change set",
		}
	}
	// A baseline of another generation target has no stack graph and no
	// stack to force; forceConverge fails closed if a reconcile needs one.
	var baselineLayout *terramatehost.Layout
	var baselineArtifacts map[string][]byte
	if operation == advancedcapability.OperationDriftReconcileAdvanced {
		if layout, layoutErr := terramatehost.PlanFromArtifacts(
			baseline.Artifacts(), admission.owner.Binding.SiteRef, admission.owner.Binding.NodeRef,
		); layoutErr == nil {
			baselineLayout = &layout
		}
		baselineArtifacts = make(map[string][]byte)
		for _, artifact := range baseline.Artifacts() {
			baselineArtifacts[artifact.ID] = artifact.Bytes
		}
	}
	var backupAuthority *backupcustody.S3TargetAuthority
	if admission.candidateBackup != nil {
		authority, authorityErr := advancedCandidateBackupAuthority(candidatePlan, candidate, admission.owner)
		if authorityErr != nil {
			return verifiedAdvancedMutation{}, fmt.Errorf("derive the candidate backup target authority: %w", authorityErr)
		}
		backupAuthority = &authority
	}
	digest := sha256.Sum256(raw)
	// The target regenerates through the installed release; the embedded
	// authority and both resolutions are no longer needed.
	admission.service = nil
	admission.baselineCurrent = architecturev2.CurrentResolution{}
	admission.candidateCurrent = architecturev2.CurrentResolution{}
	return verifiedAdvancedMutation{
		admission: admission, record: record,
		digest:    "sha256:" + hex.EncodeToString(digest[:]),
		candidate: candidate, candidatePlan: candidatePlan, baselinePlan: baselinePlan,
		baselineLayout: baselineLayout, baselineArtifacts: baselineArtifacts,
		candidateBackupAuthority: backupAuthority,
	}, nil
}

func loadPinnedAdvancedChangeSet(
	workspace, changeSetID, expectedDigest string,
	request advancedchangeset.VerificationRequest,
) (advancedchangeset.Record, []byte, error) {
	// Store.Load enforces confinement and owner-only ACLs before we inspect the
	// same content-addressed path. The second Verify closes the replacement
	// race and binds the exact returned bytes.
	if _, err := (advancedchangeset.Store{WorkspaceRoot: workspace}).Load(changeSetID, request); err != nil {
		return advancedchangeset.Record{}, nil, err
	}
	name := strings.TrimPrefix(changeSetID, "sha256:") + ".json"
	path := filepath.Join(workspace, ".stackkit", "advanced", "change-sets", name)
	if err := backupcustody.RequirePrivatePath(path, false); err != nil {
		return advancedchangeset.Record{}, nil, err
	}
	raw, err := readAdvancedRegular(path, maxAdvancedCandidateBytes, "Advanced change set")
	if err != nil {
		return advancedchangeset.Record{}, nil, err
	}
	sum := sha256.Sum256(raw)
	actual := "sha256:" + hex.EncodeToString(sum[:])
	if actual != expectedDigest {
		return advancedchangeset.Record{}, nil, &advancedchangeset.Error{
			Code:   advancedchangeset.ErrInvalid,
			Field:  "expect-sha256",
			Detail: "stored change-set bytes do not match the exact requested digest",
		}
	}
	record, err := advancedchangeset.Verify(raw, request)
	if err != nil {
		return advancedchangeset.Record{}, nil, err
	}
	if record.ChangeSetID != changeSetID {
		return advancedchangeset.Record{}, nil, errors.New("verified change-set content address changed")
	}
	if err := backupcustody.RequirePrivatePath(path, false); err != nil {
		return advancedchangeset.Record{}, nil, err
	}
	return record, raw, nil
}

// renderAdvancedAdmission renders the baseline in the governed workspace and
// the candidate in a private temporary workspace, one after the other: each
// authorization is closed before the next one opens, so only the two compact
// render results outlive their phase.
func renderAdvancedAdmission(
	ctx context.Context,
	admission advancedChangeSetAdmission,
) (baseline, candidate architecturev2renderer.RenderResult, err error) {
	tempRoot, err := os.MkdirTemp("", "stackkit-advanced-render-*")
	if err != nil {
		return baseline, candidate, fmt.Errorf("create bounded Advanced render workspace: %w", err)
	}
	defer func() { _ = os.RemoveAll(tempRoot) }()
	if err := os.Chmod(tempRoot, 0o700); err != nil { // #nosec G302 -- Mode 0700 gives access only to the owner; directories and verified binaries require execute permission.
		return baseline, candidate, fmt.Errorf("protect Advanced render workspace: %w", err)
	}
	if err := backupcustody.ProtectPrivatePath(tempRoot, true); err != nil {
		return baseline, candidate, fmt.Errorf("protect Advanced render workspace ACL: %w", err)
	}
	workspace, err := filepath.Abs(admission.workspace)
	if err != nil {
		return baseline, candidate, err
	}
	registry, err := architecturev2renderer.NewProductRegistry()
	if err != nil {
		return baseline, candidate, err
	}
	advancedChangeSetPrepareEvent("render-baseline")
	baseline, err = renderAdvancedResolution(ctx, admission.service, admission.baselineCurrent, filepath.Clean(workspace), registry)
	if err != nil {
		return baseline, candidate, err
	}
	advancedChangeSetPrepareEvent("render-candidate")
	candidatePlan, err := admission.service.VerifyCanonicalPlan(admission.candidate.CanonicalPlan)
	if err != nil {
		return baseline, candidate, err
	}
	candidatePlanPath, _, _ := candidatePlan.MetadataPaths(tempRoot)
	if _, err := admission.service.PersistCanonicalPlan(candidatePlanPath, admission.candidate.CanonicalPlan); err != nil {
		return baseline, candidate, err
	}
	candidate, err = renderAdvancedResolution(ctx, admission.service, admission.candidateCurrent, filepath.Clean(tempRoot), registry)
	return baseline, candidate, err
}

func renderAdvancedResolution(
	ctx context.Context,
	service *architecturev2.Service,
	current architecturev2.CurrentResolution,
	workspaceRoot string,
	registry *architecturev2renderer.Registry,
) (architecturev2renderer.RenderResult, error) {
	authorization, err := service.AuthorizeGeneration(architecturev2.GenerationAuthorizationInput{
		Current: current, WorkspaceRoot: workspaceRoot, Versions: advancedComponentVersions(),
	})
	if err != nil {
		return architecturev2renderer.RenderResult{}, err
	}
	defer func() { _ = authorization.Close() }()
	return authorization.Render(ctx, registry)
}
