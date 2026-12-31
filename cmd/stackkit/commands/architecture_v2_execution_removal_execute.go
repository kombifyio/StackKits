package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/workloadremoval"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type architectureV2WorkloadRemovalKind string

const (
	architectureV2WorkloadRemovalStandaloneCompose architectureV2WorkloadRemovalKind = "standalone-compose"
	architectureV2WorkloadRemovalMarketplace       architectureV2WorkloadRemovalKind = "marketplace"
	architectureV2WorkloadRemovalBasementCore      architectureV2WorkloadRemovalKind = "basement-core"
	architectureV2WorkloadRemovalCoolify           architectureV2WorkloadRemovalKind = "coolify"
)

func (g architectureV2ExecutionGate) executeNativeWorkloadRemoval(
	wd string,
	options architectureV2ExecutionCLIOptions,
	plan generationartifact.VerifiedPlan,
	transaction *confinedfs.Transaction,
	rootRequest runtimeexecutor.ExecutionRequest,
	placement workloadremoval.AppliedPlacement,
	configured *architectureV2ConfiguredStandardRuntime,
) error {
	removalKind, err := validateNativeWorkloadRemovalTarget(wd, options, plan, rootRequest, placement, configured)
	if err != nil {
		return err
	}
	return g.executeValidatedNativeWorkloadRemoval(wd, options, plan, transaction, rootRequest, placement, removalKind)
}

func validateNativeWorkloadRemovalTarget(wd string, options architectureV2ExecutionCLIOptions, plan generationartifact.VerifiedPlan, rootRequest runtimeexecutor.ExecutionRequest, placement workloadremoval.AppliedPlacement, configured *architectureV2ConfiguredStandardRuntime) (architectureV2WorkloadRemovalKind, error) {
	selected, err := workloadremoval.SelectAppliedWorkloadPlacement(rootRequest, placement)
	if err != nil {
		return "", err
	}
	target := selected.RuntimeTargets[0]
	if err := requireArchitectureV2RemovalCapability(plan, target); err != nil {
		return "", err
	}
	// The channel this process owns (--local-* or a member's custody binding)
	// is removed here, as Apply runs it here.
	ownChannel := target.ExecutionChannelRef != "" && target.ExecutionChannelRef == strings.TrimSpace(options.localChannelRef) &&
		len(target.SiteRefs) == 1 && target.SiteRefs[0] == strings.TrimSpace(options.localSiteRef) &&
		len(target.NodeRefs) == 1 && target.NodeRefs[0] == strings.TrimSpace(options.localNodeRef)
	processChannel := architectureV2TargetUsesProcessChannel(target, configured) && !ownChannel
	removalKind, err := architectureV2WorkloadRemovalDispatch(target, processChannel)
	if err != nil {
		if options.dataDisposition == workloadremoval.DataDispositionDelete {
			return "", fmt.Errorf("--delete-data requires canonical native workload removal: %w", err)
		}
		return "", err
	}
	binding, err := nativeRemovalLocalBinding(wd)
	if err != nil {
		return "", fmt.Errorf("load native removal owner placement: %w", err)
	}
	if len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 ||
		target.SiteRefs[0] != binding.SiteRef || target.NodeRefs[0] != binding.NodeRef ||
		target.ExecutionChannelRef != binding.ChannelRef {
		return "", errors.New("native removal target differs from this workspace's local owner placement")
	}
	return removalKind, nil
}

