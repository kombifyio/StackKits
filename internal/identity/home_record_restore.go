package identity

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

// ErrHomeAlreadyHere refuses a restore onto a server that already is a home.
var ErrHomeAlreadyHere = errors.New("identity: this workspace already holds a home; restore into an empty one on a new server")

const (
	homeRestorePath   = ".stackkit/home-restore.json"
	homeRestoreSchema = "stackkit.home-restore/v1"
)

// homeRestoreState is written before the first change, so that an interrupted
// restore can be told from a home and is started again from the beginning.
type homeRestoreState struct {
	Schema string `json:"schema"`
	CopyID string `json:"copyId"`
	// Volumes are the Docker volumes a restore has claimed here. Only these may
	// be replaced when it is started again.
	Volumes    []string   `json:"volumes"`
	StartedAt  time.Time  `json:"startedAt"`
	RestoredAt *time.Time `json:"restoredAt,omitempty"`
}

// HomeRecordContents is a home record read back from a store and checked.
type HomeRecordContents struct {
	Manifest   HomeRecordManifest
	Spec, Plan []byte
	files      [][]byte
}

// ReadHomeRecord checks a record completely before anything of it is used: its
// format, every digest, and that it names no path a record does not hold.
func ReadHomeRecord(archive []byte) (*HomeRecordContents, error) {
	damaged := errors.New("identity: the settings and keys in this copy are damaged")
	reader := tar.NewReader(bytes.NewReader(archive))
	next := func(name string, dir bool) (*tar.Header, []byte, error) {
		header, err := reader.Next()
		if err != nil || strings.TrimSuffix(header.Name, "/") != name || header.Size > homeRecordMaxBytes ||
			dir != (header.Typeflag == tar.TypeDir) || !dir && header.Typeflag != tar.TypeReg {
			return nil, nil, damaged
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			return nil, nil, damaged
		}
		return header, data, nil
	}
	_, raw, err := next(homeRecordManifestEntry, false)
	if err != nil {
		return nil, err
	}
	contents := &HomeRecordContents{}
	if err := json.Unmarshal(raw, &contents.Manifest); err != nil {
		return nil, damaged
	}
	if contents.Manifest.Schema != HomeRecordSchema {
		return nil, fmt.Errorf("identity: this copy was written by StackKits %s in a format this release does not read", contents.Manifest.StackKitsVersion)
	}
	if _, contents.Spec, err = next(homeRecordSpecEntry, false); err != nil {
		return nil, err
	}
	if _, contents.Plan, err = next(homeRecordPlanEntry, false); err != nil {
		return nil, err
	}
	if contents.Manifest.MemberCopy && len(contents.Manifest.Files) > 0 {
		return nil, errors.New("identity: this Cloud server's copy names a workspace file, which it must not hold")
	}
	for _, entry := range contents.Manifest.Files {
		if !homeRecordHolds(entry.Path) {
			return nil, fmt.Errorf("identity: this copy names %q, which a record of this release does not hold; use StackKits %s or newer", entry.Path, contents.Manifest.StackKitsVersion)
		}
		_, data, err := next(homeRecordFilesPrefix+entry.Path, entry.Dir)
		if err != nil {
			return nil, err
		}
		if digest := sha256.Sum256(data); !entry.Dir && hex.EncodeToString(digest[:]) != entry.SHA256 {
			return nil, damaged
		}
		contents.files = append(contents.files, data)
	}
	if _, err := reader.Next(); !errors.Is(err, io.EOF) || len(contents.Spec) == 0 {
		return nil, damaged
	}
	return contents, nil
}

// homeRecordHolds admits the paths Archive writes and nothing else.
func homeRecordHolds(name string) bool {
	if !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	for parent := name; parent != "."; parent = filepath.ToSlash(filepath.Dir(parent)) {
		if leftOutOfHomeRecord(parent) {
			return false
		}
	}
	return slices.ContainsFunc(append(slices.Clone(homeRecordState), homeRecordCustody), func(root string) bool {
		return name == root || strings.HasPrefix(name, root+"/")
	})
}

