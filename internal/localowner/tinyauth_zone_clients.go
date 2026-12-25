package localowner

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

// TinyAuthZoneClientRequest is one owned-zone TinyAuth's Pocket ID client
// (platform-ko3uj5 slice 4): its own client ID and auth.<zone> callback
// against the homelab's single issuer, restricted to the same groups as the
// primary TinyAuth client.
type TinyAuthZoneClientRequest struct {
	ClientID    string
	CallbackURL string
	SecretFile  string
}

func (request TinyAuthZoneClientRequest) custody() localevidence.TinyAuthZoneClient {
	return localevidence.TinyAuthZoneClient{SecretFile: request.SecretFile, ClientID: request.ClientID, CallbackURL: request.CallbackURL}
}

func (request TinyAuthZoneClientRequest) desired() (pocketid.RegisterClientRequest, error) {
	if !strings.HasPrefix(request.ClientID, localevidence.TinyAuthPocketIDClientID+"-") ||
		!strings.HasPrefix(request.CallbackURL, "https://auth.") || request.ClientID == localevidence.TinyAuthPocketIDClientID {
		return pocketid.RegisterClientRequest{}, errors.New("localowner: owned-zone TinyAuth client request is invalid")
	}
	name := tinyAuthClientName + " " + strings.TrimPrefix(strings.TrimSuffix(request.CallbackURL, "/api/oauth/callback/pocketid"), "https://")
	return pocketid.RegisterClientRequest{
		ID: request.ClientID, Name: name, CallbackURLs: []string{request.CallbackURL},
		IsPublic: false, PkceEnabled: true, IsGroupRestricted: true, SkipConsent: true,
	}, nil
}

// EnsureTinyAuthZoneClient registers or converges the zone's confidential
// PKCE client and binds its secret in zone custody. A bound secret is reused.
// With pending, missing or damaged custody nobody holds a usable secret, so a
// client Pocket ID already has is removed with its secrets and registered again.
func (s *Service) EnsureTinyAuthZoneClient(ctx context.Context, request TinyAuthZoneClientRequest) error {
	desired, err := request.desired()
	if err != nil {
		return err
	}
	_, client, err := s.ready(ctx)
	if err != nil {
		return err
	}
	if err := verifyPocketIDAdmin(ctx, client); err != nil {
		return err
	}
	groupIDs, err := exactRequiredGroupIDs(ctx, client)
	if err != nil {
		return err
	}
	bound := false
	switch record, loadErr := localevidence.LoadTinyAuthZoneClientBinding(s.workspaceRoot, request.custody()); {
	case loadErr == nil:
		bound = record.State == localevidence.TinyAuthZoneClientBound
	case !errors.Is(loadErr, localevidence.ErrTinyAuthZoneClientMissing) &&
		!errors.Is(loadErr, localevidence.ErrTinyAuthCustodyDamaged):
		return loadErr
	}
	issued := ""
	if !bound {
		if err := removeUnusableTinyAuthClient(ctx, client, request.ClientID); err != nil {
			return err
		}
	}
	existing, err := client.GetOIDCClient(ctx, request.ClientID)
	switch {
	case errors.Is(err, pocketid.ErrNotFound):
		registered, registerErr := client.RegisterOIDCClient(ctx, desired)
		if registerErr != nil || registered == nil || strings.TrimSpace(registered.Secret) == "" {
			return errors.New("localowner: Pocket ID owned-zone TinyAuth client registration failed")
		}
		issued = registered.Secret
	case err != nil || existing == nil || existing.ID != request.ClientID:
		return errors.New("localowner: Pocket ID owned-zone TinyAuth client readback failed")
	default:
		if existing.Name != desired.Name || !slices.Equal(existing.CallbackURLs, desired.CallbackURLs) ||
			existing.IsPublic || !existing.PkceEnabled || !existing.IsGroupRestricted || !existing.SkipConsent {
			updater, ok := client.(oidcClientUpdater)
			if !ok {
				return errors.New("localowner: Pocket ID owned-zone TinyAuth client differs and cannot be converged")
			}
			if _, err := updater.UpdateOIDCClient(ctx, request.ClientID, desired); err != nil {
				return errors.New("localowner: Pocket ID owned-zone TinyAuth client update failed")
			}
		}
	}
	if _, err := client.UpdateOIDCClientAllowedUserGroups(ctx, request.ClientID, append([]string(nil), groupIDs...)); err != nil {
		return errors.New("localowner: Pocket ID owned-zone TinyAuth group binding failed")
	}
	if err := observeTinyAuthZoneClient(ctx, client, desired, groupIDs); err != nil {
		return err
	}
	if issued == "" {
		return nil
	}
	return localevidence.BindTinyAuthZoneClientSecret(s.workspaceRoot, request.custody(), issued)
}

// VerifyTinyAuthZoneClient is the read-only restore check of one zone: its
// custody is bound and verifies, and Pocket ID still holds the exact client.
// It never issues or rotates a secret.
func (s *Service) VerifyTinyAuthZoneClient(ctx context.Context, request TinyAuthZoneClientRequest) error {
	desired, err := request.desired()
	if err != nil {
		return err
	}
	record, err := localevidence.LoadTinyAuthZoneClientBinding(s.workspaceRoot, request.custody())
	if err != nil {
		return err
	}
	if record.State != localevidence.TinyAuthZoneClientBound {
		return errors.New("localowner: owned-zone TinyAuth client custody is not bound")
	}
	_, client, err := s.ready(ctx)
	if err != nil {
		return err
	}
	if err := verifyPocketIDAdmin(ctx, client); err != nil {
		return err
	}
	groupIDs, err := exactRequiredGroupIDs(ctx, client)
	if err != nil {
		return err
	}
	return observeTinyAuthZoneClient(ctx, client, desired, groupIDs)
}

func observeTinyAuthZoneClient(ctx context.Context, client pocketIDOwnerClient, desired pocketid.RegisterClientRequest, groupIDs []string) error {
	observed, err := client.GetOIDCClient(ctx, desired.ID)
	if err != nil || observed == nil || observed.ID != desired.ID || observed.Name != desired.Name || observed.IsPublic ||
		!observed.PkceEnabled || !observed.IsGroupRestricted || !slices.Equal(observed.CallbackURLs, desired.CallbackURLs) ||
		!samePocketIDGroupIDs(observed.AllowedUserGroups, groupIDs) {
		return errors.New("localowner: owned-zone TinyAuth client admission readback differs")
	}
	return nil
}
