package hostdrive

import (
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

// scanTree walks in lexical order. The tree hash commits to every name,
// type, permission, owner, size and full file hash, including empty folders.
// Only the binding's own marker changes identity on the new disk.
func scanTree(ctx context.Context, root, out *os.Root, hashFiles bool) (int64, string, error) {
	type directory struct {
		name     string
		uid, gid int
		mode     fs.FileMode
		modified time.Time
	}
	var dirs []directory
	tree := sha256.New()
	var total int64
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("%w: %w", ErrSourceUnreadable, err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := entry.Info()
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
		}
		if !hashFiles {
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
					if err := out.Mkdir(name, 0700); err != nil {
						return err
					}
				}
				dirs = append(dirs, directory{name, uid, gid, info.Mode().Perm(), info.ModTime()})
			}
			return nil
		}
		digest, err := hashOrCopy(root, out, name, info, uid, gid)
		if err != nil {
			return err
		}
		fmt.Fprintf(tree, "%d %x\n", info.Size(), digest)
		return nil
	})
	if err != nil {
		return 0, "", err
	}
	// Grant the original owner access only after populating each directory.
	// A source directory may be readable yet deny writes to its owner.
	for _, dir := range slices.Backward(dirs) {
		if err := out.Chown(dir.name, dir.uid, dir.gid); err != nil {
			return 0, "", err
		}
		if err := out.Chmod(dir.name, dir.mode); err != nil {
			return 0, "", err
		}
		if err := out.Chtimes(dir.name, time.Now(), dir.modified); err != nil {
			return 0, "", err
		}
	}
	return total, fmt.Sprintf("%x", tree.Sum(nil)), nil
}

func hashOrCopy(root, out *os.Root, name string, info fs.FileInfo, uid, gid int) ([]byte, error) {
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

func (m migrationSession) copyTree(ctx context.Context) error {
	in, err := openData(m.Source)
	if err != nil {
		return errors.Join(ErrSourceUnreadable, err)
	}
	defer in.Close()
	drive, err := os.OpenRoot(m.Destination.MountPoint)
	if err != nil {
		return err
	}
	defer drive.Close()
	folder := path.Base(m.Destination.Path)
	if err := drive.Mkdir(folder, 0700); err != nil {
		return err
	}
	// Only journal ownership after an exclusive mkdir. A collision must
	// never authorize rollback to delete someone else's directory.
	if err := m.save(StageCopyAndVerify, m.Source, true); err != nil {
		return err
	}
	out, err := drive.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer out.Close()
	marker, err := json.Marshal(noteOf(m.Destination))
	if err != nil {
		return err
	}
	if err := writeSmall(out, bindingMarkerName, marker); err != nil {
		return err
	}
	size, digest, err := scanTree(ctx, in, out, true)
	if err != nil {
		return err
	}
	if size != m.SourceBytes {
		return errors.New("source size changed while writers were paused")
	}
	m.SHA256 = digest
	if err := flushFilesystem(m.Destination.MountPoint); err != nil {
		return err
	}
	// Independently read the copy before exposing it even to the client check.
	return m.checkDigest(ctx, m.Destination)
}
