package commands

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/foundation"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/mereach"
	"github.com/kombifyio/stackkits/internal/remotereach"
	"github.com/spf13/cobra"
	"golang.org/x/net/publicsuffix"
)

// openOwnDomain switches on the way in from outside of a homelab on its own
// domain: the Owner's tunnel for the applications, kombify Me's tunnel for the
// sign-in name, then the applications themselves. Each step leaves what the
// ones before it reached, and repeating the command does the rest. The lock is
// not held while a mail waits to be confirmed or the setup is applied.
func openOwnDomain(ctx context.Context, cmd *cobra.Command, root, domain string, host remotereach.Host, attempt *remotereach.Attempt, options reachEnableOptions, ownToken []byte) error {
	address, err := localevidence.LocalIdentityRuntimeAddress(root)
	if err != nil {
		return err
	}
	signInHost := ""
	if name := address.SignInHost(); foundation.IsKeyBoundSignInSite(name) {
		signInHost = name // An older homelab signs in at id.<domain>, which its own tunnel carries.
	}
	tunnel := ""
	if err := attempt.Locked(ctx, func(ctx context.Context) error {
		if err := requireReachUnchanged(root, domain); err != nil {
			return err
		}
		state, token, err := reachToken(root, host, options, ownToken)
		if err != nil {
			return err
		}
		defer clear(token)
		tunnel = remotereach.TunnelIDOf(token)
		if err := host.InstallForOwnDomain(ctx, domain, signInHost, state, token); err != nil {
			return err
		}
		attempt.Opened()
		return nil
	}); err != nil {
		return err
	}
	fmt.Fprint(cmd.OutOrStdout(), ownTunnelSteps(domain, tunnel))
	if signInHost != "" {
		if err := openSignIn(ctx, cmd, root, domain, host, attempt, signInHost); err != nil {
			return err
		}
	}
	return openApplications(ctx, cmd, root, domain, host, attempt)
}

// openSignIn starts kombify Me's part. The applications' tunnel runs whatever
// happens here.
func openSignIn(ctx context.Context, cmd *cobra.Command, root, domain string, host remotereach.Host, attempt *remotereach.Attempt, signInHost string) error {
	unfinished := func(err error) error {
		if errors.Is(err, remotereach.ErrSwitchedOffMeanwhile) {
			return err
		}
		var refused *mereach.APIError
		if errors.As(err, &refused) && refused.IsPlanEntitlementRefusal() {
			err = fmt.Errorf("kombify Me refused tunnel ingress (me_ingress_plan_required): %s", refused.PlanEntitlementGuidance())
		}
		return fmt.Errorf("reach: your own tunnel is connected, but nobody can sign in from outside yet, so the applications stay as they were: %w. 'sudo stackkit reach enable' does the rest", err)
	}
	registration, err := mereach.LoadRegistration(root)
	if errors.Is(err, mereach.ErrNoRegistration) || errors.Is(err, mereach.ErrRegistrationPending) {
		fmt.Fprintln(cmd.ErrOrStderr(), "This homelab signs in at "+signInHost+", a name of kombify Me. To lead it here from outside, kombify Me registers the homelab once; no kombify account is needed.")
		err = attempt.Unlocked(ctx, func(ctx context.Context) error {
			enrolled, err := mereach.Enroll(ctx, root, homelabEnrollOptions(cmd, root))
			registration = enrolled.Registration
			return err
		})
	}
	if err != nil {
		return unfinished(err)
	}
	me := mereach.Client{Registration: registration}
	if err := attempt.Locked(ctx, func(ctx context.Context) error {
		if err := requireReachUnchanged(root, domain); err != nil {
			return err
		}
		if state, err := host.Load(); err != nil || state.OwnDomain != domain {
			return errors.New("your own tunnel is not connected any more")
		}
		if err := identity.OpenSignInFromOutside(ctx, root, host, me); err != nil {
			return err
		}
		_, err := identity.ClaimHomeSignInName(ctx, root, me)
		if err != nil && identity.SignInNameClaimRetryable(err) && ctx.Err() == nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Signing in from outside the home does not work yet; the identity signer retries within minutes: %v\n", err)
			return nil
		}
		if err == nil {
			fmt.Fprintf(cmd.OutOrStdout(), "kombify Me leads only the sign-in of this homelab here: https://%s.\n", signInHost)
		}
		return err
	}); err != nil {
		return unfinished(err)
	}
	return nil
}

