package confinedfs

import (
	"errors"
	"os"
	"path"
	"sort"
)

// TreeEntry is one point-in-time observation from Walk. Path is portable and
// relative to the held root. Info always describes a plain directory or plain
// regular file; links and irregular entries fail the walk closed.
type TreeEntry struct {
	Path string
	Info os.FileInfo
}

// Lstat observes a plain directory or regular file without following the
// final component. Parent components must be plain directories.
func (t *Transaction) Lstat(relative string) (os.FileInfo, error) {
	full, release, err := t.beginPath("transaction-lstat", relative, true)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := t.requirePlainParents(full); err != nil {
		return nil, err
	}
	info, err := t.root.fs.Lstat(nativePath(full))
	if err != nil {
		return nil, wrap(ErrIO, "transaction-lstat", full, "inspect root-relative entry", err)
	}
	if !isPlainDirectory(info) && !isPlainRegular(info) {
		return nil, fail(ErrUnsafeEntry, "transaction-lstat", full, "entry must be a plain directory or regular file")
	}
	return info, nil
}

// Exists reports whether a plain directory or regular file exists. Unsafe
// entries are errors rather than successful existence observations.
func (t *Transaction) Exists(relative string) (bool, os.FileInfo, error) {
	info, err := t.Lstat(relative)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	return true, info, nil
}

// MkdirAll creates a portable directory chain beneath the held root and
// rejects links or non-directory components before and after each creation.
func (t *Transaction) MkdirAll(relative string, mode os.FileMode) error {
	full, release, err := t.beginPath("transaction-mkdir-all", relative, true)
	if err != nil {
		return err
	}
	defer release()
	if full == "." {
		return nil
	}
	current := ""
	for _, segment := range splitPortable(full) {
		if current == "" {
			current = segment
		} else {
			current = path.Join(current, segment)
		}
		info, statErr := t.root.fs.Lstat(nativePath(current))
		if os.IsNotExist(statErr) {
			if mkdirErr := t.root.fs.Mkdir(nativePath(current), mode); mkdirErr != nil && !os.IsExist(mkdirErr) {
				return wrap(ErrIO, "transaction-mkdir-all", current, "create root-relative directory", mkdirErr)
			}
			info, statErr = t.root.fs.Lstat(nativePath(current))
		}
		if statErr != nil {
			return wrap(ErrIO, "transaction-mkdir-all", current, "inspect root-relative directory", statErr)
		}
		if !isPlainDirectory(info) {
			return fail(ErrUnsafeEntry, "transaction-mkdir-all", current, "path component must be a plain directory")
		}
	}
	return nil
}

// Walk returns a deterministic point-in-time traversal rooted at relative.
// It rejects symlinks, reparse-like irregular entries, devices, and sockets.
func (t *Transaction) Walk(relative string) ([]TreeEntry, error) {
	return t.WalkExcluding(relative, nil)
}

// WalkExcluding is Walk with caller-declared subtrees left out. excluded
// receives each canonical entry path below the root before the entry is
// inspected; an excluded entry is neither returned nor descended into, so
// entries inside it are never classified or opened. The root is never
// excluded.
func (t *Transaction) WalkExcluding(relative string, excluded func(string) bool) ([]TreeEntry, error) {
	full, release, err := t.beginPath("transaction-walk", relative, true)
	if err != nil {
		return nil, err
	}
	defer release()
	entries := make([]TreeEntry, 0, 16)
	if err := t.walk(full, &entries, excluded); err != nil {
		return nil, err
	}
	return entries, nil
}

func (t *Transaction) walk(full string, entries *[]TreeEntry, excluded func(string) bool) error {
	if err := t.requirePlainParents(full); err != nil {
		return err
	}
	info, err := t.root.fs.Lstat(nativePath(full))
	if err != nil {
		return wrap(ErrIO, "transaction-walk", full, "inspect tree entry", err)
	}
	if !isPlainDirectory(info) && !isPlainRegular(info) {
		return fail(ErrUnsafeEntry, "transaction-walk", full, "tree may contain only plain directories and regular files")
	}
	*entries = append(*entries, TreeEntry{Path: full, Info: info})
	if isPlainRegular(info) {
		return nil
	}
	return t.walkDirectory(full, info, entries, excluded)
}

func (t *Transaction) walkDirectory(full string, info os.FileInfo, entries *[]TreeEntry, excluded func(string) bool) error {
	directory, err := t.root.fs.Open(nativePath(full))
	if err != nil {
		return wrap(ErrIO, "transaction-walk", full, "open tree directory", err)
	}
	defer func() { _ = directory.Close() }()
	opened, err := directory.Stat()
	if err != nil {
		return wrap(ErrIO, "transaction-walk", full, "stat opened tree directory", err)
	}
	if !isPlainDirectory(opened) || !os.SameFile(info, opened) {
		return fail(ErrRootChanged, "transaction-walk", full, "directory changed while it was opened")
	}
	children, err := directory.ReadDir(-1)
	if err != nil {
		return wrap(ErrIO, "transaction-walk", full, "read tree directory", err)
	}
	sort.Slice(children, func(i, j int) bool { return children[i].Name() < children[j].Name() })
	for _, child := range children {
		canonical, err := portableChildPath(full, child.Name(), "transaction-walk")
		if err != nil {
			return err
		}
		if excluded != nil && excluded(canonical) {
			continue
		}
		if err := t.walk(canonical, entries, excluded); err != nil {
			return err
		}
	}
	after, err := directory.Stat()
	if err != nil {
		return wrap(ErrIO, "transaction-walk", full, "restat opened tree directory", err)
	}
	current, err := t.root.fs.Lstat(nativePath(full))
	if err != nil {
		return wrap(ErrIO, "transaction-walk", full, "reinspect tree directory path", err)
	}
	if !isPlainDirectory(after) || !isPlainDirectory(current) || !os.SameFile(opened, after) || !os.SameFile(opened, current) {
		return fail(ErrRootChanged, "transaction-walk", full, "tree directory changed during traversal")
	}
	return nil
}

