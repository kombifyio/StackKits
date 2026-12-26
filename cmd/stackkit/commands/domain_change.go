package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/cmd/stackkit/user"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/mereach"
	"github.com/kombifyio/stackkits/internal/remotereach"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// homelabDomainChange is what a change of the homelab's address needs around
// the change itself (user.DomainChange), so one command takes a homelab from
// home-only to its address on the internet and back.
type homelabDomainChange struct{}

// Prepare checks everything that can be checked before anything changes and
// returns the address to change to. For kombify.me it registers the homelab
// first: with a new registration the person opens the link in one mail.
func (homelabDomainChange) Prepare(cmd *cobra.Command, root string, request user.DomainChangeRequest) (user.DomainChangeRequest, error) {
	if !request.SpecNamed {
		request.SpecPath = specFile
	}
	if architectureV2WorkspaceIsMember(root) {
		return request, errors.New("this server belongs to a homelab on another server; change the address there")
	}
	servers, err := identity.ListHomeJoinedServers(root)
	if err != nil {
		return request, err
	}
	for _, server := range servers {
		if !server.Removed {
			return request, errors.New("this homelab has another server, whose names are part of the address; remove that server first, then change the address and add it again")
		}
	}
	if err := requireReachHost(); err != nil {
		return request, err
	}
	request.To = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(request.To)), ".")
	_, isBase := mereach.BaseOf(request.To)
	if !isBase && request.To != mereach.Zone {
		return request, requireHomelabRunsAt(cmd, root, request.SpecPath, request.To)
	}
	// Whatever stops the change stops it before kombify Me sends a mail. A
	// homelab without a registration does not know its name yet, and the check
	// needs any name of that kind.
	expected := "homelab." + mereach.Zone
	registration, err := mereach.LoadRegistration(root)
	switch {
	case err == nil:
		expected = registration.Base + "." + mereach.Zone
	case isBase && errors.Is(err, mereach.ErrNoRegistration):
		return request, fmt.Errorf("this homelab has no kombify.me address yet, and kombify Me chooses its name; use --to %s", mereach.Zone)
	}
	if isBase && err == nil && request.To != expected {
		return request, fmt.Errorf("this homelab is registered as %s, not as %s; use --to %s", expected, request.To, mereach.Zone)
	}
	if err := requireHomelabRunsAt(cmd, root, request.SpecPath, expected); err != nil {
		return request, err
	}
	result, err := mereach.Enroll(commandContext(cmd), root, homelabEnrollOptions(cmd, root))
	if err != nil {
		return request, err
	}
	if isBase && request.To != result.Domain {
		return request, fmt.Errorf("this homelab is registered as %s, not as %s; use --to %s", result.Domain, request.To, mereach.Zone)
	}
	request.To = result.Domain
	if request.To == expected {
		return request, nil
	}
	return request, requireHomelabRunsAt(cmd, root, request.SpecPath, request.To)
}

// requireHomelabRunsAt refuses a change this homelab could not finish, while it
// still runs untouched: it makes the changed setup, writes nothing and resolves
// it to a plan as the generate and apply after the change do. A change that is
// open or made passed this when it started.
func requireHomelabRunsAt(cmd *cobra.Command, root, specPath, to string) error {
	from, ahead, err := localowner.DomainChangeAhead(root, to)
	if err != nil || !ahead {
		return err
	}
	raw, err := os.ReadFile(resolvePathFromWorkDir(root, specPath)) // #nosec G304 -- The operator selects the StackSpec of this workspace.
	if err != nil {
		return fmt.Errorf("read the setup: %w", err)
	}
	if resolvedplan.PublicIdentityDomain(to) {
		var profile struct {
			DataProfile string `yaml:"dataProfile"`
		}
		if err := yaml.Unmarshal(raw, &profile); err != nil {
			return fmt.Errorf("read the setup: %w", err)
		}
		if profile.DataProfile == "full-local" {
			return errors.New("this homelab is set up as full-local: nothing in it ever leaves the home network, so it cannot get an address on the internet")
		}
	}
	kept, err := identity.PoliciesKeptHome(root)
	if err != nil {
		return err
	}
	candidate, err := stackspecintent.BasementDomainMigrationCandidate(raw, from, to, kept...)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "Checking that this homelab can run at %s. This can take a minute.\n", to)
	if err := requireSetupResolves(commandContext(cmd), root, candidate); err != nil {
		return fmt.Errorf("nothing was changed, because this homelab cannot run at %s: %w", to, err)
	}
	return nil
}

