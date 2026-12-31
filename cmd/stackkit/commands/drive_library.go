package commands

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/spf13/cobra"
)

const (
	libraryDir        = ".stackkit/library-drives"
	libraryChoices    = libraryDir + "/choices.json"
	librarySchema     = "stackkit.drive-library/v1"
	libraryMoveSchema = "stackkit.drive-library-move/v1"
)

var (
	libraryApp        = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}$`)
	libraryUUID       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{3,63}$`)
	errLibraryRunning = errors.New("a move of this library is running")
	errNoLibraryMove  = errors.New("no library move for this application")
)

func (o driveOptions) validateDrivePurpose() error {
	switch o.purpose {
	case driveUseBackup, driveUseMedia:
		if len(o.apps) != 0 {
			return errors.New("--app is only valid with --for library")
		}
	case driveUseLibrary:
		if len(o.apps) == 0 || len(o.apps) > 16 {
			return errors.New("--for library requires 1 to 16 distinct --app names")
		}
		for i, app := range o.apps {
			if !libraryApp.MatchString(app) || slices.Contains(o.apps[:i], app) {
				return fmt.Errorf("invalid or duplicate --app %q", app)
			}
		}
	default:
		return errors.New("--for must be backup, media or library")
	}
	return nil
}

type libraryDriveEntry struct {
	DriveID     string   `json:"driveId"`
	Apps        []string `json:"apps"`
	LibraryRoot string   `json:"libraryRoot"`
	Connected   bool     `json:"connected"`
}

// A selection can precede installation. It never relocates an existing binding.
// After a move the binding journal takes precedence over that earlier choice.
// An empty choice stops advertising a binding without destroying its history.
type libraryChoice struct {
	DriveID     string `json:"driveId"`
	Root        string `json:"root,omitempty"`
	BindingPath string `json:"bindingPath,omitempty"`
}

func libraryBindings() (map[string]hostdrive.BindingRecord, error) {
	records, err := hostdrive.LoadBindings(getWorkDir())
	if err != nil {
		return nil, err
	}
	byApp := make(map[string]hostdrive.BindingRecord)
	for _, b := range records {
		if !b.IsLibrary() || b.App == "sd-import" {
			continue
		}
		if _, exists := byApp[b.App]; exists {
			return nil, fmt.Errorf("%s has multiple library bindings; use drive migrate with a binding key", b.App)
		}
		byApp[b.App] = b
	}
	return byApp, nil
}

func loadLibraryChoices() (map[string]libraryChoice, error) {
	choices := map[string]libraryChoice{}
	if err := readLibraryFile(libraryChoices, &choices); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if choices == nil {
		return nil, errors.New("invalid library selections")
	}
	bindings, err := libraryBindings()
	if err != nil {
		return nil, err
	}
	for app, b := range bindings {
		if c, ok := choices[app]; ok && c.BindingPath == b.Path {
			continue
		}
		delete(choices, app)
		if b.VolumeID != hostdrive.VolumeServer {
			choices[app] = libraryChoice{b.VolumeID, b.MountPoint, b.Path}
		}
	}
	return choices, nil
}

func (result *drivesResult) listLibraries(drives []hostdrive.Drive) error {
	choices, err := loadLibraryChoices()
	if err != nil {
		return err
	}
	byID := map[string]*libraryDriveEntry{}
	for app, choice := range choices {
		if choice.DriveID == "" {
			continue
		}
		item := byID[choice.DriveID]
		if item == nil {
			item = &libraryDriveEntry{DriveID: choice.DriveID, LibraryRoot: choice.Root}
			byID[choice.DriveID] = item
		}
		item.Apps = append(item.Apps, app)
	}
	// Guard treats both a media entry and a legacy /srv/kombify/drives
	// mountPoint as media. Report this mount once, in libraryRoot.
	result.MediaDrives = slices.DeleteFunc(result.MediaDrives, func(m hostdrive.MediaDrive) bool { return byID[m.DriveID] != nil })
	for i, d := range drives {
		if item := byID[d.UUID]; item != nil && d.MountPoint != "" && d.MountPoint == item.LibraryRoot {
			item.Connected = true
			result.Drives[i].MountPoint = ""
		}
	}
	for _, item := range byID {
		slices.Sort(item.Apps)
		result.LibraryDrives = append(result.LibraryDrives, *item)
	}
	slices.SortFunc(result.LibraryDrives, func(a, b libraryDriveEntry) int { return strings.Compare(a.DriveID, b.DriveID) })
	return nil
}

