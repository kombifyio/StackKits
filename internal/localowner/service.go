// Package localowner realizes and verifies the init-owned human identity in
// the local PocketID runtime without exposing its bootstrap credential.
package localowner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/passkeylink"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

const (
	tinyAuthClientName     = "StackKits TinyAuth"
	ownerEnrollmentTTL     = 24 * time.Hour
	pocketIDHealthTimeout  = 2 * time.Minute
	ownerEnrollmentRelPath = ".stackkit/custody/pocketid-owner-enrollment.json"
)

type EnrollmentFailure struct {
	code       string
	httpStatus int
}

func (err *EnrollmentFailure) Error() string {
	if err.httpStatus != 0 {
		return fmt.Sprintf("localowner: PocketID owner enrollment creation failed (HTTP %d)", err.httpStatus)
	}
	return "localowner: PocketID owner enrollment creation failed (" + err.code + ")"
}

func (err *EnrollmentFailure) DiagnosticCode() string { return err.code }

func enrollmentFailure(cause error) error {
	var httpError *pocketid.HTTPError
	var networkError net.Error
	var syntaxError *json.SyntaxError
	switch {
	case errors.As(cause, &httpError):
		code := "pocketid_enrollment_unexpected_status"
		switch httpError.StatusCode {
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			code = "pocketid_enrollment_input_rejected"
		case http.StatusUnauthorized, http.StatusForbidden:
			code = "pocketid_enrollment_authorization_denied"
		case http.StatusNotFound:
			code = "pocketid_enrollment_not_found"
		case http.StatusConflict:
			code = "pocketid_enrollment_conflict"
		case http.StatusTooManyRequests:
			code = "pocketid_enrollment_rate_limited"
		default:
			if httpError.StatusCode >= 500 && httpError.StatusCode < 600 {
				code = "pocketid_enrollment_server_error"
			}
		}
		return &EnrollmentFailure{code: code, httpStatus: httpError.StatusCode}
	case errors.Is(cause, context.Canceled):
		return &EnrollmentFailure{code: "pocketid_enrollment_cancelled"}
	case errors.As(cause, &syntaxError):
		return &EnrollmentFailure{code: "pocketid_enrollment_invalid_response"}
	case errors.As(cause, &networkError):
		if networkError.Timeout() {
			return &EnrollmentFailure{code: "pocketid_enrollment_timeout"}
		}
		return &EnrollmentFailure{code: "pocketid_enrollment_transport"}
	case cause == nil:
		return &EnrollmentFailure{code: "pocketid_enrollment_empty_token"}
	default:
		return &EnrollmentFailure{code: "pocketid_enrollment_failed"}
	}
}

// pocketIDLocalAPI is this Authority's Pocket ID API: its loopback
// publication on the host, or its name on the Basement core network when
// stackkit-server runs inside the core (STACKKIT_POCKETID_LOCAL_API). No
// other address is accepted, so the setting cannot point custody elsewhere.
var pocketIDLocalAPI = resolvePocketIDLocalAPI(os.Getenv(PocketIDLocalAPIEnvironment))

// PocketIDLocalAPIEnvironment selects the core network address of Pocket ID.
const PocketIDLocalAPIEnvironment = "STACKKIT_POCKETID_LOCAL_API"

const (
	pocketIDLoopbackAPI    = "http://127.0.0.1:1411"
	pocketIDCoreNetworkAPI = "http://pocketid:1411"
)

// PocketIDLocalAPI is the address this process reaches the Authority's
// Pocket ID API at.
func PocketIDLocalAPI() string { return pocketIDLocalAPI }

func resolvePocketIDLocalAPI(value string) string {
	if strings.TrimSpace(value) == pocketIDCoreNetworkAPI {
		return pocketIDCoreNetworkAPI
	}
	return pocketIDLoopbackAPI
}

// pocketIDMembershipClient is required for projected household effects. Legacy
// owner bootstrap remains compatible with an unpatched standalone provider.
type pocketIDMembershipClient interface {
	RequireMembershipCAS(context.Context) error
	GetMembership(context.Context, string) (*pocketid.MembershipSnapshot, error)
	UpdateMembership(context.Context, pocketid.MembershipSnapshot, []string) (*pocketid.MembershipSnapshot, error)
	DeleteMembership(context.Context, pocketid.MembershipSnapshot) error
}

