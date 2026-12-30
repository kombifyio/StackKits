package commands

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/advancedcapability"
	"github.com/kombifyio/stackkits/internal/advancedrollback"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/standaloneoperations"
	"github.com/kombifyio/stackkits/internal/terramatehost"
	"github.com/kombifyio/stackkits/internal/workloadremoval"
)

const advancedMutationResultSchema = "stackkit.advanced-mutation/v1"

type advancedMutationResult struct {
	SchemaVersion string                   `json:"schemaVersion"`
	Mode          string                   `json:"mode"`
	Operation     string                   `json:"operation"`
	ChangeSetID   string                   `json:"changeSetId"`
	ChangeSetSHA  string                   `json:"changeSetSha256"`
	PlanHash      string                   `json:"candidatePlanHash"`
	Checkpoint    publicUpgradeCheckpoint  `json:"checkpoint"`
	Transaction   publicUpgradeTransaction `json:"transaction"`
	// ChangeSetResult is the stackkit.change-set-result/v1 report of the
	// Terramate orchestration of a change-set apply. It is present whenever
	// the orchestration started, including when it failed.
	ChangeSetResult *terramatehost.Report `json:"changeSetResult,omitempty"`
	// RollbackResult is the stackkit.rollback-result/v1 report of the
	// coordinated rollback a failed change set ran for a Terramate-target
	// checkpoint.
	RollbackResult *advancedrollback.Report `json:"rollbackResult,omitempty"`
	// Lifecycle is the stackkit.lifecycle-tiers/v1 account of the application
	// setup that followed the converged Apply. It is absent when none ran.
	Lifecycle *lifecycleTiersReport `json:"lifecycle,omitempty"`
	// ReleaseAuthority names the release authority that executed the
	// target: the running executable or the workspace release cache.
	ReleaseAuthority *releaseAuthorityRecord `json:"releaseAuthority,omitempty"`
	// ReconciledStacks are the drifted local stacks an Advanced drift
	// reconcile forced to re-converge before its target generate.
	ReconciledStacks []terramatehost.StackResult `json:"reconciledStacks,omitempty"`
	// RestoredRuntimeFiles are the governed runtime files an Advanced drift
	// reconcile rewrote to their authorized bytes before its rollback
	// checkpoint, with the digest of the drifted bytes as evidence.
	RestoredRuntimeFiles []restoredRuntimeFile      `json:"restoredRuntimeFiles,omitempty"`
	RemovedWorkloads     []workloadremoval.Evidence `json:"removedWorkloads,omitempty"`
}

// restoredRuntimeFile is one governed runtime file of one stack an Advanced
// drift reconcile restored.
type restoredRuntimeFile struct {
	StackID string `json:"stackId"`
	nativehost.RuntimeFileRestore
}

// advancedApplicationLifecycleOperation projects an Advanced mutation onto the
// standalone application lifecycle. Change-set apply and Advanced reconcile
// run the public upgrade mutation (installed-release target, mandatory
// rollback checkpoint, lifecycle journal) and bind the upgrade stage evidence,
// so they are recorded as that stage's only registry operation,
// stackkit.upgrade. The lifecycle admits registry operations only (95p5); the
// Advanced sub-kind stays in the upgrade-result evidence, the
// stackkit.advanced-mutation/v1 result that names the capability operation
// and the change set.
func advancedApplicationLifecycleOperation(operation string) (string, error) {
	switch operation {
	case advancedcapability.OperationTerramateChangeSetApply,
		advancedcapability.OperationDriftReconcileAdvanced:
		return string(standaloneoperations.Upgrade), nil
	default:
		return "", &advancedcapability.Denial{
			Code:   advancedcapability.ReasonCapabilityOperationDenied,
			Field:  "operation",
			Detail: "operation has no bounded Application Lifecycle projection",
		}
	}
}

