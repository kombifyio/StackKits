package localowner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

// HouseholdPasskeyReset is the reset for a member who lost their phone
// (platform-5zt06v.2): every passkey, sign-in session and device of that member
// ends, and the projection issues a new link. The account and its data stay.
type HouseholdPasskeyReset struct {
	// Request names the Owner's request. A projection that is sent again resets
	// once and never removes the passkey saved from the new link.
	Request string
	// EndDevices ends every device of the member on this homelab.
	EndDevices HouseholdRemovalChain
}

var householdResetRequest = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (r *HouseholdPasskeyReset) validFor(action string) bool {
	return r == nil || action == "add" && r.EndDevices != nil && householdResetRequest.MatchString(r.Request)
}

// householdResetRecord is the last reset applied to one member. It only ever
// stops a repeat of that reset.
type householdResetRecord struct {
	Subject string `json:"subject"`
	Request string `json:"request"`
}

func householdResetPath(subject string) string {
	key := sha256.Sum256([]byte(subject))
	return householdCustodyDir + "/household-reset-" + hex.EncodeToString(key[:]) + ".json"
}

// resetProjectedPasskey ends what the lost phone can use. The caller has
// checked that subject is the bound, enabled, non-owner member of the
// projection.
func (s *Service) resetProjectedPasskey(ctx context.Context, client pocketIDOwnerClient, subject string, reset HouseholdPasskeyReset) error {
	applied, err := s.appliedHouseholdReset(subject)
	if err != nil || applied == reset.Request {
		return err
	}
	credentials, err := client.ListUserWebAuthnCredentials(ctx, subject)
	if err != nil {
		return errors.New("localowner: household passkey readback failed")
	}
	for _, credential := range credentials {
		if err := client.DeleteUserWebAuthnCredential(ctx, subject, credential.ID); err != nil {
			return errors.New("localowner: a lost passkey could not be removed; retry")
		}
	}
	if err := client.RevokeUserSessions(ctx, subject); err != nil {
		return errors.New("localowner: the sign-in sessions could not be ended; retry")
	}
	if err := reset.EndDevices(ctx, subject); err != nil {
		return fmt.Errorf("localowner: the devices of the member could not be ended: %w", err)
	}
	remaining, err := client.ListUserWebAuthnCredentials(ctx, subject)
	if err != nil || len(remaining) != 0 {
		return errors.New("localowner: removal of the lost passkeys is not confirmed")
	}
	return s.saveHouseholdReset(householdResetRecord{Subject: subject, Request: reset.Request})
}

func (s *Service) appliedHouseholdReset(subject string) (string, error) {
	root, err := confinedfs.Open(s.workspaceRoot)
	if err != nil {
		return "", err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return "", err
	}
	defer tx.Close()
	raw, _, err := tx.ReadStableBounded(householdResetPath(subject), 4096)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var record householdResetRecord
	if json.Unmarshal(raw, &record) != nil || record.Subject != subject {
		return "", errors.New("localowner: household reset custody is invalid")
	}
	return record.Request, nil
}

func (s *Service) saveHouseholdReset(record householdResetRecord) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(s.workspaceRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	name := householdResetPath(record.Subject)
	if _, err := view.WriteAtomic0600(name, raw); err != nil {
		return fmt.Errorf("record household reset custody: %w", err)
	}
	return localevidence.HandCustodyFileToOwner(filepath.Join(s.workspaceRoot, filepath.FromSlash(name)))
}

// memberEnrollmentURL is the link a household member opens: the guided welcome
// page, or PocketID's own one-time page on a core that does not route the
// welcome page yet.
func (s *Service) memberEnrollmentURL(ctx context.Context, token string) (string, error) {
	address, err := localevidence.LocalIdentityRuntimeAddress(s.workspaceRoot)
	if err != nil {
		return "", err
	}
	if s.welcomeRouted != nil && !s.welcomeRouted(ctx) {
		return pocketid.ActivationURL(address.PocketIDOrigin(), token), nil
	}
	return pocketid.WelcomeURL(address.PocketIDOrigin(), token), nil
}