func requireNonLibraryDrive(uuid string) error {
	choices, err := loadLibraryChoices()
	if err != nil {
		return err
	}
	for _, c := range choices {
		if c.DriveID == uuid && uuid != "" {
			return errors.New("this drive is in use for libraries")
		}
	}
	return nil
}

func mountLibrary(ctx context.Context, d hostdrive.Drive, choices map[string]libraryChoice) (hostdrive.Drive, error) {
	if !libraryUUID.MatchString(d.UUID) || d.UUID == hostdrive.VolumeServer || !d.Offers(hostdrive.RoleAppData) || d.WriteAccess == hostdrive.WriteReadOnly {
		return d, errors.New("libraries require writable ext4, XFS or Btrfs")
	}
	backup, err := hostdrive.LoadSelection(getWorkDir())
	if err != nil && !errors.Is(err, hostdrive.ErrNotSelected) {
		return d, err
	}
	if backup.UUID == d.UUID {
		return d, errors.New("this drive is in use for backups")
	}
	media, err := hostdrive.MediaDrives(nil)
	if err != nil {
		return d, err
	}
	for _, m := range media {
		if m.DriveID != d.UUID {
			continue
		}
		owned := false
		for _, c := range choices {
			owned = owned || c.DriveID == d.UUID
		}
		if !owned || m.ReadOnly {
			return d, errors.New("this drive is in use for media")
		}
	}
	root, err := hostdrive.MountForMedia(ctx, d)
	if err != nil {
		return d, err
	}
	live, err := hostdrive.Reprobe(ctx, d.Confirmation(), protectedDrivePaths()...)
	if err != nil {
		return d, err
	}
	if root != filepath.Join("/srv/kombify/drives", strings.ToLower(d.UUID)) || live.MountPoint != root || !live.Offers(hostdrive.RoleAppData) || live.WriteAccess != hostdrive.WriteWritable {
		return d, errors.New("libraries require a persistent writable ext4, XFS or Btrfs mount")
	}
	return live, nil
}

