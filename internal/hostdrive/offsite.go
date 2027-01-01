package hostdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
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
	// The photos have an owner of their own, who also cleans up after them.
	offsitePhotosIdentity = "--override-hostname=kombify --override-username=photos"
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
	// Loopback is the included copy's mediator in this process. Kopia reaches
	// it without TLS on this server alone; the mediator itself uses TLS.
	Loopback bool
	// MaintenanceKeyID has the mediator count a clean-up against the room that
	// is reserved for it beside the allowance.
	MaintenanceKeyID string
	// Export is set only for a managed read, never for a local owner target.
	Export *OffsiteExport `json:"-"`
}

func (s OffsiteStore) secrets() [][]byte {
	return [][]byte{[]byte(s.AccessKeyID), []byte(s.SecretAccessKey)}
}

// OffsiteCopy describes the newest finished copy in the store.
type OffsiteCopy struct {
	// SnapshotAt is when the copied backup was taken, not when it arrived.
	SnapshotAt time.Time
	SnapshotID string
	// Members names every snapshot of the copy as the store names it. Kopia
	// gives a copied snapshot a new ID and drops its tags, so nothing else in the
	// store says which ones belong together.
	Members []string
	// Bytes is the size of the data a restore of the newest copy returns.
	Bytes int64
	// StoreID is the name Kopia gave the repository when it was made. A store
	// that was emptied and filled again has another one under the same address.
	StoreID string
	// outdated: the store also holds a newer snapshot of one of the volumes, so
	// a clean-up could remove a part of this copy.
	outdated bool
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
endpoint="$1"; bucket="$2"; prefix="$3"; region="$4"; tls="$5"; shift 5
offsite() { KOPIA_PASSWORD="$OFFSITE_PASSWORD" kopia --config-file=` + keysFolder + `/offsite.config "$@"; }
attach() {
  offsite repository "$1" s3 --endpoint "$endpoint" --bucket "$bucket" --prefix "$prefix" --region "$region" $tls \
    $identity --no-persist-credentials --cache-directory /work/offsite-cache --content-cache-size-mb 200 --metadata-cache-size-mb 500 </dev/null
}
` + keepArguments

// keepArguments reads how long copies stay, as OffsiteKeep.args passes it.
const keepArguments = `daily="$1"; weekly="$2"; monthly="$3"; yearly="$4"; shift 4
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
	tls := ""
	if s.Loopback {
		tls = "--disable-tls"
	}
	return append([]string{s.Endpoint, s.Bucket, prefix, s.Region, tls}, s.Keep.args()...)
}

// forMaintenance is the same store with the room a clean-up has.
func (s OffsiteStore) forMaintenance() OffsiteStore {
	if s.MaintenanceKeyID != "" {
		s.AccessKeyID = s.MaintenanceKeyID
	}
	return s
}

// Open proves that the key opens the repository in the store and changes
// nothing. It returns ErrOffsiteStoreEmpty or ErrOffsiteOtherKey when it does not.
func (s OffsiteStore) Open(ctx context.Context, image string, log io.Writer) error {
	if err := s.Export.Authorize(ctx, time.Now()); err != nil {
		return err
	}
	_, err := s.reader(s.Prefix, image, log).run(ctx, "")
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
	if s.Export != nil {
		return ErrOffsiteReadOnly
	}
	return s.connect(ctx, image, log, `attach create >&2`)
}

func (s OffsiteStore) connect(ctx context.Context, image string, log io.Writer, step string) error {
	return s.connectTo(ctx, s.Prefix, offsiteIdentity, image, log, step)
}

func (s OffsiteStore) connectTo(ctx context.Context, prefix, identity, image string, log io.Writer, step string) error {
	kopia := kopiaRun{image: image, passphrase: s.Passphrase, log: log, online: true, loopback: s.Loopback, secrets: s.secrets()}
	_, err := kopia.run(ctx, `OFFSITE_PASSWORD="$KOPIA_PASSWORD"
identity="`+identity+`"
`+offsiteAccess+step, s.args(prefix)...)
	return err
}

// wholeBackup returns the snapshots of the newest finished run in runs, which
// holds the operation tags of every one. It refuses a run that is no longer the
// newest state of each of its volumes: only the newest snapshot of a volume is
// copied, and one of a single application or of a run that did not finish is
// part of no whole backup.
func wholeBackup(snapshots []offsiteSnapshot, runs [][]string) ([]offsiteSnapshot, error) {
	_, members := newestWholeRun(snapshots, runs)
	if len(members) == 0 {
		return nil, errors.New("this server has no finished backup to copy yet")
	}
	var backup []offsiteSnapshot
	for _, member := range snapshots {
		if !slices.Contains(members, member.ID) {
			continue
		}
		if slices.ContainsFunc(snapshots, func(s offsiteSnapshot) bool { return s.Source == member.Source && s.StartTime.After(member.StartTime) }) {
			return nil, errors.New("a part of this server was saved again after its last finished backup; the next finished backup is copied")
		}
		backup = append(backup, member)
	}
	return backup, nil
}

