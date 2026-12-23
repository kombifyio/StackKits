package hostdrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"filippo.io/age"
)

// StoredHome is one copy of a home in an off-site store: the backup that was
// copied and, when they arrived, the settings and keys of its server.
type StoredHome struct {
	CopyID string
	// CopiedAt is when the backup was taken. RecordedAt is zero for a copy
	// without the settings and keys, which no server can be built from.
	CopiedAt, RecordedAt time.Time
	record               string
	folders              []StoredFolder
}

// StoredFolder is one backed-up folder as it was in a copy.
type StoredFolder struct {
	Source string
	At     time.Time
	Bytes  int64
	object string
}

// offsiteRead opens a store for reading only. It never writes there, so a
// restore works with a key that may only read and changes nothing for a server
// that still copies.
const offsiteRead = `OFFSITE_PASSWORD="$KOPIA_PASSWORD"
identity="--readonly"
` + offsiteAccess + `attach connect >&2
`

func (s OffsiteStore) reader(image string, log io.Writer, mounts ...string) kopiaRun {
	return kopiaRun{image: image, passphrase: s.Passphrase, mounts: mounts, log: log, online: true, secrets: s.secrets()}
}

func (s OffsiteStore) list(ctx context.Context, prefix, image string) ([]offsiteSnapshot, error) {
	out, err := s.reader(image, io.Discard).run(ctx, offsiteRead+`offsite snapshot list --all --json`, s.args(prefix)...)
	if err != nil {
		return nil, err
	}
	var snapshots []offsiteSnapshot
	if err := json.Unmarshal(out, &snapshots); err != nil {
		return nil, errors.New("the list of copies could not be read")
	}
	return slices.DeleteFunc(snapshots, func(s offsiteSnapshot) bool {
		return s.Incomplete != "" || !kopiaObjectID.MatchString(s.RootEntry.Object)
	}), nil
}

// Homes lists what the store holds, the newest copy first.
func (s OffsiteStore) Homes(ctx context.Context, image string) ([]StoredHome, error) {
	snapshots, err := s.list(ctx, s.Prefix, image)
	if err != nil {
		return nil, err
	}
	var data, records []offsiteSnapshot
	for _, snapshot := range snapshots {
		if snapshot.Source.User == offsiteRecordUser && snapshot.Source.Path == offsiteRecordSource {
			records = append(records, snapshot)
		} else {
			data = append(data, snapshot)
		}
	}
	newestFirst := func(a, b offsiteSnapshot) int { return b.StartTime.Compare(a.StartTime) }
	slices.SortStableFunc(data, newestFirst)
	slices.SortStableFunc(records, newestFirst)
	var homes []StoredHome
	for _, record := range records {
		copyID := record.Tags["tag:copy"]
		index := slices.IndexFunc(data, func(s offsiteSnapshot) bool { return s.ID == copyID })
		// The data of an older copy can be gone while a newer one is kept.
		if index < 0 || slices.ContainsFunc(homes, func(h StoredHome) bool { return h.CopyID == copyID }) {
			continue
		}
		homes = append(homes, StoredHome{CopyID: copyID, CopiedAt: data[index].StartTime.UTC(), RecordedAt: record.StartTime.UTC(),
			record: record.RootEntry.Object, folders: foldersAt(data, data[index].StartTime)})
	}
	if len(data) != 0 && (len(homes) == 0 || data[0].StartTime.After(homes[0].CopiedAt)) {
		homes = append([]StoredHome{{CopyID: data[0].ID, CopiedAt: data[0].StartTime.UTC(), folders: foldersAt(data, data[0].StartTime)}}, homes...)
	}
	return homes, nil
}

// foldersAt takes the newest snapshot of every folder up to the end of one
// copy. data is sorted, the newest first.
func foldersAt(data []offsiteSnapshot, end time.Time) []StoredFolder {
	var folders []StoredFolder
	for _, snapshot := range data {
		if snapshot.StartTime.After(end) || slices.ContainsFunc(folders, func(f StoredFolder) bool { return f.Source == snapshot.Source.Path }) {
			continue
		}
		folders = append(folders, snapshot.folder())
	}
	return folders
}

