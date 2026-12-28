//go:build unix

package stackblueprint

import (
	"os"
	"syscall"
)

// Do not let sudo with a preserved HOME create a root-owned index or lock
// in another account's store. Its high-water mark belongs to that account.
func operatorControls(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat != nil && int64(stat.Uid) == int64(os.Geteuid()) && info.Mode().Perm()&0o022 == 0 &&
		(info.IsDir() || stat.Nlink == 1)
}
