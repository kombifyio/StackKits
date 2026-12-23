package commands

// stackkit break-glass: the Owner's recovery surface at the Authority
// (homelab identity target §9). The break-glass bundle is the encrypted
// recovery set of internal/identity: the Authority's identity custody and the
// Pocket ID and step-ca databases, encrypted to the Owner's recovery key.
//
//   setup        create the recovery key and code, show both once, write a set;
//                with --seal-to only the Owner's browser can open key and code
//   acknowledge  record that the Owner stored key and code offline
//   write        write a new set (local copy, --target directory, --backup-target)
//   restore      restore a set onto a replacement Authority (same identity origin)
//   redeem       redeem the recovery code at the console: new Owner passkey link
//   code         replace the recovery code (after it was used)
//   cancel       cancel a pending Owner device recovery
//   status       recovery state without secrets
//   notices      recovery notices for the Owner devices
//   list         list sets in the local bundle directory
//   show-bundle  print the path of a node's set
//
// The bundle directory defaults to /var/lib/stackkit/recovery and can be
// redirected with --dir or STACKKIT_BREAK_GLASS_DIR.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"filippo.io/age"
	"github.com/kombifyio/stackkits/internal/docker"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/pocketidruntime"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// breakGlassDir is the value supplied via --dir (empty = "use default
// or the env-var override"). Resolved by breakGlassDirOrDefault.
var breakGlassDir string

const (
	// The object prefix starts with an upper-case letter, which no Kopia blob
	// ID does, so Kopia maintenance never lists or collects the set.
	recoverySetObjectPrefix = "StackKitsRecoverySet/"
	recoverySecretMaxInput  = 4 << 10
)

var breakGlassCmd = &cobra.Command{
	Use:   "break-glass",
	Short: "Owner recovery: recovery set, recovery key and recovery code",
	Long: `Owner recovery at the Authority.

The recovery set (the break-glass bundle) holds the Authority's identity
custody: Owner key, CA keys, Pocket ID keys and database, step-ca database,
device registry and device credential issuer key. It is encrypted to the
Owner's recovery key, which is shown once at setup and never stored here.
The separate recovery code registers a new Owner passkey once: at this
console at once (redeem), or from an enrolled Owner device after 24 hours
with notices to every Owner device.

Restoring the set onto a replacement Authority keeps the identity origin,
so existing passkeys keep working.`,
}

var breakGlassListCmd = &cobra.Command{
	Use:   "list",
	Short: "List break-glass bundles on this host",
	Example: `  # List the encrypted recovery sets in /var/lib/stackkit/recovery
  stackkit break-glass list

  # List sets copied to another directory
  stackkit break-glass list --dir ./recovery-copy`,
	RunE: func(cmd *cobra.Command, args []string) error {
		dir := breakGlassDirOrDefault()
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				cmd.Printf("No break-glass bundles found (directory %s does not exist).\n", dir)
				cmd.Println("Run 'stackkit break-glass setup --owner-approve' on the Authority to create one.")
				return nil
			}
			return fmt.Errorf("read %s: %w", dir, err)
		}
		bundles := []string{}
		for _, e := range entries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), "break-glass-") && strings.HasSuffix(e.Name(), ".age") {
				bundles = append(bundles, e.Name())
			}
		}
		if len(bundles) == 0 {
			cmd.Printf("No break-glass bundles found in %s.\n", dir)
			return nil
		}
		cmd.Printf("Break-glass bundles in %s:\n", dir)
		for _, name := range bundles {
			node := strings.TrimSuffix(strings.TrimPrefix(name, "break-glass-"), ".age")
			cmd.Printf("  %s  (node: %s)\n", name, node)
		}
		return nil
	},
}

var breakGlassShowBundleCmd = &cobra.Command{
	Use:   "show-bundle <node>",
	Short: "Print the path to a node's encrypted bundle",
	Example: `  # Print the bundle path of a node that stackkit break-glass list showed
  stackkit break-glass show-bundle <node>`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		node := args[0]
		if node == "" || strings.ContainsAny(node, "/\\") {
			return fmt.Errorf("invalid node name %q", node)
		}
		path := filepath.Join(breakGlassDirOrDefault(), identity.RecoveryBundleName(node))
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				return fmt.Errorf("no bundle found for node %q at %s", node, path)
			}
			return fmt.Errorf("stat %s: %w", path, err)
		}
		// Path on stdout (so the caller can pipe it into age -d / cp / etc.),
		// metadata on stderr so it does not pollute the pipe.
		cmd.Printf("%s\n", path)
		fmt.Fprintf(cmd.ErrOrStderr(), "Size: %d bytes\nModified: %s\n", info.Size(), info.ModTime().Format("2006-01-02 15:04:05"))
		return nil
	},
}

