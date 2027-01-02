package hostdrive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// privateMountRoot holds a drive only while a copy is written or read.
	privateMountRoot = "/run/stackkit/drives"
	// privateMountPrefix is followed by the process that uses the drive.
	privateMountPrefix = "mount-"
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

// Prepare is PrepareBlank for the drive as it was listed: what the listing
// showed is what the owner confirmed. Progress of the read goes to the error
// output, so the result on the standard output stays what it was.
func Prepare(ctx context.Context, drive Drive, forMedia bool) (Drive, error) {
	if drive.State != StateBlank || !safeDevicePath.MatchString(drive.Path) {
		return Drive{}, fmt.Errorf("%s is not an empty drive, so it is not formatted", drive.Name)
	}
	return PrepareBlank(ctx, drive.Confirmation(), PrepareOptions{ForMedia: forMedia, Progress: reportTo(os.Stderr, drive.Name)})
}

// probeEmpty asks the disk itself for a filesystem, partition table or other
// signature.
func probeEmpty(ctx context.Context, drive Drive) error {
	probe, err := exec.CommandContext(ctx, "blkid", "--probe", drive.Path).Output() // #nosec G204 -- validated device path.
	var exit *exec.ExitError
	if err == nil || !errors.As(err, &exit) || exit.ExitCode() != 2 || len(strings.TrimSpace(string(probe))) != 0 {
		return fmt.Errorf("%s could not be confirmed as empty, so it is not formatted", drive.Name)
	}
	return nil
}

// disk tells one attached disk from the next one under the same device name.
type disk struct {
	sequence, serial string
	size             int64
}

// identifyDisk reads what the kernel knows about the disk behind device: the
// number it gives each disk that appears, or on kernels without it the serial
// number, and the size.
func identifyDisk(device string) (disk, error) {
	resolved, err := filepath.EvalSymlinks(device)
	if err != nil {
		return disk{}, err
	}
	folder := path.Join("/sys/class/block", filepath.Base(resolved))
	read := func(name string) string {
		content, err := os.ReadFile(path.Join(folder, name)) // #nosec G304 -- kernel attributes of a validated device.
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(content))
	}
	sectors, err := strconv.ParseInt(read("size"), 10, 64)
	if err != nil {
		return disk{}, fmt.Errorf("read the size of %s: %w", device, err)
	}
	found := disk{sequence: read("diskseq"), size: sectors * 512}
	if found.sequence == "" {
		found.serial = read("serial") + read("device/serial") + read("device/wwid") + read("device/vpd_pg80")
	}
	return found, nil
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
		if !readOnly {
			if err := refuseSleepingWindows(drive, drive.MountPoint); err != nil {
				return err
			}
			if err := checkMountedFAT(ctx, drive.MountPoint); err != nil {
				return fmt.Errorf("%s: %w", drive.Name, err)
			}
		}
		return use(drive.MountPoint)
	}
	if !safeUUID.MatchString(drive.UUID) || !safeDevicePath.MatchString(drive.Path) {
		return fmt.Errorf("%s has no usable identifier", drive.Name)
	}
	if err := os.MkdirAll(privateMountRoot, 0o700); err != nil {
		return err
	}
	point, err := os.MkdirTemp(privateMountRoot, fmt.Sprintf("%s%d-", privateMountPrefix, os.Getpid()))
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
		if err := unmount(ctx, point); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("release %s: %w", drive.Name, err))
		}
	}()
	return use(point)
}

// unmount also runs after an interrupt: a drive left mounted could not be
// unplugged.
func unmount(ctx context.Context, point string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	_, err := runAtServer(ctx, "umount", point)
	return err
}

// serverMounts are the mounts the server and its Docker see.
const serverMounts = "/proc/1/ns/mnt"

// runAtServer runs mount and umount where the server and its Docker see the
// result. A service such as the Homelab's executor has mounts of its own
// (systemd's PrivateTmp and ProtectKernelModules): what it mounted there stayed
// unknown to Docker, which then found no folder to give to Kopia.
func runAtServer(ctx context.Context, name string, args ...string) (string, error) {
	own, ownErr := os.Readlink("/proc/self/ns/mnt")
	server, serverErr := os.Readlink(serverMounts)
	if ownErr != nil || serverErr != nil || own == server {
		return run(ctx, name, args...)
	}
	return run(ctx, "nsenter", append([]string{"--mount=" + serverMounts, "--", name}, args...)...)
}

