package hostdrive

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kombifyio/stackkits/internal/storagequalify"
)

// DataClass says what kind of data an application keeps in one place. The
// class decides which drive suits it.
type DataClass string

const (
	// ClassSystem and ClassDatabase stay on the server's own disk or on a
	// built-in SSD: they are small, written all the time and needed at start.
	ClassSystem   DataClass = "system"
	ClassDatabase DataClass = "database"
	// ClassPhotoOriginals are the photos and videos as they were taken (Immich).
	ClassPhotoOriginals DataClass = "photo-originals"
	// ClassPhotoObjects are the encrypted objects of a photo store (Ente).
	ClassPhotoObjects DataClass = "photo-objects"
	// ClassFiles are the files of a file store (Nextcloud, OpenCloud).
	ClassFiles DataClass = "files"
	// ClassDocuments is an archive of documents.
	ClassDocuments DataClass = "documents"
	// ClassMovies is a library that exists already and is only read.
	ClassMovies DataClass = "movies"
)

// VolumeServer names the server's own disk as a destination. It is a choice
// like any other and never the fallback for a drive that is missing.
const VolumeServer = "server"

const (
	bindingAPIVersion  = "stackkit.data-bindings/v1"
	bindingDirectory   = ".stackkit/data-bindings"
	bindingRecordName  = "bindings.json"
	bindingDataFolder  = "kombify-data"
	bindingMarkerName  = ".kombify-binding"
	bindingProbePrefix = ".kombify-probe-"
)

// Volume is a place data can be bound to: the server's own disk or the
// filesystem of an attached drive.
type Volume struct {
	// ID is the filesystem UUID of a drive, or VolumeServer.
	ID         string `json:"id"`
	MountPoint string `json:"mountPoint,omitempty"`
	// Solid is storage without moving parts (SSD, NVMe).
	Solid     bool   `json:"solid"`
	Removable bool   `json:"removable"`
	ReadOnly  bool   `json:"readOnly"`
	FreeBytes int64  `json:"freeBytes"`
	Usable    bool   `json:"usable"`
	Reason    string `json:"reason,omitempty"`
}

// DriveVolume describes a drive that is mounted to stay (MountForMedia or
// MountLibraryReadOnly) as a destination. solid and free come from whoever
// measured the drive.
func DriveVolume(drive Drive, mountPoint string, solid, readOnly bool, free int64) Volume {
	return Volume{
		ID: drive.UUID, MountPoint: mountPoint, Solid: solid, Removable: drive.Removable, ReadOnly: readOnly || drive.OnlyReadable(),
		FreeBytes: free, Usable: (drive.State == StateReady || drive.OnlyReadable()) && mountPoint != "", Reason: drive.Reason,
	}
}

// Location is where the data of an installed application lies today.
type Location struct {
	VolumeID string `json:"volumeId"`
	Path     string `json:"path,omitempty"`
}

// BindingRequest asks where one class of data of one application belongs.
type BindingRequest struct {
	App       string
	Component string
	Class     DataClass
	// Chosen is the volume the owner picked; empty when they picked none.
	Chosen string
	// Existing is set for an application that is installed already.
	Existing *Location
	// NeedBytes is the room the data needs to begin with.
	NeedBytes int64
}

// Binding states.
const (
	// BindingBound is a destination that was resolved for a new installation.
	BindingBound = "bound"
	// BindingKept is an installed application that stays where it is.
	BindingKept = "kept"
	// BindingRefused has no destination; Reason says why. Nothing is written.
	BindingRefused = "refused"
)

// Binding is the resolved destination of one class of data.
type Binding struct {
	App        string    `json:"app"`
	Component  string    `json:"component,omitempty"`
	Class      DataClass `json:"class"`
	State      string    `json:"state"`
	Reason     string    `json:"reason,omitempty"`
	VolumeID   string    `json:"volumeId,omitempty"`
	MountPoint string    `json:"mountPoint,omitempty"`
	// Path is the folder the application is given. Empty on the server's own
	// disk, where the plan's own volumes hold the data.
	Path string `json:"path,omitempty"`
	// ReadOnly is data nothing on this server may change.
	ReadOnly bool `json:"readOnly,omitempty"`
	// Mismatch reports an installed application whose data lies somewhere else
	// than the owner prefers or than suits its class. Nothing is moved.
	Mismatch *BindingMismatch `json:"mismatch,omitempty"`
}

// BindingMismatch is the difference between where data lies and where it
// should lie.
type BindingMismatch struct {
	Actual    string `json:"actual"`
	Preferred string `json:"preferred,omitempty"`
	Note      string `json:"note"`
}

func (b Binding) key() string {
	return b.App + "/" + b.Component + "/" + string(b.Class)
}

// onDrive reports a binding to the mounted filesystem of an attached drive.
func (b Binding) onDrive() bool {
	return b.State != BindingRefused && b.VolumeID != "" && b.VolumeID != VolumeServer
}

func (c DataClass) valid() bool {
	return slices.Contains([]DataClass{ClassSystem, ClassDatabase, ClassPhotoOriginals, ClassPhotoObjects, ClassFiles, ClassDocuments, ClassMovies}, c)
}

// payload is data that grows with what a household stores.
func (c DataClass) payload() bool {
	return c == ClassPhotoOriginals || c == ClassPhotoObjects || c == ClassFiles || c == ClassDocuments
}

