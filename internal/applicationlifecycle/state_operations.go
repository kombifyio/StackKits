package applicationlifecycle

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (store Store) Begin(contract Contract, request BeginRequest) (State, error) {
	if request.Stage != "adopt" && request.Stage != "manage" && request.Stage != "drift" {
		_, bound, err := store.AdoptionBinding(contract.WorkloadRef)
		if err != nil {
			return State{}, err
		}
		if bound {
			return State{}, errors.New("application_binding_preserved: fresh lifecycle mutation cannot replace an adopted runtime; release its binding first")
		}
	}
	// The lease is held before the operation is recorded, so a recorded
	// running operation always has a live lock while its owner runs.
	if !operationIDPattern.MatchString(request.ID) {
		return State{}, errors.New("application lifecycle operation ID is invalid")
	}
	if err := store.ensureOperationLease(request.ID); err != nil {
		return State{}, err
	}
	state, err := store.beginRecorded(contract, request)
	if err != nil {
		store.releaseOperationLease(request.ID)
	}
	return state, err
}

func (store Store) beginRecorded(contract Contract, request BeginRequest) (State, error) {
	children := ""
	var releases []func()
	defer func() {
		// Dead owners' locks are released only after the interruption is
		// committed (or the Begin failed), never in between.
		for _, release := range releases {
			release()
		}
	}()
	return store.mutate(contract, func(state *State) error {
		if !operationIDPattern.MatchString(request.ID) {
			return errors.New("application lifecycle operation ID is invalid")
		}
		if request.IntentDigest != "" && !digestPattern.MatchString(request.IntentDigest) {
			return errors.New("application lifecycle intent digest is invalid")
		}
		stage, exists := contract.Stages[request.Stage]
		if !exists || !contains(stage.Operations, request.OperationRef) {
			return errors.New("operation is not admitted by the resolved application lifecycle stage")
		}
		for _, operation := range state.Operations {
			if operation.ID == request.ID {
				return errors.New("application lifecycle operation ID was already used")
			}
		}
		if request.Stage != "adopt" || request.OperationRef != "stackkit.application.release" {
			if _, pending, err := pendingAdoptionRelease(*state); err != nil {
				return err
			} else if pending {
				return errors.New("operation_conflict: an interrupted application release is pending; complete release before any other application operation")
			}
		}
		now := normalizedNow(request.Now)
		if current := currentOperation(*state); current != nil &&
			(current.Status == StatusRunning || current.Status == StatusRecoveryRequired) &&
			!applyRetrySupersedes(*current, request) && !settledUpgradeSupersedes(*current) &&
			!setupManualRecoverySupersedes(*current, request) {
			switch {
			case abandonedApplySupersedes(*current, request):
				abandonOperation(&state.Operations[len(state.Operations)-1], request.ID, now)
			case current.Status == StatusRunning && ownerEnded(store, current.ID, &children, &releases):
				// The owner's kernel lease is free: its process is gone. Record
				// the interruption, its uncertainty and its children, then admit
				// this operation.
				interruptOperation(&state.Operations[len(state.Operations)-1], request.ID, children, now)
			default:
				return fmt.Errorf(
					"application lifecycle operation %s (%s, %s) requires completion or recovery by the command that started it; it is not safe to take over automatically",
					current.ID, current.OperationRef, current.Status,
				)
			}
		}
		previous := ""
		if len(state.Operations) > 0 {
			previous = state.Operations[len(state.Operations)-1].Digest
		}
		operation := Operation{
			IntentDigest: request.IntentDigest,
			ID:           request.ID, Stage: request.Stage, OperationRef: request.OperationRef,
			Status: StatusRunning, Attempt: 1, StartedAt: now, UpdatedAt: now,
			Authority: authorityFromContract(contract), Evidence: []Evidence{},
			PreviousDigest: previous,
		}
		operation.Digest = operationDigest(operation)
		state.Operations = append(state.Operations, operation)
		state.Authority = operation.Authority
		state.CurrentOperation = operation.ID
		return nil
	})
}

// applyOperationRef is the complete, idempotent Apply of a workload.
const applyOperationRef = "stackkit.apply"

