package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/docker"
	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/pocketidruntime"
	"github.com/kombifyio/stackkits/internal/siteaddress"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

const (
	homeRestoreFound    = "found"
	homeRestoreRestored = "restored"
	// homeRestoreCore groups what is no application: the sign-in and its
	// accounts.
	homeRestoreCore = "sign-in"
)

type homeRestoreOptions struct {
	approved, preview, nothingRemoved bool
	copyID, keyFile                   string
	// openedWithRecoveryKey spends nothing of that key, but ends a recovery
	// code that was issued for the lost server.
	openedWithRecoveryKey bool
}

// homeRestorePlace is where a lost home is read back from.
type homeRestorePlace struct {
	source hostdrive.HomeSource
	// command names the lifecycle operation; name and filesOnly complete the
	// messages about this place.
	command, name, filesOnly string
}

// homeRestoreResult says before the restore what a copy brings back, and
// afterwards what came back and what did not.
type homeRestoreResult struct {
	State   string               `json:"state"`
	Copy    homeRestoreCopy      `json:"copy"`
	Copies  []homeRestoreCopy    `json:"copies,omitempty"`
	Data    []homeRestoreItem    `json:"data"`
	Photos  []homeRestoreItem    `json:"photos,omitempty"`
	Missing []homeRestoreMissing `json:"missing,omitempty"`
	// DeliverAgain names what the Wallet had delivered to the lost server.
	DeliverAgain []string `json:"deliverAgain,omitempty"`
	// DoesNotHold names what a Cloud member's copy leaves out.
	DoesNotHold []string `json:"doesNotHold,omitempty"`
	// Carried names what the restore adapts in the setup file to this release.
	Carried         []string `json:"carried,omitempty"`
	DevicesEnded    int      `json:"devicesEnded"`
	PeopleSuspended []string `json:"peopleSuspended,omitempty"`
	NextSteps       []string `json:"nextSteps,omitempty"`
}

type homeRestoreCopy struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
	// Restorable is false for a copy without the settings and keys.
	Restorable       bool   `json:"restorable"`
	StackKitsVersion string `json:"stackkitsVersion,omitempty"`
}

type homeRestoreItem struct {
	App   string    `json:"app"`
	At    time.Time `json:"at"`
	Bytes int64     `json:"bytes"`
}

type homeRestoreMissing struct {
	App    string `json:"app"`
	Reason string `json:"reason"`
}

// homeRestoreVolume is one Docker volume of the lost server.
type homeRestoreVolume struct {
	app, name, project, logicalName string
	photos                          bool
	folder                          hostdrive.StoredFolder
}

func newBackupTargetRestoreCommand() *cobra.Command {
	var options homeRestoreOptions
	command := &cobra.Command{Use: "restore", Short: "Build a lost home again on an empty server from its off-site copy", Args: cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		Long: `Build a lost home again on an empty server from its off-site copy.

Run it in an empty workspace directory of the new server. Standard input takes
the same JSON fields as 'stackkit backup target import'; a key that may only
read is enough, because nothing in the store changes. When the copies are
encrypted with the lost server's own key, leave the passphrase empty and pass
the recovery key with --key-file.

--preview shows the date of the copy and what it brings back, and changes
nothing. The restore fills fresh Docker volumes and installs the settings and
keys of the lost server. 'stackkit generate' and 'stackkit apply' then start the
home under the same addresses, and the Owner's passkey keeps working.

On the Cloud server of a Modern Homelab the same command brings back only the
persistent volumes of the applications that ran there, into fresh Docker
volumes, before the first Apply. It installs no accounts, no settings and no
keys, and the copy holds no workspace file. A copy of a Home is refused on
that server, a copy of another homelab is refused, and a copy of the Cloud
server is refused on a server that is not the member. --key-file is refused
there: the Owner's recovery key stays at home. A copy sealed with the Cloud
server's own key is opened on Home with 'stackkit backup target open-key', and
that passphrase comes here on standard input. 'stackkit generate' and
'stackkit apply' then start the applications with their data.

Run it only when the old server is gone or switched off for good: both would be
the same home. The copy cannot know a device or a person removed after it was
written. Every device therefore connects again with its owner's passkey, and
every other person stays suspended until the Owner admits them again.
--nothing-removed-since keeps devices and people as they were in the copy. An
interrupted restore starts again with the same command.`,
		Example: `  # See what the newest copy brings back
  stackkit backup target restore --preview < s3-target.json

  # Restore it and start the home
  stackkit backup target restore --owner-approve < s3-target.json
  stackkit generate && stackkit apply`,
		RunE: func(cmd *cobra.Command, _ []string) error { return runBackupTargetRestore(cmd, options) }}
	command.Flags().BoolVar(&options.preview, "preview", false, "Show what the copy brings back and change nothing")
	command.Flags().BoolVar(&options.approved, "owner-approve", false, "Authorize building the home on this server")
	command.Flags().StringVar(&options.copyID, "copy", "", "Restore this copy of --preview instead of the newest one")
	command.Flags().StringVar(&options.keyFile, "key-file", "", "Read the owner's recovery key from this file")
	command.Flags().BoolVar(&options.nothingRemoved, "nothing-removed-since", false, "Confirm that no device and no person was removed after the copy was written, and keep all of them")
	return command
}

