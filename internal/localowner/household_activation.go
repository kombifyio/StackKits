package localowner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/passkeylink"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

// ErrExpiredInvitationApprovalRequired refuses reissuing an expired household
// invitation until the owner explicitly approves the reissue and the prior
// invitation has been invalidated first.
var ErrExpiredInvitationApprovalRequired = applicationlifecycle.ErrExpiredInvitationApprovalRequired

// householdActivationRecord keeps the last enrollment link of one member, so
// a new link can retire it and detect expired reissues. Pocket ID has no call
// that lists or revokes them.
type householdActivationRecord struct {
	Subject   string    `json:"subject"`
	Token     string    `json:"token,omitempty"`
	ExpiresAt time.Time `json:"expiresAt,omitempty"`
	RetiredID string    `json:"retiredId,omitempty"`
}

func householdActivationPath(subject string) string {
	key := sha256.Sum256([]byte(subject))
	return householdCustodyDir + "/household-activation-" + hex.EncodeToString(key[:]) + ".json"
}

// issueHouseholdActivation reconciles the exact Pocket ID subject and the
// acknowledged token in private custody. Pocket ID does not expose a token
// lookup, and a lost create response is never added to the local passkey-link
// list so it cannot register a passkey; failed creates remain retryable when
// readback confirms no persisted active invitation record.
func (s *Service) issueHouseholdActivation(ctx context.Context, client pocketIDOwnerClient, subject string, approveExpired bool) (householdActivationRecord, error) {
	var observed householdActivationRecord
	var approval *applicationlifecycle.ExpiredInvitationReissueApproval
	if approveExpired {
		approval = &applicationlifecycle.ExpiredInvitationReissueApproval{Approved: true, ApproverRef: "local-owner"}
	}
	store := applicationlifecycle.Store{Workspace: s.workspaceRoot}
	_, err := store.ReconcileCheckpointedSetup(ctx, applicationlifecycle.CheckpointedSetupRequest{
		Scope: applicationlifecycle.SetupOperationScope{
			ActionRef: "household-passkey-enrollment", TargetRef: "pocketid", SubjectKey: subject,
		},
		Now: s.now, ReissueApproval: approval, ReplaceActiveInvitation: true, IdempotentInvalidation: true, RetryableCreate: true,
		Observe: func(ctx context.Context) (applicationlifecycle.RemoteSetupObservation, error) {
			user, err := client.GetUser(ctx, subject)
			if err != nil {
				return applicationlifecycle.RemoteSetupObservation{}, err
			}
			if user == nil || user.ID != subject || user.Disabled || !manageableHouseholdMember(*user) {
				return applicationlifecycle.RemoteSetupObservation{Kind: applicationlifecycle.RemoteStateAmbiguous, Detail: "household invitation subject could not be verified"}, nil
			}
			record, exists, err := s.loadHouseholdActivation(subject)
			observed = record
			if err != nil || !exists {
				return applicationlifecycle.RemoteSetupObservation{Kind: applicationlifecycle.RemoteStateAbsent}, err
			}
			if record.RetiredID != "" {
				return applicationlifecycle.RemoteSetupObservation{Kind: applicationlifecycle.RemoteStateAbsent, InvalidatedInvitationID: record.RetiredID}, nil
			}
			kind := applicationlifecycle.RemoteStatePresent
			if record.expired(s.now()) {
				kind = applicationlifecycle.RemoteStateExpiredInvitation
			}
			return applicationlifecycle.RemoteSetupObservation{
				Kind: kind, AccountRef: subject, InvitationID: record.invitationID(), ExpiresAt: record.ExpiresAt,
			}, nil
		},
		Invalidate: func(ctx context.Context, priorID string) error {
			if observed.invitationID() != priorID {
				return errors.New("localowner: prior household link identity changed")
			}
			if err := client.RetireOneTimeAccessToken(ctx, observed.Token); err != nil {
				return errors.New("localowner: the previous household link could not be retired; retry")
			}
			passkeylink.Forget(s.workspaceRoot, observed.Token)
			return s.saveHouseholdActivation(householdActivationRecord{Subject: subject, RetiredID: priorID})
		},
		Mutate: func(ctx context.Context) (applicationlifecycle.RemoteMutationResult, error) {
			record, err := s.createHouseholdActivation(ctx, client, subject)
			if err != nil {
				return applicationlifecycle.RemoteMutationResult{}, err
			}
			return applicationlifecycle.RemoteMutationResult{AccountRef: subject, InvitationID: record.invitationID()}, nil
		},
	})
	if err != nil {
		return householdActivationRecord{}, err
	}
	if !passkeylink.Allowed(s.workspaceRoot, observed.Token) {
		return householdActivationRecord{}, fmt.Errorf("%w: household link is missing passkey enrollment custody", applicationlifecycle.ErrManualRecoveryRequired)
	}
	return observed, nil
}

