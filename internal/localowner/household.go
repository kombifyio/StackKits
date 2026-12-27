package localowner

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

const householdGroupName = "household"

// HouseholdUser is one non-owner PocketID subject in the household group.
type HouseholdUser struct {
	// Subject is the member's Pocket ID subject.
	Subject     string
	Username    string
	Email       string
	DisplayName string
	Status      string
	ExpiresAt   time.Time
	SetupURL    string
	// Access is the member's app grant; the zero value admits every app.
	Access HouseholdAppAccess
}

// HouseholdUserSpec is the owner-supplied identity for one household member.
type HouseholdUserSpec struct {
	Username    string
	Email       string
	DisplayName string
	// Access defaults to every app, as before per-app grants.
	Access HouseholdAppAccess
	// ApproveExpiredReissue explicitly authorizes invalidating and reissuing a
	// prior expired household invitation. Without it, reissuing an expired
	// invitation fails closed.
	ApproveExpiredReissue bool
}

// AddHouseholdUser creates a non-admin PocketID subject in the household
// group and returns a one-time passkey enrollment URL. Owners, admins and
// break-glass identities are refused.
func (s *Service) AddHouseholdUser(ctx context.Context, spec HouseholdUserSpec) (HouseholdUser, error) {
	owner, client, err := s.ready(ctx)
	if err != nil {
		return HouseholdUser{}, err
	}
	if err := verifyPocketIDAdmin(ctx, client); err != nil {
		return HouseholdUser{}, err
	}
	username := strings.TrimSpace(spec.Username)
	email := strings.TrimSpace(spec.Email)
	if username == "" || email == "" || strings.ContainsAny(username, "/?#") {
		return HouseholdUser{}, errors.New("localowner: household user requires username and email")
	}
	if username == owner.PocketID.Username || email == owner.PocketID.Email {
		return HouseholdUser{}, errors.New("localowner: household user cannot reuse the owner identity")
	}
	access, err := normalizeHouseholdAccess(spec.Access)
	if err != nil {
		return HouseholdUser{}, err
	}
	displayName := strings.TrimSpace(spec.DisplayName)
	if displayName == "" {
		displayName = username
	}
	if _, err := ensureRequiredGroups(ctx, client); err != nil {
		return HouseholdUser{}, err
	}
	if _, err := ensureHouseholdOpenGroup(ctx, client); err != nil {
		return HouseholdUser{}, err
	}
	householdID, err := client.GetGroupIDByName(ctx, householdGroupName)
	if err != nil || strings.TrimSpace(householdID) == "" {
		return HouseholdUser{}, errors.New("localowner: household group is missing")
	}
	if err := s.ensureKombifyLinkClient(ctx); err != nil {
		return HouseholdUser{}, err
	}
	existing, err := client.FindUsersByUsername(ctx, username)
	if err != nil {
		return HouseholdUser{}, errors.New("localowner: household user lookup failed")
	}
	if len(existing) > 0 {
		if len(existing) != 1 || existing[0].Disabled || !manageableHouseholdMember(existing[0]) ||
			existing[0].Email != email || effectiveDisplayName(existing[0]) != displayName {
			return HouseholdUser{}, errors.New("localowner: household username already exists")
		}
		credentials, credentialErr := client.ListUserWebAuthnCredentials(ctx, existing[0].ID)
		if credentialErr != nil {
			return HouseholdUser{}, errors.New("localowner: household passkey readback failed")
		}
		status := "pending"
		active, migrated, err := s.passkeyActive(existing[0].ID, credentials)
		if err != nil {
			return HouseholdUser{}, err
		}
		if active {
			status = "active"
		}
		if status == "pending" {
			// Check expired-invitation approval before mutating any grant or
			// issuing a replacement link so an unapproved retry changes nothing.
			if err := s.requireExpiredHouseholdApproval(existing[0].ID, spec.ApproveExpiredReissue); err != nil {
				return HouseholdUser{}, err
			}
		}
		effectiveAccess := householdAccessOf(existing[0])
		if access.Scoped {
			if err := s.applyHouseholdAccess(ctx, client, existing[0], access); err != nil {
				return HouseholdUser{}, err
			}
			// applyHouseholdAccess verified the new groups. The lookup above
			// still holds the pre-invitation grant.
			effectiveAccess = access
		}
		if err := s.ensureConfiguredImmichUserClaims(ctx, client); err != nil {
			return HouseholdUser{}, err
		}
		user := HouseholdUser{Subject: existing[0].ID, Username: username, Email: email, DisplayName: displayName, Status: status, Access: effectiveAccess}
		if status == "pending" {
			// A member who never enrolled a passkey gets a fresh one-time setup
			// link on a re-sent invite, retiring the prior link first. Reissuing
			// an expired invitation requires explicit approval and prior
			// invalidation.
			if migrated {
				if err := s.beginDomainReenrollment(ctx, client, existing[0].ID); err != nil {
					return HouseholdUser{}, err
				}
			}
			link, err := s.issueHouseholdActivation(ctx, client, existing[0].ID, spec.ApproveExpiredReissue)
			if err != nil {
				return HouseholdUser{}, err
			}
			address, err := localevidence.LocalIdentityRuntimeAddress(s.workspaceRoot)
			if err != nil {
				return HouseholdUser{}, err
			}
			user.ExpiresAt = link.ExpiresAt
			user.SetupURL = pocketid.ActivationURL(address.PocketIDOrigin(), link.Token)
		}
		return user, nil
	}
	accessIDs, err := householdAccessGroupIDs(ctx, client, access)
	if err != nil {
		return HouseholdUser{}, err
	}
	created, err := client.CreateUser(ctx, pocketid.CreateUserRequest{
		Username: username, Email: email, FirstName: displayName, DisplayName: displayName,
		IsAdmin: false, UserGroupIDs: append([]string{householdID}, accessIDs...),
	})
	if err != nil || created == nil || strings.TrimSpace(created.ID) == "" {
		return HouseholdUser{}, errors.New("localowner: household user creation failed")
	}
	readback, err := client.GetUser(ctx, created.ID)
	if err != nil || readback == nil || readback.Disabled || !manageableHouseholdMember(*readback) {
		return HouseholdUser{}, errors.New("localowner: household user readback failed")
	}
	if !sameAccess(householdAccessOf(*readback), access) {
		return HouseholdUser{}, errors.New("localowner: household app grant readback failed")
	}
	if access.Scoped {
		if err := s.convergeHouseholdAppClients(ctx, client); err != nil {
			return HouseholdUser{}, err
		}
	}
	tinyAuthIDs, err := exactRequiredGroupIDs(ctx, client)
	if err != nil {
		return HouseholdUser{}, err
	}
	if err := s.ensureTinyAuthPocketIDBinding(ctx, client, owner, tinyAuthIDs); err != nil {
		return HouseholdUser{}, err
	}
	if err := s.ensureConfiguredImmichUserClaims(ctx, client); err != nil {
		return HouseholdUser{}, err
	}
	if err := s.beginDomainReenrollment(ctx, client, created.ID); err != nil {
		return HouseholdUser{}, err
	}
	link, err := s.issueHouseholdActivation(ctx, client, created.ID, false)
	if err != nil {
		return HouseholdUser{}, err
	}
	address, err := localevidence.LocalIdentityRuntimeAddress(s.workspaceRoot)
	if err != nil {
		return HouseholdUser{}, err
	}
	return HouseholdUser{
		Subject: readback.ID, Username: readback.Username, Email: readback.Email, DisplayName: effectiveDisplayName(*readback),
		Status: "pending", ExpiresAt: link.ExpiresAt, Access: access,
		SetupURL: pocketid.ActivationURL(address.PocketIDOrigin(), link.Token),
	}, nil
}

