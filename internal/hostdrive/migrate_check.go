package hostdrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

func (e RecoveryPointEvidence) valid(source, dest Drive) bool {
	age := time.Since(e.TestedAt)
	backup := Drive{Physical: e.Physical}
	return e.Verified && e.SourceUUID == source.UUID && age >= 0 && age <= 45*24*time.Hour &&
		independent(source, backup) && independent(dest, backup)
}

func independent(a, b Drive) bool {
	for _, d := range []Drive{a, b} {
		if d.Physical.Virtual || strings.TrimSpace(d.Physical.ID) == "" || !strings.HasPrefix(d.Physical.Device, "/dev/") {
			return false
		}
	}
	return PhysicallyIndependent(a, b)
}

func (h BindingHost) inventory(ctx context.Context, workspace string) ([]Drive, error) {
	if h.Detect == nil {
		h.Detect = MigrationDrives
	}
	return h.Detect(ctx, workspace)
}

func (s migrationSession) preflight(ctx context.Context, h BindingHost, preview bool) error {
	drives, err := h.inventory(ctx, s.workspace)
	if err != nil {
		return err
	}
	source, err := Find(drives, s.Source.VolumeID)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSourceUnreadable, err)
	}
	s.SourceDrive = source.Confirmation()
	server := s.DestinationDrive.UUID == VolumeServer
	if server {
		d, err := Find(drives, VolumeServer)
		if err != nil || d.ID != VolumeServer {
			return ErrChanged
		}
		s.DestinationDrive = d.Confirmation()
	}
	dest, err := Confirmed(drives, s.DestinationDrive)
	if err != nil {
		return err
	}
	s.Destination = s.Source
	s.Destination.VolumeID, s.Destination.MountPoint = dest.UUID, dest.MountPoint
	if server {
		s.Destination.VolumeID, s.Destination.MountPoint = VolumeServer, s.workspace
	}
	s.Destination.Path = stagePath(s.Destination.MountPoint, s.ID)
	if overlaps(s.Source.Path, s.Destination.Path) || s.Source.Path == "/" ||
		strings.HasPrefix(s.workspace+"/", s.Source.Path+"/") ||
		overlaps(s.Source.Path, path.Join(s.workspace, ".stackkit")) ||
		overlaps(s.Source.Path, path.Join(s.workspace, ".stackkits-control")) {
		return ErrChanged
	}
	s.Destination.State, s.Destination.Mismatch = BindingBound, nil
	if err := s.checkDrives(h, drives, preview); err != nil {
		return err
	}
	for k, r := range s.records {
		if k != s.Source.key() && (overlaps(r.Path, s.Source.Path) || overlaps(r.Path, s.Destination.Path)) {
			return errMigrationHeld
		}
	}
	if err := checkMigrationAccess(s.records, "", s.Destination.Path); err != nil {
		return err
	}
	if observeDisk(ctx, source.Physical, h.SMART).Health == HealthUnreadable {
		return ErrSourceUnreadable
	}
	return s.capacity(ctx, h, preview)
}

func (s migrationSession) validate(ctx context.Context, h BindingHost, checkSpace bool) error {
	drives, err := h.inventory(ctx, s.workspace)
	if err != nil {
		return err
	}
	if err := s.checkDrives(h, drives, false); err != nil {
		return err
	}
	if checkSpace {
		return s.capacity(ctx, h, false)
	}
	return nil
}

func (s migrationSession) checkDrives(h BindingHost, drives []Drive, preview bool) error {
	source, err := Confirmed(drives, s.SourceDrive)
	if err != nil {
		return err
	}
	dest, err := Confirmed(drives, s.DestinationDrive)
	if err != nil {
		return err
	}
	if source.UUID == dest.UUID || s.Source.onDrive() && s.Destination.onDrive() && overlaps(source.MountPoint, dest.MountPoint) {
		return ErrChanged
	}
	if !independent(source, dest) {
		if !preview {
			return errors.New("source and destination are not proven to be separate physical disks")
		}
		if !source.Physical.Virtual && !dest.Physical.Virtual {
			return errors.New("source and destination are on the same physical disk")
		}
	}
	if !preview && !s.Recovery.valid(source, dest) {
		return ErrRecoveryRequired
	}
	if !dest.Offers(RoleAppData) || dest.WriteAccess != WriteWritable {
		return errors.New("destination requires writable ext4, XFS or Btrfs")
	}
	solid := dest.Physical.Kind == KindNVMe || dest.Physical.Kind == KindSATASSD || dest.Physical.Kind == KindUSBSSD
	if reason := unsuitable(s.Source.Class, DriveVolume(dest, dest.MountPoint, solid, false, 0)); reason != "" {
		return errors.New(reason)
	}
	if err := h.migrationMount(s.Source, source, false); err != nil {
		return errors.Join(ErrSourceUnreadable, err)
	}
	return h.migrationMount(s.Destination, dest, true)
}

