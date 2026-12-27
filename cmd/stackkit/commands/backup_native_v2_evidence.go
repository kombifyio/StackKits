package commands

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

func nativeV2BackupApplicationLifecycleEvidence(
	operation nativeV2BackupOperation,
	request nativeV2BackupRequest,
	result any,
) ([]applicationlifecycle.Evidence, string, error) {
	switch operation {
	case nativeV2BackupRun:
		anchor, ok := result.(backuplifecycle.SnapshotAnchor)
		if !ok {
			return nil, "urn:stackkit:backup-operation:" + request.OperationID,
				errors.New("native backup runtime returned no snapshot anchor")
		}
		ref, err := backuplifecycle.SnapshotAnchorEvidenceRef(anchor.ID)
		if err != nil {
			return nil, "urn:stackkit:snapshot-anchor:" + anchor.ID, err
		}
		return []applicationlifecycle.Evidence{{
			Kind: "snapshot-anchor", Ref: ref, Digest: anchor.ID,
		}}, ref, nil
	case nativeV2BackupRestore:
		restore, ok := result.(backuplifecycle.RestoreResult)
		if !ok {
			return nil, "urn:stackkit:restore-operation:" + request.OperationID,
				errors.New("native restore runtime returned no restore result")
		}
		snapshotRef, err := backuplifecycle.SnapshotAnchorEvidenceRef(request.SnapshotAnchorID)
		if err != nil {
			return nil, "urn:stackkit:snapshot-anchor:" + request.SnapshotAnchorID, err
		}
		resultRef, err := backuplifecycle.RestoreResultEvidenceRef(restore.ID)
		if err != nil {
			return nil, "urn:stackkit:restore-result:" + restore.ID, err
		}
		return []applicationlifecycle.Evidence{
			{Kind: "snapshot-anchor", Ref: snapshotRef, Digest: request.SnapshotAnchorID},
			{Kind: "restore-result", Ref: resultRef, Digest: restore.ID},
			{Kind: "owner-observation", Ref: resultRef + "#verification", Digest: restore.ID},
		}, resultRef, nil
	default:
		return nil, "", nil
	}
}

func verifyNativeV2BackupRestore(
	ctx context.Context,
	expected nativeV2BackupAuthority,
	request backuplifecycle.RestoreVerificationRequest,
	requireApplicationObservation bool,
	activationScope ...nativeRestoreActivationScope,
) (backuplifecycle.RestoreVerification, error) {
	if expected.HistoricalStable != nil {
		return verifyPublishedStableBackupRestore(ctx, expected, request)
	}
	current, err := inspectHomeBackupAuthorityForRequest(ctx, expected.WorkspaceRoot, specFile)
	if err != nil {
		return backuplifecycle.RestoreVerification{}, err
	}
	if !sameNativeV2BackupAuthority(expected, current) ||
		request.OwnerRef != current.OwnerRef ||
		request.AuthorizationLineage != current.Lineage ||
		request.SnapshotAnchorID == "" ||
		request.OperationID == "" ||
		request.StagingPath != backuplifecycle.RestoreStagingPath(request.OperationID) {
		return backuplifecycle.RestoreVerification{}, errors.New("native v2 restore target authority changed before live post-verification")
	}
	return verifyNativeV2CurrentRuntime(ctx, current, requireApplicationObservation, activationScope...)
}

