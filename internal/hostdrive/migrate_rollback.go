package hostdrive

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"slices"
)

// RollbackMigration can be retried after interruption. Never assume a Start
// that returned an error started nobody. Fence the active side durably and
// rediscover its running writers before inspecting either tree.
func RollbackMigration(ctx context.Context, workspace, id string, host BindingHost, control WriterControl, consistencyCheck func(string) error) error {
	if control == nil || consistencyCheck == nil {
		return errors.New("writer control and source consistency check required")
	}
	return tryLock(workspace, bindingDirectory, func() error {
		s, err := migrationByID(workspace, id)
		if err != nil {
			return err
		}
		switch s.Stage {
		case StageRolledBack:
			return nil
		case StagePreflight, StagePauseWriters, StageCopyAndVerify, StageCutover, StageCompletedSourceRetained, StageFencingDestination, StageRestoringSource:
		default:
			return errMigrationHeld
		}
		active := s.records[s.Source.key()].Binding
		switched := sameLocation(active, s.Destination)
		if switched != (s.Stage == StageCutover || s.Stage == StageCompletedSourceRetained || s.Stage == StageFencingDestination) {
			return ErrChanged
		}
		if switched {
			s.Stage = StageFencingDestination
		}
		if err := s.save(s.Stage, active, true); err != nil {
			return err
		}
		running, err := control.Writers(ctx, active.Path)
		if err != nil {
			return err
		}
		for _, w := range running {
			if !slices.ContainsFunc(s.Writers, func(p FencedWriter) bool { return p.Name == w.Name }) {
				s.Writers = append(s.Writers, w)
			}
		}
		if err := s.save(s.Stage, active, true); err != nil {
			return err
		}
		if err := stopWriters(ctx, control, active.Path, running); err != nil {
			return err
		}
		drives, err := host.inventory(ctx, workspace)
		if err != nil {
			return err
		}
		source, err := Confirmed(drives, s.SourceDrive)
		if err != nil {
			return err
		}
		if err := host.migrationMount(s.Source, source, true); err != nil {
			return err
		}
		if switched {
			if err := s.checkReplacement(host, drives, source, false); err != nil {
				return err
			}
			if s.SHA256 == "" {
				return ErrDestinationChanged
			}
			if err := s.checkDigest(ctx, s.Destination); err != nil {
				return errors.Join(ErrDestinationChanged, err)
			}
			if err := noWriters(ctx, control, s.Source.Path); err != nil {
				return err
			}
		}
		if s.Stage == StageCopyAndVerify {
			if err := noWriters(ctx, control, s.Destination.Path); err != nil {
				return err
			}
			// This tree never accepted writes. Losing access to it must not
			// strand the source, nor authorize deletion on an unknown disk.
			s.CleanupPending = s.checkReplacement(host, drives, source, true) != nil || s.cleanPartial() != nil
		}
		// Persist the switch back before retargeting. A crash here must repeat
		// the rebind, not remove a previously active destination.
		stage := StagePauseWriters
		if switched || s.Stage == StageRestoringSource {
			stage = StageRestoringSource
			if switched {
				if err := s.checkDigest(ctx, s.Source); err != nil {
					return err
				}
			}
		}
		if err := s.save(stage, s.Source, true); err != nil {
			return err
		}
		if err := s.restart(ctx, host, control, s.Destination, s.Source, consistencyCheck); err != nil {
			return err
		}
		return s.save(StageRolledBack, s.Source, false)
	})
}

func (s migrationSession) checkReplacement(host BindingHost, drives []Drive, source Drive, forCleanup bool) error {
	dest, err := Confirmed(drives, s.DestinationDrive)
	if err != nil {
		return err
	}
	if !independent(source, dest) || overlaps(s.Source.MountPoint, s.Destination.MountPoint) {
		return ErrChanged
	}
	if forCleanup && (!dest.Offers(RoleAppData) || dest.WriteAccess != WriteWritable) {
		return errors.New("replacement is not writable")
	}
	return host.migrationMount(s.Destination, dest, forCleanup)
}

// Only pre-cutover scratch data may be removed. Never follow a replacement
// symlink or remove a folder that does not carry our destination marker.
func (s migrationSession) cleanPartial() error {
	drive, err := os.OpenRoot(s.Destination.MountPoint)
	if err != nil {
		return err
	}
	defer drive.Close()
	folder := path.Base(s.Destination.Path)
	info, err := drive.Lstat(folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return ErrChanged
	}
	root, err := openData(s.Destination)
	if err != nil {
		// Interruption between exclusive mkdir and marker creation: only an
		// empty directory is safe to remove without a marker.
		if removeErr := drive.Remove(folder); removeErr != nil {
			return errors.Join(err, removeErr)
		}
		return nil
	}
	defer root.Close()
	// A completed copy may already have inherited read-only directories.
	if err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return root.Chmod(name, 0700)
		}
		return nil
	}); err != nil {
		return err
	}
	return drive.RemoveAll(folder)
}