type recoverySetDestinations struct {
	target       string
	backupTarget bool
	// backupTargetIfBound uploads only when a target is bound; a failed upload
	// is then reported and leaves the local set valid.
	backupTargetIfBound bool
}

func (d *recoverySetDestinations) flags(command *cobra.Command) {
	command.Flags().StringVar(&d.target, "target", "", "Also copy the set into this directory of the Owner's backup target (mounted disk, NAS)")
	command.Flags().BoolVar(&d.backupTarget, "backup-target", false, "Also upload the set to the S3 backup target bound with 'stackkit backup target import'")
	command.Flags().BoolVar(&d.backupTargetIfBound, "backup-target-if-bound", false, "Like --backup-target when a target is bound; otherwise, or when the upload fails, keep the local set and report it")
	command.MarkFlagsMutuallyExclusive("backup-target", "backup-target-if-bound")
}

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
				if err := writeCommandResult(cmd, cmd.CommandPath(), data); err != nil {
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

// newBreakGlassResumeCommand only cleans up: it unpauses the containers a
// killed recovery command noted, and nothing else. Homelab's Guard runs it
// after such a command, so nobody waits for the next one to sign in.
func newBreakGlassResumeCommand() *cobra.Command {
	var asJSON bool
	command := &cobra.Command{
		Use:   "resume",
		Short: "Unpause the identity runtime after an interrupted recovery command",
		Long: `Unpause the identity runtime that a recovery command paused and could not
unpause because it was killed. Only the containers that command noted are
unpaused; without such a note nothing happens. Running it again is safe.`,
		Example: `  # After a recovery command was killed and nobody can sign in
  stackkit break-glass resume`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			root := getWorkDir()
			// Without a note there is nothing to clean up, whatever else runs on
			// this workspace. The lock below reads the note again.
			noted, err := identity.RecoveryPause(root)
			if err == nil && len(noted) > 0 {
				err = withLifecycleMutation(root, "break-glass resume", func() error { return resumeRecoveryRuntime(cmd.Context(), root) })
			}
			if err != nil {
				return fmt.Errorf("%w: %w", errIdentityRuntimePaused, err)
			}
			if asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), map[string]any{"resumed": len(noted) > 0})
			}
			if len(noted) == 0 {
				cmd.Println("No recovery command left the identity runtime paused.")
			} else {
				cmd.Println("The identity runtime runs again.")
			}
			return nil
		},
	}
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

func newBreakGlassWriteCommand() *cobra.Command {
	var asJSON bool
	var destinations recoverySetDestinations
	command := &cobra.Command{
		Use:   "write",
		Short: "Write a new recovery set of the Authority's identity custody",
		Long: `Write a new recovery set: the local copy in the bundle directory and,
when given, a copy in a backup target directory and an upload to the bound S3
backup target (object StackKitsRecoverySet/<site>/<node>.age below its
prefix). Pocket ID and step-ca are paused for the few seconds the databases
are read, so the set is crash-consistent. Write a new set after identity
changes such as new members or devices.`,
		Example: `  # Write the set and upload it to the bound S3 backup target
  stackkit break-glass write --backup-target`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			written, err := writeRecoverySetEverywhere(cmd.Context(), getWorkDir(), destinations, "")
			if err != nil {
				return err
			}
			if asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), written)
			}
			printRecoverySetWrite(cmd, written)
			return nil
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "Print a JSON result")
	destinations.flags(command)
	return command
}

type recoverySetWrite struct {
	BundlePath         string    `json:"bundlePath"`
	TargetPath         string    `json:"targetPath,omitempty"`
	BackupTargetObject string    `json:"backupTargetObject,omitempty"`
	IdentityOrigin     string    `json:"identityOrigin"`
	Node               string    `json:"node"`
	Volumes            []string  `json:"volumes"`
	CreatedAt          time.Time `json:"createdAt"`
	// Verification is what was proven about the local file after writing.
	Verification string `json:"verification"`
	// OffServerCopy: the bound backup target accepted this set. A --target
	// directory does not count, because StackKits cannot tell where it lives.
	OffServerCopy       bool `json:"offServerCopy"`
	OffServerCopyFailed bool `json:"offServerCopyFailed,omitempty"`
}