// ListHouseholdUsers returns non-admin PocketID subjects in the household group.
func (s *Service) ListHouseholdUsers(ctx context.Context) ([]HouseholdUser, error) {
	_, client, err := s.ready(ctx)
	if err != nil {
		return nil, err
	}
	if err := verifyPocketIDAdmin(ctx, client); err != nil {
		return nil, err
	}
	users, err := client.ListUsers(ctx)
	if err != nil {
		return nil, errors.New("localowner: household user list failed")
	}
	// Before the open group exists, every member is open (no grants yet).
	openID, err := client.GetGroupIDByName(ctx, householdOpenGroupName)
	if err != nil {
		return nil, errors.New("localowner: PocketID group lookup failed")
	}
	result := make([]HouseholdUser, 0)
	for _, user := range users {
		if !manageableHouseholdMember(user) {
			continue
		}
		credentials, credentialErr := client.ListUserWebAuthnCredentials(ctx, user.ID)
		if credentialErr != nil {
			return nil, errors.New("localowner: household passkey readback failed")
		}
		status := "pending"
		active, migrated, err := s.passkeyActive(user.ID, credentials)
		if err != nil {
			return nil, err
		}
		if active {
			status = "active"
		} else if migrated {
			status = "reenrollment-required"
		}
		if user.Disabled {
			status = "suspended"
		}
		access := HouseholdAppAccess{}
		if openID != "" {
			access = householdAccessOf(user)
		}
		result = append(result, HouseholdUser{
			Subject: user.ID, Username: user.Username, Email: user.Email, DisplayName: effectiveDisplayName(user), Status: status, Access: access,
		})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Username < result[j].Username })
	return result, nil
}

