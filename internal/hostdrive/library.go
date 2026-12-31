package hostdrive

import (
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
	"time"
)

const (
	// PlaceDrive, PlaceServer and PlaceOffsite say where the copy of a library is.
	PlaceDrive   = "drive"
	PlaceServer  = "server"
	PlaceOffsite = "offsite"

	librariesDirectory   = "libraries"
	libraryRecordFolder  = ".stackkit/backup-photos"
	libraryRecordName    = "copies.json"
	librarySourcePrefix  = "/library/"
	libraryServerFolder  = libraryRecordFolder + "/repository"
	libraryRecordVersion = "stackkit.photo-copies/v1"
	// serverSpaceReserve stays free on the server's own disk: applications need
	// room to work, and a full disk stops all of them.
	serverSpaceReserve = 10 << 30
)

// Library is a volume with photos. It can be larger than everything else on
// the server together, so it is copied on its own while its application keeps
// running. It never delays or breaks the backup of the other data.
type Library struct {
	App       string
	Component string
	Volume    string
	Folder    string
	// Excludes are folders below Folder that the backup policy leaves out.
	Excludes []string
	// Locate is set for a library outside its volume and returns its folder. It
	// fails while the drive is missing or another one: an empty folder there
	// must never pass for a library whose photos were deleted.
	Locate func() (string, error)
}

func (l Library) folder() (string, error) {
	folder := l.Folder
	if l.Locate != nil {
		var err error
		if folder, err = l.Locate(); err != nil {
			return "", err
		}
	}
	return filepath.EvalSymlinks(folder)
}

// LibraryCopy is what is known about the copy of one library.
type LibraryCopy struct {
	App     string `json:"app"`
	Volume  string `json:"volume"`
	Place   string `json:"place,omitempty"`
	DriveID string `json:"driveId,omitempty"`
	// Store is the repository an off-site copy lies in (OffsiteCopy.StoreID).
	// CompletedAt and Bytes speak of that one only.
	Store       string    `json:"store,omitempty"`
	CompletedAt time.Time `json:"completedAt,omitzero"`
	Bytes       int64     `json:"bytes,omitempty"`
	// LastError explains the last attempt when it failed.
	LastError string `json:"lastError,omitempty"`
	// Unfinished credits an interrupted copy for what it already stored.
	Unfinished *unfinishedCopy `json:"unfinished,omitempty"`
}

type unfinishedCopy struct {
	Place         string    `json:"place"`
	DriveID       string    `json:"driveId,omitempty"`
	StartedAt     time.Time `json:"startedAt"`
	StoredAtStart int64     `json:"storedAtStart"`
}

// LibraryStore is the Kopia repository a library is copied into.
type LibraryStore struct {
	Place, DriveID, Repository string
}

// ServerLibraryStore keeps the copy on the server's own disk. It protects
// against deletion and a broken update, not against a broken disk. It is a
// repository of its own, so the photos never end up in what the other backup
// copies to a drive or to another place.
func ServerLibraryStore(workspace string) (LibraryStore, error) {
	workspace, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return LibraryStore{}, err
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return LibraryStore{}, err
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(libraryServerFolder, 0o700); err != nil {
		return LibraryStore{}, err
	}
	return LibraryStore{Place: PlaceServer, Repository: filepath.Join(workspace, filepath.FromSlash(libraryServerFolder))}, nil
}

// HasServerCopies reports whether the server's own disk holds photo copies.
func HasServerCopies(workspace string) bool {
	_, err := os.Stat(filepath.Join(workspace, filepath.FromSlash(libraryServerFolder), formatBlob))
	return err == nil
}

// DriveLibraryStore keeps the copy only on the drive below root, so photos
// take no second share of the server's disk.
func DriveLibraryStore(root, driveID, repositoryID string) (LibraryStore, error) {
	drive, err := os.OpenRoot(root)
	if err != nil {
		return LibraryStore{}, err
	}
	defer func() { _ = drive.Close() }()
	folder := path.Join(copyDirectory, repositoryID, librariesDirectory)
	if err := drive.MkdirAll(folder, 0o700); err != nil {
		return LibraryStore{}, fmt.Errorf("write to the drive: %w", err)
	}
	return LibraryStore{Place: PlaceDrive, DriveID: driveID, Repository: filepath.Join(root, filepath.FromSlash(folder))}, nil
}

