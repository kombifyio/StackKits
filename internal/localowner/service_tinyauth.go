package localowner

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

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
