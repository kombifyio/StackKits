package applicationlifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
)

const (
	SetupCheckpointAPIVersion = "stackkit.setup-checkpoint/v1"
	setupCheckpointDir        = ".stackkit/lifecycle/setup-checkpoints"

	// DefaultSetupCheckpointTimeout bounds one checkpointed setup operation
	// when the caller does not specify a narrower budget.
	DefaultSetupCheckpointTimeout = 3 * time.Minute

	setupCheckpointPostTimeoutReadback = 15 * time.Second
)

// SetupCheckpointPhase tracks the durable state of a checkpointed setup or
// invitation operation across interruptions and retries.
type SetupCheckpointPhase string

const (
	CheckpointPending           SetupCheckpointPhase = "pending"
	CheckpointDispatched        SetupCheckpointPhase = "dispatched"
	CheckpointExpiredInvitation SetupCheckpointPhase = "expired-invitation"
	CheckpointInvalidatingPrior SetupCheckpointPhase = "invalidating-prior"
	CheckpointPriorInvalidated  SetupCheckpointPhase = "prior-invalidated"
	CheckpointCompleted         SetupCheckpointPhase = "completed"
	CheckpointRecoveryRequired  SetupCheckpointPhase = "recovery-required"
)

// RemoteStateKind classifies readback from the target service before or after
// a checkpointed mutation.
type RemoteStateKind string

const (
	RemoteStateAbsent            RemoteStateKind = "absent"
	RemoteStatePresent           RemoteStateKind = "present"
	RemoteStateExpiredInvitation RemoteStateKind = "expired-invitation"
	RemoteStateAmbiguous         RemoteStateKind = "ambiguous"
)

var (
	// ErrManualRecoveryRequired indicates an ambiguous or unconfirmed remote
	// effect that must fail closed until an operator inspects and recovers it.
	ErrManualRecoveryRequired = errors.New("applicationlifecycle: ambiguous setup effect requires manual recovery")
	// ErrExpiredInvitationApprovalRequired refuses reissuing an expired
	// invitation until the owner explicitly approves the reissue.
	ErrExpiredInvitationApprovalRequired = errors.New("applicationlifecycle: expired invitation reissue requires explicit approval and prior invalidation")
	// ErrPriorInvitationInvalidationRequired refuses reissuing an expired
	// invitation when the prior invitation cannot be invalidated first.
	ErrPriorInvitationInvalidationRequired = errors.New("applicationlifecycle: prior expired invitation must be invalidated before reissuing")
	// ErrSetupMutationRejected identifies a definitive service rejection that
	// proves no mutation was accepted. An absent readback then permits retry.
	ErrSetupMutationRejected = errors.New("applicationlifecycle: service rejected setup mutation before acceptance")
)

// SetupOperationScope uniquely identifies one checkpointed setup operation so
// retries and resumes reconcile the exact same remote target and grant.
type SetupOperationScope struct {
	PlanHash    string `json:"planHash,omitempty"`
	SiteRef     string `json:"siteRef,omitempty"`
	NodeRef     string `json:"nodeRef,omitempty"`
	WorkloadRef string `json:"workloadRef,omitempty"`
	ActionRef   string `json:"actionRef"`
	TargetRef   string `json:"targetRef,omitempty"`
	SubjectKey  string `json:"subjectKey,omitempty"`
}

// Validate checks that the scope carries a concrete action and target identity.
func (s SetupOperationScope) Validate() error {
	for _, field := range []string{s.PlanHash, s.SiteRef, s.NodeRef, s.WorkloadRef, s.ActionRef, s.TargetRef, s.SubjectKey} {
		if strings.ContainsAny(field, "\x00\r\n") {
			return errors.New("setup checkpoint scope contains invalid control characters")
		}
	}
	if strings.TrimSpace(s.ActionRef) == "" {
		return errors.New("setup checkpoint scope requires actionRef")
	}
	if strings.TrimSpace(s.WorkloadRef) == "" && strings.TrimSpace(s.TargetRef) == "" && strings.TrimSpace(s.SubjectKey) == "" {
		return errors.New("setup checkpoint scope requires workloadRef, targetRef, or subjectKey")
	}
	return nil
}

