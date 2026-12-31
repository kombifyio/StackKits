package hostdrive

// A lost home comes back from a copy of its backup plus the home record of the
// same moment: the settings and keys of its server. Off-site stores and backup
// drives keep both the same way and are read back the same way; only the place
// of the repository differs.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

// HomeSource is a place a lost home is read back from.
type HomeSource interface {
	// Homes lists what the place holds, the newest copy first.
	Homes(ctx context.Context, image string) ([]StoredHome, error)
	// Record reads the settings and keys of a copy. The caller clears them.
	Record(ctx context.Context, home StoredHome, image string) ([]byte, error)
	// Photos returns the newest copy of every photo library of the home, by
	// Docker volume. A place without photos returns none.
	Photos(ctx context.Context, home StoredHome, image string) (map[string]StoredFolder, error)
	// RestoreFolder writes one folder of a copy into target. Every file is
	// complete or absent, and one that is already there is not fetched again.
	RestoreFolder(ctx context.Context, folder StoredFolder, target, image string, log io.Writer) error
}

// StoredHome is one copy of a home: the backup that was copied and, when they
// arrived, the settings and keys of its server.
type StoredHome struct {
	CopyID string
	// CopiedAt is when the backup was taken. RecordedAt is zero for a copy
	// without the settings and keys, which no server can be built from.
	CopiedAt, RecordedAt time.Time
	record               string
	recordBytes          int64
	folders              []StoredFolder
	// place is the copy on a drive that holds this home.
	place string
}

// StoredFolder is one backed-up folder as it was in a copy.
type StoredFolder struct {
	Source string
	At     time.Time
	Bytes  int64
	object string
	// place is the repository folder on a drive that holds it.
	place string
}

// homeRecordLimit bounds what is read into memory from a place nobody has to
// trust. A record is settings and keys, usually well below one megabyte.
const homeRecordLimit = 128 << 20

// repository is one Kopia repository of copies, opened as `offsite` in a
// short-lived container.
type repository struct {
	kopia kopiaRun
	// open is the start of every script: it defines `offsite` and connects.
	open string
	args []string
}

func (r repository) run(ctx context.Context, script string, args ...string) ([]byte, error) {
	return r.kopia.run(ctx, r.open+script, append(slices.Clone(r.args), args...)...)
}