func (s LibraryStore) reserve() int64 {
	if s.Place == PlaceServer {
		return serverSpaceReserve
	}
	return spaceReserve
}

const libraryConnect = `identity="--override-hostname=kombify --override-username=photos"
if [ -e /repository/` + formatBlob + ` ]; then
  kopia repository connect filesystem --path /repository $identity --no-persist-credentials >&2
else
  kopia repository create filesystem --path /repository $identity --no-persist-credentials >&2
fi
`

// CopyLibraries brings the copy of every library up to date and records each
// outcome. One library without room does not keep another from being copied.
func CopyLibraries(ctx context.Context, workspace string, store LibraryStore, libraries []Library, passphrase []byte, image string, log io.Writer) error {
	copyAll := func() error {
		var failures error
		for _, library := range libraries {
			record := loadLibraryCopy(workspace, library.Volume)
			record.App, record.Volume = library.App, library.Volume
			err := copyLibrary(ctx, store, library, &record, passphrase, image, log, func() error {
				return saveLibraryCopy(workspace, record)
			})
			record.LastError = ""
			if err != nil {
				record.LastError = err.Error()
				failures = errors.Join(failures, fmt.Errorf("photos in %s: %w", library.Component, err))
			}
			if err := saveLibraryCopy(workspace, record); err != nil {
				return errors.Join(failures, err)
			}
		}
		if failures != nil || store.Place != PlaceDrive {
			return failures
		}
		return dropServerCopy(workspace)
	}
	for {
		err := withLock(workspace, libraryRecordFolder, copyAll)
		if store.Place != PlaceDrive || !errors.Is(err, ErrCopyRunning) {
			return err
		}
		// The drive was connected while a copy to the server's disk still runs.
		_, _ = fmt.Fprintln(log, "waiting for the running copy of the photos")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(15 * time.Second):
		}
	}
}

// dropServerCopy frees the server's disk after a run that brought every library
// onto the drive. A library whose only copy is still on the server, such as
// that of a removed application, keeps the repository.
func dropServerCopy(workspace string) error {
	for _, item := range LoadLibraryCopies(workspace) {
		if item.Place != PlaceDrive {
			return nil
		}
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return root.RemoveAll(libraryServerFolder)
}

func copyLibrary(ctx context.Context, store LibraryStore, library Library, record *LibraryCopy, passphrase []byte, image string, log io.Writer, saveStart func() error) error {
	folder, err := library.folder()
	if err != nil {
		return fmt.Errorf("read the photos: %w", err)
	}
	size, err := folderBytes(ctx, folder, library.Excludes)
	if err != nil {
		return fmt.Errorf("read the photos: %w", err)
	}
	stored, err := folderBytes(ctx, store.Repository, nil)
	if err != nil {
		return err
	}
	free, err := freeBytes(store.Repository)
	if err != nil {
		return err
	}
	missing := size
	if record.Place == store.Place && record.DriveID == store.DriveID {
		missing -= record.Bytes
	}
	if begun := record.Unfinished; begun != nil && begun.Place == store.Place && begun.DriveID == store.DriveID {
		missing -= max(0, stored-begun.StoredAtStart)
	} else {
		record.Unfinished = &unfinishedCopy{Place: store.Place, DriveID: store.DriveID, StartedAt: time.Now().UTC().Truncate(time.Second), StoredAtStart: stored}
	}
	if missing = max(0, missing); missing > free-store.reserve() {
		return store.noRoom(missing, free)
	}
	if err := saveStart(); err != nil {
		return err
	}
	repository, err := bindMount(store.Repository, "/repository", false)
	if err != nil {
		return err
	}
	source := librarySourcePrefix + library.Volume
	files, err := bindMount(folder, source, true)
	if err != nil {
		return err
	}
	args := []string{source}
	for _, exclude := range library.Excludes {
		args = append(args, "--add-ignore", "/"+exclude)
	}
	kopia := kopiaRun{image: image, passphrase: passphrase, mounts: []string{repository, files}, log: log}
	// One call cannot both clear the old exceptions and add new ones: Kopia then
	// only clears.
	const script = libraryConnect + `source="$1"; shift
kopia policy set "$source" --inherit=false --manual --clear-ignore --keep-latest 3 --keep-hourly 0 --keep-daily 7 --keep-weekly 4 --keep-monthly 6 --keep-annual 0 >&2
if [ "$#" -gt 0 ]; then kopia policy set "$source" "$@" >&2; fi
exec kopia snapshot create "$source" --json`
	// The estimate cannot know what else fills the disk during a long copy.
	guarded, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go store.guardSpace(guarded, stop)
	for attempt := 1; ; attempt++ {
		out, err := kopia.run(guarded, script, args...)
		if err == nil {
			err = completeSnapshot(out)
		}
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return fmt.Errorf("the copy was interrupted and continues with the next run: %w", ctx.Err())
		}
		if guarded.Err() != nil {
			return context.Cause(guarded)
		}
		// The application keeps working: a file it just moved fails once.
		if attempt == 2 {
			return fmt.Errorf("copy the photos: %w", err)
		}
	}
	if _, err := library.folder(); err != nil {
		return fmt.Errorf("the photos went away during the copy: %w", err)
	}
	record.Place, record.DriveID, record.Unfinished = store.Place, store.DriveID, nil
	record.CompletedAt, record.Bytes = time.Now().UTC().Truncate(time.Second), size
	return nil
}

