package hostdrive

// On a backup drive the copy of the backup is a mirror of the repository of the
// server, which only ever holds what that repository holds. The home record
// therefore lies beside it in a small repository of its own, like the photos:
// same passphrase, same sealed key, and the mirror never deletes it. A record
// stays as long as the copy holds its backup: only a finished copy removes
// records, so any number of interrupted ones leave the last whole home alone.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
)

const (
	homeRecordDirectory = "home-record"
	// operationTag names the run of the backup that wrote a snapshot.
	operationTag = "tag:stackkit.operation"
)

// driveRepository opens a repository folder on a drive as `offsite`. Without
// write it is mounted read-only. The container has no network.
func driveRepository(folder string, passphrase []byte, write bool, image string, log io.Writer, mounts ...string) (repository, error) {
	mount, err := bindMount(folder, "/repository", !write)
	if err != nil {
		return repository{}, err
	}
	script := `offsite() { kopia "$@"; }
offsite repository connect filesystem --path /repository --readonly --no-persist-credentials >&2
`
	if write {
		script = `identity="--override-hostname=kombify --override-username=` + offsiteRecordUser + `"
offsite() { kopia "$@"; }
action=create
if [ -e /repository/` + formatBlob + ` ]; then action=connect; fi
offsite repository "$action" filesystem --path /repository $identity --no-persist-credentials >&2
offsite policy set --global --keep-latest 1000000 >&2
`
	}
	return repository{open: script,
		kopia: kopiaRun{image: image, passphrase: passphrase, mounts: append([]string{mount}, mounts...), log: log, limited: !write}}, nil
}

// DriveHomeRecord is what a home record is made of and stored with.
type DriveHomeRecord struct {
	// Repository is the backup of this server, or the copy of it on the drive.
	Repository string
	Passphrase []byte
	// Runs holds the operation tags of every backup run that completed. A run
	// writes one snapshot for each of its tags.
	Runs [][]string
	// Read returns the settings and keys of this server. They are cleared here.
	Read func(now time.Time) ([]byte, error)
}

// StoreDriveHomeRecord puts the settings and keys of this server on the drive
// below root, for the newest finished backup of the server. It runs before the
// files are copied: the copy then never holds a finished backup that arrived
// without its record. A backup that has a record keeps it, because what the
// home became later does not belong to it. It returns the time of the record,
// or zero when the server has no finished backup yet.
func StoreDriveHomeRecord(ctx context.Context, root string, input DriveHomeRecord, image string, log io.Writer) (time.Time, error) {
	format, err := os.ReadFile(filepath.Join(input.Repository, formatBlob))
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read the backup: %w", err)
	}
	repositoryID, err := parseRepositoryID(format)
	if err != nil {
		return time.Time{}, err
	}
	local, err := driveRepository(input.Repository, input.Passphrase, false, image, log)
	if err != nil {
		return time.Time{}, err
	}
	snapshots, err := local.list(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("read the backup: %w", err)
	}
	newest, members := newestWholeRun(snapshots, input.Runs)
	if len(members) == 0 {
		return time.Time{}, nil
	}

	drive, err := os.OpenRoot(root)
	if err != nil {
		return time.Time{}, fmt.Errorf("open the drive: %w", err)
	}
	defer func() { _ = drive.Close() }()
	base := path.Join(copyDirectory, repositoryID)
	// The record is the first thing a run writes, so what an interrupted copy
	// left goes before it.
	if err := removeLeftovers(drive, root, base); err != nil {
		return time.Time{}, fmt.Errorf("remove what an interrupted copy left on the drive: %w", err)
	}
	folder := path.Join(base, homeRecordDirectory)
	if err := drive.MkdirAll(folder, 0o700); err != nil {
		return time.Time{}, fmt.Errorf("write to the drive: %w", err)
	}
	records, err := driveRepository(filepath.Join(root, filepath.FromSlash(folder)), input.Passphrase, true, image, log)
	if err != nil {
		return time.Time{}, err
	}
	stored, err := records.list(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("read the settings and keys on the drive: %w", err)
	}
	if index := slices.IndexFunc(stored, func(s offsiteSnapshot) bool { return s.Tags["tag:copy"] == newest.ID && s.wholeRecord() }); index >= 0 {
		return stored[index].StartTime.UTC(), nil
	}
	now := time.Now().UTC().Truncate(time.Second)
	record, err := input.Read(now)
	defer clear(record)
	if err != nil {
		return time.Time{}, err
	}
	if err := storeHomeRecord(ctx, records, OffsiteCopy{SnapshotAt: newest.StartTime.UTC(), SnapshotID: newest.ID}, record, now, members...); err != nil {
		return time.Time{}, err
	}
	return now, nil
}