func runBackupTargetRestore(cmd *cobra.Command, options homeRestoreOptions) error {
	if options.approved == options.preview {
		return errors.New("backup target restore requires either --preview or --owner-approve")
	}
	// The Owner's recovery key never goes to a Cloud member. Refuse before the
	// file is read, so a wrong command changes nothing.
	if options.keyFile != "" && architectureV2WorkspaceIsMember(getWorkDir()) {
		return errors.New("the Owner's recovery key does not go to the Cloud server; open this copy with its passphrase")
	}
	if err := requireDriveAccess(); err != nil {
		return err
	}
	store, clean, err := restoreStore(cmd, options.keyFile)
	if err != nil {
		return err
	}
	defer clean()
	options.openedWithRecoveryKey = options.keyFile != ""
	result, err := restoreHomeFrom(cmd, homeRestorePlace{source: store, command: "backup target restore", name: "this store",
		filesOnly: "the copies in this store hold the data only, without the settings and keys of the server; no server can be built from them"}, options)
	if err != nil {
		return err
	}
	return writeCommandResult(cmd, cmd.CommandPath(), result)
}

// restoreHomeFrom shows what a place holds and, when the owner approved it,
// builds the home on this server.
func restoreHomeFrom(cmd *cobra.Command, place homeRestorePlace, options homeRestoreOptions) (homeRestoreResult, error) {
	ctx, result := commandContext(cmd), homeRestoreResult{State: homeRestoreFound}
	homes, err := place.source.Homes(ctx, kopiaImage())
	if err != nil {
		return result, fmt.Errorf("the copies in %s cannot be read: %w", place.name, err)
	}
	for _, home := range homes {
		result.Copies = append(result.Copies, homeRestoreCopy{ID: home.CopyID, At: home.CopiedAt, Restorable: !home.RecordedAt.IsZero()})
	}
	index, err := chooseHomeCopy(place, result.Copies, options.copyID)
	if err != nil {
		return result, err
	}
	home := homes[index]
	archive, err := place.source.Record(ctx, home, kopiaImage())
	if err != nil {
		return result, err
	}
	defer clear(archive)
	record, err := identity.ReadHomeRecord(archive)
	if err != nil {
		return result, err
	}
	defer record.Clear()
	var carried string
	if record.Spec, carried, err = carryGenerationTarget(record.Spec); err != nil {
		return result, err
	}
	root := getWorkDir()
	memberNode, err := admitCopyOnThisServer(root, record)
	if err != nil {
		return result, err
	}
	volumes, missing, err := homeRestoreVolumes(ctx, place, home, record.Manifest.BackupPolicy, record.Manifest.MemberCopy, memberNode)
	if err != nil {
		return result, err
	}
	if record.Manifest.MemberCopy && len(volumes) == 0 {
		return result, errors.New("this copy does not hold the application data of this Cloud server")
	}
	result.describe(index, options.copyID == "", record.Manifest, volumes, missing)
	if carried != "" {
		result.Carried = []string{carried}
	}
	if options.preview {
		return result, nil
	}
	result.State, result.Copies = homeRestoreRestored, nil
	err = withLifecycleMutation(root, place.command, func() error {
		if record.Manifest.MemberCopy {
			if err := restoreMemberVolumes(ctx, root, place.source, home, volumes, cmd.ErrOrStderr()); err != nil {
				return err
			}
			result.NextSteps = []string{"stackkit generate", "stackkit apply"}
			return nil
		}
		return restoreHome(ctx, root, place.source, home, record, volumes, options, &result, cmd.ErrOrStderr())
	})
	return result, err
}