func (g architectureV2ExecutionGate) executeValidatedNativeWorkloadRemoval(wd string, options architectureV2ExecutionCLIOptions, plan generationartifact.VerifiedPlan, transaction *confinedfs.Transaction, rootRequest runtimeexecutor.ExecutionRequest, placement workloadremoval.AppliedPlacement, removalKind architectureV2WorkloadRemovalKind) error {
	disposition := strings.TrimSpace(options.dataDisposition)
	if disposition == "" {
		disposition = workloadremoval.DataDispositionRetain
	}
	now := time.Now
	if g.now != nil {
		now = g.now
	}
	requestedAt := now().UTC()
	validUntil := requestedAt.Add(5 * time.Minute)
	authorizationBytes, err := workloadremoval.AuthorizationBytesForPlacement(rootRequest, placement, disposition, requestedAt, validUntil)
	if err != nil {
		return err
	}
	member, err := localevidence.IsFleetMember(wd)
	if err != nil {
		return err
	}
	if member && !options.memberGranted {
		return fleetmember.ErrWorkloadRemovalRequired
	}
	if member && removalKind != architectureV2WorkloadRemovalStandaloneCompose && removalKind != architectureV2WorkloadRemovalBasementCore {
		return fmt.Errorf("a Cloud member removes standalone Compose applications and its own core only, not a %s workload", removalKind)
	}
	if !member && options.homeGrantPath != "" {
		return errors.New("--home-authorization is for a Cloud member; this workspace holds its own Owner custody")
	}
	signature, err := localevidence.SignLocalLifecycleMutation(wd, authorizationBytes)
	if err != nil {
		return fmt.Errorf("sign workload-removal Owner authorization: %w", err)
	}
	if err := localevidence.VerifyLocalLifecycleMutation(wd, authorizationBytes, signature); err != nil {
		return fmt.Errorf("verify workload-removal Owner authorization: %w", err)
	}
	request, err := workloadremoval.SealRequestForPlacement(
		rootRequest, placement, disposition, requestedAt, validUntil,
		workloadremoval.OwnerAuthorization{
			OwnerRef: signature.OwnerRef, KeyID: signature.KeyID, Value: signature.Value,
		},
	)
	if err != nil {
		return err
	}
	// The kit-core workload is not an application: the plan carries no
	// application lifecycle for it, and its removal is idempotent and
	// re-entrant, so a retry needs no recovery record.
	var lifecycleRuns []architectureV2ApplicationLifecycleRun
	resumed := false
	if removalKind != architectureV2WorkloadRemovalBasementCore {
		lifecycleRuns, resumed, err = beginOrResumeArchitectureV2Removal(wd, plan, request.WorkloadRef, requestedAt)
		if err != nil {
			return err
		}
	}
	ctx := options.context
	if ctx == nil {
		ctx = context.Background()
	}
	remove := g.removeCompose
	if remove == nil {
		remove = nativehost.RemoveStandaloneComposeWorkload
		if request.WorkloadRef == "photos" {
			remove = func(ctx context.Context, workspace string, request workloadremoval.Request) (workloadremoval.Result, error) {
				return nativehost.RemoveStandaloneComposeWorkloadAfter(ctx, workspace, request, endRemovedPhotoImport(workspace, plan,
					request.DataDisposition == workloadremoval.DataDispositionDelete))
			}
		}
	}
	if removalKind == architectureV2WorkloadRemovalMarketplace {
		remove = g.removeMarketplace
		if remove == nil {
			remove = nativehost.RemoveMarketplaceWorkload
		}
	}
	if removalKind == architectureV2WorkloadRemovalCoolify {
		remove = nativehost.RemoveCoolifyWorkload
	}
	if removalKind == architectureV2WorkloadRemovalBasementCore {
		remove = g.removeCore
		if remove == nil {
			remove = removeBasementCoreWorkload
		}
	}
	result, err := remove(ctx, wd, request)
	if err != nil {
		var progress *nativehost.RemovalProgressError
		if resumed || (errors.As(err, &progress) && progress.Progressed) {
			return requireArchitectureV2ApplicationLifecycleRecovery(
				wd, lifecycleRuns,
				"workload removal mutated runtime state but did not finish",
				"urn:stackkit:removal-progress:"+request.RequestDigest, now().UTC(), err,
			)
		}
		return failArchitectureV2ApplicationLifecycles(
			wd, lifecycleRuns, "workload removal failed before owner evidence was persisted", now().UTC(), err,
		)
	}
	evidence, err := workloadremoval.NewEvidence(request, result)
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns,
			"workload removal completed but its terminal evidence was invalid",
			"urn:stackkit:removal-result:"+result.ResultDigest, now().UTC(), err,
		)
	}
	requestPath, resultPath, evidencePath, err := persistArchitectureV2Removal(transaction, request, result, evidence)
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns,
			"workload removal completed but its owner evidence could not be persisted",
			"urn:stackkit:removal-result:"+result.ResultDigest, now().UTC(), err,
		)
	}
	if err := retireDeletedWorkloadSetup(wd, request, evidence, now()); err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "workload data was removed but its setup checkpoint could not be retired",
			"urn:stackkit:removal-result:"+result.ResultDigest, now().UTC(), err,
		)
	}
	if request.WorkloadRef == "photos" && request.DataDisposition == workloadremoval.DataDispositionDelete {
		forgetPhotoImport(ctx, wd)
	}
	if err := succeedArchitectureV2WorkloadRemoval(wd, lifecycleRuns, resultPath, result, now()); err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "workload removal completed but its lifecycle could not be finalized",
			"urn:stackkit:removal-result:"+result.ResultDigest, now().UTC(), err,
		)
	}
	if options.removalEvidenceSink != nil {
		if err := options.removalEvidenceSink(evidence); err != nil {
			return err
		}
	} else if options.removalSink != nil {
		if err := options.removalSink(result); err != nil {
			return err
		}
	} else if options.removalEvidenceJSON {
		canonical, _ := evidence.Canonical()
		if _, err := os.Stdout.Write(canonical); err != nil {
			return err
		}
	} else if options.removalJSON {
		canonical, _ := result.Canonical()
		fmt.Fprintln(os.Stdout, string(canonical))
	} else {
		printSuccess("Architecture v2 workload %s removed (%s): %s", request.WorkloadRef, request.DataDisposition, result.ResultDigest)
	}
	rolloutEvent("architecture_v2.remove", "succeeded", "native Architecture v2 workload removal result persisted", map[string]string{
		"workload_ref": request.WorkloadRef, "request_path": requestPath, "result_path": resultPath,
		"evidence_path": evidencePath,
		"result_hash":   result.ResultDigest,
	})
	return nil
}

