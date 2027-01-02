package hostdrive

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

var (
	ErrBackupOrRestoreRunning = errors.New("backup-or-restore-running: workspace lifecycle or backup copy is busy; retry when it finishes")
	ErrMigrationSpace         = errors.New("insufficient free space on destination including reserve")
)

// Native Kopia and restore activation use lifecyclemutation.openLocked.
// Drive copies/restores and photo backups have separate output locks.
var backupLocks = []string{".stackkit/lifecycle-mutations", selectionDirectory, libraryRecordFolder}

func withMigrationLocks(workspace string, control WriterControl, run func() error) (result error) {
	// Lock the actual output roots without initializing another subsystem's
	// journal. Only lifecyclemutation may create its operations directory.
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, root.Close()) }()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, tx.Close()) }()
	for _, key := range backupLocks {
		lock, err := tx.TryAcquireOutputLock(key)
		if errors.Is(err, confinedfs.ErrOutputLockBusy) {
			return ErrBackupOrRestoreRunning
		}
		if err != nil {
			return err
		}
		defer func() { result = errors.Join(result, lock.Release()) }()
	}
	// The CLI also checks signed outstanding restore/backup obligations.
	// lifecyclemutation itself depends on hostdrive.
	if guard, ok := control.(interface{ RequireIdle(string) error }); ok {
		if err := guard.RequireIdle(workspace); err != nil {
			return err
		}
	}
	return tryLock(workspace, bindingDirectory, run)
}