// carryGenerationTarget moves the setup file of a copy that still names the
// `compose` target, which no release applies any more, to `opentofu`. It
// changes that one word; containers, volumes and data stay the same. A Modern
// Homelab keeps its file: the link of its two servers is bound to it.
func carryGenerationTarget(spec []byte) ([]byte, string, error) {
	var document struct {
		Kit struct {
			Slug string `yaml:"slug"`
		} `yaml:"kit"`
		Generation struct {
			Target yaml.Node `yaml:"target"`
		} `yaml:"generation"`
	}
	if err := yaml.Unmarshal(spec, &document); err != nil {
		// Another shape than this release writes; `stackkit generate` judges it.
		return spec, "", nil
	}
	const from, to = "compose", "opentofu"
	target := document.Generation.Target
	if target.Value != from || document.Kit.Slug == "modern-homelab" {
		return spec, "", nil
	}
	lines := bytes.SplitAfter(spec, []byte("\n"))
	if target.Line < 1 || target.Line > len(lines) {
		return nil, "", errors.New("the generation target in the setup file of this copy cannot be located")
	}
	// The position counts characters, not bytes.
	line := []rune(string(lines[target.Line-1]))
	start := target.Column - 1
	if target.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0 {
		start++
	}
	if start < 0 || start+len(from) > len(line) || string(line[start:start+len(from)]) != from {
		return nil, "", errors.New("the generation target in the setup file of this copy cannot be located")
	}
	lines[target.Line-1] = []byte(string(line[:start]) + to + string(line[start+len(from):]))
	return bytes.Join(lines, nil), "generation.target: " + from + " -> " + to + " (this release no longer applies " + from + "; containers, volumes and data stay the same)", nil
}

// chooseHomeCopy returns the index of the copy named with --copy, or of the
// newest one that holds a whole home.
func chooseHomeCopy(place homeRestorePlace, copies []homeRestoreCopy, copyID string) (int, error) {
	index := slices.IndexFunc(copies, func(c homeRestoreCopy) bool {
		return c.ID == copyID || copyID == "" && c.Restorable
	})
	switch {
	case len(copies) == 0:
		return index, fmt.Errorf("%s holds no copy", place.name)
	case index < 0 && copyID != "":
		return index, fmt.Errorf("%s does not hold the copy named with --copy", place.name)
	case copyID != "" && !copies[index].Restorable:
		return index, errors.New("the copy named with --copy holds the data only, without the settings and keys of the server; --preview without --copy shows a whole home when there is one")
	case index < 0:
		return index, errors.New(place.filesOnly)
	}
	return index, nil
}

// admitCopyOnThisServer refuses a copy that belongs to another kind of server
// or, on a Cloud member, to another homelab. It returns the node of the member,
// which is empty at home.
func admitCopyOnThisServer(root string, record *identity.HomeRecordContents) (string, error) {
	memberHere := architectureV2WorkspaceIsMember(root)
	switch {
	case memberHere && !record.Manifest.MemberCopy:
		return "", errors.New("this copy is of a Home, and a Cloud server does not restore it")
	case !memberHere && record.Manifest.MemberCopy:
		return "", errors.New("this copy is of a Cloud server, and only that Cloud server restores it")
	case !memberHere:
		return "", nil
	}
	if err := refuseOtherMemberHomelab(root, record.Plan); err != nil {
		return "", err
	}
	custody, err := fleetmember.LoadCustody(root)
	if err != nil {
		return "", errors.New(otherHomelabRefusal)
	}
	return custody.Binding.NodeRef, nil
}

// describe says what the chosen copy brings back and what it does not.
func (r *homeRestoreResult) describe(index int, newestWanted bool, manifest identity.HomeRecordManifest, volumes []homeRestoreVolume, missing []homeRestoreMissing) {
	r.Copy, r.Missing = r.Copies[index], missing
	r.Copy.StackKitsVersion = manifest.StackKitsVersion
	if manifest.MemberCopy {
		r.DoesNotHold = append([]string(nil), manifest.DoesNotHold...)
	} else {
		r.DeliverAgain = manifest.WalletItems
	}
	if index != 0 && newestWanted {
		newest := r.Copies[0].At.Local().Format("2006-01-02 15:04")
		r.Missing = append(r.Missing, homeRestoreMissing{App: "everything after this copy", Reason: "the newer copy of " + newest + " holds the data only, so the home comes back as it was in the older one"})
	}
	for _, volume := range volumes {
		r.add(volume)
	}
}

