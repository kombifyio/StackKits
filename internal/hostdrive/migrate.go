package hostdrive

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"time"
)

type MigrationStage string

const (
	StagePreflight               MigrationStage = "preflight"
	StagePauseWriters            MigrationStage = "pause-writers"
	StageCopyAndVerify           MigrationStage = "copy-and-verify"
	StageCutover                 MigrationStage = "cutover"
	StageCompletedSourceRetained MigrationStage = "completed-source-retained"
	StageFencingDestination      MigrationStage = "fencing-destination"
	StageRestoringSource         MigrationStage = "restoring-source"
	StageRolledBack              MigrationStage = "rolled-back"
	StageSourceReleased          MigrationStage = "source-released"
)

var (
	errMigrationHeld      = errors.New("binding held by a drive migration")
	ErrDestinationChanged = errors.New("destination changed after cutover: keep writers stopped and reconcile accepted writes before rollback")
	ErrRecoveryRequired   = errors.New("a verified independent recovery point tested within 45 days for this source is required")
)

type RecoveryPointEvidence struct {
	SourceUUID string    `json:"sourceUUID"`
	Physical   Physical  `json:"physical"`
	Verified   bool      `json:"verified"`
	TestedAt   time.Time `json:"testedAt"`
}

type MigrationRequest struct {
	OwnerApproved bool
	Source        Binding
	Destination   Confirmation
	Recovery      RecoveryPointEvidence
	// VerifyDestination must be a read-only application consistency check.
	VerifyDestination func(destPath string) error
}

// MigrationWriterControl can retarget stopped writers. Rebind must be
// idempotent even after a partial change and must never start a writer.
// A plain Docker restart would keep the old bind mount.
type MigrationWriterControl interface {
	WriterControl
	Rebind(ctx context.Context, writers []FencedWriter, from, to Binding) error
}

// Migration is stored in bindings.json. On any interruption, LoadBindings
// identifies the active side and the ID to pass to RollbackMigration.
type Migration struct {
	ID               string                `json:"id"`
	Stage            MigrationStage        `json:"stage"`
	Source           Binding               `json:"source"`
	Destination      Binding               `json:"destination"`
	SourceDrive      Confirmation          `json:"sourceDrive"`
	DestinationDrive Confirmation          `json:"destinationDrive"`
	Recovery         RecoveryPointEvidence `json:"recovery"`
	Writers          []FencedWriter        `json:"writers,omitempty"`
	SHA256           string                `json:"sha256,omitempty"`
	SourceBytes      int64                 `json:"sourceBytes"`
	// CleanupPending records unreachable or unverified pre-cutover scratch data.
	CleanupPending bool `json:"cleanupPending,omitempty"`
}

func (m Migration) busy() bool {
	switch m.Stage {
	case StageCompletedSourceRetained, StageRolledBack, StageSourceReleased:
		return false
	default:
		return true
	}
}

func sameLocation(a, b Binding) bool {
	return a.key() == b.key() && a.VolumeID == b.VolumeID && a.MountPoint == b.MountPoint && a.Path == b.Path
}

func overlaps(a, b string) bool {
	return a != "" && b != "" && (strings.HasPrefix(a+"/", b+"/") || strings.HasPrefix(b+"/", a+"/"))
}

// Both the binding gate and plans with a literal host path must respect
// the inactive side, even after the active side has been unfenced.
func checkMigrationAccess(records map[string]BindingRecord, key, folder string) error {
	for k, r := range records {
		m := r.Migration
		if m == nil {
			continue
		}
		if k == key && r.Path != folder {
			return errMigrationHeld
		}
		if (m.busy() && r.Fence != nil || k != key && key != "") && overlaps(r.Path, folder) {
			return errMigrationHeld
		}
		if m.Stage == StageSourceReleased {
			continue
		}
		inactive := m.Destination
		if sameLocation(r.Binding, m.Destination) {
			inactive = m.Source
		}
		if overlaps(inactive.Path, folder) {
			return errMigrationHeld
		}
	}
	return nil
}