func (s LibraryStore) noRoom(missing, free int64) error {
	if s.Place == PlaceServer {
		return fmt.Errorf("the disk of this server has no room for a copy: it needs %s, %s is free. Connect a drive and run `stackkit drive list`", FormatBytes(missing+s.reserve()), FormatBytes(free))
	}
	return fmt.Errorf("the drive is too full: the copy needs %s, %s is free", FormatBytes(missing+s.reserve()), FormatBytes(free))
}

// guardSpace stops a copy before it fills the disk for everything else.
func (s LibraryStore) guardSpace(ctx context.Context, stop context.CancelCauseFunc) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
		if free, err := freeBytes(s.Repository); err == nil && free < s.reserve()/2 {
			stop(s.noRoom(0, free))
			return
		}
	}
}

func completeSnapshot(out []byte) error {
	var snapshot struct {
		ID         string `json:"id"`
		Incomplete string `json:"incomplete"`
		RootEntry  struct {
			Summary struct {
				Failed int `json:"numFailed"`
			} `json:"summ"`
		} `json:"rootEntry"`
	}
	if err := json.Unmarshal(out, &snapshot); err != nil || snapshot.ID == "" {
		return errors.New("Kopia returned no snapshot")
	}
	if snapshot.Incomplete != "" || snapshot.RootEntry.Summary.Failed != 0 {
		return fmt.Errorf("%d files could not be read", snapshot.RootEntry.Summary.Failed)
	}
	return nil
}

// RestoreLibraries writes the newest copy of every library in repositories into
// an empty folder and names each expected library that did not come back.
// Nothing in use is touched.
func RestoreLibraries(ctx context.Context, repositories []string, expected []Library, passphrase []byte, to, image string, log io.Writer) ([]RestoredSource, error) {
	var sources []restoreSource
	for _, repository := range repositories {
		sources = append(sources, restoreSource{repository: repository, libraries: true})
	}
	restored, err := restoreNewest(ctx, sources, passphrase, to, image, log)
	for _, library := range expected {
		if !slices.ContainsFunc(restored, func(r RestoredSource) bool { return r.Source == librarySourcePrefix+library.Volume }) {
			err = errors.Join(err, fmt.Errorf("the photos in %s were not restored: they have no finished copy", library.Component))
		}
	}
	return restored, err
}