var safeBindingName = func(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00") && len(name) <= 128
}

// ResolveBindings decides the destination of every request. It writes and
// moves nothing. A request without a suitable destination is refused instead
// of being pointed at the server's own disk: only an explicit choice of
// VolumeServer puts household data there. An application that is installed
// already stays where it is, and a different preference is reported.
func ResolveBindings(requests []BindingRequest, volumes []Volume) []Binding {
	bindings := make([]Binding, 0, len(requests))
	for _, request := range requests {
		bindings = append(bindings, resolveBinding(request, volumes))
	}
	return bindings
}

func resolveBinding(request BindingRequest, volumes []Volume) Binding {
	binding := Binding{App: request.App, Component: request.Component, Class: request.Class, ReadOnly: request.Class == ClassMovies}
	refuse := func(format string, args ...any) Binding {
		binding.State, binding.Reason = BindingRefused, fmt.Sprintf(format, args...)
		binding.VolumeID, binding.MountPoint, binding.Path = "", "", ""
		return binding
	}
	if !safeBindingName(request.App) || !request.Class.valid() || (request.Component != "" && !safeBindingName(request.Component)) {
		return refuse("the request names no known application and kind of data")
	}
	find := func(id string) (Volume, bool) {
		if id == VolumeServer {
			return Volume{ID: VolumeServer, Usable: true}, true
		}
		at := slices.IndexFunc(volumes, func(v Volume) bool { return v.ID == id })
		if at < 0 || !safeUUID.MatchString(id) {
			return Volume{}, false
		}
		return volumes[at], true
	}
	if existing := request.Existing; existing != nil {
		// The data stays where it is. Moving it is a step of its own.
		binding.State, binding.VolumeID, binding.Path = BindingKept, existing.VolumeID, existing.Path
		volume, known := find(existing.VolumeID)
		if known {
			binding.MountPoint = volume.MountPoint
		}
		switch {
		case request.Chosen != "" && request.Chosen != existing.VolumeID:
			binding.Mismatch = &BindingMismatch{Actual: existing.VolumeID, Preferred: request.Chosen, Note: "the data stays where it is; it is not moved"}
		case known && existing.VolumeID != VolumeServer && unsuitable(request.Class, volume) != "":
			binding.Mismatch = &BindingMismatch{Actual: existing.VolumeID, Note: unsuitable(request.Class, volume) + "; the data stays where it is"}
		case !known:
			binding.Mismatch = &BindingMismatch{Actual: existing.VolumeID, Note: "the drive the data lies on is not connected"}
		}
		return binding
	}
	chosen := request.Chosen
	if chosen == "" {
		if request.Class.payload() || request.Class == ClassMovies {
			return refuse("no destination was chosen; the disk of the server is not used unless it is chosen")
		}
		chosen = VolumeServer // system data and databases belong on the server's own disk
	}
	volume, known := find(chosen)
	if !known {
		return refuse("the chosen drive is not connected")
	}
	if reason := unsuitable(request.Class, volume); chosen != VolumeServer && reason != "" {
		return refuse("%s", reason)
	}
	binding.State, binding.VolumeID = BindingBound, chosen
	if chosen == VolumeServer {
		if request.Class == ClassMovies {
			return refuse("a library that exists already is read from the drive it lies on")
		}
		return binding
	}
	if request.Class.payload() && request.NeedBytes > volume.FreeBytes-spaceReserve {
		return refuse("the drive is too full: the data needs %s, %s is free", FormatBytes(request.NeedBytes+spaceReserve), FormatBytes(volume.FreeBytes))
	}
	binding.MountPoint = volume.MountPoint
	if request.Class == ClassMovies {
		binding.Path = volume.MountPoint // the library as it is
		return binding
	}
	binding.Path = path.Join(volume.MountPoint, bindingDataFolder, request.App, strings.Trim(request.Component+"-"+string(request.Class), "-"))
	return binding
}

// unsuitable says why a drive does not suit a class, or nothing.
func unsuitable(class DataClass, volume Volume) string {
	switch {
	case !volume.Usable || !path.IsAbs(volume.MountPoint):
		if volume.Reason != "" {
			return "the drive cannot be used: " + volume.Reason
		}
		return "the drive is not mounted to stay"
	case class == ClassMovies:
		return ""
	case volume.ReadOnly:
		return "the drive can only be read"
	case (class == ClassSystem || class == ClassDatabase) && (!volume.Solid || volume.Removable):
		return "system data and databases need a built-in SSD"
	}
	return ""
}

// BindingRecord is a binding as it is kept, with what happened to it last.
type BindingRecord struct {
	Binding
	BoundAt time.Time `json:"boundAt,omitzero"`
	// Outcomes from the last fence survive a restart and a successful resume.
	Uploads []UploadOutcome `json:"uploads,omitempty"`
	// Fence is set while the applications that write here are stopped.
	Fence *Fence `json:"fence,omitempty"`
	// NAS is how the share of the binding was qualified. A binding on a share
	// exists only after that passed.
	NAS *NASEvidence `json:"nas,omitempty"`
	// The binding and its migration journal have one atomic commit point.
	Migration *Migration `json:"migration,omitempty"`
}

