package restoreactivation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

const (
	ResultAPIVersion   = "stackkit.restore-activation-result/v1"
	resultRoot         = ".stackkit/backups/restore-activations"
	resultEvidenceRoot = resultRoot + "/results"
)

// operationTimeout bounds the whole activation pipeline: a full safety snapshot
// (a backup run with its own quiescence), the Compose stop, every rollback and
// activation copy with readback, a Start that alone may wait 600 seconds for
// readiness, and live verification. Automatic rollback uses its own detached
// lifecyclemutation.RecoveryContext budget, while ten minutes could expire
// mid-mutation or during post-commit cleanup on a healthy host.
const operationTimeout = 30 * time.Minute

var errResultNotFound = errors.New("restoreactivation: persisted result is unavailable")

type LiveVerification = backuplifecycle.RestoreVerification

type ActivateInput struct {
	Transfer           *TransferAdmission
	MarketplaceService string
	WorkloadRef        string
	WorkspaceRoot      string
	OperationID        string
	ExpectedPlanHash   string
	OwnerApproved      bool
	Plan               generationartifact.VerifiedPlan
	Manifest           generationartifact.ArtifactManifest
	RestoreResult      backuplifecycle.RestoreResult
	CurrentLineage     backuplifecycle.AuthorityLineage
	// RevalidateCurrentAuthority reads the existing current authority while
	// the shared lifecycle lock is held; cached preflight is not admission.
	RevalidateCurrentAuthority func(context.Context) (generationartifact.VerifiedPlan, backuplifecycle.AuthorityLineage, error)
	// PrepareMutation acquires existing application-specific quiescence only
	// after admission. Its release runs before the lifecycle lock is closed.
	PrepareMutation           func(context.Context) (func() error, error)
	SafetySnapshotOperationID string
	CreateSafetySnapshot      func(context.Context, string) (backuplifecycle.SnapshotAnchor, error)
	VerifyLive                func(context.Context) (LiveVerification, error)
	FinalizeResult            func(context.Context, Result, error) error
}

type RecoverInput struct {
	WorkspaceRoot    string
	OperationID      string
	ExpectedPlanHash string
	OwnerApproved    bool
	VerifyLive       func(context.Context) (LiveVerification, error)
	FinalizeResult   func(context.Context, Result, error) error
}

type Result struct {
	APIVersion           string                                        `json:"apiVersion"`
	OperationID          string                                        `json:"operationId"`
	RestoreResultID      string                                        `json:"restoreResultId"`
	SafetySnapshotID     string                                        `json:"safetySnapshotId"`
	PlanHash             string                                        `json:"planHash"`
	ManagedVolumeSetHash string                                        `json:"managedVolumeSetHash"`
	Status               string                                        `json:"status"`
	Verification         LiveVerification                              `json:"verification"`
	Signature            localevidence.OwnerRestoreActivationSignature `json:"signature"`
}

// ActivationRecoveredError reports that activation failed but the prior live
// state was restored and its signed result was persisted. Callers must record
// the requested restore as recovered rather than asking for an impossible
// second recovery of the terminal journal.
type ActivationRecoveredError struct {
	Cause  error
	Result Result
}

func (err *ActivationRecoveredError) Error() string {
	return "restore activation failed; prior application state was restored: " + err.Cause.Error()
}

func (err *ActivationRecoveredError) Unwrap() error { return err.Cause }

// ActivationNotStartedError reports that activation failed before its
// recovery journal existed, so no live volume was touched and there is nothing
// to recover. Callers record the requested restore as failed.
type ActivationNotStartedError struct {
	Cause error
}

func (err *ActivationNotStartedError) Error() string {
	return "restore activation did not start; live application state is unchanged: " + err.Cause.Error()
}

func (err *ActivationNotStartedError) Unwrap() error { return err.Cause }