// verifyNativeV2CurrentRuntime proves, read-only, that the exact current
// native v2 authority still has a ready local runtime and Owner closure. It is
// shared by the staged-restore post-verifier and the Advanced restore drill.
func verifyNativeV2CurrentRuntime(
	ctx context.Context,
	current nativeV2BackupAuthority,
	requireApplicationObservation bool,
	activationScope ...nativeRestoreActivationScope,
) (backuplifecycle.RestoreVerification, error) {
	if current.Retained != nil {
		return verifyRetainedBackupRuntime(ctx, current)
	}
	gate := newArchitectureV2ExecutionGate()
	reader, err := gate.newAuthority()
	if err != nil {
		return backuplifecycle.RestoreVerification{}, err
	}
	if closer, ok := reader.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}
	planPath := filepath.Join(
		current.WorkspaceRoot,
		filepath.FromSlash(current.OutputRoot),
		".stackkit",
		"resolved-plan.json",
	)
	plan, err := reader.ReadCanonicalPlan(planPath)
	if err != nil {
		return backuplifecycle.RestoreVerification{}, err
	}
	if plan.Binding() != current.Lineage.Binding || plan.OutputRoot() != current.OutputRoot {
		return backuplifecycle.RestoreVerification{}, errors.New("native v2 restore post-verifier read a different canonical Plan")
	}
	_, manifestPath, _ := plan.MetadataPaths(current.WorkspaceRoot)
	manifest, err := generationartifact.ReadManifest(manifestPath)
	if err != nil {
		return backuplifecycle.RestoreVerification{}, err
	}
	appliedRequests, err := nativeV2RestoreAppliedRequests(ctx, current.WorkspaceRoot, plan, manifest)
	if err != nil {
		return backuplifecycle.RestoreVerification{}, err
	}
	verifyLocal := verifyArchitectureV2LocalState
	if modernHomeBackupAdmitted(ctx) {
		verifyLocal = verifyArchitectureV2LocalBackupState
	}
	owner, runtime, err := verifyLocal(
		ctx,
		current.WorkspaceRoot,
		plan,
		manifest,
		false,
		appliedRequests...,
	)
	if err != nil {
		return backuplifecycle.RestoreVerification{}, err
	}
	// A member backup is bound to member:<site>/<node>. Verify still names
	// the Home owner; the member binding is what has to match the record.
	boundOwner := owner.OwnerRef
	if current.Lineage.Member {
		if owner.Member == nil {
			boundOwner = ""
		} else {
			boundOwner = localevidence.MemberLocalOwnerRef(owner.Member.Binding)
		}
	}
	if runtime == nil || runtime.Status != "ready" ||
		runtime.ServiceCount == 0 || runtime.ProbeCount == 0 ||
		boundOwner != current.OwnerRef ||
		owner.OwnerBindingDigest != current.Lineage.OwnerBindingDigest ||
		owner.PocketIDSubject != current.Lineage.PocketIDSubject {
		return backuplifecycle.RestoreVerification{}, errors.New("native v2 restore post-verifier did not prove the current local service and Owner closure")
	}
	if requireApplicationObservation {
		if err := verifyNativeV2BackupApplications(ctx, current, activationScope...); err != nil {
			return backuplifecycle.RestoreVerification{}, err
		}
	}
	return backuplifecycle.RestoreVerification{
		APIVersion:         "stackkit.local-backup-restore-verification/v1",
		OwnerRef:           boundOwner,
		OwnerBindingDigest: owner.OwnerBindingDigest,
		PocketIDSubject:    owner.PocketIDSubject,
		PlanHash:           current.Lineage.Binding.PlanHash,
		ServicesVerified:   true,
		VerifiedAt:         time.Now().UTC(),
	}, nil
}

var loadNativeV2RestoreAppliedRequest = loadArchitectureV2AppliedRuntimeRequest

// nativeV2RestoreAppliedRequests supplies the live Cloud core post-verifier
// with the sealed request of the verified Apply, exactly as `stackkit verify`
// does; a zero-value request fails its own validation (kombify-StackKits-v6jg).
// That core is Cloud Kit, and the Cloud server of a Modern Homelab. The
// Basement live verifier, including Home, reads its runtime custody instead.
func nativeV2RestoreAppliedRequests(
	ctx context.Context,
	workspace string,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
) ([]runtimeexecutor.ExecutionRequest, error) {
	kitSlug, _, err := architectureV2LocalVerifyIdentity(plan)
	if err != nil {
		return nil, err
	}
	if kitSlug != "cloud-kit" && !(architectureV2ModernPlan(plan) && architectureV2WorkspaceIsMember(workspace)) {
		return nil, nil
	}
	request, err := loadNativeV2RestoreAppliedRequest(ctx, workspace, plan, manifest)
	if err != nil {
		return nil, fmt.Errorf("load the applied Cloud runtime request for restore post-verification: %w", err)
	}
	return []runtimeexecutor.ExecutionRequest{request}, nil
}