func useLibraryDrive(cmd *cobra.Command, d hostdrive.Drive, o driveOptions) error {
	err := withLibraryLock(libraryDir, func() error {
		choices, err := loadLibraryChoices()
		if err != nil {
			return err
		}
		bindings, err := libraryBindings()
		if err != nil {
			return err
		}
		if err := checkLibraryAppsIdle(o.apps); err != nil {
			return err
		}
		d, err = mountLibrary(cmd.Context(), d, choices)
		if err != nil {
			return err
		}
		for _, app := range o.apps {
			choices[app] = libraryChoice{d.UUID, d.MountPoint, bindings[app].Path}
		}
		return saveLibraryFile(libraryChoices, choices)
	})
	if err != nil {
		return err
	}
	if o.json {
		return writeCommandResult(cmd, cmd.CommandPath(), map[string]any{"apiVersion": librarySchema, "driveId": d.UUID, "name": d.Name, "apps": o.apps, "libraryRoot": d.MountPoint})
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Selected %s for %s at %s. Existing files were not moved.\n", d.Name, strings.Join(o.apps, ", "), d.MountPoint)
	return err
}

func stopLibraryDrive(ctx context.Context, id string, apps []string) error {
	return withLibraryLock(libraryDir, func() error {
		choices, err := loadLibraryChoices()
		if err != nil {
			return err
		}
		if err := hostdrive.RequireMigrationIdle(ctx, getWorkDir()); err != nil {
			return err
		}
		if err := checkLibraryAppsIdle(apps); err != nil {
			return err
		}
		for _, app := range apps {
			c := choices[app]
			if !libraryUUID.MatchString(id) || c.DriveID != id {
				return fmt.Errorf("%s does not use this library drive", app)
			}
			delete(choices, app)
			if c.BindingPath != "" {
				choices[app] = libraryChoice{BindingPath: c.BindingPath}
			}
		}
		last := true
		for _, c := range choices {
			if c.DriveID == id {
				last = false
			}
		}
		if last {
			media, err := hostdrive.MediaDrives(nil)
			if err != nil {
				return err
			}
			for _, m := range media {
				if m.DriveID == id {
					// ReleaseMedia refuses active container mounts and busy filesystems.
					if err := hostdrive.ReleaseMedia(ctx, id); err != nil {
						return err
					}
				}
			}
		}
		return saveLibraryFile(libraryChoices, choices)
	})
}

// Locks are scoped to this workspace. The short selection/launch lock is
// independent of each worker's lifetime lock, so status never waits for a copy.
func withLibraryLock(key string, fn func() error) error {
	root, err := confinedfs.Open(getWorkDir())
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	if err := tx.MkdirAll(libraryDir, 0700); err != nil {
		return err
	}
	lock, err := tx.TryAcquireOutputLock(key)
	if errors.Is(err, confinedfs.ErrOutputLockBusy) {
		return errLibraryRunning
	}
	if err != nil {
		return err
	}
	defer lock.Release()
	return fn()
}

func readLibraryFile(name string, value any) error {
	root, err := os.OpenRoot(getWorkDir())
	if err != nil {
		return err
	}
	defer root.Close()
	data, err := root.ReadFile(name)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func saveLibraryFile(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(getWorkDir())
	if err != nil {
		return err
	}
	defer root.Close()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	_, err = view.WriteAtomic0600(name, data)
	return err
}

type libraryMove struct {
	APIVersion    string    `json:"apiVersion"`
	ID            string    `json:"id"`
	App           string    `json:"app"`
	State         string    `json:"state"`
	Phase         string    `json:"phase"`
	Source        string    `json:"source"`
	Target        string    `json:"target"`
	CopiedBytes   int64     `json:"copiedBytes"`
	TotalBytes    int64     `json:"totalBytes"`
	FilesVerified int64     `json:"filesVerified"`
	FilesTotal    int64     `json:"filesTotal"`
	SourceKept    bool      `json:"sourceKept"`
	LibraryRoot   string    `json:"libraryRoot,omitempty"`
	StartedAt     time.Time `json:"startedAt"`
	CompletedAt   time.Time `json:"completedAt,omitzero"`
	LastError     string    `json:"lastError,omitempty"`
}

type libraryJob struct {
	libraryMove
	Destination hostdrive.Confirmation `json:"destination"`
	MigrationID string                 `json:"migrationId,omitempty"`
	Started     bool                   `json:"workerStarted,omitempty"`
}

func moveFile(app string) string   { return libraryDir + "/move-" + app + ".json" }
func cancelFile(app string) string { return libraryDir + "/cancel-" + app + ".json" }

func (j libraryJob) save() error { return saveLibraryFile(moveFile(j.App), j) }

func readMove(app string) (libraryJob, error) {
	var j libraryJob
	err := readLibraryFile(moveFile(app), &j)
	if errors.Is(err, os.ErrNotExist) {
		return j, errNoLibraryMove
	}
	if err == nil && (j.App != app || j.ID == "" || j.APIVersion != libraryMoveSchema || !slices.Contains([]string{"running", "done", "cancelled", "failed"}, j.State)) {
		err = errors.New("invalid library move record")
	}
	return j, err
}

func (j *libraryJob) finish(state string, cause error) error {
	j.State, j.CompletedAt = state, time.Now().UTC()
	if cause != nil {
		j.LastError = cause.Error()
	}
	return j.save()
}

func newDriveLibraryCommand(asJSON *bool) *cobra.Command {
	group := &cobra.Command{Use: "library", Short: "Move application libraries between this server and drives"}
	move := &cobra.Command{Use: "move <app> <drive|server>", Short: "Copy, verify and switch a library, keeping the source", Args: cobra.ExactArgs(2),
		Long: `Move the application's bound library or its installed server volume.
The workspace must hold drive migrate recovery evidence for the source in
.stackkit/library-drives/<app>.recovery.json. A running writer needs a trusted
/etc/stackkit/library/<app>/rebind executable (as for drive migrate --rebind).
An application-specific read-only check can be installed there as check.`}
	status := &cobra.Command{Use: "status <app>", Short: "Show the last library move", Args: cobra.ExactArgs(1)}
	cancel := &cobra.Command{Use: "cancel <app>", Short: "Stop a move and return to the original library", Args: cobra.ExactArgs(1)}
	var background bool
	var worker string
	move.Flags().BoolVar(&background, "background", false, "Continue the move in the background")
	move.Flags().StringVar(&worker, "worker-id", "", "Reserved for the background worker")
	_ = move.Flags().MarkHidden("worker-id")
	for _, command := range []*cobra.Command{move, status, cancel} {
		var approved bool
		command.Annotations = map[string]string{noDeployObservabilityAnnotation: "true"}
		if command != status {
			command.Flags().BoolVar(&approved, "owner-approve", false, "Approve changing this library")
		}
		command.RunE = func(cmd *cobra.Command, args []string) error {
			app := args[0]
			if !libraryApp.MatchString(app) {
				return driveCommandError(cmd, *asJSON, errors.New("invalid library application name"))
			}
			if cmd != status {
				if !approved {
					return driveCommandError(cmd, *asJSON, fmt.Errorf("drive library %s requires --owner-approve", cmd.Name()))
				}
				if err := requireDriveAccess(); err != nil {
					return driveCommandError(cmd, *asJSON, err)
				}
			}
			var j libraryJob
			var err error
			switch cmd {
			case move:
				j, err = startLibraryMove(cmd.Context(), app, args[1], background, worker)
			case status:
				j, err = libraryStatus(app)
			case cancel:
				j, err = cancelLibraryMove(cmd.Context(), app)
			}
			if err != nil {
				return driveCommandError(cmd, *asJSON, err)
			}
			if *asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), j.libraryMove)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s to %s, %s (%s), %d of %d bytes. %s\n", app, j.Source, j.Target, j.State, j.Phase, j.CopiedBytes, j.TotalBytes, j.LastError)
			return err
		}
		group.AddCommand(command)
	}
	return group
}

