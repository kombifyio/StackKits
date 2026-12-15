package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kombifyio/stackkits/contracts/runtimeapply"
	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// A partial target Apply has a different plan from the restored release.
// Keep its complete resume record as evidence. Only a closed failure of
// this workload may let rollback retire that exact active checkpoint.
type failedReleaseApply struct {
	Version          string                                         `json:"version"`
	Operation        string                                         `json:"operation"`
	CapabilityDigest string                                         `json:"capabilityDigest"`
	TargetSpecHash   string                                         `json:"targetSpecHash"`
	Recovered        bool                                           `json:"recovered,omitempty"`
	Checkpoint       json.RawMessage                                `json:"checkpoint"`
	Signature        localevidence.OwnerApplicationReleaseSignature `json:"signature"`
}

func failedReleaseApplyPath(record applicationrelease.Record) string {
	return applicationrelease.Directory + "/.failed-apply-" + record.OperationID + ".json"
}

func requireNoInterruptedApply(wd string) error {
	if _, err := os.Lstat(filepath.Join(wd, filepath.FromSlash(applyCheckpointPath))); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return errors.New("an automatic release requires a workspace without an interrupted apply")
}

// Called under Apply's workspace and output locks, while the in-memory
// checkpoint still identifies the exact roots committed by this invocation.
func (cp *applyCheckpoint) retainFailedReleaseApply(ctx context.Context, plan generationartifact.VerifiedPlan, cause error, ledger *applyledger.Ledger) error {
	if ctx.Err() != nil || cp.existing || ledger == nil || len(cp.CompletedRoots) == 0 || cp.RequestDigest == "" || cp.PlanHash != plan.Binding().PlanHash {
		return nil
	}
	var reconcile *architecturev2.ProductApplyReconcileRequiredError
	if !errors.As(cause, &reconcile) || reconcile.RequestDigest() != cp.RequestDigest {
		return nil
	}
	for _, part := range reconcile.Operations() {
		for _, step := range part.Snapshot.Steps {
			if step.State == runtimeapply.StepRunning || step.FailureCode == runtimeapply.FailureCancelled {
				return nil
			}
		}
	}
	workload := ""
	for _, unit := range ledger.Units {
		if unit.Outcome != applyledger.OutcomeFailed {
			continue
		}
		if unit.Subject.WorkloadRef == "" || (workload != "" && workload != unit.Subject.WorkloadRef) {
			return nil
		}
		workload = unit.Subject.WorkloadRef
	}
	if workload == "" {
		return nil
	}
	record, found, err := applicationrelease.OpenFor(cp.workspace, workload)
	if err != nil {
		return err
	}
	if !found || record.State != applicationrelease.StateCheckpointed || record.Managed == nil || record.TargetImage.PlatformManifestDigest == "" ||
		record.NodeRef != cp.node || record.TargetSpecHash != plan.Binding().SpecHash || record.PlanHash == cp.PlanHash {
		return nil
	}
	expected, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	raw, _, err := cp.tx.ReadStableBounded(applyCheckpointPath, 1<<20)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, expected) {
		return errors.New("target apply checkpoint changed before recovery")
	}
	return writeFailedReleaseApply(cp.tx, cp.workspace, record, raw, false)
}

func writeFailedReleaseApply(tx *confinedfs.Transaction, wd string, record applicationrelease.Record, raw []byte, recovered bool) error {
	proof := failedReleaseApply{Recovered: recovered, Version: "stackkit.failed-release-apply/v1", Operation: record.OperationID, CapabilityDigest: record.Managed.CapabilitySHA256, TargetSpecHash: record.TargetSpecHash, Checkpoint: raw}
	unsigned, err := json.Marshal(proof)
	if err != nil {
		return err
	}
	proof.Signature, err = localevidence.SignOwnerApplicationRelease(wd, unsigned)
	if err != nil {
		return err
	}
	sealed, err := json.Marshal(proof)
	if err != nil {
		return err
	}
	return tx.WriteFileExclusive(failedReleaseApplyPath(record), sealed, 0600)
}

// RollbackStarted is durable and blocks the target from starting again.
// Leave the runtime journal and the signed copy of every completed root
// intact. A different or unconfirmed checkpoint keeps its normal fence.
func retireFailedReleaseApply(wd string, record applicationrelease.Record) error {
	if record.TargetImage.PlatformManifestDigest == "" {
		return nil
	}
	if record.Managed == nil || record.State != applicationrelease.StateRollbackStarted {
		return errors.New("missing automatic rollback authority")
	}
	root, err := confinedfs.Open(wd)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	raw, info, err := tx.ReadStableBounded(applyCheckpointPath, 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	proof, _, err := readFailedReleaseApply(tx, wd, record)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, proof.Checkpoint) {
		return errors.New("interrupted apply differs from the signed failure archive")
	}
	return tx.RemoveRegularFile(applyCheckpointPath, info)
}

func readFailedReleaseApply(tx *confinedfs.Transaction, wd string, record applicationrelease.Record) (failedReleaseApply, os.FileInfo, error) {
	var proof failedReleaseApply
	sealed, info, err := tx.ReadStableBounded(failedReleaseApplyPath(record), 2<<20)
	if err != nil {
		return proof, nil, err
	}
	if err := json.Unmarshal(sealed, &proof); err != nil {
		return proof, nil, err
	}
	canonical, err := json.Marshal(proof)
	if err != nil || !bytes.Equal(canonical, sealed) || proof.Version != "stackkit.failed-release-apply/v1" || proof.Operation != record.OperationID ||
		record.Managed == nil || proof.CapabilityDigest != record.Managed.CapabilitySHA256 || proof.TargetSpecHash != record.TargetSpecHash || len(proof.Checkpoint) == 0 {
		return proof, nil, errors.New("invalid or unrelated signed release archive")
	}
	signature := proof.Signature
	proof.Signature = localevidence.OwnerApplicationReleaseSignature{}
	unsigned, err := json.Marshal(proof)
	if err != nil {
		return proof, nil, err
	}
	if err := localevidence.VerifyOwnerApplicationRelease(wd, unsigned, signature); err != nil {
		return proof, nil, fmt.Errorf("cannot verify archived release: %w", err)
	}
	return proof, info, nil
}

// After healthy finalization keep the newest authenticated failure per node
// and workload. Cleanup is best effort. A later finalization retries it.
// Never infer ownership from a filename or discard the release journal.
func pruneFailedReleaseApplies(wd string, current applicationrelease.Record) {
	records, err := applicationrelease.List(wd)
	if err != nil {
		return
	}
	root, err := confinedfs.Open(wd)
	if err != nil {
		return
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return
	}
	defer tx.Close()
	var newest *applicationrelease.Record
	for i := len(records) - 1; i >= 0; i-- {
		old := records[i]
		if old.State != applicationrelease.StateFinalized || old.WorkloadRef != current.WorkloadRef || old.NodeRef != current.NodeRef || old.Managed == nil || old.TargetImage.PlatformManifestDigest == "" {
			continue
		}
		_, info, err := readFailedReleaseApply(tx, wd, old)
		if err != nil {
			continue
		}
		if newest == nil {
			newest = &records[i]
			continue
		}
		if old.CreatedAt.Before(newest.CreatedAt) {
			_ = tx.RemoveRegularFile(failedReleaseApplyPath(old), info)
		}
	}
}