// Keep the binding lock across the entire operation. Existing writers of
// the binding map use this same lock, including guard, prepare and resume.
type migrationSession struct {
	workspace string
	records   map[string]BindingRecord
	*Migration
}

func (s migrationSession) save(stage MigrationStage, active Binding, fenced bool) error {
	r := s.records[active.key()]
	if !sameLocation(r.Binding, active) {
		r.BoundAt = time.Now().UTC()
	}
	s.Stage = stage
	r.Binding, r.Migration, r.Fence = active, s.Migration, nil
	if fenced {
		r.Fence = &Fence{Health: "migrating", Reason: errMigrationHeld.Error(), At: time.Now().UTC(), Writers: s.Writers}
	}
	s.records[active.key()] = r
	if err := saveBindings(s.workspace, s.records); err != nil {
		return err
	}
	dir, err := os.Open(path.Join(s.workspace, bindingDirectory))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func migrationByID(workspace, id string) (migrationSession, error) {
	records, err := LoadBindings(workspace)
	if err != nil {
		return migrationSession{}, err
	}
	for key, r := range records {
		m := r.Migration
		if m == nil || m.ID != id {
			continue
		}
		if !safeBindingName(id) || key != m.Source.key() || key != m.Destination.key() ||
			m.Destination.Path != stagePath(m.Destination.MountPoint, id) ||
			m.Source.VolumeID == m.Destination.VolumeID || (!sameLocation(r.Binding, m.Source) && !sameLocation(r.Binding, m.Destination)) {
			return migrationSession{}, errors.New("invalid drive migration record")
		}
		return migrationSession{workspace, records, m}, nil
	}
	return migrationSession{}, errors.New("drive migration not found")
}

func stagePath(mount, id string) string { return path.Join(mount, ".kombify-migration-"+id) }

// MigrateBinding keeps the original data in place. The unique staging
// folder becomes the active folder by switching the binding, without a
// second rename or an interval with two writable locations.
func MigrateBinding(ctx context.Context, workspace string, req MigrationRequest, host BindingHost, control WriterControl) (Migration, error) {
	var m Migration
	if !req.OwnerApproved {
		return m, errors.New("drive replacement requires --owner-approve")
	}
	if control == nil || req.VerifyDestination == nil {
		return m, errors.New("writer control and destination consistency check required")
	}
	err := tryLock(workspace, bindingDirectory, func() error {
		records, err := LoadBindings(workspace)
		if err != nil {
			return err
		}
		r, ok := records[req.Source.key()]
		if !ok || !sameLocation(r.Binding, req.Source) || !r.onDrive() || r.ReadOnly || r.Path == r.MountPoint || r.Fence != nil ||
			(r.Migration != nil && r.Migration.Stage != StageRolledBack && r.Migration.Stage != StageSourceReleased) {
			return errMigrationHeld
		}
		m = Migration{ID: rand.Text(), Source: r.Binding, Recovery: req.Recovery, DestinationDrive: req.Destination}
		s := migrationSession{workspace, records, &m}
		if err := s.preflight(ctx, host); err != nil {
			return err
		}
		m.Writers, err = control.Writers(ctx, m.Source.Path)
		if err != nil {
			return err
		}
		if len(m.Writers) > 0 {
			if _, ok := control.(MigrationWriterControl); !ok {
				return errors.New("writers require stopped bind mount reconfiguration")
			}
		}
		if err := s.save(StagePreflight, m.Source, true); err != nil {
			return err
		}
		if err := s.save(StagePauseWriters, m.Source, true); err != nil {
			return err
		}
		if err := stopWriters(ctx, control, m.Source.Path, m.Writers); err != nil {
			return err
		}
		if err := noWriters(ctx, control, m.Destination.Path); err != nil {
			return err
		}
		if err := s.validate(ctx, host, true); err != nil {
			return err
		}
		if err := s.copyTree(ctx); err != nil {
			return err
		}
		if err := s.save(StageCopyAndVerify, m.Source, true); err != nil {
			return err
		}
		if err := m.verify(ctx, host, m.Destination, req.VerifyDestination); err != nil {
			return err
		}
		if err := noWriters(ctx, control, m.Source.Path); err != nil {
			return err
		}
		if err := noWriters(ctx, control, m.Destination.Path); err != nil {
			return err
		}
		if err := m.checkDigest(ctx, m.Source); err != nil {
			return err
		}
		if err := s.validate(ctx, host, false); err != nil {
			return err
		}
		if err := s.save(StageCutover, m.Destination, true); err != nil {
			return err
		}
		if err := s.restart(ctx, host, control, m.Source, m.Destination, req.VerifyDestination); err != nil {
			return err
		}
		return s.save(StageCompletedSourceRetained, m.Destination, false)
	})
	return m, err
}

func noWriters(ctx context.Context, c WriterControl, folder string) error {
	w, err := c.Writers(ctx, folder)
	if err != nil {
		return err
	}
	if len(w) != 0 {
		return fmt.Errorf("writers still running at %s", folder)
	}
	return nil
}

func stopWriters(ctx context.Context, c WriterControl, folder string, w []FencedWriter) error {
	if len(w) > 0 {
		if err := c.Stop(ctx, w); err != nil {
			return err
		}
	}
	return noWriters(ctx, c, folder)
}

func (s migrationSession) restart(ctx context.Context, h BindingHost, c WriterControl, from, to Binding, check func(string) error) error {
	readback, err := migrationByID(s.workspace, s.ID)
	if err != nil {
		return err
	}
	if !sameLocation(readback.records[to.key()].Binding, to) {
		return ErrChanged
	}
	if len(s.Writers) > 0 && (s.Stage == StageCutover || s.Stage == StageRestoringSource) {
		mover, ok := c.(MigrationWriterControl)
		if !ok {
			return errors.New("cannot retarget stopped writers")
		}
		if err := mover.Rebind(ctx, s.Writers, from, to); err != nil {
			return err
		}
	}
	if err := s.verify(ctx, h, to, check); err != nil {
		return err
	}
	if s.Stage == StageCutover {
		if err := s.validate(ctx, h, false); err != nil {
			return err
		}
	}
	if err := noWriters(ctx, c, to.Path); err != nil {
		return err
	}
	if err := noWriters(ctx, c, from.Path); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.save(s.Stage, to, false); err != nil {
		return err
	}
	if len(s.Writers) == 0 {
		return nil
	}
	if err := s.startAndCheck(ctx, c, from, to); err != nil {
		fenceErr := s.save(s.Stage, to, true)
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
		defer cancel()
		return errors.Join(err, fenceErr, c.Stop(stop, s.Writers), noWriters(stop, c, from.Path), noWriters(stop, c, to.Path))
	}
	return nil
}

func (s migrationSession) startAndCheck(ctx context.Context, c WriterControl, from, to Binding) error {
	if err := c.Start(ctx, s.Writers); err != nil {
		return err
	}
	if err := noWriters(ctx, c, from.Path); err != nil {
		return err
	}
	running, err := c.Writers(ctx, to.Path)
	if err != nil {
		return err
	}
	for _, w := range s.Writers {
		if !slices.ContainsFunc(running, func(v FencedWriter) bool { return v.Name == w.Name }) {
			return fmt.Errorf("writer %s did not start on the selected drive", w.Name)
		}
	}
	return nil
}

// ReleaseMigrationSource releases the hold and retires the rollback option.
// It never deletes data or formats the disk.
func ReleaseMigrationSource(workspace, id string, ownerApproved bool) error {
	if !ownerApproved {
		return errors.New("source release requires --owner-approve")
	}
	return tryLock(workspace, bindingDirectory, func() error {
		s, err := migrationByID(workspace, id)
		if err != nil {
			return err
		}
		r := s.records[s.Source.key()]
		if s.Stage != StageCompletedSourceRetained || !sameLocation(r.Binding, s.Destination) || r.Fence != nil {
			return errMigrationHeld
		}
		return s.save(StageSourceReleased, s.Destination, false)
	})
}