type pocketIDOwnerClient interface {
	WaitHealthy(context.Context, time.Duration) error
	BootstrapInitialAdmin(context.Context, string, string, string) (string, error)
	GetGroupIDByName(context.Context, string) (string, error)
	CreateUserGroup(context.Context, pocketid.CreateUserGroupRequest) (*pocketid.UserGroup, error)
	FindUsersByUsername(context.Context, string) ([]pocketid.User, error)
	ListUsers(context.Context) ([]pocketid.User, error)
	CreateUser(context.Context, pocketid.CreateUserRequest) (*pocketid.User, error)
	GetUser(context.Context, string) (*pocketid.User, error)
	DeleteUser(context.Context, string) error
	EnableUser(context.Context, string) (*pocketid.User, error)
	UpdateUserGroups(context.Context, string, []string) (*pocketid.User, error)
	ConfigureEmailVerificationSMTP(context.Context, pocketid.SMTPConfiguration) error
	DisableOwnAccountEdit(context.Context) error
	CreateOneTimeAccessToken(context.Context, string, time.Duration) (string, error)
	RetireOneTimeAccessToken(context.Context, string) error
	ListUserWebAuthnCredentials(context.Context, string) ([]pocketid.WebAuthnCredential, error)
	GetOIDCClient(context.Context, string) (*pocketid.OIDCClient, error)
	RegisterOIDCClient(context.Context, pocketid.RegisterClientRequest) (*pocketid.OIDCClient, error)
	CreateOIDCClientSecret(context.Context, string) (string, error)
	UpdateOIDCClientAllowedUserGroups(context.Context, string, []string) (*pocketid.OIDCClient, error)
}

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

type Service struct {
	workspaceRoot string
	client        pocketIDOwnerClient
	domainRuntime domainRuntimeHandoffRuntime
	now           func() time.Time
}

type Result struct {
	Binding        localevidence.OwnerRuntimeBinding
	EnrollmentPath string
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

func NewService(workspaceRoot string) (*Service, error) {
	absolute, err := filepath.Abs(workspaceRoot)
	if err != nil || strings.TrimSpace(workspaceRoot) == "" {
		return nil, errors.New("localowner: workspace root is required")
	}
	info, err := os.Lstat(absolute)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("localowner: workspace root must be an existing plain directory")
	}
	return &Service{workspaceRoot: filepath.Clean(absolute), domainRuntime: newDomainRuntimeHost(), now: time.Now}, nil
}

func newServiceForTest(workspaceRoot string, client pocketIDOwnerClient, now time.Time) *Service {
	return &Service{workspaceRoot: workspaceRoot, client: client, now: func() time.Time { return now }}
}

// errPocketIDRuntimeLost marks the one divergence a rollout may repair on its
// own: PocketID no longer holds a resource this workspace recorded, because the
// host's containers and volumes were removed underneath it. A resource that is
// present but different is never this error — that is a genuine conflict, and
// overwriting it would take an identity the workspace does not own.
var errPocketIDRuntimeLost = errors.New("localowner: PocketID no longer holds the recorded runtime identity")

