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
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// LibraryChoicesFile keeps the drive the owner chose per application.
const LibraryChoicesFile = ".stackkit/library-drives/choices.json"

// LibraryChoice is one selection. It can precede the installation and never
// relocates an existing library: after a move the binding record takes
// precedence. An empty choice stops advertising a binding without destroying
// its history.
type LibraryChoice struct {
	DriveID     string `json:"driveId"`
	Root        string `json:"root,omitempty"`
	BindingPath string `json:"bindingPath,omitempty"`
}

// LoadLibraryChoices returns the selections as they are kept, by application.
func LoadLibraryChoices(workspace string) (map[string]LibraryChoice, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	raw, err := root.ReadFile(LibraryChoicesFile)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]LibraryChoice{}, nil
	}
	if err != nil {
		return nil, err
	}
	var choices map[string]LibraryChoice
	if err := json.Unmarshal(raw, &choices); err != nil || choices == nil {
		return nil, errors.New("invalid library selections")
	}
	return choices, nil
}

// PhotoLibraryComponent is the application part that keeps the Immich library,
// in both of its variants.
const PhotoLibraryComponent = "immich-server"

// PhotoLibraryApps are the names the owner can choose a drive for. Both
// variants share one project and its data.
func PhotoLibraryApps() []string { return []string{"immich", "immich-lite"} }

// BoundLibrary returns the binding whose folder one of these applications is
// given instead of the volume its plan declares. A library that still lies in
// a Docker volume has none.
func BoundLibrary(workspace string, apps ...string) (BindingRecord, bool, error) {
	records, err := LoadBindings(workspace)
	if err != nil {
		return BindingRecord{}, false, err
	}
	var bound BindingRecord
	found := false
	volumes := localbackuppolicy.GovernedSource().HostPath + "/"
	for _, record := range records {
		if !record.IsLibrary() || !slices.Contains(apps, record.App) || record.Path == "" ||
			record.VolumeID == VolumeServer && strings.HasPrefix(record.Path, volumes) {
			continue
		}
		if found {
			return BindingRecord{}, false, fmt.Errorf("%s has more than one library folder", record.App)
		}
		bound, found = record, true
	}
	return bound, found, nil
}

// ErrEarlierLibrary refuses a first installation onto files it does not know.
var ErrEarlierLibrary = errors.New("the drive already holds a library of an earlier installation, which a new one would mix with its own")

// InstallLibrary binds the library of an application that is not installed yet
// to the chosen drive. The drive has to be connected, writable and the chosen
// one right now. Nothing falls back to the disk of the server.
func (h BindingHost) InstallLibrary(ctx context.Context, workspace string, request BindingRequest, choice LibraryChoice) (BindingRecord, error) {
	var zero BindingRecord
	if !request.Class.payload() || choice.DriveID == "" || choice.DriveID == VolumeServer {
		return zero, errors.New("the selection names no drive")
	}
	backup, err := LoadSelection(workspace)
	if err != nil && !errors.Is(err, ErrNotSelected) {
		return zero, err
	}
	if backup.UUID == choice.DriveID {
		return zero, errors.New("this drive is in use for backups")
	}
	drives, err := h.inventory(ctx, workspace)
	if err != nil {
		return zero, err
	}
	drive, err := Find(drives, choice.DriveID)
	if err != nil {
		return zero, err
	}
	if drive.UUID != choice.DriveID || drive.MountPoint == "" || drive.MountPoint != choice.Root || path.Dir(choice.Root) != mediaMountRoot {
		return zero, errors.New("the chosen drive is not mounted where it was chosen")
	}
	if !drive.Offers(RoleAppData) || drive.WriteAccess != WriteWritable || drive.FreeBytes == nil {
		return zero, errors.New("libraries require a writable ext4, XFS or Btrfs drive with known free space")
	}
	solid := drive.Physical.Kind == KindNVMe || drive.Physical.Kind == KindSATASSD
	volume := DriveVolume(drive, drive.MountPoint, solid, false, *drive.FreeBytes)
	request.Chosen, request.Existing = volume.ID, nil
	binding := ResolveBindings([]BindingRequest{request}, []Volume{volume})[0]
	if binding.State == BindingRefused {
		return zero, errors.New(binding.Reason)
	}
	// The folder is only read below the drive that was just verified.
	mounted := binding
	mounted.ReadOnly = true
	if check := h.Check(mounted); check.Health != BindingHealthy {
		return zero, &BindingError{Binding: binding, Check: check}
	}
	empty, err := libraryFolderEmpty(binding)
	if err != nil {
		return zero, err
	}
	if !empty {
		return zero, ErrEarlierLibrary
	}
	record, err := h.PrepareBinding(workspace, binding)
	if err != nil {
		return zero, err
	}
	return record, h.Require(workspace, record.Binding)
}

// LibraryIn returns library as it lies in a binding instead of in its volume.
func (h BindingHost) LibraryIn(workspace string, binding Binding, library Library) Library {
	library.Folder = binding.Path
	library.Excludes = append(slices.Clone(library.Excludes), bindingMarkerName)
	library.Locate = func() (string, error) { return binding.Path, h.Require(workspace, binding) }
	return library
}

func libraryFolderEmpty(binding Binding) (bool, error) {
	drive, err := os.OpenRoot(binding.MountPoint)
	if err != nil {
		return false, err
	}
	defer func() { _ = drive.Close() }()
	folder, err := filepath.Rel(binding.MountPoint, binding.Path)
	if err != nil {
		return false, err
	}
	entries, err := fs.ReadDir(drive.FS(), filepath.ToSlash(folder))
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	// An interrupted preparation leaves only its own note and probes.
	return !slices.ContainsFunc(entries, func(entry fs.DirEntry) bool {
		return entry.Name() != bindingMarkerName && !strings.HasPrefix(entry.Name(), bindingProbePrefix)
	}), nil
}
