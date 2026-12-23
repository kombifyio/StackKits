package hostdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	copyAPIVersion = "stackkit.drive-backup-copy/v1"
	// copyDirectory is the one folder this package writes on a backup drive.
	copyDirectory       = "kombify-backup"
	repositoryDirectory = "repository"
	recoveryDirectory   = "recovery-set"
	copyRecordName      = "copy.json"
	sealedKeyName       = "repository-key.age"
	noteName            = "READ-ME.txt"
	formatBlob          = "kopia.repository.f"
	partialName         = ".partial"
	// checkedName stands next to a copy whose every file was read back and
	// compared. It goes away before anything is written.
	checkedName = "copy-checked"
	// spaceReserve stays free so the drive is never filled to the last byte.
	spaceReserve = 512 << 20
)

// Copy is one complete copy of the backup repository on a drive.
type Copy struct {
	APIVersion   string    `json:"apiVersion"`
	RepositoryID string    `json:"repositoryId"`
	CompletedAt  time.Time `json:"completedAt"`
	Files        int       `json:"files"`
	Bytes        int64     `json:"bytes"`
	// AddedBytes is what this run wrote.
	AddedBytes int64 `json:"addedBytes"`
	FreeBytes  int64 `json:"freeBytes"`
	// Recoverable is true when the drive alone, with the owner's recovery key,
	// is enough to read the copy after the server is gone.
	Recoverable bool `json:"recoverable"`
	// SealedTo names the recovery key that opens the copy. It is empty for a copy
	// from before StackKits recorded it.
	SealedTo string `json:"sealedTo,omitempty"`
	// HomeRecordAt is when the settings and keys of the server were stored next
	// to the copy. Without them only the files come back.
	HomeRecordAt time.Time `json:"homeRecordAt,omitzero"`
}

// CopyInput is everything a copy consists of. SealedKey is the repository
// passphrase encrypted to the owner's recovery key; it is empty when the owner
// has not set up recovery, and SealedTo names that key. RecoverySets are
// encrypted recovery set files. HomeRecordAt is when the settings and keys of
// the server were stored on the drive before this copy, zero when they were not.
type CopyInput struct {
	Repository   string
	SealedKey    []byte
	SealedTo     string
	RecoverySets []string
	HomeRecordAt time.Time
	// Recheck compares every file already on the drive with the backup. A copy
	// that was interrupted is always compared.
	Recheck bool
}

type blob struct {
	size    int64
	modTime time.Time
}

// HasRepository reports whether the server has a backup to copy at all.
func HasRepository(repository string) bool {
	_, err := os.Stat(filepath.Join(repository, formatBlob))
	return !errors.Is(err, os.ErrNotExist)
}