// applyRetrySupersedes admits a new Apply after an Apply that ended
// recovery-required. Apply re-converges the complete workload from the
// current plan, which is exactly the recovery its diagnostic asks for
// ("retry stackkit apply"); the old operation stays in the signed history.
// Every other recovery-required operation except an upgrade (restore, backup,
// setup) still blocks until its own recovery path completes.
func applyRetrySupersedes(current Operation, request BeginRequest) bool {
	return current.Status == StatusRecoveryRequired &&
		current.OperationRef == applyOperationRef && request.OperationRef == applyOperationRef
}

// setupOperationRef is the Plan-declared owner setup of a workload.
const setupOperationRef = "stackkit.setup"

// setupManualRecoverySupersedes admits a new setup operation after an earlier
// setup ended recovery-required only when the operator explicitly passed
// --confirm-manual-recovery. The prior recovery-required operation remains in
// the signed history; default Begin without confirmation stays fail-closed.
func setupManualRecoverySupersedes(current Operation, request BeginRequest) bool {
	return request.ConfirmManualRecovery &&
		current.Status == StatusRecoveryRequired &&
		current.Stage == "setup" && current.OperationRef == setupOperationRef &&
		request.Stage == "setup" && request.OperationRef == setupOperationRef
}

// upgradeOperationRef is the release upgrade as every workload records it.
const upgradeOperationRef = "stackkit.upgrade"

// settledUpgradeSupersedes admits a new operation after an upgrade that ended
// recovery-required. The signed lifecycle journal owns that recovery (`stackkit
// upgrade --recover`), for the whole host and often under another plan, so
// this record cannot follow it. Every mutating command first requires that
// journal to be idle, and an unfinished upgrade never reaches this point.
func settledUpgradeSupersedes(current Operation) bool {
	return current.Status == StatusRecoveryRequired && current.OperationRef == upgradeOperationRef
}

// abandonedApplySupersedes admits a new Apply after an Apply that is still
// recorded as running. Nothing records an outcome when the Apply process is
// killed mid-step (a controller's wall-clock timeout, the OOM killer, power
// loss), so the operation stays running for ever and every retry was refused
// within seconds. A retry is that Apply's recovery, as for recovery-required,
// but only once the caller has proved that no Apply is alive (see
// BeginRequest.ExclusiveApplyHeld). A running operation of any other kind
// (restore, backup, setup, upgrade) is not idempotent and keeps blocking until
// its own recovery path completes it.
func abandonedApplySupersedes(current Operation, request BeginRequest) bool {
	return request.ExclusiveApplyHeld && current.Status == StatusRunning &&
		current.OperationRef == applyOperationRef && request.OperationRef == applyOperationRef
}

// abandonOperation records, in the digest-chained history, that a running
// operation ended without an outcome and which operation superseded it.
func abandonOperation(operation *Operation, supersededBy string, now time.Time) {
	operation.Status = StatusFailed
	operation.UpdatedAt = now
	operation.CompletedAt = now
	operation.LastError = "abandoned: the Apply process ended without recording an outcome; superseded by " + supersededBy
	operation.Digest = operationDigest(*operation)
}

// NewOperationID returns a collision-resistant local operation identity. The
// operationRef prefix keeps persisted state readable without making wall-clock
// time or a caller-provided identifier authoritative.
func NewOperationID(operationRef string) (string, error) {
	prefix := strings.TrimSpace(operationRef)
	if !contractIDPattern.MatchString(strings.ReplaceAll(prefix, ".", "-")) {
		return "", errors.New("application lifecycle operation reference is invalid")
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("create application lifecycle operation identity: %w", err)
	}
	id := prefix + "-" + hex.EncodeToString(nonce)
	if !operationIDPattern.MatchString(id) {
		return "", errors.New("generated application lifecycle operation identity is invalid")
	}
	return id, nil
}

func normalizedNow(now time.Time) time.Time {
	if now.IsZero() {
		return time.Now().UTC()
	}
	return now.UTC()
}

func operationIndex(state State, id string) int {
	for index := range state.Operations {
		if state.Operations[index].ID == id {
			return index
		}
	}
	return -1
}

func ownerEnded(store Store, id string, children *string, releases *[]func()) bool {
	ended, note, release := store.operationOwnerEnded(id)
	*children = note
	*releases = append(*releases, release)
	return ended
}