// Realize creates the exact desired PocketID owner once, persists a private
// one-time passkey-enrollment URL, and records a secret-free signed binding to
// ownerRef and the step-ca certificate chain.
//
// A reset host answers as an empty PocketID: reachable, unbootstrapped, and
// without the subject, groups, or client the workspace recorded. Realize treats
// that as work to redo rather than as a reason to refuse, so re-running an
// install rebuilds the owner from the custody that survived on disk.
func (s *Service) Realize(ctx context.Context) (Result, error) {
	// An open domain change owns the custody until it is finished.
	if err := RequireNoOpenDomainChange(s.workspaceRoot); err != nil {
		return Result{}, err
	}
	// A resumed route transition must never reach owner/client recreation.
	owner, client, err := s.ready(ctx)
	if err != nil {
		return Result{}, err
	}
	if state, err := localevidence.LoadCloudSessionRouting(s.workspaceRoot); err == nil && state.Phase != "aborted" {
		if state.Phase != "active" {
			return Result{}, localevidence.CloudSessionRoutingDiagnostic(errors.New("cloud_session_transition_pending: resume stackkit address session-zone with the original zone"))
		}
		binding, err := s.Verify(ctx)
		if err == nil {
			if err := client.DisableOwnAccountEdit(ctx); err != nil {
				return Result{}, errors.New("localowner: PocketID own-account-edit policy update failed")
			}
			s.recordConfirmedOwnerEmail(ctx, client, owner, binding.PocketIDSubject)
		}
		return Result{Binding: binding}, err
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Result{}, err
	}
	// Admission runs before any recorded state is read: a rebuilt PocketID needs
	// its initial admin accepted again before the owner can be recreated.
	if err := verifyPocketIDAdmin(ctx, client); err != nil {
		return Result{}, err
	}
	recorded, loadErr := localevidence.LoadOwnerRuntimeBinding(s.workspaceRoot)
	switch {
	case loadErr == nil:
		result, realizeErr := s.realizeBoundOwner(ctx, client, owner, recorded)
		if realizeErr == nil {
			s.recordConfirmedOwnerEmail(ctx, client, owner, recorded.PocketIDSubject)
			return result, nil
		}
		if !errors.Is(realizeErr, errPocketIDRuntimeLost) {
			return Result{}, realizeErr
		}
		if err := localevidence.DiscardOwnerRuntimeBinding(s.workspaceRoot); err != nil {
			return Result{}, err
		}
	case !errors.Is(loadErr, localevidence.ErrOwnerRuntimeBindingMissing):
		return Result{}, loadErr
	}
	users, err := client.FindUsersByUsername(ctx, owner.PocketID.Username)
	if err != nil {
		return Result{}, errors.New("localowner: PocketID owner lookup failed")
	}
	if len(users) > 1 {
		return Result{}, errors.New("localowner: PocketID contains more than one exact owner username")
	}
	if len(users) == 1 {
		if err := validatePocketIDOwnerFields(owner, users[0]); err != nil {
			return Result{}, err
		}
	}
	groupIDs, err := ensureRequiredGroups(ctx, client)
	if err != nil {
		return Result{}, err
	}
	ownerGroupIDs, err := ownerMembershipGroupIDs(ctx, client)
	if err != nil {
		return Result{}, err
	}
	var subject string
	if len(users) == 0 {
		created, createErr := client.CreateUser(ctx, pocketid.CreateUserRequest{
			Username: owner.PocketID.Username, Email: owner.PocketID.Email,
			FirstName: owner.PocketID.DisplayName, DisplayName: owner.PocketID.DisplayName,
			IsAdmin: true, UserGroupIDs: append([]string(nil), ownerGroupIDs...),
		})
		if createErr != nil || created == nil || strings.TrimSpace(created.ID) == "" {
			return Result{}, errors.New("localowner: PocketID owner creation failed")
		}
		subject = created.ID
	} else {
		subject = users[0].ID
	}
	readback, err := client.GetUser(ctx, subject)
	if err != nil || readback == nil {
		return Result{}, errors.New("localowner: PocketID owner readback failed")
	}
	if err := validatePocketIDOwnerFields(owner, *readback); err != nil {
		return Result{}, err
	}
	if !hasRequiredGroups(readback.UserGroups) {
		completeGroupIDs := requiredAndExistingGroupIDs(ownerGroupIDs, readback.UserGroups)
		readback, err = client.UpdateUserGroups(ctx, subject, completeGroupIDs)
		if err != nil || readback == nil {
			return Result{}, errors.New("localowner: PocketID owner group binding failed")
		}
	}
	if err := validatePocketIDOwner(owner, *readback); err != nil {
		return Result{}, err
	}
	if err := s.realizeTinyAuthPocketIDBinding(ctx, client, owner, groupIDs); err != nil {
		return Result{}, err
	}
	token, err := passkeylink.Issue(ctx, s.workspaceRoot, client, subject, ownerEnrollmentTTL)
	if err != nil || strings.TrimSpace(token) == "" {
		return Result{}, enrollmentFailure(err)
	}
	expiresAt := s.now().UTC().Add(ownerEnrollmentTTL).Truncate(time.Second)
	address, err := localevidence.LocalIdentityRuntimeAddress(s.workspaceRoot)
	if err != nil {
		return Result{}, err
	}
	enrollmentPath, err := localevidence.PersistPocketIDOwnerEnrollment(
		s.workspaceRoot,
		localevidence.PocketIDOwnerEnrollment{
			OwnerRef: owner.OwnerRef, PocketIDSubject: subject,
			SetupURL:  pocketid.ActivationURL(address.PocketIDOrigin(), token),
			ExpiresAt: expiresAt,
		},
	)
	if err != nil {
		return Result{}, err
	}
	binding, err := localevidence.EstablishOwnerRuntimeBinding(
		s.workspaceRoot,
		localevidence.OwnerRuntimeObservation{
			PocketIDSubject: subject, Username: readback.Username,
			Email: readback.Email, DisplayName: effectiveDisplayName(*readback),
			Groups: pocketIDGroupNames(readback.UserGroups),
		},
	)
	if err != nil {
		return Result{}, err
	}
	if err := client.DisableOwnAccountEdit(ctx); err != nil {
		return Result{}, errors.New("localowner: PocketID own-account-edit policy update failed")
	}
	if err := s.ensureConfiguredImmichUserClaims(ctx, client); err != nil {
		return Result{}, err
	}
	s.recordConfirmedOwnerEmail(ctx, client, owner, subject)
	return Result{Binding: binding, EnrollmentPath: enrollmentPath}, nil
}