// RemoveRegularFile removes one previously observed regular entry. It never
// recursively removes a replacement directory. Callers serialize governed
// writers with the existing output lock; this observation is not a lock
// against arbitrary filesystem writers.
func (t *Transaction) RemoveRegularFile(relative string, expected os.FileInfo) error {
	full, release, err := t.beginPath("transaction-remove-file", relative, false)
	if err != nil {
		return err
	}
	defer release()
	if expected == nil || !isPlainRegular(expected) {
		return fail(ErrUnsafeEntry, "transaction-remove-file", full, "expected identity must be a regular file")
	}
	if err := t.requirePlainParents(full); err != nil {
		return err
	}
	current, err := t.root.fs.Lstat(nativePath(full))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return wrap(ErrIO, "transaction-remove-file", full, "inspect file before removal", err)
	}
	if !isPlainRegular(current) || !os.SameFile(expected, current) {
		return fail(ErrRootChanged, "transaction-remove-file", full, "observed regular file was replaced")
	}
	if err := t.root.fs.Remove(nativePath(full)); err != nil {
		return wrap(ErrIO, "transaction-remove-file", full, "remove observed regular file", err)
	}
	return nil
}

// RemoveTree removes a private plain tree beneath the held root. It never
// follows links and verifies each directory handle against its name before
// removing that name. The root itself (.) cannot be removed.
func (t *Transaction) RemoveTree(relative string) error {
	full, release, err := t.beginPath("transaction-remove-tree", relative, false)
	if err != nil {
		return err
	}
	defer release()
	return t.removeTree(full)
}

func (t *Transaction) removeTree(full string) error {
	if err := t.requirePlainParents(full); err != nil {
		return err
	}
	info, err := t.root.fs.Lstat(nativePath(full))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return wrap(ErrIO, "transaction-remove-tree", full, "inspect tree entry", err)
	}
	if isPlainRegular(info) {
		if err := t.root.fs.Remove(nativePath(full)); err != nil {
			return wrap(ErrIO, "transaction-remove-tree", full, "remove regular file", err)
		}
		return nil
	}
	if !isPlainDirectory(info) {
		return fail(ErrUnsafeEntry, "transaction-remove-tree", full, "cleanup tree may contain only plain directories and regular files")
	}
	return t.removeDirectory(full, info)
}

func (t *Transaction) removeDirectory(full string, info os.FileInfo) error {
	directory, err := t.root.fs.Open(nativePath(full))
	if err != nil {
		return wrap(ErrIO, "transaction-remove-tree", full, "open cleanup directory", err)
	}
	opened, err := directory.Stat()
	if err != nil {
		_ = directory.Close()
		return wrap(ErrIO, "transaction-remove-tree", full, "stat cleanup directory", err)
	}
	if !isPlainDirectory(opened) || !os.SameFile(info, opened) {
		_ = directory.Close()
		return fail(ErrRootChanged, "transaction-remove-tree", full, "cleanup directory changed while it was opened")
	}
	children, err := directory.ReadDir(-1)
	if err != nil {
		_ = directory.Close()
		return wrap(ErrIO, "transaction-remove-tree", full, "read cleanup directory", err)
	}
	sort.Slice(children, func(i, j int) bool { return children[i].Name() < children[j].Name() })
	for _, child := range children {
		childPath, err := portableChildPath(full, child.Name(), "transaction-remove-tree")
		if err != nil {
			_ = directory.Close()
			return err
		}
		if err := t.removeTree(childPath); err != nil {
			_ = directory.Close()
			return err
		}
	}
	after, err := directory.Stat()
	closeErr := directory.Close()
	if err != nil {
		return wrap(ErrIO, "transaction-remove-tree", full, "restat cleanup directory", err)
	}
	if closeErr != nil {
		return wrap(ErrIO, "transaction-remove-tree", full, "close cleanup directory", closeErr)
	}
	current, err := t.root.fs.Lstat(nativePath(full))
	if err != nil {
		return wrap(ErrIO, "transaction-remove-tree", full, "reinspect cleanup directory path", err)
	}
	if !isPlainDirectory(after) || !isPlainDirectory(current) || !os.SameFile(opened, after) || !os.SameFile(opened, current) {
		return fail(ErrRootChanged, "transaction-remove-tree", full, "cleanup directory changed before removal")
	}
	if err := t.root.fs.Remove(nativePath(full)); err != nil {
		return wrap(ErrIO, "transaction-remove-tree", full, "remove empty cleanup directory", err)
	}
	return nil
}

func portableChildPath(parent, name, op string) (string, error) {
	child := name
	if parent != "." {
		child = path.Join(parent, name)
	}
	canonical, err := validatePortablePath(child, false)
	if err != nil {
		return "", wrap(ErrInvalidPath, op, child, "tree entry name is not portable", err)
	}
	return canonical, nil
}