// TryAcquireOutputLock creates its directories and lock file. For a read-only
// preview inspect the same confinedfs identity and existing inode via flock(1).
func backupBusy(ctx context.Context, workspace string) (bool, error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return false, err
	}
	defer root.Close()
	files, err := os.OpenRoot(workspace)
	if err != nil {
		return false, err
	}
	defer files.Close()
	for _, key := range backupLocks {
		digest := sha256.Sum256([]byte(root.RootIdentity().String() + "\x00" + key))
		file, err := files.Open(filepath.Join(".stackkits-control/output-locks", fmt.Sprintf("%x.lock", digest)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		probe := exec.CommandContext(ctx, "flock", "-n", "-E", "75", "3")
		probe.ExtraFiles = []*os.File{file}
		err = probe.Run()
		file.Close()
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 75 {
			return true, nil
		}
		if err != nil {
			return false, err
		}
	}
	return false, nil
}

type LibraryMovePreview struct {
	SourceBytes            int64   `json:"sourceBytes"`
	FileCount              int64   `json:"fileCount"`
	FreeBytes              int64   `json:"freeBytes"`
	ReserveBytes           int64   `json:"reserveBytes"`
	HasRoom                bool    `json:"hasRoom"`
	BackupOrRestoreRunning bool    `json:"backupOrRestoreRunning"`
	EstimatedPauseSeconds  int64   `json:"estimatedPauseSeconds"`
	AssumedDeltaFraction   float64 `json:"assumedDeltaFraction"`
	AssumedBytesPerSecond  int64   `json:"assumedBytesPerSecond"`
	SourceUUID             string  `json:"sourceUUID"`
}

type MigrationProgress struct {
	ID          string         `json:"id"`
	Phase       MigrationStage `json:"phase"`
	BytesCopied int64          `json:"bytesCopied"`
	TotalBytes  int64          `json:"totalBytes"`
}

func PreviewLibraryMove(ctx context.Context, workspace string, req MigrationRequest, h BindingHost) (LibraryMovePreview, error) {
	var p LibraryMovePreview
	s, err := prepareMigration(ctx, workspace, req, h, true)
	if err != nil {
		return p, err
	}
	p.SourceBytes, p.FileCount, p.SourceUUID = s.SourceBytes, s.FileCount, s.SourceDrive.UUID
	p.FreeBytes, err = h.facts().FreeBytes(s.Destination.MountPoint)
	if err != nil {
		return p, err
	}
	p.ReserveBytes = spaceReserve
	p.HasRoom = p.FreeBytes >= spaceReserve && p.SourceBytes <= p.FreeBytes-spaceReserve
	// Include verification reads and a fixed allowance for stop/start. The
	// application checker and device-specific latency may extend the pause.
	p.AssumedDeltaFraction, p.AssumedBytesPerSecond = 0.02, 200<<20
	p.EstimatedPauseSeconds = 2 + int64(math.Ceil(float64(p.SourceBytes)*(5+p.AssumedDeltaFraction)/float64(p.AssumedBytesPerSecond)))
	p.BackupOrRestoreRunning, err = backupBusy(ctx, workspace)
	return p, err
}

func prepareMigration(ctx context.Context, workspace string, req MigrationRequest, h BindingHost, preview bool) (migrationSession, error) {
	records, err := LoadBindings(workspace)
	if err != nil {
		return migrationSession{}, err
	}
	b := req.Source
	if b.ReadOnly || b.State == BindingRefused {
		return migrationSession{}, errMigrationHeld
	}
	r, found := records[b.key()]
	// An explicit server path can identify a plan-owned library that has
	// never lived on an attached disk. Never override an existing location.
	if b.VolumeID == VolumeServer && b.Class.payload() && b.Path != "" && (!found || (r.VolumeID == VolumeServer && r.Path == "" && !r.ReadOnly && r.State != BindingRefused)) {
		b = resolveBinding(BindingRequest{App: b.App, Component: b.Component, Class: b.Class, Existing: &Location{VolumeID: VolumeServer, Path: b.Path}}, nil)
		r.Binding, found = b, true
	}
	if !found || !sameLocation(r.Binding, b) || r.State == BindingRefused || r.ReadOnly || r.Class == ClassMovies || !r.Class.valid() ||
		!path.IsAbs(r.Path) || r.Path == r.MountPoint || r.Fence != nil ||
		(r.Migration != nil && r.Migration.Stage != StageRolledBack && r.Migration.Stage != StageSourceReleased) {
		return migrationSession{}, errMigrationHeld
	}
	if (b.VolumeID == VolumeServer || req.Destination.UUID == VolumeServer || preview) && !b.Class.payload() {
		return migrationSession{}, errors.New("only photo, document and file libraries can move to or from the server disk")
	}
	if err := checkMigrationAccess(records, b.key(), b.Path); err != nil {
		return migrationSession{}, err
	}
	m := &Migration{ID: rand.Text(), Source: r.Binding, Recovery: req.Recovery, DestinationDrive: req.Destination}
	s := migrationSession{workspace, records, m}
	return s, s.preflight(ctx, h, preview)
}

// MigrationDrives is deliberately observational. Detect also performs abandoned
// mount cleanup, which must never run during preview. Include the server volume
// only here, never in the drives offered for formatting or backup.
func MigrationDrives(ctx context.Context, protected ...string) ([]Drive, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "lsblk", "--json", "-b", "-o", lsblkColumns).Output()
	if err != nil {
		return nil, err
	}
	listed, err := mountedFilesystems()
	if err != nil {
		return nil, err
	}
	swaps, err := os.ReadFile("/proc/swaps")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	drives, err := classify(raw, listed, string(swaps), protected)
	if err != nil {
		return nil, err
	}
	var listing struct {
		Devices []blockDevice `json:"blockdevices"`
	}
	if err := json.Unmarshal(raw, &listing); err != nil {
		return nil, err
	}
	mounts := parseMountInfo(listed)
	system := systemDevices(mounts, []string{"/"})
	for _, disk := range listing.Devices {
		if disk.Type != "disk" {
			continue
		}
		anyDevice(disk, func(d blockDevice) bool {
			if _, ok := system[d.MajMin]; !ok || d.UUID == "" {
				return false
			}
			volume := d.volume(Drive{Physical: disk.physical()}, mounts, false)
			volume.ID = VolumeServer
			drives = append(drives, volume)
			return true
		})
	}
	guest, links := virtualMachine(), physicalPaths()
	for i := range drives {
		drives[i].Physical.settle(guest, links[drives[i].Physical.Device])
		drives[i].observe(time.Now().UTC())
	}
	return drives, nil
}

