package localbackupruntime

import (
	"context"
	"errors"
	"fmt"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
)

// CreateSnapshotWithQuiescence creates or resumes one native-v2 snapshot while
// all current writers of governed managed volumes are stopped. The lifecycle
// callback atomically records the exact identities before the first stop and
// after each resumable phase in the existing snapshot operation journal.
func (r *Runtime) CreateSnapshotWithQuiescence(
	ctx context.Context,
	request backuplifecycle.RepositorySnapshotRequest,
	journal backuplifecycle.SnapshotQuiescence,
	persist func(backuplifecycle.SnapshotQuiescence) error,
) (receipt backuplifecycle.RepositorySnapshotReceipt, resultErr error) {
	// Registered first so it runs last: the failed step is named after the
	// writer cleanup below has had its say.
	stage := backuplifecycle.RunStageQuiescePrepare
	defer func() { resultErr = backuplifecycle.WithRunStage(stage, resultErr) }()
	if r != nil && journal.ControlVersion == 2 {
		// The only writer of a v2 (app-group) journal was the retired Runtipi
		// app-group adapter. No journal of that form can be produced any more, so
		// a retained one is refused rather than read as core quiescence.
		stage = backuplifecycle.RunStageAppGroups
		return receipt, errors.New("retained v2 snapshot control is no longer supported")
	}
	hasJournal := journal.Phase != "" || len(journal.Containers) > 0
	if hasJournal && persist == nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: snapshot quiescence journal callback is required for recovery")
	}
	// A supplied journal represents a prior stop boundary. Arm cleanup before
	// readiness and policy gates so a failed resume check cannot leave writers
	// stopped with cleanup silently skipped. restoreQuiescence revalidates the
	// persisted graph and exact identities before it can start anything.
	cleanupNeeded := hasJournal
	resumeSettlementRequired := hasJournal && quiescenceNeedsSettlement(journal.Phase)
	settlementFailed := false
	settlementComplete := false
	snapshotAttempted := false
	defer func() {
		if journal.TransferHoldID != "" {
			return
		}
		if !cleanupNeeded || r == nil || r.quiescer == nil || persist == nil {
			return
		}
		if settlementFailed {
			return
		}
		if (resumeSettlementRequired && !settlementComplete) || (snapshotAttempted && resultErr != nil && !settlementComplete) {
			if r.snapshotSettler == nil {
				settlementFailed = true
				resultErr = combineQuiescenceErrors(resultErr, backuplifecycle.WithRunStage(backuplifecycle.RunStageKopiaSettle, errors.New("localbackupruntime: recovery-required: Kopia runtime settlement is required before writer resume")))
				return
			}
			if err := r.authorizeSnapshotSettlement(request); err != nil {
				settlementFailed = true
				resultErr = combineQuiescenceErrors(resultErr, backuplifecycle.WithRunStage(backuplifecycle.RunStageKopiaSettle, err))
				return
			}
			if err := r.settleSnapshotRuntime(); err != nil {
				settlementFailed = true
				resultErr = combineQuiescenceErrors(resultErr, backuplifecycle.WithRunStage(backuplifecycle.RunStageKopiaSettle, fmt.Errorf("localbackupruntime: settle Kopia runtime before writer resume: %w", err)))
				return
			}
			settlementComplete = true
		}
		var cleanupErr error
		if journal.ControlVersion == 1 {
			cleanupErr = r.restoreControlledQuiescence(request.OperationID, &journal, persist)
		} else {
			cleanupErr = r.restoreQuiescence(journal, persist)
		}
		cleanupErr = backuplifecycle.WithRunStage(backuplifecycle.RunStageQuiesceResume, cleanupErr)
		if resultErr != nil {
			resultErr = combineQuiescenceErrors(resultErr, cleanupErr)
			return
		}
		if cleanupErr != nil {
			receipt = backuplifecycle.RepositorySnapshotReceipt{}
			resultErr = cleanupErr
		}
	}()
	if journal.TransferHoldID != "" {
		if r.transferResumeID == journal.TransferHoldID && journal.TransferOutcomeState == "stopped" {
			journal.TransferHoldID = ""
		} else {
			return backuplifecycle.RepositorySnapshotReceipt{}, backuplifecycle.ErrApplicationTransferHeld
		}
	}
	if err := r.ready(ctx); err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	if r.quiescer == nil {
		if hasJournal {
			return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: snapshot quiescer is required to recover a journaled operation")
		}
		stage = backuplifecycle.RunStageSnapshotCreate
		return r.CreateSnapshot(ctx, request)
	}
	if persist == nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: snapshot quiescence journal callback is required")
	}
	engineRequest, err := r.snapshotRequest(request)
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	if hasJournal {
		if err := r.validateQuiescence(ctx, journal); err != nil {
			return backuplifecycle.RepositorySnapshotReceipt{}, err
		}
		if journal.Phase == "stopped" || journal.Phase == "snapshot-created" {
			stage = backuplifecycle.RunStageKopiaSettle
			if r.snapshotSettler == nil {
				settlementFailed = true
				return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: resumed snapshot requires Kopia runtime settlement")
			}
			if err := r.authorizeSnapshotSettlement(request); err != nil {
				settlementFailed = true
				return backuplifecycle.RepositorySnapshotReceipt{}, err
			}
			if err := r.settleSnapshotRuntime(); err != nil {
				settlementFailed = true
				return backuplifecycle.RepositorySnapshotReceipt{}, fmt.Errorf("localbackupruntime: settle resumed Kopia runtime: %w", err)
			}
			settlementComplete = true
			stage = backuplifecycle.RunStageQuiescePrepare
		}
	}
	policy, err := r.sourcePolicy(ctx, request.OwnerRef, request.AuthorityRef, request.Lineage, r.sourceProjection())
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	if !policy.Exact {
		return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: snapshot denied because the effective Kopia policy has drifted")
	}
	secret, err := r.loadAuthorizedSecret(request.OwnerRef, request.AuthorityRef, request.Lineage)
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, fmt.Errorf("localbackupruntime: load backup custody for snapshot lookup: %w", err)
	}
	existing, found, engineErr := r.newEngine().FindSnapshot(ctx, engineRequest, secret)
	backupcustody.Clear(secret)
	if engineErr != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, snapshotFailure("localbackupruntime: snapshot lookup failed", engineErr)
	}
	if found && hasJournal {
		// Only the journal proves that the copy was on the disk when it ended: a
		// copy whose process or server died before that may miss its last data.
		found = journal.Phase == "snapshot-created"
	}
	if found && hasJournal {
		if found, err = r.writersStoodStill(ctx, journal, existing); err != nil {
			return backuplifecycle.RepositorySnapshotReceipt{}, err
		}
	}
	if found {
		return snapshotReceipt(request, engineRequest, existing)
	}
	if journal.Phase == "" {
		journal, err = r.prepareQuiescence(ctx)
		if err != nil {
			return backuplifecycle.RepositorySnapshotReceipt{}, err
		}
		if err := persist(journal); err != nil {
			return backuplifecycle.RepositorySnapshotReceipt{}, err
		}
		cleanupNeeded = true
	}

	if journal.Phase != "prepared" {
		journal.Phase = "prepared"
		if err := persist(journal); err != nil {
			return backuplifecycle.RepositorySnapshotReceipt{}, err
		}
	}

	stage = backuplifecycle.RunStageQuiesceStop
	if err := r.stopSnapshotWriters(ctx, request.OperationID, &journal, persist); err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	journal.Phase = "stopped"
	if err := persist(journal); err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}

	stage = backuplifecycle.RunStageSnapshotCreate
	secret, err = r.loadAuthorizedSecret(request.OwnerRef, request.AuthorityRef, request.Lineage)
	if err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	// A resumed stopped journal may already have settled the previous Kopia
	// attempt. A fresh create below opens a new mutation window and therefore
	// needs its own settlement if that attempt fails before cleanup.
	settlementComplete = false
	snapshotAttempted = true
	if hasJournal {
		if err := r.newEngine().DiscardSnapshots(ctx, engineRequest, secret); err != nil {
			backupcustody.Clear(secret)
			return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("localbackupruntime: the unfinished copy of this operation could not be removed")
		}
	}
	snapshot, engineErr := r.newEngine().CreateSnapshot(ctx, engineRequest, secret)
	backupcustody.Clear(secret)
	if engineErr != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, snapshotFailure("localbackupruntime: snapshot creation failed", engineErr)
	}

	stage = backuplifecycle.RunStageSnapshotFinalize
	journal.Phase = "snapshot-created"
	if err := persist(journal); err != nil {
		return backuplifecycle.RepositorySnapshotReceipt{}, err
	}
	if r.quiescedSnapshotExport != nil {
		if err := r.quiescedSnapshotExport(ctx); err != nil {
			return backuplifecycle.RepositorySnapshotReceipt{}, err
		}
	}
	if r.transferHoldID != nil {
		for _, expected := range journal.Containers {
			current, err := r.quiescer.InspectContainer(ctx, expected.ID)
			if err != nil {
				return backuplifecycle.RepositorySnapshotReceipt{}, err
			}
			if err = exactQuiescedContainer(expected, current); err != nil {
				return backuplifecycle.RepositorySnapshotReceipt{}, err
			}
			if current.Running || current.Paused || current.Restarting {
				return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("migration source did not remain stopped through final export")
			}
		}
		id := r.transferHoldID()
		if id == "" {
			return backuplifecycle.RepositorySnapshotReceipt{}, errors.New("transfer hold has no authenticated transfer identity")
		}
		journal.TransferHoldID = id
		if err := persist(journal); err != nil {
			journal.TransferHoldID = ""
			return backuplifecycle.RepositorySnapshotReceipt{}, err
		}
		return backuplifecycle.RepositorySnapshotReceipt{}, backuplifecycle.ErrApplicationTransferHeld
	}
	return snapshotReceipt(request, engineRequest, snapshot)
}

