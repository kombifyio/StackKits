package commands

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/advancedcapability"
	"github.com/kombifyio/stackkits/internal/advancedchangeset"
	"github.com/kombifyio/stackkits/internal/advanceddrift"
	"github.com/kombifyio/stackkits/internal/crypto/decisionreceipt"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/terramatehost"
	"github.com/spf13/cobra"
)

type advancedMutationRequest struct {
	CapabilityPath string
	CandidatePath  string
	ChangeSetID    string
	ChangeSetSHA   string
	Operation      string
	// ObserveDrift observes the pre-reconcile drift report of an Advanced
	// drift reconcile after admission and before any side effect; its
	// drifted stacks are forced to re-converge. Nil forces none.
	ObserveDrift func(context.Context, *opentofu.GenericRestoreAdmission) (driftReport, error)
}

// Apply can outlive its caller's command budget. Persist the current stage in
// the progress stream so an interrupted managed run still identifies the
// operation that was active, without exposing candidate or custody bytes.
func advancedMutationStage(stage, status string) {
	rolloutEvent("advanced.mutation."+stage, status,
		"advanced mutation "+stage+" "+status, nil)
}

// advancedChangeSetDecisionRequest is the first-slice request one change-set
// apply presents to a decision receipt (docs/DECISION-RECEIPTS.md, "Binding
// definition"): the change set it applies, the digest of the stored
// change-set bytes as its plan digest, and the revision of the workspace. The
// apply's own admission compares that digest with the stored bytes before any
// effect, so the receipt binds the change that runs.
func advancedChangeSetDecisionRequest(workspace string) (decisionreceipt.Request, error) {
	plan, err := decisionPlanDigest("--expect-sha256", advancedChangeSetDigest)
	if err != nil {
		return decisionreceipt.Request{}, err
	}
	changeSet := strings.TrimSpace(advancedChangeSetID)
	if !sha256DigestPattern.MatchString(changeSet) {
		return decisionreceipt.Request{}, errors.New("a decision receipt for a change set requires --change-set sha256:<64 lowercase hex>")
	}
	revision, err := decisionReceiptRevision(workspace)
	if err != nil {
		return decisionreceipt.Request{}, err
	}
	return decisionreceipt.Request{
		Operation:  decisionreceipt.OperationAdvancedChangeSetApply,
		Target:     decisionreceipt.Target{Kind: decisionreceipt.TargetChangeSet, Ref: changeSet},
		Arguments:  decisionreceipt.AdvancedChangeSetApplyArguments(changeSet),
		PlanSHA256: plan,
		Revision:   revision,
	}, nil
}

func runAdvancedChangeSetApply(cmd *cobra.Command, _ []string) error {
	if _, err := admitDecisionReceipt(func() (decisionreceipt.Request, error) {
		return advancedChangeSetDecisionRequest(getWorkDir())
	}); err != nil {
		return err
	}
	result, err := runAdvancedMutation(cmd, advancedMutationRequest{
		CapabilityPath: strings.TrimSpace(advancedCapabilityPath),
		CandidatePath:  strings.TrimSpace(advancedCandidatePath),
		ChangeSetID:    strings.TrimSpace(advancedChangeSetID),
		ChangeSetSHA:   strings.TrimSpace(advancedChangeSetDigest),
		Operation:      advancedcapability.OperationTerramateChangeSetApply,
	})
	if err == nil {
		// A workload the change set added ends with its owner set up and
		// its data volume in the local backup, as a Standard install does.
		wd := getWorkDir()
		result.Lifecycle, err = followConvergedApply(cmd.Context(), wd)
	}
	if advancedChangeSetApplyJSON {
		status := "success"
		if err != nil {
			status = "failed"
			if _, ok := advancedcapability.Reason(err); ok {
				status = "denied"
			} else if _, ok := advancedchangeset.Reason(err); ok {
				status = "denied"
			}
		}
		if writeErr := writeCommandResultStatus(cmd, cmd.CommandPath(), status, result); writeErr != nil {
			return errors.Join(err, writeErr)
		}
	} else if err == nil {
		_, _ = fmt.Fprintf(
			cmd.OutOrStdout(),
			"Advanced change set applied and verified: %s\nRollback anchor: %s (Kopia %s)\n",
			result.ChangeSetID,
			result.Checkpoint.ExecutorStateSnapshotID,
			result.Checkpoint.KopiaAnchorID,
		)
	}
	return err
}

