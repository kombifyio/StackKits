package commands

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// nativeV2AppliedAuthority is the existing exact-generation and signed-Apply
// admission shared by local lifecycle operations. It does not select runtime
// implementations or create a second plan/custody authority.
type nativeV2AppliedAuthority struct {
	OwnerRef, AuthorityRef, WorkspaceRoot, OutputRoot string
	SpecRelPath, SpecDigest                           string
	InventorySnapshotted, InventoryPresent            bool
	InventoryRelPath, InventoryDigest                 string
	Plan                                              generationartifact.VerifiedPlan
	Manifest                                          generationartifact.ArtifactManifest
	Receipt                                           generationartifact.GenerationReceipt
	Owner                                             localevidence.OwnerCustody
	Lineage                                           backuplifecycle.AuthorityLineage
	AppliedWorkloads                                  []architecturev2.AppliedWorkloadIdentity
	AppliedRequestDigest                              string
	AppliedAt                                         time.Time
	ApplyObservations                                 architecturev2.ApplyObservationSummary
}

type nativeV2InspectionOptions struct {
	requireApply bool
	readOnly     bool
	// backup admits the Home node of a Modern Homelab (brief B1a).
	backup bool
	// ownerSetup admits the Home node of a Modern Homelab for local
	// application owner setup and automatic post-Apply owner setup.
	ownerSetup bool
}

func inspectNativeV2AppliedAuthority(ctx context.Context, workspace, requestedSpec string) (nativeV2AppliedAuthority, error) {
	return inspectNativeV2Authority(ctx, workspace, requestedSpec, nativeV2InspectionOptions{requireApply: true})
}

// inspectNativeV2OwnerSetupAuthority is the applied authority of owner
// application setup (`stackkit setup`, `stackkit retry-appsetup`, and
// automatic post-Apply owner setup). It admits the Home node of a Modern
// Homelab while leaving Cloud members and every other Modern lifecycle
// command closed by default.
func inspectNativeV2OwnerSetupAuthority(ctx context.Context, workspace, requestedSpec string) (nativeV2AppliedAuthority, error) {
	return inspectNativeV2Authority(ctx, workspace, requestedSpec, nativeV2InspectionOptions{requireApply: true, ownerSetup: true})
}

// inspectNativeV2BackupAppliedAuthority is the applied authority of the local
// backup commands.
// Only the admitted backup commands pass modernHome (brief B1a); every other
// caller keeps the refusal on a Modern Homelab.
func inspectNativeV2BackupAppliedAuthority(ctx context.Context, workspace, requestedSpec string, modernHome bool) (nativeV2AppliedAuthority, error) {
	return inspectNativeV2Authority(ctx, workspace, requestedSpec, nativeV2InspectionOptions{requireApply: true, backup: modernHome})
}

// inspectNativeV2PostApplyAuthority inspects the applied authority shared by
// post-Apply hooks (local backup baseline and automatic application owner
// setup). Using backup admission admits Basement, Cloud, and Modern Homelab
// (both Home and Cloud member) in one inspection; each hook still enforces its
// own strict policy under its output lock (for example, owner setup skips Cloud
// members and refuses them fail-closed under verifyNativeV2AppliedAuthorityUnchanged).
func inspectNativeV2PostApplyAuthority(ctx context.Context, workspace, requestedSpec string) (nativeV2AppliedAuthority, error) {
	return inspectNativeV2Authority(ctx, workspace, requestedSpec, nativeV2InspectionOptions{requireApply: true, backup: true})
}

func inspectNativeV2GeneratedAuthority(ctx context.Context, workspace, requestedSpec string) (nativeV2AppliedAuthority, error) {
	return inspectNativeV2Authority(ctx, workspace, requestedSpec, nativeV2InspectionOptions{})
}

var errNativeV2ClosureUnavailable = errors.New("native v2 local lifecycle requires the exact generation- and Apply-ready Architecture v2 closure")

