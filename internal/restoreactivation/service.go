package restoreactivation

import (
	"context"
	"errors"
	"time"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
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
