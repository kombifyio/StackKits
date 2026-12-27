package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

func validateExecutedUpgradePlan(
	plan generationartifact.PlanInspection,
	shadow upgradelifecycle.Inspection,
) error {
	if err := validateUpgradePlanInspection(plan, "executed target"); err != nil {
		return err
	}
	if plan.Binding.PlanHash != shadow.Plan.TargetPlanHash ||
		plan.Manifest.Hash != shadow.Plan.TargetManifestHash {
		return errors.New(
			"executed target plan or manifest differs from the exact verified shadow inspection",
		)
	}
	return nil
}

func validateUpgradePlanInspection(
	inspection generationartifact.PlanInspection,
	label string,
) error {
	if inspection.APIVersion != generationartifact.PlanInspectionAPIVersion ||
		inspection.Kind != generationartifact.PlanInspectionKind ||
		inspection.VerifiedPhase != generationartifact.ExecutionPhaseGeneration ||
		inspection.ExecutorInvoked ||
		inspection.InfrastructureDiff != generationartifact.InfrastructureDiffNotAvailable ||
		inspection.Renderer != inspection.Binding.Renderer ||
		inspection.Manifest.Hash == "" ||
		inspection.Readiness.Generation.Status != "ready" ||
		len(inspection.Readiness.Generation.Blockers) != 0 ||
		inspection.Readiness.Apply.Status != "ready" ||
		len(inspection.Readiness.Apply.Blockers) != 0 {
		return fmt.Errorf("%s plan inspection is invalid or not generation/apply ready", label)
	}
	manifest := generationartifact.ArtifactManifest{
		APIVersion: generationartifact.ArtifactManifestAPIVersion,
		Kind:       generationartifact.ArtifactManifestKind,
		Binding:    inspection.Binding,
		Artifacts:  inspection.Manifest.Artifacts,
	}
	hash, err := manifest.Hash()
	if err != nil || hash != inspection.Manifest.Hash {
		return fmt.Errorf("%s plan inspection has an invalid manifest projection", label)
	}
	return nil
}

func validateRecoveredUpgradePlan(
	plan generationartifact.PlanInspection,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
) error {
	if err := validateUpgradePlanInspection(plan, "recovered prior target"); err != nil {
		return err
	}
	if plan.Binding.PlanHash != snapshot.Lineage.Binding.PlanHash ||
		plan.Manifest.Hash != snapshot.Lineage.ManifestHash {
		return errors.New(
			"recovered prior plan or manifest differs from the captured current-state authority",
		)
	}
	return nil
}

func decodeAndValidateUpgradeVerify(
	raw []byte,
	planHash string,
	receipt releaseindex.Receipt,
	expectedOwnerRef, expectedOwnerBindingHash string,
) (architectureV2VerifyReport, error) {
	return decodeAndValidateVerifyReport(raw, planHash, &receipt, expectedOwnerRef, expectedOwnerBindingHash)
}

// decodeAndValidateVerifyReport validates a joined target verify. A nil
// receipt is a running-executable target: no release cache receipt exists,
// and the lifecycle join already bound the verifying executable's digest.
func decodeAndValidateVerifyReport(
	raw []byte,
	planHash string,
	receipt *releaseindex.Receipt,
	expectedOwnerRef, expectedOwnerBindingHash string,
) (architectureV2VerifyReport, error) {
	var envelope publicUpgradeRawCommandResult
	if err := decodeUpgradeExactJSON(raw, &envelope); err != nil {
		return architectureV2VerifyReport{}, fmt.Errorf("decode command result: %w", err)
	}
	if envelope.SchemaVersion != commandResultSchemaVersion ||
		envelope.Status != "success" ||
		envelope.Command != "stackkit verify" {
		return architectureV2VerifyReport{}, errors.New(
			"target verify did not return a successful stackkit.command-result/v1",
		)
	}
	var report architectureV2VerifyReport
	if err := decodeUpgradeExactJSON(envelope.Data, &report); err != nil {
		return architectureV2VerifyReport{}, fmt.Errorf("decode verify authority: %w", err)
	}
	if report.SchemaVersion != "stackkit.verify-result/v1" ||
		report.Offline ||
		report.PlanHash != planHash ||
		!nativeV2BackupDigestPattern.MatchString(report.Apply.ResultHash) ||
		!nativeV2BackupDigestPattern.MatchString(report.Apply.EvidenceBundleHash) ||
		report.Apply.AppliedAt.IsZero() ||
		report.Apply.RuntimeCount == 0 ||
		report.Apply.HealthCount == 0 ||
		strings.TrimSpace(report.Owner.OwnerRef) == "" ||
		report.Owner.OwnerRef != expectedOwnerRef ||
		strings.TrimSpace(report.Owner.PocketIDSubject) == "" ||
		!nativeV2BackupDigestPattern.MatchString(report.Owner.OwnerBindingDigest) ||
		report.Owner.OwnerBindingDigest != expectedOwnerBindingHash ||
		report.Runtime == nil ||
		report.Runtime.Status != "ready" ||
		report.Runtime.ServiceCount == 0 ||
		report.Runtime.ProbeCount == 0 {
		return architectureV2VerifyReport{}, errors.New(
			"target verify result does not prove the exact live Plan, Apply, Owner, and runtime closure",
		)
	}
	if receipt == nil {
		return report, nil
	}
	releaseMatched := false
	for _, candidate := range report.Releases {
		if candidate.Kit == receipt.Kit &&
			candidate.Version == receipt.Version &&
			candidate.Channel == receipt.Channel &&
			candidate.Platform == receipt.Platform &&
			candidate.ArchiveSHA256 == receipt.ArchiveSHA256 {
			releaseMatched = true
		}
	}
	if !releaseMatched {
		return architectureV2VerifyReport{}, errors.New(
			"target verify result does not include the exact applied release receipt",
		)
	}
	return report, nil
}

func decodeUpgradeExactJSON(data []byte, target any) error {
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return err
	}
	return nil
}

func validatePublicUpgradeTargetReceipt(
	receipt releaseindex.Receipt,
	inspection upgradelifecycle.Inspection,
) error {
	if receipt.SchemaVersion != releaseindex.ReceiptSchemaVersion ||
		receipt.Kit != inspection.Target.Kit ||
		receipt.Version != inspection.Target.Version ||
		receipt.Channel != inspection.Target.Channel ||
		receipt.Platform != inspection.Target.Platform ||
		receipt.ArchiveSHA256 != inspection.Target.ArchiveSHA256 ||
		strings.TrimSpace(receipt.InstallDir) == "" {
		return errors.New(
			"installed target receipt differs from the exact verified upgrade inspection",
		)
	}
	return nil
}
