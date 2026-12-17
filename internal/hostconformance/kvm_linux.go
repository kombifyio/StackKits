//go:build linux

package hostconformance

import "golang.org/x/sys/unix"

// probeLinuxMemfdCreate tests whether the running Linux kernel directly
// supports memfd_create (used by Redroid via androidboot.use_memfd=true when
// legacy /dev/ashmem is absent).
func probeLinuxMemfdCreate() bool {
	fd, err := unix.MemfdCreate("stackkit-redroid-probe", unix.MFD_CLOEXEC)
	if err != nil {
		return false
	}
	_ = unix.Close(fd)
	return true
}