func inspectNativeV2Authority(ctx context.Context, workspace, requestedSpec string, options nativeV2InspectionOptions) (nativeV2AppliedAuthority, error) {
	heldRoot, err := confinedfs.Open(workspace)
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	defer func() { _ = heldRoot.Close() }()
	workspace = heldRoot.Name()
	if options.readOnly && !(options.backup && isModernCloudMember(workspace)) {
		if err := localevidence.RequireCurrentOwnerKey(workspace); err != nil {
			return nativeV2AppliedAuthority{}, err
		}
	}
	transaction, err := heldRoot.BeginTransaction()
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	defer func() { _ = transaction.Close() }()

	var inspection generationartifact.PlanInspection
	gate := newArchitectureV2ExecutionGate()
	handled, err := gate.preflight(workspace, requestedSpec, architectureV2Plan, architectureV2ExecutionCLIOptions{
		context: ctx,
		// An inspection holds no writer lock. Written back, its copy of the
		// Inventory could replace the one a running generate just received.
		inventoryReadOnly: true,
		inspectionSink: func(value generationartifact.PlanInspection) error {
			inspection = value
			return nil
		},
	})
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	if !handled && !stackSpecPresent(workspace) {
		return nativeV2AppliedAuthority{}, actionableerror.WithDiagnostic("workspace_missing", errNativeV2ClosureUnavailable)
	}
	if !handled || inspection.APIVersion != generationartifact.PlanInspectionAPIVersion ||
		inspection.Kind != generationartifact.PlanInspectionKind ||
		inspection.VerifiedPhase != generationartifact.ExecutionPhaseGeneration ||
		inspection.Readiness.Generation.Status != "ready" ||
		(options.requireApply && inspection.Readiness.Apply.Status != "ready") ||
		len(inspection.Readiness.Generation.Blockers) != 0 ||
		(options.requireApply && len(inspection.Readiness.Apply.Blockers) != 0) ||
		inspection.ExecutorInvoked {
		return nativeV2AppliedAuthority{}, errNativeV2ClosureUnavailable
	}

	planPath := filepath.Join(workspace, filepath.FromSlash(inspection.OutputRoot), ".stackkit", "resolved-plan.json")
	authority, err := gate.newAuthority()
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	if closer, ok := authority.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}
	plan, err := authority.ReadCanonicalPlan(planPath)
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	if plan.Binding() != inspection.Binding || plan.OutputRoot() != inspection.OutputRoot {
		return nativeV2AppliedAuthority{}, errors.New("native v2 local lifecycle plan differs from the verified inspection")
	}
	_, manifestPath, receiptPath := plan.MetadataPaths(workspace)
	manifest, err := generationartifact.ReadManifest(manifestPath)
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	manifestRaw, _, err := transaction.ReadStable(workspaceRelativeBackupPath(workspace, manifestPath))
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	canonicalManifest, err := manifest.MarshalCanonical()
	if err != nil || !bytes.Equal(manifestRaw, canonicalManifest) {
		return nativeV2AppliedAuthority{}, errors.New("native v2 local lifecycle manifest changed during stable inspection")
	}
	receipt, err := generationartifact.ReadReceipt(receiptPath)
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	receiptRaw, _, err := transaction.ReadStable(workspaceRelativeBackupPath(workspace, receiptPath))
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	canonicalReceipt, err := receipt.MarshalCanonical()
	if err != nil || !bytes.Equal(receiptRaw, canonicalReceipt) {
		return nativeV2AppliedAuthority{}, errors.New("native v2 local lifecycle generation receipt changed during stable inspection")
	}
	manifestHash, err := manifest.Hash()
	if err != nil || manifestHash != inspection.Manifest.Hash {
		return nativeV2AppliedAuthority{}, errors.New("native v2 local lifecycle manifest differs from the verified inspection")
	}
	generationReceiptHash, err := receipt.Hash()
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}

	owner, member, err := nativeV2LocalOwner(workspace, options)
	if err != nil {
		return nativeV2AppliedAuthority{}, fmt.Errorf("verify local owner custody: %w", err)
	}
	if !options.requireApply {
		return nativeV2AppliedAuthority{OwnerRef: owner.OwnerRef, AuthorityRef: owner.Trust.HumanAuthorityRef, WorkspaceRoot: workspace, OutputRoot: inspection.OutputRoot, Plan: plan, Manifest: manifest, Receipt: receipt, Owner: owner, Lineage: backuplifecycle.AuthorityLineage{Binding: inspection.Binding, ManifestHash: manifestHash, GenerationReceiptHash: generationReceiptHash}}, nil
	}
	verifyRaw, err := newArchitectureV2ProductVerifyAuthority(workspace, architectureV2ExecutionCLIOptions{})
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	if closer, ok := verifyRaw.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}
	verifyAuthority, ok := verifyRaw.(architectureV2ProductVerifyAuthority)
	if !ok {
		return nativeV2AppliedAuthority{}, errors.New("native v2 local lifecycle Apply verifier is unavailable")
	}
	verifiedApply, err := readCurrentArchitectureV2ApplyResult(workspace, plan.Binding(), func(data []byte) (architecturev2.VerifiedApplyResult, error) {
		return verifyAuthority.VerifyProductApplyResult(architecturev2.ProductApplyResultVerificationInput{
			Plan: plan, Manifest: manifest, Receipt: receipt, Versions: gate.versions, Result: data,
		})
	})
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	verifyLocal := verifyArchitectureV2LocalState
	if options.backup {
		verifyLocal = verifyArchitectureV2LocalBackupState
	} else if options.ownerSetup {
		verifyLocal = verifyArchitectureV2LocalOwnerSetupState
	}
	ownerSummary, _, err := verifyLocal(ctx, workspace, plan, manifest, true)
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	if member {
		// The member summary names the Home owner it verifies under and the
		// member's own binding; the local records are the member's.
		if ownerSummary.Member == nil || ownerSummary.Member.Binding != owner.Binding {
			return nativeV2AppliedAuthority{}, errors.New("offline member verification differs from local custody")
		}
	} else if ownerSummary.OwnerRef != owner.OwnerRef {
		return nativeV2AppliedAuthority{}, errors.New("offline owner verification differs from local custody")
	}
	applyReceiptHash, err := currentApplyReceiptHash(workspace, transaction, verifiedApply)
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	specRelPath, specDigest := snapshotWorkspaceSpecDigest(workspace, requestedSpec, transaction)
	invPresent, invRelPath, invDigest, invErr := snapshotWorkspaceInventoryDigest(workspace, transaction)
	return nativeV2AppliedAuthority{
		OwnerRef: owner.OwnerRef, AuthorityRef: owner.Trust.HumanAuthorityRef, WorkspaceRoot: workspace,
		OutputRoot: inspection.OutputRoot, SpecRelPath: specRelPath, SpecDigest: specDigest,
		InventorySnapshotted: invErr == nil, InventoryPresent: invPresent,
		InventoryRelPath: invRelPath, InventoryDigest: invDigest, Plan: plan,
		Lineage: backuplifecycle.AuthorityLineage{
			Binding: inspection.Binding, ManifestHash: manifestHash,
			GenerationReceiptHash: generationReceiptHash,
			ApplyResultHash:       verifiedApply.ResultHash(), ApplyReceiptHash: applyReceiptHash,
			OwnerBindingDigest: ownerSummary.OwnerBindingDigest,
			PocketIDSubject:    ownerSummary.PocketIDSubject,
			Member:             member,
		},
		Manifest: manifest, Receipt: receipt, Owner: owner,
		AppliedWorkloads:     verifiedApply.Summary().AppliedWorkloads,
		AppliedRequestDigest: verifiedApply.Summary().AppliedRequestDigest, AppliedAt: verifiedApply.Summary().AppliedAt, ApplyObservations: verifiedApply.ObservationSummary(),
	}, nil
}