// HouseholdRemovalChain revokes everything a Homelab account holds on this
// Authority besides its Pocket ID user (devices, their credentials, sessions,
// app credentials and VPN peers). It receives the account's Pocket ID subject.
type HouseholdRemovalChain func(ctx context.Context, subject string) error

// RemoveHouseholdUser removes one household member: it resolves and checks
// the exact Pocket ID subject, runs the local removal chain for that subject
// first, so a failed Pocket ID deletion never leaves a device able to renew,
// and then deletes the Pocket ID user, which ends its passkeys and Pocket ID
// sessions. Owner and admin identities are refused before anything changes.
// It returns the removed subject. It is idempotent: the chain runs before the
// Pocket ID user is deleted, so a user that is absent was already removed with
// its chain complete; that is a success with an empty subject.
func (s *Service) RemoveHouseholdUser(ctx context.Context, username string, chain HouseholdRemovalChain) (string, error) {
	if chain == nil {
		return "", errors.New("localowner: household removal needs the local removal chain")
	}
	owner, client, err := s.ready(ctx)
	if err != nil {
		return "", err
	}
	if err := verifyPocketIDAdmin(ctx, client); err != nil {
		return "", err
	}
	username = strings.TrimSpace(username)
	if username == "" || username == owner.PocketID.Username {
		return "", errors.New("localowner: household remove requires a non-owner username")
	}
	matches, err := client.FindUsersByUsername(ctx, username)
	if err != nil {
		return "", errors.New("localowner: household user lookup failed")
	}
	if len(matches) == 0 {
		return "", nil
	}
	if len(matches) != 1 {
		return "", errors.New("localowner: household user lookup is ambiguous")
	}
	user := matches[0]
	if !manageableHouseholdMember(user) || strings.TrimSpace(user.ID) == "" {
		return "", errors.New("localowner: refusing to remove an owner or admin identity")
	}
	if binding, bindErr := localevidence.LoadOwnerRuntimeBinding(s.workspaceRoot); bindErr == nil && binding.PocketIDSubject == user.ID {
		return "", errors.New("localowner: refusing to remove an owner or admin identity")
	}
	if err := chain(ctx, user.ID); err != nil {
		return "", fmt.Errorf("localowner: household removal chain: %w", err)
	}
	if err := client.DeleteUser(ctx, user.ID); err != nil {
		return "", errors.New("localowner: household user deletion failed; the member's devices are already revoked, retry the removal")
	}
	s.forgetHouseholdActivation(user.ID)
	return user.ID, nil
}

// A household grant cannot manage privileged identities. Either group
// independently admits privileged applications, even without IsAdmin.
func manageableHouseholdMember(user pocketid.User) bool {
	return !user.IsAdmin && householdMember(user) &&
		!slicesContainsName(user.UserGroups, "owners") && !slicesContainsName(user.UserGroups, "admins")
}

