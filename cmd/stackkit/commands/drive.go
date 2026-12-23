package commands

import (
	"context"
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
	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/spf13/cobra"
)

// The local backup lives on the disk of the server it protects. A drive the
// owner connects holds a second copy, so a broken disk loses nothing.

const (
	drivesAPIVersion      = "stackkit.drives/v1"
	driveCopyAPIVersion   = "stackkit.drive-backup-status/v1"
	driveMediaAPIVersion  = "stackkit.drive-media/v1"
	driveRestoreVersion   = "stackkit.drive-restore/v1"
	driveUseBackup        = "backup"
	driveUseMedia         = "media"
	driveCopyNotSelected  = "not-selected"
	driveCopyPending      = "waiting-for-first-copy"
	driveCopyCurrent      = "current"
	driveCopyDisconnected = "not-connected"
	driveCopyOutdated     = "outdated"
	driveCopyFailed       = "failed"
)

type drivesResult struct {
	APIVersion string            `json:"apiVersion"`
	Drives     []hostdrive.Drive `json:"drives"`
	// BackupDriveID is the drive in use for the backup, connected or not.
	BackupDriveID string `json:"backupDriveId,omitempty"`
	// MediaDrives are the drives in use for media, connected or not.
	MediaDrives []hostdrive.MediaDrive `json:"mediaDrives,omitempty"`
}

// driveCopyStatus is what the owner needs to know about the second copy.
type driveCopyStatus struct {
	APIVersion string `json:"apiVersion"`
	State      string `json:"state"`
	Connected  bool   `json:"connected"`
	// Running is true while a copy is being written.
	Running   bool                 `json:"running,omitempty"`
	Drive     *hostdrive.Selection `json:"drive,omitempty"`
	Attention []string             `json:"attention,omitempty"`
	// Photos are copied after the rest of the backup, with or without a drive.
	Photos []photoCopyStatus `json:"photos,omitempty"`
}

type driveMediaResult struct {
	APIVersion string `json:"apiVersion"`
	DriveID    string `json:"driveId"`
	Name       string `json:"name"`
	// MediaRoot is the value for storage.mediaRoot in the StackSpec.
	MediaRoot string `json:"mediaRoot"`
}

type driveRestoreResult struct {
	APIVersion string                     `json:"apiVersion"`
	Copy       hostdrive.Copy             `json:"copy"`
	Folder     string                     `json:"folder"`
	Restored   []hostdrive.RestoredSource `json:"restored"`
}

type driveOptions struct {
	json, erase, approved, background bool
	purpose, target, keyFile          string
}

