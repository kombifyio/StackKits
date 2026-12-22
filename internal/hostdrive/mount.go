package hostdrive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// privateMountRoot holds a drive only while a copy is written or read.
	privateMountRoot = "/run/stackkit/drives"
	// mediaMountRoot holds drives that stay mounted for media applications.
	mediaMountRoot = "/srv/kombify/drives"
	fstabPath      = "/etc/fstab"
	backupLabel    = "kombify-backup"
	mediaLabel     = "kombify-media"
)

var (
	safeUUID       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{3,63}$`)
	safeDevicePath = regexp.MustCompile(`^/dev/[A-Za-z0-9][A-Za-z0-9/_-]*$`)
)

func run(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput() // #nosec G204 -- fixed system tools with validated device, UUID and package-owned paths; no shell.
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text != "" {
			return text, fmt.Errorf("%s: %s: %w", name, text, err)
		}
		return text, fmt.Errorf("%s: %w", name, err)
	}
	return text, nil
}

// Prepare puts one new filesystem on a blank disk and returns the drive as it
// is afterwards. A drive with any filesystem, partition table or other known
// signature is refused: this package never replaces data. lsblk may answer from
// a stale udev database, so the disk itself is probed again right before.
func Prepare(ctx context.Context, drive Drive, forMedia bool) (Drive, error) {
	if drive.State != StateBlank || !safeDevicePath.MatchString(drive.Path) {
		return Drive{}, fmt.Errorf("%s is not an empty drive, so it is not formatted", drive.Name)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	probe, err := exec.CommandContext(ctx, "blkid", "--probe", drive.Path).Output() // #nosec G204 -- validated device path.
	var exit *exec.ExitError
	if err == nil || !errors.As(err, &exit) || exit.ExitCode() != 2 || len(strings.TrimSpace(string(probe))) != 0 {
		return Drive{}, fmt.Errorf("%s could not be confirmed as empty, so it is not formatted", drive.Name)
	}
	label := backupLabel
	if forMedia {
		label = mediaLabel
	}
	if _, err := run(ctx, "mkfs.ext4", "-q", "-m", "0", "-L", label, drive.Path); err != nil {
		return Drive{}, fmt.Errorf("prepare %s: %w", drive.Name, err)
	}
	// The next step finds the drive through udev, which learns of the new
	// filesystem a moment later.
	_, _ = run(ctx, "udevadm", "settle", "--timeout=10")
	uuid, err := run(ctx, "blkid", "--probe", "-s", "UUID", "-o", "value", drive.Path)
	if err != nil || !safeUUID.MatchString(uuid) {
		return Drive{}, fmt.Errorf("%s was formatted but its identifier could not be read; unplug it, plug it in again and repeat", drive.Name)
	}
	drive.ID, drive.UUID, drive.FSType, drive.Label, drive.State, drive.Reason = uuid, uuid, "ext4", label, StateReady, ""
	return drive, nil
}

// WithMounted calls use with the folder of the drive. A drive the host already
// mounted is used where it is and stays mounted; any other is mounted where
// only root can reach it and unmounted afterwards, so it can be unplugged.
// Reading also works from a write-protected drive.
func WithMounted(ctx context.Context, drive Drive, readOnly bool, use func(root string) error) (returnErr error) {
	if drive.State != StateReady && !(readOnly && drive.readable) {
		return fmt.Errorf("%s cannot be used: %s", drive.Name, drive.Reason)
	}
	if drive.MountPoint != "" {
		return use(drive.MountPoint)
	}
	if !safeUUID.MatchString(drive.UUID) || !safeDevicePath.MatchString(drive.Path) {
		return fmt.Errorf("%s has no usable identifier", drive.Name)
	}
	if err := os.MkdirAll(privateMountRoot, 0o700); err != nil {
		return err
	}
	point, err := os.MkdirTemp(privateMountRoot, "mount-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(point) }() // removes only the empty mount point
	options := "nosuid,nodev,noexec,noatime"
	if readOnly {
		options += ",ro"
	}
	if err := mountDevice(ctx, drive, point, options, "0077"); err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		if _, err := run(cleanup, "umount", point); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("release %s: %w", drive.Name, err))
		}
	}()
	return use(point)
}

func mountDevice(ctx context.Context, drive Drive, point, options, umask string) error {
	driver, ok := supportedFilesystems[drive.FSType]
	if !ok {
		return fmt.Errorf("filesystem %s is not supported", drive.FSType)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if _, err := run(ctx, "mount", "-t", driver, "-o", options+ownershipOptions(drive.FSType, umask), drive.Path, point); err != nil {
		return fmt.Errorf("open %s: %w", drive.Name, err)
	}
	return nil
}

// ownershipOptions gives filesystems without Unix permissions a fixed mode.
func ownershipOptions(fsType, umask string) string {
	switch fsType {
	case "exfat", "vfat", "ntfs":
		return ",umask=" + umask
	default:
		return ""
	}
}

// MountForMedia keeps the drive mounted across reboots and returns the folder
// applications read media from. Existing files are left as they are. A missing
// drive never stops the server from booting (nofail).
func MountForMedia(ctx context.Context, drive Drive) (string, error) {
	if drive.State != StateReady {
		return "", fmt.Errorf("%s cannot be used: %s", drive.Name, drive.Reason)
	}
	if !safeUUID.MatchString(drive.UUID) || !safeDevicePath.MatchString(drive.Path) {
		return "", fmt.Errorf("%s has no usable identifier", drive.Name)
	}
	table, err := os.ReadFile(fstabPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if entry := fstabMountPoint(string(table), drive.UUID); entry != "" {
		if drive.MountPoint != "" {
			return drive.MountPoint, nil
		}
		if err := mountEntry(ctx, entry); err != nil {
			return "", fmt.Errorf("open %s: %w", drive.Name, err)
		}
		return entry, restartReaders(ctx, entry)
	}
	if drive.MountPoint != "" {
		return "", fmt.Errorf("%s is already mounted at %s by something else on this server; eject it there first", drive.Name, drive.MountPoint)
	}
	point := path.Join(mediaMountRoot, strings.ToLower(drive.UUID))
	if err := os.MkdirAll(point, 0o755); err != nil { // #nosec G301 -- media applications read through this folder.
		return "", err
	}
	options := "nosuid,nodev,noatime"
	// Docker waits for the drive: an application started before a slow USB drive
	// is ready would see an empty folder until its next start.
	line := fmt.Sprintf("UUID=%s %s %s %s%s,nofail,x-systemd.device-timeout=10s,x-systemd.before=docker.service 0 0\n",
		drive.UUID, point, supportedFilesystems[drive.FSType], options, ownershipOptions(drive.FSType, "0022"))
	content := string(table)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	if err := replaceFile(fstabPath, []byte(content+line), 0o644); err != nil {
		return "", fmt.Errorf("keep %s mounted after a restart: %w", drive.Name, err)
	}
	if err := mountEntry(ctx, point); err != nil {
		restored := replaceFile(fstabPath, table, 0o644)
		forgetMount(ctx, point)
		return "", errors.Join(fmt.Errorf("open %s: %w", drive.Name, err), restored)
	}
	return point, nil
}

// mountEntry lets systemd mount an fstab entry. This command can run inside a
// service that has its own view of the mounts, as under the Homelab's agent;
// a drive mounted from there would stay invisible to Docker.
func mountEntry(ctx context.Context, point string) error {
	if _, err := run(ctx, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	unit, err := mountUnit(ctx, point)
	if err != nil {
		return err
	}
	_, err = run(ctx, "systemctl", "start", unit)
	return err
}

// containersReading names the running containers that use the folder, one in it
// or one above it, also through a link.
func containersReading(ctx context.Context, point string) ([]string, error) {
	out, err := run(ctx, "docker", "ps", "--quiet")
	if errors.Is(err, exec.ErrNotFound) {
		return nil, nil
	}
	ids := strings.Fields(out)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	out, err = run(ctx, "docker", append([]string{"inspect", "--format", "{{.Name}}{{range .Mounts}}\t{{.Source}}{{end}}"}, ids...)...)
	if err != nil {
		return nil, err
	}
	resolve := func(folder string) string {
		if resolved, err := filepath.EvalSymlinks(folder); err == nil {
			return resolved
		}
		return folder
	}
	point = resolve(point)
	var names []string
	for line := range strings.Lines(out) {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		if slices.ContainsFunc(fields[1:], func(source string) bool {
			source = resolve(source)
			return strings.HasPrefix(source+"/", point+"/") || strings.HasPrefix(point+"/", source+"/")
		}) {
			names = append(names, strings.TrimPrefix(fields[0], "/"))
		}
	}
	return names, nil
}

// restartReaders lets applications that started without the drive see it: a
// container keeps the folder as it was when it started.
func restartReaders(ctx context.Context, point string) error {
	names, err := containersReading(ctx, point)
	if err != nil || len(names) == 0 {
		return err
	}
	if _, err := run(ctx, "docker", append([]string{"restart"}, names...)...); err != nil {
		return fmt.Errorf("the drive is connected again, but the applications that use it did not restart: %w", err)
	}
	return nil
}

// ReconnectMedia opens every media drive that was plugged in after the server
// had started without it.
func ReconnectMedia(ctx context.Context, drives []Drive) error {
	media, err := MediaDrives(drives)
	if err != nil {
		return err
	}
	var failures error
	for _, item := range media {
		if drive, err := Find(drives, item.DriveID); !item.Connected && err == nil {
			_, err := MountForMedia(ctx, drive)
			failures = errors.Join(failures, err)
		}
	}
	return failures
}

func mountUnit(ctx context.Context, point string) (string, error) {
	return run(ctx, "systemd-escape", "--path", "--suffix=mount", point)
}

// MediaDrive is a drive kept for media, connected or not.
type MediaDrive struct {
	DriveID   string `json:"driveId"`
	MediaRoot string `json:"mediaRoot"`
	// Connected is whether the applications can read it. An attached drive that
	// is not connected was plugged in after a start without it.
	Connected bool `json:"connected"`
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
		media = append(media, MediaDrive{DriveID: uuid, MediaRoot: fields[1], Connected: slices.ContainsFunc(drives, func(d Drive) bool {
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
	// would not notice.
	names, err := containersReading(ctx, point)
	if err != nil {
		return err
	}
	if len(names) != 0 {
		return fmt.Errorf("the drive is still in use by %s; let it read from another folder first", strings.Join(names, ", "))
	}
	unit, err := mountUnit(ctx, point)
	if err != nil {
		return err
	}
	if _, err := run(ctx, "systemctl", "stop", unit); err != nil {
		_, _ = run(ctx, "systemctl", "reset-failed", unit)
		return fmt.Errorf("the drive is still in use; stop the application that plays from it first: %w", err)
	}
	var kept []string
	for _, line := range strings.SplitAfter(string(table), "\n") {
		if fields := strings.Fields(line); len(fields) > 1 && fields[0] == "UUID="+uuid && fields[1] == point {
			continue
		}
		kept = append(kept, line)
	}
	if err := replaceFile(fstabPath, []byte(strings.Join(kept, "")), 0o644); err != nil {
		return err
	}
	forgetMount(ctx, point)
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
	_ = os.Remove(point) // removes only the empty mount point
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
