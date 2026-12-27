package localowner

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/passkeylink"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

// OwnerEmailVerification records only the current PocketID readback. Apply
// confirms the bound owner's address (recordConfirmedOwnerEmail); pending means
// that Pocket ID has not recorded it yet.
type OwnerEmailVerification struct {
	Status string
	// SSOIdentifier is how an application names this owner after a sign-in at
	// Pocket ID: the issuer followed by the owner's exact subject.
	SSOIdentifier string
}

// ConfigureOwnerEmailVerification configures authenticated SMTP delivery for
// the exact bound owner and reports whether PocketID has observed a real email
// confirmation. It deliberately works before passkey activation so automatic
// application setup cannot prevent the owner from reaching activation. An empty
// SMTP configuration leaves PocketID's mail settings as they are and only reads
// the confirmation state back.
func (s *Service) ConfigureOwnerEmailVerification(ctx context.Context, email string, smtp pocketid.SMTPConfiguration) (OwnerEmailVerification, error) {
	owner, client, err := s.ready(ctx)
	if err != nil {
		return OwnerEmailVerification{}, err
	}
	if strings.TrimSpace(email) != owner.PocketID.Email {
		return OwnerEmailVerification{}, errors.New("localowner: email verification setup must target the bound owner email")
	}
	binding, err := s.Verify(ctx)
	if err != nil || binding.OwnerRef != owner.OwnerRef {
		return OwnerEmailVerification{}, errors.New("localowner: owner email verification requires the signed PocketID binding")
	}
	if smtp != (pocketid.SMTPConfiguration{}) {
		if err := client.ConfigureEmailVerificationSMTP(ctx, smtp); err != nil {
			return OwnerEmailVerification{}, errors.New("localowner: PocketID SMTP configuration failed")
		}
	}
	user, err := client.GetUser(ctx, binding.PocketIDSubject)
	if err != nil || user == nil || user.ID != binding.PocketIDSubject || user.Email != owner.PocketID.Email {
		return OwnerEmailVerification{}, errors.New("localowner: PocketID owner email verification readback failed")
	}
	status := "pending"
	if user.EmailVerified {
		status = "verified"
	}
	address, err := localevidence.LocalIdentityRuntimeAddress(s.workspaceRoot)
	if err != nil {
		return OwnerEmailVerification{}, err
	}
	return OwnerEmailVerification{Status: status, SSOIdentifier: address.PocketIDOrigin() + "/" + user.ID}, nil
}

// OwnerActivationState is the typed owner passkey lifecycle reported by status.
type OwnerActivationState string

const (
	OwnerActivationNotBound             OwnerActivationState = "not-bound"
	OwnerActivationPending              OwnerActivationState = "pending"
	OwnerActivationActive               OwnerActivationState = "active"
	OwnerActivationExpired              OwnerActivationState = "expired"
	OwnerActivationReenrollmentRequired OwnerActivationState = "reenrollment-required"
)

// OwnerActivation is the owner-bound passkey enrollment state. SetupURL is
// returned only by the explicit activation operation and must remain transient.
type OwnerActivation struct {
	Status    OwnerActivationState
	Origin    string
	ExpiresAt time.Time
	SetupURL  string
}

