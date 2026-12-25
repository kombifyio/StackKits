//go:build !windows

package localevidence

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"syscall"
)

// stackKitServerCredentialOwner returns the uid:gid that owns the credential
// directory, which is the account that ran Apply.
func stackKitServerCredentialOwner(directory string) (string, bool) {
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() {
		return "", false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%d:%d", stat.Uid, stat.Gid), true
}

// chownToCustodyOwner gives a file root created below the credential
// directory to the directory's owner, the account the server runs as. Only
// root can and needs to: an owner-run Apply already creates its own files.
func chownToCustodyOwner(directory, file string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	root, uid, gid, err := openOwnedRoot(directory)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if uid == 0 {
		return nil
	}
	return handEntryOver(root, filepath.Base(file), uid, gid)
}

// ownedByInstallation reports whether an entry belongs to the account that runs
// this command or to the owner of the workspace, the two accounts StackKits
// writes custody as.
func ownedByInstallation(workspaceRoot string, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	if int(stat.Uid) == os.Geteuid() {
		return true
	}
	workspace, err := os.Stat(workspaceRoot)
	if err != nil {
		return false
	}
	owner, ok := workspace.Sys().(*syscall.Stat_t)
	return ok && owner.Uid == stat.Uid
}

// HandCoreCustodyToWorkspaceOwner gives the files a root Apply created below
// the named workspace paths, and the directories that lead to them, to the
// account that owns the workspace root. The installer applies through sudo and
// then hands the workspace back to that account, and the core's
// stackkit-server and the identity signer run as the owner of the
// stackkit-server custody (StackKitServerOwner) without any capability.
// Handing the paths over before either starts makes that account the workspace
// owner from the first Apply on; otherwise the first Apply picks root and the
// hand-back leaves a server that can read none of its custody (StackKits
// platform-nx6wbo). Only root-owned entries change. A non-root Apply or a
// root-owned workspace does nothing.
//
// The account that owns the workspace can replace entries while root walks, so
// the walk is confined to the opened workspace and takes the owner from that
// same handle, never from the path (openOwnedRoot, handEntryOver).
func HandCoreCustodyToWorkspaceOwner(workspaceRoot string, relPaths ...string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	workspace, uid, gid, err := openOwnedRoot(workspaceRoot)
	if err != nil {
		return err
	}
	defer func() { _ = workspace.Close() }()
	if uid == 0 {
		return nil
	}
	for _, rel := range relPaths {
		if topInfo, err := workspace.Lstat(rel); vanished(err) {
			continue
		} else if err != nil {
			return err
		} else if !topInfo.IsDir() {
			return fmt.Errorf("%s is not a plain directory", rel)
		}
		// A linked directory on the way could lead to another tree of the
		// workspace, so all of them are checked before the first one changes.
		var parents []string
		for parent := path.Dir(rel); parent != "."; parent = path.Dir(parent) {
			if info, err := workspace.Lstat(parent); err != nil {
				return err
			} else if !info.IsDir() {
				return fmt.Errorf("%s is not a plain directory", parent)
			}
			parents = append(parents, parent)
		}
		// A directory root created with mode 0700 closes everything below it.
		for _, parent := range parents {
			if err := handEntryOver(workspace, parent, uid, gid); err != nil {
				return fmt.Errorf("hand %s to the workspace owner: %w", parent, err)
			}
		}
		err := fs.WalkDir(workspace.FS(), rel, func(name string, _ fs.DirEntry, walkErr error) error {
			// The running signer and server replace their files meanwhile.
			if vanished(walkErr) {
				return nil
			}
			if walkErr != nil {
				return walkErr
			}
			return handEntryOver(workspace, name, uid, gid)
		})
		if err != nil {
			return fmt.Errorf("hand %s to the workspace owner: %w", rel, err)
		}
	}
	return nil
}

// HandWorkspaceFileToOwner gives a file root wrote into the workspace, such as
// the homelab's description after `sudo stackkit use-cases upgrade`, to the
// account that owns the workspace. The identity signer runs as that account and
// reads the sign-in address there. A file that is missing or already belongs to
// somebody else stays as it is.
func HandWorkspaceFileToOwner(workspaceRoot, name string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	workspace, uid, gid, err := openOwnedRoot(workspaceRoot)
	if err != nil {
		return err
	}
	defer func() { _ = workspace.Close() }()
	if uid == 0 {
		return nil
	}
	if err := handEntryOver(workspace, name, uid, gid); err != nil {
		return fmt.Errorf("hand %s to the workspace owner: %w", name, err)
	}
	return nil
}

// openOwnedRoot opens a directory and reads the owner of what it opened, so a
// path swapped for a link to a root-owned directory names root as the owner.
func openOwnedRoot(directory string) (*os.Root, int, int, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, 0, 0, err
	}
	info, err := root.Stat(".")
	if err == nil {
		if stat, ok := info.Sys().(*syscall.Stat_t); ok {
			return root, int(stat.Uid), int(stat.Gid), nil
		}
		err = fmt.Errorf("inspect the owner of %s", directory)
	}
	_ = root.Close()
	return nil, 0, 0, err
}

// handEntryOver changes the owner of one root-owned file or directory through
// its open handle, so the entry that was checked is the entry that changes.
// Links, sockets and devices stay as they are, and so does a file with a
// second name: a hard link planted below the workspace could name any file of
// the filesystem.
func handEntryOver(root *os.Root, name string, uid, gid int) error {
	info, err := root.Lstat(name)
	if vanished(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil
	}
	// O_NONBLOCK: a pipe swapped in after the Lstat must not hang Apply.
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if vanished(err) || errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENXIO) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return err
	}
	stat, ok := opened.Sys().(*syscall.Stat_t)
	if !ok || !os.SameFile(info, opened) || stat.Uid != 0 || (opened.Mode().IsRegular() && stat.Nlink != 1) {
		return nil
	}
	return file.Chown(uid, gid)
}

// vanished reports an entry that is gone or whose parent is no directory any
// more, which happens while running services replace their files.
func vanished(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
