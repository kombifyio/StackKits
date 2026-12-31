package hostdrive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	sdImportAPIVersion = "stackkit.sd-import/v1"
	sdImportFolder     = ".kombify-import"
	sdImportIndexName  = "index.json"
	sdImportPartial    = ".kombify-importing"
)

// SDImport copies the files of a memory card into a binding. The card is only
// read: nothing on it is deleted, renamed or changed, also not after a
// complete import.
type SDImport struct {
	// OwnerApproved is the owner's consent to copy this card. Without it
	// nothing is read beyond the check of the destination.
	OwnerApproved bool
	// Source is the folder the card is mounted at, read-only.
	Source string
	// Destination is the binding the files go to. Its drive is checked before
	// the first byte is read from the card and again before every file.
	Destination Binding
	// Folder is where below the binding the files go, such as "import".
	Folder string
}

// SDImportResult counts what one import did.
type SDImportResult struct {
	APIVersion string `json:"apiVersion"`
	// Imported are files that were new, Duplicates files the destination held
	// already, from this card or any other.
	Imported      int   `json:"imported"`
	Duplicates    int   `json:"duplicates"`
	ImportedBytes int64 `json:"importedBytes"`
	// Failed names every file that was not copied and why. The card still
	// holds each of them.
	Failed []SDImportFailure `json:"failed,omitempty"`
}

// SDImportFailure is one file that was not copied.
type SDImportFailure struct {
	File   string `json:"file"`
	Reason string `json:"reason"`
}

type sdImportIndex struct {
	APIVersion string `json:"apiVersion"`
	// Files maps the SHA-256 of a file to where it was stored and its size.
	Files map[string]sdImportEntry `json:"files"`
}

type sdImportEntry struct {
	File  string `json:"file"`
	Bytes int64  `json:"bytes"`
}

// ImportSD copies every file of the card that the destination does not hold
// yet. Files are told apart by their content, so importing a card again, or a
// second card with the same pictures, adds nothing. Each file appears whole
// under its name or not at all, and only after the bytes on the drive were
// read back and compared. A failure of the drive stops the import; what was
// copied before stays valid and the next run continues.
func (h BindingHost) ImportSD(ctx context.Context, request SDImport) (SDImportResult, error) {
	result := SDImportResult{APIVersion: sdImportAPIVersion}
	destination := request.Destination
	if !request.OwnerApproved {
		return result, errors.New("the card is copied only after the owner agreed to it")
	}
	if destination.ReadOnly || destination.Path == "" || !destination.onDrive() && destination.VolumeID != VolumeServer {
		return result, errors.New("the destination takes no files")
	}
	if request.Folder == "" || !filepath.IsLocal(filepath.FromSlash(request.Folder)) || strings.HasPrefix(path.Base(request.Folder), ".") {
		return result, errors.New("the import needs a folder below the destination")
	}
	// The destination first: a card is not read for a drive that is not there.
	if check := h.Check(destination); check.Health != BindingHealthy {
		return result, &BindingError{Binding: destination, Check: check}
	}
	source, err := filepath.EvalSymlinks(request.Source)
	if err != nil {
		return result, fmt.Errorf("read the card: %w", err)
	}
	target, err := filepath.EvalSymlinks(destination.Path)
	if err != nil {
		return result, fmt.Errorf("open the destination: %w", err)
	}
	if source == target || strings.HasPrefix(source+string(filepath.Separator), target+string(filepath.Separator)) ||
		strings.HasPrefix(target+string(filepath.Separator), source+string(filepath.Separator)) {
		return result, errors.New("the card and the destination are the same place")
	}
	card, err := os.OpenRoot(source)
	if err != nil {
		return result, fmt.Errorf("read the card: %w", err)
	}
	defer func() { _ = card.Close() }()
	drive, err := os.OpenRoot(target)
	if err != nil {
		return result, fmt.Errorf("open the destination: %w", err)
	}
	defer func() { _ = drive.Close() }()
	folder := path.Clean(filepath.ToSlash(request.Folder))
	if err := drive.MkdirAll(path.Join(folder, sdImportFolder), 0o755); err != nil { // #nosec G301 -- the application reads what was imported.
		return result, fmt.Errorf("write to the destination: %w", err)
	}
	indexName := path.Join(folder, sdImportFolder, sdImportIndexName)
	index := loadSDImportIndex(drive, indexName)
	free := h.facts().FreeBytes

	var stop error
	walkErr := fs.WalkDir(card.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			result.Failed = append(result.Failed, SDImportFailure{File: name, Reason: "could not be read: " + err.Error()})
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		// Links and devices are not files of the owner; a card has none.
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			result.Failed = append(result.Failed, SDImportFailure{File: name, Reason: "could not be read: " + err.Error()})
			return nil
		}
		sum, err := hashFile(ctx, card, name)
		if err != nil {
			result.Failed = append(result.Failed, SDImportFailure{File: name, Reason: "could not be read: " + err.Error()})
			return nil
		}
		if known, ok := index.Files[sum]; ok && holdsFile(ctx, drive, path.Join(folder, known.File), known.Bytes, sum) {
			result.Duplicates++
			return nil
		}
		// The drive is looked at again before each file: it can be pulled, fill
		// up or turn read-only in the middle of a card.
		if check := h.Check(destination); check.Health != BindingHealthy {
			stop = &BindingError{Binding: destination, Check: check}
			return fs.SkipAll
		}
		if room, err := free(target); err != nil || room-spaceReserve < info.Size() {
			stop = &BindingError{Binding: destination, Check: BindingCheck{Health: BindingFull, Reason: "the drive has no room for the next file", FreeBytes: room}}
			return fs.SkipAll
		}
		stored, added, err := storeImported(ctx, card, drive, name, folder, sum, info)
		if err != nil {
			// What the drive refused says more than the copy itself.
			if check := h.Check(destination); check.Health != BindingHealthy {
				stop = &BindingError{Binding: destination, Check: check}
				return fs.SkipAll
			}
			result.Failed = append(result.Failed, SDImportFailure{File: name, Reason: err.Error()})
			return nil
		}
		index.Files[sum] = sdImportEntry{File: stored, Bytes: info.Size()}
		if added {
			result.Imported++
			result.ImportedBytes += info.Size()
		} else {
			result.Duplicates++
		}
		return nil
	})
	// The index is kept also after a stop: what is on the drive is on the drive.
	saveErr := saveSDImportIndex(drive, indexName, index)
	if stop == nil && walkErr == nil && saveErr == nil && len(result.Failed) == 0 {
		return result, nil
	}
	if len(result.Failed) != 0 && stop == nil && walkErr == nil {
		stop = fmt.Errorf("%d files were not copied; the card still holds them", len(result.Failed))
	}
	return result, errors.Join(stop, walkErr, saveErr)
}

