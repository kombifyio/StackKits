package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// Photos belong to the backup of every server. A library can hold hundreds of
// gigabytes, while a snapshot stops the applications and has to fit twice on
// the disk to be restored. So photos are copied on their own after every
// backup run, while the applications keep running: onto the backup drive when
// there is one, otherwise onto the server's own disk as long as it has room.

const (
	photoCopiesAPIVersion  = "stackkit.photo-backup-status/v1"
	photoRestoreAPIVersion = "stackkit.photo-restore/v1"
	photoCopyPending       = "waiting-for-first-copy"
	photoCopyCurrent       = "current"
	photoCopyOutdated      = "outdated"
	photoCopyFailed        = "failed"
	photoCopyInSnapshot    = "in-snapshot"
)

type photoCopyStatus struct {
	State string `json:"state"`
	// Component is the application part that keeps the photos.
	Component string `json:"component"`
	hostdrive.LibraryCopy
}

type photoCopiesResult struct {
	APIVersion string            `json:"apiVersion"`
	Photos     []photoCopyStatus `json:"photos"`
	Attention  []string          `json:"attention,omitempty"`
}

type photoRestoreResult struct {
	APIVersion string                     `json:"apiVersion"`
	Folder     string                     `json:"folder"`
	Restored   []hostdrive.RestoredSource `json:"restored"`
}

func init() { backupCmd.AddCommand(newBackupPhotosCommand()) }

func newBackupPhotosCommand() *cobra.Command {
	var target string
	var approved, background bool
	noObservation := map[string]string{noDeployObservabilityAnnotation: "true"}
	group := &cobra.Command{
		Use: "photos", Short: "Show, update or read back the copy of your photos", Args: cobra.NoArgs,
		Long: `Photos are part of the backup of every server.

They are copied after every backup run while the applications keep running: to
the backup drive when one is in use, otherwise to the disk of this server as
long as it has room for them.`,
	}
	group.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
	group.PersistentFlags().BoolVar(&backupOutputJSON, "json", false, "Emit stackkit.command-result/v1 JSON")
	status := &cobra.Command{
		Use: "status", Short: "Show whether your photos are in the backup", Args: cobra.NoArgs, Annotations: noObservation,
		Example: `  # Show the copy of every photo library
  stackkit backup photos status`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return driveCommandError(cmd, backupOutputJSON, runBackupPhotosStatus(cmd))
		},
	}
	update := &cobra.Command{
		Use: "copy", Short: "Update the copy of your photos now", Args: cobra.NoArgs, Annotations: noObservation,
		Example: `  # Copy new photos now instead of after the next backup run
  stackkit backup photos copy`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return driveCommandError(cmd, backupOutputJSON, runBackupPhotosCopy(cmd, background))
		},
	}
	update.Flags().BoolVar(&background, "background", false, "Copy in the background and return")
	restore := &cobra.Command{
		Use: "restore", Short: "Write the newest copy of your photos into an empty folder", Args: cobra.NoArgs, Annotations: noObservation,
		Long: `Write the newest copy of every photo library into an empty folder.

Running applications and their photos are not touched. When this server is
gone, use 'stackkit drive restore' on another computer instead.`,
		Example: `  # Read the photos back into a folder
  stackkit backup photos restore --to /srv/restored-photos --owner-approve`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !approved {
				return driveCommandError(cmd, backupOutputJSON, errors.New("backup photos restore requires --owner-approve"))
			}
			return driveCommandError(cmd, backupOutputJSON, runBackupPhotosRestore(cmd, target))
		},
	}
	restore.Flags().StringVar(&target, "to", "", "Empty folder the photos are written to")
	restore.Flags().BoolVar(&approved, "owner-approve", false, "Approve writing the photos into this folder")
	_ = restore.MarkFlagRequired("to")
	group.AddCommand(status, update, restore)
	cleanUpOnInterrupt(group)
	return group
}

type photoVolume struct {
	hostdrive.Library
	inSnapshot bool
}

