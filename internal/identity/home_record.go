package identity

// The home record: what a server keeps beside the data of its applications and
// needs to become the same home again on another machine. The StackSpec, the
// custody (Owner key, sign-in and CA keys, application passwords, device
// registry) and the settings made on this server. A copy of the volumes alone
// cannot be used: without the keys Pocket ID does not open its own database, and
// the applications do not know the passwords of theirs.
//
// Format: a tar stream with manifest.json, stack-spec.yaml and
// resolved-plan.json first and the files of the workspace below workspace/. It
// is not encrypted here. It holds every key of the home, so a caller hands it
// straight to an encrypted store and never writes it to a disk.

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

const (
	HomeRecordSchema = "stackkit.home-record/v1"

	homeRecordManifestEntry = "manifest.json"
	homeRecordSpecEntry     = "stack-spec.yaml"
	homeRecordPlanEntry     = "resolved-plan.json"
	homeRecordFilesPrefix   = "workspace/"
	homeRecordCustody       = ".stackkit/custody"
	homeRecordBackupCustody = ".stackkit/custody/backup"
	homeRecordApplications  = ".stackkit/runtime/applications"
	homeRecordComposeFile   = "compose.yaml"
	// The record is settings and keys, usually well below one megabyte.
	homeRecordMaxBytes = 64 << 20
	homeRecordAttempts = 10
	homeRecordPause    = 300 * time.Millisecond
)

// homeRecordState is what the record takes from the workspace outside the
// custody: choices and results nobody could generate again. Everything not
// named here is rendered by generate and apply, or tells what this one server
// did or still had to do.
var homeRecordState = []string{
	"inventory.yaml", "inventory.json", ".stackkit/inventory.yaml", ".stackkit/inventory.json",
	".stackkit/setup", ".stackkit/loxone-credential.json", ".stackkit/home-graph",
	".stackkit/own-applications", ".stackkit/image-identity-trust.json", ".stackkit/platform.json",
	".stackkit/paperwork/compose.yaml", ".stackkit/paperwork/auth-mode",
	".stackkit/lifecycle", ".stackkit/service-control/desired-state.json", ".stackkit/network-watch.disabled",
	".stackkit/fleet", ".stackkit/evidence/owner-runtime-binding.json", ".stackkit/evidence/federation-bindings",
	".stackkit/offline-recovery/revocations.json", ".stackkit/mcp/repair-policy.json",
	// Which release of an application its data belongs to. Without it Apply
	// refuses the data of Photos and Media: a wrong release would damage them.
	homeRecordApplications,
}

// homeRecordLeftOut is what stays behind of the custody. New custody goes along
// unless it is named here: a forgotten key would show only after the loss.
var homeRecordLeftOut = []string{
	// Open sessions, pending and used approvals. People sign in again.
	homeBrowserSessionKeyPath, homeDBSCStatePath, homeAppOIDCSessionsFile, homeAppHostsFile, homeJoinedAppAddressesFile, homeJoinedAppRoutesFile, homeAppPassesFile,
	homeStepUpRequestsDir, homeStepUpConsumedDir, albumReadDir, ".stackkit/custody/owner-step-up-consumed",
	".stackkit/custody/federation-control/actions", ".stackkit/custody/federation-control/nonces",
	// Bound to this server or to the devices signed in to it.
	homeAgentLinkPath, homeAgentLinkDir, homePushSubscriptionsPath, homePushDeliveredPath, ".stackkit/custody/home-verifier/pocketid-device-client",
	".stackkit/custody/recovery/paused-runtime.json", ".stackkit/custody/backups",
	// kombify Me's tunnel for the sign-in name; a new server gets its own.
	".stackkit/custody/remote-reach/signin",
}

// homeRecordBackupFiles is all the record takes from the backup custody: the key
// of the local repository. The access to a store, the key to which such an
// access is delivered and what the Wallet delivered belong to this one server;
// a new one gets its own.
var homeRecordBackupFiles = []string{"kopia-passphrase", "metadata.json"}