func (s offsiteSnapshot) folder() StoredFolder {
	return StoredFolder{Source: s.Source.Path, At: s.StartTime.UTC(), Bytes: s.RootEntry.Summary.Size, object: s.RootEntry.Object}
}

// Folder returns one backed-up folder of the copy. Older servers copied the
// folder above it as one piece.
func (h StoredHome) Folder(source string) (StoredFolder, bool) {
	for _, folder := range h.folders {
		if folder.Source == source {
			return folder, true
		}
	}
	for _, folder := range h.folders {
		if below, ok := strings.CutPrefix(source, folder.Source+"/"); ok {
			return StoredFolder{Source: source, At: folder.At, object: folder.object + "/" + below}, true
		}
	}
	return StoredFolder{}, false
}

// Record reads the settings and keys that belong to the copy. The caller
// clears them.
func (h StoredHome) Record(ctx context.Context, store OffsiteStore, image string) ([]byte, error) {
	if h.record == "" {
		return nil, errors.New("this copy holds the data only, without the settings and keys of its server")
	}
	return store.reader(image, io.Discard).run(ctx, offsiteRead+`offsite show "$1"`, append(store.args(store.Prefix), h.record+"/"+offsiteRecordFile)...)
}

// Photos returns the newest copy of every photo library, by Docker volume. A
// store without photos returns none.
func (s OffsiteStore) Photos(ctx context.Context, image string) (map[string]StoredFolder, error) {
	snapshots, err := s.list(ctx, s.Prefix+offsitePhotosPrefix, image)
	if err != nil {
		if strings.Contains(err.Error(), offsiteEmptyPlace) {
			return nil, nil
		}
		return nil, err
	}
	libraries := map[string]StoredFolder{}
	for _, snapshot := range snapshots {
		volume, ok := strings.CutPrefix(snapshot.Source.Path, librarySourcePrefix)
		if ok && snapshot.RootEntry.Summary.Failed == 0 && snapshot.StartTime.After(libraries[volume].At) {
			libraries[volume] = snapshot.folder()
		}
	}
	return libraries, nil
}

// RestoreFolder writes one folder of a copy into target. Every file is complete
// or absent, and one that is already there is not fetched again, so a restore
// of many photos continues where it stopped.
func (s OffsiteStore) RestoreFolder(ctx context.Context, folder StoredFolder, target, image string, log io.Writer) error {
	missing := folder.Bytes - presentBytes(target)
	if free, err := freeBytes(target); err == nil && free < missing {
		return fmt.Errorf("the disk has %d MB free, %s needs %d MB", free>>20, folder.Source, missing>>20)
	}
	prefix := s.Prefix
	if strings.HasPrefix(folder.Source, librarySourcePrefix) {
		prefix += offsitePhotosPrefix
	}
	mount, err := bindMount(target, "/restore", false)
	if err != nil {
		return err
	}
	_, err = s.reader(image, log, mount).run(ctx, offsiteRead+
		`offsite snapshot restore --no-ignore-permission-errors --write-files-atomically --write-sparse-files --skip-existing "$1" /restore >&2`,
		append(s.args(prefix), folder.object)...)
	if err != nil {
		return fmt.Errorf("restore %s: %w", folder.Source, err)
	}
	return nil
}

// presentBytes counts what an interrupted restore already wrote.
func presentBytes(folder string) int64 {
	var total int64
	_ = filepath.WalkDir(folder, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			if info, err := entry.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

// OpenSealedKey returns the repository key a server sealed to the owner's
// recovery key (SealKey) and stored next to its copies.
func OpenSealedKey(sealed []byte, recovery age.Identity) ([]byte, error) {
	return openKey(sealed, recovery)
}