// Closed pre-journal activation steps. After the journal begins, a failure is
// tagged with the journal phase it reached instead.
const (
	StageStagedResult          = "staged-result"
	StageAuthorityRevalidation = "authority-revalidation"
	StagePrepareMutation       = "prepare-mutation"
	StageRuntimeInspect        = "runtime-inspect"
	StageStagingValidate       = "staging-validate"
	StageSafetySnapshot        = "safety-snapshot"
	StageJournalBegin          = "journal-begin"
	StageResultSign            = "result-sign"

	// Steps the command takes before it hands over to Activate.
	StageCommandAuthority = "command-authority"
	StagePlanManifest     = "plan-manifest"
	StageRestoreResult    = "restore-result"
	StageRuntimeBind      = "runtime-bind"
)

// NotStarted tags a failure that happened before the activation service ran,
// so no live volume was touched, with the closed step it happened at.
func NotStarted(stage string, err error) error {
	if err == nil {
		return nil
	}
	return &ActivationNotStartedError{Cause: stageFailure(stage, err)}
}

// StageError names the closed activation step at which activation failed, so a
// caller can report it without exposing the cause text. Error returns the
// cause unchanged.
type StageError struct {
	Stage string
	Cause error
}

func (err *StageError) Error() string { return err.Cause.Error() }

func (err *StageError) Unwrap() error { return err.Cause }

func stageFailure(stage string, err error) error {
	var tagged *StageError
	if err == nil || errors.As(err, &tagged) {
		return err
	}
	return &StageError{Stage: stage, Cause: err}
}

type Runtime interface {
	Inspect(context.Context, Authority) error
	ValidateStaging(context.Context, Authority) error
	Stop(context.Context, Authority) error
	PrepareRollback(context.Context, Authority, Volume) error
	ActivateVolume(context.Context, Authority, Volume) error
	RestoreVolume(context.Context, Authority, Volume) error
	Start(context.Context, Authority) error
	CleanupRollback(context.Context, Authority, Volume) error
	// DigestVolume reads one volume back, read-only, as a deterministic file
	// tree digest: the staged restore content or the live volume.
	DigestVolume(context.Context, Authority, Volume, bool) (backuplifecycle.VolumeReadback, error)
}

type RecoveryAuthorityResolver func(
	context.Context,
	lifecyclemutation.RestoreActivationAuthority,
) (Authority, error)

type Service struct {
	runtime         Runtime
	resolveRecovery RecoveryAuthorityResolver
}

func NewService(runtime Runtime, resolver RecoveryAuthorityResolver) (*Service, error) {
	if runtime == nil {
		return nil, errors.New("restoreactivation: runtime is required")
	}
	return &Service{runtime: runtime, resolveRecovery: resolver}, nil
}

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

