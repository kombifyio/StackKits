package commands

import (
	"errors"
	"time"

	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/spf13/cobra"
)

func newBreakGlassRedeemCommand() *cobra.Command {
	var approved, asJSON bool
	var codeFile string
	command := &cobra.Command{
		Use:   "redeem",
		Short: "Redeem the recovery code at this console for a new Owner passkey",
		Long: `Redeem the recovery code at the Authority's console. It yields a Pocket ID
link, valid for 20 minutes, that registers a new passkey for the Owner
account; the code is then used up (replace it with 'stackkit break-glass
code'). A pending Owner device recovery ends. The code is read from
--code-file or standard input, never from an argument.`,
		Example:     `  stackkit break-glass redeem --owner-approve`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !approved {
				return errors.New("break-glass redeem requires --owner-approve")
			}
			code, err := readRecoverySecret(cmd, codeFile, "Recovery code: ")
			if err != nil {
				return err
			}
			root := getWorkDir()
			link, err := identity.RedeemRecoveryCodeAtConsole(cmd.Context(), root, code, identity.LocalRecoveryPasskeyIssuer(root), time.Now())
			if err != nil {
				return err
			}
			if asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), link)
			}
			cmd.Printf("Open this link within 20 minutes and register a new passkey:\n%s\n", link.URL)
			cmd.Println("Then replace the used recovery code: stackkit break-glass code --owner-approve")
			return nil
		},
	}
	command.Flags().BoolVar(&approved, "owner-approve", false, "Authorize redeeming the recovery code")
	command.Flags().StringVar(&codeFile, "code-file", "", "Read the recovery code from this file instead of standard input")
	command.Flags().BoolVar(&asJSON, "json", false, "Print a JSON result")
	return command
}

func newBreakGlassCodeCommand() *cobra.Command {
	var approved, asJSON bool
	command := &cobra.Command{
		Use:   "code",
		Short: "Replace the recovery code and show the new one once",
		Long: `Replace the recovery code and show the new one once. A custody change: the
Owner approves it with a passkey step-up on an enrolled Owner device in the
Hub before the code changes.`,
		Example:     `  stackkit break-glass code --owner-approve`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !approved {
				return errors.New("break-glass code requires --owner-approve")
			}
			root := getWorkDir()
			if err := requireCustodyChangeStepUp(cmd, root, "recovery-code", "Replace the recovery code"); err != nil {
				return err
			}
			code, err := identity.RotateRecoveryCode(root, time.Now())
			if err != nil {
				return err
			}
			if asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), map[string]string{"recoveryCode": code})
			}
			cmd.Println("RECOVERY CODE (shown once; registers a new Owner passkey once):")
			cmd.Println("  " + code)
			cmd.Println("Write a new recovery set so it carries this code: stackkit break-glass write")
			return nil
		},
	}
	command.Flags().BoolVar(&approved, "owner-approve", false, "Authorize replacing the recovery code")
	command.Flags().BoolVar(&asJSON, "json", false, "Print a JSON result that contains the new code")
	return command
}

func newBreakGlassCancelCommand() *cobra.Command {
	var approved bool
	command := &cobra.Command{
		Use:         "cancel",
		Short:       "Cancel a pending Owner device recovery",
		Example:     `  stackkit break-glass cancel --owner-approve`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !approved {
				return errors.New("break-glass cancel requires --owner-approve")
			}
			cancelled, err := identity.CancelRecoveryAtConsole(getWorkDir(), time.Now())
			if err != nil {
				return err
			}
			if cancelled {
				cmd.Println("The pending Owner device recovery was cancelled.")
			} else {
				cmd.Println("No Owner device recovery was pending.")
			}
			return nil
		},
	}
	command.Flags().BoolVar(&approved, "owner-approve", false, "Authorize cancelling the pending recovery")
	return command
}

func newBreakGlassStatusCommand() *cobra.Command {
	var asJSON bool
	command := &cobra.Command{
		Use:     "status",
		Short:   "Show the recovery state without secrets",
		Example: `  stackkit break-glass status --json`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			status, err := identity.LoadRecoveryStatus(getWorkDir())
			if err != nil {
				return err
			}
			readiness, err := identity.LoadRecoverySetReadiness(getWorkDir())
			if err != nil {
				return err
			}
			if asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), struct {
					identity.RecoveryStatus
					Readiness identity.RecoverySetReadiness `json:"readiness"`
				}{status, readiness})
			}
			if !status.Configured {
				cmd.Println("Recovery is not set up. Run: stackkit break-glass setup --owner-approve")
				return nil
			}
			cmd.Printf("Recovery set up %s; recovery code issued %s", status.ConfiguredAt.Format(time.RFC3339), status.CodeIssuedAt.Format(time.RFC3339))
			if status.CodeConsumed {
				cmd.Print(" and used (replace it: stackkit break-glass code --owner-approve)")
			}
			cmd.Println(".")
			if readiness.Ready {
				cmd.Printf("Recovery set for %s written %s: recovery is ready.\n", status.SetIdentityOrigin, status.SetWrittenAt.Format(time.RFC3339))
			} else {
				cmd.Printf("Recovery is NOT ready. Run: %s\n", readiness.Next)
			}
			if status.AwaitsBrowser {
				cmd.Println("This recovery was set up in the Homelab app and waits for the confirmation there.")
			} else if !readiness.Acknowledged {
				cmd.Println("You have not confirmed that the recovery key and code are stored offline. Confirm with: " + breakGlassAcknowledgeCommand)
			}
			if readiness.SetWritten && !readiness.OffServerCopy {
				cmd.Println("StackKits knows of no copy of the recovery set off this server.")
			}
			if status.NoticesUnpublished {
				cmd.Println("The Owner devices do not see the latest recovery notices yet. StackKits publishes them again on its own.")
			}
			if status.Pending != nil {
				cmd.Printf("Owner device recovery pending from device %s, eligible %s.\n", status.Pending.Device, status.Pending.EligibleAt.Format(time.RFC3339))
			}
			return nil
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "Print a JSON result")
	return command
}

func newBreakGlassNoticesCommand() *cobra.Command {
	var asJSON bool
	command := &cobra.Command{
		Use:     "notices",
		Short:   "List the recovery notices addressed to the Owner devices",
		Example: `  stackkit break-glass notices --json`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			notices, err := identity.ListRecoveryNotices(getWorkDir())
			if err != nil {
				return err
			}
			if asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), map[string]any{"notices": notices})
			}
			if len(notices) == 0 {
				cmd.Println("No recovery notices.")
			}
			for _, notice := range notices {
				cmd.Printf("%s  %s  from %s  to %d Owner device(s)\n", notice.CreatedAt.Format(time.RFC3339), notice.Kind, notice.Origin, len(notice.Devices))
			}
			return nil
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "Print a JSON result")
	return command
}
