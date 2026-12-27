package restoreactivation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
)

func (service *Service) Activate(ctx context.Context, input ActivateInput) (result Result, returnErr error) {
	if service == nil || service.runtime == nil {
		return Result{}, errors.New("restoreactivation: service is not initialized")
	}
	if input.WorkloadRef != "" && input.MarketplaceService != "" {
		return Result{}, errors.New("restore activation selects one application or upstream service")
	}
	if !input.OwnerApproved {
		return Result{}, errors.New("restoreactivation: explicit local Owner approval is required")
	}
	if input.CreateSafetySnapshot == nil || input.VerifyLive == nil || input.FinalizeResult == nil {
		return Result{}, errors.New("restoreactivation: safety snapshot, live verification, and result finalizer are required")
	}
	if input.Transfer == nil && input.CurrentLineage != input.RestoreResult.AuthorizationLineage {
		return Result{}, errors.New("restoreactivation: current authority differs from the staged restore")
	}
	if input.Transfer == nil {
		if err := backuplifecycle.VerifyRestoreResult(input.WorkspaceRoot, input.RestoreResult); err != nil {
			return Result{}, stageFailure(StageStagedResult, fmt.Errorf("restoreactivation: verify staged restore result: %w", err))
		}
	}
	authority, err := DeriveAuthority(
		input.WorkspaceRoot, input.Plan, input.Manifest, input.RestoreResult, input.OperationID,
	)
	if input.WorkloadRef != "" {
		authority, err = DeriveApplicationAuthority(input.WorkspaceRoot, input.Plan, input.Manifest, input.RestoreResult, input.OperationID, input.WorkloadRef)
	}
	if input.MarketplaceService != "" {
		authority, err = DeriveMarketplaceServiceAuthority(input.WorkspaceRoot, input.Plan, input.Manifest, input.RestoreResult, input.OperationID, input.MarketplaceService)
	}
	if input.Transfer != nil {
		if input.RevalidateCurrentAuthority == nil || input.ExpectedPlanHash == "" {
			return Result{}, errors.New("transfer requires exact current Plan/Apply readback under the existing lifecycle lock")
		}
		if input.WorkloadRef != "" || input.MarketplaceService != "" {
			return Result{}, errors.New("transfer scope comes only from authenticated source provenance")
		}
		authority, err = DeriveTransferAuthority(input.WorkspaceRoot, input.Plan, input.Manifest, input.CurrentLineage, input.OperationID, *input.Transfer)
	}
	if err != nil {
		return Result{}, &ActivationNotStartedError{Cause: stageFailure(StageStagedResult, err)}
	}
	bounded, cancel := boundedContext(ctx)
	defer cancel()

	var safety backuplifecycle.SnapshotAnchor
	var resumeMutation func() error
	releaseMutation := func() error {
		if resumeMutation == nil {
			return nil
		}
		resume := resumeMutation
		resumeMutation = nil
		return resume()
	}
	session, err := lifecyclemutation.BeginRestoreActivationPreparedContext(
		bounded, input.WorkspaceRoot, input.OperationID,
		func(preparation context.Context) (lifecyclemutation.RestoreActivationBeginRequest, error) {
			// The shared lifecycle lock fences the admitted Plan before even a
			// safety snapshot can stop writers or persist repository state.
			if err := input.Plan.RequireExpectedPlanHash(input.ExpectedPlanHash); err != nil {
				return lifecyclemutation.RestoreActivationBeginRequest{}, err
			}
			if input.RevalidateCurrentAuthority == nil && strings.TrimSpace(input.ExpectedPlanHash) != "" {
				return lifecyclemutation.RestoreActivationBeginRequest{}, errors.New("restoreactivation: admitted restore requires current authority readback under the lifecycle lock")
			}
			if input.RevalidateCurrentAuthority != nil {
				current, lineage, err := input.RevalidateCurrentAuthority(bounded)
				if err != nil {
					return lifecyclemutation.RestoreActivationBeginRequest{}, stageFailure(StageAuthorityRevalidation, err)
				}
				if err := current.RequireExpectedPlanHash(input.ExpectedPlanHash); err != nil {
					return lifecyclemutation.RestoreActivationBeginRequest{}, stageFailure(StageAuthorityRevalidation, err)
				}
				if current.Binding() != input.Plan.Binding() || lineage != input.CurrentLineage {
					return lifecyclemutation.RestoreActivationBeginRequest{}, stageFailure(StageAuthorityRevalidation, errors.New("restoreactivation: current Plan or Apply lineage changed while acquiring the lifecycle lock"))
				}
			}
			if input.PrepareMutation != nil {
				resumeMutation, err = input.PrepareMutation(bounded)
				if err != nil {
					return lifecyclemutation.RestoreActivationBeginRequest{}, stageFailure(StagePrepareMutation, err)
				}
			}
			if err := service.runtime.Inspect(bounded, authority); err != nil {
				return lifecyclemutation.RestoreActivationBeginRequest{}, stageFailure(StageRuntimeInspect, err)
			}
			if err := service.runtime.ValidateStaging(bounded, authority); err != nil {
				return lifecyclemutation.RestoreActivationBeginRequest{}, stageFailure(StageStagingValidate, err)
			}
			child := input.SafetySnapshotOperationID
			if child == "" {
				child = input.OperationID + "-safety"
			}
			snapshotContext, scopeErr := lifecyclemutation.BindAppGroupSnapshotChild(preparation, input.WorkspaceRoot, input.OperationID, child)
			if scopeErr != nil {
				return lifecyclemutation.RestoreActivationBeginRequest{}, scopeErr
			}
			safety, err = input.CreateSafetySnapshot(snapshotContext, child)
			if err != nil {
				return lifecyclemutation.RestoreActivationBeginRequest{}, stageFailure(StageSafetySnapshot, fmt.Errorf("restoreactivation: create safety snapshot: %w", err))
			}
			if err := verifySafetySnapshot(authority, safety); err != nil {
				return lifecyclemutation.RestoreActivationBeginRequest{}, stageFailure(StageSafetySnapshot, err)
			}
			return beginRequest(authority, safety.ID), nil
		},
		releaseMutation,
	)
	if err != nil {
		return Result{}, &ActivationNotStartedError{Cause: stageFailure(StageJournalBegin, err)}
	}
	defer func() { _ = session.Close() }()
	// LIFO: quiescence release must finish before session.Close releases the
	// lifecycle lock, including finalization and automatic-recovery failures.
	defer func() {
		returnErr = errors.Join(returnErr, releaseMutation())
	}()

	if binder, ok := service.runtime.(interface {
		BindControlJournal(*lifecyclemutation.Session) error
	}); ok {
		if err := binder.BindControlJournal(session); err != nil {
			return Result{}, err
		}
	}
	verification, executionErr := service.activateLocked(
		bounded, session, authority, input.VerifyLive,
	)
	if executionErr != nil {
		// The journal phase the activation reached names the failed step.
		executionErr = stageFailure(session.Record().Phase, executionErr)
		recovered, rollbackErr := service.recoverAfterFailure(bounded, session, input.WorkspaceRoot, authority, safety.ID, input.VerifyLive, input.FinalizeResult, executionErr)
		if rollbackErr == nil {
			return Result{}, &ActivationRecoveredError{Cause: executionErr, Result: recovered}
		}
		return Result{}, errors.Join(executionErr, rollbackErr)
	}
	result, err = signResult(
		input.WorkspaceRoot, authority, safety.ID, "activated", verification,
	)
	if err != nil {
		err = stageFailure(StageResultSign, err)
		recovered, rollbackErr := service.recoverAfterFailure(bounded, session, input.WorkspaceRoot, authority, safety.ID, input.VerifyLive, input.FinalizeResult, err)
		if rollbackErr == nil {
			return Result{}, &ActivationRecoveredError{Cause: err, Result: recovered}
		}
		return Result{}, errors.Join(err, rollbackErr)
	}
	progress := session.Record().RestoreActivation
	if progress == nil {
		return Result{}, errors.New("restoreactivation: verified activation journal is unavailable")
	}
	terminalProgress := lifecyclemutation.RestoreActivationProgress{
		RollbackPrepared: append([]string(nil), progress.RollbackPrepared...),
		Activated:        append([]string(nil), progress.Activated...),
	}
	if err := session.TransitionRestoreActivation(
		lifecyclemutation.PhaseVerifySucceeded,
		lifecyclemutation.PhaseCommitStarted,
		terminalProgress,
	); err != nil {
		return Result{}, err
	}
	if err := session.TransitionRestoreActivation(
		lifecyclemutation.PhaseCommitStarted,
		lifecyclemutation.PhaseCommitSucceeded,
		terminalProgress,
	); err != nil {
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
		return Result{}, fmt.Errorf("restoreactivation: finalize activated result: %w", err)
	}
	if err := session.Complete(lifecyclemutation.StatusSucceeded); err != nil {
		return Result{}, err
	}
	if err := service.closeOriginalAppGroups(bounded, session); err != nil {
		return Result{}, err
	}
	return result, nil
}