// NASEvidence is what was found when a share was chosen for an application.
type NASEvidence struct {
	Protocol    string                 `json:"protocol"`
	Source      string                 `json:"source"`
	Access      storagequalify.Access  `json:"access"`
	QualifiedAt time.Time              `json:"qualifiedAt"`
	Checks      []storagequalify.Check `json:"checks"`
}

// LoadBindings returns every kept binding by its key.
func LoadBindings(workspace string) (map[string]BindingRecord, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	raw, err := root.ReadFile(path.Join(bindingDirectory, bindingRecordName))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]BindingRecord{}, nil
	}
	if err != nil {
		return nil, err
	}
	var record struct {
		APIVersion string                   `json:"apiVersion"`
		Bindings   map[string]BindingRecord `json:"bindings"`
	}
	// A record that cannot be read is no licence to start writing somewhere.
	if err := json.Unmarshal(raw, &record); err != nil || record.APIVersion != bindingAPIVersion || record.Bindings == nil {
		return nil, fmt.Errorf("the record of where data is kept in %s is damaged", filepath.Join(workspace, filepath.FromSlash(bindingDirectory)))
	}
	return record.Bindings, nil
}

func saveBindings(workspace string, bindings map[string]BindingRecord) error {
	raw, err := json.MarshalIndent(map[string]any{"apiVersion": bindingAPIVersion, "bindings": bindings}, "", "  ")
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return writeSmall(root, path.Join(bindingDirectory, bindingRecordName), append(raw, '\n'))
}

func updateBinding(workspace string, binding Binding, change func(*BindingRecord) error) (BindingRecord, error) {
	var record BindingRecord
	err := withLock(workspace, bindingDirectory, func() error {
		bindings, err := LoadBindings(workspace)
		if err != nil {
			return err
		}
		if err := checkMigrationAccess(bindings, binding.key(), binding.Path); err != nil {
			return err
		}
		record = bindings[binding.key()]
		if record.Migration != nil && (record.Migration.busy() || !sameLocation(record.Binding, binding)) {
			return errMigrationHeld
		}
		fence, boundAt := record.Fence, record.BoundAt
		record.Binding, record.Fence, record.BoundAt = binding, fence, boundAt
		if err := change(&record); err != nil {
			return err
		}
		bindings[binding.key()] = record
		return saveBindings(workspace, bindings)
	})
	return record, err
}

// BindingHost is what the server knows about its mounts. The zero value asks
// the server itself.
type BindingHost struct {
	// Detect and SMART default to live drive detection and smartctl.
	Detect func(context.Context, ...string) ([]Drive, error)
	SMART  SMARTReader
	// Mounts returns the mounted filesystems as /proc/self/mountinfo lists them.
	Mounts func() (string, error)
	// Device returns the device node and the kernel number ("8:17") of the
	// filesystem with this UUID. It fails when no such drive is attached.
	Device func(uuid string) (device, number string, err error)
	// FreeBytes returns the room left at a folder.
	FreeBytes func(folder string) (int64, error)
}

func (h BindingHost) facts() BindingHost {
	if h.Mounts == nil {
		h.Mounts = mountedFilesystems
	}
	if h.Device == nil {
		h.Device = attachedDevice
	}
	if h.FreeBytes == nil {
		h.FreeBytes = freeBytes
	}
	return h
}

// Binding health. Everything but BindingHealthy stops the writers.
const (
	BindingHealthy       = "healthy"
	BindingLost          = "lost"
	BindingWrongIdentity = "wrong-identity"
	BindingReadOnly      = "read-only"
	BindingFull          = "full"
	// BindingUnverifiable is a drive the server could not check. It counts as
	// unhealthy: what cannot be shown to be the drive is not written to.
	BindingUnverifiable = "unverifiable"
)

// BindingCheck is what one look at a binding found.
type BindingCheck struct {
	Health    string `json:"health"`
	Reason    string `json:"reason,omitempty"`
	FreeBytes int64  `json:"freeBytes,omitempty"`
}

// BindingError refuses to use a binding that is not healthy.
type BindingError struct {
	Binding Binding
	Check   BindingCheck
}

func (e *BindingError) Error() string {
	return fmt.Sprintf("the %s data of %s cannot be used (%s): %s", e.Binding.Class, e.Binding.App, e.Check.Health, e.Check.Reason)
}

