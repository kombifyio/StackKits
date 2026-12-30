//go:build linux || darwin || freebsd

package ownappfirewall

import (
	"os"
	"syscall"
)

func lockFile(file *os.File) error { return syscall.Flock(int(file.Fd()), syscall.LOCK_EX) }