// photoVolumes lists every photo volume of this server. Media coverage keeps
// them in the ordinary snapshot; every other coverage copies them separately.
func photoVolumes(policy localbackuppolicy.Policy) []photoVolume {
	source := policy.SourceProjection()
	selected, err := policy.SnapshotSources()
	if err != nil {
		return nil
	}
	var result []photoVolume
	for _, volume := range source.ApplicationVolumes {
		if volume.BackupDataClass != "photos" || !volume.Backup {
			continue
		}
		item := photoVolume{Library: hostdrive.Library{
			App: volume.WorkloadRef, Component: volume.ComponentRef, Volume: volume.VolumeName, Folder: filepath.Join(source.HostPath, volume.VolumeName, "_data"),
		}}
		// A snapshot without named sources holds the whole volume root.
		item.inSnapshot = len(selected) == 0 || slices.ContainsFunc(selected, func(s localbackuppolicy.SnapshotSource) bool { return s.VolumeName == volume.VolumeName })
		root, excluded := source.ContainerPath+"/"+volume.VolumeName+"/_data", false
		for _, exclude := range source.ExcludePaths {
			if relative, below := strings.CutPrefix(exclude, root+"/"); below {
				item.Excludes = append(item.Excludes, relative)
			}
			excluded = excluded || strings.HasPrefix(root+"/", exclude+"/")
		}
		if !excluded {
			result = append(result, item)
		}
	}
	return result
}

// separatePhotoLibraries reads only what the policy says, as for a home whose
// server is gone.
func separatePhotoLibraries(policy localbackuppolicy.Policy) []hostdrive.Library {
	return copiedSeparately(photoVolumes(policy))
}

// photoVolumesOf are the photos of this server where they really lie. A library
// on a drive is outside every volume the ordinary snapshot reads, so it is
// always copied separately.
func photoVolumesOf(workspace string, policy localbackuppolicy.Policy) []photoVolume {
	volumes := photoVolumes(policy)
	for i, volume := range volumes {
		if volume.Component != hostdrive.PhotoLibraryComponent {
			continue
		}
		project, _, _ := strings.Cut(volume.Volume, "_")
		binding, placed, err := nativehost.PhotoLibraryBinding(workspace, project)
		if err != nil {
			volumes[i].inSnapshot = false
			volumes[i].Locate = func() (string, error) { return "", err }
		} else if placed {
			volumes[i].inSnapshot = false
			volumes[i].Library = hostdrive.BindingHost{}.LibraryIn(workspace, binding, volume.Library)
		}
	}
	return volumes
}

func separatePhotoLibrariesOf(workspace string, policy localbackuppolicy.Policy) []hostdrive.Library {
	return copiedSeparately(photoVolumesOf(workspace, policy))
}

func copiedSeparately(volumes []photoVolume) []hostdrive.Library {
	var result []hostdrive.Library
	for _, volume := range volumes {
		if !volume.inSnapshot {
			result = append(result, volume.Library)
		}
	}
	return result
}

func localRepositoryFolder(policy localbackuppolicy.Policy) string {
	source := policy.SourceProjection()
	return filepath.Join(source.HostPath, source.ComposeProject()+"_kopia-repository", "_data")
}

func kopiaImage() string { return localbackuppolicy.ImageRef + "@" + localbackuppolicy.ImageDigest }

func copyPhotoLibraries(ctx context.Context, workspace string, policy localbackuppolicy.Policy, store hostdrive.LibraryStore, log io.Writer) error {
	libraries := separatePhotoLibrariesOf(workspace, policy)
	if len(libraries) == 0 {
		return nil
	}
	_, passphrase, err := backupcustody.Load(workspace)
	if errors.Is(err, backupcustody.ErrMissing) {
		return errors.New("this server has no backup yet; the photos follow after the first one")
	}
	if err != nil {
		return err
	}
	defer backupcustody.Clear(passphrase)
	return hostdrive.CopyLibraries(ctx, workspace, store, libraries, passphrase, kopiaImage(), log)
}

func runBackupPhotosCopy(cmd *cobra.Command, background bool) error {
	if err := requireDriveAccess(); err != nil {
		return err
	}
	workspace := getWorkDir()
	if background {
		if err := startBackgroundCopy(cmd.Context(), workspace, "backup", "photos", "copy"); err != nil {
			return err
		}
	} else if _, err := hostdrive.LoadSelection(workspace); err == nil {
		if _, err := copyBackupToDrive(cmd.Context(), workspace, cmd.ErrOrStderr()); err != nil {
			return err
		}
	} else if !errors.Is(err, hostdrive.ErrNotSelected) {
		return err
	} else {
		authority, err := inspectHomeBackupAuthority(admitModernHomeBackup(cmd.Context()), workspace, specFile)
		if err != nil {
			return err
		}
		store, err := hostdrive.ServerLibraryStore(workspace)
		if err != nil {
			return err
		}
		if err := copyPhotoLibraries(cmd.Context(), workspace, authority.Policy, store, cmd.ErrOrStderr()); err != nil {
			return err
		}
	}
	return runBackupPhotosStatus(cmd)
}