func serverMount(h BindingHost, b Binding, d Drive, writable bool) error {
	if d.ID != VolumeServer || overlaps(b.Path, mediaMountRoot) || !b.Class.payload() || !path.IsAbs(b.Path) || b.Path == "/" || path.Clean(b.Path) != b.Path {
		return ErrChanged
	}
	parent := path.Dir(b.Path)
	real, err := filepath.EvalSymlinks(parent)
	if err != nil {
		if !writable || !errors.Is(err, os.ErrNotExist) {
			return ErrChanged
		}
		// Destination staging paths may not exist yet (notably during --preview).
		// Walk up to the deepest existing ancestor and reject any symlink along it.
		ancestor := path.Dir(parent)
		for {
			info, statErr := os.Lstat(ancestor)
			if statErr == nil {
				if !info.IsDir() {
					return ErrChanged
				}
				if resolved, evalErr := filepath.EvalSymlinks(ancestor); evalErr != nil || resolved != ancestor {
					return ErrChanged
				}
				break
			}
			if !errors.Is(statErr, os.ErrNotExist) || ancestor == "/" {
				return ErrChanged
			}
			ancestor = path.Dir(ancestor)
		}
	} else if real != parent {
		return ErrChanged
	}
	listed, err := h.facts().Mounts()
	if err != nil {
		return err
	}
	var at mount
	for _, m := range parseMountInfo(listed) {
		if m.point == b.Path || strings.HasPrefix(m.point, b.Path+"/") {
			return ErrChanged
		}
		if (m.point == "/" || strings.HasPrefix(b.Path, m.point+"/")) && len(m.point) >= len(at.point) {
			at = m
		}
	}
	device, number, err := h.facts().Device(d.UUID)
	if err != nil {
		return err
	}
	if at.point != d.MountPoint || device != d.Path || at.source != device && (number == "" || at.majMin != number) || at.fsType != d.FSType || (writable && at.readOnly) {
		return ErrChanged
	}
	return nil
}

// Docker deliberately treats parent mounts separately. A parent exposes the
// library too, but cannot be retargeted as if it were the library itself.
type migrationContainers struct{ WriterControl }

func MigrationDockerWriters() WriterControl { return migrationContainers{DockerWriters()} }

func (c migrationContainers) Writers(ctx context.Context, folder string) ([]FencedWriter, error) {
	_, above, err := containersReading(ctx, folder)
	if err != nil {
		return nil, err
	}
	if len(above) > 0 {
		return nil, fmt.Errorf("container %s mounts a parent of %s; stop it before migration", above[0], folder)
	}
	return c.WriterControl.Writers(ctx, folder)
}

// Capture late arrivals before disabling restart policies. A retry preserves
// the policies recorded before the first stop.
func (s migrationSession) remember(writers []FencedWriter) {
	for _, w := range writers {
		if !slices.ContainsFunc(s.Writers, func(p FencedWriter) bool { return p.Name == w.Name }) {
			s.Writers = append(s.Writers, w)
		}
	}
}

// RecoverLibraryMove resumes the side named by the durable journal. Never
// replay a source delta after cutover: even a failed Start may have accepted
// writes. RollbackMigration is the explicit return-to-source path.
func RecoverLibraryMove(ctx context.Context, workspace, id string, h BindingHost, c WriterControl, check func(string) error, progress func(MigrationProgress)) (Migration, error) {
	var m Migration
	if c == nil || check == nil {
		return m, errors.New("writer control and consistency check required")
	}
	err := withMigrationLocks(workspace, c, func() error {
		s, err := migrationByID(workspace, id)
		if err != nil {
			return err
		}
		defer func() { m = *s.Migration }()
		active := s.records[s.Source.key()].Binding
		switch s.Stage {
		case StageCompletedSourceRetained:
			return nil
		case StageCutover:
			if !sameLocation(active, s.Destination) || s.SHA256 == "" {
				return ErrChanged
			}
			if err := s.validate(ctx, h, false); err != nil {
				return err
			}
			if err := noWriters(ctx, c, s.Source.Path); err != nil {
				return err
			}
			if err := s.pause(ctx, c, active, StageCutover); err != nil {
				return err
			}
			if err := s.checkDigest(ctx, s.Source); err != nil {
				return err
			}
			if err := s.checkDigest(ctx, s.Destination); err != nil {
				return err
			}
			return s.finish(ctx, h, c, check, progress)
		case StagePreflight, StagePreCopy, StageDeltaSync, StageCopyAndVerify:
			if !sameLocation(active, s.Source) {
				return ErrChanged
			}
			return s.runMove(ctx, h, c, check, progress)
		default:
			return errMigrationHeld
		}
	})
	return m, err
}

func (s migrationSession) pause(ctx context.Context, c WriterControl, active Binding, stage MigrationStage) error {
	running, err := c.Writers(ctx, active.Path)
	if err != nil {
		return err
	}
	s.remember(running)
	if len(s.Writers) > 0 {
		if _, ok := c.(MigrationWriterControl); !ok {
			return errors.New("writers require stopped bind mount reconfiguration")
		}
	}
	if err := s.save(stage, active, true); err != nil {
		return err
	}
	return stopWriters(ctx, c, active.Path, running)
}

func (s migrationSession) emit(progress func(MigrationProgress)) {
	if progress != nil {
		progress(MigrationProgress{s.ID, s.Stage, s.BytesCopied, s.SourceBytes})
	}
}

