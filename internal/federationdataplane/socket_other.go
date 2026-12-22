//go:build !linux

package federationdataplane

import (
	"errors"
	"syscall"
)

var errLinuxOnly = errors.New("federation data plane: the relay runs on Linux only")

func freeBind(_, _ string, _ syscall.RawConn) error { return errLinuxOnly }

func throughLink(string) func(_, _ string, _ syscall.RawConn) error { return freeBind }