// HomeRecord is one record before it is written. The caller names what the
// workspace alone does not tell.
type HomeRecord struct {
	StackKitsVersion string
	// Spec and Plan are the StackSpec and the resolved plan this server runs
	// with. SpecPath is where the StackSpec lay.
	Spec, Plan []byte
	SpecPath   string
	// BackupPolicy tells which folder of the backup is which Docker volume.
	BackupPolicy json.RawMessage
	// WalletItems names what the Wallet delivered to this server. The values
	// stay behind and are delivered to a new server again.
	WalletItems []string
	// MemberCopy records the Cloud server of a Modern Homelab. The archive
	// then holds no workspace file: only the manifest, the StackSpec, the
	// plan and the backup policy.
	MemberCopy bool
}

// MemberCopyOmissions is what a Cloud member's copy says it does not hold.
// The copy has no workspace file at all.
var MemberCopyOmissions = []string{
	"the Owner key",
	"the sign-in accounts",
	"a key of Home",
	"every workspace file",
}

// HomeRecordManifest describes one record. It holds no secret.
type HomeRecordManifest struct {
	Schema           string          `json:"schema"`
	CreatedAt        time.Time       `json:"createdAt"`
	StackKitsVersion string          `json:"stackkitsVersion"`
	SpecPath         string          `json:"specPath"`
	BackupPolicy     json.RawMessage `json:"backupPolicy"`
	WalletItems      []string        `json:"walletItems,omitempty"`
	// MemberCopy is set on the Cloud server of a Modern Homelab. DoesNotHold
	// then names what the copy leaves out, including every workspace file.
	MemberCopy  bool               `json:"memberCopy,omitempty"`
	DoesNotHold []string           `json:"doesNotHold,omitempty"`
	Files       []RecoverySetEntry `json:"files"`
}

type homeRecordFile struct {
	path string
	info fs.FileInfo
	data []byte
}