// Check looks whether the binding still leads to the drive it was made for:
// the drive is mounted at exactly that folder, it is that drive and no other,
// and, unless the data is only read, it can be written and has room. A folder
// that merely exists proves nothing: without its drive it lies on the disk of
// the server.
func (h BindingHost) Check(binding Binding) BindingCheck {
	if binding.State == BindingRefused {
		return BindingCheck{Health: BindingUnverifiable, Reason: "no destination: " + binding.Reason}
	}
	if !binding.onDrive() {
		return BindingCheck{Health: BindingHealthy}
	}
	h = h.facts()
	point := path.Clean(binding.MountPoint)
	inside := binding.Path == point || strings.HasPrefix(binding.Path, point+"/")
	if !safeUUID.MatchString(binding.VolumeID) || !path.IsAbs(point) || point == "/" || !inside || path.Clean(binding.Path) != binding.Path {
		return BindingCheck{Health: BindingUnverifiable, Reason: "the binding names no folder on a drive"}
	}
	listed, err := h.Mounts()
	if err != nil {
		return BindingCheck{Health: BindingUnverifiable, Reason: "the mounted drives could not be read: " + err.Error()}
	}
	mounts := parseMountInfo(listed)
	var at *mount
	for index := range mounts {
		if mounts[index].point == point {
			at = &mounts[index] // the last one is what a process sees
		}
	}
	if at == nil && IsNASVolume(binding.VolumeID) {
		return BindingCheck{Health: BindingLost, Reason: "the share of the NAS is not mounted"}
	}
	if at == nil {
		return BindingCheck{Health: BindingLost, Reason: "the drive is not connected"}
	}
	if IsNASVolume(binding.VolumeID) {
		return h.checkNAS(binding, *at)
	}
	device, number, err := h.Device(binding.VolumeID)
	if err != nil {
		// Something is mounted there, but the drive itself is gone or another one.
		return BindingCheck{Health: BindingWrongIdentity, Reason: "the drive that is mounted there is not the one that was chosen"}
	}
	if at.source != device && (number == "" || at.majMin != number) {
		return BindingCheck{Health: BindingWrongIdentity, Reason: "another drive is mounted in its place"}
	}
	if binding.ReadOnly {
		return BindingCheck{Health: BindingHealthy}
	}
	if at.readOnly {
		return BindingCheck{Health: BindingReadOnly, Reason: "the drive can only be read right now"}
	}
	free, err := h.FreeBytes(point)
	if err != nil {
		return BindingCheck{Health: BindingUnverifiable, Reason: "the room on the drive could not be read: " + err.Error()}
	}
	if free < spaceReserve {
		return BindingCheck{Health: BindingFull, Reason: fmt.Sprintf("the drive is full: %s is free", FormatBytes(free)), FreeBytes: free}
	}
	check := probeBinding(binding, point)
	check.FreeBytes = free
	return check
}

// probeBinding reads the note PrepareBinding left in the folder and writes one
// small file beside it. Without the note the folder is not the one that was
// prepared, whatever is mounted there.
func probeBinding(binding Binding, point string) BindingCheck {
	drive, err := os.OpenRoot(point)
	if err != nil {
		return BindingCheck{Health: BindingLost, Reason: "the drive could not be opened: " + err.Error()}
	}
	defer func() { _ = drive.Close() }()
	folder := strings.TrimPrefix(strings.TrimPrefix(binding.Path, point), "/")
	if folder == "" {
		folder = "."
	}
	raw, err := drive.ReadFile(path.Join(folder, bindingMarkerName))
	var note bindingNote
	if err != nil || json.Unmarshal(raw, &note) != nil || note != noteOf(binding) {
		return BindingCheck{Health: BindingWrongIdentity, Reason: "the folder of the application is not on this drive"}
	}
	name := path.Join(folder, bindingProbePrefix+rand.Text())
	probe, err := drive.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err == nil {
		_, err = probe.Write([]byte("kombify\n"))
		err = errors.Join(err, probe.Sync(), probe.Close())
		_ = drive.Remove(name)
	}
	switch {
	case err == nil:
		return BindingCheck{Health: BindingHealthy}
	case errors.Is(err, syscall.EROFS):
		return BindingCheck{Health: BindingReadOnly, Reason: "the drive can only be read right now"}
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return BindingCheck{Health: BindingFull, Reason: "the drive is full"}
	default:
		return BindingCheck{Health: BindingUnverifiable, Reason: "the drive does not take a write: " + err.Error()}
	}
}

type bindingNote struct {
	App       string    `json:"app"`
	Component string    `json:"component,omitempty"`
	Class     DataClass `json:"class"`
	DriveID   string    `json:"driveId"`
}

func noteOf(binding Binding) bindingNote {
	return bindingNote{App: binding.App, Component: binding.Component, Class: binding.Class, DriveID: binding.VolumeID}
}

// PrepareBinding creates the folder of a new binding on its drive, leaves the
// note Check looks for and keeps the binding in the workspace. The drive has
// to be mounted and be the chosen one first, so the folder can never be made
// on the disk of the server. A library that is only read is not touched at all.
func (h BindingHost) PrepareBinding(workspace string, binding Binding) (BindingRecord, error) {
	return h.prepareBinding(workspace, binding, nil)
}

// PrepareNASBinding is PrepareBinding for a share, which has to be qualified.
func (h BindingHost) PrepareNASBinding(workspace string, binding Binding, share NASShare, q storagequalify.NASQualification) (BindingRecord, error) {
	if !q.Qualified() || binding.VolumeID != share.VolumeID() {
		return BindingRecord{}, errors.New("a share holds application data only after it was qualified")
	}
	return h.prepareBinding(workspace, binding, &NASEvidence{Protocol: string(share.Protocol), Source: share.Source, Access: q.Access,
		QualifiedAt: time.Now().UTC().Truncate(time.Second), Checks: q.Checks})
}

func (h BindingHost) prepareBinding(workspace string, binding Binding, evidence *NASEvidence) (BindingRecord, error) {
	if IsNASVolume(binding.VolumeID) && evidence == nil {
		return BindingRecord{}, errors.New("a share holds application data only after it was qualified")
	}
	if binding.State == BindingRefused {
		return BindingRecord{}, &BindingError{Binding: binding, Check: h.Check(binding)}
	}
	return updateBinding(workspace, binding, func(record *BindingRecord) error {
		if err := h.prepareFolder(binding); err != nil {
			return err
		}
		record.NAS = evidence
		if record.BoundAt.IsZero() {
			record.BoundAt = time.Now().UTC().Truncate(time.Second)
		}
		return nil
	})
}