// buildNativeV2AppliedAuthorityFromConvergedApply captures the post-Apply
// nativeV2AppliedAuthority directly from the verified Plan, Manifest, Receipt,
// and Apply result that Apply just converged under its output lock. This avoids
// re-evaluating the CUE compiler in followConvergedApply while preserving exact
// digest re-verification under each post-hook's own output lock.
func buildNativeV2AppliedAuthorityFromConvergedApply(
	ctx context.Context,
	workspace string,
	requestedSpec string,
	transaction *confinedfs.Transaction,
	plan generationartifact.VerifiedPlan,
	manifest generationartifact.ArtifactManifest,
	receipt generationartifact.GenerationReceipt,
	verifiedApply architecturev2.VerifiedApplyResult,
) (nativeV2AppliedAuthority, error) {
	if transaction == nil {
		return nativeV2AppliedAuthority{}, errors.New("converged apply authority requires an active workspace transaction")
	}
	heldRoot, err := confinedfs.Open(workspace)
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	defer func() { _ = heldRoot.Close() }()
	workspace = heldRoot.Name()
	manifestHash, err := manifest.Hash()
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	generationReceiptHash, err := receipt.Hash()
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	owner, member, err := nativeV2LocalOwner(workspace, nativeV2InspectionOptions{requireApply: true, backup: true})
	if err != nil {
		return nativeV2AppliedAuthority{}, fmt.Errorf("verify local owner custody: %w", err)
	}
	ownerSummary, _, err := verifyArchitectureV2LocalBackupState(ctx, workspace, plan, manifest, true)
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	if member {
		if ownerSummary.Member == nil || ownerSummary.Member.Binding != owner.Binding {
			return nativeV2AppliedAuthority{}, errors.New("offline member verification differs from local custody")
		}
	} else if ownerSummary.OwnerRef != owner.OwnerRef {
		return nativeV2AppliedAuthority{}, errors.New("offline owner verification differs from local custody")
	}
	applyReceiptHash, err := currentApplyReceiptHash(workspace, transaction, verifiedApply)
	if err != nil {
		return nativeV2AppliedAuthority{}, err
	}
	specRelPath, specDigest := snapshotWorkspaceSpecDigest(workspace, requestedSpec, transaction)
	invPresent, invRelPath, invDigest, invErr := snapshotWorkspaceInventoryDigest(workspace, transaction)
	return nativeV2AppliedAuthority{
		OwnerRef: owner.OwnerRef, AuthorityRef: owner.Trust.HumanAuthorityRef, WorkspaceRoot: workspace,
		OutputRoot: plan.OutputRoot(), SpecRelPath: specRelPath, SpecDigest: specDigest,
		InventorySnapshotted: invErr == nil, InventoryPresent: invPresent,
		InventoryRelPath: invRelPath, InventoryDigest: invDigest, Plan: plan,
		Lineage: backuplifecycle.AuthorityLineage{
			Binding: plan.Binding(), ManifestHash: manifestHash,
			GenerationReceiptHash: generationReceiptHash,
			ApplyResultHash:       verifiedApply.ResultHash(), ApplyReceiptHash: applyReceiptHash,
			OwnerBindingDigest: ownerSummary.OwnerBindingDigest,
			PocketIDSubject:    ownerSummary.PocketIDSubject,
			Member:             member,
		},
		Manifest: manifest, Receipt: receipt, Owner: owner,
		AppliedWorkloads:     verifiedApply.Summary().AppliedWorkloads,
		AppliedRequestDigest: verifiedApply.Summary().AppliedRequestDigest, AppliedAt: verifiedApply.Summary().AppliedAt, ApplyObservations: verifiedApply.ObservationSummary(),
	}, nil
}

