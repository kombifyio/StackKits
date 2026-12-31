package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/hostpreflight"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/internal/tofu"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
	"gopkg.in/yaml.v3"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func executeArchitectureV2ProductApply(
	ctx context.Context,
	authority architectureV2ProductApplyAuthority,
	input architecturev2.ProductApplyInput,
	resolveInput architecturev2.ResolveInput,
) (architecturev2.VerifiedApplyResult, error) {
	result, err := authority.ExecuteProductApply(ctx, input)
	if err == nil {
		return result, nil
	}
	// Fresh host evidence cannot repair the provider package or the root.
	if providerApplyFailure(err) {
		return architecturev2.VerifiedApplyResult{}, explainProviderApplyFailure(err)
	}
	var reconcile *architecturev2.ProductApplyReconcileRequiredError
	if !errors.As(err, &reconcile) || reconcile.RequestDigest() == "" {
		return architecturev2.VerifiedApplyResult{}, err
	}
	return reconcileArchitectureV2ProductApply(ctx, authority, input, resolveInput, reconcile.RequestDigest(), err)
}

func providerApplyFailure(err error) bool {
	return errors.Is(err, tofu.ErrProviderClosureInvalid) || errors.Is(err, tofu.ErrProviderMirrorMissing)
}

func explainProviderApplyFailure(err error) error {
	if !providerApplyFailure(err) {
		return err
	}
	return fmt.Errorf("check the OpenTofu root and provider pins. If providers are missing or mismatched, restore them from the same complete StackKit release archive as the installed CLI before retrying Apply: %w", err)
}

func reconcileArchitectureV2ProductApply(
	ctx context.Context,
	authority architectureV2ProductApplyAuthority,
	input architecturev2.ProductApplyInput,
	resolveInput architecturev2.ResolveInput,
	requestDigest string,
	primaryErr error,
) (architecturev2.VerifiedApplyResult, error) {
	freshCurrent, err := authority.ResolveCurrent(resolveInput)
	if err != nil {
		return architecturev2.VerifiedApplyResult{}, errors.Join(primaryErr, fmt.Errorf("refresh current resolution for Product Apply reconciliation: %w", err))
	}
	result, err := authority.ReconcileProductApply(ctx, architecturev2.ProductApplyReconcileInput{
		Current:       freshCurrent,
		Workspace:     input.Workspace,
		OutputLock:    input.OutputLock,
		Versions:      input.Versions,
		RequestDigest: requestDigest,
	})
	if err != nil {
		return architecturev2.VerifiedApplyResult{}, explainProviderApplyFailure(errors.Join(primaryErr, err))
	}
	return result, nil
}

type architectureV2PersistedApplyResult struct {
	ResultPath         string
	OwnerReceiptPath   string
	OwnerReceiptDigest string
}

func persistArchitectureV2ApplyResult(
	transaction *confinedfs.Transaction,
	result architecturev2.VerifiedApplyResult,
	local architectureV2LocalExecution,
) (architectureV2PersistedApplyResult, error) {
	canonical, err := result.Canonical()
	if err != nil {
		return architectureV2PersistedApplyResult{}, err
	}
	hash := strings.TrimPrefix(result.ResultHash(), "sha256:")
	if len(hash) != 64 {
		return architectureV2PersistedApplyResult{}, fmt.Errorf("persist Architecture v2 Apply result: invalid result hash")
	}
	directory := path.Join(architectureV2ApplyEvidenceRoot, "results")
	if err := transaction.MkdirAll(directory, 0o700); err != nil {
		return architectureV2PersistedApplyResult{}, fmt.Errorf("create Architecture v2 Apply result directory: %w", err)
	}
	resultPath := path.Join(directory, hash+".json")
	if err := transaction.WriteFileExclusive(resultPath, canonical, 0o600); err != nil {
		existing, info, readErr := transaction.ReadStable(resultPath)
		if readErr != nil || !info.Mode().IsRegular() || !bytes.Equal(existing, canonical) {
			return architectureV2PersistedApplyResult{}, fmt.Errorf("persist content-addressed Architecture v2 Apply result: %w", err)
		}
	}
	var canonicalReceipt []byte
	if local.member != nil {
		canonicalReceipt, err = newMemberApplyResultReceipt(local.member.Key, canonical, result.ResultHash())
	} else {
		_, canonicalReceipt, err = newOwnerApplyResultReceipt(transaction.Name(), result)
	}
	if err != nil {
		return architectureV2PersistedApplyResult{}, err
	}
	receiptDirectory := path.Join(architectureV2ApplyEvidenceRoot, "receipts")
	if err := transaction.MkdirAll(receiptDirectory, 0o700); err != nil {
		return architectureV2PersistedApplyResult{}, fmt.Errorf("create owner-signed Architecture v2 Apply result receipt directory: %w", err)
	}
	receiptPath := path.Join(receiptDirectory, hash+".json")
	if err := transaction.WriteFileExclusive(receiptPath, canonicalReceipt, 0o600); err != nil {
		existing, info, readErr := transaction.ReadStable(receiptPath)
		if readErr != nil || !info.Mode().IsRegular() || !bytes.Equal(existing, canonicalReceipt) {
			return architectureV2PersistedApplyResult{}, fmt.Errorf("persist owner-signed Architecture v2 Apply result receipt: %w", err)
		}
	}
	return architectureV2PersistedApplyResult{
		ResultPath: resultPath, OwnerReceiptPath: receiptPath,
		OwnerReceiptDigest: architectureV2ApplicationLifecycleDigest(canonicalReceipt),
	}, nil
}