func (h BindingHost) prepareFolder(binding Binding) error {
	if binding.onDrive() && !binding.ReadOnly && binding.State == BindingBound {
		// Check without the note: the mount and the identity come first.
		mounted := binding
		mounted.ReadOnly = true
		if check := h.Check(mounted); check.Health != BindingHealthy {
			return &BindingError{Binding: binding, Check: check}
		}
		point := path.Clean(binding.MountPoint)
		drive, err := os.OpenRoot(point)
		if err != nil {
			return err
		}
		defer func() { _ = drive.Close() }()
		folder := strings.TrimPrefix(strings.TrimPrefix(binding.Path, point), "/")
		if err := drive.MkdirAll(folder, 0o755); err != nil { // #nosec G301 -- the application's container reads its own data folder.
			return fmt.Errorf("write to the drive: %w", err)
		}
		raw, err := json.Marshal(noteOf(binding))
		if err != nil {
			return err
		}
		if err := writeSmall(drive, path.Join(folder, bindingMarkerName), append(raw, '\n')); err != nil {
			return fmt.Errorf("write to the drive: %w", err)
		}
	}
	if check := h.Check(binding); check.Health != BindingHealthy {
		return &BindingError{Binding: binding, Check: check}
	}
	return nil
}

// Require is the gate before an application that writes to the binding starts
// or restarts: it refuses while the binding is fenced or not healthy.
func (h BindingHost) Require(workspace string, binding Binding) error {
	bindings, err := LoadBindings(workspace)
	if err != nil {
		return err
	}
	if err := checkMigrationAccess(bindings, binding.key(), binding.Path); err != nil {
		return err
	}
	if record, kept := bindings[binding.key()]; kept && record.Fence != nil {
		return &BindingError{Binding: binding, Check: BindingCheck{Health: record.Fence.Health, Reason: record.Fence.Reason + "; the applications stay stopped until the drive was checked again"}}
	}
	if check := h.Check(binding); check.Health != BindingHealthy {
		return &BindingError{Binding: binding, Check: check}
	}
	return nil
}