// succeedArchitectureV2WorkloadRemoval records the disposition of the
// validated, persisted result alongside the remove stage's one evidence item.
func succeedArchitectureV2WorkloadRemoval(workspace string, runs []architectureV2ApplicationLifecycleRun, resultPath string, result workloadremoval.Result, now time.Time) error {
	return completeArchitectureV2ApplicationLifecycles(workspace, runs, applicationlifecycle.TransitionRequest{
		Status: applicationlifecycle.StatusSucceeded, Now: now,
		Evidence:    []applicationlifecycle.Evidence{{Kind: "removal-result", Ref: resultPath, Digest: result.ResultDigest}},
		DataDeleted: result.Outcome.DataDisposition == workloadremoval.DataDispositionDelete,
	})
}

// removeBasementCoreWorkload routes the applied Basement or Cloud core to the owner of its unit:
// the native Compose project, or the OpenTofu or Terramate root that wraps it.
func removeBasementCoreWorkload(ctx context.Context, workspace string, request workloadremoval.Request) (workloadremoval.Result, error) {
	removeSigner := false
	for _, target := range request.Applied.RuntimeTargets {
		if target.ModuleRef == "stackkits-basement-core-lite-runtime" || target.ModuleRef == "stackkits-cloud-core-standalone-runtime" {
			removeSigner = true
			break
		}
	}
	if err := checkHostCoreSystemdRemovalAccess(ctx, workspace, removeSigner); err != nil {
		return workloadremoval.Result{}, err
	}
	var (
		result workloadremoval.Result
		err    error
	)
	if len(request.Applied.RuntimeTargets) == 1 {
		switch request.Applied.RuntimeTargets[0].UnitRef {
		case opentofu.UnitRef, opentofu.TerramateUnitRef:
			result, err = opentofu.RemoveBasementCoreWorkload(ctx, workspace, request)
		default:
			result, err = nativehost.RemoveBasementCoreWorkload(ctx, workspace, request)
		}
	} else {
		result, err = nativehost.RemoveBasementCoreWorkload(ctx, workspace, request)
	}
	if err != nil {
		return result, err
	}
	if unitFailures := removeHostCoreSystemdUnits(ctx, workspace, removeSigner, false); len(unitFailures) > 0 {
		return result, fmt.Errorf("remove host systemd units after core removal: %s", strings.Join(unitFailures, "; "))
	}
	return result, nil
}