func snapshotWorkspaceSpecDigest(workspace, requestedSpec string, transaction *confinedfs.Transaction) (string, string) {
	resolvedPath, _, _, err := config.NewLoader(workspace).ResolveStackSpecPathForRead(requestedSpec)
	if err != nil {
		return "", ""
	}
	rel, err := filepath.Rel(workspace, resolvedPath)
	if err != nil || !filepath.IsLocal(rel) {
		return "", ""
	}
	rel = filepath.ToSlash(rel)
	raw, _, err := transaction.ReadStable(rel)
	if err != nil {
		return "", ""
	}
	sum := sha256.Sum256(raw)
	return rel, "sha256:" + hex.EncodeToString(sum[:])
}

func snapshotWorkspaceInventoryDigest(workspace string, transaction *confinedfs.Transaction) (present bool, relPath string, digest string, err error) {
	_, invPath, err := locateArchitectureV2Inventory(workspace, "")
	if err != nil {
		return false, "", "", err
	}
	if invPath == "" {
		return false, "", "", nil
	}
	rel, err := filepath.Rel(workspace, invPath)
	if err != nil || !filepath.IsLocal(rel) {
		return false, "", "", errors.New("workspace Inventory lies outside workspace root")
	}
	rel = filepath.ToSlash(rel)
	raw, _, err := transaction.ReadStable(rel)
	if err != nil {
		return false, "", "", err
	}
	sum := sha256.Sum256(raw)
	return true, rel, "sha256:" + hex.EncodeToString(sum[:]), nil
}