func checkLibraryAppsIdle(apps []string) error {
	for _, app := range apps {
		if err := withLibraryLock(moveFile(app), func() error { return nil }); err != nil {
			return err
		}
	}
	return nil
}

// An existing location always wins over a selection. Before the first move
// the plan owns the server volume. Do not guess its Docker path from the app.
func librarySource(ctx context.Context, app string) (hostdrive.Binding, error) {
	bindings, err := libraryBindings()
	if err != nil {
		return hostdrive.Binding{}, err
	}
	b, found := bindings[app]
	if found && b.Path != "" {
		return b.Binding, nil
	}
	authority, err := inspectHomeBackupAuthority(admitModernHomeBackup(ctx), getWorkDir(), specFile)
	if err != nil {
		return hostdrive.Binding{}, fmt.Errorf("no bound library for %s: %w", app, err)
	}
	// Guard names the chosen application (immich), while the policy
	// names the workload (photos). Resolve that pair from the signed Apply.
	plan := authority.Plan.Canonical()
	if authority.Retained != nil {
		plan = authority.Retained.plan()
	}
	type workload struct {
		ID          string
		Alternative struct{ ID string }
	}
	var applied struct{ Workloads []workload }
	if err := json.Unmarshal(plan, &applied); err != nil {
		return hostdrive.Binding{}, err
	}
	source := authority.Policy.SourceProjection()
	var match hostdrive.Binding
	for _, v := range source.ApplicationVolumes {
		if !v.Backup || !slices.ContainsFunc(applied.Workloads, func(w workload) bool {
			return w.ID == v.WorkloadRef && w.Alternative.ID == app
		}) {
			continue
		}
		var class hostdrive.DataClass
		switch v.BackupDataClass {
		case "photos":
			class = hostdrive.ClassPhotoOriginals
			if app == "ente-photos" {
				class = hostdrive.ClassPhotoObjects
			}
		case "documents":
			if v.VolumeRef == "consume" {
				continue
			} // inbound queue, outside the document archive
			class = hostdrive.ClassDocuments
		case "user-content":
			if v.WorkloadRef != "files" {
				continue
			}
			class = hostdrive.ClassFiles
		default:
			continue
		}
		if found && (b.Component != v.ComponentRef || b.Class != class || b.VolumeID != hostdrive.VolumeServer) {
			continue
		}
		if match.Path != "" {
			return hostdrive.Binding{}, errors.New("multiple server library volumes; use drive migrate with a binding key")
		}
		match = hostdrive.Binding{App: app, Component: v.ComponentRef, Class: class, VolumeID: hostdrive.VolumeServer, State: hostdrive.BindingKept, Path: filepath.Join(source.HostPath, v.VolumeName, "_data")}
	}
	if match.Path == "" {
		return match, fmt.Errorf("no installed library for %s", app)
	}
	return match, nil
}

