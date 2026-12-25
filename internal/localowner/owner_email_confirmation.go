package localowner

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/mereach"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

const ownerEmailConfirmationTimeout = 10 * time.Second

type ownerEmailRecorder interface {
	MarkEmailVerified(ctx context.Context, userID, email string) (*pocketid.User, error)
}

// recordConfirmedOwnerEmail tells Pocket ID that the Owner's address is
// confirmed once kombify Me confirmed the same address for this home: the
// Owner opened the link in Me's mail before Me activated the key this home
// holds. The key's own profile at Me is the proof; what this home wrote down
// itself counts for nothing. Without that proof, or while Me does not answer,
// the address stays as it is and the next Apply asks again.
func (s *Service) recordConfirmedOwnerEmail(ctx context.Context, client pocketIDOwnerClient, owner localevidence.OwnerCustody, subject string) {
	recorder, ok := client.(ownerEmailRecorder)
	if !ok {
		return
	}
	email := strings.TrimSpace(owner.PocketID.Email)
	registration, err := mereach.LoadRegistration(s.workspaceRoot)
	if err != nil || email == "" || registration.PublicKey == "" || !strings.EqualFold(strings.TrimSpace(registration.Email), email) {
		return
	}
	user, err := client.GetUser(ctx, subject)
	if err != nil || user == nil || user.EmailVerified || !strings.EqualFold(user.Email, email) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, ownerEmailConfirmationTimeout)
	defer cancel()
	profile, err := mereach.Client{Registration: registration}.AccountStatus(ctx)
	if err != nil {
		slog.Warn("kombify Me did not answer; the Owner's address stays unconfirmed until the next apply")
		return
	}
	if !profile.ConfirmsAddress(email, registration.PublicKey) {
		return
	}
	if confirmed, err := recorder.MarkEmailVerified(ctx, subject, user.Email); err != nil || !confirmed.EmailVerified {
		slog.Warn("Pocket ID did not record the Owner's confirmed address; the next apply tries again")
	}
}
