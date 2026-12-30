//go:build !windows

package hostpreflight

import "syscall"

// FreeBytes returns the free space a non-privileged writer can still use at
// path. The unprivileged figure (Bavail) is the honest one: reserved blocks are
// not available to Apply.
func FreeBytes(path string) (uint64, bool) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, false
	}
	if stat.Bsize <= 0 {
		return 0, false
	}
	return stat.Bavail * uint64(stat.Bsize), true // #nosec G115 -- stat.Bsize > 0 is checked above
}

// FreeFiles returns how many more files (inodes) fit at path. It reports
// nothing for a file system that makes inodes as it needs them.
func FreeFiles(path string) (uint64, bool) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil || stat.Files == 0 {
		return 0, false
	}
	return stat.Ffree, true
}