func printRecoverySetWrite(cmd *cobra.Command, written recoverySetWrite) {
	cmd.Printf("Recovery set for %s (%s) written:\n  %s\n", written.Node, written.IdentityOrigin, written.BundlePath)
	if written.TargetPath != "" {
		cmd.Printf("  %s\n", written.TargetPath)
	}
	if written.BackupTargetObject != "" {
		cmd.Printf("  %s\n", written.BackupTargetObject)
	}
	if !written.OffServerCopy {
		cmd.Println("StackKits knows of no copy off this server. Bind a backup target (stackkit backup target import) or copy the set to another place yourself.")
	}
}

// writeRecoverySetEverywhere writes and verifies the local set, records it, and
// then copies it to the destinations. With the recovery key, which only a setup
// holds, the file is opened as a restore would open it before it replaces the
// previous set; without it the bytes on disk are compared with those encrypted.
func writeRecoverySetEverywhere(ctx context.Context, root string, destinations recoverySetDestinations, recoveryKey string) (recoverySetWrite, error) {
	var local localRecoverySet
	err := withLifecycleMutation(root, "break-glass write", func() error {
		var err error
		if local, err = writeLocalRecoverySet(ctx, root, recoveryKey); err != nil {
			return err
		}
		return copyRecoverySet(ctx, root, destinations, &local)
	})
	return local.recoverySetWrite, err
}

type localRecoverySet struct {
	recoverySetWrite
	manifest identity.RecoverySetManifest
	set      []byte
}

// writeLocalRecoverySet replaces the node's set file. Until the new set is
// recorded the previous file is kept, and it returns to its place when the
// record fails. The caller holds the lifecycle mutation.
func writeLocalRecoverySet(ctx context.Context, root, recoveryKey string) (localRecoverySet, error) {
	var local localRecoverySet
	if err := resumeRecoveryRuntime(ctx, root); err != nil {
		return local, err
	}
	volumes, err := recoveryRuntimeVolumes(ctx, root)
	if err != nil {
		return local, err
	}
	dir := breakGlassDirOrDefault()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return local, err
	}
	temporary, err := os.CreateTemp(dir, ".break-glass-*.age")
	if err != nil {
		return local, err
	}
	defer func() { _ = os.Remove(temporary.Name()) }()
	digest := sha256.New()
	pauseErr := withRecoveryRuntimePaused(ctx, root, volumes, func(paused context.Context) error {
		local.manifest, err = identity.StreamRecoverySet(root, volumes, contextWriter{paused, io.MultiWriter(temporary, digest)}, time.Now())
		return err
	})
	if pauseErr == nil {
		pauseErr = temporary.Sync()
	}
	if closeErr := temporary.Close(); pauseErr == nil {
		pauseErr = closeErr
	}
	if pauseErr != nil {
		return local, pauseErr
	}
	if err := os.Chmod(temporary.Name(), 0o600); err != nil {
		return local, err
	}
	manifest := local.manifest
	set, verification, err := verifyRecoverySetFile(root, temporary.Name(), digest.Sum(nil), recoveryKey, manifest)
	if err != nil {
		return local, err
	}
	bundle := filepath.Join(dir, identity.RecoveryBundleName(manifest.NodeRef))
	putBack, err := replaceRecoverySetFile(temporary.Name(), bundle)
	if err != nil {
		return local, err
	}
	if err := identity.RecordRecoverySetWritten(root, manifest, verification); err != nil {
		return local, errors.Join(err, putBack())
	}
	_ = os.Remove(previousRecoverySetPath(bundle))
	local.set = set
	local.recoverySetWrite = recoverySetWrite{BundlePath: bundle, IdentityOrigin: manifest.IdentityOrigin, Node: manifest.NodeRef, CreatedAt: manifest.CreatedAt, Volumes: []string{}, Verification: verification}
	for _, volume := range manifest.Volumes {
		local.Volumes = append(local.Volumes, volume.Name)
	}
	return local, nil
}