// Clear wipes the secrets of the record.
func (c *HomeRecordContents) Clear() {
	for _, data := range c.files {
		clear(data)
	}
}

// SpecPath is where the StackSpec goes in the new workspace.
func (c *HomeRecordContents) SpecPath() string {
	if name := c.Manifest.SpecPath; fs.ValidPath(name) && name != "." && !strings.Contains(name, "\\") {
		return name
	}
	return homeRecordSpecEntry
}

// BeginHomeRestore claims an empty workspace and the named Docker volumes for
// one copy. What an interrupted restore wrote into the workspace is removed, and
// resumed is the copy it had begun with. fresh refuses a volume no restore has
// claimed here and that is not empty; it runs before anything changes.
func BeginHomeRestore(root, copyID string, volumes []string, now time.Time, fresh func(volume string) error) (resumed string, err error) {
	err = withHomeRestore(root, func(tx *confinedfs.Transaction) error {
		occupied := func(names ...string) error {
			for _, name := range names {
				if exists, _, err := tx.Exists(name); err != nil || exists {
					return errors.Join(ErrHomeAlreadyHere, err)
				}
			}
			return nil
		}
		// The StackSpec comes last in a restore. A workspace with one is a home,
		// also when somebody set it up anew after a restore that did not finish.
		if err := occupied(homeRecordSpecEntry, "kombination.yaml"); err != nil {
			return err
		}
		owned := append([]string{homeRecordCustody}, homeRecordState...)
		var begun homeRestoreState
		raw, _, err := tx.ReadStableBounded(homeRestorePath, 64<<10)
		switch {
		case err == nil:
			if json.Unmarshal(raw, &begun) != nil || begun.Schema != homeRestoreSchema || begun.RestoredAt != nil || begun.CopyID == "" {
				return ErrHomeAlreadyHere
			}
		case !errors.Is(err, fs.ErrNotExist):
			return err
		default:
			if err := occupied(owned...); err != nil {
				return err
			}
		}
		claimed := slices.Clone(begun.Volumes)
		for _, volume := range volumes {
			if slices.Contains(claimed, volume) {
				continue
			}
			if err := fresh(volume); err != nil {
				return err
			}
			claimed = append(claimed, volume)
		}
		if resumed = begun.CopyID; resumed != "" {
			for _, name := range owned {
				if err := tx.RemoveTree(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			}
		}
		return writeHomeRestoreState(tx, homeRestoreState{Schema: homeRestoreSchema, CopyID: copyID, Volumes: claimed, StartedAt: now.UTC()})
	})
	return resumed, err
}

func writeHomeRestoreState(tx *confinedfs.Transaction, state homeRestoreState) error {
	return writeRestoreState(tx, homeRestorePath, state)
}

const (
	memberVolumeRestorePath   = ".stackkit/member-volume-restore.json"
	memberVolumeRestoreSchema = "stackkit.member-volume-restore/v1"
)

// PrepareMemberVolumeRestore records which Docker volumes a Cloud member
// restore may replace. The workspace files stay as the join left them. A
// volume an earlier attempt of this copy already claimed skips fresh; any
// other volume must pass fresh before the claim is written. A claim for
// another copy is refused and nothing is changed. claimed are the volumes the
// earlier attempt may already hold.
func PrepareMemberVolumeRestore(root, copyID string, volumes []string, now time.Time, fresh func(volume string) error) (claimed []string, err error) {
	err = withHomeRestore(root, func(tx *confinedfs.Transaction) error {
		var begun homeRestoreState
		raw, _, readErr := tx.ReadStableBounded(memberVolumeRestorePath, 64<<10)
		switch {
		case readErr == nil:
			if json.Unmarshal(raw, &begun) != nil || begun.Schema != memberVolumeRestoreSchema || begun.CopyID == "" {
				return errors.New("identity: the state of this restore is not readable")
			}
			if begun.CopyID != copyID {
				return errors.New("identity: a restore of another copy was started here, and nothing was changed")
			}
			claimed = append([]string(nil), begun.Volumes...)
		case !errors.Is(readErr, fs.ErrNotExist):
			return readErr
		}
		for _, volume := range volumes {
			if slices.Contains(claimed, volume) {
				continue
			}
			if err := fresh(volume); err != nil {
				return err
			}
		}
		if begun.StartedAt.IsZero() {
			begun.StartedAt = now.UTC()
		}
		begun.Schema, begun.CopyID, begun.Volumes = memberVolumeRestoreSchema, copyID, append([]string(nil), volumes...)
		return writeRestoreState(tx, memberVolumeRestorePath, begun)
	})
	return claimed, err
}

// CompleteMemberVolumeRestore drops the claim after every volume of this copy
// was restored. The same copy then meets the fresh-volume check and cannot
// delete live volumes. An interrupted restore leaves the claim, so it can be
// repeated.
func CompleteMemberVolumeRestore(root string) error {
	return withHomeRestore(root, func(tx *confinedfs.Transaction) error {
		err := tx.RemoveTree(memberVolumeRestorePath)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
}

func writeRestoreState(tx *confinedfs.Transaction, path string, state homeRestoreState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := tx.MkdirAll(".stackkit", 0o700); err != nil {
		return err
	}
	if err := tx.RemoveTree(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return tx.WriteFileExclusive(path, raw, 0o600)
}

// InstallFiles writes the settings and keys into the workspace claimed with
// BeginHomeRestore, but not yet the StackSpec: until Finish nothing can be
// generated or started from them.
func (c *HomeRecordContents) InstallFiles(root string) error {
	return withHomeRestore(root, func(tx *confinedfs.Transaction) error {
		for i, entry := range c.Manifest.Files {
			if err := tx.MkdirAll(filepath.ToSlash(filepath.Dir(entry.Path)), 0o700); err != nil {
				return err
			}
			mode := fs.FileMode(entry.Mode & 0o777)
			if entry.Dir {
				if err := tx.MkdirAll(entry.Path, mode); err != nil {
					return err
				}
			} else if err := tx.WriteFileExclusive(entry.Path, c.files[i], mode); err != nil {
				return err
			}
			if err := applyRecoveryOwnership(filepath.Join(root, filepath.FromSlash(entry.Path)), entry); err != nil {
				return err
			}
		}
		return nil
	})
}

// EndRestoredAccess withdraws what the copy cannot know to be still right: a
// device, a pending device recovery and a recovery code that were valid when it
// was written may have been withdrawn since. It returns how many devices ended.
func EndRestoredAccess(root string, keepDevices, openedWithRecoveryKey bool, now time.Time) (int, error) {
	invalidateHomeVerifier(root)
	if err := ResetRecoveryAfterRestore(root, openedWithRecoveryKey, now); err != nil && !errors.Is(err, ErrRecoveryNotConfigured) {
		return 0, err
	}
	if keepDevices {
		return 0, nil
	}
	ended, err := revokeHomeDevices(root, func(entry HomeDevice) bool { return !entry.Revoked || entry.RevokedBy == HomeRevokedUnconfirmed }, HomeRevokedByRestore, HomeActor{Owner: true}, now)
	return len(ended.Devices), err
}

// Finish installs the StackSpec, which makes the workspace a home again.
func (c *HomeRecordContents) Finish(root string, now time.Time) error {
	return withHomeRestore(root, func(tx *confinedfs.Transaction) error {
		raw, _, err := tx.ReadStableBounded(homeRestorePath, 64<<10)
		var state homeRestoreState
		if err != nil || json.Unmarshal(raw, &state) != nil {
			return errors.Join(errors.New("identity: the state of this restore is not readable"), err)
		}
		spec := c.SpecPath()
		if err := tx.MkdirAll(filepath.ToSlash(filepath.Dir(spec)), 0o700); err != nil {
			return err
		}
		if err := tx.WriteFileExclusive(spec, c.Spec, 0o600); err != nil {
			return err
		}
		now = now.UTC()
		state.RestoredAt = &now
		return writeHomeRestoreState(tx, state)
	})
}

func withHomeRestore(root string, execute func(*confinedfs.Transaction) error) error {
	held, err := confinedfs.Open(root)
	if err != nil {
		return err
	}
	defer func() { _ = held.Close() }()
	tx, err := held.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Close() }()
	return execute(tx)
}
