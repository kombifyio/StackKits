package localowner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/passkeylink"
	"github.com/kombifyio/stackkits/internal/pocketid"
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