func previousRecoverySetPath(bundle string) string {
	return filepath.Join(filepath.Dir(bundle), ".previous-"+filepath.Base(bundle))
}

// replaceRecoverySetFile puts the new set at bundle in one step and keeps a copy
// of the previous one beside it. putBack restores what was there before.
func replaceRecoverySetFile(set, bundle string) (putBack func() error, err error) {
	before, err := os.ReadFile(bundle) //nolint:gosec // the node's own set
	switch {
	case errors.Is(err, os.ErrNotExist):
		putBack = func() error { return os.Remove(bundle) }
	case err != nil:
		return nil, err
	default:
		previous := previousRecoverySetPath(bundle)
		if err := writeRecoverySetCopy(previous, before); err != nil {
			return nil, err
		}
		putBack = func() error { return os.Rename(previous, bundle) }
	}
	return putBack, os.Rename(set, bundle)
}

// copyRecoverySet copies the recorded local set to the destinations.
func copyRecoverySet(ctx context.Context, root string, destinations recoverySetDestinations, local *localRecoverySet) error {
	manifest := local.manifest
	if destinations.target != "" {
		target := filepath.Join(destinations.target, filepath.Base(local.BundlePath))
		if err := writeRecoverySetCopy(target, local.set); err != nil {
			return fmt.Errorf("copy the recovery set to %s: %w", destinations.target, err)
		}
		local.TargetPath = target
	}
	if !destinations.backupTarget && !destinations.backupTargetIfBound {
		return nil
	}
	if destinations.backupTargetIfBound {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, recoveryCopyLimit)
		defer cancel()
	}
	object, noTarget, err := putBackupTargetObject(ctx, recoverySetObjectPrefix+manifest.SiteRef+"/"+manifest.NodeRef+".age", local.set)
	if noTarget {
		if destinations.backupTargetIfBound {
			return nil
		}
		return err
	}
	local.BackupTargetObject = object
	if err == nil {
		err = identity.RecordRecoverySetOffServer(root, manifest)
	}
	if err != nil {
		local.OffServerCopyFailed = true
		if destinations.backupTargetIfBound {
			return nil
		}
		return err
	}
	local.OffServerCopy = true
	return nil
}

// verifyRecoverySetFile reads the set just written back from disk.
func verifyRecoverySetFile(root, path string, digest []byte, recoveryKey string, manifest identity.RecoverySetManifest) ([]byte, string, error) {
	set, err := os.ReadFile(path) //nolint:gosec // the set this command just wrote
	if err != nil {
		return nil, "", err
	}
	if read := sha256.Sum256(set); !bytes.Equal(read[:], digest) {
		return nil, "", errors.New("the recovery set on disk differs from what was written; check the disk and write it again")
	}
	if recoveryKey == "" {
		return set, identity.RecoverySetReadBack, nil
	}
	if err := identity.VerifyRecoverySetOpens(root, bytes.NewReader(set), recoveryKey, manifest); err != nil {
		return nil, "", fmt.Errorf("the recovery set does not open with its recovery key: %w", err)
	}
	return set, identity.RecoverySetOpened, nil
}

func writeRecoverySetCopy(path string, set []byte) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".break-glass-*.age")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temporary.Name()) }()
	if _, err := temporary.Write(set); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Chmod(temporary.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}