// attach mounts a drive where the server and its Docker see it and checks that
// this command sees it too: systemd shows its services what the server mounts.
func attach(ctx context.Context, driver, options, device, point string) error {
	if _, err := runAtServer(ctx, "mount", "-t", driver, "-o", options, device, point); err != nil {
		return err
	}
	own, err := os.ReadFile("/proc/self/mountinfo")
	if err == nil && !slices.ContainsFunc(parseMountInfo(string(own)), func(m mount) bool { return m.point == point }) {
		err = errors.New("the server mounted the drive, but the service this command runs in is not shown it")
	}
	if err != nil {
		// Without this check the empty folder below would pass for the drive.
		return errors.Join(err, unmount(ctx, point))
	}
	return nil
}

// releaseAbandoned unmounts drives whose command was killed before it could.
// The mount belongs to the server, so it does not end with the command, and a
// drive left mounted could neither be unplugged nor, when it was only read,
// written again.
func releaseAbandoned(ctx context.Context, mounts []mount) (released bool) {
	for _, mounted := range mounts {
		name, private := strings.CutPrefix(mounted.point, privateMountRoot+"/"+privateMountPrefix)
		owner, _, named := strings.Cut(name, "-")
		if process, err := strconv.Atoi(owner); !private || !named || err != nil || process <= 0 {
			continue
		}
		if _, err := os.Stat("/proc/" + owner); !errors.Is(err, os.ErrNotExist) {
			continue // its command still runs
		}
		if unmount(ctx, mounted.point) == nil {
			_ = os.Remove(mounted.point) // removes only the empty mount point
			released = true
		}
	}
	return released
}

func mountDevice(ctx context.Context, drive Drive, point, options, umask string) error {
	driver, ok := supportedFilesystems[drive.FSType]
	if !ok {
		return fmt.Errorf("filesystem %s is not supported", drive.FSType)
	}
	writing := !slices.Contains(strings.Split(options, ","), "ro")
	// Also for reading: a restore starts on a new server that never had a drive.
	if err := ensureDriver(ctx, drive); err != nil {
		return err
	}
	if drive.FSType == "vfat" && writing {
		// Reads every folder of the drive, so it has no time limit of its own.
		if err := repairOrRefuseFAT(ctx, drive, point); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if drive.FSType == "ntfs" && writing {
		if err := refuseHibernated(ctx, drive, point); err != nil {
			return err
		}
	}
	if err := attach(ctx, driver, options+ownershipOptions(drive.FSType, umask), drive.Path, point); err != nil {
		// A volume Windows did not close can only be read.
		if drive.FSType == "ntfs" && writing {
			if attach(ctx, driver, options+",ro", drive.Path, point) == nil {
				_ = unmount(ctx, point)
				return fmt.Errorf("%s: %w", drive.Name, errWindowsUnfinished)
			}
		}
		return fmt.Errorf("open %s: %w", drive.Name, err)
	}
	return nil
}

var errWindowsUnfinished = errors.New("this drive was not closed properly, so nothing is written to it; plug it into a Windows computer, let Windows check it, shut Windows down fully or eject the drive there, then repeat")

// refuseHibernated looks, without writing, for a Windows that was put to sleep
// with this volume open. Writing to it would damage it at the next start.
func refuseHibernated(ctx context.Context, drive Drive, point string) error {
	if err := attach(ctx, supportedFilesystems[drive.FSType], "ro,nosuid,nodev,noexec", drive.Path, point); err != nil {
		return fmt.Errorf("open %s: %w", drive.Name, err)
	}
	err := refuseSleepingWindows(drive, point)
	if closeErr := unmount(ctx, point); closeErr != nil {
		return errors.Join(err, fmt.Errorf("release %s: %w", drive.Name, closeErr))
	}
	return err
}

// refuseSleepingWindows is that look into a drive that is mounted.
func refuseSleepingWindows(drive Drive, point string) error {
	if drive.FSType != "ntfs" {
		return nil
	}
	hibernated := false
	entries, err := os.ReadDir(point)
	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), "hiberfil.sys") {
			// One that cannot be read may hold a sleeping Windows. "wake" marks
			// one that has resumed.
			header, readErr := readHeader(filepath.Join(point, entry.Name()), entry.Type())
			hibernated = hibernated || readErr != nil || strings.EqualFold(header, "hibr")
		}
	}
	if err != nil {
		return fmt.Errorf("open %s: %w", drive.Name, err)
	}
	if hibernated {
		return fmt.Errorf("%s: %w", drive.Name, errWindowsUnfinished)
	}
	return nil
}

