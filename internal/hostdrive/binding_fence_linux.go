package hostdrive

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// attachedDevice finds the filesystem with this UUID among the attached drives.
func attachedDevice(uuid string) (device, number string, err error) {
	if !safeUUID.MatchString(uuid) {
		return "", "", fmt.Errorf("%q is no drive identifier", uuid)
	}
	device, err = filepath.EvalSymlinks("/dev/disk/by-uuid/" + uuid)
	if err != nil {
		return "", "", err
	}
	info, err := os.Stat(device)
	if err != nil {
		return "", "", err
	}
	stat, ok := info.Sys().(*unix.Stat_t)
	if !ok || info.Mode()&os.ModeDevice == 0 {
		return device, "", nil
	}
	return device, fmt.Sprintf("%d:%d", unix.Major(uint64(stat.Rdev)), unix.Minor(uint64(stat.Rdev))), nil // #nosec G115 -- device numbers are unsigned already.
}