func architectureV2TargetUsesProcessChannel(target runtimeexecutor.RuntimeTarget, configured *architectureV2ConfiguredStandardRuntime) bool {
	if configured == nil || target.ExecutionChannelRef == "" || len(target.SiteRefs) != 1 || len(target.NodeRefs) != 1 {
		return false
	}
	for _, binding := range configured.bindings {
		if binding.ChannelRef == target.ExecutionChannelRef && binding.SiteRef == target.SiteRefs[0] && binding.NodeRef == target.NodeRefs[0] {
			return true
		}
	}
	return false
}

func architectureV2WorkloadRemovalDispatch(
	target runtimeexecutor.RuntimeTarget,
	processChannel bool,
) (architectureV2WorkloadRemovalKind, error) {
	adapterID, moduleRef := "", ""
	if target.RuntimeAdapter != nil {
		adapterID = target.RuntimeAdapter.ID
		moduleRef = target.RuntimeAdapter.ModuleRef
	}
	if processChannel {
		if adapterID == "" {
			adapterID = target.ExecutionChannelRef
		}
		return "", fmt.Errorf("applied execution channel %q does not admit data-disposition-aware workload removal; keep or delete was not sent", adapterID)
	}
	if adapterID == "standalone-compose" && moduleRef == "stackkits-standalone-compose-runtime" {
		return architectureV2WorkloadRemovalStandaloneCompose, nil
	}
	if adapterID == "coolify" && moduleRef == "stackkits-coolify-runtime" {
		return architectureV2WorkloadRemovalCoolify, nil
	}
	if architectureV2MarketplaceRemovalTarget(target) {
		return architectureV2WorkloadRemovalMarketplace, nil
	}
	if _, ok := nativehost.BasementCoreRemovalUnit(target); ok {
		return architectureV2WorkloadRemovalBasementCore, nil
	}
	if adapterID != "" {
		return "", fmt.Errorf("applied runtime owner %q does not admit data-disposition-aware workload removal; keep or delete was not sent", adapterID)
	}
	return "", errors.New("applied workload has no local standalone Compose removal owner")
}