// wholeRecord reports whether a record on a drive arrived in full and names the
// snapshots of its run, as every one does. Kopia takes an input that was cut off
// for a complete one.
func (s offsiteSnapshot) wholeRecord() bool {
	return s.Tags["tag:bytes"] == strconv.FormatInt(s.RootEntry.Summary.Size, 10) &&
		slices.Contains(strings.Split(s.Tags["tag:members"], ","), s.Tags["tag:copy"])
}

// newestWholeRun returns the last snapshot of the newest run whose snapshots
// are all still there, and the identifiers of all of them. Volumes can be kept
// for different times, so an older run may have lost some.
func newestWholeRun(snapshots []offsiteSnapshot, runs [][]string) (offsiteSnapshot, []string) {
	var newest offsiteSnapshot
	var members []string
	for _, run := range runs {
		var last offsiteSnapshot
		var ids []string
		for _, operation := range run {
			index := slices.IndexFunc(snapshots, func(s offsiteSnapshot) bool { return operation != "" && s.Tags[operationTag] == operation })
			if index < 0 {
				ids = nil
				break
			}
			ids = append(ids, snapshots[index].ID)
			if snapshots[index].StartTime.After(last.StartTime) {
				last = snapshots[index]
			}
		}
		if len(ids) != 0 && last.StartTime.After(newest.StartTime) {
			newest, members = last, ids
		}
	}
	return newest, members
}

// RemoveOutdatedHomeRecords removes the records whose backup is no longer in
// the finished copy on the drive below root.
func RemoveOutdatedHomeRecords(ctx context.Context, root string, copied Copy, passphrase []byte, image string, log io.Writer) error {
	base := filepath.Join(root, copyDirectory, copied.RepositoryID)
	mirror, err := driveRepository(filepath.Join(base, repositoryDirectory), passphrase, false, image, log)
	if err != nil {
		return err
	}
	data, err := mirror.list(ctx)
	if err != nil || len(data) == 0 {
		return err
	}
	records, err := driveRepository(filepath.Join(base, homeRecordDirectory), passphrase, true, image, log)
	if err != nil {
		return err
	}
	stored, err := records.list(ctx)
	if err != nil {
		return err
	}
	var outdated []string
	for _, record := range stored {
		if !slices.ContainsFunc(data, func(s offsiteSnapshot) bool { return s.ID == record.Tags["tag:copy"] }) {
			outdated = append(outdated, record.ID)
		}
	}
	if len(outdated) == 0 || len(outdated) == len(stored) {
		return nil
	}
	_, err = records.run(ctx, `offsite snapshot delete "$@" --delete >&2`, outdated...)
	return err
}

// DriveStore reads lost homes back from a mounted drive.
type DriveStore struct {
	root string
	// copies are the folders the recovery key opens, with their passphrases.
	copies map[string][]byte
	// checked are the repository folders that hold only files.
	checked map[string]bool
	// Unreadable names copies that open but cannot be read.
	Unreadable []string
}

// OpenDrive opens every copy below root that the owner's recovery key opens.
// The caller closes the store, which wipes the keys.
func OpenDrive(root string, recovery age.Identity) (*DriveStore, error) {
	found, err := FindCopies(root)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, errors.New("this drive holds no complete backup copy")
	}
	store := &DriveStore{root: root, copies: map[string][]byte{}, checked: map[string]bool{}}
	refused := errors.New("this copy holds no key for the owner's recovery key, so only the server that wrote it can read it")
	for _, stored := range found {
		if len(stored.sealedKey) == 0 {
			continue
		}
		passphrase, err := openKey(stored.sealedKey, recovery)
		if err != nil {
			refused = err
			continue
		}
		store.copies[path.Dir(stored.Repository)] = passphrase
	}
	if len(store.copies) == 0 {
		return nil, refused
	}
	return store, nil
}

