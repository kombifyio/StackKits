package lifecyclemutation

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

// ErrUpgradeDataActivationRequired prevents a prior runtime from opening data
// that a newer runtime may already have changed. Isolated backup staging alone
// is not proof that the live data belongs to the prior runtime.
var ErrUpgradeDataActivationRequired = errors.New("lifecycle mutation: prior-runtime rollback requires verified live data activation after target Apply or an ambiguous recovery phase; after target Apply, the same stackkit upgrade command again (or stackkit upgrade --recover <operation-id> --forward) completes the target release instead")

// RequirePreApplyUpgradeRollback admits executor-only recovery while the signed
// journal proves that no target Apply was admitted. Once Apply may have run,
// recovery must restore the complete prior data set before starting old images.
// A bare rollback-started record does not retain that proof and is denied too.
func (record Record) RequirePreApplyUpgradeRollback() error {
	if record.Kind != KindUpgrade || record.Status != StatusActive {
		return ErrUpgradeDataActivationRequired
	}
	switch record.Phase {
	case PhasePrepared, PhaseTargetGenerateStarted, PhaseTargetGenerateSucceeded:
		return nil
	default:
		return ErrUpgradeDataActivationRequired
	}
}

// priorReleaseReplayPhase reports the phases in which a rollback replays the
// prior release: its Generate, Apply and Verify.
func priorReleaseReplayPhase(phase string) bool {
	switch phase {
	case PhaseRollbackGenerateStarted, PhaseRollbackGenerateDone,
		PhaseRollbackApplyStarted, PhaseRollbackApplyDone,
		PhaseRollbackVerifyStarted, PhaseRollbackVerifyDone:
		return true
	default:
		return false
	}
}

// RequirePreApplyUpgradeRollback can restart an interrupted replay of the prior
// release while explicit recovery owns the claim race and the complete signed
// history proves target Apply was never admitted. Only the prior release ever
// ran on the data then, so its Apply may simply run again (ADR-0035). A Record
// alone cannot prove this: a
// forward retarget signs target Generate again after target Apply was admitted,
// so even a target Generate phase is checked against the history.
func (session *Session) RequirePreApplyUpgradeRollback() error {
	if session == nil || session.transaction == nil {
		return ErrUpgradeDataActivationRequired
	}
	if session.record.AdvancedMutation() {
		return session.requireAdvancedTakeBack()
	}
	recordAdmits := session.record.RequirePreApplyUpgradeRollback() == nil
	if !recordAdmits &&
		(session.claimLock == nil || session.record.Kind != KindUpgrade || session.record.Status != StatusActive ||
			(session.record.Phase != PhaseRollbackStarted && !priorReleaseReplayPhase(session.record.Phase))) {
		return ErrUpgradeDataActivationRequired
	}
	admitted, err := session.targetApplyAdmitted()
	if err != nil {
		return err
	}
	if admitted {
		return ErrUpgradeDataActivationRequired
	}
	if !recordAdmits && joinPhase(session.record.Phase) {
		claimed, _, err := session.transaction.Exists(joinClaimPath(session.record))
		if err != nil {
			return err
		}
		// The replay's claimant is proven gone; the restart regenerates,
		// applies and verifies the prior release from its checkpoint again.
		if claimed && !session.claimantGone {
			return ErrUpgradeDataActivationRequired
		}
	}
	return nil
}

// requireAdvancedTakeBack admits the return of an Advanced mutation to its
// checkpoint from every phase before its commit is signed. Its target is the
// release of the checkpoint, so no newer runtime ever opened the data and the
// same rollback that runs when its target fails may also run after an
// interruption. A replay that a child had claimed restarts only while explicit
// recovery proves that child gone.
func (session *Session) requireAdvancedTakeBack() error {
	record := session.record
	if record.Status != StatusActive || record.UpgradeDataActivation != nil {
		return ErrUpgradeDataActivationRequired
	}
	if !priorReleaseReplayPhase(record.Phase) {
		switch record.Phase {
		case PhasePrepared, PhaseTargetGenerateStarted, PhaseTargetGenerateSucceeded, PhaseRollbackStarted:
			return nil
		}
		if ForwardRecoveryPhase(record.Phase) {
			return nil
		}
		return ErrUpgradeDataActivationRequired
	}
	if session.claimLock == nil {
		return errors.New("lifecycle mutation: an interrupted rollback restarts only through explicit recovery")
	}
	if joinPhase(record.Phase) && !session.claimantGone {
		claimed, _, err := session.transaction.Exists(joinClaimPath(record))
		if err != nil {
			return err
		}
		if claimed {
			return ErrRecoveryClaimantAlive
		}
	}
	return nil
}

// TargetApplyAdmitted reports whether the complete signed history of the
// operation ever admitted its target Apply.
func (session *Session) TargetApplyAdmitted() (bool, error) {
	if session == nil || session.transaction == nil || session.record.Kind != KindUpgrade {
		return false, errors.New("lifecycle mutation: an active upgrade session is required")
	}
	return session.targetApplyAdmitted()
}

