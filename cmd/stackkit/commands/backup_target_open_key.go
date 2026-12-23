package commands

import (
	"errors"
	"fmt"
	"io"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/spf13/cobra"
)

func newBackupTargetOpenKeyCommand() *cobra.Command {
	var keyFile string
	var approved bool
	command := &cobra.Command{
		Use:   "open-key",
		Short: "Print the passphrase of a Cloud copy sealed with that server's own key",
		Long: `Print the repository passphrase of a Cloud copy sealed with that server's own key.

Run it on Home. Standard input takes the same JSON fields as 'stackkit backup target import', so the sealed key next to the copies (StackKitsRepositoryKey.age) can be read. --key-file is the Owner's recovery key, and it stays on Home. The passphrase is printed on standard output and is not written to a log, a receipt or observability. Pass it to 'stackkit backup target restore' on the new Cloud server. A Cloud server refuses this command.`,
		Example:     `  stackkit backup target open-key --key-file recovery.txt --owner-approve < s3-target.json`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runBackupTargetOpenKey(cmd, keyFile, approved)
		},
	}
	command.Flags().StringVar(&keyFile, "key-file", "", "Read the owner's recovery key from this file")
	command.Flags().BoolVar(&approved, "owner-approve", false, "Authorize opening the sealed repository key")
	return command
}

func runBackupTargetOpenKey(cmd *cobra.Command, keyFile string, approved bool) error {
	if !approved {
		return errors.New("backup target open-key requires --owner-approve")
	}
	if architectureV2WorkspaceIsMember(getWorkDir()) {
		return errors.New("the Owner's recovery key does not go to the Cloud server; open this copy on Home")
	}
	if keyFile == "" {
		return errors.New("backup target open-key requires --key-file")
	}
	raw, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), (32<<10)+1))
	defer backupcustody.Clear(raw)
	if err != nil || len(raw) > 32<<10 {
		return errors.New("backup target input exceeds its bounded JSON contract")
	}
	input, err := decodeBackupTargetMaterial(raw)
	material := input.S3TargetMaterial
	if err == nil {
		material, err = backupcustody.CanonicalS3Target(material)
	}
	if err != nil {
		return err
	}
	defer backupcustody.Clear(material.Passphrase)
	material.Passphrase = nil
	passphrase, err := openStoredRepositoryKey(cmd, material, keyFile)
	if err != nil {
		return err
	}
	defer backupcustody.Clear(passphrase)
	if !openKeyPassphrase(passphrase) {
		return errors.New("the key file next to the copies is damaged")
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), string(passphrase))
	return err
}

// openKeyPassphrase is the passphrase this command may print. Other kits keep
// the shared key file's own rule; only the printed passphrase is limited to
// printable bytes a person can pass on.
func openKeyPassphrase(passphrase []byte) bool {
	if len(passphrase) < 1 || len(passphrase) > 256 {
		return false
	}
	for _, b := range passphrase {
		if b < 0x21 || b > 0x7e {
			return false
		}
	}
	return true
}
