package restoreactivation

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
)

func (service *Service) Recover(ctx context.Context, input RecoverInput) (Result, error) {
	if service == nil || service.runtime == nil || service.resolveRecovery == nil {
		return Result{}, errors.New("restoreactivation: recovery authority resolver is unavailable")
	}
	if !input.OwnerApproved || input.VerifyLive == nil || input.FinalizeResult == nil {
		return Result{}, errors.New("restoreactivation: explicit Owner approval, verification, and result finalizer are required")
	}
	bounded, cancel := boundedContext(ctx)
	defer cancel()
	session, record, err := lifecyclemutation.OpenRestoreActivationRecovery(
		input.WorkspaceRoot, input.OperationID,
	)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = session.Close() }()
	// Recovery belongs to the immutable original journal, including terminal
	// cleanup/finalization. Compare under its lock before resolving any runtime.
	if err := requireExpectedRecoveryPlanHash(input.ExpectedPlanHash, record.RestoreActivation.Authority.PlanHash); err != nil {
		return Result{}, err
	}
	authority, err := service.resolveRecovery(
		bounded, record.RestoreActivation.Authority,
	)
	if err != nil {
		return Result{}, err
	}
	if err := bindJournalAuthority(authority, record.RestoreActivation.Authority); err != nil {
		return Result{}, err
	}
	if binder, ok := service.runtime.(interface {
		BindControlJournal(*lifecyclemutation.Session) error
	}); ok {
		if err := binder.BindControlJournal(session); err != nil {
			return Result{}, err
		}
	}
	if record.Status == lifecyclemutation.StatusSucceeded || record.Status == lifecyclemutation.StatusRecovered {
		result, err := ReadResult(input.WorkspaceRoot, input.OperationID)
		if err != nil {
			return Result{}, err
		}
		expectedStatus := "activated"
		if record.Status == lifecyclemutation.StatusRecovered {
			expectedStatus = "recovered"
		}
		if err := bindResultAuthority(result, authority, record.RestoreActivation.Authority.SafetySnapshotID, expectedStatus); err != nil {
			return Result{}, err
		}
		if err := service.closeOriginalAppGroups(bounded, session); err != nil {
			return Result{}, err
		}
		return result, nil
	}
	if record.Phase == lifecyclemutation.PhaseCommitSucceeded {
		verification, err := input.VerifyLive(bounded)
		if err != nil {
			return Result{}, err
		}
		if err := validateLiveVerification(authority, verification); err != nil {
			return Result{}, err
		}
		result, err := resultForFinalization(
			input.WorkspaceRoot, authority,
			record.RestoreActivation.Authority.SafetySnapshotID,
			"activated", verification,
		)
		if err != nil {
			return Result{}, err
		}
		if err := persistResult(input.WorkspaceRoot, result); err != nil {
			return Result{}, err
		}
		if err := cleanupRollbackVolumes(bounded, service.runtime, authority); err != nil {
			return Result{}, err
		}
		removeActivatedStaging(bounded, service.runtime, authority)
		if err := input.FinalizeResult(bounded, result, nil); err != nil {
			return Result{}, fmt.Errorf("restoreactivation: finalize recovered activation commit: %w", err)
		}
		if err := session.Complete(lifecyclemutation.StatusSucceeded); err != nil {
			return Result{}, err
		}
		if err := service.closeOriginalAppGroups(bounded, session); err != nil {
			return Result{}, err
		}
		return result, nil
	}
	verification, err := service.rollbackLocked(
		bounded, session, authority, input.VerifyLive,
	)
	if err != nil {
		return Result{}, err
	}
	result, err := resultForFinalization(
		input.WorkspaceRoot, authority,
		record.RestoreActivation.Authority.SafetySnapshotID,
		"recovered", verification,
	)
	if err != nil {
		return Result{}, err
	}
	if err := persistResult(input.WorkspaceRoot, result); err != nil {
		return Result{}, err
	}
	if err := cleanupRollbackVolumes(bounded, service.runtime, authority); err != nil {
		return Result{}, err
	}
	if err := input.FinalizeResult(bounded, result, nil); err != nil {
		return Result{}, fmt.Errorf("restoreactivation: finalize recovered result: %w", err)
	}
	if err := session.Complete(lifecyclemutation.StatusRecovered); err != nil {
		return Result{}, err
	}
	if err := service.closeOriginalAppGroups(bounded, session); err != nil {
		return Result{}, err
	}
	return result, nil
}

