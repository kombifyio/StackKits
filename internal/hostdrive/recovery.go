package hostdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"filippo.io/age"
)

const sealedKeyAPIVersion = "stackkit.drive-repository-key/v1"

type sealedKey struct {
	APIVersion string `json:"apiVersion"`
	Passphrase []byte `json:"passphrase"`
}

// SealKey encrypts the repository passphrase to one recovery key, so the
// drive alone is worthless to a finder and enough for the owner. A joined
// server seals to Home's recovery key, which identity.RecoveryRecipient
// returns from the Owner-signed statement.
func SealKey(recipient age.Recipient, passphrase []byte) ([]byte, error) {
	if len(passphrase) == 0 {
		return nil, errors.New("the backup has no passphrase to seal")
	}
	if recipient == nil {
		return nil, errors.New("the backup has no recovery key to seal to")
	}
	plain, err := json.Marshal(sealedKey{APIVersion: sealedKeyAPIVersion, Passphrase: passphrase})
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	var out bytes.Buffer
	writer, err := age.Encrypt(&out, recipient)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(plain); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func openKey(sealed []byte, recovery age.Identity) ([]byte, error) {
	reader, err := age.Decrypt(bytes.NewReader(sealed), recovery)
	if err != nil {
		return nil, errors.New("this recovery key does not open these copies")
	}
	plain, err := io.ReadAll(io.LimitReader(reader, (4<<10)+1))
	defer clear(plain)
	if err != nil || len(plain) > 4<<10 {
		return nil, errors.New("the key file next to the copies is damaged")
	}
	var key sealedKey
	if json.Unmarshal(plain, &key) != nil || key.APIVersion != sealedKeyAPIVersion || len(key.Passphrase) == 0 || bytes.ContainsAny(key.Passphrase, "\r\n") {
		return nil, errors.New("the key file next to the copies is damaged")
	}
	return key.Passphrase, nil
}

// RestoredSource is one backed-up folder written back from a drive.
type RestoredSource struct {
	Source     string    `json:"source"`
	SnapshotAt time.Time `json:"snapshotAt"`
	Path       string    `json:"path"`
}

type kopiaSnapshot struct {
	ID     string `json:"id"`
	Source struct {
		Path string `json:"path"`
	} `json:"source"`
	EndTime    time.Time `json:"endTime"`
	Incomplete string    `json:"incomplete"`
	RootEntry  struct {
		Summary struct {
			Failed int   `json:"numFailed"`
			Size   int64 `json:"size"`
		} `json:"summ"`
	} `json:"rootEntry"`
}

// better prefers a snapshot without unreadable files, then the newer one.
func (s kopiaSnapshot) better(than kopiaSnapshot) bool {
	if whole := s.RootEntry.Summary.Failed == 0; whole != (than.RootEntry.Summary.Failed == 0) {
		return whole
	}
	return s.EndTime.After(than.EndTime)
}

// restoreSource is a repository to read. One with libraries only counts for the
// photos in it and cannot replace a folder of the other backup.
type restoreSource struct {
	repository string
	libraries  bool
}

var kopiaObjectID = regexp.MustCompile(`^[a-z0-9]{8,64}$`)

// Restore writes the newest snapshot of every backed-up folder below to. It
// needs nothing of the lost server: only the drive, Docker and the recovery
// key. The drive is mounted read-only and the container has no network.
func Restore(ctx context.Context, root string, stored StoredCopy, recovery age.Identity, to, image string, log io.Writer) ([]RestoredSource, error) {
	if len(stored.sealedKey) == 0 {
		return nil, errors.New("this copy holds no key for the owner's recovery key, so only the server that wrote it can read it")
	}
	passphrase, err := openKey(stored.sealedKey, recovery)
	if err != nil {
		return nil, err
	}
	defer clear(passphrase)
	drive, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = drive.Close() }()
	if err := onlyFiles(root, stored.Repository); err != nil {
		return nil, err
	}
	sources := []restoreSource{{repository: filepath.Join(root, filepath.FromSlash(stored.Repository))}}
	libraries := path.Join(path.Dir(stored.Repository), librariesDirectory)
	// Anything in the folder counts: a photo copy that lost its first file has
	// to be reported, not skipped.
	entries, err := readFolder(drive, libraries)
	if err == nil {
		err = onlyFiles(root, libraries)
	}
	switch {
	case err == nil && len(entries) != 0:
		sources = append(sources, restoreSource{repository: filepath.Join(root, filepath.FromSlash(libraries)), libraries: true})
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("read the photos on the drive: %w", err)
	}
	return restoreNewest(ctx, sources, passphrase, to, image, log)
}