// realizeBoundOwner confirms that the runtime still carries the exact owner,
// groups, and TinyAuth client this workspace already recorded. It reports
// errPocketIDRuntimeLost when the runtime simply no longer has them, which the
// caller repairs by rebuilding rather than by refusing the rollout.
func (s *Service) realizeBoundOwner(
	ctx context.Context,
	client pocketIDOwnerClient,
	owner localevidence.OwnerCustody,
	binding localevidence.OwnerRuntimeBinding,
) (Result, error) {
	if err := s.verifyBoundOwner(ctx, client, owner, binding); err != nil {
		return Result{}, err
	}
	groupIDs, err := exactRequiredGroupIDs(ctx, client)
	if err != nil {
		return Result{}, err
	}
	if err := s.realizeTinyAuthPocketIDBinding(ctx, client, owner, groupIDs); err != nil {
		return Result{}, err
	}
	// Households that predate per-app grants keep their access: the open group
	// is created and seeded with the existing members before any app client or
	// route ACL admits by it.
	if err := seedHouseholdOpenGroupForExistingMembers(ctx, client); err != nil {
		return Result{}, err
	}
	if err := client.DisableOwnAccountEdit(ctx); err != nil {
		return Result{}, errors.New("localowner: PocketID own-account-edit policy update failed")
	}
	if err := s.ensureConfiguredImmichUserClaims(ctx, client); err != nil {
		return Result{}, err
	}
	return Result{
		Binding:        binding,
		EnrollmentPath: filepath.Join(s.workspaceRoot, filepath.FromSlash(ownerEnrollmentRelPath)),
	}, nil
}

// Verify performs only authenticated readback. It verifies custody and the
// signed binding before any network request and never creates or updates a
// PocketID resource.
func (s *Service) Verify(ctx context.Context) (localevidence.OwnerRuntimeBinding, error) {
	return s.verifyOwnerRuntime(ctx, true)
}

// The retired-domain bridge may read the prior confidential client before
// enabling PKCE in place. Ordinary verification always requires current policy.
func (s *Service) verifyOwnerRuntime(ctx context.Context, requirePKCE bool) (localevidence.OwnerRuntimeBinding, error) {
	owner, client, err := s.ready(ctx)
	if err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	binding, err := localevidence.LoadOwnerRuntimeBinding(s.workspaceRoot)
	if err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	if err := s.verifyBoundOwnerRuntime(ctx, owner, client, binding, requirePKCE); err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	return binding, nil
}

func (s *Service) verifyBoundOwnerRuntime(
	ctx context.Context,
	owner localevidence.OwnerCustody,
	client pocketIDOwnerClient,
	binding localevidence.OwnerRuntimeBinding,
	requirePKCE bool,
) error {
	if err := verifyPocketIDAdmin(ctx, client); err != nil {
		return err
	}
	if err := s.verifyBoundOwner(ctx, client, owner, binding); err != nil {
		return err
	}
	groupIDs, err := exactRequiredGroupIDs(ctx, client)
	if err != nil {
		return err
	}
	return s.verifyTinyAuthPocketIDBindingPolicy(ctx, client, owner, groupIDs, requirePKCE)
}