// readHeader returns the first four bytes of a regular file, or fewer when it
// is shorter.
func readHeader(name string, kind os.FileMode) (string, error) {
	if !kind.IsRegular() {
		return "", errors.New("not a file")
	}
	file, err := os.Open(name) // #nosec G304 -- a name the mounted drive just listed; regular files only.
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	header := make([]byte, 4)
	read, err := io.ReadFull(file, header)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		err = nil
	}
	return string(header[:read]), err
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
// drive never stops the server from booting (nofail). A drive that is kept as
// a read-only library stays one until it is released.
func MountForMedia(ctx context.Context, drive Drive) (string, error) {
	return mountForMedia(ctx, drive, false)
}

// MountLibraryReadOnly keeps a drive with an existing library, such as films,
// mounted so that nothing on this server can change it: the filesystem itself
// is mounted read-only, no repair runs on it and no helper makes it writable.
// A write-protected drive is as good as any other.
func MountLibraryReadOnly(ctx context.Context, drive Drive) (string, error) {
	return mountForMedia(ctx, drive, true)
}

func mountForMedia(ctx context.Context, drive Drive, readOnly bool) (string, error) {
	table, err := os.ReadFile(fstabPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	readOnly = readOnly || keptReadOnly(string(table), drive.UUID)
	if drive.State != StateReady && !drive.NotClosed() && !(readOnly && drive.readable) {
		return "", fmt.Errorf("%s cannot be used: %s", drive.Name, drive.Reason)
	}
	if !safeUUID.MatchString(drive.UUID) || !safeDevicePath.MatchString(drive.Path) {
		return "", fmt.Errorf("%s has no usable identifier", drive.Name)
	}
	// Installs a missing driver and refuses a volume Windows left open before
	// anything is set up; a drive that is mounted already is left alone. A
	// library that is only read is opened for reading, so nothing repairs it.
	if drive.MountPoint == "" && (drive.FSType == "ntfs" || drive.FSType == "exfat" || drive.FSType == "vfat") {
		if err := WithMounted(ctx, drive, readOnly, func(string) error { return nil }); err != nil {
			return "", err
		}
	}
	if entry := fstabMountPoint(string(table), drive.UUID); entry != "" {
		if entry == path.Join(mediaMountRoot, strings.ToLower(drive.UUID)) {
			if err := keepMediaEntry(ctx, drive, entry, table, readOnly); err != nil {
				return "", err
			}
		}
		if drive.MountPoint != "" {
			if err := finishMount(ctx, drive, drive.MountPoint, readOnly); err != nil {
				return "", err
			}
			if !drive.NotClosed() || readOnly {
				return drive.MountPoint, nil
			}
			// A running container keeps the drive as it was: read-only.
			return drive.MountPoint, restartReaders(ctx, drive.MountPoint)
		}
		if err := mountEntry(ctx, entry); err != nil {
			return "", fmt.Errorf("open %s: %w", drive.Name, err)
		}
		if err := finishMount(ctx, drive, entry, readOnly); err != nil {
			return "", err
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
	// Nothing may land in the folder below the drive: without the drive it is
	// closed to everyone and cannot be written, so a write fails instead of
	// filling the disk of the server.
	if _, mounted := mountAt(point); !mounted {
		_ = os.Chmod(point, 0) // #nosec G302 -- deliberately closed; the mounted drive brings its own mode.
	}
	_, _ = run(ctx, "chattr", "+i", point) // as the helper does after each mount
	err = keepMediaEntry(ctx, drive, point, table, readOnly)
	if err == nil {
		if err = mountEntry(ctx, point); err != nil {
			err = fmt.Errorf("open %s: %w", drive.Name, err)
		} else if err = finishMount(ctx, drive, point, readOnly); err == nil {
			return point, nil
		}
	}
	undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	_, _ = run(undo, "systemctl", "stop", readersUnit(drive.UUID)) // may still use the drive
	if unit, unitErr := mountUnit(undo, point); unitErr == nil {
		_, _ = run(undo, "systemctl", "stop", unit)
	}
	if _, mounted := mountAt(point); mounted {
		// An application was faster. Everything stays, so that it can be released.
		return "", fmt.Errorf("%w; the drive is in use already, release it with `stackkit drive stop %s --for media --owner-approve`", err, drive.UUID)
	}
	removed := removeReaders(undo, drive.UUID, point)
	restored := dropEntry(drive.UUID, point)
	forgetMount(undo, point)
	return "", errors.Join(err, restored, removed)
}

// containersReading names the running containers that use the folder or one in
// it, and those that only use one above it, also through a link.
func containersReading(ctx context.Context, point string) (reading, above []string, _ error) {
	return containersUsing(ctx, point, false)
}

// containersUsing names the containers that mount point (or a path below it)
// and those that mount an ancestor. When includeStopped is true it inspects
// exited/restarting containers too so a writer that stopped on an outage before
// the guard ran is still fenced and resumed.
func containersUsing(ctx context.Context, point string, includeStopped bool) (reading, above []string, _ error) {
	args := []string{"ps", "--quiet"}
	if includeStopped {
		args = append(args, "--all")
	}
	out, err := run(ctx, "docker", args...)
	if errors.Is(err, exec.ErrNotFound) {
		return nil, nil, nil
	}
	ids := strings.Fields(out)
	// A Docker that is not running has no containers that read anything, unless
	// it was set to leave them running.
	if err != nil && (strings.Contains(out, "Cannot connect to the Docker daemon") || strings.Contains(out, "failed to connect to the docker API")) {
		if _, running := run(ctx, "pgrep", "-x", "containerd-shim"); running == nil {
			return nil, nil, errors.New("Docker does not answer, but applications are still running; start Docker and repeat")
		}
		return nil, nil, nil
	}
	if err != nil || len(ids) == 0 {
		return nil, nil, err
	}
	out, err = run(ctx, "docker", append([]string{"inspect", "--format", "{{.Name}}{{range .Mounts}}\t{{.Source}}{{end}}"}, ids...)...)
	if err != nil {
		return nil, nil, err
	}
	resolve := func(folder string) string {
		if resolved, err := filepath.EvalSymlinks(folder); err == nil {
			return resolved
		}
		return folder
	}
	point = resolve(point)
	for line := range strings.Lines(out) {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		name, sources := strings.TrimPrefix(fields[0], "/"), fields[1:]
		for i := range sources {
			sources[i] = resolve(sources[i])
		}
		switch {
		case slices.ContainsFunc(sources, func(source string) bool { return strings.HasPrefix(source+"/", point+"/") }):
			reading = append(reading, name)
		case slices.ContainsFunc(sources, func(source string) bool {
			return path.IsAbs(source) && strings.HasPrefix(point+"/", strings.TrimSuffix(source, "/")+"/")
		}):
			above = append(above, name)
		}
	}
	return reading, above, nil
}

// restartReaders lets applications that started without the drive see it: a
// container keeps the folder as it was when it started.
func restartReaders(ctx context.Context, point string) error {
	reading, above, err := containersReading(ctx, point)
	if err != nil || len(reading)+len(above) == 0 {
		return err
	}
	if _, err := run(ctx, "docker", slices.Concat([]string{"restart"}, reading, above)...); err != nil {
		return fmt.Errorf("the drive is connected again, but the applications that use it did not restart: %w", err)
	}
	return nil
}