func newBreakGlassRestoreCommand() *cobra.Command {
	var approved, asJSON, nothingRemoved bool
	var from, keyFile string
	command := &cobra.Command{
		Use:   "restore",
		Short: "Restore a recovery set onto a replacement Authority",
		Long: `Restore a recovery set onto a replacement Authority. Run it in the
workspace directory of the new host before generate and apply: it verifies
the whole set with the recovery key, fills fresh Docker volumes for the
Pocket ID and step-ca databases, and installs the identity custody. The
identity origin stays the same (the Pocket ID host is the passkey relying
party), so the Owner's passkey keeps working. The set cannot know a device
or a person removed after it was written. Every device therefore enrolls again
at home with its owner's passkey, and every other person stays suspended until
the Owner re-admits them (stackkit user activate <username> --owner-approve).
--nothing-removed-since keeps devices and people as they were in the set. The
key is read from --key-file or standard input, never from an argument.`,
		Example: `  # Restore, then roll the Authority out again from the same StackSpec
  stackkit break-glass restore --from break-glass-main.age --owner-approve
  stackkit secrets materialize && stackkit generate && stackkit apply`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !approved {
				return errors.New("break-glass restore requires --owner-approve")
			}
			if from == "" {
				return errors.New("break-glass restore requires --from <recovery set>")
			}
			key, err := readRecoverySecret(cmd, keyFile, "Recovery key: ")
			if err != nil {
				return err
			}
			root := getWorkDir()
			var manifest identity.RecoverySetManifest
			err = withLifecycleMutation(root, "break-glass restore", func() error {
				file, err := os.Open(from) // #nosec G304 -- The operator explicitly selects the local recovery set or private credential file.
				if err != nil {
					return err
				}
				defer func() { _ = file.Close() }()
				restore, err := identity.OpenRecoverySet(root, file, key)
				if err != nil {
					return err
				}
				defer func() { _ = restore.Close() }()
				// Every volume must be placeable before custody changes; custody
				// install is repeatable for the same Owner, and a failed volume
				// placement leaves no volume behind.
				if _, err := recoveryDocker(cmd.Context(), "volume", "ls", "-q"); err != nil {
					return fmt.Errorf("the restore needs a running Docker on this server; install Docker and run it again: %w", err)
				}
				for _, volume := range restore.Manifest.Volumes {
					if err := requireFreshRecoveryVolume(cmd.Context(), volume); err != nil {
						return err
					}
				}
				if err := restore.InstallCustody(); err != nil {
					return err
				}
				if !nothingRemoved {
					if err := restore.EndDevices(time.Now()); err != nil {
						return fmt.Errorf("end the restored devices: %w", err)
					}
				}
				var filled []string
				for _, volume := range restore.Manifest.Volumes {
					mountpoint, err := freshRecoveryVolume(cmd.Context(), volume)
					if err == nil {
						err = restore.PlaceVolume(volume.Name, mountpoint)
					}
					if err == nil && volume.Name == identity.RecoveryVolumePocketID && !nothingRemoved {
						err = suspendRestoredAccounts(cmd.Context(), root, mountpoint)
					}
					if mountpoint != "" {
						filled = append(filled, volume.DockerVolume)
					}
					if err != nil {
						// A half-restored database must never start, and the
						// next attempt needs every volume fresh.
						err = fmt.Errorf("restore volume %s: %w", volume.DockerVolume, err)
						for _, name := range filled {
							if _, removeErr := recoveryDocker(context.WithoutCancel(cmd.Context()), "volume", "rm", name); removeErr != nil {
								err = fmt.Errorf("%w; remove the volume %s before the next attempt", err, name)
							}
						}
						return err
					}
				}
				manifest = restore.Manifest
				return nil
			})
			if err != nil {
				return err
			}
			nextSteps := []string{"stackkit secrets materialize", "stackkit generate", "stackkit apply"}
			if !nothingRemoved {
				nextSteps = append(nextSteps, "enroll an Owner device at home, which approves the next steps",
					"stackkit user activate <username> --owner-approve for each person who still belongs to the household; their devices enroll again at home")
			}
			nextSteps = append(nextSteps, "stackkit break-glass code --owner-approve", "stackkit break-glass write")
			result := map[string]any{"ownerRef": manifest.OwnerRef, "identityOrigin": manifest.IdentityOrigin, "site": manifest.SiteRef, "node": manifest.NodeRef, "createdAt": manifest.CreatedAt,
				"nextSteps": nextSteps}
			if asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), result)
			}
			cmd.Printf("Restored the identity custody of %s from the set of %s.\n", manifest.IdentityOrigin, manifest.CreatedAt.Format(time.RFC3339))
			cmd.Println("Next: stackkit secrets materialize && stackkit generate && stackkit apply (with the same StackSpec and domain).")
			if !nothingRemoved {
				cmd.Println("Then enroll an Owner device at home; it approves the next steps. Re-admit each person who still belongs to")
				cmd.Println("the household (stackkit user activate <username> --owner-approve); their devices enroll again at home.")
			}
			cmd.Println("Last, issue a new recovery code (stackkit break-glass code --owner-approve; the restored one counts as used)")
			cmd.Println("and write a new set (stackkit break-glass write).")
			return nil
		},
	}
	command.Flags().BoolVar(&approved, "owner-approve", false, "Authorize installing the restored identity custody")
	command.Flags().StringVar(&from, "from", "", "Path of the recovery set (break-glass-<node>.age)")
	command.Flags().BoolVar(&nothingRemoved, "nothing-removed-since", false, "Confirm that no device and no person was removed after the set was written, and keep all of them")
	command.Flags().StringVar(&keyFile, "key-file", "", "Read the recovery key from this file instead of standard input")
	command.Flags().BoolVar(&asJSON, "json", false, "Print a JSON result")
	return command
}

