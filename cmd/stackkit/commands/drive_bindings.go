package commands

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/kombifyio/stackkits/internal/storagequalify"
	"github.com/spf13/cobra"
)

func newDriveBindingsCommand(asJSON *bool) *cobra.Command {
	group := &cobra.Command{
		Use: "bindings", Short: "Manage the drive folders applications use", Args: cobra.NoArgs,
	}
	var prepareApproved, resumeApproved bool
	var component, checker string
	prepare := &cobra.Command{
		Use: "prepare <app> <class> <drive|mount point>", Args: cobra.ExactArgs(3),
		Short: "Prepare a folder on a mounted drive or NAS share without moving existing data",
		Long: `Choose photo-originals, photo-objects, files, documents, movies, system or database.
Movies require a read-only library. System data and databases need a built-in SSD.

Name a share of a NAS by the folder it is mounted at. This server has to keep
the SMB or NFS mount in /etc/fstab, with nofail and x-systemd.mount-timeout, and
with a login of its own. The share is unmounted, cut off from this server and
mounted again before it is used, so no application may use a share of that NAS
meanwhile. A share that fails a check, and an application or kind of data
without support for a NAS, is refused.`,
		Example: `  stackkit drive bindings prepare immich photo-originals 4E1A-22F7 --owner-approve

  # Keep the originals on a NAS
  stackkit drive bindings prepare immich photo-originals /mnt/nas/photos --owner-approve`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !prepareApproved {
				return errors.New("drive bindings prepare requires --owner-approve")
			}
			request := hostdrive.BindingRequest{App: args[0], Component: component, Class: hostdrive.DataClass(args[1])}
			prepare := func() (hostdrive.BindingRecord, error) {
				if filepath.IsAbs(args[2]) && !strings.HasPrefix(args[2], "/dev/") {
					return prepareNASBinding(cmd, args[2], request)
				}
				drives, err := connectedDrives(cmd.Context())
				if err != nil {
					return hostdrive.BindingRecord{}, err
				}
				drive, err := hostdrive.Find(drives, args[2])
				if err != nil {
					return hostdrive.BindingRecord{}, err
				}
				if err := requirePlacement(storagequalify.PlacementRequest{
					App: request.App, Class: storagequalify.DataClass(request.Class), Target: driveTarget(drive)}); err != nil {
					return hostdrive.BindingRecord{}, err
				}
				return prepareDriveBinding(drive, request)
			}
			record, err := prepare()
			if err != nil {
				return err
			}
			if *asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), record)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), record.Path)
			return err
		},
	}
	prepare.Flags().StringVar(&component, "component", "", "Component within the application")
	prepare.Flags().BoolVar(&prepareApproved, "owner-approve", false, "Approve preparing this binding")
	list := &cobra.Command{
		Use: "list", Short: "Show binding keys, folders and fences", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			records, err := hostdrive.LoadBindings(getWorkDir())
			if err != nil {
				return err
			}
			if *asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), records)
			}
			for _, key := range slices.Sorted(maps.Keys(records)) {
				record := records[key]
				state := record.State
				if record.Fence != nil {
					state = "fenced: " + record.Fence.Reason
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", key, record.Path, state)
			}
			return nil
		},
	}
	var reportPath string
	guard := &cobra.Command{
		Use: "guard", Short: "Check mounts once and stop writers on unhealthy bindings", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var read hostdrive.UploadReader
			if reportPath != "" {
				read = func(ctx context.Context, key string) ([]hostdrive.UploadReport, error) {
					return readUploadReports(ctx, reportPath, key)
				}
			}
			checks, err := (hostdrive.BindingHost{}).GuardBindings(cmd.Context(), getWorkDir(), hostdrive.DockerWriters(), read)
			if err != nil {
				return err
			}
			if *asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), checks)
			}
			for _, key := range slices.Sorted(maps.Keys(checks)) {
				check := checks[key]
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", key, check.Health, check.Reason)
			}
			return nil
		},
	}
	guard.Flags().StringVar(&reportPath, "upload-reports", "", "Absolute path to a trusted local adapter run as root after stopping writers. It receives a binding key and returns a JSON array of upload reports.")
	resume := &cobra.Command{
		Use: "resume <key>", Short: "Check application data and restart the writers of a fenced binding", Args: cobra.ExactArgs(1),
		Long: `Use a key from drive bindings list. Supply a trusted application consistency
checker by absolute path. It runs as root with the data folder as its only
argument and must exit successfully before any writer can restart.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !resumeApproved || !filepath.IsAbs(checker) {
				return errors.New("drive bindings resume requires --owner-approve and --check with an absolute executable path")
			}
			workspace := getWorkDir()
			records, err := hostdrive.LoadBindings(workspace)
			if err != nil {
				return err
			}
			record, ok := records[args[0]]
			if !ok || record.Fence == nil {
				return fmt.Errorf("%q is not a fenced binding", args[0])
			}
			check := func(folder string) error {
				program := exec.CommandContext(cmd.Context(), checker, folder) // #nosec G204 -- explicit local root CLI argument, no shell.
				program.Stdout, program.Stderr = cmd.ErrOrStderr(), cmd.ErrOrStderr()
				return program.Run()
			}
			if err := (hostdrive.BindingHost{}).ResumeBinding(cmd.Context(), workspace, record.Binding, hostdrive.DockerWriters(), check); err != nil {
				return err
			}
			if *asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), map[string]string{"resumed": args[0]})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Resumed %s\n", args[0])
			return err
		},
	}
	resume.Flags().BoolVar(&resumeApproved, "owner-approve", false, "Approve resuming this binding")
	resume.Flags().StringVar(&checker, "check", "", "Absolute path of the application's consistency checker")
	for _, command := range []*cobra.Command{list, prepare, guard, resume} {
		command.Annotations = map[string]string{noDeployObservabilityAnnotation: "true"}
		run := command.RunE
		command.RunE = func(cmd *cobra.Command, args []string) error {
			if cmd != list {
				if err := requireDriveAccess(); err != nil {
					return driveCommandError(cmd, *asJSON, err)
				}
			}
			return driveCommandError(cmd, *asJSON, run(cmd, args))
		}
		group.AddCommand(command)
	}
	return group
}

// Bind only a measured mount. PrepareBinding verifies its identity again
// before writing. Retrying must never replace a missing marker or a fence.
func prepareDriveBinding(drive hostdrive.Drive, request hostdrive.BindingRequest) (hostdrive.BindingRecord, error) {
	var zero hostdrive.BindingRecord
	if drive.MountPoint == "" || drive.UUID == "" || drive.UUID == hostdrive.VolumeServer {
		return zero, errors.New("choose a mounted drive")
	}
	readOnly := drive.WriteAccess == hostdrive.WriteReadOnly
	var free int64
	if request.Class == hostdrive.ClassMovies {
		if !readOnly || !drive.Offers(hostdrive.RoleMediaReadOnly) {
			return zero, errors.New("movies need a read-only library mounted with drive use --for media")
		}
	} else {
		if !drive.Offers(hostdrive.RoleAppData) || drive.WriteAccess != hostdrive.WriteWritable || drive.FreeBytes == nil {
			return zero, errors.New("choose a writable ext4, XFS or Btrfs drive with known free space")
		}
		free = *drive.FreeBytes
	}
	solid := drive.Physical.Kind == hostdrive.KindNVMe || drive.Physical.Kind == hostdrive.KindSATASSD
	volume := hostdrive.DriveVolume(drive, drive.MountPoint, solid, readOnly, free)
	request.Chosen = volume.ID
	binding := hostdrive.ResolveBindings([]hostdrive.BindingRequest{request}, []hostdrive.Volume{volume})[0]
	if binding.State == hostdrive.BindingRefused {
		return zero, errors.New(binding.Reason)
	}
	workspace, host := getWorkDir(), hostdrive.BindingHost{}
	records, err := hostdrive.LoadBindings(workspace)
	if err != nil {
		return zero, err
	}
	for _, record := range records {
		if record.App == binding.App && record.Component == binding.Component && record.Class == binding.Class {
			if record.VolumeID != binding.VolumeID || record.Path != binding.Path || record.MountPoint != binding.MountPoint || record.ReadOnly != binding.ReadOnly {
				return zero, errors.New("this application already has a different destination and its data was not moved")
			}
			return record, host.Require(workspace, record.Binding)
		}
	}
	return host.PrepareBinding(workspace, binding)
}

// The adapter reads the durable application journal, never a pre-stop snapshot.
// Neither its output nor its diagnostics belong in command errors.
func readUploadReports(ctx context.Context, adapter, key string) ([]hostdrive.UploadReport, error) {
	invalid := errors.New("cannot read the application's upload reports")
	if !filepath.IsAbs(adapter) {
		return nil, invalid
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, adapter, key) // #nosec G204 -- trusted owner-supplied executable, no shell.
	var output uploadOutput
	cmd.Stdout = &output
	cmd.WaitDelay = time.Second
	var batch []hostdrive.UploadReport
	if cmd.Run() != nil || json.Unmarshal(output.data.Bytes(), &batch) != nil || batch == nil {
		return nil, invalid
	}
	seen := map[string]bool{}
	for _, report := range batch {
		if report.ID == "" || seen[report.ID] {
			return nil, invalid
		}
		if report.Claimed == hostdrive.UploadAcknowledged {
			hash, e := hex.DecodeString(report.SHA256)
			if e != nil || len(hash) != 32 || report.Bytes < 0 || !filepath.IsLocal(report.File) {
				return nil, invalid
			}
		}
		seen[report.ID] = true
	}
	return batch, nil
}

type uploadOutput struct{ data bytes.Buffer }

func (out *uploadOutput) Write(p []byte) (int, error) {
	if len(p) > hostdrive.MaxUploadReportBytes-out.data.Len() {
		return 0, errors.New("upload evidence exceeds limit")
	}
	return out.data.Write(p)
}
