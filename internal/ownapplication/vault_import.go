package ownapplication

// "Stack it" into an installed application: the data of a Vaultwarden that runs
// in a container of its own replaces the still empty vault StackKits installed.
// The original is only read, stopped and kept, as in every adoption.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/applicationimport"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// VaultTarget is the installed vault as the applied Plan describes it.
type VaultTarget struct {
	SiteRef, NodeRef, InstanceRef string
	Release                       string
	ComposeProject, ComponentRef  string
	LogicalName, LiveVolume       string
	PlanHash                      string
	// OwnerEmail only selects the owner's account; it is never written anywhere.
	OwnerEmail string
}

// VaultRefusal says why the installed vault cannot take the data, as the plan
// row it becomes.
type VaultRefusal struct{ Code, Reason string }

func (r VaultRefusal) Error() string { return r.Code + ": " + r.Reason }

// VaultHooks are the two facts only the command layer can read.
type VaultHooks struct {
	// Target describes the installed vault or returns a VaultRefusal.
	Target func(context.Context) (VaultTarget, error)
	// OwnerRegistered waits for the started vault, requires its release and
	// requires it to report the owner as registered. It never invites.
	OwnerRegistered func(context.Context) error
}

// ImportTarget reports the installed application an import fills: names, counts
// and states only.
type ImportTarget struct {
	WorkloadRef    string `json:"workloadRef"`
	Release        string `json:"release,omitempty"`
	SourceRelease  string `json:"sourceRelease,omitempty"`
	Volume         string `json:"volume,omitempty"`
	OwnerAccount   string `json:"ownerAccount,omitempty"` // missing, not-ready or registered
	Accounts       int64  `json:"accounts"`
	Organizations  int64  `json:"organizations"`
	Attachments    int64  `json:"attachments"`
	ConfigFileLeft bool   `json:"configFileLeft"`
	// KeptVolume holds the imported vault after the way back to the original.
	KeptVolume string        `json:"keptVolume,omitempty"`
	Backup     *ImportBackup `json:"backup,omitempty"`
}

// ImportBackup is the backup that first covers the imported data.
type ImportBackup struct {
	State       string `json:"state"` // missing, failed or succeeded
	OperationID string `json:"operationId,omitempty"`
}

var (
	// An import operation also names volumes, so it is stricter than operationID.
	importOperationID  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	importRelease      = regexp.MustCompile(`^[0-9][0-9A-Za-z.+-]{0,31}$`)
	importSettingName  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	officialVaultImage = []string{"docker.io/vaultwarden/server", "ghcr.io/dani-garcia/vaultwarden", "quay.io/vaultwarden/server"}
	// vaultLocations are the settings that move data out of /data, with the
	// place each has when nobody sets it.
	vaultLocations = map[string]string{
		"DATA_FOLDER": "/data", "DATABASE_URL": "/data/db.sqlite3", "ATTACHMENTS_FOLDER": "/data/attachments",
		"SENDS_FOLDER": "/data/sends", "RSA_KEY_FILENAME": "/data/rsa_key", "CONFIG_FILE": "/data/config.json", "ENV_FILE": "/.env",
	}
	// vaultStartFiles are read or run before Vaultwarden starts; an own version
	// of one can change every setting unseen.
	vaultStartFiles = []string{"/.env", "/start.sh", "/vaultwarden", "/etc/vaultwarden.sh", "/etc/vaultwarden.d", "/etc/bitwarden_rs.sh", "/etc/bitwarden_rs.d"}
)

// vaultImport is one plan of an import with what its execution needs.
type vaultImport struct {
	*adoptionPlan
	workspace string
	docker    nativehost.OwnAdoptionDocker
	req       AdoptionRequest
	hooks     VaultHooks
	target    VaultTarget
	from, to  observedContainer
}

// AdoptIntoVault runs one phase of an import into the installed vault.
func AdoptIntoVault(ctx context.Context, workspace string, req AdoptionRequest, hooks VaultHooks) (AdoptionResult, error) {
	docker := newAdoptionDocker()
	switch req.Phase {
	case "plan":
		v, err := planVaultImport(ctx, workspace, docker, req, hooks)
		if err != nil {
			return AdoptionResult{}, err
		}
		return v.result, nil
	case "adopt":
		return adoptIntoVault(ctx, workspace, docker, req, hooks)
	case "verify":
		return verifyVaultImport(ctx, workspace, docker, req, hooks)
	case "restore-original":
		return restoreVaultOriginal(ctx, workspace, docker, req)
	case "release-original":
		return releaseVaultOriginal(ctx, workspace, docker, req)
	}
	return AdoptionResult{}, errors.New("--into vault needs --phase plan, adopt or verify (or --restore-original / --release-original)")
}