// OwnerActivationStatus verifies the exact owner runtime binding and reports
// completion from PocketID's passkey records. A missing binding before Apply is
// the expected not-bound state; every other local custody or read error remains
// fatal and no PocketID request is made until the binding verifies.
func (s *Service) OwnerActivationStatus(ctx context.Context) (OwnerActivation, error) {
	owner, client, err := s.ready(ctx)
	if err != nil {
		return OwnerActivation{}, err
	}
	binding, err := localevidence.LoadOwnerRuntimeBinding(s.workspaceRoot)
	if errors.Is(err, localevidence.ErrOwnerRuntimeBindingMissing) {
		address, addressErr := localevidence.LocalIdentityRuntimeAddress(s.workspaceRoot)
		if addressErr != nil {
			return OwnerActivation{}, addressErr
		}
		return OwnerActivation{Status: OwnerActivationNotBound, Origin: address.PocketIDOrigin()}, nil
	}
	if err != nil {
		return OwnerActivation{}, err
	}
	if binding.OwnerRef != owner.OwnerRef {
		return OwnerActivation{}, errors.New("localowner: owner activation binding mismatch")
	}
	if err := s.verifyBoundOwnerRuntime(ctx, owner, client, binding, true); err != nil {
		return OwnerActivation{}, err
	}
	address, err := localevidence.LocalIdentityRuntimeAddress(s.workspaceRoot)
	if err != nil {
		return OwnerActivation{}, err
	}
	credentials, err := client.ListUserWebAuthnCredentials(ctx, binding.PocketIDSubject)
	if err != nil {
		return OwnerActivation{}, errors.New("localowner: PocketID owner passkey readback failed")
	}
	activation := OwnerActivation{Origin: address.PocketIDOrigin()}
	active, migrated, err := s.passkeyActive(binding.PocketIDSubject, credentials)
	if err != nil {
		return OwnerActivation{}, err
	}
	if active {
		activation.Status = OwnerActivationActive
		return activation, nil
	}
	enrollment, err := localevidence.LoadPocketIDOwnerEnrollment(s.workspaceRoot)
	if errors.Is(err, os.ErrNotExist) && migrated {
		activation.Status = OwnerActivationReenrollmentRequired
		return activation, nil
	}
	if err != nil || enrollment.OwnerRef != owner.OwnerRef || enrollment.PocketIDSubject != binding.PocketIDSubject {
		return OwnerActivation{}, errors.New("localowner: owner enrollment custody is unavailable")
	}
	parsed, parseErr := url.Parse(enrollment.SetupURL)
	if migrated && (parseErr != nil || parsed.Scheme+"://"+parsed.Host != activation.Origin) {
		activation.Status = OwnerActivationReenrollmentRequired
		return activation, nil
	}
	activation.ExpiresAt = enrollment.ExpiresAt
	if enrollment.ExpiresAt.After(s.now().UTC()) {
		activation.Status = OwnerActivationPending
	} else {
		activation.Status = OwnerActivationExpired
	}
	return activation, nil
}

// IssueOwnerActivation mints a fresh one-time URL for an owner who has not
// registered a passkey and retires the previously issued link first, so an
// owner who opened a link without finishing enrollment is never handed the
// consumed code again and at most one activation link stays redeemable. It
// never mints a link for an active owner.
func (s *Service) IssueOwnerActivation(ctx context.Context) (OwnerActivation, error) {
	status, err := s.OwnerActivationStatus(ctx)
	if err != nil || status.Status == OwnerActivationActive {
		return status, err
	}
	if status.Status == OwnerActivationNotBound {
		return status, errors.New("localowner: owner activation requires an applied owner runtime binding; run stackkit apply")
	}
	owner, client, err := s.ready(ctx)
	if err != nil {
		return OwnerActivation{}, err
	}
	binding, err := localevidence.LoadOwnerRuntimeBinding(s.workspaceRoot)
	if err != nil || binding.OwnerRef != owner.OwnerRef {
		return OwnerActivation{}, errors.New("localowner: owner activation binding is unavailable")
	}
	if err := s.beginDomainReenrollment(ctx, client, binding.PocketIDSubject); err != nil {
		return OwnerActivation{}, err
	}
	if err := retirePreviousOwnerActivation(ctx, s.workspaceRoot, client, binding.PocketIDSubject); err != nil {
		return OwnerActivation{}, err
	}
	token, err := passkeylink.Issue(ctx, s.workspaceRoot, client, binding.PocketIDSubject, ownerEnrollmentTTL)
	if err != nil || strings.TrimSpace(token) == "" {
		return OwnerActivation{}, errors.New("localowner: PocketID owner activation reissue failed")
	}
	status.ExpiresAt = s.now().UTC().Add(ownerEnrollmentTTL).Truncate(time.Second)
	status.SetupURL = pocketid.ActivationURL(status.Origin, token)
	if _, err := localevidence.ReplacePocketIDOwnerEnrollment(s.workspaceRoot, localevidence.PocketIDOwnerEnrollment{
		OwnerRef: owner.OwnerRef, PocketIDSubject: binding.PocketIDSubject,
		SetupURL: status.SetupURL, ExpiresAt: status.ExpiresAt,
	}); err != nil {
		return OwnerActivation{}, err
	}
	status.Status = OwnerActivationPending
	return status, nil
}

// retirePreviousOwnerActivation makes the recorded owner link unusable before
// a replacement is minted. A missing record or a record for another subject
// has no link of this owner to retire.
func retirePreviousOwnerActivation(ctx context.Context, workspaceRoot string, client pocketIDOwnerClient, subject string) error {
	previous, err := localevidence.LoadPocketIDOwnerEnrollment(workspaceRoot)
	if err != nil || previous.PocketIDSubject != subject {
		return nil
	}
	link, err := url.Parse(previous.SetupURL)
	if err != nil {
		return nil
	}
	token, ok := pocketid.ActivationToken(link)
	if !ok {
		return nil
	}
	if err := client.RetireOneTimeAccessToken(ctx, token); err != nil {
		return errors.New("localowner: the previous owner activation link could not be retired; retry the activation")
	}
	return nil
}
