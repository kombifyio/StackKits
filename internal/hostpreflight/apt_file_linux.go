package hostpreflight

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

// APT checks signatures as _apt. A root-only keyring can contain the exact
// right bytes and still fail verification after a bootstrap with umask 077.
// Install only the public catalog bytes through a new file handle. Never
// chmod the existing path, change the process umask or touch a host backup.
func installAPTFile(change FileChange) (skipped bool, returnErr error) {
	if change.Mode != 0o644 || change.Content == "" || change.Merge != nil || change.Append != "" || change.Backup {
		return false, errors.New("expected a complete public APT file")
	}
	root, err := confinedfs.Open(filepath.Dir(change.Path))
	if err != nil {
		return false, err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	tx, err := root.BeginTransaction()
	if err != nil {
		return false, err
	}
	defer func() { returnErr = errors.Join(returnErr, tx.Close()) }()
	name := filepath.Base(change.Path)
	current, info, err := tx.ReadStableBounded(name, 64<<10)
	if err == nil {
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Nlink != 1 || int(stat.Uid) != os.Geteuid() || int(stat.Gid) != os.Getegid() {
			return false, errors.New("review the owner and links of the APT file before replacing it")
		}
		if string(current) == change.Content && info.Mode() == 0o644 {
			return true, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	view, err := root.View(".")
	if err != nil {
		return false, err
	}
	_, err = view.WriteAtomic0644(name, []byte(change.Content))
	return false, err
}