func appliedWorkloadRemovalPlacement(applied architecturev2.VerifiedApplyResult, appliedRequestDigest, workloadRef string, options architectureV2ExecutionCLIOptions) (workloadremoval.AppliedPlacement, error) {
	summary := applied.Summary()
	if summary.AppliedRequestDigest != appliedRequestDigest {
		return workloadremoval.AppliedPlacement{}, errors.New("verified Apply result does not match runtime request custody")
	}
	candidate := workloadremoval.AppliedPlacement{
		AppliedRequestDigest: appliedRequestDigest, WorkloadRef: workloadRef,
		SiteRef: strings.TrimSpace(options.localSiteRef), NodeRef: strings.TrimSpace(options.localNodeRef),
		ExecutionChannelRef: strings.TrimSpace(options.localChannelRef),
	}
	if candidate.SiteRef == "" || candidate.NodeRef == "" || candidate.ExecutionChannelRef == "" {
		return workloadremoval.AppliedPlacement{}, errors.New("workload removal requires one explicit local Site, node, and execution channel")
	}
	matches := 0
	for _, workload := range summary.AppliedWorkloads {
		if workload.WorkloadRef != workloadRef {
			continue
		}
		for _, placement := range workload.Placements {
			// A node this process applied locally has no external host binding, so
			// its Apply result records no execution channel. The explicit local
			// channel then stands in for it, and executeNativeWorkloadRemoval
			// still requires it to equal this workspace's Owner binding before
			// any signature or effect.
			if placement.SiteRef == candidate.SiteRef && placement.NodeRef == candidate.NodeRef &&
				(placement.ExecutionChannelRef == candidate.ExecutionChannelRef || placement.ExecutionChannelRef == "") {
				candidate.RequirementID, candidate.InstanceRef = workload.RequirementID, workload.InstanceRef
				matches++
			}
		}
	}
	if matches == 0 {
		return workloadremoval.AppliedPlacement{}, noLocalWorkloadPlacement{fmt.Sprintf("applied workload %q has 0 exact local placements; one is required", workloadRef)}
	}
	if matches != 1 {
		return workloadremoval.AppliedPlacement{}, fmt.Errorf("applied workload %q has %d exact local placements; one is required", workloadRef, matches)
	}
	return candidate, nil
}

func architectureV2SharedRequestDigest(result architecturev2.VerifiedApplyResult) (string, error) {
	canonical, err := result.Canonical()
	if err != nil {
		return "", err
	}
	var envelope struct {
		SharedRequestDigest string `json:"sharedRequestDigest"`
	}
	if err := json.Unmarshal(canonical, &envelope); err != nil {
		return "", fmt.Errorf("decode verified Product Apply request custody: %w", err)
	}
	return strings.TrimSpace(envelope.SharedRequestDigest), nil
}

func persistArchitectureV2Removal(
	transaction *confinedfs.Transaction,
	request workloadremoval.Request,
	result workloadremoval.Result,
	evidence workloadremoval.Evidence,
) (string, string, string, error) {
	requestCanonical, err := request.Canonical()
	if err != nil {
		return "", "", "", err
	}
	resultCanonical, err := result.Canonical()
	if err != nil {
		return "", "", "", err
	}
	evidenceCanonical, err := evidence.Canonical()
	if err != nil {
		return "", "", "", err
	}
	requestPath := filepath.ToSlash(filepath.Join(
		".stackkit", "evidence", "removal", "requests",
		strings.TrimPrefix(request.RequestDigest, "sha256:")+".json",
	))
	resultPath := filepath.ToSlash(filepath.Join(
		".stackkit", "evidence", "removal", "results",
		strings.TrimPrefix(result.ResultDigest, "sha256:")+".json",
	))
	evidencePath := filepath.ToSlash(filepath.Join(
		".stackkit", "evidence", "removal", "terminal",
		strings.TrimPrefix(evidence.EvidenceDigest, "sha256:")+".json",
	))
	for path, data := range map[string][]byte{requestPath: requestCanonical, resultPath: resultCanonical, evidencePath: evidenceCanonical} {
		if err := transaction.MkdirAll(filepath.ToSlash(filepath.Dir(path)), 0o700); err != nil {
			return "", "", "", fmt.Errorf("create workload-removal evidence directory: %w", err)
		}
		if err := transaction.WriteFileExclusive(path, data, 0o600); err != nil {
			existing, info, readErr := transaction.ReadStable(path)
			if readErr != nil || !info.Mode().IsRegular() || !bytes.Equal(existing, data) {
				return "", "", "", fmt.Errorf("persist content-addressed workload-removal evidence: %w", err)
			}
		}
	}
	return filepath.ToSlash(requestPath), filepath.ToSlash(resultPath), filepath.ToSlash(evidencePath), nil
}
