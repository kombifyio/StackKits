package hostdrive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/dataprofilev1"

	"github.com/kombifyio/stackkits/internal/hostpackages"
)

// Server images often come without the drivers for the drives people bring:
// Ubuntu's cloud image keeps exFAT and NTFS in a package of extra kernel
// modules, which it does not install.

// removable reports whether driver is one for drives from other computers.
// Only those are ever missing.
func removable(driver string) bool {
	return driver == "exfat" || driver == "ntfs3" || driver == "vfat"
}

// driverAvailable reports whether this kernel can mount with driver. A server
// whose tools cannot answer is taken to have it.
func driverAvailable(driver string) bool {
	if !removable(driver) {
		return true
	}
	if known, err := os.ReadFile("/proc/filesystems"); err != nil || slices.Contains(strings.Fields(string(known)), driver) {
		return true
	}
	out, err := exec.Command("modinfo", "-b", modulesRoot(), "-n", driver).Output() // #nosec G204 -- fixed folders and driver names.
	if errors.Is(err, exec.ErrNotFound) {
		return true
	}
	if err != nil {
		return false
	}
	file := strings.TrimSpace(string(out))
	if !strings.HasPrefix(file, "/") {
		return true // built into the kernel
	}
	_, err = os.Stat(file)
	return err == nil
}

// modulesRoot is the folder the kernel modules of this server lie below. A
// service such as the Homelab's executor is not shown them (systemd's
// ProtectKernelModules), but reaches them through the first process.
func modulesRoot() string {
	if _, err := os.ReadDir("/proc/1/root/lib/modules"); err == nil {
		return "/proc/1/root"
	}
	return "/"
}

// driverPackage names the package that brings the missing drivers, and whether
// this server can install it: Ubuntu, with a network it is allowed to use.
func driverPackage() (string, bool) {
	release, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return "", false
	}
	system, err := os.ReadFile("/etc/os-release")
	if err != nil || !slices.Contains(strings.Split(string(system), "\n"), "ID=ubuntu") {
		return "", false
	}
	if profile, err := dataprofile.FromBootEnv(); err != nil || profile.Loc == dataprofile.LocalityLocal {
		return "", false
	}
	if _, err := exec.LookPath("apt-get"); err != nil {
		return "", false
	}
	return "linux-modules-extra-" + strings.TrimSpace(string(release)), true
}

func filesystemName(fsType string) string {
	switch fsType {
	case "ntfs":
		return "NTFS"
	case "exfat":
		return "exFAT"
	default:
		return "FAT"
	}
}

// missingDriver is the reason a drive is unusable on a server that cannot get
// the driver by itself.
func missingDriver(fsType string) string {
	reason := "uses " + filesystemName(fsType) + ", which the system of this server cannot read"
	release, releaseErr := os.ReadFile("/proc/sys/kernel/osrelease")
	system, systemErr := os.ReadFile("/etc/os-release")
	switch {
	case releaseErr == nil && systemErr == nil && slices.Contains(strings.Split(string(system), "\n"), "ID=ubuntu"):
		reason += "; the package linux-modules-extra-" + strings.TrimSpace(string(release)) + " is missing"
	case fsType == "ntfs" && driverAvailable("exfat"):
		reason += "; a newer release of the system can, and drives with exFAT work already"
	}
	return reason
}

// ensureDriver installs the missing driver. It runs for every mount, because a
// kernel update can take the driver away again.
func ensureDriver(ctx context.Context, drive Drive) error {
	driver := supportedFilesystems[drive.FSType]
	if driverAvailable(driver) {
		return nil
	}
	pkg, ok := driverPackage()
	if !ok {
		return fmt.Errorf("%s %s", drive.Name, missingDriver(drive.FSType))
	}
	// The Homelab waits ten minutes for this command.
	ctx, cancel := context.WithTimeout(ctx, 9*time.Minute)
	defer cancel()
	err := hostpackages.Install(ctx, run, "drive-driver", pkg)
	if errors.Is(err, hostpackages.ErrBusy) {
		return fmt.Errorf("%s uses %s, and the driver for it could not be installed yet: %w", drive.Name, filesystemName(drive.FSType), err)
	}
	if err != nil {
		return fmt.Errorf("%s uses %s and the package %s for it could not be installed; check that this server is online and repeat: %w", drive.Name, filesystemName(drive.FSType), pkg, err)
	}
	_, _ = run(ctx, "modprobe", driver)
	if !driverAvailable(driver) {
		return fmt.Errorf("%s %s", drive.Name, missingDriver(drive.FSType))
	}
	return nil
}

// driverUnit names the unit that brings the driver of a media drive back.
func driverUnit(uuid string) string {
	return "kombify-drive-" + strings.ToLower(uuid) + "-driver.service"
}

// driverService installs the driver when a media drive could not be mounted
// without it: after an update the server starts a kernel whose extra drivers
// are not installed. Any other reason is left alone: the file in /run marks a
// drive that waited for the driver, also when something else installed it
// meanwhile. unit is the mount unit; it is not started again once the drive was
// taken out of use.
func driverService(drive Drive, unit string) string {
	name := driverUnit(drive.UUID)
	script := "m=/run/" + name + ".waits\n" +
		"if modprobe -q " + supportedFilesystems[drive.FSType] + "; then [ -e \"$m\" ] || exit 0\n" +
		"else\n: >\"$m\"\nk=linux-modules-extra-$(uname -r)\n" + hostpackages.Script(`"$k"`) + " || exit 1\nfi\n" +
		"rm -f \"$m\"\n[ -e " + unitDirectory + "/" + name + " ] || exit 0\n" +
		"systemctl start '" + unit + "'"
	environment := ""
	for _, variable := range hostpackages.Environment {
		environment += "Environment=" + variable + "\n"
	}
	// Without default dependencies: they would start every drive of the fstab
	// again that is not there, whose failure starts this unit, without end.
	return "[Unit]\nDescription=Install the driver of a media drive after a kernel update\n" +
		"ConditionPathExists=/dev/disk/by-uuid/" + drive.UUID + "\nDefaultDependencies=no\n" +
		"After=sysinit.target network.target network-online.target\nConflicts=shutdown.target\nBefore=shutdown.target\n" +
		"StartLimitIntervalSec=1d\nStartLimitBurst=20\n\n" +
		"[Service]\nType=oneshot\nRestart=on-failure\nRestartSec=10min\nTimeoutStartSec=1h\n" +
		"KillSignal=SIGCONT\nTimeoutStopSec=30min\n" + environment + "ExecStart=" + shellCommand(script) + "\n"
}