// RequireMountedPath is the same gate for a folder a plan gives to an
// application: a folder below the place drives are mounted at must lie on its
// drive, and no kept binding at or above it may be fenced. Other folders pass.
func (h BindingHost) RequireMountedPath(workspace, folder string) error {
	folder = path.Clean(filepath.ToSlash(folder))
	var bindings map[string]BindingRecord
	if workspace != "" {
		var err error
		bindings, err = LoadBindings(workspace)
		if err != nil {
			return err
		}
		if err := checkMigrationAccess(bindings, "", folder); err != nil {
			return err
		}
	}
	for _, record := range bindings {
		if IsNASVolume(record.VolumeID) && (folder == record.MountPoint || strings.HasPrefix(folder, record.MountPoint+"/")) {
			// A share is mounted where the owner chose; only its binding knows.
			if record.Fence != nil {
				return &BindingError{Binding: record.Binding, Check: BindingCheck{Health: record.Fence.Health, Reason: record.Fence.Reason}}
			}
			if check := h.Check(record.Binding); check.Health != BindingHealthy {
				return &BindingError{Binding: record.Binding, Check: check}
			}
		}
	}
	rest, below := strings.CutPrefix(folder, mediaMountRoot+"/")
	if !below {
		return nil
	}
	name, _, _ := strings.Cut(rest, "/")
	point := path.Join(mediaMountRoot, name)
	table, err := os.ReadFile(fstabPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	uuid := ""
	for line := range strings.Lines(string(table)) {
		if fields := strings.Fields(line); len(fields) > 1 && fields[1] == point {
			uuid = strings.TrimPrefix(fields[0], "UUID=")
		}
	}
	binding := Binding{App: "plan", Class: ClassMovies, State: BindingKept, VolumeID: uuid, MountPoint: point, Path: folder, ReadOnly: true}
	if !safeUUID.MatchString(uuid) {
		// A folder there that no drive is kept for lies on the disk of the server.
		return &BindingError{Binding: binding, Check: BindingCheck{Health: BindingUnverifiable, Reason: "no drive is kept for this folder"}}
	}
	if check := h.Check(binding); check.Health != BindingHealthy {
		return &BindingError{Binding: binding, Check: check}
	}
	for _, record := range bindings {
		if record.Fence != nil && record.Path != "" && (folder == record.Path || strings.HasPrefix(folder, record.Path+"/") || strings.HasPrefix(record.Path, folder+"/")) {
			return &BindingError{Binding: record.Binding, Check: BindingCheck{Health: record.Fence.Health, Reason: record.Fence.Reason}}
		}
	}
	return nil
}

// Fence is the record of applications that were stopped because their data
// could not be written safely.
type Fence struct {
	Revision       uint64    `json:"revision,omitempty"`
	MissingReports bool      `json:"missingReports,omitempty"`
	Health         string    `json:"health"`
	Reason         string    `json:"reason"`
	At             time.Time `json:"at"`
	// Writers are the applications that were stopped, with the restart policy
	// each had, so that resuming puts back exactly that.
	Writers []FencedWriter `json:"writers,omitempty"`
	// StopError is set when stopping them failed; the fence stays either way.
	StopError string         `json:"stopError,omitempty"`
	Reports   []UploadReport `json:"reports"`
}

const MaxUploadReportBytes = 4 << 20

// UploadReader obtains an application's durable receipts after its writers stop.
type UploadReader func(ctx context.Context, key string) ([]UploadReport, error)

// FencedWriter is one container that writes to a binding.
type FencedWriter struct {
	Name          string `json:"name"`
	RestartPolicy string `json:"restartPolicy,omitempty"`
}

// WriterControl stops and starts the applications that write to a folder.
type WriterControl interface {
	// Writers names the running containers that are given the folder or one
	// inside it.
	Writers(ctx context.Context, folder string) ([]FencedWriter, error)
	// Stop keeps them from restarting on their own and stops them.
	Stop(ctx context.Context, writers []FencedWriter) error
	// Start puts their restart policy back and starts them.
	Start(ctx context.Context, writers []FencedWriter) error
}

var errFenceChanged = errors.New("the fence changed during the guard check")

// FenceBinding stops what writes to a binding that is not healthy. The fence
// is recorded before anything is stopped, so the gate refuses a start even
// when stopping fails halfway. A fence that exists keeps the restart policies
// it noted first: a second look finds the containers already set to stay off.
func FenceBinding(ctx context.Context, workspace string, binding Binding, check BindingCheck, control WriterControl, requireReports bool, expected *Fence) (Fence, error) {
	if check.Health == BindingHealthy || check.Health == "" {
		return Fence{}, errors.New("a healthy binding is not fenced")
	}
	var writers []FencedWriter
	var findErr error
	if !binding.ReadOnly && binding.Path != "" && control != nil {
		// Docker does not answer about a container it is starting on a share that
		// is gone. The fence is written all the same; the next guard asks again.
		find, cancel := context.WithTimeout(ctx, time.Minute)
		writers, findErr = control.Writers(find, binding.Path)
		cancel()
	}
	record, err := updateBinding(workspace, binding, func(record *BindingRecord) error {
		if expected != nil && (record.Fence == nil || !record.Fence.At.Equal(expected.At) || record.Fence.Revision != expected.Revision) {
			return errFenceChanged
		}
		fence := Fence{Health: check.Health, Reason: check.Reason, At: time.Now().UTC()}
		if record.Fence != nil {
			fence.At, fence.Writers = record.Fence.At, record.Fence.Writers
			fence.Revision = record.Fence.Revision + 1
			fence.Reports = record.Fence.Reports
			fence.MissingReports = record.Fence.MissingReports
		} else {
			record.Uploads = nil
		}
		for _, writer := range writers {
			if !slices.ContainsFunc(fence.Writers, func(known FencedWriter) bool { return known.Name == writer.Name }) {
				fence.Writers = append(fence.Writers, writer)
			}
		}
		if !binding.ReadOnly && (requireReports || len(writers) > 0 && fence.Reports != nil) {
			fence.MissingReports = true
		}
		record.Uploads = reconcileUploads(binding, fence.Reports, check)
		record.Fence = &fence
		return nil
	})
	if err != nil {
		return Fence{}, errors.Join(err, findErr)
	}
	stopErr := findErr
	if len(record.Fence.Writers) != 0 && control != nil {
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
		defer cancel()
		stopErr = errors.Join(stopErr, control.Stop(stop, record.Fence.Writers))
	}
	if stopErr != nil {
		record, err = updateBinding(workspace, binding, func(record *BindingRecord) error {
			if record.Fence != nil {
				record.Fence.StopError = stopErr.Error()
			}
			return nil
		})
		if record.Fence == nil {
			return Fence{}, errors.Join(err, stopErr)
		}
		return *record.Fence, errors.Join(fmt.Errorf("the applications that write to the %s data of %s could not all be stopped: %w", binding.Class, binding.App, stopErr), err)
	}

	return *record.Fence, nil
}

// ResumeBinding starts the stopped applications again. It does so only after
// the drive was checked again and consistent found the data on it in order;
// without such a check nothing is resumed.
func (h BindingHost) ResumeBinding(ctx context.Context, workspace string, binding Binding, control WriterControl, consistent func(folder string) error) error {
	bindings, err := LoadBindings(workspace)
	if err != nil {
		return err
	}
	record, kept := bindings[binding.key()]
	if kept && (!sameLocation(record.Binding, binding) || record.Migration != nil && record.Migration.busy()) {
		return errMigrationHeld
	}
	if !kept || record.Fence == nil {
		return nil
	}
	if check := h.Check(binding); check.Health != BindingHealthy {
		return &BindingError{Binding: binding, Check: check}
	}
	if record.Fence.StopError != "" {
		return errors.New("the writers did not stop cleanly, run guard again before resuming")
	}
	if record.Fence.MissingReports {
		return errors.New("run guard with a complete upload snapshot before resuming")
	}
	if consistent == nil {
		return errors.New("the data was not checked, so the applications stay stopped")
	}
	if err := consistent(binding.Path); err != nil {
		return fmt.Errorf("the data on the drive is not in order, so the applications stay stopped: %w", err)
	}
	// Check accepted writes while the application is still stopped.
	reports := record.Fence.Reports
	outcomes := h.ReconcileUploads(binding, reports)
	// The drive could have gone during a long check.
	if check := h.Check(binding); check.Health != BindingHealthy {
		return &BindingError{Binding: binding, Check: check}
	}
	fencedAt, revision := record.Fence.At, record.Fence.Revision
	unverified := slices.ContainsFunc(outcomes, func(o UploadOutcome) bool { return o.State == UploadUnknown })
	// The fence is lifted first: the gate refuses a start while it stands.
	if _, err := updateBinding(workspace, binding, func(record *BindingRecord) error {
		if record.Fence == nil || record.Fence.MissingReports || !record.Fence.At.Equal(fencedAt) || record.Fence.Revision != revision || !slices.Equal(record.Fence.Reports, reports) {
			return errors.New("the fence or upload evidence changed during the check")
		}
		record.Uploads = outcomes
		if !unverified {
			record.Fence = nil
		}
		return nil
	}); err != nil {
		return err
	}
	if unverified {
		return errors.New("upload evidence could not be verified, so the applications stay stopped")
	}
	if len(record.Fence.Writers) == 0 || control == nil {
		return nil
	}
	if err := control.Start(ctx, record.Fence.Writers); err != nil {
		return fmt.Errorf("the drive is in order again, but the applications that use it did not start: %w", err)
	}
	return nil
}

// GuardBindings looks at every kept binding and fences those that are not
// healthy. It returns what it found for each; a fenced binding stays fenced
// until ResumeBinding.
func (h BindingHost) GuardBindings(ctx context.Context, workspace string, control WriterControl, read UploadReader) (map[string]BindingCheck, error) {
	bindings, err := LoadBindings(workspace)
	if err != nil {
		return nil, err
	}
	checks := make(map[string]BindingCheck, len(bindings))
	var failures error
	// Finish all stops before any adapter can delay the guard. Persist the
	// requirement first so interruption cannot make an incomplete fence pass.
	pending := make(map[string]Fence)
	for key, record := range bindings {
		check := h.Check(record.Binding)
		checks[key] = check
		var expected *Fence
		if check.Health == BindingHealthy {
			if record.Fence == nil || record.ReadOnly || (record.Fence.StopError == "" && !record.Fence.MissingReports && read == nil) {
				continue
			}
			// A returned mount is still fenced. Retry the stop before
			// collecting evidence, even if an earlier stop was interrupted.
			expected = record.Fence
			check = BindingCheck{Health: record.Fence.Health, Reason: record.Fence.Reason}
		}
		fence, err := FenceBinding(ctx, workspace, record.Binding, check, control, read != nil, expected)
		if errors.Is(err, errFenceChanged) {
			continue
		}
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		if fence.MissingReports {
			pending[key] = fence
		}
	}
	for key, fence := range pending {
		if read == nil || fence.StopError != "" {
			failures = errors.Join(failures, errors.New("missing upload evidence or incomplete writer stop"))
			continue
		}
		reports, err := read(ctx, key)
		if err != nil || reports == nil {
			failures = errors.Join(failures, errors.New("application upload report unavailable"))
			continue
		}
		binding := bindings[key].Binding
		_, err = updateBinding(workspace, binding, func(current *BindingRecord) error {
			if current.Fence == nil || !current.Fence.At.Equal(fence.At) || current.Fence.StopError != "" || current.Fence.Revision != fence.Revision {
				return errors.New("the fence changed while reading upload evidence")
			}
			merged, err := mergeUploadReports(current.Fence.Reports, reports)
			if err != nil {
				return err
			}
			current.Fence.Reports = merged
			current.Fence.MissingReports = false
			current.Uploads = reconcileUploads(binding, merged, BindingCheck{Health: fence.Health})
			return nil
		})
		failures = errors.Join(failures, err)
	}
	return checks, failures
}

// dockerWriters controls containers through the Docker of this server.
type dockerWriters struct{}

// DockerWriters stops and starts the containers of this server.
func DockerWriters() WriterControl { return dockerWriters{} }

func (dockerWriters) Writers(ctx context.Context, folder string) ([]FencedWriter, error) {
	reading, _, err := containersUsing(ctx, folder, true)
	if err != nil || len(reading) == 0 {
		return nil, err
	}
	out, err := run(ctx, "docker", append([]string{"inspect", "--format", "{{.Name}}\t{{.HostConfig.RestartPolicy.Name}}\t{{.State.Running}}\t{{.State.ExitCode}}"}, reading...)...)
	if err != nil {
		return nil, err
	}
	return selectFencedWriters(out), nil
}

// selectFencedWriters parses docker inspect lines and keeps every running
// container plus any stopped/restarting container whose restart policy would
// bring it back or that exited non-zero (e.g. crashed on a NAS outage before
// guard ran). Containers deliberately stopped cleanly with restart=no stay off.
func selectFencedWriters(inspectOutput string) []FencedWriter {
	var writers []FencedWriter
	for line := range strings.Lines(inspectOutput) {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[0], "/")
		if name == "" {
			continue
		}
		policy := fields[1]
		running := len(fields) < 3 || fields[2] == "true"
		exitCode := "0"
		if len(fields) >= 4 && fields[3] != "" {
			exitCode = fields[3]
		}
		if !running && (policy == "" || policy == "no") && exitCode == "0" {
			continue
		}
		writers = append(writers, FencedWriter{Name: name, RestartPolicy: policy})
	}
	return writers
}

