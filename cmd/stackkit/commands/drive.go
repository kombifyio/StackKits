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
	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/storagequalify"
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
	driveUseLibrary       = "library"
	driveCopyNotSelected  = "not-selected"
	driveCopyPending      = "waiting-for-first-copy"
	driveCopyCurrent      = "current"
	driveCopyDisconnected = "not-connected"
	driveCopyOutdated     = "outdated"
	driveCopyFailed       = "failed"
)

// Keep the full host drive document. Guard also reads these facts without
// having to interpret serial numbers or infer access from the drive state.
type listedDrive struct {
	hostdrive.Drive
	ParentDisk            string `json:"parentDisk,omitempty"`
	Kind                  string `json:"kind,omitempty"`
	PhysicallyIndependent *bool  `json:"physicallyIndependent,omitempty"`
	ReadOnly              *bool  `json:"readOnly,omitempty"`
}

type drivesResult struct {
	APIVersion string                   `json:"apiVersion"`
	Drives     []listedDrive            `json:"drives"`
	ObservedAt *time.Time               `json:"observedAt,omitempty"`
	Disks      []hostdrive.PhysicalDisk `json:"disks,omitempty"`
	// BackupDriveID is the drive in use for the backup, connected or not.
	BackupDriveID string `json:"backupDriveId,omitempty"`
	// MediaDrives are the drives in use for media, connected or not.
	MediaDrives   []hostdrive.MediaDrive `json:"mediaDrives,omitempty"`
	LibraryDrives []libraryDriveEntry    `json:"libraryDrives,omitempty"`
	// LibraryInstall says which applications start their library on the chosen
	// drive when they are installed. It is absent when this could not be read.
	LibraryInstall *libraryInstall `json:"libraryInstall,omitempty"`
}

type libraryInstall struct {
	Supported []string `json:"supported"`
	// Installed ones keep their library where it is, whatever is chosen now.
	Installed []string `json:"installed"`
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
	// Places counts the chosen places that are lost one without the other. An
	// array of disks is one place, and one of unknown backing adds none.
	Places *storagequalify.IndependenceReport `json:"places,omitempty"`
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
	apps                              []string
	json, erase, approved, background bool
	preview, nothingRemoved           bool
	purpose, target, keyFile, copyID  string
}

