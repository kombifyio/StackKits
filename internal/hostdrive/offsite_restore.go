package hostdrive

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"filippo.io/age"
)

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

// offsiteRead opens a store for reading only. It never writes there, so a
// restore works with a key that may only read and changes nothing for a server
// that still copies.
const offsiteRead = `OFFSITE_PASSWORD="$KOPIA_PASSWORD"
identity="--readonly"
` + offsiteAccess + `attach connect >&2
`

func (s OffsiteStore) opened(prefix, script, image string, log io.Writer, mounts ...string) repository {
	return repository{open: script, args: s.args(prefix),
		kopia: kopiaRun{image: image, passphrase: s.Passphrase, mounts: mounts, log: log, online: true, loopback: s.Loopback, secrets: s.secrets()}}
}

func (s OffsiteStore) reader(prefix, image string, log io.Writer, mounts ...string) repository {
	return s.opened(prefix, offsiteRead, image, log, mounts...)
}

func (s OffsiteStore) recordWriter(image string, log io.Writer) repository {
	return s.opened(s.Prefix, `OFFSITE_PASSWORD="$KOPIA_PASSWORD"
identity="--override-hostname=kombify --override-username=`+offsiteRecordUser+`"
`+offsiteAccess+`attach connect >&2
`, image, log)
}

// Homes lists what the store holds, the newest copy first.
func (s OffsiteStore) Homes(ctx context.Context, image string) ([]StoredHome, error) {
	if err := s.Export.Authorize(ctx, time.Now()); err != nil {
		return nil, err
	}
	snapshots, err := s.reader(s.Prefix, image, io.Discard).list(ctx)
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
	return homesOf(data, records), nil
}

// Record reads the settings and keys that belong to the copy. The caller
// clears them.
func (s OffsiteStore) Record(ctx context.Context, home StoredHome, image string) ([]byte, error) {
	if err := s.Export.Authorize(ctx, time.Now()); err != nil {
		return nil, err
	}
	return readHomeRecord(ctx, s.reader(s.Prefix, image, io.Discard), home)
}

// Photos returns the newest copy of every photo library, by Docker volume. A
// store without photos returns none.
func (s OffsiteStore) Photos(ctx context.Context, _ StoredHome, image string) (map[string]StoredFolder, error) {
	if err := s.Export.Authorize(ctx, time.Now()); err != nil {
		return nil, err
	}
	snapshots, err := s.reader(s.Prefix+offsitePhotosPrefix, image, io.Discard).list(ctx)
	if err != nil {
		if strings.Contains(err.Error(), offsiteEmptyPlace) {
			return nil, nil
		}
		return nil, err
	}
	return newestLibraries(snapshots), nil
}

// RestoreFolder writes one folder of a copy into target.
func (s OffsiteStore) RestoreFolder(ctx context.Context, folder StoredFolder, target, image string, log io.Writer) error {
	if err := s.Export.Authorize(ctx, time.Now()); err != nil {
		return err
	}
	prefix := s.Prefix
	if strings.HasPrefix(folder.Source, librarySourcePrefix) {
		prefix += offsitePhotosPrefix
	}
	return restoreFolder(ctx, folder, target, func(mount string) (repository, error) {
		return s.reader(prefix, image, log, mount), nil
	})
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

// OffsiteExport describes a single authenticated read session. The delivery
// channel binds this to the store and key before releasing any read credential.
// An expired write grant or unavailable meter must not strand retained copies.
type OffsiteExport struct {
	State           string
	EndedAt         time.Time
	KeyRef          string
	OwnerInitiated  bool
	Operator        bool
	ManagedHardware bool
	OperatorOptIn   bool
	// Opening a formerly operator-readable copy after a custody change
	// requires the owner. Never apply a later opt-in to a prior key.
	CurrentKeyRef string
	NotifyOpening func(context.Context, string) error
	notice        sync.Once
	noticeErr     error
}

var (
	ErrOffsiteReadOnly     = errors.New("an export cannot change off-site copies")
	ErrOffsiteExportDenied = errors.New("off-site export is unavailable for this plan window or key")
)

// Deadline is exclusive, including at the exact end of the thirtieth day.
func (a *OffsiteExport) Deadline() time.Time {
	if a.EndedAt.IsZero() {
		return time.Time{}
	}
	return a.EndedAt.UTC().Add(30 * 24 * time.Hour)
}

func (a *OffsiteExport) Authorize(ctx context.Context, now time.Time) error {
	if a == nil {
		return nil // direct owner store
	}
	if !a.OwnerInitiated || a.KeyRef == "" || now.IsZero() {
		return ErrOffsiteExportDenied
	}
	switch a.State {
	case "included", "paused":
		if !a.EndedAt.IsZero() {
			return ErrOffsiteExportDenied
		}
	case "none":
		if a.EndedAt.IsZero() || now.Before(a.EndedAt) || !now.Before(a.Deadline()) {
			return ErrOffsiteExportDenied
		}
	default:
		return ErrOffsiteExportDenied
	}
	if a.Operator {
		if !a.ManagedHardware || !a.OperatorOptIn || a.CurrentKeyRef != a.KeyRef || a.NotifyOpening == nil {
			return ErrOffsiteExportDenied
		}
		a.notice.Do(func() { a.noticeErr = a.NotifyOpening(ctx, a.KeyRef) })
		if a.noticeErr != nil {
			return ErrOffsiteExportDenied
		}
	}
	return nil
}
