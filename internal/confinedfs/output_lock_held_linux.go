//go:build linux

package confinedfs

import (
	"fmt"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// platformOutputLockHeld reads the kernel's list of locks. Some filesystems show
// another device there than stat does, so an entry with the same inode only is
// not certain.
func platformOutputLockHeld(info os.FileInfo) (held, known bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false, false
	}
	locks, err := os.ReadFile("/proc/locks")
	if err != nil {
		return false, false
	}
	inode := fmt.Sprintf(":%d", stat.Ino)
	file := fmt.Sprintf("%02x:%02x%s", unix.Major(uint64(stat.Dev)), unix.Minor(uint64(stat.Dev)), inode) //nolint:unconvert // Its type differs by architecture.
	known = true
	for line := range strings.SplitSeq(string(locks), "\n") {
		// "1: FLOCK  ADVISORY  WRITE 708 08:01:1234 0 EOF"; "->" marks a waiter.
		fields := strings.Fields(line)
		if len(fields) < 6 || fields[1] != "FLOCK" || fields[3] != "WRITE" {
			continue
		}
		if fields[5] == file {
			return true, true
		}
		if strings.HasSuffix(fields[5], inode) {
			known = false
		}
	}
	return false, known
}
