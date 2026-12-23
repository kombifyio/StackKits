package hostdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	offsiteFolder     = ".stackkit/backup-offsite"
	offsitePhotosName = "photos.json"
	// offsitePhotosPrefix keeps the photos in a repository of their own. Kopia
	// names its objects in lower case, so neither repository sees the other.
	offsitePhotosPrefix = "Photos/"
	offsiteIdentity     = "--override-hostname=kombify --override-username=backup"
	// offsiteEmptyPlace is how Kopia names a place without a repository.
	offsiteEmptyPlace = "repository not initialized in the provided storage"
	// offsiteOtherKey is how Kopia refuses a key that does not open a repository.
	offsiteOtherKey = "invalid repository password"
	// The home record lies in the same repository as the data it belongs to, so
	// it has the same key, the same readers and the same retention.
	offsiteRecordSource = "/home-record"
	offsiteRecordUser   = "home"
	offsiteRecordFile   = "home-record.tar"
)

// OffsiteKeep says how long copies stay in the off-site store. It belongs to
// the store and is independent of what the server keeps on its own disk.
type OffsiteKeep struct {
	Daily, Weekly, Monthly, Yearly int
}

func (k OffsiteKeep) args() []string {
	return []string{strconv.Itoa(k.Daily), strconv.Itoa(k.Weekly), strconv.Itoa(k.Monthly), strconv.Itoa(k.Yearly)}
}

// OffsiteStore is an S3-compatible store away from this server. Only encrypted
// data reaches it: Passphrase never leaves the server.
type OffsiteStore struct {
	Endpoint, Bucket, Prefix, Region string
	AccessKeyID, SecretAccessKey     string
	Passphrase                       []byte
	Keep                             OffsiteKeep
}

func (s OffsiteStore) secrets() [][]byte {
	return [][]byte{[]byte(s.AccessKeyID), []byte(s.SecretAccessKey)}
}

// OffsiteCopy describes the newest finished copy in the store.
type OffsiteCopy struct {
	// SnapshotAt is when the copied backup was taken, not when it arrived.
	SnapshotAt time.Time
	SnapshotID string
	// Bytes is the size of the data a restore of the newest copy returns.
	Bytes int64
	// Warning names a clean-up that did not run; the copy itself is complete.
	Warning string
	// StoreID is the name Kopia gave the repository when it was made. A store
	// that was emptied and filled again has another one under the same address.
	StoreID string
}

var (
	// ErrOffsiteStoreEmpty: there is no repository in the store.
	ErrOffsiteStoreEmpty = errors.New("the off-site store holds no repository yet")
	// ErrOffsiteOtherKey: the repository in the store has another key.
	ErrOffsiteOtherKey = errors.New("the key does not open the copies in the off-site store")
)

// offsiteAccess prepares the access to the repository in the store. The shared
// cache variable is dropped: Kopia would mix the caches of both repositories.
const offsiteAccess = `IFS= read -r AWS_ACCESS_KEY_ID; IFS= read -r AWS_SECRET_ACCESS_KEY
export AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY; unset AWS_SESSION_TOKEN KOPIA_CACHE_DIRECTORY
endpoint="$1"; bucket="$2"; prefix="$3"; region="$4"; daily="$5"; weekly="$6"; monthly="$7"; yearly="$8"; shift 8
offsite() { KOPIA_PASSWORD="$OFFSITE_PASSWORD" kopia --config-file=` + keysFolder + `/offsite.config "$@"; }
attach() {
  offsite repository "$1" s3 --endpoint "$endpoint" --bucket "$bucket" --prefix "$prefix" --region "$region" \
    $identity --no-persist-credentials --cache-directory /work/offsite-cache --content-cache-size-mb 200 --metadata-cache-size-mb 500 </dev/null
}
keep="--keep-latest 0 --keep-hourly 0 --keep-daily $daily --keep-weekly $weekly --keep-monthly $monthly --keep-annual $yearly"
`

