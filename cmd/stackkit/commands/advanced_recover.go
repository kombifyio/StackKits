package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/advancedrollback"
	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
	"github.com/kombifyio/stackkits/internal/terramatehost"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

// settleInterruptedAdvancedMutation takes back what an interrupted Advanced
// change left, so that repeating its command always leads out of it. The
// caller then starts afresh from one consistent home. An interrupted upgrade to
// another release belongs to `stackkit upgrade` and is refused by name; one that
// had ended and only lacks its current pointer gets that pointer here.
func settleInterruptedAdvancedMutation(ctx context.Context, workspace string) error {
	record, found, err := lifecyclemutation.InterruptedUpgrade(workspace)
	if err != nil {
		return fmt.Errorf("inspect an interrupted change: %w", err)
	}
	if !found {
		kit, err := loadWorkspaceKit(workspace)
		if err != nil {
			return err
		}
		return settleInterruptedUpgradeSnapshot(ctx, workspace, kit)
	}
	if !record.AdvancedMutation() && record.Status == lifecyclemutation.StatusActive {
		return fmt.Errorf(
			"lifecycle mutation %s is active at phase %s; %s to finish it, or take it back with stackkit upgrade --recover %s; after its Apply that puts the data from before it back and needs --owner-approve",
			record.OperationID, record.Phase, publicUpgradeRepeatHint, record.OperationID,
		)
	}
	printInfo("An earlier change was interrupted. Settling it first.")
	if _, err := recoverPublicUpgradeOperation(ctx, workspace, specFile, record.OperationID, false, "", false); err != nil {
		return fmt.Errorf("settle the interrupted change %s: %w; %s", record.OperationID, err, advancedRepeatHint(record.OperationID))
	}
	return nil
}

// advancedRepeatHint names the two commands that lead out of an interrupted
// Advanced change.
func advancedRepeatHint(operationID string) string {
	return "run the same command again, with a capability that is still valid, to take the change back and start it afresh, or only take it back with stackkit upgrade --recover " + operationID
}

// takeBackAdvancedMutation returns the home to the checkpoint of an interrupted
// Advanced change set, drift reconcile or coordinated rollback, from every phase
// the interruption can have left. What the interrupted commands did is read from
// the home, never assumed: a change that stopped before its first target command
// and left nothing behind is released without starting anything, every other one
// runs the same rollback that a failed target runs.
func takeBackAdvancedMutation(
	ctx context.Context,
	workspace, requestedSpec string,
	record lifecyclemutation.Record,
	mutation publicUpgradeLifecycleSession,
	result *publicUpgradeTransaction,
) error {
	return withPublicUpgradeTransactionLock(workspace, func(control *confinedfs.Transaction) error {
		snapshot, err := loadPublicUpgradeRecoveryCheckpoint(workspace, record.Checkpoint.ExecutorStateSnapshotID)
		if err != nil {
			return err
		}
		if err := validateExplicitRecoveryAuthority(record, snapshot); err != nil {
			return err
		}
		// Custody a change moved to its candidate returns first, so the home is
		// read, and rolled back, under the authority of its checkpoint.
		if err := backupcustody.SettleS3TargetMove(workspace); err != nil {
			return fmt.Errorf("restore the backup target custody: %w", err)
		}
		released, err := releaseUnstartedAdvancedMutation(workspace, record, snapshot, mutation)
		if err != nil {
			return err
		}
		if released {
			result.Rollback.Status = publicUpgradeRollbackReleasedBeforeTarget
			return nil
		}
		if err := servicecontrol.RequireUpgradeStartAllowed(workspace); err != nil {
			return err
		}
		if err := keepReplacedWorkspaceInputs(workspace, record); err != nil {
			return err
		}
		if advancedChangeSetRollbackIsCoordinated(snapshot) {
			err = takeBackAdvancedStacks(ctx, workspace, record, snapshot, mutation, control, result)
		} else {
			result.Rollback.DataStaged = record.Phase != lifecyclemutation.PhasePrepared
			err = rollbackPublicUpgrade(ctx, workspace, requestedSpec, publicUpgradeCheckpoint{
				OperationID:             record.OperationID,
				KopiaAnchorID:           record.Checkpoint.KopiaAnchorID,
				ExecutorStateSnapshotID: record.Checkpoint.ExecutorStateSnapshotID,
			}, snapshot, mutation, control, false, result)
		}
		if err != nil {
			return err
		}
		result.Rollback.Status = publicUpgradeRollbackRestored
		result.Rollback.Verified = true
		return nil
	})
}

