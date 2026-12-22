package identity

import (
	"errors"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/internal/localevidence"
)

// ErrRecoverySetNotWritten blocks every recovery-ready claim and every
// identity-relocating Authority operation while the Authority has no written
// recovery set for its current identity origin. It is distinct from
// ErrRecoveryPending, which tracks an in-progress Owner-device recovery.
var ErrRecoverySetNotWritten = errors.New("identity: no Authority recovery set is written for the current identity origin; run `stackkit break-glass write`")

// ErrRecoveryNotAcknowledged blocks the same claims while the Owner has not
// confirmed that the recovery key and code are stored offline.
var ErrRecoveryNotAcknowledged = errors.New("identity: the Owner has not confirmed that the recovery key and code are stored offline")

// What makes a recovery ready that is not: a setup that shows a new key and
// code, or a new recovery set for the ones the Owner already holds.
const (
	RecoveryActionSetup = "setup"
	RecoveryActionWrite = "write"
)

// RecoverySetReadiness is the secret-free answer to "is recovery ready",
// derived only from the recovery state.
type RecoverySetReadiness struct {
	Configured            bool   `json:"configured"`
	SetWritten            bool   `json:"setWritten"`
	SetVerification       string `json:"setVerification,omitempty"`
	OffServerCopy         bool   `json:"offServerCopy"`
	Acknowledged          bool   `json:"acknowledged"`
	SetIdentityOrigin     string `json:"setIdentityOrigin,omitempty"`
	CurrentIdentityOrigin string `json:"currentIdentityOrigin,omitempty"`
	Ready                 bool   `json:"ready"`
	// Action is what a client without a terminal starts; Next is the command.
	Action string `json:"action,omitempty"`
	Next   string `json:"next,omitempty"`
}

// RecoverySetReadinessFor evaluates status against the current identity
// origin. Recovery is ready only when the last written set binds exactly that
// origin and was verified after writing, and the Owner confirmed the offline
// custody of key and code. A recovery set up before StackKits recorded the
// verification and the confirmation stays ready with its written set; both
// fields still report that they are missing, and `break-glass acknowledge`
// and the next written set add them.
func RecoverySetReadinessFor(status RecoveryStatus, currentIdentityOrigin string) RecoverySetReadiness {
	readiness := RecoverySetReadiness{
		Configured:            status.Configured,
		SetWritten:            status.Configured && !status.SetWrittenAt.IsZero() && strings.TrimSpace(status.SetIdentityOrigin) != "",
		SetVerification:       status.SetVerification,
		OffServerCopy:         status.SetOffServerCopy,
		Acknowledged:          !status.AcknowledgedAt.IsZero(),
		SetIdentityOrigin:     status.SetIdentityOrigin,
		CurrentIdentityOrigin: strings.TrimSpace(currentIdentityOrigin),
	}
	confirmed := readiness.Acknowledged || !status.AcknowledgementRequired
	verified := readiness.SetVerification != "" || !status.AcknowledgementRequired
	switch {
	case !readiness.Configured, status.AwaitsBrowser:
		readiness.Next = "stackkit break-glass setup --owner-approve"
	case !readiness.SetWritten || !verified:
		readiness.Next = "stackkit break-glass write"
	case readiness.CurrentIdentityOrigin == "" || readiness.SetIdentityOrigin != readiness.CurrentIdentityOrigin:
		readiness.Next = "stackkit break-glass write (the last recovery set binds " + readiness.SetIdentityOrigin + ")"
	case !confirmed:
		readiness.Next = "stackkit break-glass acknowledge --owner-approve"
	default:
		readiness.Ready = true
		return readiness
	}
	readiness.Action = RecoveryActionWrite
	if !readiness.Configured || !confirmed {
		readiness.Action = RecoveryActionSetup
	}
	return readiness
}

// LoadRecoverySetReadiness reads the recovery state and the current identity
// origin of the workspace.
func LoadRecoverySetReadiness(root string) (RecoverySetReadiness, error) {
	status, err := LoadRecoveryStatus(root)
	if err != nil {
		return RecoverySetReadiness{}, err
	}
	origin := ""
	if address, addressErr := localevidence.LocalIdentityRuntimeAddress(root); addressErr == nil {
		origin = address.PocketIDOrigin()
	}
	return RecoverySetReadinessFor(status, origin), nil
}

// RequireRecoverySetWritten fails closed unless recovery is ready: set up,
// confirmed by the Owner, and with a last written set that binds the current
// identity origin. Destructive or
// identity-relocating Authority operations call it first.
func RequireRecoverySetWritten(root, operation string) error {
	readiness, err := LoadRecoverySetReadiness(root)
	if err != nil {
		return fmt.Errorf("%s: read the Authority recovery state: %w", operation, err)
	}
	if !readiness.Configured {
		return fmt.Errorf("%s refused: %w", operation, ErrRecoveryNotConfigured)
	}
	if !readiness.Ready && readiness.SetWritten && readiness.SetIdentityOrigin == readiness.CurrentIdentityOrigin && !readiness.Acknowledged {
		return fmt.Errorf("%s refused: %w (next: %s)", operation, ErrRecoveryNotAcknowledged, readiness.Next)
	}
	if !readiness.Ready {
		return fmt.Errorf("%s refused: %w (next: %s)", operation, ErrRecoverySetNotWritten, readiness.Next)
	}
	return nil
}