func validateArchitectureV2ApplyOptions(options architectureV2ExecutionCLIOptions) error {
	if strings.TrimSpace(options.legacyPlanFile) != "" {
		return fmt.Errorf("architecture v2 apply does not accept an OpenTofu plan file; execution is owned by the canonical ResolvedPlan and runtime registry")
	}
	return nil
}

func architectureV2MetadataPath(wd, explicit, derived string) string {
	if strings.TrimSpace(explicit) == "" {
		return filepath.Clean(derived)
	}
	return resolvePathFromWorkDir(wd, explicit)
}

func architectureV2CanonicalMetadataPath(wd, explicit, derived, label string) (string, error) {
	canonical := filepath.Clean(derived)
	if strings.TrimSpace(explicit) == "" {
		return canonical, nil
	}
	requested := filepath.Clean(resolvePathFromWorkDir(wd, explicit))
	canonicalAbsolute, err := filepath.Abs(canonical)
	if err != nil {
		return "", fmt.Errorf("resolve canonical architecture v2 %s path %s: %w", label, canonical, err)
	}
	requestedAbsolute, err := filepath.Abs(requested)
	if err != nil {
		return "", fmt.Errorf("resolve requested architecture v2 %s path %s: %w", label, requested, err)
	}
	pathsEqual := canonicalAbsolute == requestedAbsolute
	if runtime.GOOS == "windows" {
		pathsEqual = strings.EqualFold(canonicalAbsolute, requestedAbsolute)
	}
	if !pathsEqual {
		return "", fmt.Errorf("architecture v2 %s override must resolve to canonical governed path %s", label, canonical)
	}
	return canonical, nil
}

func claimsNonLegacyAPIVersion(data []byte) bool {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return false
	}
	mapping := root.Content[0]
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value != "apiVersion" || mapping.Content[index+1].Kind != yaml.ScalarNode {
			continue
		}
		value := strings.TrimSpace(mapping.Content[index+1].Value)
		if value != "" && value != stackspecmigration.APIVersionV1 {
			return true
		}
	}
	return false
}

// canonicalPlanKitSlug reports the kit a verified plan is bound to.
func canonicalPlanKitSlug(plan resolvedplan.ResolvedPlan) string {
	kit, ok := map[string]any(plan)["kit"].(map[string]any)
	if !ok {
		return ""
	}
	slug, _ := kit["slug"].(string)
	return slug
}

func maybePrepareCloudExecutionChannelBeforeApply(ctx context.Context, workspace, kitSlug string, dispatched bool) error {
	if kitSlug != "cloud-kit" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return nativehost.PrepareCloudExecutionChannel(ctx, workspace, dispatched)
}

