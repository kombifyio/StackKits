package user

import (
	"context"
	"log/slog"
	"time"

	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
)

type liveHousehold struct {
	workspace   string
	provisioner FilesProvisioner
	// closeWayIn stops what leads in from outside when the home becomes home-only.
	closeWayIn func(context.Context) error
}

func (h liveHousehold) ProjectHouseholdUser(ctx context.Context, request localowner.HouseholdProjection) (localowner.HouseholdUser, error) {
	var member localowner.HouseholdUser
	err := lifecyclemutation.WithIdleMutation(h.workspace, lifecyclemutation.JoinRequest{Command: "user project"}, func() error {
		service, err := localowner.NewService(h.workspace)
		if err != nil {
			return err
		}
		if request.PasskeyReset != nil {
			reset := *request.PasskeyReset
			reset.EndDevices = func(endCtx context.Context, subject string) error {
				if _, endErr := identity.EndHomeAccountDevices(h.workspace, subject, time.Now()); endErr != nil {
					return endErr
				}
				// Before the new link exists: ending sign-ins later would end it.
				return identity.EndLostHomeSignIns(endCtx, h.workspace)
			}
			request.PasskeyReset = &reset
		}
		member, err = service.ProjectHouseholdUser(ctx, request, func(chainCtx context.Context, subject string) error {
			_, revokeErr := h.revokeMember(chainCtx, subject)
			return revokeErr
		})
		h.showGroupChange(ctx, err)
		return err
	})
	return member, err
}

func (h liveHousehold) AddHouseholdUser(ctx context.Context, spec localowner.HouseholdUserSpec) (localowner.HouseholdUser, error) {
	var invited localowner.HouseholdUser
	err := lifecyclemutation.WithIdleMutation(h.workspace, lifecyclemutation.JoinRequest{Command: "user add"}, func() error {
		service, err := localowner.NewService(h.workspace)
		if err != nil {
			return err
		}
		invited, err = service.AddHouseholdUser(ctx, spec)
		return err
	})
	return invited, err
}

func (h liveHousehold) SetHouseholdUserApps(ctx context.Context, username string, access localowner.HouseholdAppAccess) (localowner.HouseholdUser, error) {
	var member localowner.HouseholdUser
	err := lifecyclemutation.WithIdleMutation(h.workspace, lifecyclemutation.JoinRequest{Command: "user apps"}, func() error {
		service, err := localowner.NewService(h.workspace)
		if err != nil {
			return err
		}
		member, err = service.SetHouseholdUserApps(ctx, username, access)
		h.showGroupChange(ctx, err)
		return err
	})
	return member, err
}

// showGroupChange lets the gates learn of changed groups now. Without it they do
// with the signer's next refresh, within a minute, so a failure is only logged.
func (h liveHousehold) showGroupChange(ctx context.Context, changeErr error) {
	if changeErr != nil {
		return
	}
	if err := identity.RefreshHomeAccountGroupsNow(ctx, h.workspace); err != nil {
		slog.Warn("the changed household groups reach the applications within a minute", "error", err)
	}
}

func (h liveHousehold) ListHouseholdUsers(ctx context.Context) ([]localowner.HouseholdUser, error) {
	service, err := localowner.NewService(h.workspace)
	if err != nil {
		return nil, err
	}
	return service.ListHouseholdUsers(ctx)
}

// revokeMember ends what the account holds on this server, including the
// application accounts the gate opens for it and active Nextcloud sessions.
func (h liveHousehold) revokeMember(ctx context.Context, subject string) (identity.HomeRevocation, error) {
	removal, err := identity.RevokeHomeAccount(h.workspace, subject, time.Now())
	if err != nil {
		return removal, err
	}
	if err := localevidence.ForgetApplicationAccounts(h.workspace, "", subject); err != nil {
		return removal, err
	}
	if h.provisioner != nil {
		appArtifacts, err := h.provisioner.RevokeFilesAccess(ctx, h.workspace, subject)
		if err != nil {
			return removal, err
		}
		removal.Artifacts = append(removal.Artifacts, appArtifacts...)
	}
	return removal, nil
}

// RemoveHouseholdUser runs the local removal chain (target §10): the
// member's devices, credentials, VPN peers, installed Nextcloud account and
// account revocation first, then the PocketID user, whose deletion ends its
// passkeys and PocketID sessions.
func (h liveHousehold) RemoveHouseholdUser(ctx context.Context, username string) (identity.HomeRevocation, error) {
	var removal identity.HomeRevocation
	err := lifecyclemutation.WithIdleMutation(h.workspace, lifecyclemutation.JoinRequest{Command: "user remove"}, func() error {
		service, err := localowner.NewService(h.workspace)
		if err != nil {
			return err
		}
		_, err = service.RemoveHouseholdUser(ctx, username, func(chainCtx context.Context, subject string) error {
			var revokeErr error
			removal, revokeErr = h.revokeMember(chainCtx, subject)
			return revokeErr
		})
		return err
	})
	if err != nil {
		return identity.HomeRevocation{}, err
	}
	for index := range removal.Artifacts {
		if removal.Artifacts[index].ID == identity.HomeArtifactAccount {
			removal.Artifacts[index].Detail = "PocketID user deleted (passkeys and PocketID sessions end); " + removal.Artifacts[index].Detail
		}
	}
	if len(removal.Artifacts) == 0 {
		removal.Artifacts = []identity.HomeRevokedArtifact{{ID: identity.HomeArtifactAccount, Status: "removed", Detail: "the household user was already absent; its local access ended when it was first removed"}}
	}
	return removal, nil
}

func (h liveHousehold) OwnerActivationStatus(ctx context.Context) (localowner.OwnerActivation, error) {
	service, err := localowner.NewService(h.workspace)
	if err != nil {
		return localowner.OwnerActivation{}, err
	}
	return service.OwnerActivationStatus(ctx)
}

func (h liveHousehold) IssueOwnerActivation(ctx context.Context) (localowner.OwnerActivation, error) {
	var activation localowner.OwnerActivation
	err := lifecyclemutation.WithIdleMutation(h.workspace, lifecyclemutation.JoinRequest{Command: "user owner activate"}, func() error {
		service, err := localowner.NewService(h.workspace)
		if err != nil {
			return err
		}
		// Ending the sign-ins of removed devices later would end the new link.
		if endErr := identity.EndLostHomeSignIns(ctx, h.workspace); endErr != nil {
			slog.Warn("the sign-ins of removed devices were not ended before the new Owner link; it may end early", "error", endErr)
		}
		activation, err = service.IssueOwnerActivation(ctx)
		return err
	})
	return activation, err
}