// ForwardRecoveryAdmitted reports whether forward completion may resume from
// the current phase: after target Apply admission, or at the target Generate
// that a forward retarget signed after target Apply had been admitted.
func (session *Session) ForwardRecoveryAdmitted() (bool, error) {
	if session == nil || session.transaction == nil ||
		session.record.Kind != KindUpgrade || session.record.Status != StatusActive ||
		session.record.UpgradeDataActivation != nil {
		return false, nil
	}
	if ForwardRecoveryPhase(session.record.Phase) {
		return true, nil
	}
	if session.record.Phase != PhaseTargetGenerateStarted && session.record.Phase != PhaseTargetGenerateSucceeded {
		return false, nil
	}
	return session.targetApplyAdmitted()
}

// PriorDataReturned reports whether the signed history of the operation proves
// that the data from before the target Apply is completely back in the live
// volumes. Nothing of the target can run after that: a data activation only
// leads to the replay of the prior release.
func (session *Session) PriorDataReturned() (bool, error) {
	returned := false
	err := session.walkUpgradeHistory(func(record Record) bool {
		returned = record.Phase == PhaseRollbackDataActivationSucceeded
		return returned
	})
	return returned, err
}

// VerifiedTarget returns the target version whose live verification the signed
// history of the operation records, or "" when no target passed. From then on
// the home runs that release for its owner, whatever happens to the rest of the
// operation, also after a retarget to a newer one.
func (session *Session) VerifiedTarget() (string, error) {
	version := ""
	err := session.walkUpgradeHistory(func(record Record) bool {
		if record.Phase == PhaseTargetVerifySucceeded {
			version = record.Target.Version
		}
		return version != ""
	})
	return version, err
}

// RecordRoom returns how many more signed records the operation can take.
func (session *Session) RecordRoom() (int, error) {
	if session == nil || session.transaction == nil {
		return 0, errors.New("active lifecycle mutation session is required")
	}
	return operationRecordRoom(session.transaction, session.record.OperationID)
}

func operationRecordRoom(tx *confinedfs.Transaction, operationID string) (int, error) {
	entries, err := tx.Walk(operationsRoot + "/" + operationID)
	return maxHistoryEntries - len(entries), err
}

// targetApplyAdmitted reads the operation's complete signed history and
// reports whether the live data may be the target's: any phase beyond target
// Generate and the pre-Apply rollback was recorded, so target Apply may have
// run, and the prior data was not completely returned since. The rollback's own
// replay of the prior release is no such phase: it starts only on prior data.
// A history that is not the session's exact current record fails closed.
func (session *Session) targetApplyAdmitted() (bool, error) {
	admitted, returned := false, false
	err := session.walkUpgradeHistory(func(record Record) bool {
		switch record.Phase {
		case PhasePrepared, PhaseTargetGenerateStarted, PhaseTargetGenerateSucceeded, PhaseRollbackStarted, PhaseRollbackSucceeded:
		case PhaseRollbackDataActivationSucceeded:
			returned = true
		default:
			admitted = admitted || !priorReleaseReplayPhase(record.Phase)
		}
		return returned
	})
	return admitted && !returned, err
}

// walkUpgradeHistory gives every signed record of the operation to visit until
// it returns true. It requires the session's current record to be the latest.
func (session *Session) walkUpgradeHistory(visit func(Record) bool) error {
	if session == nil || session.transaction == nil {
		return ErrUpgradeDataActivationRequired
	}
	latest, digest, err := latestHistoryRecord(session.workspace, session.transaction, session.record.OperationID)
	if err != nil {
		return err
	}
	if latest.Sequence != session.record.Sequence || digest != session.recordDigest {
		return ErrUpgradeDataActivationRequired
	}
	entries, err := session.transaction.Walk(operationsRoot + "/" + session.record.OperationID)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Info.IsDir() || strings.HasPrefix(filepath.Base(filepath.FromSlash(entry.Path)), ".stackkit-tmp-") {
			continue
		}
		data, _, err := session.transaction.ReadStable(entry.Path)
		if err != nil {
			return err
		}
		record, _, err := decodeRecord(session.workspace, data)
		if err != nil {
			return err
		}
		if visit(record) {
			return nil
		}
	}
	return nil
}

