package localowner

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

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
