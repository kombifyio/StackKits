package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
	"golang.org/x/mod/semver"
)

// sourceReleaseServiceAction reports whether an older generation that this CLI
// cannot read is the only obstacle to a service action. A home between the CLI
// update and its upgrade is in this state, and its upgrade waits until the
// owner has started a stopped service again.
func sourceReleaseServiceAction(action string, cause error) bool {
	if action != servicecontrol.ActionStart && action != servicecontrol.ActionStop {
		return false
	}
	detail, ok := actionableerror.FromError(sourceReleaseActionCause(cause))
	return ok && (detail.ReasonCode == "stored_plan_invalid" || detail.ReasonCode == "stored_plan_other_release" || detail.ReasonCode == "stored_plan_regenerate_required")
}

// sourceReleaseActionCause unwraps a retained-Apply fallback wrapper so the
// source-release recovery path still sees the underlying generation refusal.
func sourceReleaseActionCause(cause error) error {
	var unavailable *retainedServiceUnavailableError
	if errors.As(cause, &unavailable) && unavailable.current != nil {
		return unavailable.current
	}
	return cause
}

// mutateServiceWithSourceRelease runs one service action with the verified
// release that generated the home. Only that release reads its own plan; it
// checks the owner's approval and signs the desired state as before. A home this
// CLI's own release generated has another problem, and cause stays its answer.
func mutateServiceWithSourceRelease(
	ctx context.Context,
	action, serviceKey string,
	ownerApproved bool,
	cause error,
) (servicecontrol.Result, error) {
	var result servicecontrol.Result
	workspace := getWorkDir()
	running, err := releaseindex.ExactTagForBuildVersion(version)
	if err != nil {
		return result, cause
	}
	// Only an older release may take over: an equal or newer one meets the same
	// refusal and would start itself again.
	if tag, err := currentGenerationSourceHint(workspace, specFile); err != nil ||
		!semver.IsValid(tag) || semver.Compare(tag, running) >= 0 {
		return result, errors.Join(cause, err)
	}
	kit, err := loadWorkspaceKit(workspace)
	if err != nil {
		return result, errors.Join(cause, err)
	}
	receipt, err := verifiedGenerationRelease(ctx, workspace, kit)
	if err != nil {
		return result, errors.Join(cause, err)
	}
	if err := projectWorkspaceInventoryForSource(workspace, receipt.Version); err != nil {
		return result, errors.Join(cause, err)
	}
	err = withPublicUpgradeInstalledExecutable(ctx, receipt, func(binary string) error {
		args := append(publicUpgradeCommandPrefix(workspace, specFile), "service", action, serviceKey, "--json")
		if ownerApproved {
			args = append(args, "--owner-approve")
		}
		raw, err := runPublicUpgradeStep(
			ctx, newPublicUpgradeTransactionRunner(), publicUpgradeCheckLimit, binary, args, workspace,
		)
		if err != nil {
			return err
		}
		return decodeUpgradeExactJSON(raw, &result)
	})
	if err != nil {
		return servicecontrol.Result{}, errors.Join(
			cause, fmt.Errorf("run the service action with release %s: %w", receipt.Version, err),
		)
	}
	return result, nil
}

// projectWorkspaceInventoryForSource takes the facts sourceVersion does not
// know out of the workspace Inventory. This CLI measured and wrote them, an
// older release refuses the whole document for them, and its service command
// takes no other Inventory. The next command of this CLI measures them again.
func projectWorkspaceInventoryForSource(workspace, sourceVersion string) error {
	inventory, path, err := locateArchitectureV2Inventory(workspace, "")
	if err != nil || len(inventory) == 0 {
		return err
	}
	projected, changed, err := projectLegacySourceInventory(inventory, sourceVersion)
	if err != nil || !changed {
		return err
	}
	document, err := decodeInventoryDocument(projected)
	if err != nil {
		return err
	}
	encoded, err := encodeInventoryDocument(resolvedplan.InventoryFacts(document), path)
	if err != nil {
		return err
	}
	return persistInventoryDocument(path, encoded)
}