// restoreStore reads the access to the store from standard input. Without a
// passphrase the owner's recovery key opens the key of the lost server.
func restoreStore(cmd *cobra.Command, keyFile string) (hostdrive.OffsiteStore, func(), error) {
	raw, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), (32<<10)+1))
	defer backupcustody.Clear(raw)
	if err != nil || len(raw) > 32<<10 {
		return hostdrive.OffsiteStore{}, nil, errors.New("backup target input exceeds its bounded JSON contract")
	}
	input, err := decodeBackupTargetMaterial(raw)
	material := input.S3TargetMaterial
	if err == nil {
		material, err = backupcustody.CanonicalS3Target(material)
	}
	if err != nil {
		return hostdrive.OffsiteStore{}, nil, err
	}
	// Opening a copy sealed with this server's own key needs Home to open the
	// sealed repository key and seal the passphrase to this member. That step
	// is larger than the restore itself: the member already pins a delivering
	// authority for its store, and an envelope from Home is not signed by that
	// authority, so hostcustody would refuse it. Refuse before anything is read
	// from the store.
	if len(material.Passphrase) == 0 && architectureV2WorkspaceIsMember(getWorkDir()) {
		return hostdrive.OffsiteStore{}, nil, errors.New("this Cloud server cannot open a copy sealed with its own key; on Home run 'stackkit backup target open-key' and pass that passphrase here. Nothing was changed")
	}
	if material.Included != nil {
		return hostdrive.OffsiteStore{}, nil, errors.New("the access of a running server to its included store restores no other server; ask the provider for a read access")
	}
	if (len(material.Passphrase) == 0) != (keyFile != "") {
		return hostdrive.OffsiteStore{}, nil, errors.New("give either the passphrase of the copies or, with an empty passphrase, the owner's recovery key with --key-file")
	}
	if keyFile != "" {
		if material.Passphrase, err = openStoredRepositoryKey(cmd, material, keyFile); err != nil {
			return hostdrive.OffsiteStore{}, nil, err
		}
	}
	return hostdrive.OffsiteStore{
		Endpoint: material.Endpoint, Bucket: material.Bucket, Prefix: material.Prefix, Region: material.Region,
		AccessKeyID: material.AccessKeyID, SecretAccessKey: material.SecretAccessKey, Passphrase: material.Passphrase,
	}, func() { backupcustody.Clear(material.Passphrase) }, nil
}

func openStoredRepositoryKey(cmd *cobra.Command, material backupcustody.S3TargetMaterial, keyFile string) ([]byte, error) {
	secret, err := readRecoverySecret(cmd, keyFile, "")
	if err != nil {
		return nil, err
	}
	recovery, err := parseRecoveryIdentity(secret)
	if err != nil {
		return nil, err
	}
	sealed, err := backupcustody.GetTargetObject(commandContext(cmd), material, repositoryKeyObject, 64<<10)
	if errors.Is(err, backupcustody.ErrMissing) {
		return nil, errors.New("no key lies next to these copies, so a recovery key cannot open them; they need the passphrase the server or its provider kept")
	}
	if err != nil {
		return nil, err
	}
	return hostdrive.OpenSealedKey(sealed, recovery)
}

var homeRestoreVolumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)