func (dockerWriters) Stop(ctx context.Context, writers []FencedWriter) error {
	names := make([]string, 0, len(writers))
	for _, writer := range writers {
		names = append(names, writer.Name)
	}
	// Off first: a container that crashes on a failed write would come back.
	_, updateErr := run(ctx, "docker", append([]string{"update", "--restart=no"}, names...)...)
	_, stopErr := run(ctx, "docker", append([]string{"stop"}, names...)...)
	return errors.Join(updateErr, stopErr)
}

func (dockerWriters) Start(ctx context.Context, writers []FencedWriter) error {
	var failures error
	for _, writer := range writers {
		if policy := writer.RestartPolicy; policy != "" && policy != "no" {
			_, err := run(ctx, "docker", "update", "--restart="+policy, writer.Name)
			failures = errors.Join(failures, err)
		}
		_, err := run(ctx, "docker", "start", writer.Name)
		failures = errors.Join(failures, err)
	}
	return failures
}

// Upload states. Only the application that took an upload can acknowledge it.
const (
	UploadAcknowledged = "acknowledged"
	UploadPending      = "pending"
	UploadFailed       = "failed"
	// UploadUnknown is an upload nobody can vouch for: the application said
	// nothing that can be read, or what it said does not match the drive.
	UploadUnknown = "unknown"
)