// realizeTinyAuthPocketIDBinding is ensureTinyAuthPocketIDBinding for a
// rollout, which recreates TinyAuth afterwards and may therefore renew its
// credential. Without a record that verifies nobody holds a usable secret, and
// damaged custody never blocks the rollout for good: a client this home's own
// Pocket ID still has goes with every secret it had, what is left of the
// custody is discarded, and both are made again. Pocket ID has accepted this
// home's admin key and holds its exact owner by then. Custody that verifies but
// is not private gets its mode back and keeps the client. Custody of another
// owner, another account or a joined server is refused and stays.
func (s *Service) realizeTinyAuthPocketIDBinding(
	ctx context.Context,
	client pocketIDOwnerClient,
	owner localevidence.OwnerCustody,
	groupIDs []string,
) error {
	if err := localevidence.RemoveTinyAuthPocketIDStaging(s.workspaceRoot); err != nil {
		return err
	}
	_, loadErr := localevidence.LoadBasementTinyAuthPocketIDBinding(s.workspaceRoot)
	if errors.Is(loadErr, localevidence.ErrTinyAuthCustodyNotPrivate) {
		slog.Warn("the sign-in custody was readable for other accounts; its mode is 0600 again and the client is kept", "client", localevidence.TinyAuthPocketIDClientID)
		if err := localevidence.MakeBasementTinyAuthPocketIDBindingPrivate(s.workspaceRoot); err != nil {
			return err
		}
	}
	damaged := errors.Is(loadErr, localevidence.ErrTinyAuthCustodyDamaged)
	if damaged || errors.Is(loadErr, localevidence.ErrTinyAuthPocketIDBindingMissing) {
		if damaged {
			slog.Warn("the damaged sign-in custody is discarded", "client", localevidence.TinyAuthPocketIDClientID, "reason", loadErr)
		}
		if err := removeUnusableTinyAuthClient(ctx, client, localevidence.TinyAuthPocketIDClientID); err != nil {
			return err
		}
		if err := localevidence.DiscardBasementTinyAuthPocketIDBinding(s.workspaceRoot); err != nil {
			return err
		}
	}
	// A domain change that ended while Pocket ID did not answer left it the
	// address of the other domain. What this cannot settle is refused below.
	_ = s.settlePendingCallback(ctx)
	if err := s.ensureTinyAuthPocketIDBinding(ctx, client, owner, groupIDs); err != nil {
		return err
	}
	return s.removeWorkspaceFile(pendingCallbackPath)
}

// removeUnusableTinyAuthClient deletes a client whose secret this home holds no
// verified copy of, so that none of its secrets stays valid.
func removeUnusableTinyAuthClient(ctx context.Context, client pocketIDOwnerClient, clientID string) error {
	if _, err := client.GetOIDCClient(ctx, clientID); errors.Is(err, pocketid.ErrNotFound) {
		return nil
	} else if err != nil {
		return errors.New("localowner: Pocket ID TinyAuth client readback failed")
	}
	remover, ok := client.(oidcClientRemover)
	if !ok {
		return errors.New("localowner: Pocket ID cannot remove a TinyAuth client without a usable secret")
	}
	slog.Warn("a TinyAuth sign-in client without a usable secret is removed from Pocket ID and registered again", "client", clientID)
	if err := remover.DeleteOIDCClient(ctx, clientID); err != nil {
		return errors.New("localowner: Pocket ID did not remove a TinyAuth client without a usable secret")
	}
	return nil
}