// openApplications generates and applies the setup with its applications open
// away from home (intentServedAwayFromHome), once after the way in was
// switched on.
func openApplications(ctx context.Context, cmd *cobra.Command, root, domain string, host remotereach.Host, attempt *remotereach.Attempt) error {
	// What an earlier attempt wrote down is not trusted here: only a way in that
	// is open right now opens anything.
	if !host.Opens(domain) {
		return remotereach.ErrSwitchedOffMeanwhile
	}
	state, err := host.Load()
	if err != nil || !state.OpenPending {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Opening the applications of %s away from home, for signed-in people of this homelab. What you kept at home stays there.\n", domain)
	outer := cmd.Context()
	err = attempt.Unlocked(ctx, func(ctx context.Context) error {
		cmd.SetContext(ctx)
		defer cmd.SetContext(outer)
		return runGenerate(cmd, nil)
	})
	if err == nil {
		// Checked again right here. An Apply that has begun runs to its end: cut
		// off between two steps it could leave the core half replaced. Closing the
		// way in does not wait for it, and without a connector nothing it opens
		// answers from outside.
		err = attempt.Unlocked(ctx, func(context.Context) error {
			applyAutoApprove = true
			return runApply(cmd, nil)
		})
	}
	if errors.Is(err, remotereach.ErrSwitchedOffMeanwhile) {
		return fmt.Errorf("%w. Nothing leads to the applications from outside, also where the setup says already that they are open away from home: that counts the next time you switch the way in on", err)
	}
	if err != nil {
		return fmt.Errorf("reach: the way in from outside is connected, but the applications are not open away from home yet: %w. 'sudo stackkit reach enable' does the rest", err)
	}
	return attempt.Locked(ctx, func(context.Context) error {
		state, err := host.Load()
		if err != nil {
			return remotereach.ErrSwitchedOffMeanwhile
		}
		state.OpenPending = false
		return host.Record(state)
	})
}

// ownTunnelSteps says what the Owner's Cloudflare account needs, once.
func ownTunnelSteps(domain, tunnelID string) string {
	zone, err := publicsuffix.EffectiveTLDPlusOne(domain)
	if err != nil {
		zone = domain
	}
	name := "*"
	if below, ok := strings.CutSuffix(domain, "."+zone); ok {
		name = "*." + below
	}
	target := "<the ID of your tunnel>.cfargotunnel.com"
	if tunnelID != "" {
		target = tunnelID + ".cfargotunnel.com"
	}
	text := "Your own tunnel is connected. Your Cloudflare account needs two entries for it, once; both stay as they are when applications come or go:\n" +
		"  1. Networking > Tunnels > your tunnel > Routes > Add route > Published application\n" +
		"       Subdomain:   " + name + "\n" +
		"       Domain:      " + zone + "\n" +
		"       Service URL: " + remotereach.ListenerService + "\n" +
		"  2. " + zone + " > DNS > Records > Add record (Cloudflare makes none by itself for a name with *)\n" +
		"       Type:         CNAME\n" +
		"       Name:         " + name + "\n" +
		"       Target:       " + target + "\n" +
		"       Proxy status: Proxied\n"
	if name != "*" {
		text += "  Cloudflare's free certificate covers *." + zone + " but not *." + domain + ": that needs Total TLS or an advanced certificate of Cloudflare for *." + domain + ", which costs extra.\n"
	}
	return text
}

// closedText says whether the way in from outside is closed. It never says so
// while something of it is still there.
func closedText(report map[string]any) string {
	text := "Reach connector: off.\n"
	if left, _ := report["left"].([]string); len(left) != 0 {
		text = "Reach connector: NOT closed. Still there: " + strings.Join(left, ", ") + ".\n'sudo stackkit reach disable' closes it; 'sudo stackkit reach enable' with its source switches it on again.\n"
	} else if report["damaged"] == true {
		text = "Reach connector: its record cannot be read. 'sudo stackkit reach disable' closes the way in.\n"
	}
	if report["kombifyMeTunnelLeft"] == true {
		text += "kombify Me did not confirm yet that its tunnel for this homelab is gone. 'sudo stackkit reach disable' asks again.\n"
	}
	return text
}

// wayInText tells the Owner which part of the way in works and which is
// missing.
func wayInText(state remotereach.State, parts []remotereach.Part, report map[string]any) string {
	var text strings.Builder
	fmt.Fprintf(&text, "Way in from outside to %s, switched on %s:\n", state.OwnDomain, state.EnabledAt)
	missing := false
	for _, part := range parts {
		label, says := "Applications (your own tunnel): ", "connected."
		broken := "not connected. Nothing opens from outside. Check in your Cloudflare account that the tunnel still exists."
		if part.Name == remotereach.PartSignIn {
			label = "Sign-in (kombify Me's tunnel):  "
			broken = "not connected. Nobody can sign in from outside; who is signed in stays signed in."
			if served, known := report["signInServed"].(bool); known && !served {
				says = "connected, but kombify Me does not lead " + state.SignInHost + " here yet. Nobody can sign in from outside; the homelab asks again every few minutes."
			} else if !known {
				says = "connected. kombify Me did not answer whether it leads " + state.SignInHost + " here."
			}
		}
		switch part.State {
		case remotereach.ReachDisconnected:
			says, missing = broken, true
		case remotereach.ReachUnknown:
			says = "not known right now; it may still be starting."
		}
		fmt.Fprintf(&text, "  %s%s\n", label, says)
	}
	if report["applicationsOpen"] != true {
		text.WriteString("  The applications are not open away from home yet.\n")
		missing = true
	}
	if missing {
		text.WriteString("'sudo stackkit reach enable' starts what is missing.\n")
	}
	return text.String()
}
