//go:build !linux

package hostdrive

import "errors"

func freeBytes(string) (int64, error) {
	return 0, errors.New("attached drives are supported on Linux servers only")
}

func flushFilesystem(string) error {
	return errors.New("attached drives are supported on Linux servers only")
}