// requireSetupResolves resolves a setup that is not stored yet the way generate
// does and fails when no plan comes out that Apply takes.
func requireSetupResolves(ctx context.Context, root string, spec []byte) error {
	options := generateV2ExecutionOptions
	options.context = ctx
	inventory, inventoryPath, err := locateArchitectureV2Inventory(root, options.inventoryPath)
	if err != nil {
		return err
	}
	if inventory, _, err = attestLocalInventoryFacts(ctx, root, spec, inventory, inventoryPath, options, observeLocalInventory); err != nil {
		return err
	}
	authority, err := newArchitectureV2ExecutionGate().newAuthority()
	if err != nil {
		return err
	}
	resolves := func(spec []byte) error {
		resolution, err := authority.ResolveCurrent(architecturev2.ResolveInput{StackSpec: spec, Inventory: inventory})
		if err != nil {
			return err
		}
		result, err := resolution.Result()
		if err != nil {
			return err
		}
		plan, err := authority.VerifyCanonicalPlan(result.CanonicalPlan)
		if err != nil {
			return err
		}
		if err := plan.RequireReady(generationartifact.ExecutionPhaseApply); err != nil {
			return err
		}
		target, err := upgradelifecycle.GenerationTargetForPlan(plan)
		if err != nil {
			return err
		}
		return opentofu.RequireAppliedGenerationTarget(target)
	}
	if served, changed := intentServedAwayFromHome(nil, root, spec); changed && resolves(served) == nil {
		return nil
	}
	return resolves(spec)
}

// CloseWayIn stops the connectors on this server, which closes the way in from
// outside whatever kombify Me answers later; the tunnel it may hold stays
// recorded until it confirms. Unlike explicit `reach disable`, closing the way
// in during a home-only switch is no decision against one, so `reach status`
// does not report switchedOff, while an already-recorded explicit `reach
// disable` is preserved.
func (homelabDomainChange) CloseWayIn(ctx context.Context, root string) error {
	host := reachHost(root)
	return host.Close(ctx, false, func() error { return identity.NoteTunnelOfUnreadableState(root, host) }, nil)
}

// Finish rolls the changed address out: it generates and applies the setup, and
// closes the way in from outside for a home-only one. Every step can be
// repeated, so the same command finishes a change that was cut off here.
func (homelabDomainChange) Finish(cmd *cobra.Command, root string, request user.DomainChangeRequest, change localowner.DomainMigration) error {
	ctx := commandContext(cmd)
	defer keepJSONResultAlone(cmd)()
	specFile = request.SpecPath
	if !resolvedplan.PublicIdentityDomain(change.To) {
		if err := closeReachForHomeOnly(ctx, cmd, root); err != nil {
			return err
		}
	}
	if err := runGenerate(cmd, nil); err != nil {
		return err
	}
	applyAutoApprove = true
	if err := runApply(cmd, nil); err != nil {
		return err
	}
	// The change opens the way in next, whatever was closed at the old address.
	// Until that worked, a repeated command does it (OpenWayIn).
	if _, ok := mereach.BaseOf(change.To); ok && change.Status != "" && change.Status != localowner.DomainUnchanged {
		if err := reachHost(root).Reconsider(ctx); err != nil {
			return err
		}
	}
	return nil
}

