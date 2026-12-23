package hostdrive

import (
	"os"

	"golang.org/x/sys/unix"
)

// flushFilesystem writes everything of the filesystem at path to its disk.
func flushFilesystem(path string) error {
	folder, err := os.Open(path) // #nosec G304 -- the mount point of the drive.
	if err != nil {
		return err
	}
	defer func() { _ = folder.Close() }()
	return unix.Syncfs(int(folder.Fd())) // #nosec G115 -- a file descriptor fits int.
}

// dropCached makes the next read of a flushed file come from the disk.
func dropCached(file *os.File) error {
	return unix.Fadvise(int(file.Fd()), 0, 0, unix.FADV_DONTNEED) // #nosec G115 -- a file descriptor fits int.
}

func freeBytes(path string) (int64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return int64(stat.Bavail) * int64(stat.Bsize), nil // #nosec G115 -- filesystem sizes fit int64.
}
