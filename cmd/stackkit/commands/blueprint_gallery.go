package commands

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"iter"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/stackblueprint"
	"github.com/spf13/cobra"
)

func readPublicationInput(name string, limit int64) (data []byte, err error) {
	path := resolvePathFromWorkDir(getWorkDir(), name)
	root, err := confinedfs.Open(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	tx, err := root.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, tx.Close()) }()
	data, _, err = tx.ReadStableBounded(filepath.Base(path), limit)
	return data, err
}

func readPublicationSource(name string) (stackblueprint.Blueprint, error) {
	data, err := readPublicationInput(name, stackblueprint.MaxBytes)
	if err != nil {
		return stackblueprint.Blueprint{}, err
	}
	return stackblueprint.Parse(data)
}

func newBlueprintPublishCommand() *cobra.Command {
	var publisher, id, release, license, parent string
	cmd := &cobra.Command{
		Use:     "publish <blueprint>",
		Short:   "Prepare a data-only gallery version for a curator to review",
		Long:    "Write canonical publication metadata to stdout. The blueprint stays separate. This does not sign it or upload anything.",
		Example: "  stackkit blueprint publish family.json --publisher homes --id family --release 1.0.0 --license CC-BY-4.0 > publication.json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("fork-of") && parent == "" {
				return errors.New("provide the exact parent publication digest")
			}
			source, err := readPublicationSource(args[0])
			if err != nil {
				return err
			}
			p, err := stackblueprint.NewPreviewer(version)
			if err != nil {
				return err
			}
			data, err := p.Publish(source, publisher, id, release, license, parent)
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		},
	}
	cmd.Flags().StringVar(&publisher, "publisher", "", "Publisher ID verified by the curator")
	cmd.Flags().StringVar(&id, "id", "", "Configuration ID within the publisher's namespace")
	cmd.Flags().StringVar(&release, "release", "", "Configuration version (major.minor.patch)")
	cmd.Flags().StringVar(&license, "license", "", "SPDX license (CC0-1.0, CC-BY-4.0, CC-BY-SA-4.0, MIT or Apache-2.0)")
	cmd.Flags().StringVar(&parent, "fork-of", "", "Digest of the exact parent publication in the local gallery")
	for _, flag := range []string{"publisher", "id", "release", "license"} {
		_ = cmd.MarkFlagRequired(flag)
	}
	return cmd
}

func readSubmissions(args []string) iter.Seq2[stackblueprint.Submission, error] {
	return func(yield func(stackblueprint.Submission, error) bool) {
		for i := 0; i < len(args); i += 2 {
			var record stackblueprint.Submission
			var err error
			record.Record, err = readPublicationInput(args[i], 4096)
			if err == nil {
				record.Blueprint, err = readPublicationSource(args[i+1])
			}
			if !yield(record, err) || err != nil {
				return
			}
		}
	}
}

func newBlueprintCurateCommand() *cobra.Command {
	var initial bool
	var withdraw, revoke []string
	cmd := &cobra.Command{
		Use:     "curate [<publication> <blueprint>]...",
		Short:   "Prepare the next canonical gallery index for external signing",
		Long:    "Pin the curator public key under this account. For a successor, refresh the last signed index here first. Check each publication against its blueprint and this release. Review attribution and rights before signing. With no changes, renew the index for seven days. Only refresh changes the local index.",
		Example: "  stackkit blueprint curate --initial publication.json family.json > index.json",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args)%2 != 0 || len(args) > 1024 {
				return errors.New("supply up to 512 publication and blueprint pairs")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := stackblueprint.NewPreviewer(version)
			if err != nil {
				return err
			}
			data, err := p.Curate(initial, readSubmissions(args), withdraw, revoke)
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		},
	}
	cmd.Flags().BoolVar(&initial, "initial", false, "Create the first index only if none is trusted locally")
	cmd.Flags().StringArrayVar(&withdraw, "withdraw", nil, "Permanently withdraw a publication digest from new use (repeatable)")
	cmd.Flags().StringArrayVar(&revoke, "revoke", nil, "Revoke a publication, its content and dependent forks (repeatable)")
	return cmd
}

func newBlueprintGalleryCommand(refresh bool) *cobra.Command {
	command := &cobra.Command{
		Use:   "gallery",
		Short: "Show publication trust and age from this operator's signed index",
		Args:  cobra.NoArgs,
	}
	if refresh {
		command.Use = "refresh <index> <signature>"
		command.Short = "Verify and cache a signed gallery index and warn about this home"
		command.Long = "Verify a local index file and its raw Ed25519 signature using the operator's pinned curator public key. Report affected choices from this home's last import without changing it."
		command.Args = cobra.ExactArgs(2)
	}
	command.RunE = func(cmd *cobra.Command, args []string) error {
		var gallery stackblueprint.GalleryIndex
		var err error
		if refresh {
			index, err := readPublicationInput(args[0], stackblueprint.MaxBytes)
			if err != nil {
				return err
			}
			sig, err := readPublicationInput(args[1], ed25519.SignatureSize)
			if err != nil {
				return err
			}
			gallery, err = stackblueprint.Refresh(index, sig)
			if err != nil {
				return err
			}
		} else {
			gallery, err = stackblueprint.Gallery()
			if err != nil {
				return err
			}
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(gallery.Inspect(getWorkDir(), specFile, version))
	}
	return command
}