// releaseUnstartedAdvancedMutation ends an operation that never left its
// prepared phase when the home still equals its checkpoint. A reconcile forces
// its drifted stacks, and a change set adopts its candidate, within that phase,
// so the phase alone proves nothing. A standalone coordinated rollback signs
// its rollback phase before its first effect.
func releaseUnstartedAdvancedMutation(
	workspace string,
	record lifecyclemutation.Record,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
	mutation publicUpgradeLifecycleSession,
) (bool, error) {
	release, ok := mutation.(interface {
		PreparedReleaseAdmitted() (bool, error)
		CompletePreparedRelease() error
	})
	if !ok || record.Phase != lifecyclemutation.PhasePrepared {
		return false, nil
	}
	if admitted, err := release.PreparedReleaseAdmitted(); err != nil || !admitted {
		return false, err
	}
	if !record.CoordinatedRollback() {
		unchanged, err := workspaceEqualsAdvancedCheckpoint(workspace, record, snapshot)
		if err != nil || !unchanged {
			return false, err
		}
	}
	if err := release.CompletePreparedRelease(); err != nil {
		return false, fmt.Errorf("release the prepared lifecycle operation: %w", err)
	}
	return true, nil
}

// workspaceEqualsAdvancedCheckpoint compares the home with the checkpoint: its
// StackSpec and Inventory, every captured OpenTofu root, and the Apply results.
func workspaceEqualsAdvancedCheckpoint(
	workspace string,
	record lifecyclemutation.Record,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
) (bool, error) {
	store := upgradelifecycle.ExecutorStateStore{Attestations: newPublicAttestationVerifier()}
	changed, err := store.ChangedWorkspaceInputs(workspace, snapshot.ID)
	if err != nil || len(changed) != 0 {
		return false, err
	}
	if len(snapshot.RuntimeOpenTofu) != 0 {
		custody, err := store.LoadRollbackCustody(workspace, snapshot.ID)
		if err != nil {
			return false, err
		}
		unchanged, err := advancedrollback.RootsUnchanged(workspace, advancedRollbackTargetRoots(custody))
		if err != nil || !unchanged {
			return false, err
		}
	}
	// Any doubt about a later Apply means the home may have changed.
	return requirePreparedTargetNeverApplied(workspace, record, snapshot) == nil, nil
}

// advancedReplacedInputsRoot keeps the StackSpec and Inventory files that
// taking back an interrupted operation replaced.
const advancedReplacedInputsRoot = ".stackkit/advanced/replaced-inputs"

// keepReplacedWorkspaceInputs copies a StackSpec and Inventory that differ from
// the checkpoint before the rollback of an interrupted operation replaces them,
// and names the copies. The difference can be the candidate that operation
// adopted or a later edit of the owner. Nothing on the home tells them apart, so
// neither is lost.
func keepReplacedWorkspaceInputs(workspace string, record lifecyclemutation.Record) (returnErr error) {
	changed, err := (upgradelifecycle.ExecutorStateStore{}).ChangedWorkspaceInputs(workspace, record.Checkpoint.ExecutorStateSnapshotID)
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	directory := path.Join(advancedReplacedInputsRoot, record.OperationID)
	for _, input := range changed {
		if len(input.Data) == 0 {
			continue
		}
		if err := transaction.MkdirAll(directory, 0o700); err != nil {
			return fmt.Errorf("keep the current %s before the rollback replaces it: %w", input.Path, err)
		}
		view, err := root.View(directory)
		if err != nil {
			return err
		}
		// Named by content, so a rollback that starts again adds to the copies
		// of the first start instead of replacing them.
		digest := sha256.Sum256(input.Data)
		name := hex.EncodeToString(digest[:6]) + "-" + path.Base(input.Path)
		if _, err := view.WriteAtomic0600(name, input.Data); err != nil {
			return fmt.Errorf("keep the current %s before the rollback replaces it: %w", input.Path, err)
		}
		if err := backupcustody.ProtectPrivatePath(filepath.Join(workspace, filepath.FromSlash(directory), name), false); err != nil {
			return err
		}
		// On stderr, because a command with --json prints no other notes.
		_, _ = fmt.Fprintf(os.Stderr,
			"%s changed since the interrupted change began, through that change or by hand. It returns to its earlier state; the replaced file is kept as %s\n",
			input.Path, path.Join(directory, name))
	}
	return nil
}

