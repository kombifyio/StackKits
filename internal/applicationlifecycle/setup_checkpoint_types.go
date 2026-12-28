package applicationlifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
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