// homeRestoreVolumes finds the folder of every volume the lost server backed up
// and names what the copy does not hold.
func homeRestoreVolumes(ctx context.Context, place homeRestorePlace, home hostdrive.StoredHome, rawPolicy json.RawMessage, memberCopy bool, memberNode string) ([]homeRestoreVolume, []homeRestoreMissing, error) {
	// The policy of another release is read by field: only its names count.
	var document localbackuppolicy.Document
	if err := json.Unmarshal(rawPolicy, &document); err != nil || len(document.Policy.Source.ManagedVolumeNames) == 0 {
		return nil, nil, errors.New("this copy does not say which volumes the server had")
	}
	source := document.Policy.Source
	if memberCopy {
		if err := admitMemberCopyVolumes(source, memberNode); err != nil {
			return nil, nil, err
		}
	}
	var volumes []homeRestoreVolume
	var missing []homeRestoreMissing
	var libraries map[string]hostdrive.StoredFolder
	separate := separatePhotoLibraries(document.Policy)
	if len(separate) != 0 {
		var err error
		if libraries, err = place.source.Photos(ctx, home, kopiaImage()); err != nil {
			return nil, nil, fmt.Errorf("the photos in %s cannot be read: %w", place.name, err)
		}
	}
	// Photos a server keeps on a drive are in their own copy, while the snapshot
	// holds only the empty volume.
	for _, volume := range photoVolumes(document.Policy) {
		if !volume.inSnapshot || !home.Empty(source.ContainerPath+"/"+volume.Volume+"/_data") {
			continue
		}
		if own, err := place.source.Photos(ctx, home, kopiaImage()); err == nil && own[volume.Volume].Source != "" {
			separate, libraries = append(separate, volume.Library), own
		}
	}
	for _, name := range homeRestoreVolumeNames(source, memberCopy) {
		if !homeRestoreVolumeName.MatchString(name) {
			return nil, nil, errors.New("this copy names a volume no server has")
		}
		volume, persistent := describeHomeRestoreVolume(source, name, memberCopy, memberNode)
		var found bool
		if slices.ContainsFunc(separate, func(l hostdrive.Library) bool { return l.Volume == name }) {
			volume.folder, found = libraries[name]
		} else {
			volume.folder, found = home.Folder(source.ContainerPath + "/" + name + "/_data")
		}
		switch {
		case found && memberCopy && (volume.app == homeRestoreCore || !persistent):
			// A Cloud member's copy restores application data only.
		case found:
			volumes = append(volumes, volume)
		case volume.photos:
			missing = append(missing, homeRestoreMissing{App: volume.app, Reason: "the photos are not in " + place.name})
		case persistent:
			missing = append(missing, homeRestoreMissing{App: volume.app, Reason: "the volume " + volume.logicalName + " was not part of the backup"})
		}
	}
	if !memberCopy && !slices.ContainsFunc(volumes, homeRestoreVolume.accounts) {
		return nil, nil, errors.New("this copy does not hold the accounts of the home; nobody could sign in to a server built from it")
	}
	sortPhotosLast(volumes)
	return volumes, missing, nil
}

func homeRestoreVolumeNames(source localbackuppolicy.Source, memberCopy bool) []string {
	names := slices.Clone(source.ManagedVolumeNames)
	if memberCopy {
		// A Cloud member's copy restores only the managed names, each of which
		// admitMemberCopyVolumes has checked.
		return names
	}
	for _, volume := range source.ApplicationVolumes {
		if !slices.Contains(names, volume.VolumeName) {
			names = append(names, volume.VolumeName)
		}
	}
	return names
}

// describeHomeRestoreVolume says which application a volume belongs to and
// whether its data had to be in the backup.
func describeHomeRestoreVolume(source localbackuppolicy.Source, name string, memberCopy bool, memberNode string) (volume homeRestoreVolume, persistent bool) {
	volume = homeRestoreVolume{app: homeRestoreCore, name: name}
	volume.project, volume.logicalName, _ = strings.Cut(name, "_")
	index := slices.IndexFunc(source.ApplicationVolumes, func(v localbackuppolicy.ApplicationVolume) bool { return v.VolumeName == name })
	if index < 0 {
		return volume, true
	}
	application := source.ApplicationVolumes[index]
	volume.app, volume.project, volume.logicalName = application.WorkloadRef, application.ComposeProject, application.LogicalName
	if memberCopy {
		volume.project = localbackuppolicy.ApplicationComposeProjectName(application.WorkloadRef, memberNode)
	}
	volume.photos = application.BackupDataClass == "photos"
	return volume, application.Class == "persistent"
}

// sortPhotosLast puts the photos at the end, because they can take hours.
func sortPhotosLast(volumes []homeRestoreVolume) {
	slices.SortStableFunc(volumes, func(a, b homeRestoreVolume) int {
		if a.photos == b.photos {
			return 0
		}
		if b.photos {
			return -1
		}
		return 1
	})
}