// CopyRepository brings the copy below root up to date with the live
// repository. Kopia only ever adds immutable files and removes old ones, so
// nothing has to stop: index files are listed before the data files they refer
// to, and data is written before the indexes. An interrupted copy continues
// where it stopped, and the previous complete copy stays readable meanwhile.
//
// Name and size do not prove that a drive kept a file. What this run wrote, and
// after an interruption every file, is read back from the drive before the copy
// counts as complete.
func CopyRepository(ctx context.Context, root string, input CopyInput) (Copy, error) {
	format, err := os.ReadFile(filepath.Join(input.Repository, formatBlob))
	if errors.Is(err, os.ErrNotExist) {
		return Copy{}, errors.New("this server has no backup to copy yet")
	}
	if err != nil {
		return Copy{}, fmt.Errorf("read the backup: %w", err)
	}
	repositoryID, err := parseRepositoryID(format)
	if err != nil {
		return Copy{}, err
	}
	drive, err := os.OpenRoot(root)
	if err != nil {
		return Copy{}, fmt.Errorf("open the drive: %w", err)
	}
	defer func() { _ = drive.Close() }()
	base := path.Join(copyDirectory, repositoryID)
	target := path.Join(base, repositoryDirectory)
	if err := removeLeftovers(drive, root, base); err != nil {
		return Copy{}, fmt.Errorf("remove what an interrupted copy left on the drive: %w", err)
	}
	if err := drive.MkdirAll(target, 0o700); err != nil {
		return Copy{}, fmt.Errorf("write to the drive: %w", err)
	}
	if len(input.RecoverySets) != 0 {
		if err := drive.MkdirAll(path.Join(base, recoveryDirectory), 0o700); err != nil {
			return Copy{}, fmt.Errorf("write to the drive: %w", err)
		}
	}
	// The folders reach the drive before the first file: NTFS does not repair
	// half-written folders after a drive was pulled.
	if err := createFolders(drive, root, target, input.Repository); err != nil {
		return Copy{}, fmt.Errorf("write to the drive: %w", err)
	}

	result := Copy{APIVersion: copyAPIVersion, RepositoryID: repositoryID, Recoverable: len(input.SealedKey) != 0, SealedTo: input.SealedTo, HomeRecordAt: input.HomeRecordAt}
	source, added, err := copyBlobs(ctx, drive, root, base, input)
	if err != nil {
		return Copy{}, err
	}
	result.AddedBytes = added
	for _, item := range source {
		result.Files++
		result.Bytes += item.size
	}
	if err := prune(drive, target, input.Repository, source); err != nil {
		return Copy{}, fmt.Errorf("remove outdated files from the copy: %w", err)
	}
	if err := writeRecovery(drive, base, input); err != nil {
		return Copy{}, fmt.Errorf("write the recovery files to the drive: %w", err)
	}
	if err := proveCopy(ctx, drive, root, base, input); err != nil {
		return Copy{}, fmt.Errorf("check the copy: %w", err)
	}
	if result.FreeBytes, err = freeBytes(root); err != nil {
		return Copy{}, err
	}
	result.CompletedAt = time.Now().UTC().Truncate(time.Second)
	if err := writeCopyRecord(drive, result); err != nil {
		return Copy{}, fmt.Errorf("finish the copy: %w", err)
	}
	return result, nil
}

// writeCopyRecord writes what makes a copy complete.
func writeCopyRecord(drive *os.Root, record Copy) error {
	content, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	return writeSmall(drive, path.Join(copyDirectory, record.RepositoryID, copyRecordName), content)
}

// RecordHomeStored adds to a complete copy when the settings and keys of the
// server arrived, for those that were stored only after the files.
func RecordHomeStored(root string, written Copy, at time.Time) (Copy, error) {
	drive, err := os.OpenRoot(root)
	if err != nil {
		return written, fmt.Errorf("open the drive: %w", err)
	}
	defer func() { _ = drive.Close() }()
	stored := written
	stored.HomeRecordAt = at
	if err := writeCopyRecord(drive, stored); err != nil {
		return written, fmt.Errorf("finish the copy: %w", err)
	}
	return stored, nil
}