// verifiedGenerationRelease returns the verified installation of the release
// that generated the home. It downloads that release when the workspace does
// not keep it, for example because an installer put only the CLI on the server.
func verifiedGenerationRelease(ctx context.Context, workspace, kit string) (releaseindex.Receipt, error) {
	running, err := releaseindex.ExactTagForBuildVersion(version)
	if err != nil {
		return releaseindex.Receipt{}, fmt.Errorf("resolve this CLI's release: %w", err)
	}
	tag, err := currentGenerationSourceHint(workspace, specFile)
	if err != nil {
		return releaseindex.Receipt{}, err
	}
	if tag == "" {
		return releaseindex.Receipt{}, errors.New("the home does not name the release that generated it")
	}
	platform := currentReleasePlatform()
	if err := installAttestedSourceForGeneration(ctx, workspace, specFile, kit, running, platform); err != nil {
		return releaseindex.Receipt{}, err
	}
	_, installDir, err := appliedPublicUpgradeReleasePath(workspace, kit, tag, platform)
	if err != nil {
		return releaseindex.Receipt{}, err
	}
	receipt, err := (releaseindex.Installer{
		Attestations: newPublicAttestationVerifier(),
	}).VerifyInstalled(ctx, installDir)
	if err != nil {
		return releaseindex.Receipt{}, fmt.Errorf("verify the release %s that generated this home: %w", tag, err)
	}
	if err := validateExpectedCurrentReleaseReceipt(receipt, kit, filepath.Base(filepath.Dir(installDir)), platform); err != nil {
		return releaseindex.Receipt{}, err
	}
	return receipt, nil
}

// storedPlanRefusal explains why this CLI does not read the persisted plan.
// Another release's authority can refuse a sound plan, which is the normal
// state after a rollback, so the answer names the release that wrote it.
func storedPlanRefusal(planPath string, err error) error {
	// Compatible compiler releases pass ReadCanonicalPlan. Only an unsupported
	// compiler namespace reaches this path.
	var stale *resolvedplan.CompilerVersionMismatchError
	if errors.As(err, &stale) {
		if older, comparable := stale.PlanCompilerOlder(); older && comparable {
			return actionableerror.WithDiagnostic("stored_plan_regenerate_required", err)
		}
		return actionableerror.WithDiagnostic("stored_plan_upgrade_required", err)
	}
	var planError *generationartifact.Error
	if !errors.As(err, &planError) || planError.Code != generationartifact.ErrInvalidPlan {
		return err
	}
	running, versionErr := releaseindex.ExactTagForBuildVersion(version)
	writer := storedPlanRelease(planPath)
	if versionErr != nil || writer == "" || semver.Compare(writer, running) == 0 {
		return actionableerror.WithDiagnostic("stored_plan_invalid", err)
	}
	action := fmt.Sprintf("Run this command with the StackKits %s CLI.", writer)
	// Only a stable release takes over a home that an older release generated.
	if semver.Compare(writer, running) < 0 && semver.Prerelease(running) == "" {
		action = fmt.Sprintf("A rollback to %[1]s leaves this state and does not damage the home. Run this command with the StackKits %[1]s CLI, or upgrade again with `stackkit upgrade --to %[2]s --owner-approve`.", writer, running)
	}
	return actionableerror.WithObservedDiagnostic("stored_plan_other_release",
		fmt.Sprintf("StackKits %s wrote it; this CLI is %s.", writer, running), action, err)
}

// storedPlanRelease is the release a persisted plan names as its writer. It is
// only a hint for the person: the plan has not been verified.
func storedPlanRelease(planPath string) string {
	file, err := os.Open(planPath)
	if err != nil {
		return ""
	}
	defer file.Close()
	var plan struct {
		CompilerVersion string `json:"compilerVersion"`
	}
	if err := json.NewDecoder(io.LimitReader(file, 64<<20)).Decode(&plan); err != nil {
		return ""
	}
	compiler, found := strings.CutPrefix(plan.CompilerVersion, "stackkits-resolver/")
	tag, err := releaseindex.ExactTagForBuildVersion(compiler)
	if !found || err != nil {
		return ""
	}
	return tag
}