// takeBackAdvancedStacks runs the coordinated rollback of an interrupted
// operation. A rollback the interrupted run had already planned continues with
// that plan.
func takeBackAdvancedStacks(
	ctx context.Context,
	workspace string,
	record lifecyclemutation.Record,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
	mutation publicUpgradeLifecycleSession,
	control *confinedfs.Transaction,
	result *publicUpgradeTransaction,
) error {
	tools, err := terramatehost.PackagedTools()
	if err != nil {
		return err
	}
	owner, err := localevidence.LoadOwnerCustody(workspace)
	if err != nil {
		return fmt.Errorf("verify local Owner custody: %w", err)
	}
	custodyStore := upgradelifecycle.ExecutorStateStore{Attestations: newPublicAttestationVerifier()}
	custody, err := custodyStore.LoadRollbackCustody(workspace, snapshot.ID)
	if err != nil {
		return err
	}
	target, err := advancedRollbackTargetLayout(custody, owner.Binding.SiteRef, owner.Binding.NodeRef)
	if err != nil {
		return err
	}
	rollback := &coordinatedRollback{
		workspace: workspace, session: mutation, custody: custody, target: target, tools: tools,
		rollbackID: record.OperationID + "-rollback", reconverge: true,
	}
	if record.CoordinatedRollback() {
		rollback.rollbackID = record.OperationID
	}
	journal, found, err := advancedrollback.LoadJournal(workspace, snapshot.ID)
	if err != nil {
		return err
	}
	if found && journal.LifecycleOperationID == record.OperationID {
		rollback.rollbackID, rollback.changeSetID = journal.RollbackID, journal.ChangeSetID
	} else {
		current, err := interruptedAdvancedLayout(workspace, snapshot, target, mutation, owner.Binding.SiteRef, owner.Binding.NodeRef)
		if err != nil {
			return err
		}
		rollback.current = &current
	}
	preflightReq := advancedrollback.Request{
		WorkspaceRoot: workspace, TargetSnapshotID: snapshot.ID,
		LifecycleOperationID: record.OperationID,
		Target:               advancedRollbackStacks(target),
		TargetRoots:          advancedRollbackTargetRoots(custody),
	}
	if rollback.current != nil {
		preflightReq.Current = advancedRollbackStacks(*rollback.current)
	}
	if err := preflightCoordinatedRollback(ctx, custodyStore, preflightReq); err != nil {
		return err
	}
	rollback.report = newAdvancedRollbackReport(snapshot.ID, rollback.changeSetID)
	if err := removePublicUpgradeCommittedSuccess(control, record.OperationID); err != nil {
		return fmt.Errorf("remove stale upgrade success authority before rollback: %w", err)
	}
	if err := requirePublicUpgradeReplayRoom(mutation); err != nil {
		return err
	}
	ctx, cancel := publicUpgradeRollbackContext(ctx)
	defer cancel()
	if err := rollback.run(ctx); err != nil {
		return err
	}
	result.Rollback.PlanHash = rollback.verified.PlanHash
	result.Rollback.ApplyResultHash = rollback.verified.Apply.ResultHash
	return nil
}

// interruptedAdvancedLayout is the host layout an interrupted operation may
// have brought up. Only target Apply creates a stack, and it runs the complete
// generation that target Generate left on disk; before it the stacks are those
// of the checkpoint.
func interruptedAdvancedLayout(
	workspace string,
	snapshot upgradelifecycle.ExecutorStateSnapshot,
	target terramatehost.Layout,
	mutation publicUpgradeLifecycleSession,
	siteRef, nodeRef string,
) (terramatehost.Layout, error) {
	history, ok := mutation.(interface{ TargetApplyAdmitted() (bool, error) })
	if !ok {
		return terramatehost.Layout{}, errors.New("explicit recovery requires the signed lifecycle history")
	}
	applied, err := history.TargetApplyAdmitted()
	if err != nil || (!applied && !mutation.Record().CoordinatedRollback()) {
		return target, err
	}
	for _, artifact := range snapshot.Artifacts {
		if artifact.ID != nativehost.ResolvedPlanArtifactID {
			continue
		}
		manifest, err := generationartifact.ReadManifest(filepath.Join(
			workspace, filepath.FromSlash(path.Dir(artifact.Path)), generationartifact.ArtifactManifestFileName,
		))
		if err != nil {
			return terramatehost.Layout{}, fmt.Errorf("read the generation the interrupted change applied: %w", err)
		}
		return generatedAdvancedRollbackLayout(workspace, manifest, siteRef, nodeRef)
	}
	return terramatehost.Layout{}, errors.New("the checkpoint names no generation of this home")
}

// runningCheckpointExecutable returns the path of this process's executable
// when it is byte for byte the one the checkpoint captured. It runs beside its
// installed tools, so it is preferred over the captured copy.
func runningCheckpointExecutable(snapshot upgradelifecycle.ExecutorStateSnapshot) (string, bool) {
	executable, err := runningStackKitExecutable()
	if err != nil {
		return "", false
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	digest, err := streamFileSHA256(executable)
	if err != nil || !strings.EqualFold(digest, snapshot.Executable.Blob.SHA256) {
		return "", false
	}
	return executable, true
}