// offsiteConnect opens the repository in the store and creates it only when
// Kopia reports an empty place. Every other answer, such as a refused key or a
// foreign repository, ends the copy.
const offsiteConnect = offsiteAccess + `if ! answer=$(attach connect 2>&1); then
  case "$answer" in
  *"` + offsiteEmptyPlace + `"*) attach create >&2 ;;
  *) printf '%s\n' "$answer" >&2; exit 1 ;;
  esac
fi
`

func (s OffsiteStore) args(prefix string) []string {
	return append([]string{s.Endpoint, s.Bucket, prefix, s.Region}, s.Keep.args()...)
}

// Open proves that the key opens the repository in the store and changes
// nothing. It returns ErrOffsiteStoreEmpty or ErrOffsiteOtherKey when it does not.
func (s OffsiteStore) Open(ctx context.Context, image string, log io.Writer) error {
	err := s.connect(ctx, image, log, `attach connect >&2`)
	switch {
	case err == nil:
		return nil
	case strings.Contains(err.Error(), offsiteEmptyPlace):
		return ErrOffsiteStoreEmpty
	case strings.Contains(err.Error(), offsiteOtherKey):
		return ErrOffsiteOtherKey
	}
	return err
}

// CreateRepository makes the encrypted repository in an empty store. Kopia
// creates one only where nothing else lies, so it comes before any object next
// to the copies.
func (s OffsiteStore) CreateRepository(ctx context.Context, image string, log io.Writer) error {
	return s.connect(ctx, image, log, `attach create >&2`)
}

func (s OffsiteStore) connect(ctx context.Context, image string, log io.Writer, step string) error {
	kopia := kopiaRun{image: image, passphrase: s.Passphrase, log: log, online: true, secrets: s.secrets()}
	_, err := kopia.run(ctx, `OFFSITE_PASSWORD="$KOPIA_PASSWORD"
identity="`+offsiteIdentity+`"
`+offsiteAccess+step, s.args(s.Prefix)...)
	return err
}

// CopyRepositoryOffsite brings the newest finished backup of the local
// repository into the store. The backup is already consistent, so nothing is
// stopped. The store has its own key and keeps its own number of copies.
func CopyRepositoryOffsite(ctx context.Context, repository string, passphrase []byte, store OffsiteStore, image string, log io.Writer) (OffsiteCopy, error) {
	mount, err := bindMount(repository, "/repository", true)
	if err != nil {
		return OffsiteCopy{}, err
	}
	kopia := kopiaRun{image: image, passphrase: passphrase, mounts: []string{mount}, log: log, online: true,
		secrets: append([][]byte{store.Passphrase}, store.secrets()...)}
	// Kopia reports a source it could not copy only in its log, so both lists
	// are compared afterwards.
	const script = `IFS= read -r OFFSITE_PASSWORD
identity="` + offsiteIdentity + `"
` + offsiteConnect + `here() { kopia --config-file=` + keysFolder + `/here.config "$@"; }
here repository connect filesystem --path /repository --readonly --persist-credentials --no-use-keyring \
  --cache-directory /work/here-cache --content-cache-size-mb 200 --metadata-cache-size-mb 500 >&2
offsite policy set --global $keep >&2
offsite snapshot migrate --source-config=` + keysFolder + `/here.config --all --latest-only --no-policies --persist-credentials --no-use-keyring >&2
clean=true
offsite snapshot expire --all --delete >&2 && offsite maintenance run --full >&2 || clean=false
here snapshot list --all --json
offsite snapshot list --all --json
echo "$clean"
offsite repository status --json`
	out, err := kopia.run(ctx, script, store.args(store.Prefix)...)
	if err != nil {
		if ctx.Err() != nil {
			return OffsiteCopy{}, fmt.Errorf("the copy was interrupted and continues with the next run: %w", ctx.Err())
		}
		return OffsiteCopy{}, err
	}
	return compareOffsite(out)
}