// architectureV2DispatchedLocalChannel reports whether this Apply arrives
// through an Inventory-declared standard execution channel for the local
// node: a digest-pinned operations process owns transport and login custody,
// as for an orchestrator's node agent. A standalone install has none.
func architectureV2DispatchedLocalChannel(options architectureV2ExecutionCLIOptions) bool {
	configured, declared, err := architectureV2ConfiguredStandardRuntimeFromInventory(options)
	return err == nil && declared && configured != nil
}

// admitApplyHost measures the target against the floor its kit declares and
// refuses before any executor runs. Under the default warn policy only a
// blocking condition stops Apply; a degraded host installs and says so.
func admitApplyHost(
	options architectureV2ExecutionCLIOptions,
	plan resolvedplan.ResolvedPlan, workspace string,
	requirements generationartifact.ApplyRequirements,
	planHash string,
	observedAt time.Time,
) error {
	policy, err := resolveHostPreflightPolicy(options.preflightPolicy)
	if err != nil {
		return err
	}
	// Resource diagnostics may be skipped; collision-critical evidence may not.
	nodeRef, _, err := localInventoryNode(workspace, options.stackSpecData, options)
	if err != nil {
		return err
	}
	listeners, err := hostpreflight.ListenersFromPlan(plan, nodeRef)
	if err != nil {
		return err
	}
	var prior hostpreflight.PriorCore
	if lifecycleJoinPhase == lifecyclemutation.PhaseTargetApplyStarted {
		join, joinErr := currentLifecycleMutationJoin("apply")
		if joinErr != nil {
			return joinErr
		}
		snapshotID, snapshotErr := lifecyclemutation.InspectUpgradeTargetApplySnapshot(workspace, join)
		if snapshotErr != nil {
			return snapshotErr
		}
		snapshot, snapshotErr := (upgradelifecycle.ExecutorStateStore{}).Load(workspace, snapshotID)
		if snapshotErr != nil {
			return snapshotErr
		}
		if snapshot.OperationID != join.OperationID {
			return errors.New("prior runtime Compose snapshot differs from admitted upgrade operation")
		}
		relative, snapshotErr := upgradelifecycle.SnapshotRuntimeComposeBlobPath(snapshot)
		if snapshotErr != nil {
			return snapshotErr
		}
		runtimeDir, project, known := nativehost.NativeComposeProject(snapshot.CoreModuleRef)
		if !known {
			return errors.New("prior runtime Compose snapshot names no known core")
		}
		prior = hostpreflight.PriorCore{ComposePath: filepath.Join(workspace, filepath.FromSlash(relative)), Runtime: runtimeDir, Project: project}
	}
	executionContext := options.context
	if executionContext == nil {
		executionContext = context.Background()
	}
	request := hostpreflight.ObserveRequest{
		WorkspacePath: workspace, RequiredListeners: listeners, NodeRef: nodeRef, PlanHash: planHash,
		PriorCore: prior,
	}
	report := evaluateHostPreflightForRequest(executionContext, workspace, canonicalPlanKitSlug(plan), policy, request)
	if prior.ComposePath == "" && report.CoreDefinitionDiffers() {
		// An Apply writes the core definition before it replaces the containers.
		// Broken off in between, the home's own containers match only the last
		// signed Apply. If that one cannot be verified, the refusal stands.
		signed, brokenOff, signedErr := lastSignedCore(executionContext, workspace, nodeRef)
		if signedErr != nil {
			printVerbose("the core of the last signed Apply is not available: %v", signedErr)
		} else {
			defer func() { _ = os.RemoveAll(filepath.Dir(signed.ComposePath)) }()
			request.PriorCore, request.EarlierApplyUnfinished = signed, brokenOff
			report = evaluateHostPreflightForRequest(executionContext, workspace, canonicalPlanKitSlug(plan), policy, request)
		}
	}
	if err := recordHostPreflight(report); err != nil {
		return err
	}
	printHostPreflightReport(report)
	if !report.Admitted {
		refusal := hostPreflightRefusal(report)
		rolloutFailure("preflight", refusal)
		reportApplyLedger(workspace, options, applyledger.Blocked(requirements, planHash, observedAt))
		return refusal
	}
	rolloutEvent("preflight", "succeeded", "host admitted", map[string]string{
		"policy": string(report.Policy), "status": string(report.Status),
	})
	return nil
}