func requireExpectedRecoveryPlanHash(expected, original string) error {
	expected = strings.TrimSpace(expected)
	if expected == "" {
		return nil
	}
	if !digestPattern.MatchString(expected) {
		return errors.New("restoreactivation: expected recovery plan hash must be a lowercase sha256 digest")
	}
	if expected != original {
		return fmt.Errorf("restoreactivation: original journal plan hash %s does not match expected recovery plan hash %s", original, expected)
	}
	return nil
}

// Failure recovery is its own bounded phase. The canceled activation context
// must not prevent restoring the already authorized prior state.
func (service *Service) recoverAfterFailure(parent context.Context, session *lifecyclemutation.Session, workspace string, authority Authority, safetySnapshotID string, verify func(context.Context) (LiveVerification, error), finalize func(context.Context, Result, error) error, cause error) (Result, error) {
	ctx, cancel := lifecyclemutation.RecoveryContext(parent)
	defer cancel()
	if err := session.ReconcileForRecovery(); err != nil {
		return Result{}, fmt.Errorf("restoreactivation: reconcile failed journal commit before rollback: %w", err)
	}
	verification, err := service.rollbackLocked(ctx, session, authority, verify)
	if err != nil {
		return Result{}, err
	}
	result, err := signResult(workspace, authority, safetySnapshotID, "recovered", verification)
	if err != nil {
		return Result{}, err
	}
	if err := persistResult(workspace, result); err != nil {
		return Result{}, err
	}
	if err := cleanupRollbackVolumes(ctx, service.runtime, authority); err != nil {
		return Result{}, err
	}
	if err := finalize(ctx, result, cause); err != nil {
		return Result{}, fmt.Errorf("restoreactivation: finalize automatic recovery result: %w", err)
	}
	if err := session.Complete(lifecyclemutation.StatusRecovered); err != nil {
		return Result{}, err
	}
	if err := service.closeOriginalAppGroups(ctx, session); err != nil {
		return Result{}, err
	}
	return result, nil
}

func rollbackPhase(phase string) bool {
	switch phase {
	case lifecyclemutation.PhaseRollbackStarted,
		lifecyclemutation.PhaseRollbackVolumeStarted, lifecyclemutation.PhaseRollbackVolumeSucceeded,
		lifecyclemutation.PhaseRollbackRuntimeStarted, lifecyclemutation.PhaseRollbackRuntimeSucceeded,
		lifecyclemutation.PhaseRollbackActivationVerifyStarted, lifecyclemutation.PhaseRollbackActivationVerifyDone,
		lifecyclemutation.PhaseRollbackSucceeded:
		return true
	default:
		return false
	}
}

func bindJournalAuthority(
	authority Authority,
	journal lifecyclemutation.RestoreActivationAuthority,
) error {
	if authority.OperationID != journal.OperationID ||
		authority.OwnerRef != journal.OwnerRef ||
		authority.RestoreResultID != journal.RestoreResultID ||
		authority.PlanHash != journal.PlanHash ||
		authority.ManifestHash != journal.ManifestHash ||
		authority.ApplyResultHash != journal.ApplyResultHash ||
		authority.ManagedVolumeSetHash != journal.ManagedVolumeSetHash ||
		len(authority.Volumes) != len(journal.Volumes) {
		return errors.New("restoreactivation: recovered authority differs from the signed journal")
	}
	for index := range authority.Volumes {
		if authority.Volumes[index] != journal.Volumes[index] {
			return errors.New("restoreactivation: recovered volume set differs from the signed journal")
		}
	}
	return nil
}

// The data/power outcome may be terminal while its native close remains pending.
// Admission reads the same signed history and fences until every original ACK.
func (service *Service) closeOriginalAppGroups(ctx context.Context, session *lifecyclemutation.Session) error {
	if session == nil {
		return errors.New("native close requires original restore Session")
	}
	state := session.Record().RestoreActivation
	if state == nil || len(state.AppGroups) == 0 {
		return nil
	}
	closer, ok := service.runtime.(interface{ CloseAppGroupHolds(context.Context) error })
	if !ok {
		return fmt.Errorf("restore %s retains native close obligations: original close adapter unavailable; recover this operation", session.Record().OperationID)
	}
	if err := closer.CloseAppGroupHolds(ctx); err != nil {
		return fmt.Errorf("restore %s retains native close obligations: %w", session.Record().OperationID, err)
	}
	return session.RequireRestoreAppGroupClosures()
}
