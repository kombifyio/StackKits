//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package confinedfs

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

func platformFileIdentity(file *os.File) (Identity, error) {
	info, err := file.Stat()
	if err != nil {
		return Identity{}, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil {
		return Identity{}, fmt.Errorf("unexpected stat payload %T", info.Sys())
	}
	return Identity{Scheme: "unix-dev-inode", Volume: uint64(stat.Dev), File: uint64(stat.Ino)}, nil
}

// keepOwner gives file the owner of info. Only root can and needs to.
func keepOwner(file *os.File, info os.FileInfo) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil || os.Geteuid() != 0 {
		return nil
	}
	return file.Chown(int(stat.Uid), int(stat.Gid))
}

// takeAccess gives file the owner, group and permission bits of info through
// its handle and fails unless it then has exactly these.
func takeAccess(file *os.File, info os.FileInfo) error {
	want, ok := info.Sys().(*syscall.Stat_t)
	if !ok || want == nil {
		return fmt.Errorf("unexpected stat payload %T", info.Sys())
	}
	same := func() (owner, mode bool, err error) {
		current, err := file.Stat()
		if err != nil {
			return false, false, err
		}
		has, ok := current.Sys().(*syscall.Stat_t)
		if !ok || has == nil {
			return false, false, fmt.Errorf("unexpected stat payload %T", current.Sys())
		}
		return has.Uid == want.Uid && has.Gid == want.Gid, current.Mode() == info.Mode(), nil
	}
	owner, _, err := same()
	if err != nil {
		return err
	}
	if !owner {
		if err := file.Chown(int(want.Uid), int(want.Gid)); err != nil {
			return err
		}
	}
	if err := file.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	owner, mode, err := same()
	if err != nil {
		return err
	}
	if !owner || !mode {
		return errors.New("the new file did not take the access of the old one")
	}
	return nil
}
