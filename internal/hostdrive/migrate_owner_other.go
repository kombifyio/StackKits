//go:build !linux

package hostdrive

import (
	"errors"
	"io/fs"
)

func migrationOwner(fs.FileInfo) (int, int, error) {
	return 0, 0, errors.New("drive migration requires a Linux server")
}