// PreparedReleaseAdmitted reports whether the operation is an upgrade whose
// complete signed history never left the prepared phase: no target or
// rollback phase, no child join and no data activation was ever recorded, so
// nothing of the target ran and no prior release effect needs to be replayed.
func (session *Session) PreparedReleaseAdmitted() (bool, error) {
	if session == nil || session.transaction == nil ||
		session.record.Kind != KindUpgrade || session.record.Status != StatusActive ||
		session.record.Phase != PhasePrepared || session.record.Join != nil ||
		session.record.UpgradeDataActivation != nil || session.record.RestoreActivation != nil {
		return false, nil
	}
	latest, digest, err := latestHistoryRecord(session.workspace, session.transaction, session.record.OperationID)
	if err != nil {
		return false, err
	}
	if latest.Sequence != session.record.Sequence || digest != session.recordDigest {
		return false, nil
	}
	entries, err := session.transaction.Walk(operationsRoot + "/" + session.record.OperationID)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.Info.IsDir() || strings.HasPrefix(filepath.Base(filepath.FromSlash(entry.Path)), ".stackkit-tmp-") {
			continue
		}
		data, _, err := session.transaction.ReadStable(entry.Path)
		if err != nil {
			return false, err
		}
		record, _, err := decodeRecord(session.workspace, data)
		if err != nil {
			return false, err
		}
		if record.Phase != PhasePrepared || record.Join != nil {
			return false, nil
		}
	}
	return true, nil
}

// CompletePreparedRelease completes an upgrade that never left its prepared
// phase as recovered, without any rollback phase. It re-proves the exact
// prepared history under the held lifecycle lock before signing.
func (session *Session) CompletePreparedRelease() error {
	admitted, err := session.PreparedReleaseAdmitted()
	if err != nil {
		return err
	}
	if !admitted {
		return errors.New("lifecycle mutation is not an upgrade that stopped exactly at prepared")
	}
	session.releasePrepared = true
	defer func() { session.releasePrepared = false }()
	return session.Complete(StatusRecovered)
}

// CoordinatedRollbackOperationPrefix starts the operation ID of a standalone
// coordinated rollback. Its checkpoint belongs to an earlier operation.
const CoordinatedRollbackOperationPrefix = "rollback-"

// CoordinatedRollback reports a standalone coordinated rollback.
func (record Record) CoordinatedRollback() bool {
	return record.Kind == KindUpgrade && strings.HasPrefix(record.OperationID, CoordinatedRollbackOperationPrefix)
}

// AdvancedMutation reports a mutation that shares the upgrade journal without
// installing another release: an Advanced change set or drift reconcile, whose
// target is the release already executing, or a standalone coordinated rollback.
func (record Record) AdvancedMutation() bool {
	return record.Kind == KindUpgrade &&
		(record.Target.Authority != "" || record.Target.Version == record.Prior.Version || record.CoordinatedRollback())
}

// RepeatableUpgrade reports whether repeating the upgrade command settles this
// operation: its target is another release of the verified workspace cache. An
// Advanced mutation shares the journal but belongs to its own command.
func (record Record) RepeatableUpgrade() bool {
	return record.Kind == KindUpgrade && !record.AdvancedMutation()
}

// CompletedUpgrade returns the latest lifecycle mutation of the workspace when
// it is an upgrade to another release that succeeded. It only inspects.
func CompletedUpgrade(workspace string) (record Record, found bool, returnErr error) {
	if _, err := os.Lstat(filepath.Join(workspace, filepath.FromSlash(journalRoot))); os.IsNotExist(err) {
		return Record{}, false, nil
	} else if err != nil {
		return Record{}, false, fmt.Errorf("inspect lifecycle mutation root: %w", err)
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return Record{}, false, err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return Record{}, false, err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	record, _, exists, err := loadRecord(workspace, transaction)
	if err != nil || !exists || record.Status != StatusSucceeded || !record.RepeatableUpgrade() {
		return Record{}, false, err
	}
	return record, true, nil
}

// InterruptedUpgrade returns the upgrade a repeated upgrade has to settle
// first: one whose signed history has not ended, or whose end was signed while
// the current pointer still names an earlier phase. It reads the history
// without the lock and only inspects; OpenUpgradeRecovery revalidates it.
func InterruptedUpgrade(workspace string) (record Record, found bool, returnErr error) {
	if _, err := os.Lstat(filepath.Join(workspace, filepath.FromSlash(operationsRoot))); os.IsNotExist(err) {
		return Record{}, false, nil
	} else if err != nil {
		return Record{}, false, fmt.Errorf("inspect lifecycle mutation history: %w", err)
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return Record{}, false, err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return Record{}, false, err
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	active, err := activeHistoryHeads(workspace, transaction)
	if err != nil {
		return Record{}, false, err
	}
	for operationID := range active {
		latest, _, err := latestHistoryRecord(workspace, transaction, operationID)
		return latest, err == nil && latest.Kind == KindUpgrade, err
	}
	exists, _, err := transaction.Exists(activePath)
	if err != nil || !exists {
		return Record{}, false, err
	}
	raw, _, err := transaction.ReadStable(activePath)
	if err != nil {
		return Record{}, false, err
	}
	pointer, pointerDigest, err := decodeRecord(workspace, raw)
	if err != nil {
		return Record{}, false, err
	}
	latest, digest, err := latestHistoryRecord(workspace, transaction, pointer.OperationID)
	if err != nil || digest == pointerDigest {
		return Record{}, false, err
	}
	return latest, latest.Kind == KindUpgrade, nil
}