// UploadReport is what an application says about one upload.
type UploadReport struct {
	ID string `json:"id"`
	// Claimed is the application's own word: acknowledged, pending or failed.
	// Anything else, also nothing, is not a statement.
	Claimed string `json:"claimed,omitempty"`
	// File is where the application says the bytes are, below the binding.
	File   string `json:"file,omitempty"`
	Bytes  int64  `json:"bytes,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

// UploadOutcome is what this server can say about one upload.
type UploadOutcome struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// ReconcileUploads says what became of uploads around a fence. It never
// acknowledges anything on its own: an acknowledgement is passed on only when
// the application gave it and the bytes it names are on the drive, complete.
// A statement that cannot be read or does not match the drive is unknown.
func (h BindingHost) ReconcileUploads(binding Binding, reports []UploadReport) []UploadOutcome {
	if len(reports) == 0 {
		return nil
	}
	return reconcileUploads(binding, reports, h.Check(binding))
}

// Repeated guard runs may add evidence, but an accepted write can never
// disappear from a fence or be downgraded by a later partial snapshot.
func mergeUploadReports(previous, incoming []UploadReport) ([]UploadReport, error) {
	if previous == nil {
		previous = []UploadReport{}
	}
	index := make(map[string]int, len(previous))
	for i, report := range previous {
		index[report.ID] = i
	}
	for _, report := range incoming {
		if i, ok := index[report.ID]; ok {
			if previous[i].Claimed == UploadAcknowledged && report.Claimed == UploadAcknowledged && report != previous[i] {
				return nil, errors.New("conflicting acknowledgements for the same upload")
			}
			if previous[i].Claimed != UploadAcknowledged {
				previous[i] = report
			}
			continue
		}
		index[report.ID] = len(previous)
		previous = append(previous, report)
	}
	if data, err := json.Marshal(previous); err != nil || len(data) > MaxUploadReportBytes {
		return nil, errors.New("too much upload evidence for one fence")
	}
	return previous, nil
}

func reconcileUploads(binding Binding, reports []UploadReport, check BindingCheck) []UploadOutcome {
	outcomes := make([]UploadOutcome, 0, len(reports))
	for _, report := range reports {
		outcome := UploadOutcome{ID: report.ID}
		switch report.Claimed {
		case UploadPending:
			outcome.State = UploadPending
		case UploadFailed:
			outcome.State = UploadFailed
		case UploadAcknowledged:
			switch {
			case check.Health != BindingHealthy:
				outcome.State, outcome.Reason = UploadUnknown, "the application acknowledged it, but the drive cannot be checked: "+check.Health
			case !storedAsReported(binding, report):
				outcome.State, outcome.Reason = UploadUnknown, "the application acknowledged it, but the drive does not hold these bytes"
			default:
				outcome.State = UploadAcknowledged
			}
		default:
			outcome.State, outcome.Reason = UploadUnknown, "the application made no statement that can be read"
		}
		outcomes = append(outcomes, outcome)
	}
	return outcomes
}

func storedAsReported(binding Binding, report UploadReport) bool {
	if binding.Path == "" || report.File == "" || !filepath.IsLocal(filepath.FromSlash(report.File)) {
		return false
	}
	folder, err := os.OpenRoot(binding.Path)
	if err != nil {
		return false
	}
	defer func() { _ = folder.Close() }()
	name := filepath.FromSlash(report.File)
	before, err := folder.Stat(name)
	if err != nil || !before.Mode().IsRegular() || before.Size() != report.Bytes {
		return false
	}
	file, err := folder.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != report.Bytes {
		return false
	}
	if len(report.SHA256) != sha256.Size*2 {
		return false
	}
	sum := sha256.New()
	if n, err := io.Copy(sum, file); err != nil || n != report.Bytes {
		return false
	}
	return strings.EqualFold(hex.EncodeToString(sum.Sum(nil)), report.SHA256)
}