// Close wipes the keys.
func (s *DriveStore) Close() {
	for _, passphrase := range s.copies {
		clear(passphrase)
	}
}

func (s *DriveStore) open(place, directory, image string, log io.Writer, mounts ...string) (repository, error) {
	name := path.Join(place, directory)
	if !s.checked[name] {
		if err := onlyFiles(s.root, name); err != nil {
			return repository{}, err
		}
		s.checked[name] = true
	}
	return driveRepository(filepath.Join(s.root, filepath.FromSlash(name)), s.copies[place], false, image, log, mounts...)
}

// holds reports whether a copy has a repository of this kind, without following
// a link off the drive.
func (s *DriveStore) holds(place, directory string) (bool, error) {
	drive, err := os.OpenRoot(s.root)
	if err != nil {
		return false, err
	}
	defer func() { _ = drive.Close() }()
	// Anything in the folder counts: a repository that lost its first file has
	// to be reported and not skipped.
	entries, err := readFolder(drive, path.Join(place, directory))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return len(entries) != 0, err
}

func (s *DriveStore) snapshots(ctx context.Context, place, directory, image string) ([]offsiteSnapshot, error) {
	repo, err := s.open(place, directory, image, io.Discard)
	if err != nil {
		return nil, err
	}
	return repo.list(ctx)
}

// Homes lists what the drive holds, the newest copy first.
func (s *DriveStore) Homes(ctx context.Context, image string) ([]StoredHome, error) {
	var homes []StoredHome
	var failures error
	s.Unreadable = nil
	for place := range s.copies {
		data, err := s.snapshots(ctx, place, repositoryDirectory, image)
		var records []offsiteSnapshot
		recorded := false
		if err == nil {
			recorded, err = s.holds(place, homeRecordDirectory)
		}
		if err == nil && recorded {
			records, err = s.snapshots(ctx, place, homeRecordDirectory, image)
			records = slices.DeleteFunc(records, func(r offsiteSnapshot) bool { return !r.wholeRecord() })
		}
		if err != nil {
			failures = errors.Join(failures, err)
			s.Unreadable = append(s.Unreadable, err.Error())
		}
		// Data that can be read still counts: without its records it is listed
		// as files only.
		for _, home := range homesOf(data, records) {
			home.place = place
			for i := range home.folders {
				home.folders[i].place = place + "/" + repositoryDirectory
			}
			homes = append(homes, home)
		}
	}
	if len(homes) == 0 && failures != nil {
		return nil, failures
	}
	slices.SortStableFunc(homes, func(a, b StoredHome) int {
		if order := b.CopiedAt.Compare(a.CopiedAt); order != 0 {
			return order
		}
		return strings.Compare(a.place, b.place)
	})
	return homes, nil
}

// Record reads the settings and keys that belong to the copy. The caller
// clears them.
func (s *DriveStore) Record(ctx context.Context, home StoredHome, image string) ([]byte, error) {
	if home.record == "" {
		return nil, errNoHomeRecord
	}
	repo, err := s.open(home.place, homeRecordDirectory, image, io.Discard)
	if err != nil {
		return nil, err
	}
	return readHomeRecord(ctx, repo, home)
}

// Photos returns the newest copy of every photo library of the home, by Docker
// volume.
func (s *DriveStore) Photos(ctx context.Context, home StoredHome, image string) (map[string]StoredFolder, error) {
	found, err := s.holds(home.place, librariesDirectory)
	if err != nil || !found {
		return nil, err
	}
	snapshots, err := s.snapshots(ctx, home.place, librariesDirectory, image)
	if err != nil {
		return nil, err
	}
	libraries := newestLibraries(snapshots)
	for volume, folder := range libraries {
		folder.place = home.place + "/" + librariesDirectory
		libraries[volume] = folder
	}
	return libraries, nil
}

// RestoreFolder writes one folder of a copy into target.
func (s *DriveStore) RestoreFolder(ctx context.Context, folder StoredFolder, target, image string, log io.Writer) error {
	place, directory := path.Split(folder.place)
	place = path.Clean(place)
	if _, ok := s.copies[place]; !ok {
		return errors.New("this folder is not on the opened drive: " + strconv.Quote(folder.Source))
	}
	return restoreFolder(ctx, folder, target, func(mount string) (repository, error) {
		return s.open(place, directory, image, log, mount)
	})
}