func (service *Service) activateLocked(
	ctx context.Context,
	session *lifecyclemutation.Session,
	authority Authority,
	verify func(context.Context) (LiveVerification, error),
) (LiveVerification, error) {
	progress := lifecyclemutation.RestoreActivationProgress{
		RollbackPrepared: []string{}, Activated: []string{},
	}
	phase := lifecyclemutation.PhasePrepared
	transition := func(next string) error {
		if err := session.TransitionRestoreActivation(phase, next, progress); err != nil {
			return err
		}
		phase = next
		return nil
	}
	if err := transition(lifecyclemutation.PhaseQuiesceStarted); err != nil {
		return LiveVerification{}, err
	}
	if err := service.runtime.Stop(ctx, authority); err != nil {
		return LiveVerification{}, err
	}
	if err := transition(lifecyclemutation.PhaseQuiesced); err != nil {
		return LiveVerification{}, err
	}
	for _, volume := range authority.VolumeDetails {
		progress.InFlight = &lifecyclemutation.RestoreActivationStep{Volume: volume.LiveName}
		if err := transition(lifecyclemutation.PhaseRollbackCopyStarted); err != nil {
			return LiveVerification{}, err
		}
		if err := service.runtime.PrepareRollback(ctx, authority, volume); err != nil {
			return LiveVerification{}, err
		}
		progress.RollbackPrepared = append(progress.RollbackPrepared, volume.LiveName)
		progress.InFlight = nil
		if err := transition(lifecyclemutation.PhaseRollbackCopySucceeded); err != nil {
			return LiveVerification{}, err
		}
	}
	if err := transition(lifecyclemutation.PhaseRollbackReady); err != nil {
		return LiveVerification{}, err
	}
	readback := &backuplifecycle.DataReadback{Method: backuplifecycle.DataReadbackMethod}
	for _, volume := range authority.VolumeDetails {
		progress.InFlight = &lifecyclemutation.RestoreActivationStep{Volume: volume.LiveName}
		if err := transition(lifecyclemutation.PhaseActivationCopyStarted); err != nil {
			return LiveVerification{}, err
		}
		if err := service.runtime.ActivateVolume(ctx, authority, volume); err != nil {
			return LiveVerification{}, err
		}
		volumeReadback, err := service.readBackVolume(ctx, authority, volume)
		if err != nil {
			return LiveVerification{}, err
		}
		readback.Volumes = append(readback.Volumes, volumeReadback)
		progress.Activated = append(progress.Activated, volume.LiveName)
		progress.InFlight = nil
		if err := transition(lifecyclemutation.PhaseActivationCopySucceeded); err != nil {
			return LiveVerification{}, err
		}
	}
	if err := transition(lifecyclemutation.PhaseActivationSucceeded); err != nil {
		return LiveVerification{}, err
	}
	if err := transition(lifecyclemutation.PhaseRuntimeStartStarted); err != nil {
		return LiveVerification{}, err
	}
	if err := service.runtime.Start(ctx, authority); err != nil {
		return LiveVerification{}, err
	}
	if err := transition(lifecyclemutation.PhaseRuntimeStartSucceeded); err != nil {
		return LiveVerification{}, err
	}
	if err := transition(lifecyclemutation.PhaseVerifyStarted); err != nil {
		return LiveVerification{}, err
	}
	verification, err := verify(ctx)
	if err != nil {
		return LiveVerification{}, err
	}
	if err := validateLiveVerification(authority, verification); err != nil {
		return LiveVerification{}, err
	}
	verification.DataReadback = readback
	if err := transition(lifecyclemutation.PhaseVerifySucceeded); err != nil {
		return LiveVerification{}, err
	}
	return verification, nil
}

// readBackVolume proves the activated live volume holds exactly the staged
// snapshot content. It runs while services are still stopped, so any
// difference is a copy fault, not application writes; a mismatch fails the
// activation and the existing rollback restores the previous live state.
func (service *Service) readBackVolume(
	ctx context.Context,
	authority Authority,
	volume Volume,
) (backuplifecycle.VolumeReadback, error) {
	staged, err := service.runtime.DigestVolume(ctx, authority, volume, true)
	if err != nil {
		return backuplifecycle.VolumeReadback{}, err
	}
	live, err := service.runtime.DigestVolume(ctx, authority, volume, false)
	if err != nil {
		return backuplifecycle.VolumeReadback{}, err
	}
	if staged.Digest == "" || staged != live {
		return backuplifecycle.VolumeReadback{}, fmt.Errorf(
			"restoreactivation: live volume %s differs from the restored snapshot content (staged %d files %s, live %d files %s)",
			volume.LiveName, staged.Files, staged.Digest, live.Files, live.Digest,
		)
	}
	live.LiveName = volume.LiveName
	return live, nil
}

