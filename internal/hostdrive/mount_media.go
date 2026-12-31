package hostdrive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func mountAt(point string) (mount, bool) {
	mounted, err := mountedFilesystems()
	if err != nil {
		return mount{}, false
	}
	mounts := parseMountInfo(mounted)
	at := slices.IndexFunc(mounts, func(m mount) bool { return m.point == point })
	if at < 0 {
		return mount{}, false
	}
	return mounts[at], true
}

func stillReadOnly(point string) bool {
	at, mounted := mountAt(point)
	return !mounted || at.readOnly
}

// finishMount waits for the helper of the drive, which makes an NTFS drive
// writable, or read-only when a sleeping Windows holds it. It fails when the
// drive can only be read, and when it should be but an application writes to it.
// A library that is only read must be mounted read-only, or it is not used.
func finishMount(ctx context.Context, drive Drive, point string, readOnly bool) error {
	_, _ = run(ctx, "systemctl", "start", readersUnit(drive.UUID))
	if readOnly {
		if at, mounted := mountAt(point); !mounted || !at.readOnly {
			return fmt.Errorf("%s is not mounted read-only, so it is not used as a library", drive.Name)
		}
		return nil
	}
	if drive.FSType != "ntfs" {
		return nil
	}
	if err := refuseSleepingWindows(drive, point); err != nil {
		return err
	}
	if stillReadOnly(point) {
		return fmt.Errorf("%s: %w", drive.Name, errWindowsUnfinished)
	}
	return nil
}

// ReconnectMedia opens every media drive that was plugged in after the server
// had started without it, and sets up what a drive in use still lacks from an
// earlier release.
func ReconnectMedia(ctx context.Context, drives []Drive) error {
	media, err := MediaDrives(drives)
	if err != nil {
		return err
	}
	var failures error
	for _, item := range media {
		_, missing := os.Stat(filepath.Join(unitDirectory, readersUnit(item.DriveID)))
		if drive, err := Find(drives, item.DriveID); err == nil && (!item.Connected || missing != nil) {
			_, err := MountForMedia(ctx, drive)
			failures = errors.Join(failures, err)
		}
	}
	return failures
}

// MediaDrive is a drive kept for media, connected or not.
type MediaDrive struct {
	DriveID   string `json:"driveId"`
	MediaRoot string `json:"mediaRoot"`
	// Connected is whether the applications can read it. An attached drive that
	// is not connected was plugged in after a start without it.
	Connected bool `json:"connected"`
	// ReadOnly is a library nothing on this server may change.
	ReadOnly bool `json:"readOnly,omitempty"`
}