// admitMemberCopyVolumes admits a member volume only when its name is the one
// this release derives for that workload on this server, and it is not a core
// project. Every managed name must be one of those volumes. The copy's own
// compose project is not trusted.
func admitMemberCopyVolumes(source localbackuppolicy.Source, node string) error {
	const refusal = "this copy names a volume this Cloud server does not have"
	if node == "" {
		return errors.New(refusal)
	}
	admitted := map[string]struct{}{}
	for _, volume := range source.ApplicationVolumes {
		if volume.Class != "persistent" || !volume.Backup {
			continue
		}
		if volume.WorkloadRef == "" || volume.LogicalName == "" {
			return errors.New(refusal)
		}
		project := localbackuppolicy.ApplicationComposeProjectName(volume.WorkloadRef, node)
		if project == "" || slices.Contains(docker.CanonicalComposeProjects, project) {
			return errors.New(refusal)
		}
		name := project + "_" + volume.LogicalName
		if volume.VolumeName != name || !homeRestoreVolumeName.MatchString(name) {
			return errors.New(refusal)
		}
		if _, seen := admitted[name]; seen {
			return errors.New(refusal)
		}
		admitted[name] = struct{}{}
	}
	if len(admitted) == 0 {
		return errors.New(refusal)
	}
	for _, name := range source.ManagedVolumeNames {
		if _, ok := admitted[name]; !ok {
			return errors.New(refusal)
		}
	}
	return nil
}

func (r *homeRestoreResult) add(volume homeRestoreVolume) {
	items := &r.Data
	if volume.photos {
		items = &r.Photos
	}
	for i := range *items {
		if item := &(*items)[i]; item.App == volume.app {
			item.Bytes += volume.folder.Bytes
			if volume.folder.At.Before(item.At) {
				item.At = volume.folder.At
			}
			return
		}
	}
	*items = append(*items, homeRestoreItem{App: volume.app, At: volume.folder.At, Bytes: volume.folder.Bytes})
}

// restoreMemberVolumes fills fresh Docker volumes with the applications of a
// Cloud member. The workspace already holds the join, so nothing of the copy's
// accounts, settings or keys is installed.
func restoreMemberVolumes(ctx context.Context, root string, source hostdrive.HomeSource, home hostdrive.StoredHome, volumes []homeRestoreVolume, log io.Writer) error {
	if _, err := recoveryDocker(ctx, "volume", "ls", "-q"); err != nil {
		return fmt.Errorf("the restore needs a running Docker on this server; install Docker and run it again: %w", err)
	}
	names := make([]string, 0, len(volumes))
	for _, volume := range volumes {
		names = append(names, volume.name)
	}
	claimed, err := identity.PrepareMemberVolumeRestore(root, home.CopyID, names, time.Now(), func(name string) error {
		return requireFreshRecoveryVolume(ctx, identity.RecoverySetVolume{DockerVolume: name})
	})
	if err != nil {
		return err
	}
	for _, volume := range volumes {
		folder, err := homeRestoreFolder(ctx, volume, slices.Contains(claimed, volume.name), false)
		if err != nil {
			return err
		}
		if err := source.RestoreFolder(ctx, volume.folder, folder, kopiaImage(), log); err != nil {
			return fmt.Errorf("the restore did not finish; run the same command again: %w", err)
		}
	}
	return identity.CompleteMemberVolumeRestore(root)
}

func restoreHome(ctx context.Context, root string, source hostdrive.HomeSource, home hostdrive.StoredHome, record *identity.HomeRecordContents, volumes []homeRestoreVolume, options homeRestoreOptions, result *homeRestoreResult, log io.Writer) error {
	if _, err := recoveryDocker(ctx, "volume", "ls", "-q"); err != nil {
		return fmt.Errorf("the restore needs a running Docker on this server; install Docker and run it again: %w", err)
	}
	// Asked before anything changes: the home cannot start without it.
	address, err := siteaddress.DiscoverSiteAddress()
	if err != nil {
		return fmt.Errorf("this server has no address in its network yet; connect it and run the command again, nothing was changed: %w", err)
	}
	names := make([]string, 0, len(volumes))
	for _, volume := range volumes {
		names = append(names, volume.name)
	}
	resumed, err := identity.BeginHomeRestore(root, home.CopyID, names, time.Now(), func(name string) error {
		return requireFreshRecoveryVolume(ctx, identity.RecoverySetVolume{DockerVolume: name})
	})
	if err != nil {
		return err
	}
	if err := fillHome(ctx, root, source, home, record, volumes, resumed, address, options, result, log); err != nil {
		return fmt.Errorf("the restore did not finish; run the same command again: %w", err)
	}
	return nil
}

