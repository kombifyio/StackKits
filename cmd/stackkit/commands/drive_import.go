package commands

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/spf13/cobra"
)

func newDriveImportCommand(asJSON *bool) *cobra.Command {
	var approved bool
	var folder string
	command := &cobra.Command{
		Use: "import-sd <card> <drive>", Args: cobra.ExactArgs(2),
		Short: "Copy a card read-only and verify each new file on a mounted drive",
		Long: `Choose two IDs from drive list. The card must be unmounted or mounted
read-only. A writable drive receives its own sd-import binding. Files go
below that binding and identical content in the same folder is skipped.`,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := runDriveImport(cmd, args[0], args[1], folder, approved)
			if result.APIVersion == "" {
				return driveCommandError(cmd, *asJSON, err)
			}
			if *asJSON {
				if err != nil {
					return errors.Join(err, writeCommandResultStatus(cmd, cmd.CommandPath(), "failed", struct {
						hostdrive.SDImportResult
						Error string `json:"error"`
					}{result, err.Error()}))
				}
				return writeCommandResult(cmd, cmd.CommandPath(), result)
			}
			_, writeErr := fmt.Fprintf(cmd.OutOrStdout(), "Imported %d files (%s), skipped %d duplicates, %d failed.\n",
				result.Imported, hostdrive.FormatBytes(result.ImportedBytes), result.Duplicates, len(result.Failed))
			for _, failure := range result.Failed {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s: %s\n", failure.File, failure.Reason)
			}
			return errors.Join(err, writeErr)
		},
	}
	command.Flags().BoolVar(&approved, "owner-approve", false, "Approve copying this card")
	command.Flags().StringVar(&folder, "dest-folder", "import", "Relative folder within the drive's sd-import binding")
	return command
}

func runDriveImport(cmd *cobra.Command, cardID, driveID, folder string, approved bool) (hostdrive.SDImportResult, error) {
	var result hostdrive.SDImportResult
	if !approved {
		return result, errors.New("drive import-sd requires --owner-approve")
	}
	if err := requireDriveAccess(); err != nil {
		return result, err
	}
	if !fs.ValidPath(folder) || strings.HasPrefix(folder, ".") || strings.Contains(folder, "/.") {
		return result, errors.New("--dest-folder must be a relative folder without hidden or parent components")
	}
	ctx := cmd.Context()
	drives, err := connectedDrives(ctx)
	if err != nil {
		return result, err
	}
	card, err := hostdrive.Find(drives, cardID)
	if err != nil {
		return result, err
	}
	destination, err := hostdrive.Find(drives, driveID)
	if err != nil {
		return result, err
	}
	if card.Physical.Device == destination.Physical.Device || strings.EqualFold(card.UUID, destination.UUID) {
		return result, errors.New("the card and destination must be on different disks")
	}
	// WithMounted reuses an existing mount as-is, even for a read-only request.
	if !card.Offers(hostdrive.RoleImport) || (card.MountPoint != "" && card.WriteAccess != hostdrive.WriteReadOnly) {
		return result, errors.New("choose a readable card that is unmounted or mounted read-only")
	}
	record, err := prepareDriveBinding(destination, hostdrive.BindingRequest{
		App: "sd-import", Component: destination.UUID, Class: hostdrive.ClassFiles,
	})
	if err != nil {
		return result, err
	}
	err = hostdrive.WithMounted(ctx, card, true, func(root string) error {
		host := hostdrive.BindingHost{}
		source := hostdrive.Binding{App: "sd-import", Class: hostdrive.ClassFiles, State: hostdrive.BindingBound,
			VolumeID: card.UUID, Path: root, MountPoint: root, ReadOnly: true}
		if check := host.Check(source); check.Health != hostdrive.BindingHealthy {
			return &hostdrive.BindingError{Binding: source, Check: check}
		}
		if resolved, err := filepath.EvalSymlinks(record.Path); err != nil || resolved != record.Path {
			return errors.New("the import folder must be a real folder on the destination drive")
		}
		var copyErr error
		result, copyErr = host.ImportSD(ctx, hostdrive.SDImport{
			OwnerApproved: approved, Source: root, Destination: record.Binding, Folder: folder,
		})
		return copyErr
	})
	return result, err
}