// ReturnLibraryFiles puts files a library no longer has back from its copy and
// reports when that copy was made. It never replaces or removes a file, so the
// application keeps running. Of all copies it reads the first one made after
// since: it follows the backup run of the data that was brought back. Without
// one it reads the newest copy before.
func ReturnLibraryFiles(ctx context.Context, repository string, library Library, since time.Time, passphrase []byte, image string, log io.Writer) (time.Time, error) {
	folder, err := library.folder()
	if err != nil {
		return time.Time{}, err
	}
	copies, err := bindMount(repository, "/repository", true)
	if err != nil {
		return time.Time{}, err
	}
	files, err := bindMount(folder, "/live", false)
	if err != nil {
		return time.Time{}, err
	}
	const connect = "kopia repository connect filesystem --path /repository --readonly --no-persist-credentials >&2\n"
	kopia := kopiaRun{image: image, passphrase: passphrase, mounts: []string{copies, files}, log: log}
	listing, err := kopia.run(ctx, connect+"exec kopia snapshot list --all --json")
	if err != nil {
		return time.Time{}, fmt.Errorf("read the copy: %w", err)
	}
	var snapshots []kopiaSnapshot
	if err := json.Unmarshal(listing, &snapshots); err != nil {
		return time.Time{}, errors.New("the snapshot list of the copy could not be read")
	}
	var chosen kopiaSnapshot
	for _, snapshot := range snapshots {
		if snapshot.Source.Path != librarySourcePrefix+library.Volume || snapshot.Incomplete != "" || !kopiaObjectID.MatchString(snapshot.ID) {
			continue
		}
		after, chosenAfter := !snapshot.EndTime.Before(since), !chosen.EndTime.Before(since)
		if chosen.ID == "" || (after && (!chosenAfter || snapshot.EndTime.Before(chosen.EndTime))) || (!after && !chosenAfter && snapshot.EndTime.After(chosen.EndTime)) {
			chosen = snapshot
		}
	}
	if chosen.ID == "" {
		return time.Time{}, errors.New("there is no finished copy")
	}
	size, err := folderBytes(ctx, folder, nil)
	if err != nil {
		return time.Time{}, err
	}
	free, err := freeBytes(folder)
	if err != nil {
		return time.Time{}, err
	}
	if missing := chosen.RootEntry.Summary.Size - size; missing > free-serverSpaceReserve {
		return time.Time{}, fmt.Errorf("the disk of this server has no room for them: they need %s, %s is free", FormatBytes(missing), FormatBytes(free))
	}
	// Kopia passes over a file it finds unchanged and stops at one the
	// application has written since (Immich's own marker files, at every
	// start). That one stays as it is; every other refusal counts. Files
	// appear whole or not at all: a later run would pass over half a photo.
	const restore = `kopia snapshot restore "$1" /live --skip-existing --no-overwrite-files --no-overwrite-symlinks --write-files-atomically --ignore-errors >/work/restore.log 2>&1 ||
	{ tail -n 3 /work/restore.log >&2; exit 1; }
! grep 'ignored error' /work/restore.log | grep -v 'it already exists on ' | head -n 3 | grep . >&2
`
	if _, err := kopia.run(ctx, connect+restore, chosen.ID); err != nil {
		return time.Time{}, err
	}
	return chosen.EndTime, nil
}

// LoadLibraryCopies returns what is known about every copied library.
func LoadLibraryCopies(workspace string) map[string]LibraryCopy {
	return loadCopies(workspace, libraryRecordFolder, libraryRecordName)
}

func loadCopies(workspace, folder, name string) map[string]LibraryCopy {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return map[string]LibraryCopy{}
	}
	defer func() { _ = root.Close() }()
	var record struct {
		APIVersion string                 `json:"apiVersion"`
		Libraries  map[string]LibraryCopy `json:"libraries"`
	}
	raw, err := root.ReadFile(path.Join(folder, name))
	if err != nil || json.Unmarshal(raw, &record) != nil || record.Libraries == nil {
		return map[string]LibraryCopy{} // the next copy writes it again
	}
	return record.Libraries
}

func loadLibraryCopy(workspace, volume string) LibraryCopy {
	return LoadLibraryCopies(workspace)[volume]
}

func saveLibraryCopy(workspace string, item LibraryCopy) error {
	return saveCopy(workspace, libraryRecordFolder, libraryRecordName, item)
}

func saveCopy(workspace, folder, name string, item LibraryCopy) error {
	copies := loadCopies(workspace, folder, name)
	copies[item.Volume] = item
	raw, err := json.MarshalIndent(map[string]any{"apiVersion": libraryRecordVersion, "libraries": copies}, "", "  ")
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return writeSmall(root, path.Join(folder, name), append(raw, '\n'))
}

func folderBytes(ctx context.Context, folder string, excludes []string) (int64, error) {
	if _, err := os.Stat(folder); err != nil {
		return 0, err
	}
	var total int64
	err := filepath.WalkDir(folder, func(name string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil // the application removed it meanwhile
		}
		if err != nil {
			return err
		}
		if entry.IsDir() && slices.ContainsFunc(excludes, func(exclude string) bool { return name == filepath.Join(folder, filepath.FromSlash(exclude)) }) {
			return fs.SkipDir
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}
