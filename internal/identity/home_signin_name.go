package identity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/kombifyio/stackkits/foundation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/mereach"
	"github.com/kombifyio/stackkits/internal/remotereach"
)

const (
	// homeSignInNameInterval looks for a tunnel that was just switched on;
	// homeSignInNameRecheck asks kombify Me again about a name it already
	// serves for the same tunnel.
	homeSignInNameInterval = 10 * time.Minute
	homeSignInNameRecheck  = 12 * time.Hour
)

// ErrSignInNameNotOwnKey reports a home that signs in at a kombifyid.com name
// of another key than its Owner key: only the holder of that key can claim it.
var ErrSignInNameNotOwnKey = errors.New("identity: this homelab signs in at a kombifyid.com name that its Owner key does not derive, so kombify Me cannot serve it from outside")

// ErrSignInNameHeldForEarlierHome reports a kombify.me address that still
// holds the sign-in name of an earlier Owner key while this node's connector
// runs. kombify Me gives that name up only together with the tunnel.
var ErrSignInNameHeldForEarlierHome = errors.New("identity: kombify Me still holds the sign-in name of an earlier setup for this address; 'stackkit reach disable' followed by 'stackkit reach enable --kombify-me' replaces it")

// SignInNameClaimRetryable reports whether a refused claim can succeed later
// without a change to this homelab or its registration.
func SignInNameClaimRetryable(err error) bool {
	var refused *mereach.APIError
	return !errors.Is(err, ErrSignInNameNotOwnKey) && !errors.Is(err, ErrSignInNameHeldForEarlierHome) &&
		!errors.Is(err, mereach.ErrNoKeyBoundEnrollment) &&
		!(errors.As(err, &refused) && refused.Code == "signin_key_binding_required")
}

// ClaimHomeSignInName claims the kombifyid.com name this homelab signs in at
// for its kombify.me base (D-2026-12-17-01), so that the sign-in works from
// outside the home. It answers "" for a homelab that signs in at another name:
// that one has nothing to claim.
func ClaimHomeSignInName(ctx context.Context, root string, me mereach.Client) (string, error) {
	address, err := localevidence.LocalIdentityRuntimeAddress(root)
	if err != nil {
		return "", err
	}
	host := address.SignInHost()
	if !foundation.IsKeyBoundSignInSite(host) {
		return "", nil
	}
	key, err := localevidence.LoadOwnerKey(root)
	if err != nil {
		return "", err
	}
	name, err := mereach.DeriveSignInName(key.Public())
	if err != nil {
		return "", err
	}
	if name.OriginHost != host {
		return "", ErrSignInNameNotOwnKey
	}
	view, err := me.SignInOrigin(ctx)
	if err != nil {
		return "", err
	}
	if view.Serving && view.Host == host {
		return host, nil
	}
	if view.Claimed && view.Host != host {
		return "", ErrSignInNameHeldForEarlierHome
	}
	owner, err := key.Signer()
	if err != nil {
		return "", err
	}
	claimed, err := me.ClaimSignInName(ctx, owner)
	if err != nil {
		return "", fmt.Errorf("claim the sign-in name %s at kombify Me: %w", host, err)
	}
	return claimed, nil
}

// keepHomeSignInNameClaimed claims the sign-in name of a home in kombify.me
// tunnel mode when kombify Me does not serve it: a home that was set up before
// the claim existed gets it with its update, and one whose claim failed while
// the tunnel was switched on gets it within minutes. A reason that stays the
// same is logged once.
func keepHomeSignInNameClaimed(ctx context.Context, root string) {
	var served remotereach.State
	var servedAt time.Time
	var reported string
	for {
		state, err := remotereach.Host{Workspace: root}.Load()
		switch {
		case errors.Is(err, os.ErrNotExist) || err == nil && state.Mode != remotereach.ModeKombifyMe:
			// No tunnel of kombify Me leads to this home.
		case err == nil && state == served && time.Since(servedAt) < homeSignInNameRecheck:
		default:
			if err == nil {
				err = claimHomeSignInNameForTunnel(ctx, root)
			}
			if err == nil {
				reported = ""
			} else if reason := err.Error(); reason != reported {
				slog.Warn("the sign-in name is not served from outside the home yet", "error", err)
				reported = reason
			}
			if err == nil || !SignInNameClaimRetryable(err) {
				served, servedAt = state, time.Now()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(homeSignInNameInterval):
		}
	}
}

func claimHomeSignInNameForTunnel(ctx context.Context, root string) error {
	registration, err := mereach.LoadRegistration(root)
	if err != nil {
		return err
	}
	_, err = ClaimHomeSignInName(ctx, root, mereach.Client{Registration: registration})
	return err
}

// ReleaseForeignSignInName switches kombify Me's tunnel off when the base still
// holds the sign-in name of another Owner key, as after a home was set up anew
// under its earlier address: a name never changes while the tunnel is on, and
// with the tunnel kombify Me gives it up. The caller switches the tunnel on
// again. It touches nothing while a connector is installed on this node: then
// the tunnel at kombify Me is the one that works for this homelab, and a
// failed switch-on would leave it without any.
func ReleaseForeignSignInName(ctx context.Context, root string, me mereach.Client) error {
	address, err := localevidence.LocalIdentityRuntimeAddress(root)
	if err != nil {
		return err
	}
	host := address.SignInHost()
	if !foundation.IsKeyBoundSignInSite(host) {
		return nil
	}
	if _, err := (remotereach.Host{Workspace: root}).Load(); !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	view, err := me.SignInOrigin(ctx)
	var refusal *mereach.APIError
	if errors.As(err, &refusal) && (refusal.Status == http.StatusForbidden || refusal.Status == http.StatusNotFound) {
		// A base that cannot hold a sign-in name has none to give up.
		return nil
	}
	if err != nil {
		return err
	}
	if !view.Claimed || view.Host == host {
		return nil
	}
	_, err = me.DisableTunnel(ctx)
	return err
}