func (s *Service) ensureTinyAuthPocketIDBinding(
	ctx context.Context,
	client pocketIDOwnerClient,
	owner localevidence.OwnerCustody,
	groupIDs []string,
) error {
	_, loadErr := localevidence.LoadBasementTinyAuthPocketIDBinding(s.workspaceRoot)
	switch {
	case loadErr == nil:
		if err := s.convergeTinyAuthPKCE(ctx, client, groupIDs); err != nil {
			return err
		}
		verifyErr := s.verifyTinyAuthPocketIDBinding(ctx, client, owner, groupIDs)
		if verifyErr == nil {
			return nil
		}
		if !errors.Is(verifyErr, errPocketIDRuntimeLost) {
			return verifyErr
		}
		// The recorded secret only authenticates against the client that issued
		// it, so a runtime that lost the client makes this custody unusable.
		if err := localevidence.DiscardBasementTinyAuthPocketIDBinding(s.workspaceRoot); err != nil {
			return err
		}
	case !errors.Is(loadErr, localevidence.ErrTinyAuthPocketIDBindingMissing):
		return loadErr
	}
	address, err := localevidence.LocalIdentityRuntimeAddress(s.workspaceRoot)
	if err != nil {
		return err
	}
	callbackURL := localevidence.TinyAuthPocketIDCallbackURL(address)
	oidcClient, err := client.GetOIDCClient(ctx, localevidence.TinyAuthPocketIDClientID)
	var secret string
	if errors.Is(err, pocketid.ErrNotFound) {
		oidcClient, err = client.RegisterOIDCClient(ctx, pocketid.RegisterClientRequest{
			ID: localevidence.TinyAuthPocketIDClientID, Name: tinyAuthClientName,
			CallbackURLs: []string{callbackURL},
			IsPublic:     false, PkceEnabled: true, IsGroupRestricted: true, SkipConsent: true,
		})
		if err == nil && oidcClient != nil {
			secret = oidcClient.Secret
		}
	} else if err == nil {
		if oidcClient == nil || oidcClient.ID != localevidence.TinyAuthPocketIDClientID {
			return errors.New("localowner: PocketID TinyAuth client identity differs")
		}
		if oidcClient.Name != tinyAuthClientName || !slices.Equal(oidcClient.CallbackURLs, []string{callbackURL}) ||
			oidcClient.IsPublic || !oidcClient.PkceEnabled || !oidcClient.IsGroupRestricted || !oidcClient.SkipConsent {
			updater, ok := client.(oidcClientUpdater)
			if !ok {
				return errors.New("localowner: PocketID TinyAuth client differs and cannot be converged")
			}
			oidcClient, err = updater.UpdateOIDCClient(ctx, localevidence.TinyAuthPocketIDClientID, pocketid.RegisterClientRequest{
				Name: tinyAuthClientName, CallbackURLs: []string{callbackURL},
				IsPublic: false, PkceEnabled: true, IsGroupRestricted: true, SkipConsent: true,
			})
		}
		if err != nil {
			return errors.New("localowner: PocketID TinyAuth client update failed")
		}
		secret, err = client.CreateOIDCClientSecret(ctx, localevidence.TinyAuthPocketIDClientID)
	}
	if err != nil || oidcClient == nil || strings.TrimSpace(secret) == "" {
		return errors.New("localowner: PocketID TinyAuth client registration failed")
	}
	if _, err := client.UpdateOIDCClientAllowedUserGroups(
		ctx, localevidence.TinyAuthPocketIDClientID, append([]string(nil), groupIDs...),
	); err != nil {
		return errors.New("localowner: PocketID TinyAuth group binding failed")
	}
	if _, err := localevidence.BindBasementTinyAuthPocketID(
		s.workspaceRoot,
		localevidence.TinyAuthPocketIDBindingRequest{
			ClientID:     localevidence.TinyAuthPocketIDClientID,
			ClientSecret: secret, GroupIDs: append([]string(nil), groupIDs...),
		},
	); err != nil {
		return err
	}
	return s.verifyTinyAuthPocketIDBinding(ctx, client, owner, groupIDs)
}

// convergeTinyAuthPKCE gives the exact client of an earlier release PKCE and
// lets the home's own sign-in pass without a consent page. Any other client is
// left for the verification to refuse.
func (s *Service) convergeTinyAuthPKCE(ctx context.Context, client pocketIDOwnerClient, groupIDs []string) error {
	binding, err := localevidence.LoadBasementTinyAuthPocketIDBinding(s.workspaceRoot)
	if err != nil {
		return err
	}
	callback, err := localevidence.EffectiveTinyAuthCallbackURL(s.workspaceRoot)
	if err != nil {
		return err
	}
	current, err := client.GetOIDCClient(ctx, binding.ClientID)
	if err != nil || current == nil || (current.PkceEnabled && current.SkipConsent) {
		return nil
	}
	if current.ID != localevidence.TinyAuthPocketIDClientID || current.Name != tinyAuthClientName ||
		!slices.Equal(current.CallbackURLs, []string{callback}) ||
		current.IsPublic || !current.IsGroupRestricted ||
		!samePocketIDGroupIDs(current.AllowedUserGroups, groupIDs) {
		return nil
	}
	updater, ok := client.(oidcClientUpdater)
	if !ok {
		return errors.New("localowner: PocketID TinyAuth client cannot enable PKCE")
	}
	settings := current.Settings()
	settings.PkceEnabled, settings.SkipConsent = true, true
	_, err = updater.UpdateOIDCClient(ctx, current.ID, settings)
	if err != nil {
		return errors.New("localowner: PocketID TinyAuth PKCE update failed")
	}
	return nil
}