func loadSDImportIndex(drive *os.Root, name string) sdImportIndex {
	index := sdImportIndex{APIVersion: sdImportAPIVersion, Files: map[string]sdImportEntry{}}
	raw, err := drive.ReadFile(name)
	var read sdImportIndex
	// A lost or damaged index costs time, not duplicates: every entry is
	// compared with the file before it counts, and a file that is found under
	// its name with the same content is recognised again.
	if err == nil && json.Unmarshal(raw, &read) == nil && read.APIVersion == sdImportAPIVersion && read.Files != nil {
		index.Files = read.Files
	}
	return index
}

func saveSDImportIndex(drive *os.Root, name string, index sdImportIndex) error {
	raw, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return err
	}
	return writeSmall(drive, name, append(raw, '\n'))
}

func hashFile(ctx context.Context, root *os.Root, name string) (string, error) {
	file, err := root.Open(name) // opened for reading only
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, contextReader{ctx, file}); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// holdsFile reports whether the file is there with exactly this content. The
// size is compared first; the content is read only when it matches.
func holdsFile(ctx context.Context, drive *os.Root, name string, size int64, sum string) bool {
	info, err := drive.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		return false
	}
	stored, err := hashFile(ctx, drive, name)
	return err == nil && stored == sum
}

// storeImported writes one file of the card below folder and returns the name
// it has there. A name that is taken by other content gets the start of the
// hash added, so nothing is ever replaced.
func storeImported(ctx context.Context, card, drive *os.Root, name, folder, sum string, info fs.FileInfo) (stored string, added bool, err error) {
	stored = name
	for attempt := 0; ; attempt++ {
		existing, statErr := drive.Lstat(path.Join(folder, stored))
		if errors.Is(statErr, os.ErrNotExist) {
			break
		}
		if statErr != nil {
			return "", false, statErr
		}
		if existing.Mode().IsRegular() && holdsFile(ctx, drive, path.Join(folder, stored), info.Size(), sum) {
			return stored, false, nil // imported before the index knew it
		}
		if attempt == 1 {
			return "", false, fmt.Errorf("the name %s is taken at the destination", stored)
		}
		extension := path.Ext(name)
		stored = strings.TrimSuffix(name, extension) + "-" + sum[:12] + extension
	}
	target := path.Join(folder, stored)
	directory := path.Dir(target)
	if err := drive.MkdirAll(directory, 0o755); err != nil { // #nosec G301 -- the application reads what was imported.
		return "", false, err
	}
	partial := path.Join(directory, sdImportPartial)
	if err := drive.Remove(partial); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	defer func() {
		if err != nil {
			_ = drive.Remove(partial)
		}
	}()
	input, err := card.Open(name) // opened for reading only
	if err != nil {
		return "", false, err
	}
	defer func() { _ = input.Close() }()
	output, err := drive.OpenFile(partial, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o644) // #nosec G302 -- the application reads what was imported.
	if err != nil {
		return "", false, err
	}
	read := sha256.New()
	_, err = io.Copy(output, io.TeeReader(contextReader{ctx, input}, read))
	if err = errors.Join(err, output.Sync()); err == nil {
		// Read back from the disk, not from memory.
		_ = dropCached(output)
	}
	if err = errors.Join(err, output.Close()); err != nil {
		return "", false, err
	}
	if hex.EncodeToString(read.Sum(nil)) != sum {
		return "", false, errors.New("the card gave different bytes the second time it was read")
	}
	if written, err := hashFile(ctx, drive, partial); err != nil || written != sum {
		return "", false, errors.Join(errors.New("the destination does not hold the bytes that were written"), err)
	}
	if modified := info.ModTime(); !modified.IsZero() {
		_ = drive.Chtimes(partial, time.Now(), modified) // the day the picture was taken
	}
	// Link refuses a name that appeared meanwhile; a rename would replace it.
	// Drives without links (FAT) get a rename after one more look.
	if linkErr := drive.Link(partial, target); linkErr == nil {
		_ = drive.Remove(partial)
	} else if errors.Is(linkErr, os.ErrExist) {
		return "", false, fmt.Errorf("the name %s was taken while the file was copied", stored)
	} else {
		if _, statErr := drive.Lstat(target); !errors.Is(statErr, os.ErrNotExist) {
			return "", false, fmt.Errorf("the name %s was taken while the file was copied", stored)
		}
		if err = drive.Rename(partial, target); err != nil {
			return "", false, err
		}
	}
	if synced, openErr := drive.Open(directory); openErr == nil {
		_ = synced.Sync()
		_ = synced.Close()
	}
	return stored, true, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}