func beginRequest(authority Authority, safetySnapshotID string) lifecyclemutation.RestoreActivationBeginRequest {
	return lifecyclemutation.RestoreActivationBeginRequest{
		OperationID: authority.OperationID, OwnerRef: authority.OwnerRef,
		RestoreResultID:  authority.RestoreResultID,
		SafetySnapshotID: safetySnapshotID,
		PlanHash:         authority.PlanHash, ManifestHash: authority.ManifestHash,
		ApplyResultHash:      authority.ApplyResultHash,
		ManagedVolumeSetHash: authority.ManagedVolumeSetHash,
		Volumes:              append([]string(nil), authority.Volumes...),
	}
}

func verifySafetySnapshot(authority Authority, anchor backuplifecycle.SnapshotAnchor) error {
	if anchor.ID == "" || anchor.OwnerRef != authority.OwnerRef ||
		anchor.Lineage.Binding.PlanHash != authority.PlanHash ||
		anchor.Lineage.ManifestHash != authority.ManifestHash ||
		anchor.Lineage.ApplyResultHash != authority.ApplyResultHash {
		return errors.New("restoreactivation: safety snapshot does not bind the activation authority")
	}
	return nil
}

func validateLiveVerification(authority Authority, verification LiveVerification) error {
	if verification.APIVersion == "" ||
		verification.OwnerRef != authority.OwnerRef ||
		verification.PlanHash != authority.PlanHash ||
		!verification.ServicesVerified ||
		verification.VerifiedAt.IsZero() {
		return errors.New("restoreactivation: live service and Owner verification is incomplete")
	}
	return nil
}

func boundedContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if deadline, ok := parent.Deadline(); ok && time.Until(deadline) <= operationTimeout {
		return context.WithCancel(parent)
	}
	return context.WithTimeout(parent, operationTimeout)
}