// CopyRepositoryOffsite brings the newest finished backup of the local
// repository into the store. The backup is already consistent, so nothing is
// stopped. The store has its own key and keeps its own number of copies, which
// CleanUpOffsite applies. Nothing is removed from the store here.
// finishedRuns returns the operation tags of every finished run of the home.
func CopyRepositoryOffsite(ctx context.Context, repository string, passphrase []byte, store OffsiteStore, finishedRuns func() ([][]string, error), image string, log io.Writer) (OffsiteCopy, error) {
	if store.Export != nil {
		return OffsiteCopy{}, ErrOffsiteReadOnly
	}
	local, err := driveRepository(repository, passphrase, false, image, log)
	if err != nil {
		return OffsiteCopy{}, err
	}
	snapshots, err := local.list(ctx)
	if err != nil {
		return OffsiteCopy{}, fmt.Errorf("read the backup: %w", err)
	}
	// Read after the snapshots, so that a run that just finished is known.
	runs, err := finishedRuns()
	if err != nil {
		return OffsiteCopy{}, fmt.Errorf("read the finished backups: %w", err)
	}
	backup, err := wholeBackup(snapshots, runs)
	if err != nil {
		return OffsiteCopy{}, err
	}
	backup, args, err := migrationSources(ctx, backup, store.args(store.Prefix))
	if err != nil {
		return OffsiteCopy{}, err
	}
	mount, err := bindMount(repository, "/repository", true)
	if err != nil {
		return OffsiteCopy{}, err
	}
	kopia := kopiaRun{image: image, passphrase: passphrase, mounts: []string{mount}, log: log, online: true, loopback: store.Loopback,
		secrets: append([][]byte{store.Passphrase}, store.secrets()...)}
	// Kopia reports a source it could not copy only in its log, so the store is
	// searched for every part of the backup afterwards.
	const script = `IFS= read -r OFFSITE_PASSWORD
identity="` + offsiteIdentity + `"
` + offsiteConnect + `here() { kopia --config-file=` + keysFolder + `/here.config "$@"; }
here repository connect filesystem --path /repository --readonly --persist-credentials --no-use-keyring \
  --cache-directory /work/here-cache --content-cache-size-mb 200 --metadata-cache-size-mb 500 >&2
offsite policy set --global $keep >&2
offsite snapshot migrate --source-config=` + keysFolder + `/here.config "$@" --latest-only --no-policies --persist-credentials --no-use-keyring >&2
offsite snapshot list --all --json
offsite repository status --json`
	out, err := kopia.run(ctx, script, args...)
	if err != nil {
		if ctx.Err() != nil {
			return OffsiteCopy{}, fmt.Errorf("the copy was interrupted and continues with the next run: %w", ctx.Err())
		}
		return OffsiteCopy{}, err
	}
	return compareOffsite(out, backup)
}

// StoreHomeRecord puts the settings and keys of this server next to the copy
// they belong to, in the same repository of the store. They name every snapshot
// of the copy: the store keeps each volume for a time of its own, so a copy can
// lose one of them.
func StoreHomeRecord(ctx context.Context, store OffsiteStore, copied OffsiteCopy, record []byte, at time.Time, image string, log io.Writer) error {
	if store.Export != nil {
		return ErrOffsiteReadOnly
	}
	return storeHomeRecord(ctx, store.recordWriter(image, log), copied, record, at, copied.Members...)
}

// CleanUpOffsite removes the copies the store no longer keeps and frees their
// space. It comes after the home record of copied: each volume is cleaned up on
// its own, so a new copy that lacks a part would cost an earlier whole one the
// others.
func CleanUpOffsite(ctx context.Context, store OffsiteStore, copied OffsiteCopy, image string, log io.Writer) error {
	if store.Export != nil {
		return ErrOffsiteReadOnly
	}
	if copied.outdated {
		return errors.New("a part of this server was saved again after the copied backup")
	}
	return store.forMaintenance().connect(ctx, image, log, `attach connect >&2
offsite snapshot expire --all --delete >&2
offsite maintenance run --full >&2`)
}

