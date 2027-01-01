//go:build linux

package hostsecurity

import (
	"os"
	"syscall"
)

// processOwner is the user id that owns a process directory.
func processOwner(info os.FileInfo) (uint32, bool) {
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return owner.Uid, true
}
