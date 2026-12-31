//go:build windows

package confinedfs

import (
	"errors"
	"os"
	"syscall"
)

func platformFileIdentity(file *os.File) (Identity, error) {
	raw, err := file.SyscallConn()
	if err != nil {
		return Identity{}, err
	}
	var (
		information syscall.ByHandleFileInformation
		callErr     error
	)
	if err := raw.Control(func(handle uintptr) {
		callErr = syscall.GetFileInformationByHandle(syscall.Handle(handle), &information)
	}); err != nil {
		return Identity{}, err
	}
	if callErr != nil {
		return Identity{}, callErr
	}
	fileID := uint64(information.FileIndexHigh)<<32 | uint64(information.FileIndexLow)
	return Identity{Scheme: "windows-volume-fileid", Volume: uint64(information.VolumeSerialNumber), File: fileID}, nil
}

// keepOwner does nothing here: the platform has no POSIX owner to keep.
func keepOwner(*os.File, os.FileInfo) error { return nil }

// takeAccess refuses: who may read a file is not carried over on this platform.
func takeAccess(*os.File, os.FileInfo) error {
	return errors.New("the access of a file cannot be carried over on this platform")
}
