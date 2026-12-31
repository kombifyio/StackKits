package confinedfs

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path"
)

const maxRewriteBytes = 1 << 20

// RewriteRegularFile replaces one plain file by what rewrite makes of its
// content; nil without an error leaves it alone. The new file is written beside
// it under stagedRelative, a name reserved for this file, and gets the owner,
// group and permission bits of the old one. verify sees what was read back from
// the new file. Every step works on the open files; right before the rename
// both names must still name them. Unless everything held, the old file stays
// and only the file created here is removed. Callers serialize their writers.
func (t *Transaction) RewriteRegularFile(relative, stagedRelative string, rewrite func(old []byte) ([]byte, error), verify func(written []byte) error) (returnErr error) {
	const op = "transaction-rewrite"
	full, release, err := t.beginPath(op, relative, false)
	if err != nil {
		return err
	}
	defer release()
	stagedFull, err := validatePortablePath(stagedRelative, false)
	if err != nil {
		return wrap(ErrInvalidPath, op, stagedRelative, "invalid staged path", err)
	}
	parent, name, staged := path.Dir(full), nativePath(path.Base(full)), nativePath(path.Base(stagedFull))
	if path.Dir(stagedFull) != parent || name == staged {
		return fail(ErrInvalidPath, op, stagedRelative, "the staged file must have another name in the same directory")
	}
	if err := t.requirePlainParents(full); err != nil {
		return err
	}
	view := View{root: t.root}
	parentRoot, parentHandle, parentInfo, err := view.openAtomicParent(parent)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, closeAtomicParent(parentRoot, parentHandle)) }()

	// names reports whether the entry is still the opened plain file.
	names := func(entry string, opened os.FileInfo) error {
		current, err := parentRoot.Lstat(entry)
		if err != nil {
			return wrap(ErrIO, op, full, "inspect an entry of the rewrite", err)
		}
		if !isPlainRegular(current) || !os.SameFile(opened, current) {
			return fail(ErrRootChanged, op, full, "an entry of the rewrite was exchanged")
		}
		return nil
	}

	before, err := parentRoot.Lstat(name)
	if err != nil {
		return wrap(ErrIO, op, full, "inspect the file", err)
	}
	if !isPlainRegular(before) {
		return fail(ErrUnsafeEntry, op, full, "file must be a plain regular file")
	}
	old, err := parentRoot.Open(name)
	if err != nil {
		return wrap(ErrIO, op, full, "open the file", err)
	}
	defer func() { _ = old.Close() }()
	oldInfo, err := old.Stat()
	if err != nil {
		return wrap(ErrIO, op, full, "stat the open file", err)
	}
	if !isPlainRegular(oldInfo) || !os.SameFile(before, oldInfo) {
		return fail(ErrRootChanged, op, full, "file changed between inspection and open")
	}
	content, err := io.ReadAll(io.LimitReader(old, maxRewriteBytes+1))
	if err != nil {
		return wrap(ErrIO, op, full, "read the open file", err)
	}
	if len(content) > maxRewriteBytes {
		return fail(ErrUnsafeEntry, op, full, "file exceeds the rewrite bound")
	}
	next, err := rewrite(content)
	if err != nil || next == nil {
		return err
	}

	// A rewrite that broke off left its file under the reserved name.
	if left, err := parentRoot.Lstat(staged); err == nil {
		if !isPlainRegular(left) {
			return fail(ErrUnsafeEntry, op, stagedFull, "the reserved name is taken")
		}
		if err := parentRoot.Remove(staged); err != nil {
			return wrap(ErrIO, op, stagedFull, "remove the file of an unfinished rewrite", err)
		}
	} else if !os.IsNotExist(err) {
		return wrap(ErrIO, op, stagedFull, "inspect the reserved name", err)
	}
	created, err := parentRoot.OpenFile(staged, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return wrap(ErrIO, op, stagedFull, "create the new file", err)
	}
	defer func() { _ = created.Close() }()
	createdInfo, err := created.Stat()
	if err != nil {
		return wrap(ErrIO, op, stagedFull, "stat the new file", err)
	}
	installed := false
	defer func() {
		if !installed && names(staged, createdInfo) == nil {
			returnErr = errors.Join(returnErr, parentRoot.Remove(staged))
		}
	}()
	if err := takeAccess(created, oldInfo); err != nil {
		return wrap(ErrIO, op, stagedFull, "take over owner, group and permissions", err)
	}
	if _, err := created.Write(next); err != nil {
		return wrap(ErrIO, op, stagedFull, "write the new file", err)
	}
	if err := created.Sync(); err != nil {
		return wrap(ErrIO, op, stagedFull, "sync the new file", err)
	}
	written, err := io.ReadAll(io.NewSectionReader(created, 0, maxRewriteBytes+1))
	if err != nil {
		return wrap(ErrIO, op, stagedFull, "read the new file back", err)
	}
	if !bytes.Equal(written, next) {
		return fail(ErrIO, op, stagedFull, "the new file reads back differently")
	}
	if err := verify(written); err != nil {
		return err
	}

	if err := view.verifyAtomicParent(parent, parentRoot, parentHandle, parentInfo); err != nil {
		return err
	}
	if err := t.root.verifyPathIdentityLocked(); err != nil {
		return err
	}
	if err := errors.Join(names(name, oldInfo), names(staged, createdInfo)); err != nil {
		return err
	}
	if err := renameEntry(parentHandle, parentHandle, staged, name, true); err != nil {
		return wrap(ErrIO, op, full, "put the new file in place", err)
	}
	installed = true
	if err := names(name, createdInfo); err != nil {
		return err
	}
	if _, err := syncDirectoryHandle(parentHandle); err != nil {
		return wrap(ErrIO, op, full, "sync the directory", err)
	}
	return nil
}
