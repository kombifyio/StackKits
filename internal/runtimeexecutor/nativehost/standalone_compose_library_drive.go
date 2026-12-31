package nativehost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

const (
	immichLibraryVolume = "library"
	immichLibraryTarget = "/data"
)

// libraryDriveApps names the applications whose library the owner can choose a
// drive for. Only Immich can start on one: the documents and files of the
// others lie in the ordinary snapshot, which reads Docker volumes only.
var libraryDriveApps = map[string][]string{
	immichWorkloadModuleRef:         {"immich", "immich-lite"},
	immichLiteWorkloadModuleRef:     {"immich-lite", "immich"},
	"stackkits-ente-photos-runtime": {"ente-photos"},
	"stackkits-nextcloud-runtime":   {"nextcloud"},
	"stackkits-opencloud-runtime":   {"opencloud"},
	"stackkits-cloudreve-runtime":   {"cloudreve"},
	"stackkits-paperless-runtime":   {"paperless-ngx", "paperless"},
	"stackkits-papra-runtime":       {"papra"},
}

// LibraryDriveError refuses an installation whose library cannot start on the
// drive the owner chose. The application is never started on the disk of the
// server instead.
type LibraryDriveError struct {
	app, reason string
	cause       error
}

func (e *LibraryDriveError) Error() string {
	return fmt.Sprintf("the library of %s cannot use the chosen drive: %v", e.app, e.cause)
}

func (e *LibraryDriveError) Unwrap() error { return e.cause }

func (e *LibraryDriveError) ActionableError() actionableerror.Contract {
	guidance := "Connect the drive that was chosen for this library, check it with `stackkit drive list`, then retry. To install on the disk of the server, take the choice back first with `stackkit drive stop <drive> --for library --app " + e.app + " --owner-approve`."
	if e.reason == "library_drive_unsupported" {
		guidance = "Take the choice back with `stackkit drive stop <drive> --for library --app " + e.app + " --owner-approve`, then install again. StackKits starts only the Immich library on a drive."
	} else if e.reason == "library_earlier_data" {
		guidance = "Choose another drive, or move the earlier library away first. StackKits never deletes it or mixes it with a new installation."
	}
	return actionableerror.New("stackkit_command_denied", e.reason, "StackKits did not start the application: "+e.Error()+".", []string{guidance}, false)
}

// libraryFolder returns the folder the application is given in place of its
// library volume, or nothing for the volume. The binding record decides for an
// installed application. A choice alone counts only for a first installation,
// and only Apply turns it into a binding; an installed library is never moved.
func (o *osStandaloneComposeWorkloadOperations) libraryFolder(
	ctx context.Context,
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	options composePreparation,
) (string, error) {
	apps, keepsLibrary := libraryDriveApps[bundle.ModuleRef]
	if !keepsLibrary || bundle.OwnApplication {
		return "", nil
	}
	apply := options.activateIssued && !options.removing && !o.preview
	refuse := func(reason string, cause error) (string, error) {
		return "", &LibraryDriveError{app: apps[0], reason: reason, cause: cause}
	}
	name := standaloneComposeProjectName(bundle)
	directory := standaloneComposeProjectDirectory(o.workspaceRoot, name)
	supported := isImmichWorkloadModule(bundle.ModuleRef) && o.classifiesStandaloneComposeDrift()
	if supported {
		record, placed, installed, err := photoLibraryPlace(o.workspaceRoot, directory)
		if err != nil {
			return refuse("library_drive_unverifiable", err)
		}
		if placed {
			if apply {
				if err := (hostdrive.BindingHost{}).Require(o.workspaceRoot, record.Binding); err != nil {
					return refuse("library_drive_unavailable", err)
				}
			}
			return record.Path, nil
		}
		if installed {
			return "", nil
		}
	} else if _, err := os.Lstat(filepath.Join(directory, "compose.yaml")); !errors.Is(err, os.ErrNotExist) {
		return "", nil // it is installed already, and its own checks read this file
	}
	if !apply {
		return "", nil
	}
	choice, chosen, err := libraryChoice(o.workspaceRoot, apps)
	if err != nil {
		return refuse("library_drive_unverifiable", err)
	}
	if !chosen {
		return "", nil
	}
	if !supported {
		return refuse("library_drive_unsupported", errors.New("this application can only be installed on the disk of the server"))
	}
	volume := filepath.Join(localbackuppolicy.GovernedSource().HostPath, name+"_"+immichWorkloadUnitRef+"-"+immichLibraryVolume, "_data")
	if empty, err := emptyLibraryVolume(volume); err != nil {
		return refuse("library_drive_unverifiable", err)
	} else if !empty {
		return refuse("library_earlier_data", errors.New("the disk of the server still holds a library of an earlier installation"))
	}
	record, err := hostdrive.BindingHost{}.InstallLibrary(ctx, o.workspaceRoot, hostdrive.BindingRequest{
		App: apps[0], Component: immichWorkloadUnitRef, Class: hostdrive.ClassPhotoOriginals,
	}, choice)
	if errors.Is(err, hostdrive.ErrEarlierLibrary) {
		return refuse("library_earlier_data", err)
	}
	if err != nil {
		return refuse("library_drive_unavailable", err)
	}
	return record.Path, nil
}