// Archive returns the record with the files of the workspace root. The result
// holds secrets: the caller clears it after use.
func (r HomeRecord) Archive(root string, now time.Time) ([]byte, error) {
	if len(r.Spec) == 0 || len(r.Plan) == 0 || len(r.Spec)+len(r.Plan) > homeRecordMaxBytes {
		return nil, errors.New("identity: the StackSpec or the resolved plan of this server cannot be recorded")
	}
	spec, plan := r.Spec, r.Plan
	var files []homeRecordFile
	var err error
	if !r.MemberCopy {
		files, err = readHomeRecordFiles(root)
	}
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, file := range files {
			clear(file.data)
		}
	}()
	manifest := HomeRecordManifest{Schema: HomeRecordSchema, CreatedAt: now.UTC().Truncate(time.Second),
		StackKitsVersion: r.StackKitsVersion, SpecPath: r.SpecPath, BackupPolicy: r.BackupPolicy, WalletItems: r.WalletItems}
	if r.MemberCopy {
		manifest.MemberCopy = true
		manifest.DoesNotHold = append([]string(nil), MemberCopyOmissions...)
		manifest.Files = []RecoverySetEntry{}
	}
	size := len(r.Spec) + len(r.Plan) + 64<<10
	for _, file := range files {
		size += len(file.data) + 4<<10
		header, err := tar.FileInfoHeader(file.info, "")
		if err != nil {
			return nil, err
		}
		entry := RecoverySetEntry{Path: file.path, Dir: file.info.IsDir(), Mode: uint32(file.info.Mode().Perm()), UID: header.Uid, GID: header.Gid}
		if !entry.Dir {
			digest := sha256.Sum256(file.data)
			entry.Size, entry.SHA256 = int64(len(file.data)), hex.EncodeToString(digest[:])
		}
		manifest.Files = append(manifest.Files, entry)
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.Grow(size + len(raw))
	archive := tar.NewWriter(&out)
	write := func(header *tar.Header, data []byte) error {
		header.ModTime, header.Format = header.ModTime.Truncate(time.Second), tar.FormatPAX
		if err := archive.WriteHeader(header); err != nil {
			return err
		}
		_, err := archive.Write(data)
		return err
	}
	for _, item := range []struct {
		name string
		data []byte
	}{{homeRecordManifestEntry, raw}, {homeRecordSpecEntry, spec}, {homeRecordPlanEntry, plan}} {
		if err := write(&tar.Header{Name: item.name, Mode: 0o600, Size: int64(len(item.data)), Typeflag: tar.TypeReg, ModTime: manifest.CreatedAt}, item.data); err != nil {
			return nil, err
		}
	}
	for i, file := range files {
		entry := manifest.Files[i]
		header := &tar.Header{Name: homeRecordFilesPrefix + file.path, Mode: int64(entry.Mode), Uid: entry.UID, Gid: entry.GID, Size: entry.Size, Typeflag: tar.TypeReg, ModTime: file.info.ModTime()}
		if entry.Dir {
			header.Name, header.Typeflag = header.Name+"/", tar.TypeDir
		}
		if err := write(header, file.data); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// readHomeRecordFiles reads one state of the workspace. The home keeps working
// meanwhile, so everything is read again when anything changed from the first to
// the last file.
func readHomeRecordFiles(root string) ([]homeRecordFile, error) {
	held, err := confinedfs.Open(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = held.Close() }()
	tx, err := held.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Close() }()
	for attempt := 1; ; attempt++ {
		files, err := listHomeRecordFiles(tx)
		if err == nil {
			err = fillHomeRecordFiles(tx, files)
		}
		if err == nil {
			var after []homeRecordFile
			if after, err = listHomeRecordFiles(tx); err == nil && slices.EqualFunc(files, after, sameHomeRecordFile) {
				return files, nil
			}
		}
		for _, file := range files {
			clear(file.data)
		}
		var refused *confinedfs.Error
		if attempt == homeRecordAttempts || errors.Is(err, errHomeRecordSize) || errors.As(err, &refused) && refused.Code == confinedfs.ErrUnsafeEntry {
			return nil, errors.Join(errors.New("identity: the settings and keys of this server could not be read as one state"), err)
		}
		time.Sleep(homeRecordPause)
	}
}

var errHomeRecordSize = fmt.Errorf("identity: the settings and keys of this server are larger than %d MiB", homeRecordMaxBytes>>20)

func listHomeRecordFiles(tx *confinedfs.Transaction) ([]homeRecordFile, error) {
	var files []homeRecordFile
	for _, name := range append(slices.Clone(homeRecordState), homeRecordCustody) {
		entries, err := tx.WalkExcluding(name, leftOutOfHomeRecord)
		if errors.Is(err, fs.ErrNotExist) && name != homeRecordCustody {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			files = append(files, homeRecordFile{path: entry.Path, info: entry.Info})
		}
	}
	return files, nil
}

func fillHomeRecordFiles(tx *confinedfs.Transaction, files []homeRecordFile) error {
	remaining := int64(homeRecordMaxBytes)
	for i := range files {
		if files[i].info.IsDir() {
			continue
		}
		if files[i].info.Size() >= remaining {
			return errHomeRecordSize
		}
		data, info, err := tx.ReadStableBounded(files[i].path, remaining)
		if err != nil {
			return err
		}
		files[i].data, files[i].info = data, info
		remaining -= int64(len(data))
	}
	return nil
}

func sameHomeRecordFile(before, after homeRecordFile) bool {
	return before.path == after.path && os.SameFile(before.info, after.info) && before.info.Mode() == after.info.Mode() &&
		(before.info.IsDir() || before.info.Size() == after.info.Size() && before.info.ModTime().Equal(after.info.ModTime()))
}

func leftOutOfHomeRecord(name string) bool {
	base := path.Base(name)
	if base == ".stackkits-control" || strings.HasPrefix(base, ".stackkit-tmp-") || slices.Contains(homeRecordLeftOut, name) {
		return true
	}
	if path.Dir(name) == homeRecordBackupCustody {
		return !slices.Contains(homeRecordBackupFiles, base)
	}
	return leftOutOfApplicationRuntime(name)
}

// leftOutOfApplicationRuntime keeps only the Compose file of an application.
// Its private environment can hold values the Wallet delivered, and everything
// else there is rendered again, a lock or the state of this one server.
func leftOutOfApplicationRuntime(name string) bool {
	rest, below := strings.CutPrefix(name, homeRecordApplications+"/")
	if !below {
		return false
	}
	project, file, inside := strings.Cut(rest, "/")
	return !strings.HasPrefix(project, "stackkit-") || inside && file != homeRecordComposeFile
}
