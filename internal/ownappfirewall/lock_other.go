//go:build !linux && !darwin && !freebsd

package ownappfirewall

import (
	"errors"
	"os"
)

// The own application firewall is Linux-only; elsewhere no project is held.
func lockFile(*os.File) error { return errors.New("own firewall: Linux required") }