func newDriveCommand() *cobra.Command {
	var options driveOptions
	noObservation := map[string]string{noDeployObservabilityAnnotation: "true"}
	group := &cobra.Command{
		Use:   "drive",
		Short: "Use a connected drive for the backup or for media",
		Long: `Use a drive connected to this server.

A backup drive holds a second, encrypted copy of the local backup and is
updated after every backup run. A media drive stays mounted for the media
applications. Files that are already on a drive are never changed; only an
empty drive is formatted, and only with --erase.`,
		Args: cobra.NoArgs,
	}
	group.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
	group.PersistentFlags().BoolVar(&options.json, "json", false, "Emit stackkit.command-result/v1 JSON")

	list := &cobra.Command{
		Use: "list", Short: "Show the drives connected to this server", Args: cobra.NoArgs, Annotations: noObservation,
		Example: `  # Show every drive that is not the disk of this server
  stackkit drive list`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return driveCommandError(cmd, options.json, runDriveList(cmd, options))
		},
	}
	use := &cobra.Command{
		Use: "use <drive>", Short: "Use a drive for the backup copy or for media", Args: cobra.ExactArgs(1), Annotations: noObservation,
		Long: `Use a drive for the second copy of the backup or for media.

For the backup, the first copy starts right away and every later backup run
updates it. For media, the drive is mounted now and after every restart, and
the command prints the folder for storage.mediaRoot in the StackSpec.`,
		Example: `  # Keep a second copy of the backup on a drive
  stackkit drive use 6f1c2b6e-9a3d-4d0e-9a51-0c2b7f1f3e11 --owner-approve

  # Prepare a new, empty drive and use it for the backup
  stackkit drive use /dev/sdb --erase --owner-approve

  # Play films and music from a drive
  stackkit drive use 4E1A-22F7 --for media --owner-approve`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return driveCommandError(cmd, options.json, runDriveUse(cmd, args[0], options))
		},
	}
	use.Flags().StringVar(&options.purpose, "for", driveUseBackup, "What the drive is used for: backup or media")
	use.Flags().BoolVar(&options.erase, "erase", false, "Format an empty drive first; a drive with files is never formatted")
	use.Flags().BoolVar(&options.approved, "owner-approve", false, "Approve using this drive")
	use.Flags().BoolVar(&options.background, "background", false, "Start the first copy in the background and return")
	sync := &cobra.Command{
		Use: "sync", Short: "Update the backup copy on the drive now", Args: cobra.NoArgs, Annotations: noObservation,
		Example: `  # Update the copy after the drive was connected again
  stackkit drive sync`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return driveCommandError(cmd, options.json, runDriveSync(cmd, options))
		},
	}
	sync.Flags().BoolVar(&options.background, "background", false, "Copy in the background and return")
	status := &cobra.Command{
		Use: "status", Short: "Show the backup copy on the drive", Args: cobra.NoArgs, Annotations: noObservation,
		Example: `  # Show whether the second copy is up to date
  stackkit drive status`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return driveCommandError(cmd, options.json, runDriveStatus(cmd, options))
		},
	}
	stop := &cobra.Command{
		Use: "stop [drive]", Short: "Stop using a drive; everything on it stays", Args: cobra.MaximumNArgs(1), Annotations: noObservation,
		Example: `  # Stop copying the backup to the drive
  stackkit drive stop --owner-approve

  # Release a media drive
  stackkit drive stop 4E1A-22F7 --for media --owner-approve`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return driveCommandError(cmd, options.json, runDriveStop(cmd, args, options))
		},
	}
	stop.Flags().StringVar(&options.purpose, "for", driveUseBackup, "Which use ends: backup or media")
	stop.Flags().BoolVar(&options.approved, "owner-approve", false, "Approve no longer using this drive")
	restore := &cobra.Command{
		Use: "restore <drive>", Short: "Read the backup back from a drive, without the old server", Args: cobra.ExactArgs(1), Annotations: noObservation,
		Long: `Write the newest backup on a drive into an empty folder.

It works on any Linux computer with Docker, also after the server is gone. The
recovery key from 'stackkit break-glass setup' opens the copy; it is read from
--key-file or standard input, never from an argument. Running applications are
not touched.`,
		Example: `  # Read everything back from the backup drive
  stackkit drive restore 6f1c2b6e-9a3d-4d0e-9a51-0c2b7f1f3e11 --to /srv/restored --key-file recovery-key.txt`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return driveCommandError(cmd, options.json, runDriveRestore(cmd, args[0], options))
		},
	}
	restore.Flags().StringVar(&options.target, "to", "", "Empty folder the files are written to")
	restore.Flags().StringVar(&options.keyFile, "key-file", "", "File with the recovery key (default: standard input)")
	_ = restore.MarkFlagRequired("to")
	group.AddCommand(list, use, sync, status, stop, restore)
	cleanUpOnInterrupt(group)
	return group
}

// cleanUpOnInterrupt lets a stopped command still unmount the drive and remove
// its container.
func cleanUpOnInterrupt(group *cobra.Command) {
	for _, command := range group.Commands() {
		run := command.RunE
		command.RunE = func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(commandContext(cmd), os.Interrupt, syscall.SIGTERM)
			defer stop()
			cmd.SetContext(ctx)
			return run(cmd, args)
		}
	}
}

func driveCommandError(cmd *cobra.Command, asJSON bool, err error) error {
	if err == nil || !asJSON {
		return err
	}
	return machineAwareCommandError(cmd, err)
}

