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

// targetApplyAdmitted reads the operation's complete signed history and
// reports whether any phase beyond target Generate and the pre-Apply rollback
// was ever recorded, so target Apply may have run. The rollback's own replay of
// the prior release is no such phase: it starts only without target Apply, and
// a history that has both still names the target Apply. A history that is not
// the session's exact current record fails closed.
func (session *Session) targetApplyAdmitted() (bool, error) {
	latest, digest, err := latestHistoryRecord(session.workspace, session.transaction, session.record.OperationID)
	if err != nil {
		return false, err
	}
	if latest.Sequence != session.record.Sequence || digest != session.recordDigest {
		return false, ErrUpgradeDataActivationRequired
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
		switch record.Phase {
		case PhasePrepared, PhaseTargetGenerateStarted, PhaseTargetGenerateSucceeded, PhaseRollbackStarted, PhaseRollbackSucceeded:
		default:
			if !priorReleaseReplayPhase(record.Phase) {
				return true, nil
			}
		}
	}
	return false, nil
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

// RepeatableUpgrade reports whether repeating the upgrade command settles this
// operation: its target is another release of the verified workspace cache. A
// same-release mutation shares the journal but belongs to its own command.
func (record Record) RepeatableUpgrade() bool {
	return record.Kind == KindUpgrade && record.Target.Authority == "" && record.Target.Version != record.Prior.Version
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
