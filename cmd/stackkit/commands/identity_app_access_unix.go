//go:build !windows

package commands

import (
	"os"
	"syscall"
)

func ownedByThisAccount(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid()
}