// ScopeDigest returns the canonical SHA-256 identity of this operation scope.
func (s SetupOperationScope) ScopeDigest() string {
	normalized := SetupOperationScope{
		PlanHash:    strings.TrimSpace(s.PlanHash),
		SiteRef:     strings.TrimSpace(s.SiteRef),
		NodeRef:     strings.TrimSpace(s.NodeRef),
		WorkloadRef: strings.TrimSpace(s.WorkloadRef),
		ActionRef:   strings.TrimSpace(s.ActionRef),
		TargetRef:   strings.TrimSpace(s.TargetRef),
		SubjectKey:  strings.TrimSpace(s.SubjectKey),
	}
	raw, _ := json.Marshal(normalized)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// SetupCheckpoint is the durable, digest-verified state for one scoped setup
// or invitation operation.
type SetupCheckpoint struct {
	APIVersion              string               `json:"apiVersion"`
	OperationID             string               `json:"operationId"`
	Scope                   SetupOperationScope  `json:"scope"`
	ScopeDigest             string               `json:"scopeDigest"`
	Phase                   SetupCheckpointPhase `json:"phase"`
	Attempt                 uint64               `json:"attempt"`
	TimeoutSeconds          int64                `json:"timeoutSeconds"`
	StartedAt               time.Time            `json:"startedAt"`
	UpdatedAt               time.Time            `json:"updatedAt"`
	DeadlineAt              time.Time            `json:"deadlineAt,omitempty"`
	CompletedAt             time.Time            `json:"completedAt,omitempty"`
	AccountRef              string               `json:"accountRef,omitempty"`
	GrantDigest             string               `json:"grantDigest,omitempty"`
	InvitationID            string               `json:"invitationId,omitempty"`
	PriorInvitationID       string               `json:"priorInvitationId,omitempty"`
	InvalidatedInvitationID string               `json:"invalidatedInvitationId,omitempty"`
	ReissueApproved         bool                 `json:"reissueApproved,omitempty"`
	ReissueApproverRef      string               `json:"reissueApproverRef,omitempty"`
	ReconciledFromRemote    bool                 `json:"reconciledFromRemote,omitempty"`
	ManualRecoveryRequired  bool                 `json:"manualRecoveryRequired,omitempty"`
	RecoveryRef             string               `json:"recoveryRef,omitempty"`
	LastError               string               `json:"lastError,omitempty"`
	CheckpointDigest        string               `json:"checkpointDigest"`
}

// RemoteSetupObservation is the secret-free readback result from the target
// service.
type RemoteSetupObservation struct {
	Kind         RemoteStateKind
	AccountRef   string
	GrantDigest  string
	InvitationID string
	// InvalidatedInvitationID identifies a verified retirement when Kind is
	// absent. It must match the existing invalidation intent to resume it.
	InvalidatedInvitationID string
	ExpiresAt               time.Time
	Detail                  string
}

// RemoteMutationResult is the secret-free result reported by a remote setup or
// invitation mutation.
type RemoteMutationResult struct {
	AccountRef   string
	GrantDigest  string
	InvitationID string
	ExpiresAt    time.Time
}

// ExpiredInvitationReissueApproval records explicit owner approval to reissue
// an expired invitation after invalidating the prior invitation.
type ExpiredInvitationReissueApproval struct {
	Approved                  bool
	ExpectedPriorInvitationID string
	ApproverRef               string
	Reason                    string
}

// CheckpointedSetupRequest configures one checkpointed setup or invitation
// reconciliation run.
type CheckpointedSetupRequest struct {
	Scope           SetupOperationScope
	OperationID     string
	Timeout         time.Duration
	ReissueApproval *ExpiredInvitationReissueApproval
	Observe         func(ctx context.Context) (RemoteSetupObservation, error)
	Invalidate      func(ctx context.Context, priorInvitationID string) error
	Mutate          func(ctx context.Context) (RemoteMutationResult, error)
	// ReplaceActiveInvitation explicitly refreshes a still-valid invitation.
	// An interrupted dispatch is always reconciled before any refresh.
	ReplaceActiveInvitation bool
	// IdempotentInvalidation allows retrying invalidation for the same ID when
	// the service treats an already retired invitation as success.
	IdempotentInvalidation bool
	// RetryableCreate marks operations whose failed create leaves no usable
	// remote grant when readback confirms absence (for example household
	// passkey links that cannot register a passkey unless listed locally).
	// Failed creates remain retryable instead of entering permanent manual
	// recovery, and a previously stranded recovery-required checkpoint can be
	// re-observed and retried once observation confirms clean state.
	RetryableCreate bool
	// ConfirmManualRecovery records explicit operator confirmation after
	// inspecting and resolving an ambiguous remote effect. It re-observes the
	// target first, stays fail-closed if state is still ambiguous, reconciles
	// without duplicating if the target converged, and retries only on absence.
	ConfirmManualRecovery bool
	Now                   func() time.Time
}

// CheckpointedSetupResult reports the reconciled checkpoint and whether a
// remote mutation was performed on this call.
type CheckpointedSetupResult struct {
	Checkpoint           SetupCheckpoint
	Observation          RemoteSetupObservation
	Mutated              bool
	InvalidatedPrior     bool
	ReconciledFromRemote bool
}

// ReconcileCheckpointedSetup runs a setup or invitation operation with scoped
// identity, bounded timeout, readback-before-mutation, idempotent retry,
// fail-closed manual recovery on ambiguous effects, and explicit approval plus
// prior invalidation before reissuing an expired invitation.
func (store Store) ReconcileCheckpointedSetup(ctx context.Context, req CheckpointedSetupRequest) (CheckpointedSetupResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := req.Scope.Validate(); err != nil {
		return CheckpointedSetupResult{}, err
	}
	if req.Observe == nil {
		return CheckpointedSetupResult{}, errors.New("checkpointed setup requires a readback Observe function")
	}
	if req.Mutate == nil {
		return CheckpointedSetupResult{}, errors.New("checkpointed setup requires a Mutate function")
	}
	if req.Timeout < 0 {
		return CheckpointedSetupResult{}, errors.New("checkpointed setup timeout must be positive")
	}
	timeout := req.Timeout
	if timeout == 0 {
		timeout = DefaultSetupCheckpointTimeout
	}
	nowFn := req.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := func() time.Time { return nowFn().UTC() }

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	root, release, err := store.lockSetupCheckpoint(req.Scope)
	if err != nil {
		return CheckpointedSetupResult{}, err
	}
	defer release()
	save := func(checkpoint SetupCheckpoint) (SetupCheckpoint, error) {
		return saveSetupCheckpoint(root, checkpoint)
	}

	scopeDigest := req.Scope.ScopeDigest()
	checkpoint, exists, err := store.LoadSetupCheckpoint(req.Scope)
	if err != nil {
		return CheckpointedSetupResult{}, err
	}
	recoveringManual := exists && (checkpoint.Phase == CheckpointRecoveryRequired || checkpoint.ManualRecoveryRequired)
	if recoveringManual && !req.RetryableCreate && !req.ConfirmManualRecovery {
		return CheckpointedSetupResult{Checkpoint: checkpoint}, fmt.Errorf("%w: %s (recoveryRef=%s)", ErrManualRecoveryRequired, checkpoint.LastError, checkpoint.RecoveryRef)
	}

	if !exists {
		opID := strings.TrimSpace(req.OperationID)
		if opID == "" {
			opID, err = NewOperationID("stackkit.setup")
			if err != nil {
				return CheckpointedSetupResult{}, err
			}
		} else if !operationIDPattern.MatchString(opID) {
			return CheckpointedSetupResult{}, errors.New("setup checkpoint operation ID is invalid")
		}
		ts := now()
		checkpoint = SetupCheckpoint{
			APIVersion:     SetupCheckpointAPIVersion,
			OperationID:    opID,
			Scope:          req.Scope,
			ScopeDigest:    scopeDigest,
			Phase:          CheckpointPending,
			TimeoutSeconds: int64(timeout.Seconds()),
			StartedAt:      ts,
			UpdatedAt:      ts,
			DeadlineAt:     ts.Add(timeout),
		}
		if checkpoint, err = save(checkpoint); err != nil {
			return CheckpointedSetupResult{}, err
		}
	} else {
		checkpoint.TimeoutSeconds = int64(timeout.Seconds())
		checkpoint.DeadlineAt = now().Add(timeout)
	}

	markManualRecovery := func(checkpoint SetupCheckpoint, detail string, cause error) (CheckpointedSetupResult, error) {
		ts := now()
		checkpoint.Phase = CheckpointRecoveryRequired
		checkpoint.ManualRecoveryRequired = true
		if checkpoint.RecoveryRef == "" {
			checkpoint.RecoveryRef = "urn:stackkit:setup-recovery:" + checkpoint.OperationID
		}
		checkpoint.LastError = strings.TrimSpace(detail)
		checkpoint.UpdatedAt = ts
		saved, saveErr := save(checkpoint)
		if saveErr == nil {
			checkpoint = saved
		}
		combined := errors.Join(ErrManualRecoveryRequired, cause, saveErr)
		return CheckpointedSetupResult{Checkpoint: checkpoint}, fmt.Errorf("%s (recoveryRef=%s): %w", checkpoint.LastError, checkpoint.RecoveryRef, combined)
	}

	observeCtx, cancelObserve := context.WithTimeout(ctx, timeout)
	obs, obsErr := req.Observe(observeCtx)
	cancelObserve()
	if obsErr != nil {
		if recoveringManual {
			return CheckpointedSetupResult{Checkpoint: checkpoint}, fmt.Errorf("%w: observe remote setup state: %v (recoveryRef=%s)", ErrManualRecoveryRequired, obsErr, checkpoint.RecoveryRef)
		}
		if (checkpoint.Phase == CheckpointDispatched && !req.RetryableCreate) ||
			checkpoint.Phase == CheckpointInvalidatingPrior && !req.IdempotentInvalidation {
			return markManualRecovery(checkpoint, "remote readback failed after prior dispatch; manual recovery required", obsErr)
		}
		return CheckpointedSetupResult{Checkpoint: checkpoint}, fmt.Errorf("observe remote setup state: %w", obsErr)
	}

	if err := validateRemoteObservationAgainstCheckpoint(checkpoint, obs); err != nil {
		return markManualRecovery(checkpoint, err.Error(), err)
	}

	if recoveringManual && obs.Kind != RemoteStateAmbiguous {
		switch obs.Kind {
		case RemoteStatePresent:
			checkpoint.ManualRecoveryRequired = false
			checkpoint.RecoveryRef = ""
			checkpoint.LastError = ""
			if req.ReplaceActiveInvitation && obs.InvitationID != "" {
				checkpoint.Phase = CheckpointCompleted
			}
		case RemoteStateExpiredInvitation:
			checkpoint.ManualRecoveryRequired = false
			checkpoint.RecoveryRef = ""
			checkpoint.LastError = ""
			checkpoint.Phase = CheckpointExpiredInvitation
		case RemoteStateAbsent:
			if checkpoint.InvalidatedInvitationID != "" ||
				(obs.InvalidatedInvitationID != "" && (checkpoint.PriorInvitationID == "" || obs.InvalidatedInvitationID == checkpoint.PriorInvitationID)) {
				checkpoint.InvalidatedInvitationID = firstNonEmptyString(checkpoint.InvalidatedInvitationID, obs.InvalidatedInvitationID)
				checkpoint.Phase = CheckpointPriorInvalidated
			} else if checkpoint.PriorInvitationID != "" && !req.ConfirmManualRecovery {
				return markManualRecovery(checkpoint, "the prior expired invitation disappeared without confirmed invalidation", ErrPriorInvitationInvalidationRequired)
			} else {
				checkpoint.PriorInvitationID = ""
				checkpoint.Phase = CheckpointPending
			}
			checkpoint.ManualRecoveryRequired = false
			checkpoint.RecoveryRef = ""
			checkpoint.LastError = ""
		}
	}

	replaceActive := req.ReplaceActiveInvitation && obs.Kind == RemoteStatePresent && obs.InvitationID != "" &&
		(checkpoint.Phase == CheckpointCompleted || checkpoint.Phase == CheckpointPending ||
			checkpoint.Phase == CheckpointInvalidatingPrior && req.IdempotentInvalidation)
	kind := obs.Kind
	if replaceActive {
		kind = RemoteStateExpiredInvitation
	}
	switch kind {
	case RemoteStateAmbiguous:
		detail := strings.TrimSpace(obs.Detail)
		if detail == "" {
			detail = "remote state is ambiguous; refusing to duplicate account or grant"
		}
		return markManualRecovery(checkpoint, detail, nil)

	case RemoteStatePresent:
		if checkpoint.Phase == CheckpointInvalidatingPrior {
			return markManualRecovery(checkpoint, "prior invitation invalidation was not confirmed", nil)
		}
		// If we already dispatched (interrupted before final checkpoint) or
		// already completed, observing valid remote state reconciles idempotently
		// without duplicating the account or grant.
		reconciled := checkpoint.Phase != CheckpointCompleted
		ts := now()
		checkpoint.Phase = CheckpointCompleted
		checkpoint.AccountRef = firstNonEmptyString(obs.AccountRef, checkpoint.AccountRef)
		checkpoint.GrantDigest = firstNonEmptyString(obs.GrantDigest, checkpoint.GrantDigest)
		checkpoint.InvitationID = firstNonEmptyString(obs.InvitationID, checkpoint.InvitationID)
		checkpoint.ReconciledFromRemote = checkpoint.ReconciledFromRemote || reconciled
		checkpoint.LastError = ""
		checkpoint.UpdatedAt = ts
		if checkpoint.CompletedAt.IsZero() {
			checkpoint.CompletedAt = ts
		}
		saved, saveErr := save(checkpoint)
		if saveErr != nil {
			return CheckpointedSetupResult{Checkpoint: checkpoint, Observation: obs}, saveErr
		}
		return CheckpointedSetupResult{
			Checkpoint:           saved,
			Observation:          obs,
			Mutated:              false,
			ReconciledFromRemote: reconciled,
		}, nil

	case RemoteStateExpiredInvitation:
		priorID := firstNonEmptyString(obs.InvitationID, checkpoint.InvitationID, checkpoint.PriorInvitationID)
		if !replaceActive && (req.ReissueApproval == nil || !req.ReissueApproval.Approved) {
			if checkpoint.Phase != CheckpointPending && checkpoint.Phase != CheckpointExpiredInvitation {
				return CheckpointedSetupResult{Checkpoint: checkpoint, Observation: obs}, fmt.Errorf("%w (priorInvitationId=%s)", ErrExpiredInvitationApprovalRequired, priorID)
			}
			ts := now()
			checkpoint.Phase = CheckpointExpiredInvitation
			checkpoint.PriorInvitationID = priorID
			checkpoint.AccountRef = firstNonEmptyString(obs.AccountRef, checkpoint.AccountRef)
			checkpoint.GrantDigest = firstNonEmptyString(obs.GrantDigest, checkpoint.GrantDigest)
			checkpoint.LastError = "prior invitation expired; explicit approval and prior invalidation required before reissuing"
			checkpoint.UpdatedAt = ts
			saved, saveErr := save(checkpoint)
			return CheckpointedSetupResult{Checkpoint: saved, Observation: obs}, errors.Join(fmt.Errorf("%w (priorInvitationId=%s)", ErrExpiredInvitationApprovalRequired, priorID), saveErr)
		}
		if checkpoint.Phase == CheckpointDispatched ||
			checkpoint.Phase == CheckpointInvalidatingPrior && (!req.IdempotentInvalidation || checkpoint.PriorInvitationID != priorID) {
			return markManualRecovery(checkpoint, "an earlier dispatch or invalidation remains unconfirmed", nil)
		}
		if req.ReissueApproval != nil && req.ReissueApproval.ExpectedPriorInvitationID != "" &&
			strings.TrimSpace(req.ReissueApproval.ExpectedPriorInvitationID) != priorID {
			return markManualRecovery(checkpoint, fmt.Sprintf("expired invitation identity mismatch: expected %q, observed %q", req.ReissueApproval.ExpectedPriorInvitationID, priorID), nil)
		}
		if priorID == "" || req.Invalidate == nil {
			return markManualRecovery(checkpoint, "cannot reissue expired invitation without prior invitation ID and invalidation handler", ErrPriorInvitationInvalidationRequired)
		}

		// Persist invalidation intent, invalidate prior invitation first, then
		// persist confirmed invalidation before issuing the replacement.
		ts := now()
		checkpoint.Phase = CheckpointInvalidatingPrior
		checkpoint.PriorInvitationID = priorID
		checkpoint.ReissueApproved = !replaceActive
		if checkpoint.ReissueApproved {
			checkpoint.ReissueApproverRef = strings.TrimSpace(req.ReissueApproval.ApproverRef)
		}
		checkpoint.UpdatedAt = ts
		if checkpoint, err = save(checkpoint); err != nil {
			return CheckpointedSetupResult{Checkpoint: checkpoint}, err
		}
		invCtx, cancelInv := context.WithTimeout(ctx, timeout)
		invErr := req.Invalidate(invCtx, priorID)
		cancelInv()
		if invErr != nil {
			if req.IdempotentInvalidation {
				return CheckpointedSetupResult{Checkpoint: checkpoint, Observation: obs}, errors.Join(ErrPriorInvitationInvalidationRequired, invErr)
			}
			return markManualRecovery(checkpoint, "prior expired invitation invalidation failed; refusing reissue", errors.Join(ErrPriorInvitationInvalidationRequired, invErr))
		}
		ts = now()
		checkpoint.Phase = CheckpointPriorInvalidated
		checkpoint.InvalidatedInvitationID = priorID
		checkpoint.LastError = ""
		checkpoint.UpdatedAt = ts
		if checkpoint, err = save(checkpoint); err != nil {
			return CheckpointedSetupResult{Checkpoint: checkpoint}, err
		}
		return dispatchAndVerifySetupCheckpoint(ctx, req, checkpoint, timeout, now, true, save, markManualRecovery)

	case RemoteStateAbsent:
		// If a prior non-idempotent dispatch was already recorded (or setup had
		// already completed), observing Absent is an uncertain/ambiguous effect:
		// a delayed write may still commit or remote state vanished unexpectedly.
		if checkpoint.Phase == CheckpointExpiredInvitation {
			return markManualRecovery(checkpoint, "the prior expired invitation disappeared without confirmed invalidation", ErrPriorInvitationInvalidationRequired)
		}
		if checkpoint.Phase == CheckpointDispatched {
			if req.RetryableCreate {
				invalidatedPrior := checkpoint.InvalidatedInvitationID != ""
				if !invalidatedPrior && obs.InvalidatedInvitationID != "" &&
					(checkpoint.PriorInvitationID == "" || obs.InvalidatedInvitationID == checkpoint.PriorInvitationID) {
					checkpoint.InvalidatedInvitationID = obs.InvalidatedInvitationID
					invalidatedPrior = true
				}
				checkpoint.Phase = CheckpointPending
				if invalidatedPrior {
					checkpoint.Phase = CheckpointPriorInvalidated
				}
				return dispatchAndVerifySetupCheckpoint(ctx, req, checkpoint, timeout, now, invalidatedPrior, save, markManualRecovery)
			}
			return markManualRecovery(checkpoint, "prior setup dispatch outcome is uncertain (remote state is absent after dispatch); manual recovery required before retrying", nil)
		}
		if checkpoint.Phase == CheckpointCompleted {
			return markManualRecovery(checkpoint, "previously completed setup target is unexpectedly absent; manual recovery required", nil)
		}
		if checkpoint.Phase == CheckpointInvalidatingPrior {
			if obs.InvalidatedInvitationID == "" || obs.InvalidatedInvitationID != checkpoint.PriorInvitationID {
				return markManualRecovery(checkpoint, "prior invitation invalidation was interrupted in an uncertain state; manual recovery required", nil)
			}
			checkpoint.Phase = CheckpointPriorInvalidated
			checkpoint.InvalidatedInvitationID = obs.InvalidatedInvitationID
			checkpoint.UpdatedAt = now()
			if checkpoint, err = save(checkpoint); err != nil {
				return CheckpointedSetupResult{Checkpoint: checkpoint}, err
			}
		}
		return dispatchAndVerifySetupCheckpoint(ctx, req, checkpoint, timeout, now, checkpoint.Phase == CheckpointPriorInvalidated, save, markManualRecovery)

	default:
		return markManualRecovery(checkpoint, fmt.Sprintf("unsupported remote observation state %q", obs.Kind), nil)
	}
}

func dispatchAndVerifySetupCheckpoint(
	ctx context.Context,
	req CheckpointedSetupRequest,
	checkpoint SetupCheckpoint,
	timeout time.Duration,
	now func() time.Time,
	invalidatedPrior bool,
	save func(SetupCheckpoint) (SetupCheckpoint, error),
	markManualRecovery func(SetupCheckpoint, string, error) (CheckpointedSetupResult, error),
) (CheckpointedSetupResult, error) {
	if err := ctx.Err(); err != nil {
		return CheckpointedSetupResult{Checkpoint: checkpoint}, err
	}
	ts := now()
	checkpoint.Phase = CheckpointDispatched
	checkpoint.Attempt++
	checkpoint.UpdatedAt = ts
	checkpoint.DeadlineAt = ts.Add(timeout)
	checkpoint.LastError = ""
	var err error
	if checkpoint, err = save(checkpoint); err != nil {
		return CheckpointedSetupResult{Checkpoint: checkpoint}, err
	}

	mutateCtx, cancelMutate := context.WithTimeout(ctx, timeout)
	mutated, mutateErr := req.Mutate(mutateCtx)
	cancelMutate()
	if mutateErr != nil {
		// Mutation returned an error (for example a timeout after the server
		// committed). Observe remote state before deciding whether it reconciled
		// or requires manual recovery.
		readbackTimeout := timeout
		if readbackTimeout > setupCheckpointPostTimeoutReadback {
			readbackTimeout = setupCheckpointPostTimeoutReadback
		}
		readbackBase := ctx
		if readbackBase.Err() != nil {
			readbackBase = context.WithoutCancel(ctx)
		}
		rbCtx, cancelRB := context.WithTimeout(readbackBase, readbackTimeout)
		rbObs, rbErr := req.Observe(rbCtx)
		cancelRB()
		if rbErr == nil && rbObs.Kind == RemoteStatePresent && validateRemoteObservationAgainstCheckpoint(checkpoint, rbObs) == nil {
			finishTime := now()
			checkpoint.Phase = CheckpointCompleted
			checkpoint.AccountRef = firstNonEmptyString(rbObs.AccountRef, checkpoint.AccountRef)
			checkpoint.GrantDigest = firstNonEmptyString(rbObs.GrantDigest, checkpoint.GrantDigest)
			checkpoint.InvitationID = firstNonEmptyString(rbObs.InvitationID, checkpoint.InvitationID)
			checkpoint.ReconciledFromRemote = true
			checkpoint.UpdatedAt = finishTime
			checkpoint.CompletedAt = finishTime
			checkpoint.LastError = ""
			saved, saveErr := save(checkpoint)
			if saveErr != nil {
				return CheckpointedSetupResult{Checkpoint: checkpoint, Observation: rbObs, Mutated: true, InvalidatedPrior: invalidatedPrior}, saveErr
			}
			return CheckpointedSetupResult{
				Checkpoint:           saved,
				Observation:          rbObs,
				Mutated:              true,
				InvalidatedPrior:     invalidatedPrior,
				ReconciledFromRemote: true,
			}, nil
		}
		if (errors.Is(mutateErr, ErrSetupMutationRejected) || req.RetryableCreate) && rbErr == nil && rbObs.Kind == RemoteStateAbsent {
			checkpoint.Phase = CheckpointPending
			if invalidatedPrior {
				checkpoint.Phase = CheckpointPriorInvalidated
			}
			if errors.Is(mutateErr, ErrSetupMutationRejected) {
				checkpoint.LastError = ErrSetupMutationRejected.Error()
			} else {
				checkpoint.LastError = strings.TrimSpace(mutateErr.Error())
			}
			checkpoint.UpdatedAt = now()
			saved, saveErr := save(checkpoint)
			return CheckpointedSetupResult{Checkpoint: saved, Observation: rbObs, InvalidatedPrior: invalidatedPrior}, errors.Join(mutateErr, saveErr)
		}
		if req.RetryableCreate && rbErr != nil {
			checkpoint.LastError = strings.TrimSpace(mutateErr.Error())
			checkpoint.UpdatedAt = now()
			saved, saveErr := save(checkpoint)
			return CheckpointedSetupResult{Checkpoint: saved, InvalidatedPrior: invalidatedPrior}, errors.Join(mutateErr, rbErr, saveErr)
		}
		return markManualRecovery(checkpoint, "remote setup mutation did not confirm completion and readback did not verify convergence; manual recovery required", errors.Join(mutateErr, rbErr))
	}

	// Post-mutation readback verifies the exact remote state before committing
	// the completed checkpoint.
	verifyCtx, cancelVerify := context.WithTimeout(ctx, timeout)
	verified, verifyErr := req.Observe(verifyCtx)
	cancelVerify()
	if verifyErr != nil {
		if req.RetryableCreate {
			checkpoint.LastError = strings.TrimSpace(verifyErr.Error())
			checkpoint.UpdatedAt = now()
			saved, saveErr := save(checkpoint)
			return CheckpointedSetupResult{Checkpoint: saved, Mutated: true, InvalidatedPrior: invalidatedPrior}, errors.Join(verifyErr, saveErr)
		}
		return markManualRecovery(checkpoint, "post-mutation remote readback failed; manual recovery required", verifyErr)
	}
	if verified.Kind != RemoteStatePresent {
		return markManualRecovery(checkpoint, fmt.Sprintf("post-mutation readback observed %q instead of present; manual recovery required", verified.Kind), nil)
	}
	if err := validateRemoteObservationAgainstCheckpoint(checkpoint, verified); err != nil {
		return markManualRecovery(checkpoint, err.Error(), err)
	}
	if mutated.AccountRef != "" && verified.AccountRef != "" && mutated.AccountRef != verified.AccountRef {
		return markManualRecovery(checkpoint, "post-mutation readback account differs from mutated account", nil)
	}
	if mutated.GrantDigest != "" && verified.GrantDigest != "" && mutated.GrantDigest != verified.GrantDigest {
		return markManualRecovery(checkpoint, "post-mutation readback grant differs from mutated grant", nil)
	}
	if mutated.InvitationID != "" && mutated.InvitationID != verified.InvitationID {
		return markManualRecovery(checkpoint, "post-mutation readback invitation differs from mutated invitation", nil)
	}

	finishTime := now()
	checkpoint.Phase = CheckpointCompleted
	checkpoint.AccountRef = firstNonEmptyString(verified.AccountRef, mutated.AccountRef, checkpoint.AccountRef)
	checkpoint.GrantDigest = firstNonEmptyString(verified.GrantDigest, mutated.GrantDigest, checkpoint.GrantDigest)
	checkpoint.InvitationID = firstNonEmptyString(verified.InvitationID, mutated.InvitationID, checkpoint.InvitationID)
	checkpoint.UpdatedAt = finishTime
	checkpoint.CompletedAt = finishTime
	checkpoint.LastError = ""
	saved, saveErr := save(checkpoint)
	if saveErr != nil {
		return CheckpointedSetupResult{Checkpoint: checkpoint, Observation: verified, Mutated: true, InvalidatedPrior: invalidatedPrior}, saveErr
	}
	return CheckpointedSetupResult{
		Checkpoint:       saved,
		Observation:      verified,
		Mutated:          true,
		InvalidatedPrior: invalidatedPrior,
	}, nil
}

func validateRemoteObservationAgainstCheckpoint(checkpoint SetupCheckpoint, obs RemoteSetupObservation) error {
	if obs.Kind != RemoteStatePresent {
		return nil
	}
	if checkpoint.InvalidatedInvitationID != "" && (obs.InvitationID == "" || obs.InvitationID == checkpoint.InvalidatedInvitationID) {
		return errors.New("remote readback does not verify a replacement for the invalidated invitation")
	}
	if checkpoint.AccountRef != "" && obs.AccountRef != "" && checkpoint.AccountRef != obs.AccountRef {
		return fmt.Errorf("remote account %q conflicts with checkpointed account %q", obs.AccountRef, checkpoint.AccountRef)
	}
	if checkpoint.GrantDigest != "" && obs.GrantDigest != "" && checkpoint.GrantDigest != obs.GrantDigest {
		return fmt.Errorf("remote grant %q conflicts with checkpointed grant %q", obs.GrantDigest, checkpoint.GrantDigest)
	}
	return nil
}

// SaveSetupCheckpoint persists a digest-verified setup checkpoint atomically.
func (store Store) SaveSetupCheckpoint(checkpoint SetupCheckpoint) (SetupCheckpoint, error) {
	root, release, err := store.lockSetupCheckpoint(checkpoint.Scope)
	if err != nil {
		return SetupCheckpoint{}, err
	}
	defer release()
	return saveSetupCheckpoint(root, checkpoint)
}

// RetireSetupCheckpoint starts a fresh checkpoint for a workload whose owned
// persistent data was verifiably deleted. Callers hold the workload lifecycle
// writer lock and invoke this before reporting removal complete.
func (store Store) RetireSetupCheckpoint(scope SetupOperationScope, now time.Time) error {
	root, release, err := store.lockSetupCheckpoint(scope)
	if err != nil {
		return err
	}
	defer release()
	current, exists, err := store.LoadSetupCheckpoint(scope)
	if err != nil || !exists {
		return err
	}
	if current.Phase == CheckpointPending && current.Attempt == 0 {
		return nil
	}
	opID, err := NewOperationID("stackkit.setup")
	if err != nil {
		return err
	}
	_, err = saveSetupCheckpoint(root, SetupCheckpoint{
		OperationID: opID, Scope: scope, Phase: CheckpointPending, StartedAt: now, UpdatedAt: now,
	})
	return err
}

// RetireNativeSetupCheckpoints applies the same retirement to workloads from
// a verified local installation removal. Household links have their own
// subject custody and are outside native workload setup.
func (store Store) RetireNativeSetupCheckpoints(now time.Time) error {
	root, err := confinedfs.Open(store.Workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	if exists, _, err := tx.Exists(setupCheckpointDir); err != nil || !exists {
		return err
	}
	entries, err := tx.Walk(setupCheckpointDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Info.IsDir() || filepath.Ext(entry.Path) != ".json" {
			continue
		}
		raw, _, err := tx.ReadStableBounded(entry.Path, 1<<20)
		if err != nil {
			return err
		}
		var record SetupCheckpoint
		if err := json.Unmarshal(raw, &record); err != nil {
			return err
		}
		scope := record.Scope
		if scope.SiteRef == "" || scope.NodeRef == "" || scope.WorkloadRef == "" {
			continue
		}
		if filepath.Base(entry.Path) != setupCheckpointFileName(scope.ScopeDigest()) {
			return errors.New("setup checkpoint filename differs from its scope")
		}
		if err := store.RetireSetupCheckpoint(scope, now); err != nil {
			return err
		}
	}
	return nil
}

func (store Store) lockSetupCheckpoint(scope SetupOperationScope) (*confinedfs.Root, func(), error) {
	if strings.TrimSpace(store.Workspace) == "" {
		return nil, nil, errors.New("application lifecycle workspace is required")
	}
	if err := scope.Validate(); err != nil {
		return nil, nil, err
	}
	root, err := confinedfs.Open(filepath.Clean(store.Workspace))
	if err != nil {
		return nil, nil, fmt.Errorf("open setup checkpoint workspace: %w", err)
	}
	tx, err := root.BeginTransaction()
	if err != nil {
		root.Close()
		return nil, nil, err
	}
	closeRoot := func() {
		tx.Close()
		root.Close()
	}
	if err := tx.MkdirAll(setupCheckpointDir, 0o700); err != nil {
		closeRoot()
		return nil, nil, err
	}
	lock, err := tx.TryAcquireOutputLock(setupCheckpointDir + "/" + setupCheckpointFileName(scope.ScopeDigest()))
	if err != nil {
		closeRoot()
		return nil, nil, fmt.Errorf("acquire setup checkpoint lock: %w", err)
	}
	return root, func() {
		lock.Release()
		closeRoot()
	}, nil
}

func saveSetupCheckpoint(root *confinedfs.Root, checkpoint SetupCheckpoint) (SetupCheckpoint, error) {
	checkpoint.APIVersion = SetupCheckpointAPIVersion
	checkpoint.ScopeDigest = checkpoint.Scope.ScopeDigest()
	checkpoint.UpdatedAt = normalizedNow(checkpoint.UpdatedAt)
	if checkpoint.StartedAt.IsZero() {
		checkpoint.StartedAt = checkpoint.UpdatedAt
	}
	checkpoint.CheckpointDigest = setupCheckpointDigest(checkpoint)

	raw, err := json.MarshalIndent(checkpoint, "", "  ")
	if err != nil {
		return SetupCheckpoint{}, fmt.Errorf("encode setup checkpoint: %w", err)
	}
	raw = append(raw, '\n')
	view, err := root.View(setupCheckpointDir)
	if err != nil {
		return SetupCheckpoint{}, fmt.Errorf("open setup checkpoint view: %w", err)
	}
	fileName := setupCheckpointFileName(checkpoint.ScopeDigest)
	written, err := view.WriteAtomic0600(fileName, raw)
	if err != nil || !written.Installed || !written.FileSynced {
		if err == nil {
			err = errors.New("setup checkpoint was not durably installed")
		}
		return SetupCheckpoint{}, fmt.Errorf("persist setup checkpoint: %w", err)
	}
	absDir := filepath.Join(root.Name(), filepath.FromSlash(setupCheckpointDir))
	if err := backupcustody.ProtectPrivatePath(absDir, true); err != nil {
		return SetupCheckpoint{}, fmt.Errorf("protect setup checkpoint root: %w", err)
	}
	if err := backupcustody.ProtectPrivatePath(filepath.Join(absDir, fileName), false); err != nil {
		return SetupCheckpoint{}, fmt.Errorf("protect setup checkpoint file: %w", err)
	}
	return checkpoint, nil
}

// LoadSetupCheckpoint loads and verifies the checkpoint for one operation scope.
func (store Store) LoadSetupCheckpoint(scope SetupOperationScope) (SetupCheckpoint, bool, error) {
	if strings.TrimSpace(store.Workspace) == "" {
		return SetupCheckpoint{}, false, errors.New("application lifecycle workspace is required")
	}
	if err := scope.Validate(); err != nil {
		return SetupCheckpoint{}, false, err
	}
	scopeDigest := scope.ScopeDigest()
	relPath := setupCheckpointDir + "/" + setupCheckpointFileName(scopeDigest)

	root, err := confinedfs.Open(filepath.Clean(store.Workspace))
	if err != nil {
		return SetupCheckpoint{}, false, fmt.Errorf("open setup checkpoint workspace: %w", err)
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return SetupCheckpoint{}, false, fmt.Errorf("begin setup checkpoint read: %w", err)
	}
	defer tx.Close()
	exists, info, err := tx.Exists(relPath)
	if err != nil {
		return SetupCheckpoint{}, false, fmt.Errorf("inspect setup checkpoint: %w", err)
	}
	if !exists {
		return SetupCheckpoint{}, false, nil
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 1<<20 {
		return SetupCheckpoint{}, false, errors.New("setup checkpoint file is invalid")
	}
	raw, _, err := tx.ReadStable(relPath)
	if err != nil {
		return SetupCheckpoint{}, false, fmt.Errorf("read setup checkpoint: %w", err)
	}
	var checkpoint SetupCheckpoint
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&checkpoint); err != nil {
		return SetupCheckpoint{}, false, fmt.Errorf("decode setup checkpoint: %w", err)
	}
	if checkpoint.APIVersion != SetupCheckpointAPIVersion ||
		checkpoint.ScopeDigest != scopeDigest ||
		checkpoint.CheckpointDigest != setupCheckpointDigest(checkpoint) {
		return SetupCheckpoint{}, false, errors.New("setup checkpoint integrity verification failed")
	}
	return checkpoint, true, nil
}

func setupCheckpointFileName(scopeDigest string) string {
	return strings.TrimPrefix(scopeDigest, "sha256:") + ".json"
}

func setupCheckpointDigest(checkpoint SetupCheckpoint) string {
	checkpoint.CheckpointDigest = ""
	raw, _ := json.Marshal(checkpoint)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