// Check the live mount, not just the listing. Reject shadow mounts and
// symlinked ancestors before opening a tree or cleaning partial staging.
func (h BindingHost) migrationMount(b Binding, d Drive, writable bool) error {
	if b.VolumeID == VolumeServer {
		return serverMount(h, b, d, writable)
	}
	if d.ID == VolumeServer || b.VolumeID != d.UUID || d.MountPoint != b.MountPoint || path.Clean(b.MountPoint) != b.MountPoint || b.Path == b.MountPoint || !b.onDrive() {
		return ErrChanged
	}
	b.ReadOnly = true
	if check := h.Check(b); check.Health != BindingHealthy {
		return &BindingError{Binding: b, Check: check}
	}
	h = h.facts()
	listed, err := h.Mounts()
	if err != nil {
		return err
	}
	var at mount
	for _, m := range parseMountInfo(listed) {
		if m.point == b.MountPoint {
			at = m
		}
		if strings.HasPrefix(m.point, b.MountPoint+"/") && overlaps(m.point, b.Path) {
			return ErrChanged
		}
	}
	device, number, err := h.Device(b.VolumeID)
	if err != nil {
		return err
	}
	if device != d.Path || at.source != device && (number == "" || at.majMin != number) || at.fsType != d.FSType || (writable && at.readOnly) {
		return ErrChanged
	}
	return nil
}

func (s migrationSession) capacity(ctx context.Context, h BindingHost, preview bool) error {
	source, err := openData(s.Source)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSourceUnreadable, err)
	}
	defer source.Close()
	size, count, _, err := scanTree(ctx, source, treeScan{})
	if err != nil {
		return err
	}
	s.SourceBytes, s.FileCount = size, count
	if preview {
		return nil
	}
	free, err := h.facts().FreeBytes(s.Destination.MountPoint)
	if err != nil {
		return err
	}
	if free < spaceReserve || size > free-spaceReserve {
		return ErrMigrationSpace
	}
	return nil
}

func openData(b Binding) (*os.Root, error) {
	if b.VolumeID == VolumeServer && (b.MountPoint == "" || path.Dir(b.Path) != b.MountPoint || !strings.HasPrefix(path.Base(b.Path), ".kombify-migration-")) {
		real, err := filepath.EvalSymlinks(b.Path)
		if err != nil || real != b.Path {
			return nil, errors.Join(ErrChanged, err)
		}
		root, err := os.OpenRoot(real)
		if err != nil {
			return nil, err
		}
		if _, err := root.Lstat(bindingMarkerName); errors.Is(err, os.ErrNotExist) {
			return root, nil
		}
		root.Close()
		return nil, ErrChanged
	}
	drive, err := os.OpenRoot(b.MountPoint)
	if err != nil {
		return nil, err
	}
	defer drive.Close()
	folder, ok := strings.CutPrefix(b.Path, b.MountPoint+"/")
	if !ok || !fs.ValidPath(folder) || folder == "." {
		return nil, ErrChanged
	}
	for p := folder; p != "."; p = path.Dir(p) {
		info, err := drive.Lstat(p)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, ErrChanged
		}
	}
	root, err := drive.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	raw, err := root.ReadFile(bindingMarkerName)
	var note bindingNote
	if err != nil || json.Unmarshal(raw, &note) != nil || note != noteOf(b) {
		root.Close()
		return nil, errors.Join(ErrChanged, err)
	}
	return root, nil
}

func (m Migration) verify(ctx context.Context, h BindingHost, b Binding, check func(string) error) error {
	if result := h.Check(b); result.Health != BindingHealthy {
		return &BindingError{Binding: b, Check: result}
	}
	if err := check(b.Path); err != nil {
		return fmt.Errorf("binding consistency check failed: %w", err)
	}
	if result := h.Check(b); result.Health != BindingHealthy {
		return &BindingError{Binding: b, Check: result}
	}
	return m.checkDigest(ctx, b)
}

func (m Migration) checkDigest(ctx context.Context, b Binding) error {
	root, err := openData(b)
	if err != nil {
		return err
	}
	defer root.Close()
	size, count, digest, err := scanTree(ctx, root, treeScan{hash: true})
	if err != nil {
		return err
	}
	if m.SHA256 != "" && (digest != m.SHA256 || count != m.FileCount || size != m.SourceBytes) {
		if sameLocation(b, m.Destination) {
			return ErrDestinationChanged
		}
		return errors.New("source no longer matches the verified copy")
	}
	return nil
}