func newDriveCommand() *cobra.Command {
	var options driveOptions
	noObservation := map[string]string{noDeployObservabilityAnnotation: "true"}
	group := &cobra.Command{
		Use:   "drive",
		Short: "Check drive health and manage backups, media and application data",
		Long: `Use a drive connected to this server.

A backup drive holds a second, encrypted copy of the local backup, with the
settings and keys of this server, and is updated after every backup run.
A media drive stays mounted for the media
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
	health := &cobra.Command{
		Use: "health", Short: "Show SMART health and free space for each attached disk", Args: cobra.NoArgs, Annotations: noObservation,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return driveCommandError(cmd, options.json, runDriveHealth(cmd, options.json))
		},
	}
	use := &cobra.Command{
		Use: "use <drive|mount point>", Short: "Use a drive or NAS share for backups, media or application libraries", Args: cobra.ExactArgs(1), Annotations: noObservation,
		Long: `Use a drive or mounted NAS share for the second copy of the backup, or a drive for media or application libraries.

For a writable library, name each application with --app. This selects the
drive without moving existing files. Use drive library move for that.

For the backup, name either a connected drive or a mounted SMB/NFS share from
/etc/fstab (with nofail, x-systemd.mount-timeout and its own login). A NAS share
is qualified before use. The first copy starts right away and every later backup
run updates it. Existing media libraries are mounted read-only. For media only a
new filesystem prepared with --erase is mounted for writing. The mount persists
and the command prints the folder for storage.mediaRoot in the StackSpec.`,
		Example: `  # Keep a second copy of the backup on a drive
  stackkit drive use 6f1c2b6e-9a3d-4d0e-9a51-0c2b7f1f3e11 --owner-approve

  # Keep a second copy of the backup on a mounted NAS share
  stackkit drive use /mnt/nas/backups --owner-approve

  # Prepare a new, empty drive and use it for the backup
  stackkit drive use /dev/sdb --erase --owner-approve

  # Play films and music from a drive
  stackkit drive use 4E1A-22F7 --for media --owner-approve`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return driveCommandError(cmd, options.json, runDriveUse(cmd, args[0], options))
		},
	}
	use.Flags().StringArrayVar(&options.apps, "app", nil, "Application served by this library drive (repeat for each app)")
	use.Flags().StringVar(&options.purpose, "for", driveUseBackup, "What the drive is used for: backup, media or library")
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
	stop.Flags().StringArrayVar(&options.apps, "app", nil, "Application served by this library drive (repeat for each app)")
	stop.Flags().StringVar(&options.purpose, "for", driveUseBackup, "Which use ends: backup, media or library")
	stop.Flags().BoolVar(&options.approved, "owner-approve", false, "Approve no longer using this drive")
	restore := &cobra.Command{
		Use: "restore <drive>", Short: "Bring a lost home or its files back from a drive", Args: cobra.ExactArgs(1), Annotations: noObservation,
		Long: `Bring a lost home, or only its files, back from a backup drive.

The recovery key from 'stackkit break-glass setup' opens the copy; it is read
from --key-file or standard input, never from an argument. The drive is only
read.

The whole home comes back on a new, empty server with Docker. Run the command
in an empty workspace directory there. --preview shows the date of the copy and
what it brings back, and changes nothing. --owner-approve fills fresh Docker
volumes and installs the settings and keys of the lost server. 'stackkit
generate' and 'stackkit apply' then start the home under the same addresses,
and the Owner's passkey keeps working.

Restore it only when the old server is gone or switched off for good: both
would be the same home. The copy cannot know a device or a person removed after
it was written. Every device therefore connects again with its owner's passkey,
and every other person stays suspended until the Owner admits them again.
--nothing-removed-since keeps devices and people as they were in the copy. An
interrupted restore starts again with the same command.

With --to only the newest backup of every folder is written into an empty
folder, on any Linux computer with Docker. Running applications are not
touched. A copy that an older release wrote holds no settings and keys, so only
its files come back.`,
		Example: `  # See what home the drive brings back
  stackkit drive restore 6f1c2b6e-9a3d-4d0e-9a51-0c2b7f1f3e11 --preview --key-file recovery-key.txt

  # Restore it on an empty server and start it
  stackkit drive restore 6f1c2b6e-9a3d-4d0e-9a51-0c2b7f1f3e11 --owner-approve --key-file recovery-key.txt
  stackkit generate && stackkit apply

  # Only read the files back into a folder
  stackkit drive restore 6f1c2b6e-9a3d-4d0e-9a51-0c2b7f1f3e11 --to /srv/restored --key-file recovery-key.txt`,
		RunE: func(cmd *cobra.Command, args []string) error {
			restore := func() error { return runDriveRestore(cmd, args[0], options) }
			if options.target != "" {
				return driveCommandError(cmd, options.json, hostdrive.WithLock(getWorkDir(), restore))
			}
			return driveCommandError(cmd, options.json, restore())
		},
	}
	restore.Flags().StringVar(&options.target, "to", "", "Only write the files into this empty folder")
	restore.Flags().BoolVar(&options.preview, "preview", false, "Show what home the drive brings back and change nothing")
	restore.Flags().BoolVar(&options.approved, "owner-approve", false, "Authorize building the home on this server")
	restore.Flags().StringVar(&options.copyID, "copy", "", "Restore this copy of --preview instead of the newest one")
	restore.Flags().BoolVar(&options.nothingRemoved, "nothing-removed-since", false, "Confirm that no device and no person was removed after the copy was written, and keep all of them")
	restore.Flags().StringVar(&options.keyFile, "key-file", "", "File with the recovery key (default: standard input)")
	group.AddCommand(list, health, use, sync, status, stop, restore, newDriveImportCommand(&options.json), newDriveBindingsCommand(&options.json))
	group.AddCommand(newDriveLibraryCommand(&options.json))
	addDriveMigrationCommands(group, &options.json)
	cleanUpOnInterrupt(group)
	return group
}

// cleanUpOnInterrupt lets a stopped command still unmount the drive and remove
// its container.
func cleanUpOnInterrupt(group *cobra.Command) {
	for _, command := range group.Commands() {
		if command.HasSubCommands() {
			cleanUpOnInterrupt(command)
		}
		if command.RunE == nil {
			continue
		}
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

func protectedDrivePaths() []string {
	return []string{getWorkDir(), localbackuppolicy.GovernedSource().HostPath, breakGlassDirOrDefault()}
}

func connectedDrives(ctx context.Context) ([]hostdrive.Drive, error) {
	return hostdrive.Detect(ctx, protectedDrivePaths()...)
}

func runDriveList(cmd *cobra.Command, options driveOptions) error {
	inventory, err := hostdrive.Observe(cmd.Context(), protectedDrivePaths()...)
	if err != nil {
		return err
	}
	drives := inventory.Drives
	result := drivesResult{
		APIVersion: drivesAPIVersion, ObservedAt: &inventory.ObservedAt, Disks: inventory.Disks,
		Drives: make([]listedDrive, 0, len(drives)),
	}
	for _, drive := range drives {
		entry := listedDrive{Drive: drive, ParentDisk: drive.Physical.Device, Kind: drive.Physical.Kind,
			PhysicallyIndependent: &drive.Physical.IndependenceProven}
		if drive.WriteAccess == hostdrive.WriteReadOnly || drive.WriteAccess == hostdrive.WriteWritable {
			readOnly := drive.WriteAccess == hostdrive.WriteReadOnly
			entry.ReadOnly = &readOnly
		}
		result.Drives = append(result.Drives, entry)
	}
	if selection, err := hostdrive.LoadSelection(getWorkDir()); err == nil {
		result.BackupDriveID = selection.UUID
	}
	if result.MediaDrives, err = hostdrive.MediaDrives(drives); err != nil {
		return err
	}
	if err := result.listLibraries(drives); err != nil {
		return err
	}
	if installed, err := nativehost.InstalledPhotoLibrary(getWorkDir()); err == nil {
		result.LibraryInstall = &libraryInstall{Supported: hostdrive.PhotoLibraryApps(), Installed: []string{}}
		if installed {
			result.LibraryInstall.Installed = hostdrive.PhotoLibraryApps()
		}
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
	for _, library := range result.LibraryDrives {
		if !library.Connected {
			_, _ = fmt.Fprintf(out, "Library drive that is not connected\n  %s\n  %s\n", library.DriveID, strings.Join(library.Apps, ", "))
		}
	}
	for _, media := range result.MediaDrives {
		if !slices.ContainsFunc(drives, func(d hostdrive.Drive) bool { return strings.EqualFold(d.UUID, media.DriveID) }) {
			_, _ = fmt.Fprintf(out, "Media drive that is not connected\n  %s\n  in use for media; it comes back when you plug it in\n", media.DriveID)
		}
	}
	return nil
}

func runDriveHealth(cmd *cobra.Command, asJSON bool) error {
	inventory, err := hostdrive.Observe(cmd.Context(), protectedDrivePaths()...)
	if err != nil {
		return err
	}
	disks := hostdrive.ObserveHealth(cmd.Context(), inventory.Drives, nil)
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	if asJSON {
		if disks == nil {
			disks = []hostdrive.DiskHealth{}
		}
		return writeCommandResult(cmd, cmd.CommandPath(), struct {
			ObservedAt time.Time              `json:"observedAt"`
			Disks      []hostdrive.DiskHealth `json:"disks"`
		}{inventory.ObservedAt, disks})
	}
	out := cmd.OutOrStdout()
	if len(disks) == 0 {
		_, err = fmt.Fprintln(out, "No attached data disks found.")
		return err
	}
	for _, disk := range disks {
		_, _ = fmt.Fprintf(out, "%s  SMART %s\n", disk.Physical.Device, disk.Health)
		if disk.Action != "" {
			_, _ = fmt.Fprintf(out, "  Action: %s\n", disk.Action)
		}
		if disk.TemperatureC != nil {
			_, _ = fmt.Fprintf(out, "  Temperature: %d °C\n", *disk.TemperatureC)
		}
		if disk.PowerOnHours != nil {
			_, _ = fmt.Fprintf(out, "  Power-on hours: %d\n", *disk.PowerOnHours)
		}
		for _, sample := range disk.Capacity {
			_, _ = fmt.Fprintf(out, "  %s: %s free at %s\n", sample.UUID, hostdrive.FormatBytes(sample.FreeBytes), sample.ObservedAt.Format(time.RFC3339))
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
	for _, library := range result.LibraryDrives {
		if library.DriveID == drive.UUID {
			return "library drive for " + strings.Join(library.Apps, ", ")
		}
	}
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
	if err := options.validateDrivePurpose(); err != nil {
		return err
	}
	if !options.approved {
		return errors.New("drive use requires --owner-approve")
	}
	if err := requireDriveAccess(); err != nil {
		return err
	}
	ctx, workspace := cmd.Context(), getWorkDir()
	forMedia := options.purpose == driveUseMedia
	repository := ""
	if options.purpose == driveUseBackup {
		// A server without a backup must not format or claim a drive for one.
		authority, err := inspectHomeBackupAuthority(ctx, workspace, specFile)
		if err != nil {
			return fmt.Errorf("this server has no local backup to copy: %w", err)
		}
		repository = localRepositoryFolder(authority.Policy)
		if filepath.IsAbs(id) && !strings.HasPrefix(id, "/dev/") {
			if options.erase {
				return errors.New("a network share is not formatted; repeat without --erase")
			}
			share, qualified, backingID, err := qualifyNASBackupTarget(cmd, workspace, id, repository)
			if err != nil {
				return err
			}
			if err := hostdrive.WithLock(workspace, func() error {
				_, err := hostdrive.SelectNAS(workspace, share, qualified, backingID)
				return err
			}); err != nil {
				return err
			}
			return runDriveSync(cmd, options)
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
	if options.purpose == driveUseBackup {
		if err := requireOwnDisk(ctx, drive, repository); err != nil {
			return err
		}
	}
	blank := drive.State == hostdrive.StateBlank
	if options.purpose == driveUseLibrary && (blank && id != drive.Path || !blank && id != drive.UUID) {
		return errors.New("name a library drive by filesystem UUID or an empty disk by device path")
	}
	switch {
	case drive.State == hostdrive.StateUnusable && (!forMedia || options.erase || !drive.NotClosed()):
		return fmt.Errorf("%s cannot be used: %s", drive.Name, drive.Reason)
	case blank && !options.erase:
		return fmt.Errorf("%s (%s) has no filesystem and nothing was found on it, but only you know whether it holds data; formatting erases it, so repeat with --erase only if you are sure", drive.Name, hostdrive.FormatBytes(drive.SizeBytes))
	case drive.State == hostdrive.StateReady && options.erase:
		return fmt.Errorf("%s already holds a filesystem and is not formatted; repeat without --erase to use it as it is", drive.Name)
	case blank:
		drive, err = hostdrive.PrepareBlank(ctx, drive.Confirmation(), hostdrive.PrepareOptions{
			ForMedia: forMedia || options.purpose == driveUseLibrary, Protected: protectedDrivePaths(),
			Progress: func(scan hostdrive.ScanProgress) {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Checking %s is empty: %s of %s read, %s remaining\n",
					drive.Name, hostdrive.FormatBytes(scan.DoneBytes), hostdrive.FormatBytes(scan.TotalBytes), scan.Remaining.Round(time.Second))
			},
		})
		if err != nil {
			return err
		}
	}
	if options.purpose == driveUseLibrary {
		return useLibraryDrive(cmd, drive, options)
	}
	if err := requireNonLibraryDrive(drive.UUID); err != nil {
		return err
	}
	if forMedia {
		mount := hostdrive.MountLibraryReadOnly
		if blank {
			mount = hostdrive.MountForMedia
		}
		mediaRoot, err := mount(ctx, drive)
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
	var places *storagequalify.IndependenceReport
	if authority, err := inspectHomeBackupAuthority(cmd.Context(), workspace, specFile); err == nil {
		schedule, photos = authority.Policy.Schedule, readPhotoCopies(workspace, authority.Policy)
		places = backupPlaces(cmd.Context(), workspace, localRepositoryFolder(authority.Policy))
	}
	status := readDriveCopyStatus(workspace, scheduleMaximumCopyAge(schedule))
	status.Photos, status.Places = photos.Photos, places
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
	if err := options.validateDrivePurpose(); err != nil {
		return err
	}
	if !options.approved {
		return errors.New("drive stop requires --owner-approve")
	}
	if err := requireDriveAccess(); err != nil {
		return err
	}
	workspace := getWorkDir()
	switch options.purpose {
	case driveUseLibrary:
		if len(args) != 1 {
			return errors.New("name the library drive to release")
		}
		if err := stopLibraryDrive(cmd.Context(), args[0], options.apps); err != nil {
			return err
		}
	case driveUseMedia:
		if len(args) == 0 {
			return errors.New("name the media drive to release; `stackkit drive list` shows it")
		}
		uuid, used := mediaDrive(cmd.Context(), args[0])
		if !used {
			return errors.New("this drive is not in use for media")
		}
		if err := requireNonLibraryDrive(uuid); err != nil {
			return err
		}
		if err := hostdrive.ReleaseMedia(cmd.Context(), uuid); err != nil {
			return err
		}
	case driveUseBackup:
		selection, err := hostdrive.LoadSelection(workspace)
		matches := err == nil && (args[0] == selection.UUID || args[0] == selection.Label ||
			selection.NAS != nil && (args[0] == selection.NAS.MountPoint || args[0] == selection.NAS.Source))
		if len(args) == 1 && !matches {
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
		return errors.New("--for must be backup, media or library")
	}
	if options.json {
		return writeCommandResult(cmd, cmd.CommandPath(), map[string]string{"apiVersion": drivesAPIVersion, "stopped": options.purpose})
	}
	if options.purpose == driveUseLibrary {
		_, err := fmt.Fprintln(cmd.OutOrStdout(), "The named applications no longer use this drive. Their files stay on it.")
		return err
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), "The drive is no longer used and can be unplugged. Everything on it stays.")
	return err
}

func runDriveRestore(cmd *cobra.Command, id string, options driveOptions) error {
	files, home := options.target != "", options.preview || options.approved
	switch {
	case files == home || options.preview && options.approved:
		return errors.New("drive restore needs exactly one of --preview or --owner-approve for the whole home, or --to <folder> for the files only")
	case files && (options.copyID != "" || options.nothingRemoved):
		return errors.New("--copy and --nothing-removed-since belong to the restore of a whole home, not to --to")
	case home && architectureV2WorkspaceIsMember(getWorkDir()):
		// The Owner's recovery key, which opens every drive, stays at home.
		return errors.New("a Cloud server does not restore a home from a drive; run this on the server that replaces the one at home")
	}
	if err := requireDriveAccess(); err != nil {
		return err
	}
	ctx := commandContext(cmd)
	var (
		nasRoot, nasSource string
		drive              hostdrive.Drive
		fromNAS            bool
	)
	if filepath.IsAbs(id) && !strings.HasPrefix(id, "/dev/") {
		var err error
		nasRoot, nasSource, err = hostdrive.MountedNASRoot(id)
		if err != nil {
			return err
		}
		fromNAS = true
	} else {
		drives, err := connectedDrives(ctx)
		if err != nil {
			return err
		}
		drive, err = hostdrive.Find(drives, id)
		if err != nil {
			return err
		}
	}
	secret, err := readRecoverySecret(cmd, options.keyFile, "Recovery key: ")
	if err != nil {
		return err
	}
	recovery, err := parseRecoveryIdentity(secret)
	if err != nil {
		return err
	}
	withSource := func(use func(root string) error) error {
		if fromNAS {
			return use(nasRoot)
		}
		return hostdrive.WithMounted(ctx, drive, true, use)
	}
	sourceName, useArg := drive.Name, drive.ID
	if fromNAS {
		sourceName, useArg = nasSource+" ("+nasRoot+")", nasRoot
	}
	if home {
		return runDriveHomeRestore(cmd, sourceName, useArg, withSource, recovery, options)
	}
	result := driveRestoreResult{APIVersion: driveRestoreVersion, Folder: options.target}
	err = withSource(func(root string) error {
		copies, err := hostdrive.FindCopies(root)
		if err != nil {
			return err
		}
		if len(copies) == 0 {
			return fmt.Errorf("%s holds no complete backup copy", sourceName)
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

// runDriveHomeRestore builds the lost home again from the drive or NAS share,
// the same way as from an off-site copy.
func runDriveHomeRestore(cmd *cobra.Command, sourceName, useArg string, withSource func(func(string) error) error, recovery age.Identity, options driveOptions) error {
	var result homeRestoreResult
	err := withSource(func(root string) error {
		store, err := hostdrive.OpenDrive(root, recovery)
		if err != nil {
			return err
		}
		defer store.Close()
		place := homeRestorePlace{source: store, command: "drive restore", name: "the backup target " + sourceName, filesOnly: fmt.Sprintf(
			"this copy on %s holds the files only, without the settings and keys of its server, so no home can be built from it; "+
				"its files can still be restored with `stackkit drive restore %s --to <empty folder>`", sourceName, useArg)}
		result, err = restoreHomeFrom(cmd, place, homeRestoreOptions{approved: options.approved, preview: options.preview,
			nothingRemoved: options.nothingRemoved, copyID: options.copyID, openedWithRecoveryKey: true})
		for _, reason := range store.Unreadable {
			result.Missing = append(result.Missing, homeRestoreMissing{App: "another copy on the drive", Reason: reason})
		}
		if err != nil && len(store.Unreadable) != 0 {
			err = fmt.Errorf("%w; a part of the backup target cannot be read: %s", err, strings.Join(store.Unreadable, "; "))
		}
		return err
	})
	if err != nil {
		return err
	}
	if !options.preview {
		// The new server does not know the drive or share yet.
		at := min(2, len(result.NextSteps))
		result.NextSteps = slices.Insert(result.NextSteps, at, "stackkit backup run", "stackkit drive use "+useArg+" --owner-approve, to keep the copy on this target")
	}
	if options.json {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	writeDriveHomeRestore(cmd.OutOrStdout(), sourceName, result)
	return nil
}

func writeDriveHomeRestore(out io.Writer, sourceName string, result homeRestoreResult) {
	const layout = "2006-01-02 15:04"
	what := "Restored from"
	if result.State == homeRestoreFound {
		what = "The home on"
	}
	_, _ = fmt.Fprintf(out, "%s %s: copy of %s, written by StackKits %s\n", what, sourceName, result.Copy.At.Local().Format(layout), result.Copy.StackKitsVersion)
	for _, group := range []struct {
		title string
		items []homeRestoreItem
	}{{"Applications", result.Data}, {"Photos", result.Photos}} {
		if len(group.items) != 0 {
			_, _ = fmt.Fprintf(out, "%s:\n", group.title)
		}
		for _, item := range group.items {
			_, _ = fmt.Fprintf(out, "  %-20s %10s  as of %s\n", item.App, hostdrive.FormatBytes(item.Bytes), item.At.Local().Format(layout))
		}
	}
	if len(result.Missing) != 0 {
		_, _ = fmt.Fprintln(out, "Missing:")
		for _, missing := range result.Missing {
			_, _ = fmt.Fprintf(out, "  %s: %s\n", missing.App, missing.Reason)
		}
	}
	if len(result.DeliverAgain) != 0 {
		_, _ = fmt.Fprintf(out, "Never part of a copy, the Wallet has to deliver again: %s\n", strings.Join(result.DeliverAgain, ", "))
	}
	if result.State == homeRestoreFound {
		if len(result.Copies) > 1 {
			_, _ = fmt.Fprintln(out, "Copies on the drive (choose with --copy):")
			for _, stored := range result.Copies {
				kind := "whole home"
				if !stored.Restorable {
					kind = "files only"
				}
				_, _ = fmt.Fprintf(out, "  %s  %s  %s\n", stored.ID, stored.At.Local().Format(layout), kind)
			}
		}
		_, _ = fmt.Fprintln(out, "Nothing was changed. Run the command again with --owner-approve instead of --preview.")
		return
	}
	_, _ = fmt.Fprintf(out, "Devices signed out: %d\n", result.DevicesEnded)
	if len(result.PeopleSuspended) != 0 {
		_, _ = fmt.Fprintf(out, "Suspended until the Owner admits them: %s\n", strings.Join(result.PeopleSuspended, ", "))
	}
	_, _ = fmt.Fprintln(out, "Next:")
	for _, step := range result.NextSteps {
		_, _ = fmt.Fprintf(out, "  %s\n", step)
	}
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
		var (
			withTarget func(func(string) error) error
		)
		if selection.IsNAS() {
			root, err := hostdrive.CheckNASBackupMount(selection)
			if err != nil {
				return err
			}
			withTarget = func(use func(string) error) error { return use(root) }
		} else {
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
			withTarget = func(use func(string) error) error { return hostdrive.WithMounted(ctx, drive, false, use) }
		}
		authority, err := inspectHomeBackupAuthority(ctx, workspace, specFile)
		if err != nil {
			return err
		}
		if !hostdrive.HasRepository(localRepositoryFolder(authority.Policy)) {
			// A drive or share chosen before the first backup is no failure: that backup
			// starts the first copy, and until then the status says it waits.
			return nil
		}
		return withTarget(func(root string) error {
			for {
				started := time.Now()
				// Read again for every pass: the owner may have made the recovery key
				// during a long first copy.
				input, err := driveCopyInput(workspace, authority)
				if err != nil {
					return err
				}
				// After a failure, or on a target this server has no record of, the owner
				// or a repair may have changed files without changing their size.
				input.Recheck = selection.LastError != "" || selection.LastCopy == nil
				written, copyErr := copyHomeToDrive(ctx, root, workspace, authority, input, log)
				var recordErr error
				selection, recordErr = hostdrive.RecordCopy(workspace, selection.UUID, written, copyErr)
				recorded = true
				// Without the files there is nothing the photos belong to.
				if written.RepositoryID == "" || recordErr != nil {
					return errors.Join(copyErr, recordErr)
				}
				recorded = copyErr != nil
				// A backup that ended during a long copy is not in it yet. It comes
				// before the photos, which can take hours or fail.
				if requested, _ := hostdrive.CopyRequestedAt(workspace); copyErr == nil && requested.After(started) {
					if authority, err = inspectHomeBackupAuthority(ctx, workspace, specFile); err != nil {
						return err
					}
					continue
				}
				store, err := hostdrive.DriveLibraryStore(root, selection.UUID, written.RepositoryID)
				if err != nil {
					return errors.Join(copyErr, err)
				}
				// The photos do not wait for a problem beside the data.
				if err := copyPhotoLibraries(ctx, workspace, authority.Policy, store, log); err != nil {
					recorded = true
					return errors.Join(copyErr, err)
				}
				if copyErr != nil {
					return copyErr
				}
				if requested, _ := hostdrive.CopyRequestedAt(workspace); !requested.After(started) {
					return nil
				}
				if authority, err = inspectHomeBackupAuthority(ctx, workspace, specFile); err != nil {
					return err
				}
			}
		})
	})
	return selection, err
}

// copyHomeToDrive stores the settings and keys of this server on the drive,
// without which the copy opens on no other server, and then updates the copy of
// the backup. The returned copy names a repository once the files arrived, also
// when the rest failed.
func copyHomeToDrive(ctx context.Context, root, workspace string, authority nativeV2BackupAuthority, input hostdrive.CopyInput, log io.Writer) (hostdrive.Copy, error) {
	recordedAt, recordErr := storeHomeRecordOnDrive(ctx, root, localRepositoryFolder(authority.Policy), workspace, authority, log)
	if err := ctx.Err(); err != nil {
		return hostdrive.Copy{}, err
	}
	// A problem with the record does not hold back the files. It often passes,
	// as when the settings change just then, so the record gets a second try.
	if recordErr == nil {
		input.HomeRecordAt = recordedAt
	}
	written, err := hostdrive.CopyRepository(ctx, root, input)
	if err != nil {
		return hostdrive.Copy{}, err
	}
	if recordErr != nil {
		// The home may have changed since, and only a run that arrived counts now.
		if authority, recordErr = inspectHomeBackupAuthority(ctx, workspace, specFile); recordErr == nil {
			recordedAt, recordErr = storeHomeRecordOnDrive(ctx, root, written.CopiedRepository(root), workspace, authority, log)
		}
		if recordErr == nil && !recordedAt.IsZero() {
			written, recordErr = hostdrive.RecordHomeStored(root, written, recordedAt)
		}
	}
	if !written.HomeRecordAt.IsZero() {
		if _, passphrase, err := backupcustody.Load(workspace); err == nil {
			// Too many records harm nothing; the next copy tries again.
			if err := hostdrive.RemoveOutdatedHomeRecords(ctx, root, written, passphrase, kopiaImage(), log); err != nil {
				_, _ = fmt.Fprintf(log, "older settings and keys on the drive were not cleaned up: %v\n", err)
			}
			backupcustody.Clear(passphrase)
		}
	}
	if recordErr != nil {
		return written, fmt.Errorf("the files arrived, but not the settings and keys of this server, without which the copy opens on no other server: %w", recordErr)
	}
	return written, nil
}

// storeHomeRecordOnDrive stores the record of the newest finished run that
// repository holds.
func storeHomeRecordOnDrive(ctx context.Context, root, repository, workspace string, authority nativeV2BackupAuthority, log io.Writer) (time.Time, error) {
	runs, err := backuplifecycle.FinishedRuns(ctx, workspace)
	if err != nil || len(runs) == 0 {
		return time.Time{}, err
	}
	operations := make([][]string, 0, len(runs))
	for _, run := range runs {
		operations = append(operations, backupexec.SnapshotOperationIDs(run.OperationID, run.Sources))
	}
	_, passphrase, err := backupcustody.Load(workspace)
	if err != nil {
		return time.Time{}, err
	}
	defer backupcustody.Clear(passphrase)
	return hostdrive.StoreDriveHomeRecord(ctx, root, hostdrive.DriveHomeRecord{
		Repository: repository, Passphrase: passphrase,
		Runs: operations,
		Read: func(now time.Time) ([]byte, error) { return homeRecord(authority, now) },
	}, kopiaImage(), log)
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
	if selection.LastCopy != nil && selection.LastError == "" && selection.LastCopy.HomeRecordAt.IsZero() {
		status.Attention = append(status.Attention, "The copy on "+selection.Name+" brings back files only: it holds no settings and keys of this server yet. Run `stackkit drive sync`.")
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
			if !last.HomeRecordAt.IsZero() {
				_, _ = fmt.Fprintf(out, "  Settings and keys of this server: stored %s\n", last.HomeRecordAt.Local().Format("2006-01-02 15:04"))
			}
		}
	}
	if status.Places != nil {
		_, _ = fmt.Fprintf(out, "  Independent places: %d\n", status.Places.IndependentCount)
		for _, reason := range status.Places.NotIndependentReasons {
			_, _ = fmt.Fprintf(out, "    %s\n", reason.Detail)
		}
	}
	for _, attention := range status.Attention {
		_, _ = fmt.Fprintf(out, "  - %s\n", attention)
	}
}