func requireDriveAccess() error {
	if os.Geteuid() != 0 {
		return errors.New("drives can only be used as root on the server itself; run the command with sudo")
	}
	return nil
}

func connectedDrives(ctx context.Context) ([]hostdrive.Drive, error) {
	return hostdrive.Detect(ctx, getWorkDir(), localbackuppolicy.GovernedSource().HostPath, breakGlassDirOrDefault())
}

func runDriveList(cmd *cobra.Command, options driveOptions) error {
	drives, err := connectedDrives(cmd.Context())
	if err != nil {
		return err
	}
	result := drivesResult{APIVersion: drivesAPIVersion, Drives: drives}
	if selection, err := hostdrive.LoadSelection(getWorkDir()); err == nil {
		result.BackupDriveID = selection.UUID
	}
	if result.MediaDrives, err = hostdrive.MediaDrives(drives); err != nil {
		return err
	}
	if options.json {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	out := cmd.OutOrStdout()
	if len(drives) == 0 {
		_, _ = fmt.Fprintln(out, "No drive is connected besides the disk of this server.")
	}
	for _, drive := range drives {
		_, _ = fmt.Fprintf(out, "%s\n  %s\n  %s\n", driveTitle(drive), drive.ID, driveStateText(drive, result))
	}
	for _, media := range result.MediaDrives {
		if !slices.ContainsFunc(drives, func(d hostdrive.Drive) bool { return strings.EqualFold(d.UUID, media.DriveID) }) {
			_, _ = fmt.Fprintf(out, "Media drive that is not connected\n  %s\n  in use for media; it comes back when you plug it in\n", media.DriveID)
		}
	}
	return nil
}

func driveTitle(drive hostdrive.Drive) string {
	title := drive.Name + ", " + hostdrive.FormatBytes(drive.SizeBytes)
	if drive.Label != "" {
		title += " (" + drive.Label + ")"
	}
	return title
}

func driveStateText(drive hostdrive.Drive, result drivesResult) string {
	switch {
	case drive.UUID != "" && drive.UUID == result.BackupDriveID:
		if drive.State != hostdrive.StateReady {
			return "in use for the backup, but not now: " + drive.Reason
		}
		return "in use for the backup"
	case slices.ContainsFunc(result.MediaDrives, func(m hostdrive.MediaDrive) bool {
		return m.DriveID == drive.UUID && (!m.Connected || drive.MountPoint == "")
	}):
		if drive.State != hostdrive.StateReady {
			return "in use for media, but not open: " + drive.Reason
		}
		return "in use for media, but not open; run `stackkit drive use " + drive.ID + " --for media --owner-approve`"
	case slices.ContainsFunc(result.MediaDrives, func(m hostdrive.MediaDrive) bool { return m.DriveID == drive.UUID }):
		switch {
		case drive.OnlyReadable():
			return "in use for media, but read-only: " + drive.Reason
		case drive.State == hostdrive.StateUnusable:
			return "in use for media, but it needs attention: " + drive.Reason
		}
		return "in use for media"
	case drive.State == hostdrive.StateReady && drive.Package != "":
		return "ready; its files stay as they are (the first use installs " + drive.Package + ")"
	case drive.State == hostdrive.StateReady:
		return "ready; its files stay as they are"
	case drive.State == hostdrive.StateBlank:
		return "nothing was found on it, but only you know whether it holds data; --erase formats it"
	default:
		return "cannot be used: " + drive.Reason
	}
}

func runDriveUse(cmd *cobra.Command, id string, options driveOptions) error {
	if options.purpose != driveUseBackup && options.purpose != driveUseMedia {
		return errors.New("--for must be backup or media")
	}
	if !options.approved {
		return errors.New("drive use requires --owner-approve")
	}
	if err := requireDriveAccess(); err != nil {
		return err
	}
	ctx, workspace := cmd.Context(), getWorkDir()
	forMedia := options.purpose == driveUseMedia
	if !forMedia {
		// A server without a backup must not format or claim a drive for one.
		if _, err := inspectHomeBackupAuthority(ctx, workspace, specFile); err != nil {
			return fmt.Errorf("this server has no local backup to copy: %w", err)
		}
	}
	drives, err := connectedDrives(ctx)
	if err != nil {
		return err
	}
	drive, err := hostdrive.Find(drives, id)
	if err != nil {
		return err
	}
	switch {
	case drive.State == hostdrive.StateUnusable && (!forMedia || options.erase || !drive.NotClosed()):
		return fmt.Errorf("%s cannot be used: %s", drive.Name, drive.Reason)
	case drive.State == hostdrive.StateBlank && !options.erase:
		return fmt.Errorf("%s (%s) has no filesystem and nothing was found on it, but only you know whether it holds data; formatting erases it, so repeat with --erase only if you are sure", drive.Name, hostdrive.FormatBytes(drive.SizeBytes))
	case drive.State == hostdrive.StateReady && options.erase:
		return fmt.Errorf("%s already holds a filesystem and is not formatted; repeat without --erase to use it as it is", drive.Name)
	case drive.State == hostdrive.StateBlank:
		if drive, err = hostdrive.Prepare(ctx, drive, forMedia); err != nil {
			return err
		}
	}
	if forMedia {
		mediaRoot, err := hostdrive.MountForMedia(ctx, drive)
		if err != nil {
			return err
		}
		result := driveMediaResult{APIVersion: driveMediaAPIVersion, DriveID: drive.UUID, Name: drive.Name, MediaRoot: mediaRoot}
		if options.json {
			return writeCommandResult(cmd, cmd.CommandPath(), result)
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s is mounted at %s and stays mounted after a restart.\nNext: set storage.mediaRoot to this folder in the StackSpec, then run stackkit generate and stackkit apply.\n", drive.Name, mediaRoot)
		return err
	}
	if err := hostdrive.WithLock(workspace, func() error {
		_, err := hostdrive.Select(workspace, drive)
		return err
	}); err != nil {
		return err
	}
	return runDriveSync(cmd, options)
}

func runDriveSync(cmd *cobra.Command, options driveOptions) error {
	if err := requireDriveAccess(); err != nil {
		return err
	}
	workspace := getWorkDir()
	if options.background {
		if err := startBackgroundDriveCopy(cmd.Context(), workspace); err != nil {
			return err
		}
	} else if _, err := copyBackupToDrive(cmd.Context(), workspace, cmd.ErrOrStderr()); err != nil {
		return err
	}
	return runDriveStatus(cmd, options)
}

func runDriveStatus(cmd *cobra.Command, options driveOptions) error {
	workspace := getWorkDir()
	var schedule *localbackuppolicy.Schedule
	var photos photoCopiesResult
	if authority, err := inspectHomeBackupAuthority(cmd.Context(), workspace, specFile); err == nil {
		schedule, photos = authority.Policy.Schedule, readPhotoCopies(workspace, authority.Policy)
	}
	status := readDriveCopyStatus(workspace, scheduleMaximumCopyAge(schedule))
	status.Photos = photos.Photos
	if options.json {
		return writeCommandResult(cmd, cmd.CommandPath(), status)
	}
	writeDriveCopyStatus(cmd.OutOrStdout(), status)
	if len(photos.Photos) != 0 {
		writePhotoCopies(cmd.OutOrStdout(), photos)
	}
	return nil
}

// mediaDrive finds a drive in use for media, connected or not, by any name
// `drive list` shows for it.
func mediaDrive(ctx context.Context, name string) (string, bool) {
	if drives, err := connectedDrives(ctx); err == nil {
		if drive, err := hostdrive.Find(drives, name); err == nil {
			name = drive.UUID
		}
	}
	media, _ := hostdrive.MediaDrives(nil)
	for _, drive := range media {
		if strings.EqualFold(drive.DriveID, name) {
			return drive.DriveID, true
		}
	}
	return "", false
}

func runDriveStop(cmd *cobra.Command, args []string, options driveOptions) error {
	if !options.approved {
		return errors.New("drive stop requires --owner-approve")
	}
	if err := requireDriveAccess(); err != nil {
		return err
	}
	workspace := getWorkDir()
	switch options.purpose {
	case driveUseMedia:
		if len(args) == 0 {
			return errors.New("name the media drive to release; `stackkit drive list` shows it")
		}
		uuid, used := mediaDrive(cmd.Context(), args[0])
		if !used {
			return errors.New("this drive is not in use for media")
		}
		if err := hostdrive.ReleaseMedia(cmd.Context(), uuid); err != nil {
			return err
		}
	case driveUseBackup:
		selection, err := hostdrive.LoadSelection(workspace)
		if len(args) == 1 && (err != nil || args[0] != selection.UUID && args[0] != selection.Label) {
			if _, used := mediaDrive(cmd.Context(), args[0]); used {
				return errors.New("this drive is in use for media; repeat with --for media to release it")
			}
			if err == nil {
				return fmt.Errorf("the backup drive is %s (%s), not %q", selection.Name, selection.UUID, args[0])
			}
		}
		if errors.Is(err, hostdrive.ErrNotSelected) {
			return err
		}
		if err := hostdrive.WithLock(workspace, func() error { return hostdrive.Deselect(workspace) }); err != nil {
			return err
		}
	default:
		return errors.New("--for must be backup or media")
	}
	if options.json {
		return writeCommandResult(cmd, cmd.CommandPath(), map[string]string{"apiVersion": drivesAPIVersion, "stopped": options.purpose})
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), "The drive is no longer used and can be unplugged. Everything on it stays.")
	return err
}

func runDriveRestore(cmd *cobra.Command, id string, options driveOptions) error {
	if err := requireDriveAccess(); err != nil {
		return err
	}
	ctx := cmd.Context()
	drives, err := connectedDrives(ctx)
	if err != nil {
		return err
	}
	drive, err := hostdrive.Find(drives, id)
	if err != nil {
		return err
	}
	secret, err := readRecoverySecret(cmd, options.keyFile, "Recovery key: ")
	if err != nil {
		return err
	}
	recovery, err := age.ParseHybridIdentity(secret)
	if err != nil {
		return errors.New("this is not a recovery key from `stackkit break-glass setup`")
	}
	result := driveRestoreResult{APIVersion: driveRestoreVersion, Folder: options.target}
	err = hostdrive.WithMounted(ctx, drive, true, func(root string) error {
		copies, err := hostdrive.FindCopies(root)
		if err != nil {
			return err
		}
		if len(copies) == 0 {
			return fmt.Errorf("%s holds no complete backup copy", drive.Name)
		}
		result.Copy = copies[0].Copy
		result.Restored, err = hostdrive.Restore(ctx, root, copies[0], recovery, options.target,
			kopiaImage(), cmd.ErrOrStderr())
		return err
	})
	if err != nil && (len(result.Restored) == 0 || options.json) {
		return err
	}
	if options.json {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintf(out, "Restored %d folders into %s:\n", len(result.Restored), options.target)
	for _, item := range result.Restored {
		_, _ = fmt.Fprintf(out, "  %s (backup of %s)\n", item.Path, item.SnapshotAt.Local().Format("2006-01-02 15:04"))
	}
	return err // what could not be read, next to what was
}

// copyBackupToDrive updates the second copy and then the photos on the drive.
// It takes no lifecycle lock: a first copy can run for hours, and an Apply or
// backup must not wait for it.
func copyBackupToDrive(ctx context.Context, workspace string, log io.Writer) (hostdrive.Selection, error) {
	var selection hostdrive.Selection
	err := hostdrive.WithLock(workspace, func() (returnErr error) {
		var err error
		if selection, err = hostdrive.LoadSelection(workspace); err != nil {
			return err
		}
		// Nobody watches a copy in the background, so every reason it did not
		// happen has to reach the status. An unplugged drive is not one, and
		// photos that failed have a status of their own.
		recorded := false
		defer func() {
			if returnErr != nil && !recorded && !errors.Is(returnErr, hostdrive.ErrNotAttached) {
				var recordErr error
				selection, recordErr = hostdrive.RecordCopy(workspace, selection.UUID, hostdrive.Copy{}, returnErr)
				returnErr = errors.Join(returnErr, recordErr)
			}
		}()
		drives, err := connectedDrives(ctx)
		if err != nil {
			return err
		}
		drive, err := hostdrive.Find(drives, selection.UUID)
		if err != nil && selection.Attached() {
			return err
		}
		if err != nil {
			return fmt.Errorf("%w: connect %s and run `stackkit drive sync`, or let the next backup run catch up", hostdrive.ErrNotAttached, selection.Name)
		}
		authority, err := inspectHomeBackupAuthority(ctx, workspace, specFile)
		if err != nil {
			return err
		}
		if !hostdrive.HasRepository(localRepositoryFolder(authority.Policy)) {
			// A drive chosen before the first backup is no failure: that backup
			// starts the first copy, and until then the status says it waits.
			return nil
		}
		return hostdrive.WithMounted(ctx, drive, false, func(root string) error {
			for {
				started := time.Now()
				// Read again for every pass: the owner may have made the recovery key
				// during a long first copy.
				input, err := driveCopyInput(workspace, authority)
				if err != nil {
					return err
				}
				written, err := hostdrive.CopyRepository(ctx, root, input)
				var recordErr error
				selection, recordErr = hostdrive.RecordCopy(workspace, drive.UUID, written, err)
				recorded = true
				if err := errors.Join(err, recordErr); err != nil {
					return err
				}
				recorded = false
				store, err := hostdrive.DriveLibraryStore(root, drive.UUID, written.RepositoryID)
				if err != nil {
					return err
				}
				if err := copyPhotoLibraries(ctx, workspace, authority.Policy, store, log); err != nil {
					recorded = true
					return err
				}
				// A backup that ended during a long copy is not in it yet.
				if requested, _ := hostdrive.CopyRequestedAt(workspace); !requested.After(started) {
					return nil
				}
			}
		})
	})
	return selection, err
}

func driveCopyInput(workspace string, authority nativeV2BackupAuthority) (hostdrive.CopyInput, error) {
	input := hostdrive.CopyInput{Repository: localRepositoryFolder(authority.Policy)}
	recipient, err := identity.RecoveryRecipient(workspace)
	if errors.Is(err, identity.ErrRecoveryNotConfigured) {
		return input, nil // the copy is made anyway; the status says what is missing
	}
	if err != nil {
		return hostdrive.CopyInput{}, err
	}
	_, passphrase, err := backupcustody.Load(workspace)
	if errors.Is(err, backupcustody.ErrMissing) {
		return hostdrive.CopyInput{}, errors.New("this server has no backup to copy yet")
	}
	if err != nil {
		return hostdrive.CopyInput{}, err
	}
	defer backupcustody.Clear(passphrase)
	if input.SealedKey, err = hostdrive.SealKey(recipient, passphrase); err != nil {
		return hostdrive.CopyInput{}, err
	}
	input.SealedTo = identity.RecoverySetupID(recipient.String())
	input.RecoverySets = []string{filepath.Join(breakGlassDirOrDefault(), identity.RecoveryBundleName(authority.Policy.Target.NodeRef))}
	return input, nil
}

func startBackgroundDriveCopy(ctx context.Context, workspace string) error {
	if _, err := hostdrive.LoadSelection(workspace); err != nil {
		return err
	}
	if err := hostdrive.RequestCopy(workspace); err != nil {
		return err
	}
	return startBackgroundCopy(ctx, workspace, "drive", "sync")
}

// scheduleMaximumCopyAge allows two missed runs of the applied schedule.
func scheduleMaximumCopyAge(schedule *localbackuppolicy.Schedule) time.Duration {
	if schedule != nil && schedule.Cadence == "weekly" {
		return 15 * 24 * time.Hour
	}
	return 48 * time.Hour
}

func readDriveCopyStatus(workspace string, maximumAge time.Duration) driveCopyStatus {
	status := driveCopyStatus{APIVersion: driveCopyAPIVersion, State: driveCopyNotSelected}
	selection, err := hostdrive.LoadSelection(workspace)
	if errors.Is(err, hostdrive.ErrNotSelected) {
		status.Attention = []string{"The backup and the live data are on the same disk. Connect a drive and run `stackkit drive list` to keep a second copy."}
		return status
	}
	if err != nil {
		status.State, status.Attention = driveCopyFailed, []string{err.Error()}
		return status
	}
	status.Drive, status.Connected, status.Running = &selection, selection.Attached(), hostdrive.CopyRunning(workspace)
	fresh := selection.LastCopy != nil && time.Since(selection.LastCopy.CompletedAt) <= maximumAge
	// The newest backup asked for a copy that no run took up. Records keep full
	// seconds, and a copy that was started needs a moment.
	requested, skipped := hostdrive.CopyRequestedAt(workspace)
	missed := !status.Running && requested.After(selection.LastAttemptAt.Add(time.Second)) && (skipped || time.Since(requested) > 5*time.Minute)
	backedUp, anchorErr := backuplifecycle.HasSnapshotAnchor(workspace)
	if selection.LastError != "" {
		status.Attention = append(status.Attention, "The last copy to "+selection.Name+" failed: "+selection.LastError)
	}
	switch {
	case selection.LastError != "" && status.Connected:
		status.State = driveCopyFailed
	case !status.Connected:
		// Many keep the drive elsewhere between copies; only an old copy needs it back.
		status.State = driveCopyDisconnected
		if !fresh {
			status.Attention = append(status.Attention, "Connect "+selection.Name+" again; the next backup run updates the copy, or run `stackkit drive sync`.")
		}
	case selection.LastCopy == nil, anchorErr == nil && !backedUp:
		status.State = driveCopyPending
	case fresh && !missed:
		status.State = driveCopyCurrent
	default:
		status.State = driveCopyOutdated
		status.Attention = append(status.Attention, "The copy on "+selection.Name+" is out of date; run `stackkit drive sync`.")
	}
	if last := selection.LastCopy; last != nil && last.Recoverable && last.SealedTo != "" {
		// A key the owner replaced since then opens the copy only until the next run.
		if recipient, err := identity.RecoveryRecipient(workspace); err == nil && identity.RecoverySetupID(recipient.String()) != last.SealedTo {
			last.Recoverable = false
		}
	}
	if selection.LastCopy != nil && !selection.LastCopy.Recoverable {
		setup := "run `stackkit break-glass setup --owner-approve`, then `stackkit drive sync`."
		if identity.UsesHomelabRecoveryKey(workspace) {
			setup = "run `stackkit break-glass setup --owner-approve` on the server that holds the homelab's sign-in, then `stackkit drive sync` on this one."
		}
		status.Attention = append(status.Attention, "Without a recovery key the copy cannot be read after a loss of this server; "+setup)
	}
	return status
}

func writeDriveCopyStatus(out io.Writer, status driveCopyStatus) {
	if status.Drive == nil {
		_, _ = fmt.Fprintf(out, "Backup drive: %s\n", status.State)
	} else {
		_, _ = fmt.Fprintf(out, "Backup drive: %s, %s\n", status.Drive.Name, status.State)
		if last := status.Drive.LastCopy; last != nil {
			_, _ = fmt.Fprintf(out, "  Last copy: %s, %s in %d files, %s free\n",
				last.CompletedAt.Local().Format("2006-01-02 15:04"), hostdrive.FormatBytes(last.Bytes), last.Files, hostdrive.FormatBytes(last.FreeBytes))
		}
	}
	for _, attention := range status.Attention {
		_, _ = fmt.Fprintf(out, "  - %s\n", attention)
	}
}