// planVaultImport reads both vaults and changes neither. What it reads of a
// running database is a preview; the copy of the stopped one decides.
func planVaultImport(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, req AdoptionRequest, hooks VaultHooks) (*vaultImport, error) {
	a, err := inspectAdoptionSource(ctx, docker, req)
	if err != nil {
		return nil, err
	}
	p := &adoptionPlan{running: a.c.State.Running, restart: restartPolicy(*a.c), result: emptyAdoptionResult(req.Phase)}
	a.p = p
	p.result.ContainerID, p.result.ContainerName = a.c.ID, strings.TrimPrefix(a.c.Name, "/")
	p.result.SourceImage = sourceImageRef(a.c.Config.Image, a.image.RepoTags)
	v := &vaultImport{adoptionPlan: p, workspace: workspace, docker: docker, req: req, hooks: hooks, from: *a.c}
	target := &ImportTarget{WorkloadRef: applicationimport.VaultWorkload}
	if release := a.c.Config.Labels["org.opencontainers.image.version"]; importRelease.MatchString(release) {
		target.SourceRelease = release
	}
	p.result.Target = target

	a.refuseManaged(a.c.Config.Labels["com.docker.compose.project"])
	v.sourceContainer(*a.image)
	if err = v.sourceSharing(ctx); err != nil {
		return nil, err
	}
	empty, err := v.installedVault(ctx)
	if err != nil {
		return nil, err
	}
	// Nothing is read from a container that is not a plain, official Vaultwarden.
	if !hasRefusal(p.result.Rows) {
		v.sourceDatabase(ctx, empty)
		v.measure(ctx)
	}
	p.result.Admissible = !hasRefusal(p.result.Rows)
	p.result.PlanDigest = v.digest()
	if !p.result.Admissible {
		p.result.Outcome, p.result.Notice = "refused", "Not admissible: see the refused rows. Nothing has changed."
		return v, nil
	}
	p.result.Outcome = "planned"
	p.result.Notice = "Nothing has changed yet. Adopting stops the original, copies its data into the installed vault and starts that, with about " + strconv.FormatInt(p.result.DowntimeSeconds, 10) + " s without a vault. Run --phase adopt --plan-digest " + p.result.PlanDigest + " --operation-id <id> --owner-approve; on any failure the original starts again and the installed vault is empty as before."
	return v, nil
}

// digest binds the container, the installed vault and every row that is no
// measurement or count.
func (v *vaultImport) digest() string {
	return hash(struct {
		Into, ContainerID, Image, HelperImage     string
		Source                                    *nativehost.OwnAdoptionMount
		Project, Component, Volume, Release, Plan string
		Rows                                      []AdoptionRow
	}{applicationimport.VaultWorkload, v.from.ID, v.from.Image, v.req.HelperImage, v.source,
		v.target.ComposeProject, v.target.ComponentRef, v.target.LiveVolume, v.target.Release, v.target.PlanHash,
		slices.DeleteFunc(slices.Clone(v.result.Rows), func(row AdoptionRow) bool { return row.volatile })})
}