// removeLeftovers deletes the unfinished files of an interrupted copy and
// flushes that, before any other file can get their space. Reusing such a file
// later frees space that a pulled drive may have given to another file.
func removeLeftovers(drive *os.Root, root, base string) error {
	leftovers := []string{path.Join(copyDirectory, partialName)}
	for _, folder := range []string{base, path.Join(base, recoveryDirectory), path.Join(base, repositoryDirectory)} {
		err := fs.WalkDir(drive.FS(), folder, func(name string, entry fs.DirEntry, err error) error {
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return nil
			case err != nil:
				return err
			case entry.IsDir() && name != folder && folder != path.Join(base, repositoryDirectory):
				return fs.SkipDir // the photos next to the copy belong to Kopia
			case path.Base(name) == partialName:
				leftovers = append(leftovers, name)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return removeFlushed(drive, root, leftovers...)
}

// removeFlushed deletes files and flushes the drive when any of them was there.
func removeFlushed(drive *os.Root, root string, names ...string) error {
	removed := false
	for _, name := range names {
		err := drive.Remove(name)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		removed = removed || err == nil
	}
	if !removed {
		return nil
	}
	return flushFilesystem(root)
}

// copyBlobs repeats copying and comparing until every file of the repository is
// on the drive as it is on the server.
func copyBlobs(ctx context.Context, drive *os.Root, root, base string, input CopyInput) (map[string]blob, int64, error) {
	target, marker := path.Join(base, repositoryDirectory), path.Join(base, checkedName)
	known := !input.Recheck
	if _, err := drive.Lstat(marker); errors.Is(err, os.ErrNotExist) {
		known = false
	} else if err != nil {
		return nil, 0, err
	}
	var total int64
	proven, damaged := map[string]bool{}, 0
	for pass := 0; ; pass++ {
		source, missing, err := planPass(drive, root, target, input.Repository)
		if err != nil {
			return nil, total, err
		}
		if known && pass == 0 {
			for name := range source {
				proven[name] = true
			}
		}
		if len(missing) != 0 || !known {
			// From here on the files on the drive are only as good as the next check.
			if err := removeFlushed(drive, root, marker); err != nil {
				return nil, total, fmt.Errorf("write to the drive: %w", err)
			}
		}
		for _, name := range missing {
			delete(proven, name)
		}
		added, vanished, err := copyPass(ctx, drive, target, input.Repository, source, missing)
		total += added
		if err != nil {
			return nil, total, err
		}
		different, err := compareBlobs(ctx, drive, root, target, input.Repository, source, proven)
		if err != nil {
			return nil, total, fmt.Errorf("read the copy back: %w", err)
		}
		if !vanished && different == 0 {
			return source, total, nil
		}
		// The first run after an interruption may find damaged files. A drive that
		// also loses what was written anew cannot hold a backup.
		if different != 0 {
			if damaged++; damaged == 3 {
				return nil, total, errors.New("the drive does not keep what is written to it; use another drive")
			}
		}
		// Kopia cleaned up while this pass ran; the next one sees the result.
		if pass == 4 {
			return nil, total, errors.New("the backup kept changing while it was copied; the next run continues")
		}
	}
}

// compareBlobs reads every file that is not proven yet from the drive itself,
// compares it with the server and removes the ones that differ or cannot be
// read. It returns how many those were.
func compareBlobs(ctx context.Context, drive *os.Root, root, target, repository string, source map[string]blob, proven map[string]bool) (int, error) {
	if err := flushFilesystem(root); err != nil {
		return 0, err
	}
	var different []string
	for name, item := range source {
		if proven[name] {
			continue
		}
		same, err := compareBlob(ctx, drive, path.Join(target, name), filepath.Join(repository, filepath.FromSlash(name)), item)
		if err != nil {
			return 0, err
		}
		if same {
			proven[name] = true
		} else {
			different = append(different, path.Join(target, name))
		}
	}
	return len(different), removeFlushed(drive, root, different...)
}

func compareBlob(ctx context.Context, drive *os.Root, target, source string, item blob) (bool, error) {
	original, err := os.Open(source) // #nosec G304 -- a file of the governed repository volume.
	if errors.Is(err, os.ErrNotExist) {
		return true, nil // removed meanwhile; the next run drops it from the drive
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = original.Close() }()
	info, err := original.Stat()
	if err != nil {
		return false, err
	}
	if info.Size() != item.size || !info.ModTime().Equal(item.modTime) {
		return true, nil // replaced meanwhile; the next run copies the new one
	}
	return sameContent(ctx, drive, target, original)
}

// sameContent reports whether the drive returns exactly what want holds. A file
// that cannot be read from the drive differs; only a failure of want is an error.
func sameContent(ctx context.Context, drive *os.Root, target string, want io.Reader) (bool, error) {
	file, err := drive.Open(target)
	if err != nil {
		return false, nil // an unreadable file is the finding
	}
	defer func() { _ = file.Close() }()
	if err := dropCached(file); err != nil {
		return false, err
	}
	expected, stored := make([]byte, 1<<20), make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return false, fmt.Errorf("the copy was interrupted and continues with the next run: %w", err)
		}
		size, err := io.ReadFull(want, expected)
		ended := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
		if err != nil && !ended {
			return false, err
		}
		if _, err := io.ReadFull(file, stored[:size]); err != nil || !bytes.Equal(expected[:size], stored[:size]) {
			return false, nil
		}
		if ended {
			rest, err := file.Read(stored[:1])
			return rest == 0 && errors.Is(err, io.EOF), nil
		}
	}
}

// proveCopy looks at the files that open the copy and at the file system below
// all of it, and only then marks the copy as checked.
func proveCopy(ctx context.Context, drive *os.Root, root, base string, input CopyInput) error {
	if err := flushFilesystem(root); err != nil {
		return err
	}
	if len(input.SealedKey) != 0 {
		same, err := sameContent(ctx, drive, path.Join(base, sealedKeyName), bytes.NewReader(input.SealedKey))
		if err == nil && !same {
			err = errors.New("the drive does not return the key file as it was written; use another drive")
		}
		if err != nil {
			return err
		}
	}
	if err := checkMountedFAT(ctx, root); err != nil {
		return err
	}
	if _, err := drive.Lstat(path.Join(base, checkedName)); err == nil {
		return nil
	}
	return writeSmall(drive, path.Join(base, checkedName), []byte("Every file of this copy was read back and compared.\n"))
}

// createFolders makes every folder the copy needs and flushes the drive.
func createFolders(drive *os.Root, root, target, repository string) error {
	blobs, err := listBlobs(os.DirFS(repository))
	if err != nil {
		return err
	}
	for name := range blobs {
		if err := drive.MkdirAll(path.Join(target, path.Dir(name)), 0o700); err != nil {
			return err
		}
	}
	return flushFilesystem(root)
}

func parseRepositoryID(format []byte) (string, error) {
	var header struct {
		UniqueID []byte `json:"uniqueID"`
	}
	if err := json.Unmarshal(format, &header); err != nil || len(header.UniqueID) < 8 {
		return "", errors.New("the backup repository has no readable identity")
	}
	return fmt.Sprintf("%x", header.UniqueID[:8]), nil
}

func isDataBlob(name string) bool {
	id := strings.ReplaceAll(name, "/", "")
	return strings.HasPrefix(id, "p") || strings.HasPrefix(id, "q")
}

func isFormatBlob(name string) bool { return strings.HasPrefix(name, "kopia.") }

// planPass lists the repository and what the drive lacks of it, in the order in
// which it has to be written.
func planPass(drive *os.Root, root, target, repository string) (source map[string]blob, missing []string, _ error) {
	before, err := listBlobs(os.DirFS(repository))
	if err != nil {
		return nil, nil, fmt.Errorf("list the backup: %w", err)
	}
	source, err = listBlobs(os.DirFS(repository))
	if err != nil {
		return nil, nil, fmt.Errorf("list the backup: %w", err)
	}
	for name := range source {
		if _, known := before[name]; !known && !isDataBlob(name) {
			delete(source, name) // refers to data written after this listing
		}
	}
	existing, err := listTarget(drive, target)
	if err != nil {
		return nil, nil, fmt.Errorf("list the copy: %w", err)
	}
	var needed int64
	for name, item := range source {
		if have, ok := existing[name]; ok && have.size == item.size && (isDataBlob(name) || sameTime(have.modTime, item.modTime)) {
			continue
		}
		missing = append(missing, name)
		needed += item.size
	}
	// Data, then indexes, then the files that make the copy openable.
	rank := func(name string) int {
		switch {
		case isDataBlob(name):
			return 0
		case isFormatBlob(name):
			return 2
		default:
			return 1
		}
	}
	slices.SortFunc(missing, func(a, b string) int {
		if order := rank(a) - rank(b); order != 0 {
			return order
		}
		return strings.Compare(a, b)
	})
	free, err := freeBytes(root)
	if err != nil {
		return nil, nil, err
	}
	if needed > free-spaceReserve {
		return nil, nil, fmt.Errorf("the drive is too full: the copy needs %s more, %s is free", FormatBytes(needed+spaceReserve), FormatBytes(free))
	}
	return source, missing, nil
}

// copyPass writes the missing files. One that Kopia removed meanwhile leaves
// source, and vanished asks for another pass.
func copyPass(ctx context.Context, drive *os.Root, target, repository string, source map[string]blob, missing []string) (added int64, vanished bool, _ error) {
	for _, name := range missing {
		if err := ctx.Err(); err != nil {
			return added, false, fmt.Errorf("the copy was interrupted and continues with the next run: %w", err)
		}
		err := copyBlob(drive, path.Join(target, name), filepath.Join(repository, filepath.FromSlash(name)))
		if errors.Is(err, errVanished) {
			vanished = true
			delete(source, name)
			continue
		}
		if err != nil {
			return added, false, fmt.Errorf("copy to the drive: %w", err)
		}
		added += source[name].size
	}
	return added, vanished, nil
}

// sameTime allows for the two-second clock of FAT filesystems.
func sameTime(a, b time.Time) bool { return a.Sub(b).Abs() <= 2*time.Second }

// listBlobs returns every finished repository file by its slash path. Kopia
// writes new files under a temporary name first.
func listBlobs(repository fs.FS) (map[string]blob, error) {
	blobs := map[string]blob{}
	err := fs.WalkDir(repository, ".", func(name string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // removed between listing and reading
		}
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() || !strings.HasSuffix(name, ".f") && path.Base(name) != ".shards" {
			return nil
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		blobs[name] = blob{size: info.Size(), modTime: info.ModTime()}
		return nil
	})
	return blobs, err
}

func listTarget(drive *os.Root, target string) (map[string]blob, error) {
	directory, err := drive.OpenRoot(target)
	if err != nil {
		return nil, err
	}
	defer func() { _ = directory.Close() }()
	return listBlobs(directory.FS())
}

var errVanished = errors.New("source file was removed")

func copyBlob(drive *os.Root, target, source string) error {
	input, err := os.Open(source) // #nosec G304 -- a file of the governed repository volume.
	if errors.Is(err, os.ErrNotExist) {
		return errVanished
	}
	if err != nil {
		return err
	}
	defer func() { _ = input.Close() }()
	info, err := input.Stat()
	if err != nil {
		return err
	}
	return writeFile(drive, target, info.ModTime(), func(output io.Writer) error {
		written, err := io.Copy(output, input)
		if err == nil && written != info.Size() {
			err = io.ErrUnexpectedEOF
		}
		return err
	})
}

// writeFile installs a file only after its content reached the drive. It never
// writes into a file that is there already.
func writeFile(drive *os.Root, target string, modTime time.Time, write func(io.Writer) error) error {
	directory := path.Dir(target)
	if err := drive.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	partial := path.Join(directory, partialName)
	if err := drive.Remove(partial); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	output, err := drive.OpenFile(partial, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := errors.Join(write(output), output.Sync(), output.Close()); err != nil {
		_ = drive.Remove(partial)
		return err
	}
	if !modTime.IsZero() {
		if err := drive.Chtimes(partial, modTime, modTime); err != nil {
			return err
		}
	}
	return drive.Rename(partial, target)
}

func writeSmall(drive *os.Root, target string, content []byte) error {
	return writeFile(drive, target, time.Time{}, func(output io.Writer) error {
		_, err := output.Write(content)
		return err
	})
}

// prune removes files the live repository dropped, indexes before the data they
// refer to, so an interruption never leaves an index without its data. Losing
// most of the live repository at once is damage, not cleanup, so the copy then
// keeps them. When Kopia replaced an index while the copy ran, the next run
// cleans up: its replacement is not on the drive yet.
func prune(drive *os.Root, target, repository string, source map[string]blob) error {
	gone := func(name string) bool {
		_, err := os.Lstat(filepath.Join(repository, filepath.FromSlash(name)))
		return errors.Is(err, os.ErrNotExist)
	}
	for name := range source {
		if !isDataBlob(name) && gone(name) {
			return nil
		}
	}
	existing, err := listTarget(drive, target)
	if err != nil {
		return err
	}
	var extra []string
	var extraBytes, total int64
	for name, item := range existing {
		total += item.size
		if _, ok := source[name]; ok {
			continue
		}
		if !gone(name) {
			continue
		}
		extra = append(extra, name)
		extraBytes += item.size
	}
	if extraBytes > total/2 {
		return nil
	}
	slices.SortFunc(extra, func(a, b string) int {
		if isDataBlob(a) != isDataBlob(b) {
			if isDataBlob(b) {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	for _, name := range extra {
		if err := drive.Remove(path.Join(target, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func writeRecovery(drive *os.Root, base string, input CopyInput) error {
	if len(input.SealedKey) != 0 {
		if err := writeSmall(drive, path.Join(base, sealedKeyName), input.SealedKey); err != nil {
			return err
		}
	}
	for _, source := range input.RecoverySets {
		content, err := os.ReadFile(source) // #nosec G304 -- encrypted recovery sets this CLI wrote.
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		target := path.Join(base, recoveryDirectory, filepath.Base(source))
		if have, err := readSmall(drive, target); err == nil && bytes.Equal(have, content) {
			continue
		}
		if err := writeSmall(drive, target, content); err != nil {
			return err
		}
	}
	return writeSmall(drive, path.Join(copyDirectory, noteName), []byte(recoveryNote))
}

const recoveryNote = `This folder is a backup copy of a kombify homelab.

It is encrypted. Do not rename, move or delete anything in it; the homelab
keeps it up to date by itself whenever this drive is connected.

If the homelab is lost, connect this drive to a Linux server with Docker and
the stackkit command, and have your recovery key ready:

  stackkit drive list

The whole home comes back on a new, empty server. Run these in an empty
folder; the first one only shows what the drive holds:

  stackkit drive restore <drive> --preview --key-file <recovery key file>
  stackkit drive restore <drive> --owner-approve --key-file <recovery key file>

Only the files, into a folder, also on a computer that is not the new server:

  stackkit drive restore <drive> --to <empty folder> --key-file <recovery key file>

Without the recovery key nobody can read this copy, and kombify cannot restore
it.
`

// StoredCopy is a complete copy found on a drive.
type StoredCopy struct {
	Copy
	Repository string // folder of the repository, relative to the drive
	sealedKey  []byte
}

// FindLibraries returns the folder with the photos of the newest copy.
func FindLibraries(root string) (string, error) {
	copies, err := FindCopies(root)
	if err != nil {
		return "", err
	}
	for _, stored := range copies {
		folder := filepath.Join(root, filepath.FromSlash(path.Join(path.Dir(stored.Repository), librariesDirectory)))
		if _, err := os.Stat(filepath.Join(folder, formatBlob)); err == nil {
			return folder, nil
		}
	}
	return "", errors.New("the drive holds no copy of the photos")
}

// CopiedRepository is the folder below root that a copy was written to.
func (c Copy) CopiedRepository(root string) string {
	return filepath.Join(root, copyDirectory, c.RepositoryID, repositoryDirectory)
}

// FindCopies returns the complete copies below root, newest first.
func FindCopies(root string) ([]StoredCopy, error) {
	drive, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = drive.Close() }()
	entries, err := readFolder(drive, copyDirectory)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var copies []StoredCopy
	for _, entry := range entries {
		base := path.Join(copyDirectory, entry.Name())
		raw, err := readSmall(drive, path.Join(base, copyRecordName))
		if err != nil {
			continue // no complete copy
		}
		stored := StoredCopy{Repository: path.Join(base, repositoryDirectory)}
		if json.Unmarshal(raw, &stored.Copy) != nil || stored.APIVersion != copyAPIVersion || stored.RepositoryID != entry.Name() {
			continue
		}
		stored.sealedKey, _ = readSmall(drive, path.Join(base, sealedKeyName))
		copies = append(copies, stored)
	}
	slices.SortFunc(copies, func(a, b StoredCopy) int { return b.CompletedAt.Compare(a.CompletedAt) })
	return copies, nil
}

// readFolder lists a folder on a drive. A pipe in its place would block.
func readFolder(drive *os.Root, name string) ([]fs.DirEntry, error) {
	info, err := drive.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s on the drive is damaged", path.Base(name))
	}
	return fs.ReadDir(drive.FS(), name)
}

// onlyFiles refuses a folder on a drive that holds anything but files and
// folders: Kopia would wait forever for a pipe.
func onlyFiles(root, name string) error {
	drive, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = drive.Close() }()
	return fs.WalkDir(drive.FS(), name, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && !entry.Type().IsRegular() {
			err = fmt.Errorf("%s on the drive is damaged", path.Base(name))
		}
		return err
	})
}

// readSmall reads one of the small files written next to a copy. Nobody has to
// trust a drive: a device file would block the read and a huge one fill the
// memory.
func readSmall(drive *os.Root, name string) ([]byte, error) {
	const limit = 1 << 20
	info, err := drive.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("%s on the drive is damaged", path.Base(name))
	}
	file, err := drive.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	return io.ReadAll(io.LimitReader(file, limit))
}

// FormatBytes prints a size the way drives are sold.
func FormatBytes(size int64) string {
	units := []string{"B", "kB", "MB", "GB", "TB"}
	value, unit := float64(max(size, 0)), 0
	for value >= 1000 && unit < len(units)-1 {
		value /= 1000
		unit++
	}
	if unit < 3 {
		return fmt.Sprintf("%.0f %s", value, units[unit])
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}