// verifyNativeV2AppliedAuthorityUnchanged re-verifies the StackSpec and
// Inventory digests, resolved plan, generation manifest, generation receipt,
// closed generated artifact tree, signed Apply result, Apply receipt, and local
// Owner/member custody binding of an already-verified nativeV2AppliedAuthority
// under transaction without re-evaluating the CUE plan compiler. Any mismatch
// or missing prerequisite returns an error so callers fall back to full
// inspectNativeV2Authority.
func verifyNativeV2AppliedAuthorityUnchanged(
	ctx context.Context,
	transaction *confinedfs.Transaction,
	prior nativeV2AppliedAuthority,
	options nativeV2InspectionOptions,
) error {
	if !options.requireApply || transaction == nil ||
		prior.WorkspaceRoot == "" || prior.OutputRoot == "" ||
		prior.SpecRelPath == "" || prior.SpecDigest == "" ||
		!prior.InventorySnapshotted {
		return errors.New("fast authority re-verification requires a prior applied snapshot and active transaction")
	}
	if err := architecturev2.RequireNoPendingOutputTransaction(transaction, prior.OutputRoot); err != nil {
		return err
	}
	specRaw, _, err := transaction.ReadStable(prior.SpecRelPath)
	if err != nil {
		return err
	}
	specSum := sha256.Sum256(specRaw)
	if "sha256:"+hex.EncodeToString(specSum[:]) != prior.SpecDigest {
		return errors.New("StackSpec digest changed since prior authority verification")
	}
	invPresent, invRelPath, invDigest, err := snapshotWorkspaceInventoryDigest(prior.WorkspaceRoot, transaction)
	if err != nil || invPresent != prior.InventoryPresent || invRelPath != prior.InventoryRelPath || invDigest != prior.InventoryDigest {
		return errors.New("Inventory changed since prior authority verification")
	}
	planPath, manifestPath, receiptPath := prior.Plan.MetadataPaths(prior.WorkspaceRoot)
	planRaw, _, err := transaction.ReadStable(workspaceRelativeBackupPath(prior.WorkspaceRoot, planPath))
	if err != nil || !bytes.Equal(planRaw, prior.Plan.Canonical()) {
		return errors.New("resolved plan changed since prior authority verification")
	}
	canonicalManifest, err := prior.Manifest.MarshalCanonical()
	if err != nil {
		return err
	}
	manifestRaw, _, err := transaction.ReadStable(workspaceRelativeBackupPath(prior.WorkspaceRoot, manifestPath))
	if err != nil || !bytes.Equal(manifestRaw, canonicalManifest) {
		return errors.New("generation manifest changed since prior authority verification")
	}
	canonicalReceipt, err := prior.Receipt.MarshalCanonical()
	if err != nil {
		return err
	}
	receiptRaw, _, err := transaction.ReadStable(workspaceRelativeBackupPath(prior.WorkspaceRoot, receiptPath))
	if err != nil || !bytes.Equal(receiptRaw, canonicalReceipt) {
		return errors.New("generation receipt changed since prior authority verification")
	}
	gate := newArchitectureV2ExecutionGate()
	if err := generationartifact.VerifyExecution(generationartifact.ExecutionGateInput{
		CurrentCanonical: prior.Plan.Canonical(),
		Plan:             prior.Plan,
		Phase:            generationartifact.ExecutionPhaseGeneration,
		Versions:         gate.versions,
		Root:             prior.WorkspaceRoot,
		Manifest:         prior.Manifest,
		Receipt:          prior.Receipt,
	}); err != nil {
		return err
	}
	owner, member, err := nativeV2LocalOwner(prior.WorkspaceRoot, options)
	if err != nil {
		return err
	}
	if member != prior.Lineage.Member ||
		owner.OwnerRef != prior.Owner.OwnerRef ||
		owner.KeyID != prior.Owner.KeyID ||
		owner.Binding != prior.Owner.Binding ||
		owner.Trust.HumanAuthorityRef != prior.Owner.Trust.HumanAuthorityRef {
		return errors.New("local owner custody changed since prior authority verification")
	}
	verifyRaw, err := newArchitectureV2ProductVerifyAuthority(prior.WorkspaceRoot, architectureV2ExecutionCLIOptions{})
	if err != nil {
		return err
	}
	if closer, ok := verifyRaw.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}
	verifyAuthority, ok := verifyRaw.(architectureV2ProductVerifyAuthority)
	if !ok {
		return errors.New("native v2 local lifecycle Apply verifier is unavailable")
	}
	verifiedApply, err := readCurrentArchitectureV2ApplyResult(prior.WorkspaceRoot, prior.Plan.Binding(), func(data []byte) (architecturev2.VerifiedApplyResult, error) {
		return verifyAuthority.VerifyProductApplyResult(architecturev2.ProductApplyResultVerificationInput{
			Plan: prior.Plan, Manifest: prior.Manifest, Receipt: prior.Receipt, Versions: gate.versions, Result: data,
		})
	})
	if err != nil {
		return err
	}
	if verifiedApply.ResultHash() != prior.Lineage.ApplyResultHash {
		return errors.New("signed Apply result changed since prior authority verification")
	}
	applyReceiptHash, err := currentApplyReceiptHash(prior.WorkspaceRoot, transaction, verifiedApply)
	if err != nil {
		return err
	}
	if applyReceiptHash != prior.Lineage.ApplyReceiptHash {
		return errors.New("signed Apply receipt changed since prior authority verification")
	}
	verifyLocal := verifyArchitectureV2LocalState
	if options.backup {
		verifyLocal = verifyArchitectureV2LocalBackupState
	} else if options.ownerSetup {
		verifyLocal = verifyArchitectureV2LocalOwnerSetupState
	}
	ownerSummary, _, err := verifyLocal(ctx, prior.WorkspaceRoot, prior.Plan, prior.Manifest, true)
	if err != nil {
		return err
	}
	if member {
		if ownerSummary.Member == nil || ownerSummary.Member.Binding != owner.Binding {
			return errors.New("offline member verification differs from local custody")
		}
	} else if ownerSummary.OwnerRef != owner.OwnerRef {
		return errors.New("offline owner verification differs from local custody")
	}
	if ownerSummary.OwnerBindingDigest != prior.Lineage.OwnerBindingDigest ||
		ownerSummary.PocketIDSubject != prior.Lineage.PocketIDSubject {
		return errors.New("owner binding digest changed since prior authority verification")
	}
	return nil
}

// nativeV2LocalOwner is the custody the local lifecycle records of this
// server are bound to. It is the Owner custody, except for the backup
// commands on the Cloud member of a Modern Homelab (brief B1), which bind to
// the member's own local signer: its member key signs the backup records and
// no Owner authority is granted. Every other command on a member fails as
// before.
func nativeV2LocalOwner(workspace string, options nativeV2InspectionOptions) (localevidence.OwnerCustody, bool, error) {
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err == nil || !options.backup || !isModernCloudMember(workspace) {
		return owner, false, err
	}
	signer, signerErr := localevidence.LoadLocalSigner(workspace)
	if signerErr != nil {
		return localevidence.OwnerCustody{}, false, signerErr
	}
	return localevidence.OwnerCustody{
		OwnerRef: signer.OwnerRef, KeyID: signer.KeyID, Binding: signer.Binding,
		Trust: localevidence.TrustProfile{HumanAuthorityRef: signer.AuthorityRef},
	}, true, nil
}
