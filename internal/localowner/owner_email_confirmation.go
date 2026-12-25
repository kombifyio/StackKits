package localowner

import (
	"context"
	"log/slog"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

// ownerEmailConfirmationTimeout bounds all calls of one confirmation together:
// a slow Pocket ID never holds up the apply; the next one tries again.
const ownerEmailConfirmationTimeout = 30 * time.Second

type ownerEmailRecorder interface {
	MarkEmailVerified(ctx context.Context, userID, email string) (*pocketid.User, error)
}

// recordConfirmedOwnerEmail confirms the Owner's address in Pocket ID on the
// homelab's own word. The address belongs to the Owner because the signed Owner
// custody of this server names it, so nobody outside the homelab is asked.
//
// It covers exactly one account: the bound subject, while its whole profile
// still is the one in that custody. Pocket ID gives an address to one account
// only and withdraws the confirmation as soon as a person changes the address in
// the own profile, so an address somebody typed in is never confirmed here. The
// address of any other account needs the mail Pocket ID sends to it.
func (s *Service) recordConfirmedOwnerEmail(ctx context.Context, client pocketIDOwnerClient, owner localevidence.OwnerCustody, subject string) {
	recorder, ok := client.(ownerEmailRecorder)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, ownerEmailConfirmationTimeout)
	defer cancel()
	user, err := client.GetUser(ctx, subject)
	if err != nil || user == nil || user.ID != subject || user.EmailVerified || validatePocketIDOwner(owner, *user) != nil {
		return
	}
	if confirmed, err := recorder.MarkEmailVerified(ctx, subject, owner.PocketID.Email); err != nil || !confirmed.EmailVerified {
		slog.Warn("Pocket ID did not record the Owner's address as confirmed; the next apply tries again")
	}
}