func libraryControl(ctx context.Context, app string) (hostdrive.WriterControl, func(string) error, error) {
	docker := migrationDocker{hostdrive.MigrationDockerWriters()}
	var control hostdrive.WriterControl = docker
	dir := filepath.Join("/etc/stackkit/library", app)
	rebind := filepath.Join(dir, "rebind")
	if _, err := os.Stat(rebind); err == nil {
		if _, err := exec.LookPath(rebind); err != nil {
			return nil, nil, err
		}
		control = migrationRebinder{docker, rebind}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	check := filepath.Join(dir, "check")
	_, err := os.Stat(check)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	return control, func(folder string) error {
		if err == nil {
			bounded, stop := context.WithTimeout(ctx, 3*time.Minute)
			defer stop()
			return exec.CommandContext(bounded, check, folder).Run()
		}
		// In addition to the engine's full ownership/content comparison,
		// require a readable library root, including for an empty library.
		root, e := os.OpenRoot(folder)
		if e != nil {
			return e
		}
		return root.Close()
	}, nil
}

func libraryRequest(ctx context.Context, app, target string) (hostdrive.MigrationRequest, error) {
	var req hostdrive.MigrationRequest
	source, err := librarySource(ctx, app)
	if err != nil {
		return req, err
	}
	if strings.EqualFold(source.VolumeID, target) {
		return req, errors.New("library is already on this target")
	}
	if err := hostdrive.RequireMigrationIdle(ctx, getWorkDir()); err != nil {
		return req, err
	}
	if err := (migrationDocker{}).RequireIdle(getWorkDir()); err != nil {
		return req, err
	}
	recovery := libraryDir + "/" + app + ".recovery.json"
	if err := readLibraryFile(recovery, &req.Recovery); err != nil {
		return req, fmt.Errorf("%w: %s: %w", hostdrive.ErrRecoveryRequired, recovery, err)
	}
	req.Source, req.OwnerApproved = source, true
	if target == hostdrive.VolumeServer {
		req.Destination.UUID = hostdrive.VolumeServer
		return req, nil
	}
	drives, err := connectedDrives(ctx)
	if err != nil {
		return req, err
	}
	d, err := hostdrive.Find(drives, target)
	if err != nil {
		return req, err
	}
	if d.UUID != target {
		return req, errors.New("name the target by filesystem UUID")
	}
	choices, err := loadLibraryChoices()
	if err != nil {
		return req, err
	}
	d, err = mountLibrary(ctx, d, choices)
	if err != nil {
		return req, err
	}
	req.Destination = d.Confirmation()
	return req, nil
}

func startLibraryMove(ctx context.Context, app, target string, background bool, worker string) (j libraryJob, err error) {
	if target != hostdrive.VolumeServer && !libraryUUID.MatchString(target) {
		return j, errors.New("choose a drive by filesystem UUID or server")
	}
	var req hostdrive.MigrationRequest
	admit := func() error {
		if background {
			if err := checkLibraryAppsIdle([]string{app}); err != nil {
				return err
			}
		}
		req, err = libraryRequest(ctx, app, target)
		if err != nil {
			return err
		}
		j = libraryJob{libraryMove: libraryMove{
			APIVersion: libraryMoveSchema, ID: rand.Text(), App: app, State: "running", Phase: "preparing",
			Source: req.Source.VolumeID, Target: target, SourceKept: true, StartedAt: time.Now().UTC(),
		}, Destination: req.Destination}
		if err := j.save(); err != nil {
			return err
		}
		if !background {
			return nil
		}
		if err := startBackgroundCopy(ctx, getWorkDir(), "drive", "library", "move", app, target, "--owner-approve", "--worker-id", j.ID); err != nil {
			return errors.Join(err, j.finish("failed", err))
		}
		// Keep admission locked until the worker has its own lifetime lock.
		timeout, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		for {
			current, err := readMove(app)
			if err != nil {
				return err
			}
			if current.ID != j.ID {
				return hostdrive.ErrChanged
			}
			if current.Started || current.State != "running" {
				j = current
				return nil
			}
			select {
			case <-timeout.Done():
				return fmt.Errorf("library worker did not confirm startup: %w", timeout.Err())
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	if background {
		err = withLibraryLock(libraryDir, admit)
		return j, err
	}
	err = withLibraryLock(moveFile(app), func() error {
		if worker == "" {
			if err := withLibraryLock(libraryDir, admit); err != nil {
				return err
			}
		} else {
			j, err = readMove(app)
			if err != nil {
				return err
			}
			if j.ID != worker || j.Target != target || j.State != "running" || j.Started || j.Destination.UUID != target {
				return hostdrive.ErrChanged
			}
			req.OwnerApproved, req.Destination = true, j.Destination
		}
		j.Started = true
		if err := j.save(); err != nil {
			return err
		}
		return j.execute(ctx, req)
	})
	return j, err
}

func libraryCancelled(app, id string) (bool, error) {
	var requested string
	err := readLibraryFile(cancelFile(app), &requested)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return requested == id, err
}

// A cancellation is addressed to a move ID, never a reusable process ID.
// Only the worker (or its successor holding the same lock) may roll back.
func (j *libraryJob) execute(ctx context.Context, req hostdrive.MigrationRequest) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	app, id := j.App, j.ID
	go func() {
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				cancelled, err := libraryCancelled(app, id)
				if err != nil || cancelled {
					stop(err)
					return
				}
			}
		}
	}()
	m, err := j.migrate(ctx, req)
	if err == nil && m.Stage == hostdrive.StageCompletedSourceRetained {
		j.Phase, j.LibraryRoot = "done", m.Destination.Path
		j.CopiedBytes, j.TotalBytes = m.SourceBytes, m.SourceBytes
		j.FilesVerified, j.FilesTotal = m.FileCount, m.FileCount
		return j.finish("done", nil)
	}
	err = errors.Join(err, context.Cause(ctx))
	return j.returnSource(context.WithoutCancel(ctx), err)
}

func (j *libraryJob) migrate(ctx context.Context, req hostdrive.MigrationRequest) (hostdrive.Migration, error) {
	var zero hostdrive.Migration
	if req.Source.Path == "" {
		source, err := librarySource(ctx, j.App)
		if err != nil {
			return zero, err
		}
		if source.VolumeID != j.Source {
			return zero, hostdrive.ErrChanged
		}
		req.Source = source
		if err := readLibraryFile(libraryDir+"/"+j.App+".recovery.json", &req.Recovery); err != nil {
			return zero, err
		}
	}
	control, check, err := libraryControl(ctx, j.App)
	if err != nil {
		return zero, err
	}
	req.VerifyDestination = check
	host := migrationHost()
	preview, err := hostdrive.PreviewLibraryMove(ctx, getWorkDir(), req, host)
	if err != nil {
		return zero, err
	}
	if preview.BackupOrRestoreRunning {
		return zero, hostdrive.ErrBackupOrRestoreRunning
	}
	if !preview.HasRoom {
		return zero, hostdrive.ErrMigrationSpace
	}
	j.TotalBytes, j.FilesTotal = preview.SourceBytes, preview.FileCount
	if err := j.save(); err != nil {
		return zero, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req.Progress = func(p hostdrive.MigrationProgress) {
		j.MigrationID, j.CopiedBytes, j.TotalBytes = p.ID, p.BytesCopied, p.TotalBytes
		switch p.Phase {
		case hostdrive.StagePreCopy:
			j.Phase = "copying"
		case hostdrive.StageDeltaSync, hostdrive.StagePauseWriters:
			j.Phase = "stopping"
		case hostdrive.StageCopyAndVerify:
			j.Phase = "verifying"
		case hostdrive.StageCutover:
			j.Phase = "switching"
		}
		if err := j.save(); err != nil {
			cancel(err)
		} else if requested, err := libraryCancelled(j.App, j.ID); requested || err != nil {
			cancel(err)
		}
	}
	m, err := hostdrive.MigrateBinding(ctx, getWorkDir(), req, host, control)
	return m, errors.Join(err, context.Cause(ctx))
}

func (j *libraryJob) returnSource(ctx context.Context, cause error) error {
	if j.MigrationID != "" {
		preparing := j.Phase == "preparing"
		j.Phase = "returning"
		if err := j.save(); err != nil {
			cause = errors.Join(cause, err)
		}
		bindings, err := libraryBindings()
		if err == nil {
			b := bindings[j.App]
			if m := b.Migration; m != nil && m.ID == j.MigrationID {
				control, check, e := libraryControl(ctx, j.App)
				if e == nil {
					e = hostdrive.RollbackMigration(ctx, getWorkDir(), m.ID, migrationHost(), control, check)
				}
				err = e
				if err == nil {
					j.LibraryRoot = m.Source.Path
				}
			} else if !preparing {
				err = errors.New("library migration journal changed")
			}
		}
		if err != nil {
			return j.finish("failed", errors.Join(cause, fmt.Errorf("rollback failed: %w", err)))
		}
	}
	cancelled, err := libraryCancelled(j.App, j.ID)
	if cancelled && err == nil {
		return j.finish("cancelled", nil)
	}
	return j.finish("failed", errors.Join(cause, err))
}

func libraryStatus(app string) (libraryJob, error) {
	j, err := readMove(app)
	if err != nil || j.State != "running" {
		return j, err
	}
	err = withLibraryLock(libraryDir, func() error {
		return withLibraryLock(moveFile(app), func() error {
			j, err = readMove(app)
			if err != nil || j.State != "running" {
				return err
			}
			return j.finish("failed", errors.New("library worker exited unexpectedly; inspect drive bindings before recovery"))
		})
	})
	if errors.Is(err, errLibraryRunning) {
		err = nil
	}
	return j, err
}

func cancelLibraryMove(ctx context.Context, app string) (libraryJob, error) {
	j, err := readMove(app)
	if err != nil {
		return j, err
	}
	if j.State != "running" {
		return j, errors.New("the library move is already over")
	}
	if err := saveLibraryFile(cancelFile(app), j.ID); err != nil {
		return j, err
	}
	for {
		current, err := readMove(app)
		if err != nil {
			return j, err
		}
		if current.ID != j.ID {
			return j, hostdrive.ErrChanged
		}
		if current.State != "running" {
			return current, nil
		}
		err = withLibraryLock(moveFile(app), func() error {
			current, err = readMove(app)
			if err != nil {
				return err
			}
			if current.ID != j.ID {
				return hostdrive.ErrChanged
			}
			if current.State != "running" {
				return nil
			}
			return current.returnSource(ctx, context.Canceled)
		})
		if !errors.Is(err, errLibraryRunning) {
			return current, err
		}
		select {
		case <-ctx.Done():
			return j, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