func (s migrationSession) syncLibrary(ctx context.Context, h BindingHost, live bool, hashes map[string][]byte, progress func(MigrationProgress)) error {
	in, err := openData(s.Source)
	if err != nil {
		return errors.Join(ErrSourceUnreadable, err)
	}
	defer in.Close()
	out, err := openData(s.Destination)
	if err != nil {
		return err
	}
	defer out.Close()
	if err := pruneStage(ctx, in, out); err != nil {
		return err
	}
	last := s.BytesCopied
	s.emit(progress)
	copied := func(n int64) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.BytesCopied += n
		if last != 0 && s.BytesCopied-last < 64<<20 {
			return nil
		}
		last = s.BytesCopied
		free, err := h.facts().FreeBytes(s.Destination.MountPoint)
		if err != nil {
			return err
		}
		if free < spaceReserve {
			return ErrMigrationSpace
		}
		if err := s.save(s.Stage, s.Source, true); err != nil {
			return err
		}
		s.emit(progress)
		return nil
	}
	size, count, digest, err := scanTree(ctx, in, treeScan{hash: true, out: out, live: live, copied: copied, hashes: hashes})
	if err != nil {
		return err
	}
	if err := flushFilesystem(s.Destination.MountPoint); err != nil {
		return err
	}
	free, err := h.facts().FreeBytes(s.Destination.MountPoint)
	if err != nil {
		return err
	}
	if free < spaceReserve {
		return ErrMigrationSpace
	}
	if !live {
		s.SourceBytes, s.FileCount, s.SHA256 = size, count, digest
	}
	s.emit(progress)
	return nil
}

func (s migrationSession) runMove(ctx context.Context, h BindingHost, c WriterControl, check func(string) error, progress func(MigrationProgress)) error {
	if err := s.validate(ctx, h, s.Stage == StagePreflight); err != nil {
		return err
	}
	if err := noWriters(ctx, c, s.Destination.Path); err != nil {
		return err
	}
	if s.Stage == StagePreflight || s.Stage == StagePreCopy {
		if err := s.prepareStage(); err != nil {
			return err
		}
	}
	hashes := make(map[string][]byte)
	if s.Stage == StagePreCopy && s.Source.Class.payload() {
		if err := s.syncLibrary(ctx, h, true, hashes, progress); err != nil {
			return err
		}
	}
	if err := s.pause(ctx, c, s.Source, StageDeltaSync); err != nil {
		return err
	}
	if err := noWriters(ctx, c, s.Destination.Path); err != nil {
		return err
	}
	if err := s.validate(ctx, h, false); err != nil {
		return err
	}
	if err := s.syncLibrary(ctx, h, false, hashes, progress); err != nil {
		return err
	}
	if err := s.save(StageCopyAndVerify, s.Source, true); err != nil {
		return err
	}
	s.emit(progress)
	if err := s.checkDigest(ctx, s.Destination); err != nil {
		return err
	}
	if err := s.checkDigest(ctx, s.Source); err != nil {
		return err
	}
	if err := s.verify(ctx, h, s.Destination, check); err != nil {
		return err
	}
	if err := noWriters(ctx, c, s.Source.Path); err != nil {
		return err
	}
	if err := noWriters(ctx, c, s.Destination.Path); err != nil {
		return err
	}
	if err := s.validate(ctx, h, false); err != nil {
		return err
	}
	if err := s.save(StageCutover, s.Destination, true); err != nil {
		return err
	}
	return s.finish(ctx, h, c, check, progress)
}

func (s migrationSession) finish(ctx context.Context, h BindingHost, c WriterControl, check func(string) error, progress func(MigrationProgress)) error {
	s.emit(progress)
	if err := s.restart(ctx, h, c, s.Source, s.Destination, check); err != nil {
		return err
	}
	if err := s.save(StageCompletedSourceRetained, s.Destination, false); err != nil {
		return err
	}
	s.emit(progress)
	return nil
}

// IsLibrary excludes databases, system data and read-only media from moves.
func (b Binding) IsLibrary() bool {
	return b.Class.payload() && b.State != BindingRefused && !b.ReadOnly
}

// RequireMigrationIdle checks the same locks as MigrateBinding before a
// background worker is launched. The worker takes them again for the move.
func RequireMigrationIdle(ctx context.Context, workspace string) error {
	busy, err := backupBusy(ctx, workspace)
	if err != nil {
		return err
	}
	if busy {
		return ErrBackupOrRestoreRunning
	}
	return nil
}