// sourceContainer checks everything Docker says about the original. A setting
// that does not matter for its data is only named, never refused.
func (v *vaultImport) sourceContainer(image observedImage) {
	c := v.from
	if !slices.ContainsFunc(image.RepoDigests, func(reference string) bool {
		return slices.Contains(officialVaultImage, normalizeRepository(reference))
	}) {
		v.refuse("refused_source_image", "image", v.result.SourceImage, "only an official Vaultwarden image is read: "+strings.Join(officialVaultImage, ", "), "image", v.result.SourceImage)
	}
	if !slices.Equal(c.Config.Cmd, image.Config.Cmd) || !slices.Equal(c.Config.Entrypoint, image.Config.Entrypoint) || c.Config.WorkingDir != "/" && c.Config.WorkingDir != "" {
		arguments := strconv.Itoa(len(c.Config.Entrypoint) + len(c.Config.Cmd))
		v.refuse("refused_custom_command", "command", "custom entrypoint/command ("+arguments+" arguments)", "the container starts with its own command, entrypoint or working directory, so its data may be elsewhere", "arguments", arguments)
	}
	if c.HostConfig.AutoRemove || c.Config.Labels["com.docker.swarm.service.id"] != "" {
		v.refuse("refused_source_not_kept", "container", "removed when it stops", "Docker removes this container when it stops, so it could not be kept as the way back; start it without --rm and outside Docker Swarm first")
	}
	if !slices.Contains([]string{"running", "exited", "created"}, c.State.Status) {
		v.refuse("refused_source_state", "container", c.State.Status, "the container is neither running nor stopped; bring it into one of these states first", "state", c.State.Status)
	}
	for _, mount := range c.Mounts {
		switch {
		case mount.Destination == "/data" && (mount.Type == "volume" || mount.Type == "bind"):
			source := nativehost.OwnAdoptionMount{Type: mount.Type, Source: mount.Source}
			if mount.Type == "volume" {
				source.Source = mount.Name
			}
			v.source = &source
			v.result.Data = &AdoptionData{Source: source.Type + ":" + source.Source, MountPath: "/data"}
		case strings.HasPrefix(mount.Destination, "/data/"):
			v.refuse("refused_source_data_mount", "data", mount.Destination, "the vault needs exactly one volume or folder at /data and nothing mounted inside it", "mountPath", mount.Destination)
		case slices.ContainsFunc(vaultStartFiles, func(file string) bool {
			return pathWithin(mount.Destination, file) || pathWithin(file, mount.Destination)
		}):
			v.refuseElsewhere("mount", mount.Destination)
		}
	}
	if v.source == nil {
		v.refuse("refused_source_data_mount", "data", "", "the vault needs exactly one volume or folder at /data; without one its data goes with the container")
	}
	settings, inherited := map[string]string{}, map[string]bool{}
	for _, entry := range image.Config.Env {
		inherited[entry] = true
	}
	var own []string
	for _, entry := range c.Config.Env {
		name, value, _ := strings.Cut(entry, "=")
		settings[name] = value
		if !inherited[entry] {
			own = append(own, name)
		}
	}
	v.sourceSettings("environment", settings)
	v.settingsLeft("environment", own)
}

func pathWithin(child, parent string) bool {
	return child == parent || strings.HasPrefix(child, strings.TrimSuffix(parent, "/")+"/")
}

func (v *vaultImport) refuseElsewhere(field, name string) {
	v.refuse("refused_source_external_data", field, name, "a part of this vault's data or settings is outside /data/db.sqlite3 and its folders, so a copy of /data would not be complete", "name", name)
}

// sourceSettings refuses every setting that moves data out of /data. Only its
// name is reported.
func (v *vaultImport) sourceSettings(field string, settings map[string]string) {
	for _, name := range slices.Sorted(maps.Keys(vaultLocations)) {
		value, set := settings[name]
		_, fromFile := settings[name+"_FILE"]
		if fromFile || set && path.Join("/", strings.TrimPrefix(value, "sqlite://")) != vaultLocations[name] {
			v.refuseElsewhere(field, name)
		}
	}
}

func (v *vaultImport) settingsLeft(field string, names []string) {
	names = slices.DeleteFunc(slices.Clone(names), func(name string) bool { return !importSettingName.MatchString(name) })
	if len(names) != 0 {
		slices.Sort(names)
		v.row("import_settings_left", field, RowChanged, strings.Join(names, ", "), "not taken over", "the installed vault keeps its own settings; these of the original stay behind", "names", strings.Join(names, ","))
	}
}

// sourceSharing refuses another running container that can write to the data:
// stopping the original would not stop that one.
func (v *vaultImport) sourceSharing(ctx context.Context) error {
	host := ""
	for _, mount := range v.from.Mounts {
		if mount.Destination == "/data" {
			host = mount.Source
		}
	}
	running, err := v.docker.RunningContainers(ctx)
	if err != nil || host == "" {
		return err
	}
	for _, id := range running {
		if id == v.from.ID {
			continue
		}
		other, err := v.inspect(ctx, id)
		if err != nil {
			return err
		}
		for _, mount := range other.Mounts {
			if mount.RW && mount.Source != "" && pathWithin(path.Clean(mount.Source), path.Clean(host)) {
				name := strings.TrimPrefix(other.Name, "/")
				v.refuse("refused_shared_data_mount", "data", name, "another running container can write to the same data; stop it first", "source", v.result.Data.Source, "mountPath", "/data", "service", name)
			}
		}
	}
	return nil
}

func (v *vaultImport) inspect(ctx context.Context, id string) (observedContainer, error) {
	raw, err := v.docker.InspectContainer(ctx, id)
	if err != nil {
		return observedContainer{}, err
	}
	var containers []observedContainer
	if json.Unmarshal(raw, &containers) != nil || len(containers) != 1 {
		return observedContainer{}, errors.New("Docker inspection did not return exactly one container")
	}
	return containers[0], nil
}

