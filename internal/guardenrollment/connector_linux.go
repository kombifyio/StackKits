//go:build linux

package guardenrollment

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"strings"
	"syscall"
)

const executorState = "/var/lib/homelab-guard-executor"

func readExecutorIdentity() (Enrollment, error) {
	if os.Geteuid() != 0 {
		return Enrollment{}, ErrAbsent
	}
	enrolled, _, err := readPinnedIdentity(executorState)
	return enrolled, err
}

// readExecutorRecord also compares the enrollment number, so a server linked
// again since the executor looked is refused even when it kept its name.
func readExecutorRecord(digest string) (Enrollment, error) {
	if os.Geteuid() != 0 {
		return Enrollment{}, ErrAbsent
	}
	enrolled, labels, err := readPinnedIdentity(executorState)
	if err != nil {
		return Enrollment{}, err
	}
	number, err := readPinnedFile(executorState, "guard-enrollment", 20)
	if err != nil {
		return Enrollment{}, err
	}
	// Homelab builds the same digest: the record, a line feed, the number.
	sum := sha256.Sum256(bytes.Join([][]byte{labels, number}, []byte("\n")))
	if digest != hex.EncodeToString(sum[:]) {
		return Enrollment{}, ErrOtherRecord
	}
	return enrolled, nil
}

// readPinnedFile reads one of root's own records, and only as root wrote it.
func readPinnedFile(dir, file string, limit int64) ([]byte, error) {
	owned := func(info os.FileInfo, mode os.FileMode) bool {
		stat, ok := info.Sys().(*syscall.Stat_t)
		return ok && int64(stat.Uid) == int64(os.Geteuid()) && info.Mode() == mode && (info.IsDir() || stat.Nlink == 1)
	}
	before, err := os.Lstat(dir)
	if err != nil || !owned(before, os.ModeDir|0700) {
		return nil, ErrAbsent
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, ErrAbsent
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(info, before) || !owned(info, os.ModeDir|0700) {
		return nil, ErrAbsent
	}
	leaf, err := root.Lstat(file)
	if err != nil || leaf.Size() > limit || !owned(leaf, 0600) {
		return nil, ErrAbsent
	}
	opened, err := root.Open(file)
	if err != nil {
		return nil, ErrAbsent
	}
	defer opened.Close()
	info, err = opened.Stat()
	if err != nil || !os.SameFile(leaf, info) || !owned(info, 0600) {
		return nil, ErrAbsent
	}
	raw, err := io.ReadAll(io.LimitReader(opened, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, ErrAbsent
	}
	return raw, nil
}

// Only the identity captured with locally pinned signing keys is visible in
// the executor namespace. Never fall back to a daemon-written login.
func readPinnedIdentity(dir string) (Enrollment, []byte, error) {
	raw, err := readPinnedFile(dir, "guard-identity.json", 2048) // Homelab reads the same file with this limit.
	// Homelab adds the household since 0.65.40; an older pairing names none.
	var id struct {
		Enrollment
		TenantID string `json:"tenant_id,omitempty"`
	}
	if err != nil || json.Unmarshal(raw, &id) != nil || !ref.MatchString(id.ServerID) || !ref.MatchString(id.WorkerID) ||
		len(id.TenantID) > 256 || strings.TrimSpace(id.TenantID) != id.TenantID {
		return Enrollment{}, nil, ErrAbsent
	}
	canonical, err := json.Marshal(id)
	if err != nil || !bytes.Equal(raw, canonical) {
		return Enrollment{}, nil, ErrAbsent
	}
	return id.Enrollment, raw, nil
}
