package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/terramatehost"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

// settleAdvancedTarget applies the rollback policy to a failed target: any
// failure of generate, plan, apply, the Terramate step or verify runs the
// existing public-upgrade rollback.
func settleAdvancedTarget(
	result *publicUpgradeTransaction, targetErr error, rollback func() error,
) error {
	if targetErr == nil {
		return nil
	}
	result.FailedPhase = "advanced-target"
	if _, terramateFailure := terramatehost.Reason(targetErr); terramateFailure {
		result.FailedPhase = advancedTerramateFailedPhase
	}
	result.Rollback.Status = publicUpgradeRollbackFailed
	if rollbackErr := rollback(); rollbackErr != nil {
		return errors.Join(targetErr, rollbackErr)
	}
	result.Status = "rolled-back"
	result.Rollback.Status = publicUpgradeRollbackRestored
	result.Rollback.Verified = true
	return &publicUpgradeRolledBackError{phase: result.FailedPhase, cause: targetErr}
}

func writeAdvancedCandidateIntent(workspace, requestedSpec string, raw []byte) (returnErr error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(workspace, resolvePathFromWorkDir(workspace, requestedSpec))
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return errors.New("Advanced target StackSpec must remain beneath the workspace")
	}
	_, err = view.WriteAtomic0600(filepath.ToSlash(relative), bytes.Clone(raw))
	return err
}

func executeAdvancedTarget(
	ctx context.Context,
	binary, workspace string,
	release *lifecycleReleaseAuthority,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
	candidate architecturev2.Result,
	mutation publicUpgradeLifecycleSession,
	operationID string,
	result *publicUpgradeExecution,
	orchestrate func(context.Context) error,
) error {
	candidatePlanHash := candidate.PlanHash
	runner := newPublicUpgradeTransactionRunner()
	common := publicUpgradeCommandPrefix(workspace, specFile)
	executableDigest, err := hashPublicUpgradeExecutable(binary)
	if err != nil {
		return err
	}
	// The candidate was approved against the stable Inventory projection (the
	// baseline generation's free-space sample). A plain generate re-measures
	// free disk, so the child regenerates from the exact approved Inventory.
	// plan, apply and verify keep their own attestation: they project the
	// fresh sample onto the persisted plan, and apply admits the host from
	// the fresh observation.
	inventoryPath, cleanupInventory, err := materializePlanInventory(candidate.CanonicalPlan)
	if err != nil {
		return fmt.Errorf("materialize the approved candidate Inventory: %w", err)
	}
	defer cleanupInventory()
	generateCommand := []string{"generate"}
	if inventoryPath != "" {
		generateCommand = append(generateCommand, "--inventory", inventoryPath)
	}
	generateNonce, err := mutation.BeginJoin(
		lifecyclemutation.PhasePrepared,
		lifecyclemutation.PhaseTargetGenerateStarted,
		"generate", architectureV2ComponentVersion(release.version()), executableDigest,
	)
	if err != nil {
		return err
	}
	result.GenerateInvoked = true
	advancedMutationStage("target-generate", "started")
	if _, err := runPublicUpgradeStep(ctx, runner, publicUpgradeCheckLimit, binary, append(
		append(common, lifecycleChildFlags(operationID, lifecyclemutation.PhaseTargetGenerateStarted, generateNonce)...),
		generateCommand...,
	), workspace); err != nil {
		return err
	}
	advancedMutationStage("target-generate", "completed")
	if err := mutation.Transition(
		lifecyclemutation.PhaseTargetGenerateStarted,
		lifecyclemutation.PhaseTargetGenerateSucceeded,
	); err != nil {
		return err
	}
	advancedMutationStage("target-plan", "started")
	rawPlan, err := runPublicUpgradeStep(ctx, runner, publicUpgradeCheckLimit, binary, append(common, "plan", "--json"), workspace)
	if err != nil {
		return err
	}
	var plan generationartifact.PlanInspection
	if err := decodeUpgradeExactJSON(rawPlan, &plan); err != nil {
		return err
	}
	if plan.Binding.PlanHash != candidatePlanHash || strings.TrimSpace(plan.Manifest.Hash) == "" {
		return errors.New("generated Advanced target differs from the exact approved candidate")
	}
	result.PlanHash = plan.Binding.PlanHash
	result.ManifestHash = plan.Manifest.Hash
	result.PlanVerified = true
	advancedMutationStage("target-plan", "completed")

	applyNonce, err := mutation.BeginJoin(
		lifecyclemutation.PhaseTargetGenerateSucceeded,
		lifecyclemutation.PhaseTargetApplyStarted,
		"apply", architectureV2ComponentVersion(release.version()), executableDigest,
	)
	if err != nil {
		return err
	}
	result.ApplyInvoked = true
	advancedMutationStage("target-apply", "started")
	if _, err := runPublicUpgradeStep(ctx, runner, publicUpgradeApplyLimit, binary, append(
		append(common, lifecycleChildFlags(operationID, lifecyclemutation.PhaseTargetApplyStarted, applyNonce)...),
		"apply", "--auto-approve",
	), workspace); err != nil {
		return err
	}
	advancedMutationStage("target-apply", "completed")
	if err := mutation.Transition(
		lifecyclemutation.PhaseTargetApplyStarted,
		lifecyclemutation.PhaseTargetApplySucceeded,
	); err != nil {
		return err
	}
	// Terramate orchestration of a change set: between the applied target and
	// its verify, inside target-apply-succeeded, so a failure takes the same
	// rollback path as a failed verify.
	if orchestrate != nil {
		advancedMutationStage("terramate", "started")
		if err := orchestrate(ctx); err != nil {
			return err
		}
		advancedMutationStage("terramate", "completed")
	}
	verifyNonce, err := mutation.BeginJoin(
		lifecyclemutation.PhaseTargetApplySucceeded,
		lifecyclemutation.PhaseTargetVerifyStarted,
		"verify", architectureV2ComponentVersion(release.version()), executableDigest,
	)
	if err != nil {
		return err
	}
	result.VerifyInvoked = true
	advancedMutationStage("target-verify", "started")
	rawVerify, err := runPublicUpgradeStep(ctx, runner, publicUpgradeCheckLimit, binary, append(
		append(common, lifecycleChildFlags(operationID, lifecyclemutation.PhaseTargetVerifyStarted, verifyNonce)...),
		"verify", "--json",
	), workspace)
	if err != nil {
		return err
	}
	report, err := decodeAndValidateVerifyReport(
		rawVerify, candidatePlanHash, release.verifyReceipt(),
		snapshot.OwnerRef, snapshot.Lineage.OwnerBindingDigest,
	)
	if err != nil {
		return err
	}
	result.ApplyResultHash = report.Apply.ResultHash
	result.EvidenceBundleHash = report.Apply.EvidenceBundleHash
	result.OwnerRef = report.Owner.OwnerRef
	result.OwnerBindingHash = report.Owner.OwnerBindingDigest
	result.Verified = true
	advancedMutationStage("target-verify", "completed")
	return mutation.Transition(
		lifecyclemutation.PhaseTargetVerifyStarted,
		lifecyclemutation.PhaseTargetVerifySucceeded,
	)
}
