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
}

// CopyInput is everything a copy consists of. SealedKey is the repository
// passphrase encrypted to the owner's recovery key; it is empty when the owner
// has not set up recovery, and SealedTo names that key. RecoverySets are
// encrypted recovery set files.
type CopyInput struct {
	Repository   string
	SealedKey    []byte
	SealedTo     string
	RecoverySets []string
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

	result := Copy{APIVersion: copyAPIVersion, RepositoryID: repositoryID, Recoverable: len(input.SealedKey) != 0, SealedTo: input.SealedTo}
	var source map[string]blob
	for pass := 0; ; pass++ {
		var vanished bool
		var added int64
		source, added, vanished, err = copyPass(ctx, drive, root, target, input.Repository)
		result.AddedBytes += added
		if err != nil {
			return Copy{}, err
		}
		if !vanished {
			break
		}
		// Kopia cleaned up while this pass ran; the next one sees the result.
		if pass == 4 {
			return Copy{}, errors.New("the backup kept changing while it was copied; the next run continues")
		}
	}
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
	if result.FreeBytes, err = freeBytes(root); err != nil {
		return Copy{}, err
	}
	result.CompletedAt = time.Now().UTC().Truncate(time.Second)
	record, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return Copy{}, err
	}
	if err := writeSmall(drive, path.Join(base, copyRecordName), record); err != nil {
		return Copy{}, fmt.Errorf("finish the copy: %w", err)
	}
	return result, nil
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

func copyPass(ctx context.Context, drive *os.Root, root, target, repository string) (map[string]blob, int64, bool, error) {
	before, err := listBlobs(os.DirFS(repository))
	if err != nil {
		return nil, 0, false, fmt.Errorf("list the backup: %w", err)
	}
	source, err := listBlobs(os.DirFS(repository))
	if err != nil {
		return nil, 0, false, fmt.Errorf("list the backup: %w", err)
	}
	for name := range source {
		if _, known := before[name]; !known && !isDataBlob(name) {
			delete(source, name) // refers to data written after this listing
		}
	}
	existing, err := listTarget(drive, target)
	if err != nil {
		return nil, 0, false, fmt.Errorf("list the copy: %w", err)
	}
	var missing []string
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
		return nil, 0, false, err
	}
	if needed > free-spaceReserve {
		return nil, 0, false, fmt.Errorf("the drive is too full: the copy needs %s more, %s is free", FormatBytes(needed+spaceReserve), FormatBytes(free))
	}
	var added int64
	vanished := false
	for _, name := range missing {
		if err := ctx.Err(); err != nil {
			return nil, added, false, fmt.Errorf("the copy was interrupted and continues with the next run: %w", err)
		}
		err := copyBlob(drive, path.Join(target, name), filepath.Join(repository, filepath.FromSlash(name)))
		if errors.Is(err, errVanished) {
			vanished = true
			delete(source, name)
			continue
		}
		if err != nil {
			return nil, added, false, fmt.Errorf("copy to the drive: %w", err)
		}
		added += source[name].size
	}
	return source, added, vanished, nil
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

// writeFile installs a file only after its content reached the drive.
func writeFile(drive *os.Root, target string, modTime time.Time, write func(io.Writer) error) error {
	directory := path.Dir(target)
	if err := drive.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	partial := path.Join(directory, partialName)
	output, err := drive.OpenFile(partial, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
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
		if have, err := drive.ReadFile(target); err == nil && bytes.Equal(have, content) {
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

If the homelab is lost, connect this drive to a Linux computer with Docker and
the stackkit command, and have your recovery key ready:

  stackkit drive list
  stackkit drive restore <drive> --to <empty folder> --key-file <recovery key file>

This writes the newest backup of every application into that folder. Without
the recovery key nobody can read this copy, and kombify cannot restore it.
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

// FindCopies returns the complete copies below root, newest first.
func FindCopies(root string) ([]StoredCopy, error) {
	drive, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = drive.Close() }()
	entries, err := fs.ReadDir(drive.FS(), copyDirectory)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var copies []StoredCopy
	for _, entry := range entries {
		base := path.Join(copyDirectory, entry.Name())
		raw, err := drive.ReadFile(path.Join(base, copyRecordName))
		if err != nil {
			continue // no complete copy
		}
		stored := StoredCopy{Repository: path.Join(base, repositoryDirectory)}
		if json.Unmarshal(raw, &stored.Copy) != nil || stored.APIVersion != copyAPIVersion || stored.RepositoryID != entry.Name() {
			continue
		}
		stored.sealedKey, _ = drive.ReadFile(path.Join(base, sealedKeyName))
		copies = append(copies, stored)
	}
	slices.SortFunc(copies, func(a, b StoredCopy) int { return b.CompletedAt.Compare(a.CompletedAt) })
	return copies, nil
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