// restoreNewest writes the newest snapshot of every folder in the sources into
// an empty folder. A source that cannot be read does not keep the others from
// coming back; the error then comes with what was restored.
func restoreNewest(ctx context.Context, sources []restoreSource, passphrase []byte, to, image string, log io.Writer) ([]RestoredSource, error) {
	target, err := filepath.Abs(to)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(target, 0o700); err != nil {
		return nil, err
	}
	if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
		return nil, errors.Join(errors.New("the folder to restore into must be empty"), err)
	}
	if target, err = filepath.EvalSymlinks(target); err != nil {
		return nil, err
	}
	output, err := bindMount(target, "/restore", false)
	if err != nil {
		return nil, err
	}
	const connect = "kopia repository connect filesystem --path /repository --readonly --no-persist-credentials >&2\n"
	type candidate struct {
		kopiaSnapshot
		reader int
	}
	newest := map[string]candidate{}
	readers := make([]kopiaRun, len(sources))
	var failures error
	for i, source := range sources {
		mount, err := bindMount(source.repository, "/repository", true)
		if err != nil {
			return nil, err
		}
		readers[i] = kopiaRun{image: image, passphrase: passphrase, mounts: []string{mount, output}, log: log}
		listing, err := readers[i].run(ctx, connect+"exec kopia snapshot list --all --json")
		if err != nil {
			what := "the copy"
			if source.libraries {
				what = "the copy of the photos"
			}
			failures = errors.Join(failures, fmt.Errorf("read %s: %w", what, err))
			continue
		}
		var snapshots []kopiaSnapshot
		if err := json.Unmarshal(listing, &snapshots); err != nil {
			failures = errors.Join(failures, errors.New("the snapshot list of the copy could not be read"))
			continue
		}
		usable := false
		for _, snapshot := range snapshots {
			folder := snapshot.Source.Path
			if snapshot.Incomplete != "" || !kopiaObjectID.MatchString(snapshot.ID) || !path.IsAbs(folder) || path.Clean(folder) != folder || folder == "/" ||
				strings.HasPrefix(folder, librarySourcePrefix) != source.libraries {
				continue
			}
			usable = true
			if have, ok := newest[folder]; !ok || snapshot.better(have.kopiaSnapshot) {
				newest[folder] = candidate{snapshot, i}
			}
		}
		// Lost index files make a repository look empty instead of damaged.
		if !usable && source.libraries {
			failures = errors.Join(failures, errors.New("a copy of the photos holds no finished copy or is damaged"))
		}
	}
	// Of two folders one inside the other, as after a change of what a snapshot
	// holds, the newer one counts. Mixing both would damage a database.
	folders := slices.SortedFunc(maps.Keys(newest), func(a, b string) int { return newest[b].EndTime.Compare(newest[a].EndTime) })
	var restored []RestoredSource
	for _, folder := range folders {
		if slices.ContainsFunc(restored, func(r RestoredSource) bool {
			return strings.HasPrefix(folder+"/", r.Source+"/") || strings.HasPrefix(r.Source+"/", folder+"/")
		}) {
			continue
		}
		snapshot := newest[folder]
		if _, err := readers[snapshot.reader].run(ctx, connect+`mkdir -p "$2"; exec kopia snapshot restore "$1" "$2" >&2`, snapshot.ID, "/restore"+folder); err != nil {
			failures = errors.Join(failures, fmt.Errorf("read %s: %w", folder, err))
			if ctx.Err() != nil {
				return restored, failures
			}
			continue
		}
		restored = append(restored, RestoredSource{Source: folder, SnapshotAt: snapshot.EndTime, Path: filepath.Join(target, filepath.FromSlash(folder))})
	}
	if len(restored) == 0 && failures == nil {
		return nil, errors.New("the copy holds no complete snapshot")
	}
	slices.SortFunc(restored, func(a, b RestoredSource) int { return strings.Compare(a.Source, b.Source) })
	return restored, failures
}