// installedVault finds the vault StackKits runs and requires it to be empty.
func (v *vaultImport) installedVault(ctx context.Context) (vaultDatabase, error) {
	target, err := v.hooks.Target(ctx)
	if refusal := (VaultRefusal{}); errors.As(err, &refusal) {
		v.refuse(refusal.Code, "vault", "", refusal.Reason)
		return vaultDatabase{}, nil
	}
	if err != nil {
		return vaultDatabase{}, err
	}
	v.target, v.result.Target.Release, v.result.Target.Volume = target, target.Release, target.LiveVolume
	peers, err := v.docker.ComposePeers(ctx, target.ComposeProject)
	if err != nil {
		return vaultDatabase{}, err
	}
	for _, id := range peers {
		peer, err := v.inspect(ctx, id)
		if err != nil {
			return vaultDatabase{}, err
		}
		for _, mount := range peer.Mounts {
			if peer.Config.Labels["com.docker.compose.service"] == target.ComponentRef && mount.Name == target.LiveVolume && mount.Destination == "/data" {
				v.to = peer
			}
		}
	}
	if !v.to.State.Running {
		v.refuse("refused_target_busy", "vault", v.to.State.Status, "the installed vault does not run; start it first")
		return vaultDatabase{}, nil
	}
	return v.emptyVault(ctx)
}

// emptyVault reads the installed vault and refuses one that holds more than the
// unused invitation of the owner.
func (v *vaultImport) emptyVault(ctx context.Context) (vaultDatabase, error) {
	database, err := readVault(ctx, v.workspace, v.docker, v.to, v.target.OwnerEmail)
	if err != nil {
		return database, fmt.Errorf("read the installed vault: %w", err)
	}
	if !database.empty || database.accounts != 1 || !database.ownerFound || database.ownerRegistered {
		v.volatile("refused_target_not_empty", "vault", RowRefused, strconv.FormatInt(database.accounts, 10)+" accounts", "", "the installed vault must hold only the owner's unused invitation; an import never replaces or mixes data someone entered there", "accounts", strconv.FormatInt(database.accounts, 10))
	}
	return database, nil
}

// sourceDatabase reads the original's vault and adds its rows and counts.
func (v *vaultImport) sourceDatabase(ctx context.Context, empty vaultDatabase) {
	// A file added inside the container can set what no inspection shows.
	changed, err := v.docker.ChangedPaths(ctx, v.from.ID)
	if err != nil {
		v.refuseElsewhere("container", "changes not readable")
	}
	for _, file := range vaultStartFiles {
		if slices.ContainsFunc(changed, func(name string) bool { return pathWithin(name, file) }) {
			v.refuseElsewhere("container", file)
		}
	}
	database, err := readVault(ctx, v.workspace, v.docker, v.from, v.target.OwnerEmail)
	if err != nil {
		v.volatile("refused_source_database", "database", RowRefused, "", "", "the vault's database could not be read: "+err.Error())
		return
	}
	v.checkSource(database, empty)
	target := v.result.Target
	target.Accounts, target.Organizations, target.Attachments, target.ConfigFileLeft = database.accounts, database.organizations, database.attachments, database.configFile
	if database.configFile {
		v.row("import_config_file_left", "settings", RowChanged, "/data/config.json", "not taken over", "the settings file of the original's admin page carries its own admin token and addresses; the installed vault keeps its own")
		v.settingsLeft("config.json", slices.Collect(maps.Keys(database.settings)))
	}
	if others := database.accounts - 1; others > 0 {
		v.volatile("import_other_accounts", "accounts", RowChanged, strconv.FormatInt(others, 10), "taken over", "these people reach the vault only as members of this homelab; a second factor other than an authenticator app may no longer work at the new address", "count", strconv.FormatInt(others, 10))
	}
	v.row("import_clients_new_address", "apps", RowChanged, "", "new address", "every app and browser extension signs in again at the installed vault's address, with the same e-mail address and master password")
	v.row("import_attachments_web_only", "attachments", RowChanged, "", "web vault only", "behind the homelab sign-in, attachments open in the vault's web page and not in the apps")
}