func runBackupPhotosStatus(cmd *cobra.Command) error {
	workspace := getWorkDir()
	authority, err := inspectHomeBackupAuthority(admitModernHomeBackup(cmd.Context()), workspace, specFile)
	if err != nil {
		return err
	}
	result := readPhotoCopies(workspace, authority.Policy)
	if backupOutputJSON {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	writePhotoCopies(cmd.OutOrStdout(), result)
	return nil
}

func runBackupPhotosRestore(cmd *cobra.Command, target string) error {
	if err := requireDriveAccess(); err != nil {
		return err
	}
	workspace := getWorkDir()
	authority, err := inspectHomeBackupAuthority(admitModernHomeBackup(cmd.Context()), workspace, specFile)
	if err != nil {
		return err
	}
	_, passphrase, err := backupcustody.Load(workspace)
	if err != nil {
		return err
	}
	defer backupcustody.Clear(passphrase)
	result := photoRestoreResult{APIVersion: photoRestoreAPIVersion, Folder: target}
	// While a drive takes over, one library can be on it and another still on
	// the server.
	var repositories, driveIDs []string
	copies := hostdrive.LoadLibraryCopies(workspace)
	libraries := separatePhotoLibrariesOf(workspace, authority.Policy)
	for _, library := range libraries {
		switch item := copies[library.Volume]; {
		case item.Place == hostdrive.PlaceDrive && !slices.Contains(driveIDs, item.DriveID):
			driveIDs = append(driveIDs, item.DriveID)
		case item.Place == hostdrive.PlaceServer && len(repositories) == 0:
			store, err := hostdrive.ServerLibraryStore(workspace)
			if err != nil {
				return err
			}
			repositories = append(repositories, store.Repository)
		}
	}
	if len(repositories)+len(driveIDs) == 0 {
		return errors.New("there is no copy of the photos yet")
	}
	err = withPhotoDrives(cmd.Context(), driveIDs, repositories, func(repositories []string) (err error) {
		result.Restored, err = hostdrive.RestoreLibraries(cmd.Context(), repositories, libraries, passphrase, target, kopiaImage(), cmd.ErrOrStderr())
		return err
	})
	if err != nil && (len(result.Restored) == 0 || backupOutputJSON) {
		return err
	}
	if backupOutputJSON {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	for _, item := range result.Restored {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s (copy of %s)\n", item.Path, item.SnapshotAt.Local().Format("2006-01-02 15:04"))
	}
	return err // what could not be read, next to what was
}

// returnRestoredPhotos completes a restore. Photo libraries are copied on their
// own, so the application data that came back can name photos that were deleted
// since; they return from that copy. The restored data is live already, so a
// problem here is reported and never undoes the restore.
func returnRestoredPhotos(ctx context.Context, workspace string, policy localbackuppolicy.Policy, workload, anchorID string, log io.Writer) {
	libraries := slices.DeleteFunc(separatePhotoLibrariesOf(workspace, policy), func(library hostdrive.Library) bool {
		return workload != "" && library.App != workload
	})
	if len(libraries) == 0 {
		return
	}
	_, _ = fmt.Fprintln(log, "Photos deleted since the backup are being put back. With many photos this takes a while.")
	copies := hostdrive.LoadLibraryCopies(workspace)
	err := func() error {
		if err := requireDriveAccess(); err != nil {
			return err
		}
		anchor, err := backuplifecycle.LoadSnapshotAnchor(workspace, anchorID)
		if err != nil {
			return err
		}
		_, passphrase, err := backupcustody.Load(workspace)
		if err != nil {
			return err
		}
		defer backupcustody.Clear(passphrase)
		var failures error
		for _, library := range libraries {
			var driveIDs, repositories []string
			switch item := copies[library.Volume]; item.Place {
			case hostdrive.PlaceDrive:
				driveIDs = []string{item.DriveID}
			case hostdrive.PlaceServer:
				store, err := hostdrive.ServerLibraryStore(workspace)
				if err != nil {
					return err
				}
				repositories = []string{store.Repository}
			default:
				failures = errors.Join(failures, fmt.Errorf("photos in %s: there is no copy yet", library.Component))
				continue
			}
			err := withPhotoDrives(ctx, driveIDs, repositories, func(repositories []string) error {
				copiedAt, err := hostdrive.ReturnLibraryFiles(ctx, repositories[0], library, anchor.Snapshot.CreatedAt, passphrase, kopiaImage(), io.Discard)
				if err == nil {
					_, _ = fmt.Fprintf(log, "Photos in %s are complete again (copy of %s). No photo was replaced or removed.\n", library.Component, copiedAt.Local().Format("2006-01-02 15:04"))
				}
				return err
			})
			if err != nil {
				failures = errors.Join(failures, fmt.Errorf("photos in %s: %w", library.Component, err))
			}
		}
		return failures
	}()
	if err != nil {
		_, _ = fmt.Fprintf(log, "The data is restored, but photos deleted since then may be missing: %v\nWrite the copy into a folder with: stackkit backup photos restore --to <empty folder> --owner-approve\n", err)
	}
}

// withPhotoDrives mounts every named drive (or checks a selected NAS share) and
// reads all repositories at once.
func withPhotoDrives(ctx context.Context, driveIDs, repositories []string, read func([]string) error) error {
	if len(driveIDs) == 0 {
		return read(repositories)
	}
	if hostdrive.IsNASVolume(driveIDs[0]) {
		selection, err := hostdrive.LoadSelection(getWorkDir())
		if err != nil || !selection.IsNAS() || selection.UUID != driveIDs[0] {
			return fmt.Errorf("%w: photos are on the share %s", hostdrive.ErrNotAttached, driveIDs[0])
		}
		root, err := hostdrive.CheckNASBackupMount(selection)
		if err != nil {
			return err
		}
		repository, err := hostdrive.FindLibraries(root)
		if err != nil {
			return err
		}
		return withPhotoDrives(ctx, driveIDs[1:], append(slices.Clone(repositories), repository), read)
	}
	drives, err := connectedDrives(ctx)
	if err != nil {
		return err
	}
	drive, err := hostdrive.Find(drives, driveIDs[0])
	if err != nil {
		return fmt.Errorf("%w: photos are on the drive %s", hostdrive.ErrNotAttached, driveIDs[0])
	}
	return hostdrive.WithMounted(ctx, drive, true, func(root string) error {
		repository, err := hostdrive.FindLibraries(root)
		if err != nil {
			return err
		}
		return withPhotoDrives(ctx, driveIDs[1:], append(slices.Clone(repositories), repository), read)
	})
}

func readPhotoCopies(workspace string, policy localbackuppolicy.Policy) photoCopiesResult {
	result := photoCopiesResult{APIVersion: photoCopiesAPIVersion, Photos: []photoCopyStatus{}}
	copies := hostdrive.LoadLibraryCopies(workspace)
	maximumAge := scheduleMaximumCopyAge(policy.Schedule)
	selection, selectionErr := hostdrive.LoadSelection(workspace)
	for _, volume := range photoVolumesOf(workspace, policy) {
		item := photoCopyStatus{Component: volume.Component, LibraryCopy: hostdrive.LibraryCopy{App: volume.App, Volume: volume.Volume}}
		if volume.inSnapshot {
			item.State = photoCopyInSnapshot
			result.Photos = append(result.Photos, item)
			continue
		}
		if known, ok := copies[volume.Volume]; ok {
			item.LibraryCopy = known
		}
		if item.Place == hostdrive.PlaceServer && !hostdrive.HasServerCopies(workspace) {
			item.CompletedAt = time.Time{}
		}
		none := item.CompletedAt.IsZero()
		// A copy on a drive that is no longer used gets no updates.
		elsewhere := item.Place == hostdrive.PlaceDrive && (selectionErr != nil || selection.UUID != item.DriveID)
		switch {
		case item.LastError != "" && none:
			item.State = photoCopyFailed
			result.Attention = append(result.Attention, fmt.Sprintf("The photos in %s are not in the backup: %s", volume.Component, item.LastError))
		case item.LastError != "":
			item.State = photoCopyFailed
			result.Attention = append(result.Attention, fmt.Sprintf("The copy of the photos in %s is from %s and could not be updated: %s", volume.Component, item.CompletedAt.Local().Format("2006-01-02"), item.LastError))
		case none:
			item.State = photoCopyPending
			if !hostdrive.CopyRunning(workspace) {
				result.Attention = append(result.Attention, fmt.Sprintf("The photos in %s are not in the backup yet; the next backup run copies them, or run `stackkit backup photos copy`.", volume.Component))
			}
		case elsewhere:
			item.State = photoCopyOutdated
			result.Attention = append(result.Attention, fmt.Sprintf("The copy of the photos in %s from %s is on a drive that is no longer used for the backup; the next backup run makes a new one.", volume.Component, item.CompletedAt.Local().Format("2006-01-02")))
		case time.Since(item.CompletedAt) > maximumAge:
			item.State = photoCopyOutdated
			result.Attention = append(result.Attention, fmt.Sprintf("The copy of the photos in %s is from %s; the next backup run updates it%s.", volume.Component, item.CompletedAt.Local().Format("2006-01-02"), whenConnected(item.Place)))
		default:
			item.State = photoCopyCurrent
		}
		result.Photos = append(result.Photos, item)
	}
	return result
}

func whenConnected(place string) string {
	if place == hostdrive.PlaceDrive {
		return " as soon as the backup drive is connected"
	}
	return ""
}

func writePhotoCopies(out io.Writer, result photoCopiesResult) {
	for _, item := range result.Photos {
		_, _ = fmt.Fprintf(out, "Photos in %s: %s", item.Component, item.State)
		if !item.CompletedAt.IsZero() {
			place := "on this server"
			if item.Place == hostdrive.PlaceDrive {
				place = "on the backup drive"
			}
			_, _ = fmt.Fprintf(out, ", %s %s, %s", hostdrive.FormatBytes(item.Bytes), place, item.CompletedAt.Local().Format("2006-01-02 15:04"))
		}
		_, _ = fmt.Fprintln(out)
	}
	if len(result.Photos) == 0 {
		_, _ = fmt.Fprintln(out, "Photos: no photo application on this server")
	}
	for _, attention := range result.Attention {
		_, _ = fmt.Fprintf(out, "  - %s\n", attention)
	}
}

// startBackgroundCopy hands a copy to systemd, so neither a closed terminal
// nor the time limit of the backup service cuts it off.
func startBackgroundCopy(ctx context.Context, workspace string, command ...string) error {
	if err := requireDriveAccess(); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	args := append([]string{"--collect", "--quiet", "--description=StackKits backup copy",
		// With a user systemd sets HOME, which this CLI needs, as for the backup service.
		fmt.Sprintf("--property=User=%d", os.Geteuid()),
		"--property=Nice=10", "--property=IOSchedulingClass=idle", executable}, publicUpgradeCommandPrefix(workspace, specFile)...)
	output, err := exec.CommandContext(ctx, "systemd-run", append(args, command...)...).CombinedOutput() // #nosec G204 -- this CLI's own path and workspace; no shell.
	if err != nil {
		return fmt.Errorf("start the copy in the background: %s: %w", strings.TrimSpace(string(output)), err)
	}
	return nil
}

// followBackupWithCopies runs after every backup run. The snapshot is already
// complete, so a problem with a copy is reported and shown by the status, and
// never turns the backup into a failure.
func followBackupWithCopies(cmd *cobra.Command) {
	workspace := getWorkDir()
	if drives, err := connectedDrives(cmd.Context()); err == nil {
		if err := hostdrive.ReconnectMedia(cmd.Context(), drives); err != nil {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "media drive not opened: %v\n", err)
		}
	}
	selection, err := hostdrive.LoadSelection(workspace)
	switch {
	case errors.Is(err, hostdrive.ErrNotSelected):
		authority, authorityErr := inspectHomeBackupAuthority(admitModernHomeBackup(cmd.Context()), workspace, specFile)
		if authorityErr == nil && len(separatePhotoLibrariesOf(workspace, authority.Policy)) == 0 {
			return
		}
		if err = authorityErr; err == nil {
			err = startBackgroundCopy(cmd.Context(), workspace, "backup", "photos", "copy")
		}
	case err == nil && !selection.Attached():
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "backup copy skipped: %s is not connected\n", selection.Name)
		// Once the drive is back, the status must not call its older copy current.
		err = hostdrive.SkipCopy(workspace)
	case err == nil:
		err = startBackgroundDriveCopy(cmd.Context(), workspace)
	}
	if err != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "backup copy not started: %v\n", err)
	}
}
