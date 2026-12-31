package hostdrive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"slices"
	"time"
)

type treeScan struct {
	out        *os.Root
	hashes     map[string][]byte
	hash, live bool
	copied     func(int64) error
}

// scanTree walks in lexical order. The tree hash commits to every name,
// type, permission, owner, size and full file hash, including empty folders.
// Only the binding's own marker changes identity on the new disk.
func scanTree(ctx context.Context, root *os.Root, scan treeScan) (int64, int64, string, error) {
	out := scan.out
	type directory struct {
		name     string
		uid, gid int
		mode     fs.FileMode
		modified time.Time
	}
	var dirs []directory
	tree := sha256.New()
	var total, count int64
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if scan.live && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrSourceUnreadable, err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := entry.Info()
		if scan.live && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrSourceUnreadable, err)
		}
		if name == bindingMarkerName && info.Mode().IsRegular() {
			return nil
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("cannot safely migrate special file %q", name)
		}
		if info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
			return fmt.Errorf("unsupported special permissions at %q", name)
		}
		if !info.IsDir() {
			if info.Size() < 0 || info.Size() > math.MaxInt64-total {
				return errors.New("source size overflow")
			}
			total += info.Size()
			count++
		}
		if !scan.hash {
			return nil
		}
		uid, gid, err := migrationOwner(info)
		if err != nil {
			return err
		}
		fmt.Fprintf(tree, "%q %d %d %d\n", name, info.Mode(), uid, gid)
		if info.IsDir() {
			if out != nil {
				if name != "." {
					if err := out.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
						return err
					}
				}
				if !scan.live {
					dirs = append(dirs, directory{name, uid, gid, info.Mode().Perm(), info.ModTime()})
				}
			}
			return nil
		}
		digest, err := scan.file(root, name, info, uid, gid)
		if scan.live && (errors.Is(err, os.ErrNotExist) || errors.Is(err, io.ErrUnexpectedEOF)) {
			return nil
		}
		if err != nil {
			return err
		}
		if scan.live {
			scan.hashes[name] = digest
		}
		fmt.Fprintf(tree, "%d %x\n", info.Size(), digest)
		return nil
	})
	if err != nil {
		return 0, 0, "", err
	}
	// Grant the original owner access only after populating each directory.
	// A source directory may be readable yet deny writes to its owner.
	for _, dir := range slices.Backward(dirs) {
		if err := out.Chown(dir.name, dir.uid, dir.gid); err != nil {
			return 0, 0, "", err
		}
		if err := out.Chmod(dir.name, dir.mode); err != nil {
			return 0, 0, "", err
		}
		if err := out.Chtimes(dir.name, time.Now(), dir.modified); err != nil {
			return 0, 0, "", err
		}
	}
	return total, count, fmt.Sprintf("%x", tree.Sum(nil)), nil
}

// Never depend on mtime or a persisted byte offset. A torn copy and a
// same-length edit with a preserved timestamp both need a content comparison.
func (scan treeScan) file(root *os.Root, name string, info fs.FileInfo, uid, gid int) ([]byte, error) {
	if scan.out != nil {
		old, err := scan.out.Lstat(name)
		if err == nil {
			if !old.Mode().IsRegular() {
				return nil, ErrChanged
			}
			ou, og, err := migrationOwner(old)
			if err != nil {
				return nil, err
			}
			if old.Size() == info.Size() && old.Mode() == info.Mode() && ou == uid && og == gid {
				a, err := hashOrCopy(root, nil, name, info, uid, gid, nil)
				if err != nil {
					return nil, err
				}
				// Use the digest produced by this live copy. After a crash
				// read the stage again. The final verification always reads it.
				b, ok := scan.hashes[name]
				if !ok {
					b, err = hashOrCopy(scan.out, nil, name, old, uid, gid, nil)
				}
				if err != nil {
					return nil, err
				}
				if bytes.Equal(a, b) {
					if !old.ModTime().Equal(info.ModTime()) {
						err = scan.out.Chtimes(name, time.Now(), info.ModTime())
					}
					return a, err
				}
			}
			if err := scan.out.Remove(name); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	return hashOrCopy(root, scan.out, name, info, uid, gid, scan.copied)
}

type copyProgress func(int64) error

func (p copyProgress) Write(b []byte) (int, error) { return len(b), p(int64(len(b))) }

func hashOrCopy(root, out *os.Root, name string, info fs.FileInfo, uid, gid int, copied copyProgress) ([]byte, error) {
	file, err := root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSourceUnreadable, err)
	}
	defer file.Close()
	current, err := file.Stat()
	if err != nil || !os.SameFile(info, current) {
		return nil, errors.Join(ErrSourceUnreadable, err)
	}
	sum := sha256.New()
	var target *os.File
	var writer io.Writer = sum
	if out != nil {
		target, err = out.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, err
		}
		writer = io.MultiWriter(sum, target)
		if copied != nil {
			writer = io.MultiWriter(writer, copied)
		}
	}
	n, err := io.Copy(writer, file)
	if target != nil {
		if err == nil {
			err = target.Chown(uid, gid)
		}
		if err == nil {
			err = target.Chmod(info.Mode().Perm())
		}
		if err == nil {
			err = target.Sync()
		}
		if err == nil {
			err = dropCached(target)
		}
		err = errors.Join(err, target.Close())
		if err == nil {
			err = out.Chtimes(name, time.Now(), info.ModTime())
		}
	}
	if err != nil {
		return nil, err
	}
	if n != info.Size() {
		return nil, io.ErrUnexpectedEOF
	}
	return sum.Sum(nil), nil
}

// prepareStage also completes an interrupted marker write. Only a journalled,
// empty directory can be claimed when there is no marker.
func (m migrationSession) prepareStage() error {
	drive, err := os.OpenRoot(m.Destination.MountPoint)
	if err != nil {
		return err
	}
	defer drive.Close()
	folder := path.Base(m.Destination.Path)
	if m.Stage == StagePreflight {
		if err := drive.Mkdir(folder, 0700); err != nil {
			return err
		}
		// Never journal ownership before exclusive mkdir succeeds.
		if err := m.save(StagePreCopy, m.Source, true); err != nil {
			return err
		}
	}
	info, err := drive.Lstat(folder)
	if err != nil || !info.IsDir() {
		return errors.Join(ErrChanged, err)
	}
	out, err := drive.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer out.Close()
	if info, err := out.Lstat(bindingMarkerName); err == nil {
		if !info.Mode().IsRegular() {
			return ErrChanged
		}
		// openData validates the marker's contents before any tree operation.
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	entries, err := fs.ReadDir(out.FS(), ".")
	if err != nil || len(entries) != 0 {
		return errors.Join(ErrChanged, err)
	}
	marker, err := json.Marshal(noteOf(m.Destination))
	if err != nil {
		return err
	}
	if err := writeSmall(out, bindingMarkerName, marker); err != nil {
		return err
	}
	return flushFilesystem(m.Destination.MountPoint)
}

// Only called on a marked, never activated stage. Prune deleted entries and
// type changes first, so replacements can reuse the released space.
func pruneStage(ctx context.Context, in, out *os.Root) error {
	return fs.WalkDir(out.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == bindingMarkerName {
			return nil
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return ErrChanged
		}
		want, err := in.Lstat(name)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if want == nil || want.IsDir() != d.IsDir() {
			if err := out.RemoveAll(name); err != nil {
				return err
			}
			if d.IsDir() {
				return fs.SkipDir
			}
		} else if d.IsDir() {
			return out.Chmod(name, 0700)
		}
		return nil
	})
}