func suspendRestoredAccounts(ctx context.Context, root, pocketIDData string) error {
	binding, err := localevidence.LoadOwnerRuntimeBinding(root)
	if err != nil {
		return fmt.Errorf("read the restored Owner account: %w", err)
	}
	_, err = pocketidruntime.SuspendRestoredAccounts(ctx, pocketIDData, binding.PocketIDSubject)
	return err
}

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

func init() {
	breakGlassCmd.PersistentFlags().StringVar(&breakGlassDir, "dir", "",
		"Override the bundle directory (default: /var/lib/stackkit/recovery)")
	breakGlassCmd.AddCommand(breakGlassListCmd, breakGlassShowBundleCmd,
		newBreakGlassSetupCommand(), newBreakGlassAcknowledgeCommand(), newBreakGlassResumeCommand(), newBreakGlassWriteCommand(), newBreakGlassRestoreCommand(),
		newBreakGlassRedeemCommand(), newBreakGlassCodeCommand(), newBreakGlassCancelCommand(),
		newBreakGlassStatusCommand(), newBreakGlassNoticesCommand())
	rootCmd.AddCommand(breakGlassCmd)
}

// breakGlassDirOrDefault resolves the bundle directory in priority order:
// explicit --dir flag, then STACKKIT_BREAK_GLASS_DIR env var (used by tests
// to redirect into a temp dir), then the system default.
func breakGlassDirOrDefault() string {
	if breakGlassDir != "" {
		return breakGlassDir
	}
	if envDir := os.Getenv("STACKKIT_BREAK_GLASS_DIR"); envDir != "" {
		return envDir
	}
	return identity.DefaultRecoveryBundleDir
}

// readRecoverySecret reads a recovery key or code from a file or standard
// input, hidden when standard input is a terminal, so it never passes
// through an argument, shell history or a process list.
func readRecoverySecret(cmd *cobra.Command, path, prompt string) (string, error) {
	var raw []byte
	var err error
	switch {
	case path != "" && path != "-":
		var file *os.File
		file, err = os.Open(path) // #nosec G304 -- The operator explicitly selects the local recovery set or private credential file.
		if err != nil {
			return "", err
		}
		defer func() { _ = file.Close() }()
		raw, err = io.ReadAll(io.LimitReader(file, recoverySecretMaxInput+1))
	default:
		if file, ok := cmd.InOrStdin().(*os.File); ok && term.IsTerminal(int(file.Fd())) {
			_, _ = fmt.Fprint(cmd.ErrOrStderr(), prompt)
			raw, err = term.ReadPassword(int(file.Fd()))
			_, _ = fmt.Fprintln(cmd.ErrOrStderr())
		} else {
			raw, err = io.ReadAll(io.LimitReader(cmd.InOrStdin(), recoverySecretMaxInput+1))
		}
	}
	defer clear(raw)
	if err != nil {
		return "", err
	}
	if len(raw) > recoverySecretMaxInput {
		return "", errors.New("the recovery input is too long")
	}
	secret := strings.TrimSpace(string(raw))
	if secret == "" {
		return "", errors.New("no recovery input was given")
	}
	return secret, nil
}

// parseRecoveryIdentity finds the owner's recovery key in what was read. The
// file the Homelab app hands out also holds the recovery code and words.
func parseRecoveryIdentity(secret string) (age.Identity, error) {
	for _, field := range strings.Fields(secret) {
		if strings.HasPrefix(field, "AGE-SECRET-KEY-") {
			secret = field
			break
		}
	}
	recovery, err := age.ParseHybridIdentity(secret)
	if err != nil {
		return nil, errors.New("this is not a recovery key from `stackkit break-glass setup`")
	}
	return recovery, nil
}