// writersStoodStill reports whether every writer this journal stopped was
// stopped from before the first byte of the found snapshot until after its last.
// A copy can outlive the process that started it, and a person can start an
// application again meanwhile. Such a copy is not taken over: the operation
// removes it and takes a new one.
func (r *Runtime) writersStoodStill(ctx context.Context, journal backuplifecycle.SnapshotQuiescence, snapshot backupexec.Snapshot) (bool, error) {
	for _, expected := range journal.Containers {
		if !expected.WasRunning {
			continue
		}
		current, err := r.quiescer.InspectContainer(ctx, expected.ID)
		if err != nil {
			return false, err
		}
		if current.FinishedAt.After(snapshot.StartTime) || current.Running && current.StartedAt.Before(snapshot.EndTime) {
			return false, nil
		}
	}
	return true, nil
}

func (r *Runtime) settleSnapshotRuntime() error {
	if r == nil || r.snapshotSettler == nil {
		return errors.New("localbackupruntime: Kopia runtime settlement is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), backupexec.QuickOperationTimeout)
	defer cancel()
	return r.snapshotSettler(ctx)
}

func quiescenceNeedsSettlement(phase string) bool {
	return phase == "stopped" || phase == "snapshot-created"
}

func (r *Runtime) authorizeSnapshotSettlement(request backuplifecycle.RepositorySnapshotRequest) error {
	secret, err := r.loadAuthorizedSecret(request.OwnerRef, request.AuthorityRef, request.Lineage)
	backupcustody.Clear(secret)
	if err != nil {
		return fmt.Errorf("localbackupruntime: authorize Kopia runtime settlement: %w", err)
	}
	return nil
}
