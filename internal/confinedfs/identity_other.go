//go:build !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris && !windows

package confinedfs

import (
	"errors"
	"fmt"
	"os"
	"runtime"
)

func platformFileIdentity(_ *os.File) (Identity, error) {
	return Identity{}, fmt.Errorf("stable file identity is unsupported on %s", runtime.GOOS)
}

// keepOwner does nothing here: the platform has no POSIX owner to keep.
func keepOwner(*os.File, os.FileInfo) error { return nil }

// takeAccess refuses: who may read a file is not carried over on this platform.
func takeAccess(*os.File, os.FileInfo) error {
	return errors.New("the access of a file cannot be carried over on this platform")
}