// MediaDrives returns every drive MountForMedia keeps mounted.
func MediaDrives(drives []Drive) ([]MediaDrive, error) {
	table, err := os.ReadFile(fstabPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var media []MediaDrive
	for line := range strings.Lines(string(table)) {
		fields := strings.Fields(line)
		if len(fields) < 2 || path.Dir(fields[1]) != mediaMountRoot {
			continue
		}
		uuid, ok := strings.CutPrefix(fields[0], "UUID=")
		if !ok {
			continue
		}
		media = append(media, MediaDrive{DriveID: uuid, MediaRoot: fields[1], ReadOnly: keptReadOnly(line, uuid), Connected: slices.ContainsFunc(drives, func(d Drive) bool {
			return d.UUID == uuid && d.MountPoint != ""
		})})
	}
	return media, nil
}

// ReleaseMedia unmounts a drive MountForMedia mounted and drops its fstab
// entry. Its files stay on it.
func ReleaseMedia(ctx context.Context, uuid string) error {
	table, err := os.ReadFile(fstabPath)
	if err != nil {
		return err
	}
	point := path.Join(mediaMountRoot, strings.ToLower(uuid))
	if fstabMountPoint(string(table), uuid) != point {
		return errors.New("this drive is not in use for media")
	}
	// A container holds the drive in a view of its own, which unmounting here
	// would not notice. One that uses a folder above it, such as a file manager
	// or a monitor, lets go of it when it restarts.
	reading, above, err := containersReading(ctx, point)
	if err != nil {
		return err
	}
	if len(reading) != 0 {
		return fmt.Errorf("the drive is still in use by %s; let it read from another folder first", strings.Join(reading, ", "))
	}
	if _, err := os.Stat("/dev/disk/by-uuid/" + uuid); err != nil {
		above = nil // an unplugged drive is not held by anything
	}
	unit, err := mountUnit(ctx, point)
	if err != nil {
		return err
	}
	if _, err := run(ctx, "systemctl", "stop", unit); err != nil {
		_, _ = run(ctx, "systemctl", "reset-failed", unit)
		return fmt.Errorf("the drive is still in use; stop the application that plays from it first: %w", err)
	}
	// From here on an interrupt must not leave files behind. The helper goes
	// before the fstab entry, so that a release that was cut off can be repeated.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if err := removeReaders(cleanup, uuid, point); err != nil {
		return err
	}
	if err := dropEntry(uuid, point); err != nil {
		return err
	}
	forgetMount(cleanup, point)
	if len(above) != 0 {
		restart, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
		defer cancel()
		if _, err := run(restart, "docker", append([]string{"restart"}, above...)...); err != nil {
			return fmt.Errorf("the drive is no longer in use for media, but restart %s before you unplug it: %w", strings.Join(above, ", "), err)
		}
	}
	return nil
}

// forgetMount clears what an fstab entry left behind after it was removed.
func forgetMount(ctx context.Context, point string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if unit, err := mountUnit(ctx, point); err == nil {
		_, _ = run(ctx, "systemctl", "reset-failed", unit)
	}
	_, _ = run(ctx, "systemctl", "daemon-reload")
	_, _ = run(ctx, "chattr", "-i", point) // the helper of the drive locked it
	_ = os.Remove(point)                   // removes only the empty mount point
}

// dropEntry removes the fstab entry of a media drive and nothing else.
func dropEntry(uuid, point string) error {
	table, err := os.ReadFile(fstabPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	kept := withoutEntry(string(table), uuid, point)
	if kept == string(table) {
		return nil
	}
	return replaceFile(fstabPath, []byte(kept), 0o644)
}

func withoutEntry(table, uuid, point string) string {
	var kept strings.Builder
	for line := range strings.Lines(table) {
		if fields := strings.Fields(line); len(fields) > 1 && fields[0] == "UUID="+uuid && fields[1] == point {
			continue
		}
		kept.WriteString(line)
	}
	return kept.String()
}

// readOnlyLibraryOption marks the fstab entry of a library that is only read.
// mount ignores options that start with x-, so it only tells this package and
// the helper of the drive to leave the drive read-only.
const readOnlyLibraryOption = "x-kombify.readonly"

// keptReadOnly reports whether the media entry of the drive is a library that
// is only read.
func keptReadOnly(table, uuid string) bool {
	for line := range strings.Lines(table) {
		fields := strings.Fields(line)
		if len(fields) > 3 && fields[0] == "UUID="+uuid && path.Dir(fields[1]) == mediaMountRoot &&
			slices.Contains(strings.Split(fields[3], ","), readOnlyLibraryOption) {
			return true
		}
	}
	return false
}

func fstabMountPoint(table, uuid string) string {
	for _, line := range strings.Split(table, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && fields[0] == "UUID="+uuid && path.IsAbs(fields[1]) {
			return fields[1]
		}
	}
	return ""
}

func replaceFile(target string, content []byte, mode os.FileMode) error {
	temporary, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+"-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temporary.Name()) }()
	_, err = temporary.Write(content)
	err = errors.Join(err, temporary.Chmod(mode), temporary.Sync(), temporary.Close())
	if err != nil {
		return err
	}
	return os.Rename(temporary.Name(), target)
}