func runAdvancedMutation(cmd *cobra.Command, request advancedMutationRequest) (advancedMutationResult, error) {
	result := advancedMutationResult{
		SchemaVersion: advancedMutationResultSchema,
		Mode:          "advanced", Operation: request.Operation,
		ChangeSetID: request.ChangeSetID, ChangeSetSHA: request.ChangeSetSHA,
	}
	if request.CapabilityPath == "" || request.CandidatePath == "" ||
		!advancedSHA256Pattern.MatchString(request.ChangeSetID) ||
		!advancedSHA256Pattern.MatchString(request.ChangeSetSHA) {
		return result, &advancedcapability.Denial{
			Code:   advancedcapability.ReasonAdvancedChangeSetInvalid,
			Field:  "request",
			Detail: "--capability, --candidate-spec, --change-set sha256:<hex>, and --expect-sha256 sha256:<hex> are required",
		}
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancelCommand, err := withAdvancedMutationCommandDeadline(ctx, time.Now())
	if err != nil {
		return result, err
	}
	defer cancelCommand()
	workspace := getWorkDir()
	// An interrupted change can hold a half-adopted candidate, which this
	// admission would refuse as stale. It is taken back first.
	if err := settleInterruptedAdvancedMutation(ctx, workspace); err != nil {
		return result, err
	}
	if err := localowner.RequireNoOpenDomainChange(workspace); err != nil {
		return result, err
	}
	now := time.Now().UTC().Truncate(time.Second)
	absoluteCapability := resolvePathFromWorkDir(workspace, request.CapabilityPath)
	absoluteCandidate := resolvePathFromWorkDir(workspace, request.CandidatePath)

	// This entire admission, including a fresh render and the exact stored byte
	// digest, happens before checkpoint creation or any other side effect.
	advancedMutationStage("admission", "started")
	verified, err := verifyAdvancedMutation(
		ctx, workspace, absoluteCapability, absoluteCandidate,
		request.ChangeSetID, request.ChangeSetSHA, request.Operation, now,
	)
	if err != nil {
		return result, err
	}
	advancedMutationStage("admission", "completed")
	var orchestration *advancedTerramateOrchestration
	if request.Operation == advancedcapability.OperationTerramateChangeSetApply ||
		request.Operation == advancedcapability.OperationDriftReconcileAdvanced {
		// Missing packaged Terramate or OpenTofu fails closed before any
		// checkpoint or lifecycle side effect.
		tools, toolsErr := terramatehost.PackagedTools()
		if toolsErr != nil {
			return result, toolsErr
		}
		orchestration = &advancedTerramateOrchestration{tools: tools}
	}
	if orchestration == nil {
		if err := refuseUnorchestratedWorkloadRetirement(verified); err != nil {
			return result, err
		}
	}
	if request.Operation == advancedcapability.OperationDriftReconcileAdvanced && request.ObserveDrift != nil {
		candidateLayout, err := terramatehost.PlanFromArtifacts(verified.candidate.Artifacts(), verified.admission.owner.Binding.SiteRef, verified.admission.owner.Binding.NodeRef)
		if err != nil {
			return result, err
		}
		layouts := []terramatehost.Layout{candidateLayout}
		if verified.baselineLayout != nil {
			layouts = append(layouts, *verified.baselineLayout)
		}
		// Observation itself can materialize and plan. One complete admission
		// precedes that callback and survives through repair, then releases before
		// checkpoint/target children perform their normal executor admission.
		prepareCtx, cancelPrepare := context.WithTimeout(ctx, publicUpgradeCheckLimit)
		defer cancelPrepare()
		prepareErr := advanceddrift.PrepareReconcile(prepareCtx, workspace, layouts, func(ctx context.Context, admission *opentofu.GenericRestoreAdmission) error {
			before, err := request.ObserveDrift(ctx, admission)
			if err != nil {
				return fmt.Errorf("observe drift before the Advanced reconcile: %w", err)
			}
			orchestration.reconcile = advanceddrift.ReconcileTargets(before.HasDrift, before.Stacks)
			return withLifecycleMutation(workspace, "drift-reconcile", func() error {
				restored, err := restoreAdvancedReconcileRuntimeFiles(ctx, workspace, verified, orchestration.reconcile, admission)
				result.RestoredRuntimeFiles = restored
				return err
			})
		})
		if prepareErr != nil {
			return result, fmt.Errorf("prepare governed Advanced reconcile: %w", prepareErr)
		}
	}
	result.PlanHash = verified.admission.candidate.PlanHash
	candidatePlan := verified.candidatePlan
	lifecycleOperation, err := advancedApplicationLifecycleOperation(request.Operation)
	if err != nil {
		return result, err
	}
	applicationRuns, err := beginArchitectureV2ApplicationLifecycles(
		workspace,
		candidatePlan,
		"upgrade",
		lifecycleOperation,
		"",
		now,
	)
	if err != nil {
		return result, fmt.Errorf("begin Advanced application lifecycle: %w", err)
	}
	failApplications := func(message string, cause error) error {
		return failArchitectureV2ApplicationLifecycles(
			workspace, applicationRuns, message, time.Now().UTC(), cause,
		)
	}

	// The target of an Advanced mutation is the release already executing.
	// Without a workspace release cache for it (a Homelab-managed host) the
	// running executable is the release authority; see
	// resolveLifecycleReleaseAuthority.
	release, err := currentLifecycleReleaseAuthority(cmd, workspace)
	if err != nil {
		return result, failApplications(
			"Advanced target release authority could not be established before mutation", err,
		)
	}
	result.ReleaseAuthority = &release.record
	var checkpoint publicUpgradeCheckpoint
	advancedMutationStage("checkpoint", "started")
	mutation, err := beginPublicUpgradeMutation(
		workspace,
		func() (lifecyclemutation.BeginRequest, error) {
			prepared, prepareErr := preparePublicUpgradeCheckpoint(
				ctx, workspace, release.kit, release.resolution(),
			)
			if prepareErr != nil {
				return lifecyclemutation.BeginRequest{}, fmt.Errorf(
					"create mandatory Advanced rollback checkpoint: %w", prepareErr,
				)
			}
			snapshot, loadErr := loadPublicUpgradeRecoveryCheckpoint(
				workspace, prepared.ExecutorStateSnapshotID,
			)
			if loadErr != nil {
				return lifecyclemutation.BeginRequest{}, loadErr
			}
			if executableErr := release.withExecutable(
				ctx, func(string) error { return nil },
			); executableErr != nil {
				return lifecyclemutation.BeginRequest{}, executableErr
			}
			checkpoint = prepared
			return lifecyclemutation.BeginRequest{
				OperationID: prepared.OperationID,
				OwnerRef:    snapshot.OwnerRef,
				Checkpoint: lifecyclemutation.CheckpointAuthority{
					ExecutorStateSnapshotID: prepared.ExecutorStateSnapshotID,
					KopiaAnchorID:           prepared.KopiaAnchorID,
				},
				Target: release.journal(release.record.SHA256),
				Prior:  priorReleaseAuthority(snapshot),
			}, nil
		},
	)
	if err != nil {
		return result, failApplications(
			"mandatory Advanced rollback checkpoint could not be created before mutation", err,
		)
	}
	advancedMutationStage("checkpoint", "completed")
	defer mutation.Close()
	result.Checkpoint = checkpoint

	advancedMutationStage("transaction", "started")
	transaction, transactionErr := executeAdvancedMutation(
		ctx, workspace, &release, checkpoint, mutation, request, verified.fingerprint(),
		absoluteCapability, absoluteCandidate, now, orchestration,
	)
	result.Transaction = transaction
	if transactionErr == nil {
		advancedMutationStage("transaction", "completed")
	} else {
		advancedMutationStage("transaction", "failed")
		if record := mutation.Record(); record.Status == lifecyclemutation.StatusActive {
			transactionErr = fmt.Errorf("%w; %s", transactionErr, advancedRepeatHint(record.OperationID))
		}
	}
	if orchestration != nil {
		result.ChangeSetResult = orchestration.report
		result.RollbackResult = orchestration.rollback
		result.ReconciledStacks = orchestration.reconciled
		if transactionErr == nil {
			result.RemovedWorkloads = orchestration.removed
		}
	}
	transactionErr = completeAdvancedApplicationLifecycles(
		workspace, applicationRuns, result, transactionErr,
	)
	return result, transactionErr
}
