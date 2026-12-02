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

// RecoverySetReadiness is the secret-free answer to "is recovery ready",
// derived only from the existing recovery-set write record (LastSet).
type RecoverySetReadiness struct {
	Configured            bool   `json:"configured"`
	SetWritten            bool   `json:"setWritten"`
	SetIdentityOrigin     string `json:"setIdentityOrigin,omitempty"`
	CurrentIdentityOrigin string `json:"currentIdentityOrigin,omitempty"`
	Ready                 bool   `json:"ready"`
	Next                  string `json:"next,omitempty"`
}

// RecoverySetReadinessFor evaluates status against the current identity
// origin. Recovery is ready only when it is configured and the last written
// set binds exactly that origin.
func RecoverySetReadinessFor(status RecoveryStatus, currentIdentityOrigin string) RecoverySetReadiness {
	readiness := RecoverySetReadiness{
		Configured:            status.Configured,
		SetWritten:            status.Configured && !status.SetWrittenAt.IsZero() && strings.TrimSpace(status.SetIdentityOrigin) != "",
		SetIdentityOrigin:     status.SetIdentityOrigin,
		CurrentIdentityOrigin: strings.TrimSpace(currentIdentityOrigin),
	}
	switch {
	case !readiness.Configured:
		readiness.Next = "stackkit break-glass setup --owner-approve"
	case !readiness.SetWritten:
		readiness.Next = "stackkit break-glass write"
	case readiness.CurrentIdentityOrigin == "" || readiness.SetIdentityOrigin != readiness.CurrentIdentityOrigin:
		readiness.Next = "stackkit break-glass write (the last recovery set binds " + readiness.SetIdentityOrigin + ")"
	default:
		readiness.Ready = true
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

// RequireRecoverySetWritten fails closed unless recovery is set up and the
// last written recovery set binds the current identity origin. Destructive or
// identity-relocating Authority operations call it first.
func RequireRecoverySetWritten(root, operation string) error {
	readiness, err := LoadRecoverySetReadiness(root)
	if err != nil {
		return fmt.Errorf("%s: read the Authority recovery state: %w", operation, err)
	}
	if !readiness.Configured {
		return fmt.Errorf("%s refused: %w", operation, ErrRecoveryNotConfigured)
	}
	if !readiness.Ready {
		return fmt.Errorf("%s refused: %w (next: %s)", operation, ErrRecoverySetNotWritten, readiness.Next)
	}
	return nil
}
