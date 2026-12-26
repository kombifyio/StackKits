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
var ErrSignInNameHeldForEarlierHome = errors.New("identity: kombify Me still holds the sign-in name of an earlier setup for this address; 'stackkit reach disable' and then switching the way in on again replaces it")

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

// OpenSignInFromOutside starts the connector that leads the sign-in name of a
// homelab on its own domain through kombify Me's tunnel, beside the Owner's own
// tunnel for the applications. It leaves one that works alone and repairs any
// other. What kombify Me is asked for is recorded first, so a call that was cut
// off can be repeated or taken back. ClaimHomeSignInName comes after it.
func OpenSignInFromOutside(ctx context.Context, root string, host remotereach.Host, me mereach.Client) error {
	address, err := localevidence.LocalIdentityRuntimeAddress(root)
	if err != nil {
		return err
	}
	name, base := address.SignInHost(), me.Registration.Base
	if me.Registration.EnrollmentID == "" {
		return mereach.ErrNoKeyBoundEnrollment
	}
	if state, err := host.LoadSignIn(); err == nil && state.Running() && state.Host == name && state.Base == base &&
		host.SignIn(ctx) == remotereach.ReachConnected {
		view, err := me.Tunnel(ctx)
		if err != nil {
			return fmt.Errorf("ask kombify Me for the tunnel of the sign-in name: %w", err)
		}
		if view.Enabled && view.TunnelID == state.TunnelID {
			return nil
		}
	}
	if err := host.NoteTunnel(base, name); err != nil {
		return err
	}
	if err := ReleaseForeignSignInName(ctx, root, me); err != nil {
		return fmt.Errorf("release the earlier sign-in name at kombify Me: %w", err)
	}
	if _, err := me.EnableTunnel(ctx); err != nil {
		return fmt.Errorf("switch on the tunnel for the sign-in name at kombify Me: %w", err)
	}
	view, token, err := me.DeliverToken(ctx, time.Now)
	if err != nil {
		return fmt.Errorf("receive the token of the sign-in connector: %w", err)
	}
	defer clear(token)
	return host.InstallSignIn(ctx, remotereach.SignInState{Host: name, Base: base, TunnelID: view.TunnelID}, token)
}

// RemovedTunnel is what RemoveKombifyMeTunnel reached.
type RemovedTunnel struct {
	// Receipt is kombify Me's confirmation; empty when there was nothing to ask.
	Receipt mereach.TunnelView
	Me      mereach.Client
	// Left are tunnels kombify Me may still hold but this homelab can no longer
	// ask about, because their registration is not here any more; "" is one
	// whose base nothing tells. They lead nowhere and stay recorded.
	Left []string
}

// NoteTunnelOfUnreadableState records the tunnel of the homelab's own
// registration when the connector's record cannot be read: it may be the one
// that connector used. It is the note of remotereach.Host.Close.
func NoteTunnelOfUnreadableState(root string, host remotereach.Host) error {
	if _, err := host.Load(); err == nil {
		return nil
	} else if errors.Is(err, os.ErrNotExist) {
		if !host.Begun() {
			return nil // No connector was being started either.
		}
	}
	registration, err := mereach.LoadRegistration(root)
	if err != nil {
		return nil //nolint:nilerr // Without a registration kombify Me never gave this homelab a tunnel.
	}
	return host.NoteTunnel(registration.Base, "")
}

// RemoveKombifyMeTunnel has kombify Me remove the tunnel this node recorded
// (remotereach.Host.NoteTunnel), with its DNS records and the sign-in name, and
// forgets it once that is confirmed; until then the call can be repeated. It
// runs after the connectors were stopped, under the same lock.
func RemoveKombifyMeTunnel(ctx context.Context, root string, host remotereach.Host) (RemovedTunnel, error) {
	recorded, err := host.LoadSignIn()
	if errors.Is(err, os.ErrNotExist) {
		return RemovedTunnel{}, nil
	}
	result := RemovedTunnel{Left: recorded.Earlier}
	if err == nil && recorded.Base == "" && !recorded.Unknown {
		return result, nil
	}
	if err == nil && recorded.Gone {
		return result, host.ForgetTunnel(recorded.Base)
	}
	registration, regErr := mereach.LoadRegistration(root)
	switch {
	case errors.Is(regErr, mereach.ErrNoRegistration) || errors.Is(regErr, mereach.ErrRegistrationPending),
		regErr == nil && recorded.Base != "" && registration.Base != recorded.Base:
		result.Left = append(result.Left, recorded.Base)
		return result, nil
	case regErr != nil:
		return result, regErr
	}
	result.Me = mereach.Client{Registration: registration}
	if result.Receipt, err = result.Me.DisableTunnel(ctx); err != nil {
		return result, err
	}
	return result, host.ForgetTunnel(registration.Base)
}

// kombifyMeTunnel names the connector on this node that uses kombify Me's
// tunnel, "" when none does: the homelab's only one at its kombify.me address,
// or the sign-in connector beside the Owner's own tunnel.
func kombifyMeTunnel(root string) (string, error) {
	host := remotereach.Host{Workspace: root}
	state, err := host.Load()
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "", nil
	case err != nil:
		return "", err
	case state.Mode == remotereach.ModeKombifyMe:
		return fmt.Sprintf("%+v", state), nil
	case state.SignInHost == "":
		return "", nil
	}
	signIn, err := host.LoadSignIn()
	if errors.Is(err, os.ErrNotExist) || err == nil && !signIn.Running() {
		return "", nil
	}
	return fmt.Sprintf("%+v", signIn), err
}

// keepHomeSignInNameClaimed claims the sign-in name of a home that kombify Me's
// tunnel leads to when kombify Me does not serve it: a home that was set up before
// the claim existed gets it with its update, and one whose claim failed while
// the tunnel was switched on gets it within minutes. A reason that stays the
// same is logged once.
func keepHomeSignInNameClaimed(ctx context.Context, root string) {
	var served string
	var servedAt time.Time
	var reported string
	for {
		tunnel, err := kombifyMeTunnel(root)
		switch {
		case err == nil && tunnel == "":
			// No tunnel of kombify Me leads to this home.
		case err == nil && tunnel == served && time.Since(servedAt) < homeSignInNameRecheck:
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
				served, servedAt = tunnel, time.Now()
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
// again. It touches nothing while a connector on this node uses that tunnel:
// then it is the one that works for this homelab, and a failed switch-on would
// leave it without any.
func ReleaseForeignSignInName(ctx context.Context, root string, me mereach.Client) error {
	address, err := localevidence.LocalIdentityRuntimeAddress(root)
	if err != nil {
		return err
	}
	host := address.SignInHost()
	if !foundation.IsKeyBoundSignInSite(host) {
		return nil
	}
	if state, err := (remotereach.Host{Workspace: root}).Load(); err == nil && state.SignInHost != "" {
		if tunnel, err := kombifyMeTunnel(root); err != nil || tunnel != "" {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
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
