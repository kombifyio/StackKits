package hostdrive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// keepMediaEntry writes the fstab entry of a media drive, the helper that
// runs after each mount of it, and the drop-ins that make systemd start both:
// the drive's device wants the mount, so a drive that is plugged in later is
// mounted too, and the mount wants the helper.
//
// A library that is only read is mounted read-only by fstab itself and marked,
// so the helper never makes it writable.
func keepMediaEntry(ctx context.Context, drive Drive, point string, table []byte, readOnly bool) error {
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
		filepath.Join(unitDirectory, helper): readersService(drive.FSType, point, unit, readOnly),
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
	switch {
	case readOnly:
		options = "ro," + options + "," + readOnlyLibraryOption
	case drive.FSType == "ntfs":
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
func readersService(fsType, point, unit string, readOnly bool) string {
	script := "p=" + point + "\nmountpoint -q \"$p\" || exit 0\n"
	if readOnly {
		// A library that is only read stays read-only whatever mounted it.
		script += "mount -o remount,ro \"$p\" || true\n"
	} else if fsType == "ntfs" {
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

func mountUnit(ctx context.Context, point string) (string, error) {
	return run(ctx, "systemd-escape", "--path", "--suffix=mount", point)
}