// StoreHomeRecord puts the settings and keys of this server next to the copy
// they belong to. The record goes from memory straight into the encrypted
// repository and names the copy in a tag. Kopia keeps the newest snapshot of a
// day, week and so on, so the record keeps its own time within the day of the
// copy: both are kept equally long, and a later record of the same copy wins.
func StoreHomeRecord(ctx context.Context, store OffsiteStore, copied OffsiteCopy, record []byte, at time.Time, image string, log io.Writer) error {
	day := copied.SnapshotAt.UTC()
	if lastOfDay := day.Truncate(24 * time.Hour).Add(24*time.Hour - time.Second); at.After(lastOfDay) {
		at = lastOfDay
	} else if at.Before(day) {
		at = day
	}
	kopia := kopiaRun{image: image, passphrase: store.Passphrase, log: log, online: true, secrets: store.secrets(), content: record}
	const script = `OFFSITE_PASSWORD="$KOPIA_PASSWORD"
identity="--override-hostname=kombify --override-username=` + offsiteRecordUser + `"
` + offsiteAccess + `attach connect >&2
offsite snapshot create ` + offsiteRecordSource + ` --stdin-file=` + offsiteRecordFile + ` --start-time="$1" --tags="copy:$2" --json`
	out, err := kopia.run(ctx, script, append(store.args(store.Prefix), at.UTC().Format("2006-01-02 15:04:05 MST"), copied.SnapshotID)...)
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

type offsiteSnapshot struct {
	ID     string `json:"id"`
	Source struct {
		Host string `json:"host"`
		User string `json:"userName"`
		Path string `json:"path"`
	} `json:"source"`
	StartTime  time.Time         `json:"startTime"`
	Incomplete string            `json:"incomplete"`
	Tags       map[string]string `json:"tags"`
	RootEntry  struct {
		Object  string `json:"obj"`
		Summary struct {
			Size   int64 `json:"size"`
			Failed int   `json:"numFailed"`
		} `json:"summ"`
	} `json:"rootEntry"`
}

func compareOffsite(out []byte) (OffsiteCopy, error) {
	decoder := json.NewDecoder(bytes.NewReader(out))
	newest := [2]map[string]offsiteSnapshot{{}, {}}
	for i := range newest {
		var snapshots []offsiteSnapshot
		if err := decoder.Decode(&snapshots); err != nil {
			return OffsiteCopy{}, errors.New("the list of copies could not be read")
		}
		for _, snapshot := range snapshots {
			source := snapshot.Source.User + "@" + snapshot.Source.Host + ":" + snapshot.Source.Path
			if snapshot.Incomplete == "" && snapshot.StartTime.After(newest[i][source].StartTime) {
				newest[i][source] = snapshot
			}
		}
	}
	var clean bool
	if err := decoder.Decode(&clean); err != nil {
		return OffsiteCopy{}, errors.New("the list of copies could not be read")
	}
	var store struct {
		ID string `json:"uniqueIDHex"`
	}
	if err := decoder.Decode(&store); err != nil || store.ID == "" {
		return OffsiteCopy{}, errors.New("the repository in the store does not name itself")
	}
	if len(newest[0]) == 0 {
		return OffsiteCopy{}, errors.New("this server has no finished backup to copy yet")
	}
	result := OffsiteCopy{StoreID: store.ID}
	for source, here := range newest[0] {
		there, copied := newest[1][source]
		if !copied || !there.StartTime.Equal(here.StartTime) {
			return OffsiteCopy{}, errors.New("a part of the backup did not arrive in the store")
		}
		result.Bytes += there.RootEntry.Summary.Size
		if there.StartTime.After(result.SnapshotAt) {
			result.SnapshotAt, result.SnapshotID = there.StartTime.UTC(), there.ID
		}
	}
	if !clean {
		result.Warning = "older copies in the store were not cleaned up; the next run tries again"
	}
	return result, nil
}

// CopyLibrariesOffsite brings every photo library into the store while its
// application keeps running, and records each outcome for the store named storeID.
func CopyLibrariesOffsite(ctx context.Context, workspace string, store OffsiteStore, storeID string, libraries []Library, image string, log io.Writer) error {
	var failures error
	for _, library := range libraries {
		record := loadCopies(workspace, offsiteFolder, offsitePhotosName)[library.Volume]
		if record.Store != storeID {
			record = LibraryCopy{Store: storeID} // it tells of another store
		}
		record.App, record.Volume, record.Place, record.LastError = library.App, library.Volume, PlaceOffsite, ""
		size, err := copyLibraryOffsite(ctx, store, library, image, log)
		if err != nil {
			record.LastError = err.Error()
			failures = errors.Join(failures, fmt.Errorf("photos in %s: %w", library.Component, err))
		} else {
			record.CompletedAt, record.Bytes = time.Now().UTC().Truncate(time.Second), size
		}
		if err := saveCopy(workspace, offsiteFolder, offsitePhotosName, record); err != nil {
			return errors.Join(failures, err)
		}
	}
	return failures
}

func copyLibraryOffsite(ctx context.Context, store OffsiteStore, library Library, image string, log io.Writer) (int64, error) {
	folder, err := filepath.EvalSymlinks(library.Folder)
	if err != nil {
		return 0, fmt.Errorf("read the photos: %w", err)
	}
	size, err := folderBytes(ctx, folder, library.Excludes)
	if err != nil {
		return 0, fmt.Errorf("read the photos: %w", err)
	}
	source := librarySourcePrefix + library.Volume
	files, err := bindMount(folder, source, true)
	if err != nil {
		return 0, err
	}
	args := append(store.args(store.Prefix+offsitePhotosPrefix), source)
	for _, exclude := range library.Excludes {
		args = append(args, "--add-ignore", "/"+exclude)
	}
	kopia := kopiaRun{image: image, passphrase: store.Passphrase, mounts: []string{files}, log: log, online: true, secrets: store.secrets()}
	const script = `OFFSITE_PASSWORD="$KOPIA_PASSWORD"
identity="--override-hostname=kombify --override-username=photos"
` + offsiteConnect + `source="$1"; shift
offsite policy set "$source" --inherit=false --manual --clear-ignore $keep >&2
if [ "$#" -gt 0 ]; then offsite policy set "$source" "$@" >&2; fi
offsite snapshot create "$source" --json`
	for attempt := 1; ; attempt++ {
		out, err := kopia.run(ctx, script, args...)
		if err == nil {
			err = completeSnapshot(out)
		}
		if err == nil {
			return size, nil
		}
		if ctx.Err() != nil {
			return 0, fmt.Errorf("the copy was interrupted and continues with the next run: %w", ctx.Err())
		}
		// The application keeps working: a file it just moved fails once.
		if attempt == 2 {
			return 0, fmt.Errorf("copy the photos: %w", err)
		}
	}
}

// LoadOffsiteLibraryCopies returns what is known about the photos in the store
// named storeID. What a record says of any other store is left out.
func LoadOffsiteLibraryCopies(workspace, storeID string) map[string]LibraryCopy {
	copies := loadCopies(workspace, offsiteFolder, offsitePhotosName)
	for volume, known := range copies {
		if storeID == "" || known.Store != storeID {
			delete(copies, volume)
		}
	}
	return copies
}

// WithOffsiteCopy runs one off-site copy at a time.
func WithOffsiteCopy(workspace string, execute func() error) error {
	return withLock(workspace, offsiteFolder, execute)
}

// OffsiteCopyRunning reports whether an off-site copy works right now.
func OffsiteCopyRunning(workspace string) bool {
	if _, err := os.Stat(filepath.Join(workspace, filepath.FromSlash(offsiteFolder))); err != nil {
		return false
	}
	return errors.Is(withLock(workspace, offsiteFolder, func() error { return nil }), ErrCopyRunning)
}
