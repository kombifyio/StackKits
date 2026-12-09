//go:build unix

package diagnose

import "syscall"

func statDisk(path string) (freeBytes, totalBytes uint64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0
	}
	if st.Bsize <= 0 {
		return 0, 0
	}
	bsize := uint64(st.Bsize) // #nosec G115 -- st.Bsize > 0 is checked above
	return st.Bavail * bsize, st.Blocks * bsize
}