// recoveryRuntimeVolumes finds the identity runtime's Docker volumes: the
// Pocket ID database of the one compose project that runs this workspace's
// identity runtime, and the step-ca database where the kit runs step-ca.
func recoveryRuntimeVolumes(ctx context.Context, root string) ([]identity.RecoveryVolumeSource, error) {
	// Basement runs Pocket ID and step-ca, and both databases are required;
	// the Cloud Kit runs Pocket ID only, under one of two project names.
	projects := []string{"stackkit-basement-core"}
	names := []string{identity.RecoveryVolumePocketID, identity.RecoveryVolumeStepCA}
	required := true
	if _, err := localevidence.LoadBasementRuntimeCustody(root); err != nil {
		projects, names, required = []string{"stackkit-cloud-core", "stackkit-cloud-core-standalone"}, []string{identity.RecoveryVolumePocketID}, false
	}
	client := docker.NewLocalClient()
	var volumes []identity.RecoveryVolumeSource
	for _, project := range projects {
		for _, name := range names {
			info, err := client.InspectVolume(ctx, project+"_"+name)
			if err != nil && required {
				return nil, fmt.Errorf("the identity runtime volume %s_%s is unavailable: %w", project, name, err)
			}
			if err != nil {
				continue
			}
			if info.Driver != "local" || info.Labels["com.docker.compose.project"] != project || info.Mountpoint == "" {
				return nil, fmt.Errorf("the identity runtime volume %s is not a local volume of %s", info.Name, project)
			}
			volumes = append(volumes, identity.RecoveryVolumeSource{Name: name, DockerVolume: info.Name, Dir: info.Mountpoint})
		}
	}
	found := map[string]bool{}
	for _, volume := range volumes {
		found[strings.TrimSuffix(volume.DockerVolume, "_"+volume.Name)] = true
	}
	if len(found) != 1 {
		return nil, errors.New("the Pocket ID database volume of exactly one identity runtime is required; run this on the Authority after apply")
	}
	return volumes, nil
}

// An Owner in the Homelab app waits 95 seconds for a setup or a new set
// (ownerRecoveryWait in Homelab), because a proxy in front of Homelab ends a
// request after about 100. The pause and the copy together take at most 65 of
// them; the other 30 are for the command to reach this server, for reading the
// set back and opening it, and for the answer.
const (
	// recoveryPauseLimit bounds how long the identity runtime stands still for
	// one set.
	recoveryPauseLimit = 45 * time.Second
	// recoveryCopyLimit bounds the optional copy to a bound backup target. The
	// local set is valid by then, and a copy that ran out of time is reported.
	recoveryCopyLimit = 20 * time.Second
)

// errIdentityRuntimePaused: the cleanup itself failed, so nobody can sign in
// until it succeeds.
var errIdentityRuntimePaused = errors.New("the identity runtime may still be paused; run `stackkit break-glass resume` again")

// withRecoveryRuntimePaused freezes the Pocket ID and step-ca containers that
// write the given volumes while read runs, so the databases are copied in a
// crash-consistent state, and unfreezes them afterwards: also after the time
// limit, an interrupt or a termination. The containers are noted first, so a
// run that was killed outright is put right by break-glass resume and by the
// next recovery command (resumeRecoveryRuntime).
func withRecoveryRuntimePaused(ctx context.Context, root string, volumes []identity.RecoveryVolumeSource, read func(context.Context) error) (err error) {
	ctx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithTimeoutCause(ctx, recoveryPauseLimit, fmt.Errorf("reading the identity databases took longer than %s", recoveryPauseLimit))
	defer cancel()
	var running []string
	for _, volume := range volumes {
		project := strings.TrimSuffix(volume.DockerVolume, "_"+volume.Name)
		service := "pocketid"
		if volume.Name == identity.RecoveryVolumeStepCA {
			service = "step-ca"
		}
		out, err := recoveryDocker(ctx, "ps", "-q", "--no-trunc", "--filter", "status=running",
			"--filter", "label=com.docker.compose.project="+project, "--filter", "label=com.docker.compose.service="+service)
		if err != nil {
			return err
		}
		running = append(running, strings.Fields(string(out))...)
	}
	if len(running) > 0 {
		if err := identity.RecordRecoveryPause(root, running); err != nil {
			return err
		}
		// Registered first: a pause that fails part-way still unfreezes the
		// containers it froze.
		defer func() { err = errors.Join(err, resumeRecoveryRuntime(context.WithoutCancel(ctx), root)) }()
		if _, err := recoveryDocker(ctx, append([]string{"pause"}, running...)...); err != nil {
			return err
		}
	}
	return read(ctx)
}

