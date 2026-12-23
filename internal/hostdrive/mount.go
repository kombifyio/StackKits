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
	// A device name is given to the next disk that is plugged in, so the kernel
	// is asked which disk this is before and after the checks.
	checked, err := identifyDisk(drive.Path)
	if err != nil || checked.size != drive.SizeBytes {
		return Drive{}, fmt.Errorf("%s changed since it was listed, so it is not formatted", drive.Name)
	}
	if err := probeEmpty(ctx, drive); err != nil {
		return Drive{}, err
	}
	if empty, err := holdsOnlyZeros(drive.Path, checked.size); err != nil || !empty {
		return Drive{}, fmt.Errorf("%s %s", drive.Name, reasonNotEmpty)
	}
	if err := probeEmpty(ctx, drive); err != nil {
		return Drive{}, err
	}
	if now, err := identifyDisk(drive.Path); err != nil || now != checked {
		return Drive{}, fmt.Errorf("%s was replaced while it was checked, so it is not formatted", drive.Name)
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
// drive never stops the server from booting (nofail).
func MountForMedia(ctx context.Context, drive Drive) (string, error) {
	if drive.State != StateReady && !drive.NotClosed() {
		return "", fmt.Errorf("%s cannot be used: %s", drive.Name, drive.Reason)
	}
	if !safeUUID.MatchString(drive.UUID) || !safeDevicePath.MatchString(drive.Path) {
		return "", fmt.Errorf("%s has no usable identifier", drive.Name)
	}
	// Installs a missing driver and refuses a volume Windows left open before
	// anything is set up; a drive that is mounted already is left alone.
	if drive.MountPoint == "" && (drive.FSType == "ntfs" || drive.FSType == "exfat" || drive.FSType == "vfat") {
		if err := WithMounted(ctx, drive, false, func(string) error { return nil }); err != nil {
			return "", err
		}
	}
	table, err := os.ReadFile(fstabPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if entry := fstabMountPoint(string(table), drive.UUID); entry != "" {
		if entry == path.Join(mediaMountRoot, strings.ToLower(drive.UUID)) {
			if err := keepMediaEntry(ctx, drive, entry, table); err != nil {
				return "", err
			}
		}
		if drive.MountPoint != "" {
			if err := finishMount(ctx, drive, drive.MountPoint); err != nil {
				return "", err
			}
			if !drive.NotClosed() {
				return drive.MountPoint, nil
			}
			// A running container keeps the drive as it was: read-only.
			return drive.MountPoint, restartReaders(ctx, drive.MountPoint)
		}
		if err := mountEntry(ctx, entry); err != nil {
			return "", fmt.Errorf("open %s: %w", drive.Name, err)
		}
		if err := finishMount(ctx, drive, entry); err != nil {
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
	_, _ = run(ctx, "chattr", "+i", point) // as the helper does after each mount
	err = keepMediaEntry(ctx, drive, point, table)
	if err == nil {
		if err = mountEntry(ctx, point); err != nil {
			err = fmt.Errorf("open %s: %w", drive.Name, err)
		} else if err = finishMount(ctx, drive, point); err == nil {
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
func finishMount(ctx context.Context, drive Drive, point string) error {
	_, _ = run(ctx, "systemctl", "start", readersUnit(drive.UUID))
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

// keepMediaEntry writes the fstab entry of a media drive, the helper that
// runs after each mount of it, and the drop-ins that make systemd start both:
// the drive's device wants the mount, so a drive that is plugged in later is
// mounted too, and the mount wants the helper.
func keepMediaEntry(ctx context.Context, drive Drive, point string, table []byte) error {
	device, err := deviceUnit(ctx, drive.UUID)
	if err != nil {
		return err
	}
	unit, err := mountUnit(ctx, point)
	if err != nil {
		return err
	}
	helper, wants := readersUnit(drive.UUID), ""
	files := map[string]string{
		filepath.Join(unitDirectory, helper): readersService(drive.FSType, point, unit),
		dropIn(device):                       "[Unit]\nWants=" + unit + "\n",
	}
	if _, ok := driverPackage(); ok && removable(supportedFilesystems[drive.FSType]) {
		files[filepath.Join(unitDirectory, driverUnit(drive.UUID))] = driverService(drive, unit)
		wants = "OnFailure=" + driverUnit(drive.UUID) + "\n"
	}
	// Drop-ins, because fstab can name wanted units only on newer systemd.
	files[dropIn(unit)] = "[Unit]\nWants=" + helper + "\n" + wants
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil { // #nosec G301 -- systemd's unit folders are readable by all.
			return fmt.Errorf("keep %s mounted after a restart: %w", drive.Name, err)
		}
		if err := replaceFile(name, []byte(content), 0o644); err != nil {
			return fmt.Errorf("keep %s mounted after a restart: %w", drive.Name, err)
		}
	}
	options := "nosuid,nodev,noatime"
	if drive.FSType == "ntfs" {
		// Read-only until the helper has seen that no sleeping Windows holds it.
		options = "ro," + options
	}
	// Docker waits for a drive that is there at the start: an application started
	// before a slow USB drive is ready would see an empty folder.
	line := fmt.Sprintf("UUID=%s %s %s %s%s,nofail,x-systemd.device-timeout=10s,x-systemd.before=docker.service 0 0\n",
		drive.UUID, point, supportedFilesystems[drive.FSType], options, ownershipOptions(drive.FSType, "0022"))
	content := withoutEntry(string(table), drive.UUID, point)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	if content+line != string(table) {
		if err := replaceFile(fstabPath, []byte(content+line), 0o644); err != nil {
			return fmt.Errorf("keep %s mounted after a restart: %w", drive.Name, err)
		}
	}
	_, err = run(ctx, "systemctl", "daemon-reload")
	return err
}

const unitDirectory = "/etc/systemd/system"

func readersUnit(uuid string) string {
	return "kombify-drive-" + strings.ToLower(uuid) + ".service"
}

func deviceUnit(ctx context.Context, uuid string) (string, error) {
	return run(ctx, "systemd-escape", "--path", "--suffix=device", "/dev/disk/by-uuid/"+uuid)
}

func dropIn(unit string) string {
	return filepath.Join(unitDirectory, unit+".d", "kombify-drive.conf")
}

// removeReaders takes away what keepMediaEntry added beside the fstab entry.
func removeReaders(ctx context.Context, uuid, point string) error {
	helper := readersUnit(uuid)
	// Neither fails in a way that matters: the helper may never have run.
	_, _ = run(ctx, "systemctl", "stop", helper)
	_, _ = run(ctx, "systemctl", "stop", "--no-block", driverUnit(uuid)) // lets an installation finish
	_, _ = run(ctx, "systemctl", "reset-failed", helper, driverUnit(uuid))
	unit, unitErr := mountUnit(ctx, point)
	device, deviceErr := deviceUnit(ctx, uuid)
	if err := errors.Join(unitErr, deviceErr); err != nil {
		return err
	}
	var failures error
	for _, file := range []string{dropIn(device), dropIn(unit), filepath.Join(unitDirectory, helper), filepath.Join(unitDirectory, driverUnit(uuid))} {
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = errors.Join(failures, err)
		}
		if folder := filepath.Dir(file); folder != unitDirectory {
			_ = os.Remove(folder) // removes only the empty folder
		}
	}
	return failures
}

// readersService makes an NTFS drive writable unless a sleeping Windows holds
// it, locks the folder below the drive, and restarts the applications that
// started before the drive was mounted: a container keeps the folder as it was
// when it started. One that could not start without the drive starts now. At
// the start of the server it runs before Docker, so nothing has to restart.
//
// Nothing can be created in the locked folder, so what an application saves
// while the drive is unplugged fails instead of filling the disk of the server,
// where the drive would hide it later. The folder is reached in a view of its
// own, in which the drive is not mounted.
//
// point and unit are built from the drive's validated identifier.
func readersService(fsType, point, unit string) string {
	script := "p=" + point + "\nmountpoint -q \"$p\" || exit 0\n"
	if fsType == "ntfs" {
		script += `w=yes
ls -A "$p" >/dev/null || w=no
for f in "$p"/*; do
case "${f##*/}" in [Hh][Ii][Bb][Ee][Rr][Ff][Ii][Ll].[Ss][Yy][Ss])
h=hibr
[ -L "$f" ] || { [ -f "$f" ] && head -c4 "$f" >/dev/null 2>&1 && h=$(head -c4 "$f" | tr -d '\0'); }
case "$h" in [Hh][Ii][Bb][Rr]) w=no;; esac;;
esac
done
if [ "$w" = no ]; then mount -o remount,ro "$p"; else mount -o remount,rw "$p"; fi || true
`
	}
	script += `unshare -m sh -c 'mount --bind "$1" "$1" && chattr +i "$2"' sh ` + mediaMountRoot + ` "$p" || true
systemctl is-active --quiet docker.service || exit 0
e=$(TZ=UTC systemctl show -p ActiveEnterTimestamp --value '` + unit + `')
[ -n "$e" ] || exit 0
t=$(date -d "$e" +%s) || exit 0
for id in $(docker ps -q); do
docker inspect -f "{{.State.StartedAt}}{{range .Mounts}} {{.Source}}{{end}}" "$id" | { read -r s m
case " $m " in *" $p "*|*" $p/"*|*" ` + mediaMountRoot + ` "*|*" /srv/kombify "*|*" /srv "*) [ "$(date -d "$s" +%s)" -gt "$t" ] || docker restart "$id";; esac; }
done
for id in $(docker ps -aq -f status=created -f status=exited); do
case "$(docker inspect -f '{{.State.Error}}' "$id")" in *"$p"*) docker start "$id";; esac
done`
	return "[Unit]\nDescription=Open a media drive to the applications that use it\nRequisite=" + unit + "\nAfter=" + unit +
		"\nBefore=docker.service\n\n[Service]\nType=oneshot\nTimeoutStartSec=5min\nExecStart=" + shellCommand(script) + "\n"
}

// shellCommand writes a script into a unit: systemd expands $ and % itself and
// reads \ as an escape.
func shellCommand(script string) string {
	return "/bin/sh -c '" + strings.NewReplacer(`\`, `\\`, "$", "$$", "%", "%%", "'", `\'`, "\n", `\n`).Replace(script) + "'"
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

// containersReading names the running containers that use the folder or one in
// it, and those that only use one above it, also through a link.
func containersReading(ctx context.Context, point string) (reading, above []string, _ error) {
	out, err := run(ctx, "docker", "ps", "--quiet")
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
