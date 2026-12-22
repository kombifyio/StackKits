package commands

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/spf13/cobra"
)

// Owner-approved enablement and local custody projection for signing in to
// user-tier homelab services with a kombify account (D-2026-12-16-08,
// platform-4693ag Slice 3). Enablement defaults to OFF and is stored
// independently of agent-link.json; enabling or disabling requires an explicit
// Owner passkey step-up (class kombify-signin) approved in the Hub.
func init() {
	group := &cobra.Command{
		Use:   "kombify-signin",
		Short: "Enable, disable or inspect Owner-approved kombify-account sign-in on this homelab",
		Long: "Sign-in with a kombify account is an optional, Owner-approved addition for user-tier homelab services. " +
			"It defaults to OFF even when an agent link is pinned, requires an explicit Owner passkey step-up in the Hub " +
			"to turn on or off, and clears automatically on unlink, key rotation, new binding generation, or owner change. " +
			"Disabling kombify-account sign-in leaves the agent link untouched. The homelab's own passkey always keeps working " +
			"offline and remains required for administration, Vault, secrets and recovery.",
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	}

	enable := &cobra.Command{
		Use:   "enable",
		Short: "Enable kombify-account sign-in with an Owner passkey step-up bound to the pinned node key and sign-in origin",
		Args:  cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: runIdentityKombifySignInEnable,
	}
	enable.Flags().String("signin-origin", "", "Canonical https://<host> sign-in origin (defaults to this node's public Hub or key-bound kombifyid.com origin)")
	enable.Flags().Duration("wait", 5*time.Minute, "How long to wait for the Owner's passkey step-up in the Hub")
	enable.Flags().Bool("owner-approve", false, "Approve requesting an Owner passkey step-up to enable kombify-account sign-in")
	enable.Flags().Bool("json", false, "Emit the updated projection as a command result")

	disable := &cobra.Command{
		Use:   "disable",
		Short: "Disable kombify-account sign-in with an Owner passkey step-up without modifying the agent link",
		Args:  cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: runIdentityKombifySignInDisable,
	}
	disable.Flags().Duration("wait", 5*time.Minute, "How long to wait for the Owner's passkey step-up in the Hub")
	disable.Flags().Bool("owner-approve", false, "Approve requesting an Owner passkey step-up to disable kombify-account sign-in")
	disable.Flags().Bool("json", false, "Emit the updated projection as a command result")

	status := &cobra.Command{
		Use:   "status",
		Short: "Show the local kombify-account sign-in policy, projected key, sign-in origin and D10 member mapping",
		Args:  cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			projection, err := identity.LoadHomeKombifySignInProjection(getWorkDir())
			if err != nil {
				return err
			}
			return writeCommandResult(cmd, cmd.CommandPath(), projection)
		},
	}
	status.Flags().Bool("json", false, "Emit the projection as a command result")

	group.AddCommand(enable, disable, status)
	identityCmd.AddCommand(group)
}

func runIdentityKombifySignInEnable(cmd *cobra.Command, _ []string) error {
	root := getWorkDir()
	approved, _ := cmd.Flags().GetBool("owner-approve")
	if !approved {
		return errors.New("kombify-signin enable requires --owner-approve")
	}
	wait, _ := cmd.Flags().GetDuration("wait")
	if wait <= 0 {
		return errors.New("--wait must be positive")
	}
	if _, err := localevidence.LoadOwnerCustody(root); err != nil {
		return errors.New("kombify-signin enable runs on the host that holds this node's Owner custody")
	}
	origin, _ := cmd.Flags().GetString("signin-origin")
	origin = strings.TrimSpace(origin)
	if origin == "" {
		resolved, err := identity.DefaultHomeKombifySignInOrigin(root)
		if err != nil {
			return fmt.Errorf("kombify-signin enable needs a valid public https://<host> --signin-origin: %w", err)
		}
		origin = resolved
	}
	action, req, err := identity.HomeKombifySignInEnableStepUpAction(root, origin)
	if err != nil {
		return err
	}
	summary := fmt.Sprintf("Allow signing in to user-tier services with kombify accounts at %s (key %s)", req.SignInOrigin, shortDigest(req.LinkKeyRef))
	stepUp, err := openOrCreateKombifySignInStepUp(cmd, root, action, summary)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), wait)
	defer cancel()
	if _, err := identity.AwaitEnableHomeKombifySignIn(ctx, root, req.SignInOrigin, stepUp, time.Second); err != nil {
		if errors.Is(err, identity.ErrHomeStepUpRequestExpired) {
			return fmt.Errorf("%w; enroll an Owner device in the Hub at home first if you have none, then run the command again", err)
		}
		return fmt.Errorf("the Owner step-up to enable kombify-account sign-in was not accepted: %w", err)
	}
	projection, err := identity.LoadHomeKombifySignInProjection(root)
	if err != nil {
		return err
	}
	return writeCommandResult(cmd, cmd.CommandPath(), projection)
}

func runIdentityKombifySignInDisable(cmd *cobra.Command, _ []string) error {
	root := getWorkDir()
	approved, _ := cmd.Flags().GetBool("owner-approve")
	if !approved {
		return errors.New("kombify-signin disable requires --owner-approve")
	}
	wait, _ := cmd.Flags().GetDuration("wait")
	if wait <= 0 {
		return errors.New("--wait must be positive")
	}
	if _, err := localevidence.LoadOwnerCustody(root); err != nil {
		return errors.New("kombify-signin disable runs on the host that holds this node's Owner custody")
	}
	action, err := identity.HomeKombifySignInDisableStepUpAction()
	if err != nil {
		return err
	}
	const summary = "Disable signing in to this homelab with kombify accounts (keeps the agent link active)"
	stepUp, err := openOrCreateKombifySignInStepUp(cmd, root, action, summary)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), wait)
	defer cancel()
	if _, err := identity.AwaitDisableHomeKombifySignIn(ctx, root, stepUp, time.Second); err != nil {
		if errors.Is(err, identity.ErrHomeStepUpRequestExpired) {
			return fmt.Errorf("%w; enroll an Owner device in the Hub at home first if you have none, then run the command again", err)
		}
		return fmt.Errorf("the Owner step-up to disable kombify-account sign-in was not accepted: %w", err)
	}
	projection, err := identity.LoadHomeKombifySignInProjection(root)
	if err != nil {
		return err
	}
	return writeCommandResult(cmd, cmd.CommandPath(), projection)
}

func openOrCreateKombifySignInStepUp(cmd *cobra.Command, root string, action identity.HomeStepUpAction, summary string) (identity.HomeOwnerStepUpRequest, error) {
	stepUp, open := identity.OpenHomeOwnerStepUpRequest(root, action, time.Now())
	if !open {
		var err error
		if stepUp, err = identity.RequestHomeOwnerStepUp(root, action, summary, time.Now()); err != nil {
			return identity.HomeOwnerStepUpRequest{}, err
		}
		hub := "the Hub"
		if address, addressErr := localevidence.LocalIdentityRuntimeAddress(root); addressErr == nil {
			hub = "https://" + address.ServiceHost("base") + identity.HomeHubPathPrefix
		}
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Approve \"%s\" with your passkey on an enrolled Owner device: open %s and choose Approve (request %s, valid for 5 minutes).\n", summary, hub, stepUp.ID)
	}
	return stepUp, nil
}