// photoLibraryPlace decides where the library of one Immich project lies. It is
// placed in the folder of its binding record, or else in its volume.
func photoLibraryPlace(workspace, directory string) (record hostdrive.BindingRecord, placed, installed bool, _ error) {
	source, installed, err := persistedLibraryFolder(directory)
	if err != nil {
		return record, false, installed, err
	}
	record, bound, err := hostdrive.BoundLibrary(workspace, hostdrive.PhotoLibraryApps()...)
	if err != nil {
		return record, false, installed, err
	}
	// A folder that was only prepared beside a library that runs from its volume
	// is not where the photos are. A completed move is.
	if bound && (!installed || source != "" || record.Migration != nil) {
		return record, true, installed, nil
	}
	// The record does not come back with a restored home, and its photos were
	// restored into the volume. In every other case the record was lost.
	if !bound && source != "" && !standaloneComposeRuntimeRestored(directory) {
		return record, false, installed, errors.New("the record of where its library is kept is missing")
	}
	return hostdrive.BindingRecord{}, false, installed, nil
}

// PhotoLibraryBinding returns the binding an Immich project keeps its library
// in, or false for a library in its Docker volume.
func PhotoLibraryBinding(workspace, project string) (hostdrive.Binding, bool, error) {
	record, placed, _, err := photoLibraryPlace(workspace, standaloneComposeProjectDirectory(workspace, project))
	return record.Binding, placed, err
}

func libraryChoice(workspace string, apps []string) (hostdrive.LibraryChoice, bool, error) {
	choices, err := hostdrive.LoadLibraryChoices(workspace)
	if err != nil {
		return hostdrive.LibraryChoice{}, false, err
	}
	for _, app := range apps {
		if choice := choices[app]; choice.DriveID != "" {
			return choice, true, nil
		}
	}
	return hostdrive.LibraryChoice{}, false, nil
}

func emptyLibraryVolume(folder string) (bool, error) {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	return len(entries) == 0, err
}

// persistedLibraryFolder reads what the installed project mounts as its
// library: a host folder, or nothing for its volume.
func persistedLibraryFolder(directory string) (source string, installed bool, _ error) {
	raw, err := os.ReadFile(filepath.Join(directory, "compose.yaml")) // #nosec G304 -- the project directory of this workspace.
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	var document standaloneComposeDocument
	if err := yaml.Unmarshal(raw, &document); err != nil {
		return "", false, errors.New("the installed project file is damaged")
	}
	for _, volume := range document.Services[immichWorkloadUnitRef].Volumes {
		if mount, ok := volume.(map[string]any); ok && mount["type"] == "bind" && mount["target"] == immichLibraryTarget {
			source, _ = mount["source"].(string)
		}
	}
	return source, true, nil
}

// mountLibraryFolder gives the Immich server the folder in place of its volume.
// Docker must not create a missing folder: it would lie on the wrong disk.
func mountLibraryFolder(document *standaloneComposeDocument, component string, service *standaloneComposeService, folder string) error {
	if folder == "" || component != immichWorkloadUnitRef {
		return nil
	}
	ref := immichWorkloadUnitRef + "-" + immichLibraryVolume
	at := slices.Index(service.Volumes, any(ref+":"+immichLibraryTarget))
	if _, declared := document.Volumes[ref]; at < 0 || !declared {
		return errors.New("the declared library volume is not the one a drive replaces")
	}
	service.Volumes[at] = map[string]any{
		"type": "bind", "source": folder, "target": immichLibraryTarget, "bind": map[string]any{"create_host_path": false},
	}
	delete(document.Volumes, ref)
	return nil
}

// bindLibraryFolder states the folder in the prepared bundle, so removal and
// recovery treat the library as a host folder and never as a project volume.
func bindLibraryFolder(bundle *architecturev2renderer.ApplicationDeliveryBundleDescriptor, folder string) {
	for i, component := range bundle.Components {
		for j, volume := range component.Volumes {
			if folder != "" && component.ID == immichWorkloadUnitRef && volume.ID == immichLibraryVolume {
				bundle.Components[i].Volumes[j].HostPath = folder
			}
		}
	}
}

// InstalledPhotoLibrary reports whether this server already holds an Immich
// library, wherever it lies. A drive chosen now would not change its place.
func InstalledPhotoLibrary(workspace string) (bool, error) {
	if _, bound, err := hostdrive.BoundLibrary(workspace, hostdrive.PhotoLibraryApps()...); err != nil || bound {
		return bound, err
	}
	projects, err := filepath.Glob(filepath.Join(standaloneComposeProjectDirectory(workspace, immichProjectPrefix+"*"), "compose.yaml"))
	if err != nil {
		return false, err
	}
	for _, project := range projects {
		images, _, err := readPersistedImmichRuntime(filepath.Dir(project), filepath.Base(filepath.Dir(project)))
		if err == nil && images != "" {
			return true, nil
		}
	}
	root := localbackuppolicy.GovernedSource().HostPath
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		for _, volume := range []string{immichWorkloadUnitRef + "-" + immichLibraryVolume, immichDatabaseVolume} {
			if ok, _ := filepath.Match(immichProjectPrefix+"*_"+volume, entry.Name()); !ok {
				continue
			}
			// The backup mounts a volume folder before its application exists.
			if empty, err := emptyLibraryVolume(filepath.Join(root, entry.Name(), "_data")); err != nil || !empty {
				return err == nil, err
			}
		}
	}
	return false, nil
}