// resumeRecoveryRuntime unfreezes the containers a recovery set write noted and
// that are still paused. The note stays until all of them run.
func resumeRecoveryRuntime(ctx context.Context, root string) error {
	noted, err := identity.RecoveryPause(root)
	if err != nil || len(noted) == 0 {
		return err
	}
	out, err := recoveryDocker(ctx, "ps", "-q", "--no-trunc", "--filter", "status=paused")
	if err != nil {
		return err
	}
	paused := strings.Fields(string(out))
	for _, id := range noted {
		if !slices.Contains(paused, id) {
			continue
		}
		if _, unpauseErr := recoveryDocker(ctx, "unpause", id); unpauseErr != nil {
			err = errors.Join(err, fmt.Errorf("container %s of the identity runtime is still paused: %w", id, unpauseErr))
		}
	}
	if err != nil {
		return err
	}
	return identity.ClearRecoveryPause(root)
}

// contextWriter ends a copy at its next write once ctx is done.
type contextWriter struct {
	ctx context.Context
	out io.Writer
}

func (w contextWriter) Write(data []byte) (int, error) {
	if w.ctx.Err() != nil {
		return 0, context.Cause(w.ctx)
	}
	return w.out.Write(data)
}

// requireFreshRecoveryVolume refuses a restore onto a volume that already
// holds data or that a container mounts; an absent volume is fine.
func requireFreshRecoveryVolume(ctx context.Context, volume identity.RecoverySetVolume) error {
	info, err := docker.NewLocalClient().InspectVolume(ctx, volume.DockerVolume)
	if err != nil {
		return nil
	}
	if err := requireUnusedRecoveryVolume(ctx, info, volume.DockerVolume); err != nil {
		return err
	}
	entries, err := os.ReadDir(info.Mountpoint)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fmt.Errorf("the volume %s already holds data; remove it (docker volume rm %s) and retry", volume.DockerVolume, volume.DockerVolume)
	}
	return nil
}

// requireUnusedRecoveryVolume accepts a local volume that no container mounts.
func requireUnusedRecoveryVolume(ctx context.Context, info docker.VolumeInfo, name string) error {
	if info.Driver != "local" || info.Mountpoint == "" {
		return fmt.Errorf("the volume %s is not a local Docker volume", name)
	}
	users, err := recoveryDocker(ctx, "ps", "-a", "--format", "{{.Names}}", "--filter", "volume="+name)
	if err != nil {
		return err
	}
	if names := strings.Fields(string(users)); len(names) != 0 {
		return fmt.Errorf("the volume %s is mounted by the container %s; restore onto a server without a home, or remove that container", name, strings.Join(names, ", "))
	}
	return nil
}

// freshRecoveryVolume returns the mountpoint of an empty Docker volume for a
// restored set volume, creating it with the compose labels the kit's project
// adopts.
func freshRecoveryVolume(ctx context.Context, volume identity.RecoverySetVolume) (string, error) {
	if err := requireFreshRecoveryVolume(ctx, volume); err != nil {
		return "", err
	}
	project := strings.TrimSuffix(volume.DockerVolume, "_"+volume.Name)
	client := docker.NewLocalClient()
	info, err := client.InspectVolume(ctx, volume.DockerVolume)
	if err != nil {
		if _, createErr := recoveryDocker(ctx, "volume", "create",
			"--label", "com.docker.compose.project="+project, "--label", "com.docker.compose.volume="+volume.Name, volume.DockerVolume); createErr != nil {
			return "", createErr
		}
		if info, err = client.InspectVolume(ctx, volume.DockerVolume); err != nil {
			return "", err
		}
	}
	return info.Mountpoint, nil
}

// recoveryDocker runs one closed docker command against the local daemon only.
func recoveryDocker(ctx context.Context, args ...string) ([]byte, error) {
	out, err := docker.NewLocalClient(docker.WithTimeout(time.Minute)).Output(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("docker %s failed", args[0])
	}
	return out, nil
}
