package commands

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func newBreakGlassSetupCommand() *cobra.Command {
	var approved, rotate, asJSON bool
	var sealTo, attemptID string
	var destinations recoverySetDestinations
	command := &cobra.Command{
		Use:   "setup",
		Short: "Create the recovery key and code, show both once and write the first recovery set",
		Long: `Create the Owner's recovery key and recovery code on the Authority, print both
exactly once, write the first recovery set and open it with the key as a
restore would.

Store the recovery key offline and apart from the recovery set: whoever
holds both holds the Authority's identity. StackKits keeps only the public
half of the key, so it can write new sets but never read one. kombify never
receives the key. Recovery is ready once the Owner confirmed that both are
stored: at a terminal by typing back one group of the code, otherwise with
'stackkit break-glass acknowledge'. --rotate replaces an existing key and
code; it asks for the Owner's passkey step-up on an enrolled Owner device in
the Hub first.

--seal-to encrypts the key and code to a P-256 public key that a browser made
for this one setup. The output then holds only that envelope, never the key or
code. --attempt-id names that one request and works once. The envelope also
holds a confirmation token, and only 'break-glass acknowledge' with that token
confirms such a setup. It may replace a key the Owner never confirmed, but not a
confirmed one.`,
		Example: `  # First setup, with a copy of the set on a mounted backup disk
  stackkit break-glass setup --owner-approve --target /mnt/backup

  # Machine-readable, for the setup flow that shows key and code once
  stackkit break-glass setup --owner-approve --backup-target --json

  # For the Homelab app: only the browser that made the key can read the result
  stackkit break-glass setup --owner-approve --seal-to <public-key> --attempt-id <random-id> --backup-target-if-bound --json`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !approved {
				return errors.New("break-glass setup requires --owner-approve")
			}
			root := getWorkDir()
			if cmd.Flags().Changed("seal-to") {
				return runSealedRecoverySetup(cmd, root, sealTo, attemptID, destinations)
			}
			if rotate {
				if err := requireCustodyChangeStepUp(cmd, root, "recovery-rotate", "Replace the recovery key and recovery code"); err != nil {
					return err
				}
			}
			var secrets identity.RecoverySecrets
			if err := withLifecycleMutation(root, "break-glass setup", func() error {
				var err error
				secrets, err = identity.SetupRecovery(root, rotate, time.Now())
				return err
			}); err != nil {
				return err
			}
			written, writeErr := writeRecoverySetEverywhere(cmd.Context(), root, destinations, secrets.RecoveryKey)
			if asJSON {
				data := map[string]any{"recoveryKey": secrets.RecoveryKey, "recoveryCode": secrets.RecoveryCode, "recipient": secrets.Recipient, "set": written, "next": acknowledgeCommandFor(secrets)}
				if writeErr != nil {
					data["setError"] = writeErr.Error()
				}
				if err := writeCommandResultStatus(cmd, cmd.CommandPath(), commandStatus(writeErr), data); err != nil {
					return err
				}
				return writeErr
			}
			printRecoverySecrets(cmd.OutOrStdout(), secrets)
			if writeErr != nil {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "The recovery set was not written: %v\nRetry with: stackkit break-glass write\n", writeErr)
			} else {
				printRecoverySetWrite(cmd, written)
			}
			return errors.Join(writeErr, confirmRecoveryCustody(cmd, root, secrets))
		},
	}
	command.Flags().BoolVar(&approved, "owner-approve", false, "Authorize creating (or with --rotate replacing) the recovery key and code")
	command.Flags().BoolVar(&rotate, "rotate", false, "Replace an existing recovery key and code")
	command.Flags().StringVar(&sealTo, "seal-to", "", "Return key and code only encrypted to this P-256 public key (65 raw bytes, base64url)")
	command.Flags().StringVar(&attemptID, "attempt-id", "", "Single-use name of this --seal-to request (22 to 64 base64url characters)")
	command.MarkFlagsRequiredTogether("seal-to", "attempt-id")
	command.Flags().BoolVar(&asJSON, "json", false, "Print a JSON result; without --seal-to it contains the recovery key and code")
	command.MarkFlagsMutuallyExclusive("seal-to", "rotate")
	destinations.flags(command)
	return command
}

// runSealedRecoverySetup creates the recovery for an Owner without a terminal.
// Every secret leaves this process only inside the envelope. A setup whose
// recovery set could not be written and opened is taken back, together with the
// file; once that set is recorded the setup stands, and a copy that failed is
// only reported.
func runSealedRecoverySetup(cmd *cobra.Command, root, sealTo, attemptID string, destinations recoverySetDestinations) error {
	key, err := identity.ParseRecoveryEnvelopeKey(sealTo)
	if err != nil {
		return err
	}
	var setup identity.SealedRecoverySetup
	var written recoverySetWrite
	result := map[string]any{}
	if err := withLifecycleMutation(root, "break-glass setup", func() error {
		if err := resumeRecoveryRuntime(cmd.Context(), root); err != nil {
			return err
		}
		var err error
		if setup, err = identity.SetupSealedRecovery(root, key, attemptID, time.Now()); err != nil {
			return err
		}
		local, err := writeLocalRecoverySet(cmd.Context(), root, setup.RecoveryKey)
		if err != nil {
			return errors.Join(fmt.Errorf("recovery was not set up: %w", err), setup.Discard())
		}
		if err := copyRecoverySet(cmd.Context(), root, destinations, &local); err != nil {
			result["copyError"] = err.Error()
		}
		written = local.recoverySetWrite
		return nil
	}); err != nil {
		return err
	}
	result["sealed"], result["set"] = setup.Envelope, written
	return writeCommandResult(cmd, cmd.CommandPath(), result)
}