// list returns every finished snapshot of the repository.
func (r repository) list(ctx context.Context) ([]offsiteSnapshot, error) {
	out, err := r.run(ctx, `offsite snapshot list --all --json`)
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

// storeHomeRecord puts the record next to the copy it belongs to. It goes from
// memory straight into the encrypted repository and names the copy in a tag.
// Kopia keeps the newest snapshot of a day, week and so on, so the record keeps
// its own time within the day of the copy: both are kept equally long, and a
// later record of the same copy wins. members names every snapshot of the copy
// where one can arrive without the others.
func storeHomeRecord(ctx context.Context, repo repository, copied OffsiteCopy, record []byte, at time.Time, members ...string) error {
	day := copied.SnapshotAt.UTC()
	if lastOfDay := day.Truncate(24 * time.Hour).Add(24*time.Hour - time.Second); at.After(lastOfDay) {
		at = lastOfDay
	} else if at.Before(day) {
		at = day
	}
	repo.kopia.content = record
	script := `offsite snapshot create ` + offsiteRecordSource + ` --stdin-file=` + offsiteRecordFile + ` --start-time="$1" --tags="copy:$2" --tags="bytes:$3" --json`
	args := []string{at.UTC().Format("2006-01-02 15:04:05 MST"), copied.SnapshotID, strconv.Itoa(len(record))}
	if len(members) != 0 {
		script += ` --tags="members:$4"`
		args = append(args, strings.Join(members, ","))
	}
	out, err := repo.run(ctx, script, args...)
	if err != nil {
		return err
	}
	if err := completeSnapshot(out); err != nil {
		return err
	}
	// Kopia takes an input that was cut off for a complete one.
	var stored offsiteSnapshot
	if err := json.Unmarshal(out, &stored); err != nil || stored.RootEntry.Summary.Size != int64(len(record)) {
		return errors.New("the settings and keys arrived incomplete")
	}
	return nil
}

// homesOf joins the data of a place with the records that name one of its
// copies. A record that names every snapshot of its copy makes a home only when
// all of them are there, and only from them. The newest whole record of a copy
// decides alone: an earlier one of the same copy may not name its snapshots.
func homesOf(data, records []offsiteSnapshot) []StoredHome {
	newestFirst := func(a, b offsiteSnapshot) int { return b.StartTime.Compare(a.StartTime) }
	slices.SortStableFunc(data, newestFirst)
	slices.SortStableFunc(records, newestFirst)
	var homes []StoredHome
	var decided []string
	for _, record := range records {
		// One that was cut off is none. Those of an earlier release name no size.
		if size := record.Tags["tag:bytes"]; size != "" && size != strconv.FormatInt(record.RootEntry.Summary.Size, 10) {
			continue
		}
		copyID := record.Tags["tag:copy"]
		index := slices.IndexFunc(data, func(s offsiteSnapshot) bool { return s.ID == copyID })
		// The data of an older copy can be gone while a newer one is kept.
		if index < 0 || slices.Contains(decided, copyID) {
			continue
		}
		decided = append(decided, copyID)
		folders := foldersAt(data, data[index].StartTime)
		if members := record.Tags["tag:members"]; members != "" {
			ids := strings.Split(members, ",")
			own := slices.DeleteFunc(slices.Clone(data), func(s offsiteSnapshot) bool { return !slices.Contains(ids, s.ID) })
			if len(own) != len(ids) {
				continue
			}
			folders = foldersAt(own, data[index].StartTime)
		}
		homes = append(homes, StoredHome{CopyID: copyID, CopiedAt: data[index].StartTime.UTC(), RecordedAt: record.StartTime.UTC(),
			record: record.RootEntry.Object, recordBytes: record.RootEntry.Summary.Size, folders: folders})
	}
	if len(data) != 0 && (len(homes) == 0 || data[0].StartTime.After(homes[0].CopiedAt)) {
		homes = append([]StoredHome{{CopyID: data[0].ID, CopiedAt: data[0].StartTime.UTC(), folders: foldersAt(data, data[0].StartTime)}}, homes...)
	}
	return homes
}

var errNoHomeRecord = errors.New("this copy holds the data only, without the settings and keys of its server")

func readHomeRecord(ctx context.Context, repo repository, home StoredHome) ([]byte, error) {
	if home.record == "" {
		return nil, errNoHomeRecord
	}
	if home.recordBytes < 0 || home.recordBytes > homeRecordLimit {
		return nil, errors.New("the settings and keys in this copy are damaged")
	}
	return repo.run(ctx, `offsite show "$1"`, home.record+"/"+offsiteRecordFile)
}

// newestLibraries picks the newest whole copy of every photo library.
func newestLibraries(snapshots []offsiteSnapshot) map[string]StoredFolder {
	libraries := map[string]StoredFolder{}
	for _, snapshot := range snapshots {
		volume, ok := strings.CutPrefix(snapshot.Source.Path, librarySourcePrefix)
		if ok && snapshot.RootEntry.Summary.Failed == 0 && snapshot.StartTime.After(libraries[volume].At) {
			libraries[volume] = snapshot.folder()
		}
	}
	return libraries
}

// restoreFolder writes one folder of a copy into target. A file that is
// already there is not fetched again, so a restore of many photos continues
// where it stopped.
func restoreFolder(ctx context.Context, folder StoredFolder, target string, open func(mount string) (repository, error)) error {
	missing := folder.Bytes - presentBytes(target)
	if free, err := freeBytes(target); err == nil && free < missing {
		return fmt.Errorf("the disk has %d MB free, %s needs %d MB", free>>20, folder.Source, missing>>20)
	}
	mount, err := bindMount(target, "/restore", false)
	if err != nil {
		return err
	}
	repo, err := open(mount)
	if err != nil {
		return err
	}
	_, err = repo.run(ctx,
		`offsite snapshot restore --no-ignore-permission-errors --write-files-atomically --write-sparse-files --skip-existing "$1" /restore >&2`,
		folder.object)
	if err != nil {
		return fmt.Errorf("restore %s: %w", folder.Source, err)
	}
	return nil
}

// Empty reports a folder that was backed up on its own and held nothing.
func (h StoredHome) Empty(source string) bool {
	return slices.ContainsFunc(h.folders, func(folder StoredFolder) bool { return folder.Source == source && folder.Bytes == 0 })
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
			return StoredFolder{Source: source, At: folder.At, object: folder.object + "/" + below, place: folder.place}, true
		}
	}
	return StoredFolder{}, false
}
