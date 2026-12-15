//go:build linux

package guardenrollment

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"syscall"
)

func readExecutorIdentity() (Enrollment, error) {
	if os.Geteuid() != 0 {
		return Enrollment{}, ErrAbsent
	}
	return readPinnedIdentity("/var/lib/homelab-guard-executor")
}

// Only the identity captured with locally pinned signing keys is visible in
// the executor namespace. Never fall back to a daemon-written login.
func readPinnedIdentity(dir string) (Enrollment, error) {
	const file = "guard-identity.json"
	const limit = 512
	owned := func(info os.FileInfo, mode os.FileMode) bool {
		stat, ok := info.Sys().(*syscall.Stat_t)
		return ok && int64(stat.Uid) == int64(os.Geteuid()) && info.Mode() == mode && (info.IsDir() || stat.Nlink == 1)
	}
	before, err := os.Lstat(dir)
	if err != nil || !owned(before, os.ModeDir|0700) {
		return Enrollment{}, ErrAbsent
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Enrollment{}, ErrAbsent
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(info, before) || !owned(info, os.ModeDir|0700) {
		return Enrollment{}, ErrAbsent
	}
	leaf, err := root.Lstat(file)
	if err != nil || leaf.Size() > limit || !owned(leaf, 0600) {
		return Enrollment{}, ErrAbsent
	}
	opened, err := root.Open(file)
	if err != nil {
		return Enrollment{}, ErrAbsent
	}
	defer opened.Close()
	info, err = opened.Stat()
	if err != nil || !os.SameFile(leaf, info) || !owned(info, 0600) {
		return Enrollment{}, ErrAbsent
	}
	raw, err := io.ReadAll(io.LimitReader(opened, limit+1))
	var id Enrollment
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &id) != nil || !ref.MatchString(id.ServerID) || !ref.MatchString(id.WorkerID) {
		return Enrollment{}, ErrAbsent
	}
	canonical, err := json.Marshal(id)
	if err != nil || !bytes.Equal(raw, canonical) {
		return Enrollment{}, ErrAbsent
	}
	return id, nil
}