const breakGlassAcknowledgeCommand = "stackkit break-glass acknowledge --owner-approve"

// acknowledgeCommandFor confirms exactly the key and code just shown.
func acknowledgeCommandFor(secrets identity.RecoverySecrets) string {
	return breakGlassAcknowledgeCommand + " --setup-id " + identity.RecoverySetupID(secrets.Recipient)
}

func newBreakGlassAcknowledgeCommand() *cobra.Command {
	var approved, asJSON bool
	var setupID, confirmationFile string
	command := &cobra.Command{
		Use:   "acknowledge",
		Short: "Confirm that the recovery key and code are stored offline",
		Long: `Record on the Authority that the Owner stored the recovery key and recovery
code offline. Recovery counts as ready only after this confirmation. It needs
neither the key nor the code. From then on only 'break-glass setup --rotate'
with the Owner's passkey step-up replaces them. A recovery set up before
StackKits asked for the confirmation stays ready and can be confirmed the same
way.

A setup made with --seal-to needs --setup-id and the token from inside its
envelope: it shows that the envelope was opened. --confirmation-file reads that
token from a file, or from standard input with "-", never from an argument.`,
		Example: `  # After you wrote down the recovery key and code
  stackkit break-glass acknowledge --owner-approve

  # For a setup made with --seal-to, with the token on standard input
  stackkit break-glass acknowledge --owner-approve --setup-id <id> --confirmation-file - --json`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !approved {
				return errors.New("break-glass acknowledge requires --owner-approve")
			}
			root := getWorkDir()
			var confirmation string
			if cmd.Flags().Changed("confirmation-file") {
				var err error
				if confirmation, err = readRecoverySecret(cmd, confirmationFile, "Confirmation token: "); err != nil {
					return err
				}
			}
			if err := withLifecycleMutation(root, "break-glass acknowledge", func() error {
				if err := resumeRecoveryRuntime(cmd.Context(), root); err != nil {
					return err
				}
				return identity.AcknowledgeRecovery(root, setupID, confirmation, time.Now())
			}); err != nil {
				return err
			}
			reportOffsiteKey(cmd, root)
			readiness, err := identity.LoadRecoverySetReadiness(root)
			if err != nil {
				return err
			}
			if asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), map[string]any{"readiness": readiness})
			}
			printRecoveryConfirmed(cmd, readiness)
			return nil
		},
	}
	command.Flags().BoolVar(&approved, "owner-approve", false, "Confirm that the Owner stored the recovery key and code offline")
	command.Flags().StringVar(&setupID, "setup-id", "", "Confirm only the setup with this ID")
	command.Flags().StringVar(&confirmationFile, "confirmation-file", "", "Read the token from inside the envelope of a --seal-to setup from this file, or from standard input with \"-\"")
	command.Flags().BoolVar(&asJSON, "json", false, "Print a JSON result")
	return command
}

func printRecoverySecrets(out io.Writer, secrets identity.RecoverySecrets) {
	_, _ = fmt.Fprintln(out, "RECOVERY KEY (shown once; keep it offline and never with the recovery set):")
	_, _ = fmt.Fprintln(out, "  "+secrets.RecoveryKey)
	_, _ = fmt.Fprintln(out, "RECOVERY CODE (shown once; registers a new Owner passkey once):")
	_, _ = fmt.Fprintln(out, "  "+secrets.RecoveryCode)
}

func printRecoveryConfirmed(cmd *cobra.Command, readiness identity.RecoverySetReadiness) {
	if readiness.Ready {
		cmd.Println("Confirmed: recovery is ready.")
		return
	}
	cmd.Printf("Confirmed. Recovery is not ready yet. Next: %s\n", readiness.Next)
}

// reportOffsiteKey gives the off-site copies the confirmed key. The confirmation
// stands either way.
func reportOffsiteKey(cmd *cobra.Command, root string) {
	if err := sealOffsiteKeyAgain(cmd.Context(), root, io.Discard); err != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "The off-site copies still open with the former recovery key only; keep it until 'stackkit backup target copy' succeeds: %v\n", err)
	}
}

// confirmRecoveryCustody asks an Owner at a terminal to type back the last
// group of the code just shown, and records the confirmation when it matches.
// Everyone else confirms later with break-glass acknowledge.
func confirmRecoveryCustody(cmd *cobra.Command, root string, secrets identity.RecoverySecrets) error {
	input, ok := cmd.InOrStdin().(*os.File)
	if !ok || !term.IsTerminal(int(input.Fd())) {
		cmd.Println("Store both offline, then confirm it: " + acknowledgeCommandFor(secrets))
		return nil
	}
	groups := strings.Split(secrets.RecoveryCode, "-")
	expected := groups[len(groups)-1]
	reader := bufio.NewReader(input)
	for range 3 {
		cmd.Print("Store both offline now. Then type the last group of the recovery code to confirm: ")
		line, err := reader.ReadString('\n')
		if strings.EqualFold(strings.TrimSpace(line), expected) {
			if err := withLifecycleMutation(root, "break-glass acknowledge", func() error {
				// Another setup may have replaced this one while the Owner typed.
				return identity.AcknowledgeRecovery(root, identity.RecoverySetupID(secrets.Recipient), "", time.Now())
			}); err != nil {
				return err
			}
			reportOffsiteKey(cmd, root)
			readiness, err := identity.LoadRecoverySetReadiness(root)
			if err != nil {
				return err
			}
			printRecoveryConfirmed(cmd, readiness)
			return nil
		}
		if err != nil {
			break
		}
	}
	cmd.Println("Not confirmed, so recovery is not ready yet. Once both are stored: " + acknowledgeCommandFor(secrets))
	return nil
}