func (s *Service) verifyTinyAuthPocketIDBinding(
	ctx context.Context,
	client pocketIDOwnerClient,
	owner localevidence.OwnerCustody,
	groupIDs []string,
) error {
	return s.verifyTinyAuthPocketIDBindingPolicy(ctx, client, owner, groupIDs, true)
}

func (s *Service) verifyTinyAuthPocketIDBindingPolicy(
	ctx context.Context, client pocketIDOwnerClient, owner localevidence.OwnerCustody,
	groupIDs []string, requirePKCE bool,
) error {
	binding, err := localevidence.LoadBasementTinyAuthPocketIDBinding(s.workspaceRoot)
	if err != nil {
		return err
	}
	callback, err := localevidence.EffectiveTinyAuthCallbackURL(s.workspaceRoot)
	if err != nil {
		return err
	}
	oidcClient, err := client.GetOIDCClient(ctx, binding.ClientID)
	if errors.Is(err, pocketid.ErrNotFound) {
		return errPocketIDRuntimeLost
	}
	return tinyAuthBindingDiagnostic(oidcClient, err, binding, owner,
		callback, groupIDs, requirePKCE)
}

func ownerMembershipGroupIDs(ctx context.Context, client pocketIDOwnerClient) ([]string, error) {
	result := make([]string, 0, 2)
	for _, name := range []string{"admins", "owners"} {
		id, err := client.GetGroupIDByName(ctx, name)
		if err != nil {
			return nil, errors.New("localowner: PocketID did not answer the question for its groups; try again when the server is less busy")
		}
		if strings.TrimSpace(id) == "" {
			return nil, errors.New("localowner: required PocketID group is missing")
		}
		result = append(result, id)
	}
	sort.Strings(result)
	return result, nil
}

func exactRequiredGroupIDs(ctx context.Context, client pocketIDOwnerClient) ([]string, error) {
	result := make([]string, 0, 3)
	for _, name := range []string{"admins", "owners", "household"} {
		id, err := client.GetGroupIDByName(ctx, name)
		if err != nil {
			return nil, errors.New("localowner: PocketID did not answer the question for its groups; try again when the server is less busy")
		}
		if strings.TrimSpace(id) == "" {
			return nil, errors.New("localowner: required PocketID group is missing")
		}
		result = append(result, id)
	}
	sort.Strings(result)
	return result, nil
}

func samePocketIDGroupIDs(groups []pocketid.UserGroup, want []string) bool {
	got := make([]string, 0, len(groups))
	for _, group := range groups {
		got = append(got, group.ID)
	}
	sort.Strings(got)
	return slices.Equal(got, sortedCopy(want))
}

func sortedCopy(input []string) []string {
	result := append([]string(nil), input...)
	sort.Strings(result)
	return result
}

func (s *Service) ready(ctx context.Context) (localevidence.OwnerCustody, pocketIDOwnerClient, error) {
	if ctx == nil {
		return localevidence.OwnerCustody{}, nil, errors.New("localowner: context is required")
	}
	if err := ctx.Err(); err != nil {
		return localevidence.OwnerCustody{}, nil, err
	}
	if s == nil || s.workspaceRoot == "" || s.now == nil {
		return localevidence.OwnerCustody{}, nil, errors.New("localowner: service is not initialized")
	}
	owner, err := localevidence.LoadOwnerCustody(s.workspaceRoot)
	if err != nil {
		return localevidence.OwnerCustody{}, nil, err
	}
	key, err := localevidence.ReadBasementRuntimePocketIDAdminKey(s.workspaceRoot)
	if err != nil {
		return localevidence.OwnerCustody{}, nil, err
	}
	client := s.client
	if client == nil {
		pocketClient := pocketid.NewClient(pocketIDLocalAPI, key)
		pocketClient.AuthorityLock = localevidence.PocketIDConfigurationLock(s.workspaceRoot)
		client = pocketClient
	}
	return owner, client, nil
}

