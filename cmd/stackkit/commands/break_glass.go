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
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"filippo.io/age"
	"github.com/kombifyio/stackkits/internal/identity"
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

// errIdentityRuntimePaused: the cleanup itself failed, so nobody can sign in
// until it succeeds.
var errIdentityRuntimePaused = errors.New("the identity runtime may still be paused; run `stackkit break-glass resume` again")