func (service *Service) rollbackLocked(
	ctx context.Context,
	session *lifecyclemutation.Session,
	authority Authority,
	verify func(context.Context) (LiveVerification, error),
) (LiveVerification, error) {
	record := session.Record()
	if record.Status == lifecyclemutation.StatusRecovered {
		return LiveVerification{}, errors.New("restoreactivation: operation is already recovered")
	}
	if record.Status == lifecyclemutation.StatusSucceeded {
		return LiveVerification{}, errors.New("restoreactivation: committed activation cannot be rolled back by recovery")
	}
	state := record.RestoreActivation
	if state == nil {
		return LiveVerification{}, errors.New("restoreactivation: active journal lacks activation state")
	}
	progress := lifecyclemutation.RestoreActivationProgress{
		RollbackPrepared: append([]string(nil), state.RollbackPrepared...),
		Activated:        append([]string(nil), state.Activated...),
		InFlight:         state.InFlight,
	}
	phase := record.Phase
	transition := func(next string) error {
		if err := session.TransitionRestoreActivation(phase, next, progress); err != nil {
			return err
		}
		phase = next
		return nil
	}
	if !rollbackPhase(phase) {
		if phase == lifecyclemutation.PhaseActivationCopyStarted &&
			state.InFlight != nil {
			progress.Activated = append(
				progress.Activated, state.InFlight.Volume,
			)
		}
		progress.InFlight = nil
		if err := transition(lifecyclemutation.PhaseRollbackStarted); err != nil {
			return LiveVerification{}, err
		}
	}
	// Activation may have started the services before verification failed.
	// Stop again before replacing any live bytes, including after a process
	// restart during rollback. The persisted phase remains resumable on error.
	if phase == lifecyclemutation.PhaseRollbackStarted || phase == lifecyclemutation.PhaseRollbackVolumeStarted || phase == lifecyclemutation.PhaseRollbackVolumeSucceeded {
		if err := service.runtime.Stop(ctx, authority); err != nil {
			return LiveVerification{}, fmt.Errorf("restoreactivation: quiesce before rollback: %w", err)
		}
	}
	byName := make(map[string]Volume, len(authority.VolumeDetails))
	for _, volume := range authority.VolumeDetails {
		byName[volume.LiveName] = volume
	}
	for len(progress.Activated) > 0 {
		name := progress.Activated[len(progress.Activated)-1]
		volume, exists := byName[name]
		if !exists {
			return LiveVerification{}, errors.New("restoreactivation: journal contains a foreign active volume")
		}
		if phase != lifecyclemutation.PhaseRollbackVolumeStarted {
			progress.InFlight = &lifecyclemutation.RestoreActivationStep{Volume: name}
			if err := transition(lifecyclemutation.PhaseRollbackVolumeStarted); err != nil {
				return LiveVerification{}, err
			}
		} else if progress.InFlight == nil || progress.InFlight.Volume != name {
			return LiveVerification{}, errors.New("restoreactivation: in-flight rollback volume differs from journal tail")
		}
		if err := service.runtime.RestoreVolume(ctx, authority, volume); err != nil {
			return LiveVerification{}, err
		}
		progress.Activated = progress.Activated[:len(progress.Activated)-1]
		progress.InFlight = nil
		if err := transition(lifecyclemutation.PhaseRollbackVolumeSucceeded); err != nil {
			return LiveVerification{}, err
		}
	}
	if phase == lifecyclemutation.PhaseRollbackStarted || phase == lifecyclemutation.PhaseRollbackVolumeSucceeded {
		if err := transition(lifecyclemutation.PhaseRollbackRuntimeStarted); err != nil {
			return LiveVerification{}, err
		}
	}
	if phase == lifecyclemutation.PhaseRollbackRuntimeStarted {
		if err := service.runtime.Start(ctx, authority); err != nil {
			return LiveVerification{}, err
		}
		if err := transition(lifecyclemutation.PhaseRollbackRuntimeSucceeded); err != nil {
			return LiveVerification{}, err
		}
	}
	if phase == lifecyclemutation.PhaseRollbackRuntimeSucceeded {
		if err := transition(lifecyclemutation.PhaseRollbackActivationVerifyStarted); err != nil {
			return LiveVerification{}, err
		}
	}
	verification, err := verify(ctx)
	if err != nil {
		return LiveVerification{}, err
	}
	if err := validateLiveVerification(authority, verification); err != nil {
		return LiveVerification{}, err
	}
	if phase == lifecyclemutation.PhaseRollbackActivationVerifyStarted {
		if err := transition(lifecyclemutation.PhaseRollbackActivationVerifyDone); err != nil {
			return LiveVerification{}, err
		}
	}
	if phase == lifecyclemutation.PhaseRollbackActivationVerifyDone {
		if err := transition(lifecyclemutation.PhaseRollbackSucceeded); err != nil {
			return LiveVerification{}, err
		}
	}
	return verification, nil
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

func signResult(
	workspace string,
	authority Authority,
	safetySnapshotID, status string,
	verification LiveVerification,
) (Result, error) {
	result := Result{
		APIVersion: ResultAPIVersion, OperationID: authority.OperationID,
		RestoreResultID:  authority.RestoreResultID,
		SafetySnapshotID: safetySnapshotID, PlanHash: authority.PlanHash,
		ManagedVolumeSetHash: authority.ManagedVolumeSetHash,
		Status:               status, Verification: verification,
	}
	canonical, err := canonicalUnsignedResult(result)
	if err != nil {
		return Result{}, err
	}
	sign := localevidence.SignOwnerRestoreActivation
	if lifecyclemutation.IsTransferActivationOperation(result.OperationID) {
		sign = localevidence.SignTransferActivation
	}
	result.Signature, err = sign(workspace, canonical)
	if err != nil {
		return Result{}, err
	}
	return result, nil
}

func canonicalUnsignedResult(result Result) ([]byte, error) {
	result.Signature = localevidence.OwnerRestoreActivationSignature{}
	return json.Marshal(result)
}

func VerifyResult(workspace string, result Result) error {
	if result.APIVersion != ResultAPIVersion ||
		!activationOperationPattern.MatchString(result.OperationID) ||
		result.RestoreResultID == "" || result.SafetySnapshotID == "" ||
		result.PlanHash == "" || result.ManagedVolumeSetHash == "" ||
		(result.Status != "activated" && result.Status != "recovered") {
		return errors.New("restoreactivation: result is incomplete")
	}
	if result.Verification.OwnerRef != result.Signature.OwnerRef ||
		result.Verification.PlanHash != result.PlanHash ||
		!result.Verification.ServicesVerified {
		return errors.New("restoreactivation: result verification differs from its signed authority")
	}
	canonical, err := canonicalUnsignedResult(result)
	if err != nil {
		return err
	}
	if lifecyclemutation.IsTransferActivationOperation(result.OperationID) {
		return localevidence.VerifyTransferActivation(workspace, canonical, result.Signature)
	}
	return localevidence.VerifyOwnerRestoreActivation(
		workspace, canonical, result.Signature,
	)
}

func bindResultAuthority(result Result, authority Authority, safetySnapshotID, status string) error {
	if result.OperationID != authority.OperationID || result.RestoreResultID != authority.RestoreResultID ||
		result.SafetySnapshotID != safetySnapshotID || result.PlanHash != authority.PlanHash ||
		result.ManagedVolumeSetHash != authority.ManagedVolumeSetHash || result.Status != status ||
		result.Signature.OwnerRef != authority.OwnerRef {
		return errors.New("restoreactivation: persisted result differs from the terminal journal authority")
	}
	return nil
}

// A finalizer can commit only part of a multi-application operation before
// failing. Its retry must carry the original signed evidence, including the
// original verification timestamp, so those committed transitions remain valid.
func resultForFinalization(workspace string, authority Authority, safetySnapshotID, status string, verification LiveVerification) (Result, error) {
	result, err := ReadResult(workspace, authority.OperationID)
	if errors.Is(err, errResultNotFound) {
		return signResult(workspace, authority, safetySnapshotID, status, verification)
	}
	if err != nil {
		return Result{}, err
	}
	if err := bindResultAuthority(result, authority, safetySnapshotID, status); err != nil {
		return Result{}, err
	}
	return result, nil
}

// ReadResult reads the canonical persisted result and verifies its local Owner signature.
// Callers must additionally bind it to their current Plan and operation evidence.
func ReadResult(workspace, operationID string) (Result, error) {
	if !activationOperationPattern.MatchString(operationID) {
		return Result{}, errors.New("restoreactivation: result operation ID is invalid")
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = transaction.Close() }()
	name := filepath.ToSlash(filepath.Join(resultRoot, operationID+".json"))
	exists, _, err := transaction.Exists(name)
	if err != nil {
		return Result{}, err
	}
	if !exists {
		return Result{}, errResultNotFound
	}
	raw, info, err := transaction.ReadStable(name)
	if err != nil {
		return Result{}, fmt.Errorf("restoreactivation: read persisted result: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Result{}, errors.New("restoreactivation: persisted result is not a regular file")
	}
	var result Result
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return Result{}, fmt.Errorf("restoreactivation: decode terminal result: %w", err)
	}
	canonical, err := json.MarshalIndent(result, "", "  ")
	if err != nil || !bytes.Equal(raw, canonical) {
		return Result{}, errors.New("restoreactivation: terminal result is not canonical")
	}
	if result.OperationID != operationID {
		return Result{}, errors.New("restoreactivation: terminal result operation differs from request")
	}
	if err := VerifyResult(workspace, result); err != nil {
		return Result{}, err
	}
	return result, nil
}

func persistResult(workspace string, result Result) error {
	if err := VerifyResult(workspace, result); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	if err := transaction.MkdirAll(resultEvidenceRoot, 0o700); err != nil {
		_ = transaction.Close()
		return err
	}
	evidenceRef, _, err := ResultEvidence(workspace, result)
	if err != nil {
		_ = transaction.Close()
		return err
	}
	if err := transaction.WriteFileExclusive(evidenceRef, encoded, 0o600); err != nil {
		existing, info, readErr := transaction.ReadStable(evidenceRef)
		if readErr != nil || !info.Mode().IsRegular() || !bytes.Equal(existing, encoded) {
			_ = transaction.Close()
			return fmt.Errorf("restoreactivation: persist content-addressed result: %w", err)
		}
	}
	if err := transaction.Close(); err != nil {
		return err
	}
	view, err := root.View(".")
	if err != nil {
		return err
	}
	name := filepath.ToSlash(filepath.Join(resultRoot, result.OperationID+".json"))
	_, err = view.WriteAtomic0600(name, encoded)
	return err
}

// ResultEvidence returns the immutable owner-custody location and digest of
// the exact signed activation result bytes persisted by the service.
func ResultEvidence(workspace string, result Result) (string, string, error) {
	if err := VerifyResult(workspace, result); err != nil {
		return "", "", err
	}
	encoded, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", "", err
	}
	digest := sha256.Sum256(encoded)
	digestText := "sha256:" + hex.EncodeToString(digest[:])
	ref := filepath.ToSlash(filepath.Join(
		resultEvidenceRoot, strings.TrimPrefix(digestText, "sha256:")+".json",
	))
	return ref, digestText, nil
}

func cleanupRollbackVolumes(ctx context.Context, runtime Runtime, authority Authority) error {
	var result error
	for _, volume := range authority.VolumeDetails {
		if err := runtime.CleanupRollback(ctx, authority, volume); err != nil {
			result = errors.Join(result, fmt.Errorf("cleanup rollback volume %q: %w", volume.RollbackName, err))
		}
	}
	return result
}

// removeActivatedStaging deletes the staged restore tree once its data is the
// live state, so repeated restores do not grow the staging volume. It runs
// only after an activation committed, never after a rollback: a recovered
// activation keeps its staging for another attempt. The activation already
// succeeded, so a failed removal leaves the tree behind rather than turning
// the restore into a failure.
func removeActivatedStaging(ctx context.Context, runtime Runtime, authority Authority) {
	remover, ok := runtime.(StagedRestoreRemover)
	if !ok {
		return
	}
	_ = remover.RemoveStagedRestore(ctx, RuntimeRecoveryGraph{
		OperationID: authority.OperationID, PlanHash: authority.PlanHash,
		ComposeProject: authority.ComposeProject, StagingVolume: authority.StagingVolume,
		KopiaHelperImage: authority.KopiaHelperImage,
	}, authority.StagingPath)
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
