package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

func executePublicUpgradeRelease(
	ctx context.Context,
	runner upgradelifecycle.Runner,
	binary, workspace, requestedSpec string,
	inspection upgradelifecycle.Inspection,
	targetReceipt releaseindex.Receipt,
	mutation publicUpgradeLifecycleSession,
	expectedOwnerRef, expectedOwnerBindingHash string,
	inventoryPath string,
	result *publicUpgradeExecution,
	operationID string,
) error {
	if runner == nil || result == nil {
		return errors.New("target execution runner and result are required")
	}
	executableDigest, err := hashPublicUpgradeExecutable(binary)
	if err != nil {
		return &publicUpgradePhaseError{
			phase: "target-executable", cause: err,
		}
	}
	common := publicUpgradeCommandPrefix(workspace, requestedSpec)
	result.GenerateInvoked = true
	emitPublicUpgradeTransactionEvent(operationID, "target-generate", "started")
	reportUpgradeStep("Generating the target release.")
	generateNonce, err := mutation.BeginJoin(
		lifecyclemutation.PhasePrepared,
		lifecyclemutation.PhaseTargetGenerateStarted,
		"generate", architectureV2ComponentVersion(targetReceipt.Version),
		executableDigest,
	)
	if err != nil {
		return &publicUpgradePhaseError{phase: "target-generate-journal", cause: err}
	}
	generateArgs := append(
		append(common, lifecycleChildFlags(
			operationID, lifecyclemutation.PhaseTargetGenerateStarted, generateNonce,
		)...),
		"generate",
	)
	if inventoryPath != "" {
		generateArgs = append(generateArgs, "--inventory", inventoryPath)
	}
	if _, err := runPublicUpgradeStep(ctx, runner, publicUpgradeCheckLimit, binary, generateArgs, workspace); err != nil {
		emitPublicUpgradeTransactionEvent(operationID, "target-generate", "failed")
		return &publicUpgradePhaseError{phase: "target-generate", cause: err}
	}
	if err := mutation.Transition(
		lifecyclemutation.PhaseTargetGenerateStarted,
		lifecyclemutation.PhaseTargetGenerateSucceeded,
	); err != nil {
		return &publicUpgradePhaseError{phase: "target-generate-journal", cause: err}
	}
	emitPublicUpgradeTransactionEvent(operationID, "target-generate", "succeeded")

	reportUpgradeStep("Checking the target plan.")
	planArgs := append(common, "plan", "--json")
	if inventoryPath != "" {
		planArgs = append(planArgs, "--inventory", inventoryPath)
	}
	rawPlan, err := runPublicUpgradeStep(ctx, runner, publicUpgradeCheckLimit, binary, planArgs, workspace)
	if err != nil {
		return &publicUpgradePhaseError{phase: "target-plan", cause: err}
	}
	var plan generationartifact.PlanInspection
	if err := decodeUpgradeExactJSON(rawPlan, &plan); err != nil {
		return &publicUpgradePhaseError{phase: "target-plan", cause: fmt.Errorf("decode exact target plan: %w", err)}
	}
	if err := validateExecutedUpgradePlan(plan, inspection); err != nil {
		return &publicUpgradePhaseError{phase: "target-plan", cause: err}
	}
	result.PlanHash = plan.Binding.PlanHash
	result.ManifestHash = plan.Manifest.Hash
	result.PlanVerified = true
	emitPublicUpgradeTransactionEvent(operationID, "target-plan", "succeeded")

	result.ApplyInvoked = true
	emitPublicUpgradeTransactionEvent(operationID, "target-apply", "started")
	reportUpgradeStep("Applying the target release. Applications restart one after another.")
	applyNonce, err := mutation.BeginJoin(
		lifecyclemutation.PhaseTargetGenerateSucceeded,
		lifecyclemutation.PhaseTargetApplyStarted,
		"apply", architectureV2ComponentVersion(targetReceipt.Version),
		executableDigest,
	)
	if err != nil {
		return &publicUpgradePhaseError{phase: "target-apply-journal", cause: err}
	}
	applyArgs := append(
		append(common, lifecycleChildFlags(
			operationID, lifecyclemutation.PhaseTargetApplyStarted, applyNonce,
		)...),
		"apply", "--auto-approve",
	)
	if inventoryPath != "" {
		applyArgs = append(applyArgs, "--inventory", inventoryPath)
	}
	if _, err := runPublicUpgradeStep(ctx, runner, publicUpgradeApplyLimit, binary, applyArgs, workspace); err != nil {
		emitPublicUpgradeTransactionEvent(operationID, "target-apply", "failed")
		return &publicUpgradePhaseError{phase: "target-apply", cause: err}
	}
	if err := mutation.Transition(
		lifecyclemutation.PhaseTargetApplyStarted,
		lifecyclemutation.PhaseTargetApplySucceeded,
	); err != nil {
		return &publicUpgradePhaseError{phase: "target-apply-journal", cause: err}
	}
	emitPublicUpgradeTransactionEvent(operationID, "target-apply", "succeeded")

	result.VerifyInvoked = true
	emitPublicUpgradeTransactionEvent(operationID, "target-verify", "started")
	reportUpgradeStep("Checking the upgraded release.")
	verifyNonce, err := mutation.BeginJoin(
		lifecyclemutation.PhaseTargetApplySucceeded,
		lifecyclemutation.PhaseTargetVerifyStarted,
		"verify", architectureV2ComponentVersion(targetReceipt.Version),
		executableDigest,
	)
	if err != nil {
		return &publicUpgradePhaseError{phase: "target-verify-journal", cause: err}
	}
	verifyArgs := append(
		append(common, lifecycleChildFlags(
			operationID, lifecyclemutation.PhaseTargetVerifyStarted, verifyNonce,
		)...),
		"verify", "--json",
	)
	if inventoryPath != "" {
		verifyArgs = append(verifyArgs, "--inventory", inventoryPath)
	}
	rawVerify, err := runPublicUpgradeStep(ctx, runner, publicUpgradeCheckLimit, binary, verifyArgs, workspace)
	if err != nil {
		emitPublicUpgradeTransactionEvent(operationID, "target-verify", "failed")
		return &publicUpgradePhaseError{phase: "target-verify", cause: err}
	}
	report, err := decodeAndValidateUpgradeVerify(
		rawVerify, plan.Binding.PlanHash, targetReceipt,
		expectedOwnerRef, expectedOwnerBindingHash,
	)
	if err != nil {
		emitPublicUpgradeTransactionEvent(operationID, "target-verify", "failed")
		return &publicUpgradePhaseError{phase: "target-verify", cause: err}
	}
	result.ApplyResultHash = report.Apply.ResultHash
	result.EvidenceBundleHash = report.Apply.EvidenceBundleHash
	result.OwnerRef = report.Owner.OwnerRef
	result.OwnerBindingHash = report.Owner.OwnerBindingDigest
	result.Verified = true
	if err := mutation.Transition(
		lifecyclemutation.PhaseTargetVerifyStarted,
		lifecyclemutation.PhaseTargetVerifySucceeded,
	); err != nil {
		return &publicUpgradePhaseError{phase: "target-verify-journal", cause: err}
	}
	emitPublicUpgradeTransactionEvent(operationID, "target-verify", "succeeded")
	return nil
}

func publicUpgradeCommandPrefix(workspace, requestedSpec string) []string {
	if strings.TrimSpace(requestedSpec) == "" {
		requestedSpec = "stack-spec.yaml"
	}
	return []string{
		"--chdir", workspace,
		"--spec", requestedSpec,
		"--no-log",
	}
}

// writePrivateInventoryDocument writes an Inventory document to a private
// temporary file for a child command's --inventory.
func writePrivateInventoryDocument(document []byte) (path string, cleanup func(), err error) {
	directory, err := os.MkdirTemp("", "stackkit-upgrade-inventory-*")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { _ = os.RemoveAll(directory) }
	path = filepath.Join(directory, "inventory.json")
	if err := os.WriteFile(path, document, 0o600); err != nil { // #nosec G703 -- path is inventory.json inside the private directory os.MkdirTemp created a few lines above
		cleanup()
		return "", nil, err
	}
	return path, cleanup, nil
}