// OpenWayIn opens the way in from outside of a home that runs at its address.
// mode is how it is to be reached (user.DomainChange). Only kombify Me's own
// tunnel is started here; whatever else led in is the Owner's to connect, and a
// way in that was closed stays closed.
func (homelabDomainChange) OpenWayIn(cmd *cobra.Command, root string, change localowner.DomainMigration, mode string) error {
	if !resolvedplan.PublicIdentityDomain(change.To) {
		return nil
	}
	defer keepJSONResultAlone(cmd)()
	_, atKombifyMe := mereach.BaseOf(change.To)
	enable := "stackkit reach enable --kombify-me"
	if !atKombifyMe {
		enable = "stackkit reach enable --owner-token-file <file>"
	}
	switch mode {
	case remotereach.ModeKombifyMe:
		if atKombifyMe {
			return runReachEnable(commandContext(cmd), cmd, root, reachEnableOptions{kombifyMe: true})
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s works at home now, and nothing of this homelab answers from outside. To use it away from home too, connect a tunnel of your own Cloudflare account: sudo %s. The command names what to set up there.\n", change.To, enable)
	case "":
		host := reachHost(root)
		if _, err := host.Load(); atKombifyMe && errors.Is(err, os.ErrNotExist) {
			// A way in that never came up is opened when the change is repeated.
			// One that somebody closed stays closed.
			if off, offErr := host.SwitchedOff(); change.Status == localowner.DomainUnchanged && offErr == nil && !off {
				return runReachEnable(commandContext(cmd), cmd, root, reachEnableOptions{kombifyMe: true})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "The way in from outside stays closed. %s opens it.\n", enable)
		}
	case remotereach.ModeOwnerToken:
		fmt.Fprintln(cmd.OutOrStdout(), "Your own tunnel led into this homelab, and the change disconnected it. Its token is not kept here, so connect it again: stackkit reach enable --owner-token-file <file>.")
	case remotereach.ModeWalletItem:
		fmt.Fprintln(cmd.OutOrStdout(), "A tunnel from the kombify Vault led into this homelab, and the change disconnected it. Connect it again: stackkit reach enable --wallet-item <tenant>/<item>.")
	default:
		fmt.Fprintf(cmd.OutOrStdout(), "Nothing tells any more whether this homelab was reached from outside before the change, so the way in stays closed. %s opens it.\n", enable)
	}
	return nil
}

// keepJSONResultAlone sends what the steps print to stderr while the command
// answers one JSON result on stdout. It returns what undoes that.
func keepJSONResultAlone(cmd *cobra.Command) func() {
	if !machineOutputCommandActive {
		return func() {}
	}
	out := cmd.OutOrStdout()
	cmd.SetOut(cmd.ErrOrStderr())
	return func() { cmd.SetOut(out) }
}

// closeReachForHomeOnly ends the way in from outside. Stopping the connector on
// this server is what closes it. kombify Me then removes the tunnel and its
// names, and with them the sign-in name; without an answer they lead nowhere,
// and repeating the command removes them. The registration stays, so the
// homelab can get the same address again without another mail.
func closeReachForHomeOnly(ctx context.Context, cmd *cobra.Command, root string) error {
	host := reachHost(root)
	registration, regErr := mereach.LoadRegistration(root)
	var asked error
	if err := host.Close(ctx, false, func() error {
		if regErr != nil {
			return nil
		}
		// Recorded until kombify Me confirms it gone, also without a trace of
		// it here: an earlier release left none.
		return host.NoteTunnel(registration.Base, "")
	}, func(ctx context.Context) error {
		bounded, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		removed, err := identity.RemoveKombifyMeTunnel(bounded, root, host)
		noteTunnelsLeft(cmd, removed.Left)
		asked = err // The way in is closed whatever kombify Me answers.
		return nil
	}); err != nil {
		return err
	}
	switch {
	case errors.Is(regErr, mereach.ErrNoRegistration) || errors.Is(regErr, mereach.ErrRegistrationPending):
	case regErr != nil:
		fmt.Fprintf(cmd.ErrOrStderr(), "Nothing leads into this homelab from outside any more, but its registration with kombify Me cannot be read here, so its names there stay and lead nowhere: %v\n", regErr)
	case asked != nil:
		fmt.Fprintf(cmd.ErrOrStderr(), "Nothing leads into this homelab from outside any more, but kombify Me did not remove its side of the tunnel; repeat this command to try again: %v\n", asked)
	default:
		fmt.Fprintln(cmd.OutOrStdout(), "The way in from outside is closed. The kombify.me address stays reserved for this homelab.")
	}
	return nil
}
