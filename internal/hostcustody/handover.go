package hostcustody

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// A local consumer handover gives a value this node holds in its own custody
// to one process on the same node that needs it in plaintext (the kombify
// host connector's Home Assistant credential, appsetup
// home_assistant_connector_handover.go). It is not a delivery: nothing
// leaves the node, so it needs no Wallet, recipient key or sealed reference.
// The value is written to one fixed file the consumer reads:
//
//   - the directory is created 0700 when missing, must be a real directory
//     (never a symlink) and is narrowed to 0700 when it is wider;
//   - the file is written 0600 under a fresh temporary name inside that
//     directory, synced, renamed over the old one and the directory synced,
//     so the consumer reads either the old or the new value, never a part;
//   - every name is resolved inside the directory (os.Root), so a symlink in
//     it cannot redirect a write or a removal elsewhere.
//
// The caller decides when a value is current and never logs it.

// ErrHandoverDirectory reports a handover directory that is not a directory.
var ErrHandoverDirectory = errors.New("hostcustody: handover directory is not a directory")

func openHandoverDirectory(path string, create bool) (*os.Root, error) {
	dir := filepath.Dir(path)
	if create {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, ErrHandoverDirectory
	}
	if info.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return nil, err
		}
	}
	return os.OpenRoot(dir)
}

// HandOverToLocalConsumer replaces the file at path with value, atomically
// and private to this node's user.
func HandOverToLocalConsumer(path string, value []byte) error {
	if path == "" || len(value) == 0 {
		return errors.New("hostcustody: handover needs a path and a value")
	}
	root, err := openHandoverDirectory(path, true)
	if err != nil {
		return err
	}
	defer root.Close()
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	name := filepath.Base(path)
	temporary := "." + name + "." + hex.EncodeToString(nonce[:]) + ".tmp"
	file, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(value)
	if err == nil {
		err = file.Chmod(0o600)
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = root.Rename(temporary, name)
	}
	if err != nil {
		_ = root.Remove(temporary)
		return err
	}
	directory, err := root.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

// LocalConsumerHas checks the actual private file without creating a
// directory, changing its permissions or repairing a missing handover.
func LocalConsumerHas(path string, value []byte) bool {
	if path == "" || len(value) == 0 {
		return false
	}
	dir := filepath.Dir(path)
	parent, err := os.Lstat(dir)
	if err != nil || !parent.IsDir() || parent.Mode().Perm() != 0700 {
		return false
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	name := filepath.Base(path)
	seen, err := root.Lstat(name)
	if err != nil || !seen.Mode().IsRegular() || seen.Mode().Perm() != 0600 || seen.Size() != int64(len(value)) {
		return false
	}
	file, err := root.Open(name)
	if err != nil {
		return false
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(seen, opened) {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(file, int64(len(value))+1))
	defer clear(raw)
	return err == nil && subtle.ConstantTimeCompare(raw, value) == 1
}

// WithdrawFromLocalConsumer removes the file at path when owns says its
// current content is the caller's (or the content cannot be read); a handover
// of another owner stays. A missing file or directory is not an error.
func WithdrawFromLocalConsumer(path string, owns func(current []byte) bool) error {
	if path == "" {
		return nil
	}
	root, err := openHandoverDirectory(path, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	name := filepath.Base(path)
	current, err := root.ReadFile(name)
	defer clear(current)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil && owns != nil && !owns(current) {
		return nil
	}
	if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