func fillHome(ctx context.Context, root string, source hostdrive.HomeSource, home hostdrive.StoredHome, record *identity.HomeRecordContents, volumes []homeRestoreVolume, resumed string, address netip.Addr, options homeRestoreOptions, result *homeRestoreResult, log io.Writer) error {
	accounts := ""
	for _, volume := range volumes {
		// Photos already written by an interrupted restore of the same copy stay;
		// everything else is small and must be exactly one copy.
		keep := volume.photos && resumed == home.CopyID
		folder, err := homeRestoreFolder(ctx, volume, resumed != "" && !keep, keep)
		if err != nil {
			return err
		}
		if err := source.RestoreFolder(ctx, volume.folder, folder, kopiaImage(), log); err != nil {
			return err
		}
		if volume.accounts() {
			accounts = folder
		}
	}
	if err := record.InstallFiles(root); err != nil {
		return err
	}
	if _, err := localevidence.LoadOwnerCustody(root); err != nil {
		return fmt.Errorf("the copy does not hold the Owner key of the home: %w", err)
	}
	// The names of the home still answer with the address of the lost server.
	// The certificate authority of the home asks the same resolver before it
	// issues a certificate, so none would be issued here.
	if _, _, err := localevidence.RebindBasementLANAddress(root, address); err != nil && !errors.Is(err, localevidence.ErrBasementRuntimeCustodyMissing) {
		return fmt.Errorf("move the names of the home to the address of this server: %w", err)
	}
	if !options.nothingRemoved {
		binding, err := localevidence.LoadOwnerRuntimeBinding(root)
		if err != nil {
			return fmt.Errorf("read the restored Owner account: %w", err)
		}
		if result.PeopleSuspended, err = pocketidruntime.SuspendRestoredAccounts(ctx, accounts, binding.PocketIDSubject); err != nil {
			return err
		}
	}
	var err error
	if result.DevicesEnded, err = identity.EndRestoredAccess(root, options.nothingRemoved, options.openedWithRecoveryKey, time.Now()); err != nil {
		return fmt.Errorf("end the restored devices: %w", err)
	}
	if err := record.Finish(root, time.Now()); err != nil {
		return err
	}
	result.NextSteps = []string{"stackkit generate", "stackkit apply"}
	if result.DevicesEnded != 0 {
		result.NextSteps = append(result.NextSteps, "connect your devices again with your passkey in the Homelab Hub")
	}
	for _, person := range result.PeopleSuspended {
		result.NextSteps = append(result.NextSteps, "stackkit user activate "+person+" --owner-approve, if this person still belongs to the household")
	}
	return nil
}

// accounts is the volume of the sign-in with everybody's account and passkeys.
func (v homeRestoreVolume) accounts() bool {
	return v.app == homeRestoreCore && v.logicalName == identity.RecoveryVolumePocketID
}

// homeRestoreFolder returns the folder of the volume to fill. A volume an
// interrupted restore left behind is replaced, or kept to continue in it. Any
// other one still has to be fresh.
func homeRestoreFolder(ctx context.Context, volume homeRestoreVolume, replace, keep bool) (string, error) {
	info, exists, err := recoveryVolume(ctx, volume.name)
	if err != nil {
		return "", err
	}
	if exists && !keep && !replace {
		if err := requireFreshRecoveryVolume(ctx, identity.RecoverySetVolume{DockerVolume: volume.name}); err != nil {
			return "", err
		}
	}
	if exists && keep {
		if err := requireUnusedRecoveryVolume(ctx, info, volume.name); err != nil {
			return "", err
		}
		return info.Mountpoint, nil
	}
	if exists && replace {
		// Docker refuses to remove a volume a container uses.
		if _, err := recoveryDocker(ctx, "volume", "rm", volume.name); err != nil {
			return "", fmt.Errorf("the volume %s of the interrupted restore is in use: %w", volume.name, err)
		}
		exists = false
	}
	if !exists {
		if _, err := recoveryDocker(ctx, "volume", "create", "--label", "com.docker.compose.project="+volume.project,
			"--label", "com.docker.compose.volume="+volume.logicalName, volume.name); err != nil {
			return "", err
		}
		if info, err = docker.NewLocalClient().InspectVolume(ctx, volume.name); err != nil {
			return "", err
		}
	}
	return info.Mountpoint, nil
}
