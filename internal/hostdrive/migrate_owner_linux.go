package hostdrive

import (
	"errors"
	"io/fs"
	"syscall"
)

func migrationOwner(info fs.FileInfo) (int, int, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, errors.New("source file ownership unavailable")
	}
	return int(st.Uid), int(st.Gid), nil
}