func (record householdActivationRecord) invitationID() string {
	digest := sha256.Sum256([]byte(record.Token))
	return "sha256:" + hex.EncodeToString(digest[:])
}

func (record householdActivationRecord) expired(now time.Time) bool {
	return record.ExpiresAt.IsZero() || !now.Before(record.ExpiresAt)
}

func (s *Service) createHouseholdActivation(ctx context.Context, client pocketIDOwnerClient, subject string) (householdActivationRecord, error) {
	token, err := passkeylink.Issue(ctx, s.workspaceRoot, client, subject, ownerEnrollmentTTL)
	if err != nil || strings.TrimSpace(token) == "" {
		var refused *pocketid.HTTPError
		if errors.As(err, &refused) {
			switch refused.StatusCode {
			case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests:
				return householdActivationRecord{}, fmt.Errorf("localowner: Pocket ID refused enrollment (HTTP %d): %w", refused.StatusCode, applicationlifecycle.ErrSetupMutationRejected)
			}
			return householdActivationRecord{}, fmt.Errorf("localowner: Pocket ID enrollment temporarily failed (HTTP %d); retry", refused.StatusCode)
		}
		if err != nil {
			return householdActivationRecord{}, fmt.Errorf("localowner: household enrollment creation failed: %w", err)
		}
		return householdActivationRecord{}, errors.New("localowner: household enrollment creation failed")
	}
	recorded := false
	defer func() {
		if !recorded {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			_ = client.RetireOneTimeAccessToken(cleanup, token)
			passkeylink.Forget(s.workspaceRoot, token)
		}
	}()
	expiresAt := s.now().UTC().Add(ownerEnrollmentTTL).Truncate(time.Second)
	record := householdActivationRecord{Subject: subject, Token: token, ExpiresAt: expiresAt}
	if err := s.saveHouseholdActivation(record); err != nil {
		return householdActivationRecord{}, err
	}
	recorded = true
	return record, nil
}

func (s *Service) saveHouseholdActivation(record householdActivationRecord) error {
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
	name := householdActivationPath(record.Subject)
	if _, err := view.WriteAtomic0600(name, raw); err != nil {
		return fmt.Errorf("record household enrollment custody: %w", err)
	}
	return localevidence.HandCustodyFileToOwner(filepath.Join(s.workspaceRoot, filepath.FromSlash(name)))
}

func (s *Service) loadHouseholdActivation(subject string) (householdActivationRecord, bool, error) {
	root, err := confinedfs.Open(s.workspaceRoot)
	if err != nil {
		return householdActivationRecord{}, false, err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return householdActivationRecord{}, false, err
	}
	defer tx.Close()
	raw, _, err := tx.ReadStableBounded(householdActivationPath(subject), 4096)
	if errors.Is(err, os.ErrNotExist) {
		return householdActivationRecord{}, false, nil
	}
	if err != nil {
		return householdActivationRecord{}, false, err
	}
	var previous householdActivationRecord
	if json.Unmarshal(raw, &previous) != nil || previous.Subject != subject ||
		(strings.TrimSpace(previous.Token) == "") == (previous.RetiredID == "") {
		return householdActivationRecord{}, false, errors.New("localowner: household activation custody is invalid")
	}
	return previous, true, nil
}

func (s *Service) requireExpiredHouseholdApproval(subject string, approveExpired bool) error {
	previous, exists, err := s.loadHouseholdActivation(subject)
	if err != nil || !exists {
		return err
	}
	if previous.RetiredID == "" && previous.expired(s.now()) && !approveExpired {
		return fmt.Errorf("%w; use --approve-expired-reissue to approve it", ErrExpiredInvitationApprovalRequired)
	}
	return nil
}

// forgetHouseholdActivation drops the record of a removed member. Deleting the
// account already ended the link.
func (s *Service) forgetHouseholdActivation(subject string) {
	root, err := confinedfs.Open(s.workspaceRoot)
	if err != nil {
		return
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return
	}
	defer tx.Close()
	name := householdActivationPath(subject)
	if info, err := tx.Lstat(name); err == nil && info.Mode().IsRegular() {
		_ = tx.RemoveRegularFile(name, info)
	}
}