// MaintainOffsite frees what no copy uses any more, such as the parts of an
// interrupted one. It expires and removes no copy, so it is safe while new
// copies are paused. A store without photos is none that fails.
func MaintainOffsite(ctx context.Context, store OffsiteStore, photos bool, image string, log io.Writer) error {
	if store.Export != nil {
		return ErrOffsiteReadOnly
	}
	const step = `attach connect >&2
offsite maintenance run --full >&2`
	store = store.forMaintenance()
	err := store.connect(ctx, image, log, step)
	if photos {
		photosErr := store.connectTo(ctx, store.Prefix+offsitePhotosPrefix, offsitePhotosIdentity, image, log, step)
		if photosErr != nil && !strings.Contains(photosErr.Error(), offsiteEmptyPlace) {
			err = errors.Join(err, photosErr)
		}
	}
	return err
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

// compareOffsite describes the copy of backup, the snapshots of one finished run,
// once each of them is in the store. Nothing else there counts.
func compareOffsite(out []byte, backup []offsiteSnapshot) (OffsiteCopy, error) {
	decoder := json.NewDecoder(bytes.NewReader(out))
	var stored []offsiteSnapshot
	if err := decoder.Decode(&stored); err != nil {
		return OffsiteCopy{}, errors.New("the list of copies could not be read")
	}
	var store struct {
		ID string `json:"uniqueIDHex"`
	}
	if err := decoder.Decode(&store); err != nil || store.ID == "" {
		return OffsiteCopy{}, errors.New("the repository in the store does not name itself")
	}
	result := OffsiteCopy{StoreID: store.ID}
	for _, here := range backup {
		index := slices.IndexFunc(stored, func(s offsiteSnapshot) bool {
			return s.Source == here.Source && s.StartTime.Equal(here.StartTime) && s.Incomplete == "" && s.RootEntry.Summary.Failed == 0
		})
		if index < 0 {
			return OffsiteCopy{}, errors.New("a part of the backup did not arrive in the store")
		}
		there := stored[index]
		result.outdated = result.outdated || slices.ContainsFunc(stored, func(s offsiteSnapshot) bool {
			return s.Source == there.Source && s.StartTime.After(there.StartTime)
		})
		result.Members = append(result.Members, there.ID)
		result.Bytes += there.RootEntry.Summary.Size
		if there.StartTime.After(result.SnapshotAt) {
			result.SnapshotAt, result.SnapshotID = there.StartTime.UTC(), there.ID
		}
	}
	return result, nil
}

// CopyLibrariesOffsite brings every photo library into the store while its
// application keeps running, and records each outcome for the store named storeID.
func CopyLibrariesOffsite(ctx context.Context, workspace string, store OffsiteStore, storeID string, libraries []Library, image string, log io.Writer) error {
	if store.Export != nil {
		return ErrOffsiteReadOnly
	}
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
	folder, err := library.folder()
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
	kopia := kopiaRun{image: image, passphrase: store.Passphrase, mounts: []string{files}, log: log, online: true, loopback: store.Loopback, secrets: store.secrets()}
	const script = `OFFSITE_PASSWORD="$KOPIA_PASSWORD"
identity="` + offsitePhotosIdentity + `"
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

// Migrate only the members of the finished run. --all would also copy
// unrelated sources retained from an earlier local coverage policy.
func migrationSources(ctx context.Context, backup []offsiteSnapshot, args []string) ([]offsiteSnapshot, []string, error) {
	if allowed, restricted := ctx.Value(includedSourcesKey{}).([]string); restricted {
		var selected []offsiteSnapshot
		for _, path := range allowed {
			i := slices.IndexFunc(backup, func(s offsiteSnapshot) bool { return s.Source.Path == path })
			if i < 0 {
				return nil, nil, ErrOffsiteUnverified
			}
			selected = append(selected, backup[i])
		}
		backup = selected
	}
	if len(backup) == 0 {
		return nil, nil, ErrOffsiteUnverified
	}
	for _, snapshot := range backup {
		source := snapshot.Source
		if source.User == "" || source.Host == "" || strings.ContainsAny(source.User+source.Host, "@:") || !path.IsAbs(source.Path) {
			return nil, nil, ErrOffsiteUnverified
		}
		args = append(args, "--sources="+source.User+"@"+source.Host+":"+source.Path)
	}
	return backup, args, nil
}

type includedSourcesKey struct{}

// WithIncludedSources limits migration to approved paths from the signed
// policy, even when the last finished backup used an older selection.
func WithIncludedSources(ctx context.Context, paths []string) context.Context {
	return context.WithValue(ctx, includedSourcesKey{}, slices.Clone(paths))
}

// IncludedOffsite is supplied by the authenticated host channel only for the
// included copy. A bucket name, a passphrase or a photos preference is not a
// grant. Own targets continue to use their separate node custody.
type IncludedOffsite struct {
	Target OffsiteTarget
	Scope  string
	// Resolve rereads the Cloud grant for this exact target and quota scope.
	Resolve func(context.Context, OffsiteTarget, string) (OffsiteGrant, error)
	Storage OffsiteQuota
	// Refused names why the first object of this run was not admitted, or nil.
	Refused func() error
	// Maintenance admits a clean-up into the room reserved beside the allowance.
	Maintenance bool
}

type OffsiteTarget struct {
	BackupTargetRef, CustodyAttestationRef, Prefix string
	// Dedicated: the whole bucket is this target, so an empty prefix scopes it.
	Dedicated bool
}

func (t OffsiteTarget) scoped() bool {
	prefix := strings.TrimSuffix(t.Prefix, "/")
	return validOffsiteKey(prefix) || prefix == "" && t.Prefix == "" && t.Dedicated
}

func (t OffsiteTarget) holds(object string) bool {
	return t.scoped() && validOffsiteKey(object) && (t.Prefix == "" || strings.HasPrefix(object, strings.TrimSuffix(t.Prefix, "/")+"/"))
}

// OffsiteGrant projects Cloud's remote-copy terms. The channel verifies the
// subject and tenant and binds the response to the node before returning it.
type OffsiteGrant struct {
	State string        `json:"state"`
	Copy  *OffsiteTerms `json:"copy"`
}

type OffsiteTerms struct {
	Cadence  string `json:"cadence"`
	Daily    int    `json:"keep_daily"`
	Weekly   int    `json:"keep_weekly"`
	Monthly  int    `json:"keep_monthly"`
	Yearly   int    `json:"keep_yearly"`
	Photos   bool   `json:"photos"`
	MaxBytes *int64 `json:"max_bytes,omitempty"`
}

func (t OffsiteTerms) valid() bool {
	if (t.Cadence != "daily" && t.Cadence != "weekly") || t.Daily < 1 || t.Daily > 365 ||
		t.Weekly < 0 || t.Weekly > 104 || t.Monthly < 0 || t.Monthly > 60 || t.Yearly < 0 || t.Yearly > 10 {
		return false
	}
	// Starter is retention-limited. Never infer a Pro allowance from Photos.
	if !t.Photos {
		return t.MaxBytes == nil
	}
	return t.MaxBytes != nil && (*t.MaxBytes == 200_000_000_000 || *t.MaxBytes == 500_000_000_000)
}

// OffsiteQuota is a storage-side fence across ALL writers of the scope, not
// a node lock. Lock must refuse raw, unbounded S3 credentials, or a store
// without separate maintenance headroom. It must fence interrupted writers.
type OffsiteQuota interface {
	Lock(context.Context, OffsiteTarget, string) (OffsiteLease, error)
}

type OffsiteLease interface {
	// Reconcile settles incomplete uploads and reservations before reporting
	// the entire scope, including every retained version. Unknown is an error.
	Reconcile(context.Context) (OffsiteMeasurement, error)
	// Reserve durably reserves the upper bound against the current grant and
	// returns a single-use, storage-enforced write. No unrestricted PUT.
	Reserve(ctx context.Context, object string, upperBound, limit int64) (put func(context.Context, []byte) error, err error)
	Release()
}

type OffsiteMeasurement struct {
	StoredBytes int64     `json:"stored_bytes"`
	MeasuredAt  time.Time `json:"measured_at"`
	// Overhead is the storage-enforced maximum additional bytes per object.
	Overhead int64 `json:"-"`
	// The backend must positively attest a hard bound and space for
	// maintenance outside the allowance, including when it is full.
	BoundEnforced       bool `json:"-"`
	MaintenanceReserved bool `json:"-"`
	// MaintenanceBytes is how large that space is.
	MaintenanceBytes int64 `json:"-"`
}

// OffsiteUsage is independent of logical restore bytes and commercial rates.
type OffsiteUsage struct {
	OffsiteMeasurement
	RemoteCopyGB float64 `json:"remote_copy_gb"`
}

var (
	ErrOffsiteUnverified  = errors.New("included copy unverified; retry when metering and storage enforcement recover")
	ErrOffsiteLimit       = errors.New("included copy paused; it resumes when there is enough space in the allowance")
	ErrOffsiteNotIncluded = errors.New("the plan does not currently include new copies")
)

// Check is a fresh preflight, never a permit to PUT. Kopia must be bound to
// the same enforcing endpoint as Lock. Every object is admitted separately.
func (m IncludedOffsite) Check(ctx context.Context, target OffsiteTarget) (OffsiteTerms, *OffsiteUsage, error) {
	return m.admit(ctx, target, "", nil)
}

// StoreChunk is the mediator's write boundary for an already encrypted
// object. Reserve its full length, even when it may deduplicate to nothing.
func (m IncludedOffsite) StoreChunk(ctx context.Context, object string, encrypted []byte) (*OffsiteUsage, error) {
	if !m.Target.holds(object) || len(encrypted) == 0 {
		return nil, ErrOffsiteUnverified
	}
	_, usage, err := m.admit(ctx, m.Target, object, encrypted)
	return usage, err
}

// A sibling with the same leading characters is foreign.
func validOffsiteKey(key string) bool {
	return fs.ValidPath(key) && key != "." && !strings.ContainsAny(key, "\\\x00\r\n")
}

func (m IncludedOffsite) admit(ctx context.Context, target OffsiteTarget, object string, encrypted []byte) (OffsiteTerms, *OffsiteUsage, error) {
	var terms OffsiteTerms
	if target != m.Target || target.BackupTargetRef == "" || target.CustodyAttestationRef == "" ||
		!target.scoped() || strings.TrimSpace(m.Scope) == "" || m.Resolve == nil || m.Storage == nil {
		return terms, nil, ErrOffsiteUnverified
	}
	lease, err := m.Storage.Lock(ctx, target, m.Scope)
	if err != nil || lease == nil {
		return terms, nil, ErrOffsiteUnverified
	}
	defer lease.Release()
	grant, err := m.Resolve(ctx, target, m.Scope)
	if err != nil {
		return terms, nil, ErrOffsiteUnverified
	}
	if grant.State == "none" || grant.State == "paused" {
		return terms, nil, ErrOffsiteNotIncluded
	}
	if grant.State != "included" || grant.Copy == nil || !grant.Copy.valid() {
		return terms, nil, ErrOffsiteUnverified
	}
	terms = *grant.Copy
	var limit int64
	if terms.MaxBytes != nil {
		limit = *terms.MaxBytes
	}
	before, err := measureOffsite(ctx, lease)
	if err != nil {
		return terms, nil, err
	}
	if limit > 0 && m.Maintenance {
		if before.MaintenanceBytes < 0 || before.MaintenanceBytes > math.MaxInt64-limit {
			return terms, nil, ErrOffsiteUnverified
		}
		limit += before.MaintenanceBytes
	}
	if limit > 0 && limit-before.StoredBytes <= before.Overhead {
		return terms, before, ErrOffsiteLimit
	}
	if object == "" {
		return terms, before, nil
	}
	size := int64(len(encrypted))
	if before.Overhead > math.MaxInt64-size {
		return terms, before, ErrOffsiteUnverified
	}
	bound := size + before.Overhead
	if limit > 0 && bound > limit-before.StoredBytes {
		return terms, before, ErrOffsiteLimit
	}
	put, err := lease.Reserve(ctx, object, bound, limit)
	if errors.Is(err, ErrOffsiteLimit) {
		return terms, before, ErrOffsiteLimit
	}
	if err != nil || put == nil {
		return terms, nil, ErrOffsiteUnverified
	}
	writeErr := put(ctx, encrypted)
	// A lost answer may have committed. Settle even on cancellation; after a
	// process death the next lease does this before any new reservation.
	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	after, err := measureOffsite(settle, lease)
	if err != nil || after.MeasuredAt.Before(before.MeasuredAt) || after.StoredBytes-before.StoredBytes > bound ||
		(limit > 0 && after.StoredBytes > limit) || writeErr != nil {
		return terms, after, ErrOffsiteUnverified
	}
	return terms, after, nil
}

func measureOffsite(ctx context.Context, lease OffsiteLease) (*OffsiteUsage, error) {
	measurement, err := lease.Reconcile(ctx)
	if err != nil || !measurement.BoundEnforced || !measurement.MaintenanceReserved ||
		measurement.StoredBytes < 0 || measurement.Overhead < 0 || measurement.MeasuredAt.IsZero() ||
		measurement.MeasuredAt.After(time.Now()) || time.Since(measurement.MeasuredAt) > 5*time.Minute {
		return nil, ErrOffsiteUnverified
	}
	return &OffsiteUsage{OffsiteMeasurement: measurement, RemoteCopyGB: float64(measurement.StoredBytes) / 1e9}, nil
}