func householdMember(user pocketid.User) bool {
	return slicesContainsName(user.UserGroups, householdGroupName)
}

func slicesContainsName(groups []pocketid.UserGroup, name string) bool {
	for _, group := range groups {
		if group.Name == name {
			return true
		}
	}
	return false
}

// ActivateHouseholdUser reissues enrollment for the same non-owner subject and
// re-admits one a restored Authority suspended (SuspendRestoredAccounts).
// It preserves memberships and data and refuses owner/admin identity changes.
func (s *Service) ActivateHouseholdUser(ctx context.Context, username string) (HouseholdUser, error) {
	return s.ActivateHouseholdUserWithApproval(ctx, username, false, false)
}

// ResetHouseholdPasskey is the Owner's passkey reset for a member who lost
// every usable passkey (homelab identity target §9): it issues the one-time
// registration link even though Pocket ID still lists the lost passkeys,
// which the member then removes in their account settings. Owner and admin
// accounts are not household members and are refused here; the Owner
// recovers with the recovery code (stackkit break-glass redeem).
func (s *Service) ResetHouseholdPasskey(ctx context.Context, username string) (HouseholdUser, error) {
	return s.ActivateHouseholdUserWithApproval(ctx, username, true, false)
}

// ActivateHouseholdUserWithApproval carries separate approval for an expired link.
func (s *Service) ActivateHouseholdUserWithApproval(ctx context.Context, username string, reset, approveExpired bool) (HouseholdUser, error) {
	owner, client, err := s.ready(ctx)
	if err != nil {
		return HouseholdUser{}, err
	}
	if _, err := s.Verify(ctx); err != nil {
		return HouseholdUser{}, err
	}
	matches, err := client.FindUsersByUsername(ctx, strings.TrimSpace(username))
	if err != nil {
		return HouseholdUser{}, err
	}
	if len(matches) != 1 {
		return HouseholdUser{}, errors.New("localowner: household subject is absent or ambiguous")
	}
	user := matches[0]
	if user.Username == owner.PocketID.Username || !manageableHouseholdMember(user) {
		return HouseholdUser{}, errors.New("localowner: household activation requires a non-owner household subject")
	}
	if binding, bindErr := localevidence.LoadOwnerRuntimeBinding(s.workspaceRoot); bindErr == nil && binding.PocketIDSubject == user.ID {
		return HouseholdUser{}, errors.New("localowner: household activation requires a non-owner household subject")
	}
	credentials, err := client.ListUserWebAuthnCredentials(ctx, user.ID)
	if err != nil {
		return HouseholdUser{}, err
	}
	active, _, err := s.passkeyActive(user.ID, credentials)
	if err != nil {
		return HouseholdUser{}, err
	}
	if !active || reset {
		if err := s.requireExpiredHouseholdApproval(user.ID, approveExpired); err != nil {
			return HouseholdUser{}, err
		}
	}
	if user.Disabled {
		enabled, err := client.EnableUser(ctx, user.ID)
		if err != nil || enabled == nil || enabled.Disabled || !manageableHouseholdMember(*enabled) {
			return HouseholdUser{}, errors.New("localowner: the suspended household account could not be re-admitted")
		}
		user = *enabled
	}
	result := HouseholdUser{Subject: user.ID, Username: user.Username, Email: user.Email, DisplayName: effectiveDisplayName(user), Status: "active", Access: householdAccessOf(user)}
	if active && !reset {
		return result, nil
	}
	if err := s.beginDomainReenrollment(ctx, client, user.ID); err != nil {
		return HouseholdUser{}, err
	}
	link, err := s.issueHouseholdActivation(ctx, client, user.ID, approveExpired)
	if err != nil {
		return HouseholdUser{}, err
	}
	address, err := localevidence.LocalIdentityRuntimeAddress(s.workspaceRoot)
	if err != nil {
		return HouseholdUser{}, err
	}
	result.Status = "pending"
	result.SetupURL = pocketid.ActivationURL(address.PocketIDOrigin(), link.Token)
	result.ExpiresAt = link.ExpiresAt
	return result, nil
}
