//go:build !unix

package hostdrive

import "errors"

func freeBytes(string) (int64, error) {
	return 0, errors.New("attached drives are supported on Linux servers only")
}