// checkSource refuses a vault whose owner could not use it after the import, or
// whose data the installed release would not carry completely.
func (v *vaultImport) checkSource(database, empty vaultDatabase) {
	refuse := func(code, field, reason string, values ...string) {
		v.volatile(code, field, RowRefused, "", "", reason, values...)
	}
	v.sourceSettings("config.json", database.settings)
	v.result.Target.OwnerAccount = "registered"
	switch {
	case slices.ContainsFunc(database.migrations, func(version string) bool { return !slices.Contains(empty.migrations, version) }):
		refuse("refused_source_newer", "database", "the original's database is newer than the installed vault; upgrade the vault use case first")
	case !database.ownerFound:
		v.result.Target.OwnerAccount = "missing"
		refuse("refused_source_owner_missing", "owner", "no account in the original has the e-mail address of this homelab's owner")
	case !database.ownerEnabled || !database.ownerRegistered:
		v.result.Target.OwnerAccount = "not-ready"
		refuse("refused_source_owner_not_ready", "owner", "the owner's account in the original is only invited or is disabled")
	case database.ownerLockedOut:
		refuse("refused_source_second_factor", "owner", "the owner's second factor works only at the original's address; add an authenticator app in the original first, which works at every address")
	}
	if database.ssoLinks != 0 {
		refuse("refused_source_sso_links", "accounts", "accounts of the original are linked to its own single sign-on, which the installed vault does not know", "count", strconv.FormatInt(database.ssoLinks, 10))
	}
	if database.groups != 0 {
		refuse("refused_source_org_groups", "organizations", "the original uses organisation groups, which the installed vault has turned off", "count", strconv.FormatInt(database.groups, 10))
	}
}

// measure sizes the copy, its free space and the time without a vault.
func (v *vaultImport) measure(ctx context.Context) {
	data, label := v.result.Data, v.label("plan")
	if special, err := v.docker.SpecialEntries(ctx, v.req.HelperImage, label, *v.source); err != nil || special != 0 {
		v.refuseElsewhere("data", "links or special files below /data")
		return
	}
	files, bytes, free, err := v.docker.Measure(ctx, v.req.HelperImage, label, *v.source)
	data.Volume = v.target.LiveVolume
	size := []string{"bytes", strconv.FormatInt(bytes, 10), "freeBytes", strconv.FormatInt(free, 10)}
	switch {
	case err != nil:
		v.volatile("refused_data_unmeasurable", "data-size", RowRefused, data.Source, "", "the data source could not be measured: "+err.Error(), "source", data.Source)
	case 2*bytes > free:
		v.volatile("refused_data_disk_space", "data-size", RowRefused, fmt.Sprintf("%d bytes", bytes), fmt.Sprintf("%d bytes free", free), "the copy needs at least twice its size free on the Docker volume filesystem", size...)
	default:
		data.Measured, data.Files, data.Bytes, data.FreeBytes = true, files, bytes, free
		v.result.DowntimeSeconds = 30 + 2*bytes/adoptionCopyRate + 60
		v.volatile("data_size_measured", "data-size", RowKept, fmt.Sprintf("%d bytes in %d files", bytes, files), fmt.Sprintf("%d bytes free (at least 2x needed)", free), "copied with the source mounted read-only and checked by checksum; the original is never changed", append(size, "files", strconv.FormatInt(files, 10))...)
		seconds := strconv.FormatInt(v.result.DowntimeSeconds, 10)
		v.volatile("downtime_estimated", "downtime", RowChanged, "running", "about "+seconds+" s", "stop, data copy and checksum, start of the installed vault", "seconds", seconds, "maxSeconds", seconds)
	}
}

func (v *vaultImport) label(operation string) string { return "import-vault-" + operation }

// VaultImportBackup reports whether a finished backup covers the imported data.
func VaultImportBackup(ctx context.Context, workspace string) (ImportBackup, error) {
	record, found, err := applicationimport.Load(workspace)
	if err != nil || !found || record.AdoptedAt.IsZero() {
		return ImportBackup{State: "missing"}, err
	}
	return importBackup(ctx, workspace, record)
}

func importBackup(ctx context.Context, workspace string, record applicationimport.Record) (ImportBackup, error) {
	runs, err := backuplifecycle.FinishedRuns(ctx, workspace)
	if err != nil {
		return ImportBackup{State: "missing"}, err
	}
	for _, run := range runs {
		if run.CreatedAt.After(record.AdoptedAt) && BackupCovers(run.Volumes, run.Sources, record.LiveVolume) {
			return ImportBackup{State: "succeeded", OperationID: run.OperationID}, nil
		}
	}
	return ImportBackup{State: "missing"}, nil
}

// BackupCovers reports whether a backup holds a volume. One without a snapshot
// per source holds every managed volume.
func BackupCovers(managed []string, sources []localbackuppolicy.SnapshotSource, volume string) bool {
	if len(sources) == 0 {
		return slices.Contains(managed, volume)
	}
	return slices.ContainsFunc(sources, func(source localbackuppolicy.SnapshotSource) bool { return source.VolumeName == volume })
}