func verifyPocketIDAdmin(ctx context.Context, client pocketIDOwnerClient) error {
	if err := client.WaitHealthy(ctx, pocketIDHealthTimeout); err != nil {
		return errors.New("localowner: PocketID is not healthy")
	}
	if _, err := client.BootstrapInitialAdmin(ctx, "", "", ""); err != nil &&
		!errors.Is(err, pocketid.ErrAlreadyBootstrapped) {
		return errors.New("localowner: PocketID rejected local bootstrap custody")
	}
	return nil
}

func ensureRequiredGroups(ctx context.Context, client pocketIDOwnerClient) ([]string, error) {
	required := []struct {
		name, friendly string
	}{{"admins", "Admins"}, {"owners", "Owners"}, {"household", "Household"}}
	ids := make([]string, 0, len(required))
	for _, group := range required {
		id, err := client.GetGroupIDByName(ctx, group.name)
		if err != nil {
			return nil, errors.New("localowner: PocketID group lookup failed")
		}
		if id == "" {
			created, createErr := client.CreateUserGroup(ctx, pocketid.CreateUserGroupRequest{
				Name: group.name, FriendlyName: group.friendly,
			})
			if errors.Is(createErr, pocketid.ErrAlreadyExists) {
				id, createErr = client.GetGroupIDByName(ctx, group.name)
			}
			if id != "" && createErr == nil {
				ids = append(ids, id)
				continue
			}
			if createErr != nil || created == nil || created.ID == "" || created.Name != group.name {
				return nil, errors.New("localowner: PocketID group creation failed")
			}
			id = created.ID
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

func (s *Service) verifyBoundOwner(
	ctx context.Context,
	client pocketIDOwnerClient,
	owner localevidence.OwnerCustody,
	binding localevidence.OwnerRuntimeBinding,
) error {
	user, err := client.GetUser(ctx, binding.PocketIDSubject)
	if errors.Is(err, pocketid.ErrNotFound) {
		return errPocketIDRuntimeLost
	}
	if err != nil || user == nil || user.ID != binding.PocketIDSubject {
		return errors.New("localowner: bound PocketID subject readback failed")
	}
	if err := validatePocketIDOwner(owner, *user); err != nil {
		return err
	}
	if binding.PocketIDUsername != user.Username ||
		binding.PocketIDEmail != user.Email ||
		binding.PocketIDDisplayName != effectiveDisplayName(*user) {
		return errors.New("localowner: PocketID subject differs from signed owner runtime binding")
	}
	return nil
}

func validatePocketIDOwner(owner localevidence.OwnerCustody, user pocketid.User) error {
	if err := validatePocketIDOwnerFields(owner, user); err != nil {
		return err
	}
	if !hasRequiredGroups(user.UserGroups) {
		return errors.New("localowner: PocketID owner lacks required owner groups")
	}
	return nil
}

func validatePocketIDOwnerFields(owner localevidence.OwnerCustody, user pocketid.User) error {
	if strings.TrimSpace(user.ID) == "" ||
		user.Username != owner.PocketID.Username ||
		user.Email != owner.PocketID.Email ||
		effectiveDisplayName(user) != owner.PocketID.DisplayName ||
		!user.IsAdmin || user.Disabled {
		return errors.New("localowner: PocketID owner differs from desired local projection")
	}
	return nil
}

func effectiveDisplayName(user pocketid.User) string {
	if strings.TrimSpace(user.DisplayName) != "" {
		return strings.TrimSpace(user.DisplayName)
	}
	return strings.TrimSpace(user.FirstName)
}

func hasRequiredGroups(groups []pocketid.UserGroup) bool {
	names := pocketIDGroupNames(groups)
	return slices.Contains(names, "admins") && slices.Contains(names, "owners")
}

func pocketIDGroupNames(groups []pocketid.UserGroup) []string {
	names := make([]string, 0, len(groups))
	for _, group := range groups {
		if strings.TrimSpace(group.Name) != "" {
			names = append(names, group.Name)
		}
	}
	sort.Strings(names)
	return slices.Compact(names)
}

func requiredAndExistingGroupIDs(required []string, existing []pocketid.UserGroup) []string {
	ids := append([]string(nil), required...)
	for _, group := range existing {
		if strings.TrimSpace(group.ID) != "" {
			ids = append(ids, group.ID)
		}
	}
	sort.Strings(ids)
	return slices.Compact(ids)
}

var _ pocketIDOwnerClient = (*pocketid.Client)(nil)