func completeAdvancedApplicationLifecycles(
	workspace string,
	runs []architectureV2ApplicationLifecycleRun,
	result advancedMutationResult,
	mutationErr error,
) error {
	if len(runs) == 0 {
		return mutationErr
	}
	resultRef, resultDigest, persistErr := persistAdvancedApplicationLifecycleResult(
		workspace, result,
	)
	if persistErr != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			workspace,
			runs,
			"Advanced mutation completed without durable application Owner evidence",
			"urn:stackkit:advanced-operation:"+result.Transaction.OperationID,
			time.Now().UTC(),
			errors.Join(mutationErr, persistErr),
		)
	}
	snapshotRef, snapshotErr := backuplifecycle.SnapshotAnchorEvidenceRef(
		result.Checkpoint.KopiaAnchorID,
	)
	if snapshotErr != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			workspace,
			runs,
			"Advanced rollback snapshot evidence could not be bound",
			resultRef,
			time.Now().UTC(),
			errors.Join(mutationErr, snapshotErr),
		)
	}
	evidence := []applicationlifecycle.Evidence{
		{
			Kind: "snapshot-anchor", Ref: snapshotRef,
			Digest: result.Checkpoint.KopiaAnchorID,
		},
		{Kind: "upgrade-result", Ref: resultRef, Digest: resultDigest},
		{
			Kind: "owner-observation", Ref: resultRef + "#advanced-authority",
			Digest: resultDigest,
		},
	}
	if mutationErr == nil {
		return succeedArchitectureV2ApplicationLifecycles(
			workspace, runs, evidence, time.Now().UTC(),
		)
	}
	if result.Transaction.Status == "rolled-back" &&
		result.Transaction.Rollback.Verified {
		evidence[2].Ref = resultRef + "#verified-rollback"
		return recoverArchitectureV2ApplicationLifecycles(
			workspace,
			runs,
			"Advanced target failed and the prior runtime was restored and verified",
			resultRef,
			evidence,
			time.Now().UTC(),
			mutationErr,
		)
	}
	return requireArchitectureV2ApplicationLifecycleRecovery(
		workspace,
		runs,
		"Advanced mutation failed without a verified automatic recovery",
		resultRef,
		time.Now().UTC(),
		mutationErr,
	)
}

func persistAdvancedApplicationLifecycleResult(
	workspace string,
	result advancedMutationResult,
) (string, string, error) {
	canonical, err := resolvedplan.CanonicalJSON(result)
	if err != nil {
		return "", "", fmt.Errorf("canonicalize Advanced lifecycle result: %w", err)
	}
	digest := architectureV2ApplicationLifecycleDigest(canonical)
	path := filepath.ToSlash(filepath.Join(
		".stackkit", "advanced", "results",
		strings.TrimPrefix(digest, "sha256:")+".json",
	))
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return "", "", fmt.Errorf("open Advanced lifecycle result workspace: %w", err)
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return "", "", fmt.Errorf("begin Advanced lifecycle result transaction: %w", err)
	}
	defer func() { _ = transaction.Close() }()
	if err := transaction.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", "", fmt.Errorf("create Advanced lifecycle result directory: %w", err)
	}
	if err := transaction.WriteFileExclusive(path, canonical, 0o600); err != nil {
		existing, info, readErr := transaction.ReadStable(path)
		if readErr != nil || !info.Mode().IsRegular() || !bytes.Equal(existing, canonical) {
			return "", "", fmt.Errorf("persist content-addressed Advanced lifecycle result: %w", err)
		}
	}
	absoluteRoot := filepath.Join(root.Name(), ".stackkit", "advanced")
	if err := backupcustody.ProtectPrivatePath(absoluteRoot, true); err != nil {
		return "", "", fmt.Errorf("protect Advanced lifecycle evidence root: %w", err)
	}
	if err := backupcustody.ProtectPrivatePath(
		filepath.Join(root.Name(), filepath.FromSlash(path)), false,
	); err != nil {
		return "", "", fmt.Errorf("protect Advanced lifecycle result: %w", err)
	}
	return path, digest, nil
}
