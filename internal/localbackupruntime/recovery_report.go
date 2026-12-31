package localbackupruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

const (
	recoveryReceiptsAPI = "stackkit.recovery-receipts/v1"

	// RestoreTestMaxAge is how long a tested restore counts as proof.
	RestoreTestMaxAge = 45 * 24 * time.Hour

	// A backup needs time after its slot, and a separate copy starts after it.
	snapshotAllowance = time.Hour
	copyAllowance     = 6 * time.Hour

	IndependenceConfirmed = "confirmed"
	IndependenceSameDisk  = "same-disk"
	IndependenceUnknown   = "unknown"

	// KeyOwnerOnly copies open with the owner's recovery key and nothing else.
	KeyOwnerOnly = "owner-only"
	// KeyWithTarget copies open with the key that came with the store, so whoever
	// runs that store may be able to open them.
	KeyWithTarget = "delivered-with-target"
	// KeyServer copies open with the key on this server.
	KeyServer = "this-server"

	classConfiguration = "configuration"
	classCredentials   = "service-credentials"
	classApplications  = "apps-and-databases"
	classFiles         = "files"
	classPhotos        = "photos"
	classVideos        = "videos"
	classOwnerMedia    = "owner-media"

	kindVolume     = "volume"
	kindLibrary    = "photo-library"
	kindHomeRecord = "home-record"
	kindOwnerMedia = "owner-media"
	kindOwnerKey   = "owner-recovery-key"

	homeRecordName = "settings-and-keys"
)

var recoveryClasses = []string{classConfiguration, classCredentials, classApplications, classFiles, classPhotos, classVideos, classOwnerMedia}

func recoveryClass(dataClass string) string {
	switch dataClass {
	case "config", "platform-state", "serverless-config":
		return classConfiguration
	case "secret-material":
		return classCredentials
	case "database", "telemetry-timeseries":
		return classApplications
	case "user-content", "documents":
		return classFiles
	case "photos":
		return classPhotos
	default:
		return classVideos // large-media, the only class left
	}
}

// RecoveryScope is the verified authority whose recovery points are reported.
type RecoveryScope struct {
	Policy       localbackuppolicy.Policy
	OwnerRef     string
	AuthorityRef string
	Lineage      backuplifecycle.AuthorityLineage
	// Offsite is the copy at another place, when one is attached.
	Offsite *OffsiteRecord
	// LeftOut are applications this backup skips, because their last change did
	// not finish.
	LeftOut []string
}

// OffsiteRecord is what the caller knows about the copy at another place.
type OffsiteRecord struct {
	State        string
	SnapshotAt   time.Time
	HomeRecordAt time.Time
	KeyAuthority string
	// KeyMissing: the key for the copy is not stored next to it.
	KeyMissing bool
	// Remote is false when the store may run in the same home or on this server.
	Remote bool
	Photos []OffsitePhotos
}

type OffsitePhotos struct {
	App, Component, State string
	CompletedAt           time.Time
}

// RecoveryReceipts says for each kind of data what a restore brings back. A kind
// is judged by its own sources only: nothing here is inferred from another one.
type RecoveryReceipts struct {
	APIVersion string    `json:"apiVersion"`
	ObservedAt time.Time `json:"observedAt"`
	// Issues: points-unreadable, history-incomplete, drive-unreadable or
	// data-classes-not-declared.
	Issues []string `json:"issues,omitempty"`
	// Checkpoint speaks of the newest snapshot across all applications.
	Checkpoint CheckpointReceipt `json:"checkpoint"`
	OwnerKey   OwnerKeyState     `json:"ownerKey"`
	// UnfinishedTests are restore tests that ended without a result.
	UnfinishedTests int            `json:"unfinishedTests,omitempty"`
	Classes         []ClassReceipt `json:"classes"`
}

type CheckpointReceipt struct {
	// State: consistent, partial or none.
	State      string     `json:"state"`
	AnchorID   string     `json:"anchorId,omitempty"`
	RecordedAt *time.Time `json:"recordedAt,omitempty"`
	Reasons    []string   `json:"reasons,omitempty"`
}

type ClassReceipt struct {
	Class string `json:"class"`
	// Coverage: included, partial, waiting (selected, but without any backup yet),
	// excluded, not-present or unknown.
	Coverage     string                       `json:"coverage"`
	Sources      []SourceReceipt              `json:"sources,omitempty"`
	LatestBackup BackupReceipt                `json:"latestBackup"`
	LastTested   TestReceipt                  `json:"lastTested"`
	Retention    *localbackuppolicy.Retention `json:"retention,omitempty"`
	// Points are the recovery points in this server's repository. Copies at other
	// places are listed below and never counted here.
	Points       *RetainedPoints      `json:"points,omitempty"`
	Destinations []DestinationReceipt `json:"destinations,omitempty"`
	HostLoss     HostLossReceipt      `json:"hostLoss"`
}

type SourceReceipt struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	App  string `json:"app,omitempty"`
	// Coverage: snapshot, separate-copy or excluded.
	Coverage       string     `json:"coverage"`
	Reason         string     `json:"reason,omitempty"`
	ExcludedPaths  []string   `json:"excludedPaths,omitempty"`
	LatestBackupAt *time.Time `json:"latestBackupAt,omitempty"`

	fingerprint  string
	folder       string
	component    string
	destinations []DestinationReceipt
}

// BackupReceipt is the newest backup every included source of the class has: the
// oldest of the newest ones.
type BackupReceipt struct {
	// State: current, overdue, missing, unscheduled, clock-skew, not-applicable.
	State      string     `json:"state"`
	At         *time.Time `json:"at,omitempty"`
	AgeSeconds *int64     `json:"ageSeconds,omitempty"`
	DueBy      *time.Time `json:"dueBy,omitempty"`
}

type TestReceipt struct {
	// State: verified, partial, expired, source-changed, never, not-applicable.
	State      string     `json:"state"`
	AnchorID   string     `json:"anchorId,omitempty"`
	PointAt    *time.Time `json:"pointAt,omitempty"`
	VerifiedAt *time.Time `json:"verifiedAt,omitempty"`
	ExpiresAt  *time.Time `json:"expiresAt,omitempty"`
	// Untested are sources that no restore test of this server reads.
	Untested []string `json:"untested,omitempty"`
	Retry    string   `json:"retry,omitempty"`
}

type DestinationReceipt struct {
	// Place: this-server, drive or off-site.
	Place   string   `json:"place"`
	Sources []string `json:"sources"`
	// State: current, overdue, failed, running, missing or unscheduled. A failed
	// or running copy leaves the earlier one in BackupAt.
	State string `json:"state"`
	// BackupAt is the backup the place holds.
	BackupAt *time.Time `json:"backupAt,omitempty"`
	// Independence says whether other hardware than the data's own holds it.
	Independence string `json:"independence"`
	KeyAuthority string `json:"keyAuthority"`
	// Gaps are the reasons why this place alone does not replace the server.
	Gaps []string `json:"gaps,omitempty"`
}

type HostLossReceipt struct {
	Protected bool     `json:"protected"`
	Reasons   []string `json:"reasons,omitempty"`
}

type recoveryReport struct {
	scope    RecoveryScope
	source   localbackuppolicy.Source
	now      time.Time
	interval time.Duration // zero without a schedule
	runs     []recordedRun
	retained retainedSnapshots
	tests    []recordedTest
	key      OwnerKeyState
	keySince time.Time
	drive    *hostdrive.Selection
}

type recordedTest struct {
	anchorID   string
	pointAt    time.Time
	verifiedAt time.Time
	volumes    map[string]string // volume to fingerprint
}

// RecoveryReceipts reads what is recorded and what the repository holds. It
// changes nothing, and a part that cannot be read becomes an issue instead of a
// claim.
func (r *Runtime) RecoveryReceipts(ctx context.Context, scope RecoveryScope) (RecoveryReceipts, error) {
	if err := r.ready(ctx); err != nil {
		return RecoveryReceipts{}, err
	}
	if err := r.validateAuthority(scope.OwnerRef, scope.AuthorityRef, scope.Lineage); err != nil {
		return RecoveryReceipts{}, err
	}
	now := time.Now().UTC()
	report := recoveryReport{scope: scope, source: scope.Policy.SourceProjection(), now: now, key: readOwnerKeyState(r.workspaceRoot, now)}
	if status, err := identity.LoadRecoveryStatus(r.workspaceRoot); err == nil {
		report.keySince = status.ConfiguredAt
	}
	if report.keySince.IsZero() && report.key.VerifiedAt != nil {
		report.keySince = *report.key.VerifiedAt // a joined server uses the key of the home
	}
	if scope.Policy.Schedule != nil {
		seconds, err := scope.Policy.Schedule.MaximumTriggerIntervalSeconds()
		if err != nil {
			return RecoveryReceipts{}, err
		}
		report.interval = time.Duration(seconds) * time.Second
	}
	result := RecoveryReceipts{APIVersion: recoveryReceiptsAPI, ObservedAt: now, OwnerKey: report.key}
	var err error
	if report.retained, err = r.listRetained(ctx, scope); err != nil {
		if ctx.Err() != nil {
			return RecoveryReceipts{}, ctx.Err()
		}
		result.Issues = append(result.Issues, "points-unreadable")
	}
	if !report.readEvidence(ctx, r.workspaceRoot, r.repositoryID()) {
		result.Issues = append(result.Issues, "history-incomplete")
	}
	if open, err := backuplifecycle.OpenRestoreDrills(r.workspaceRoot); err == nil {
		result.UnfinishedTests = len(open)
	} else {
		result.Issues = append(result.Issues, "history-incomplete")
	}
	switch selection, err := hostdrive.LoadSelection(r.workspaceRoot); {
	case err == nil:
		report.drive = &selection
	case !errors.Is(err, hostdrive.ErrNotSelected):
		result.Issues = append(result.Issues, "drive-unreadable")
	}
	sources, declared := report.sources(r.workspaceRoot)
	if !declared {
		result.Issues = append(result.Issues, "data-classes-not-declared")
	}
	result.Issues = slices.Compact(result.Issues)
	result.Checkpoint = report.checkpoint(sources, declared)
	for _, class := range recoveryClasses {
		result.Classes = append(result.Classes, report.class(class, sources[class], declared))
	}
	return result, nil
}

// readEvidence loads the finished backups and tested restores of this owner and
// repository, newest first. It reports false when a receipt cannot be read.
func (p *recoveryReport) readEvidence(ctx context.Context, workspace, repositoryID string) bool {
	complete := true
	anchors, err := evidenceIDs(workspace, backuplifecycle.SnapshotAnchorEvidenceRef)
	complete = complete && err == nil
	for _, id := range anchors {
		anchor, err := backuplifecycle.LoadSnapshotAnchor(workspace, id)
		if err != nil || ctx.Err() != nil {
			complete = false
			continue
		}
		if len(anchor.Workloads) != 0 || anchor.OwnerRef != p.scope.OwnerRef || anchor.AuthorityRef != p.scope.AuthorityRef || anchor.Repository.RepositoryID != repositoryID {
			continue
		}
		run := recordedRun{anchor: anchor, volumes: map[string]localbackuppolicy.SnapshotSource{}, tags: map[string]string{}}
		members, err := anchor.Policy.SnapshotSources()
		if err != nil {
			complete = false
			continue
		}
		tags := backupexec.SnapshotOperationIDs(anchor.OperationID, members)
		held, err := heldSources(anchor)
		if err != nil {
			// Its classes were never declared, so it proves none of them.
			continue
		}
		for index, member := range held {
			run.volumes[member.VolumeName], run.tags[member.VolumeName] = member, tags[0]
			if len(members) != 0 {
				run.tags[member.VolumeName] = tags[index]
			}
		}
		p.runs = append(p.runs, run)
	}
	slices.SortFunc(p.runs, func(a, b recordedRun) int { return b.anchor.Snapshot.CreatedAt.Compare(a.anchor.Snapshot.CreatedAt) })

	results, err := evidenceIDs(workspace, backuplifecycle.RestoreResultEvidenceRef)
	complete = complete && err == nil
	for _, id := range results {
		restored, err := backuplifecycle.LoadRestoreResult(workspace, id)
		if err != nil || ctx.Err() != nil {
			complete = false
			continue
		}
		if restored.OwnerRef != p.scope.OwnerRef || restored.AuthorityRef != p.scope.AuthorityRef || restored.Receipt.RepositoryID != repositoryID || !restored.Receipt.RepositoryContentVerified {
			continue
		}
		anchor, err := backuplifecycle.LoadSnapshotAnchor(workspace, restored.SnapshotAnchorID)
		if err != nil {
			complete = false
			continue
		}
		held, err := heldSources(anchor)
		if err != nil {
			continue
		}
		test := recordedTest{anchorID: anchor.ID, pointAt: anchor.Snapshot.CreatedAt, verifiedAt: restored.Verification.VerifiedAt, volumes: map[string]string{}}
		for _, member := range held {
			test.volumes[member.VolumeName] = sourceFingerprint(anchor.Policy, member)
		}
		p.tests = append(p.tests, test)
	}
	slices.SortFunc(p.tests, func(a, b recordedTest) int { return b.verifiedAt.Compare(a.verifiedAt) })
	return complete
}

// evidenceIDs lists the receipts beside the canonical path of one of them.
func evidenceIDs(workspace string, reference func(string) (string, error)) ([]string, error) {
	sample, err := reference("sha256:" + strings.Repeat("0", 64))
	if err != nil {
		return nil, err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer func() { _ = transaction.Close() }()
	folder := path.Dir(sample)
	if exists, _, err := transaction.Exists(folder); err != nil || !exists {
		return nil, err
	}
	entries, err := transaction.Walk(folder)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		id := "sha256:" + strings.TrimSuffix(path.Base(entry.Path), ".json")
		if canonical, err := reference(id); err == nil && canonical == entry.Path {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// heldSources names the volumes a snapshot holds. A snapshot of the whole volume
// root holds every declared volume that its policy does not exclude.
func heldSources(anchor backuplifecycle.SnapshotAnchor) ([]localbackuppolicy.SnapshotSource, error) {
	if len(anchor.Workloads) != 0 {
		return anchor.Policy.ApplicationSnapshotSources(anchor.Workloads)
	}
	sources, err := anchor.Policy.SnapshotSources()
	if err != nil || len(sources) != 0 {
		return sources, err
	}
	sources, err = anchor.Policy.ClassifiedSnapshotSources()
	if err != nil {
		return nil, err
	}
	excludes := anchor.Policy.SourceProjection().ExcludePaths
	return slices.DeleteFunc(sources, func(source localbackuppolicy.SnapshotSource) bool { return wholeExcluded(source.Path, excludes) }), nil
}

func wholeExcluded(folder string, excludes []string) bool {
	return slices.ContainsFunc(excludes, func(excluded string) bool {
		return folder == excluded || strings.HasPrefix(folder, excluded+"/")
	})
}

// sourceFingerprint changes when a restore test of the volume no longer speaks of
// what is backed up now: another place, other exclusions, other software.
func sourceFingerprint(policy localbackuppolicy.Policy, source localbackuppolicy.SnapshotSource) string {
	projection := policy.SourceProjection()
	record := struct {
		Source  localbackuppolicy.SnapshotSource
		Core    string
		Volume  *localbackuppolicy.ApplicationVolume
		Image   string
		Service *localbackuppolicy.MarketplaceService
	}{Source: source, Core: projection.CoreModuleRef}
	for _, volume := range projection.ApplicationVolumes {
		if volume.VolumeName != source.VolumeName {
			continue
		}
		record.Volume = &volume
		for _, runtime := range projection.ApplicationRuntimes {
			for _, component := range runtime.Components {
				if runtime.WorkloadRef == volume.WorkloadRef && runtime.ComposeProject == volume.ComposeProject && component.ComponentRef == volume.ComponentRef {
					record.Image = component.ImageRef + "@" + component.ImageDigest
				}
			}
		}
	}
	for _, service := range projection.MarketplaceServices {
		if service.VolumeName == source.VolumeName {
			record.Service = &service
		}
	}
	raw, _ := json.Marshal(record) // plain strings and slices cannot fail
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// sourcePaths returns the host folders of the volumes a snapshot reads, or of the
// named ones.
func sourcePaths(policy localbackuppolicy.Policy, volumes []string) []string {
	source := policy.SourceProjection()
	if volumes == nil {
		volumes = source.ManagedVolumeNames
	}
	folders := make([]string, 0, len(volumes))
	for _, volume := range volumes {
		folders = append(folders, filepath.Join(source.HostPath, source.PhysicalVolumeName(volume), "_data"))
	}
	return folders
}

// ownerMediaApps are the applications that read a media library the owner brings
// along. The backup leaves that library alone until the owner selects it.
var ownerMediaApps = []string{"jellyfin", "emby", "navidrome", "audiobookshelf"}

// sources sorts everything this server knows into the seven classes.
func (p *recoveryReport) sources(workspace string) (map[string][]SourceReceipt, bool) {
	result := map[string][]SourceReceipt{}
	result[classCredentials] = append(result[classCredentials],
		p.homeRecord(),
		// The server never has this key; a copy that carried it would open itself.
		SourceReceipt{Name: kindOwnerKey, Kind: kindOwnerKey, Coverage: "excluded", Reason: "never-copied"})
	for _, runtime := range p.source.ApplicationRuntimes {
		for _, component := range runtime.Components {
			if slices.Contains(ownerMediaApps, component.ComponentRef) {
				result[classOwnerMedia] = append(result[classOwnerMedia], SourceReceipt{Name: component.ComponentRef + "-library", Kind: kindOwnerMedia, App: runtime.WorkloadRef, Coverage: "excluded", Reason: "not-selected"})
			}
		}
	}
	for _, app := range p.scope.LeftOut {
		result[classApplications] = append(result[classApplications], SourceReceipt{Name: app, Kind: kindVolume, App: app, Coverage: "excluded", Reason: "change-not-finished"})
	}
	declared, err := p.scope.Policy.ClassifiedSnapshotSources()
	if err != nil {
		return result, false
	}
	selected, err := p.scope.Policy.SnapshotSources()
	if err != nil {
		return result, false
	}
	copies := hostdrive.LoadLibraryCopies(workspace)
	for _, volume := range declared {
		item := SourceReceipt{Name: volume.VolumeName, Kind: kindVolume, Coverage: "snapshot", fingerprint: sourceFingerprint(p.scope.Policy, volume), folder: sourcePaths(p.scope.Policy, []string{volume.VolumeName})[0]}
		for _, excluded := range volume.ExcludePaths {
			item.ExcludedPaths = append(item.ExcludedPaths, strings.TrimPrefix(excluded, volume.Path+"/"))
		}
		for _, application := range p.source.ApplicationVolumes {
			if application.VolumeName == volume.VolumeName {
				item.App, item.component = application.WorkloadRef, application.ComponentRef
			}
		}
		inSnapshot := len(selected) == 0 || slices.ContainsFunc(selected, func(s localbackuppolicy.SnapshotSource) bool { return s.VolumeName == volume.VolumeName })
		class := recoveryClass(volume.DataClass)
		switch {
		case wholeExcluded(volume.Path, p.source.ExcludePaths):
			item.Coverage, item.Reason = "excluded", "excluded-by-policy"
		case inSnapshot:
			for _, run := range p.runs {
				if run.holds(volume.VolumeName, p.retained) {
					item.LatestBackupAt = &run.anchor.Snapshot.CreatedAt
					break
				}
			}
			item.destinations = p.snapshotDestinations(item)
		case volume.DataClass == "photos":
			item.Kind, item.Coverage = kindLibrary, "separate-copy"
			item.destinations = p.libraryDestinations(workspace, item, copies[volume.VolumeName])
			for _, destination := range item.destinations {
				item.LatestBackupAt = later(item.LatestBackupAt, destination.BackupAt)
			}
		default:
			item.Coverage, item.Reason = "excluded", "class-not-selected"
		}
		result[class] = append(result[class], item)
		if class == classPhotos {
			// Phones upload their films into the same library.
			result[classVideos] = append(result[classVideos], item)
		}
	}
	return result, true
}

func later(a, b *time.Time) *time.Time {
	if a == nil || b != nil && b.After(*a) {
		return b
	}
	return a
}

func (p *recoveryReport) homeRecord() SourceReceipt {
	item := SourceReceipt{Name: homeRecordName, Kind: kindHomeRecord, Coverage: "separate-copy"}
	if p.drive != nil {
		item.destinations = append(item.destinations, p.driveDestination(item.Name, p.driveCopy().HomeRecordAt, sourcePaths(p.scope.Policy, nil)))
	}
	if p.scope.Offsite != nil {
		item.destinations = append(item.destinations, p.offsiteDestination(item.Name, p.scope.Offsite.HomeRecordAt, p.scope.Offsite.State))
	}
	for _, destination := range item.destinations {
		item.LatestBackupAt = later(item.LatestBackupAt, destination.BackupAt)
	}
	if item.LatestBackupAt == nil {
		item.Reason = "no-copy-outside-this-server"
	}
	return item
}

func (p *recoveryReport) snapshotDestinations(item SourceReceipt) []DestinationReceipt {
	repository := filepath.Join(p.source.HostPath, p.source.ComposeProject()+"_kopia-repository", "_data")
	local := DestinationReceipt{Place: "this-server", Sources: []string{item.Name}, BackupAt: item.LatestBackupAt, KeyAuthority: KeyServer,
		Independence: diskMatch([]string{item.folder}, repository), Gaps: []string{"on-this-server"}}
	local.State = p.freshness(local.BackupAt, snapshotAllowance).State
	result := []DestinationReceipt{local}
	if p.drive != nil {
		result = append(result, p.driveDestination(item.Name, p.newestBefore(item.Name, p.driveCopyStart(), false), []string{item.folder}))
	}
	if p.scope.Offsite != nil {
		result = append(result, p.offsiteDestination(item.Name, p.newestBefore(item.Name, p.scope.Offsite.SnapshotAt, true), p.scope.Offsite.State))
	}
	return result
}

// driveCopy is the newest whole copy on the drive, empty before the first one.
func (p *recoveryReport) driveCopy() hostdrive.Copy {
	if p.drive.LastCopy == nil {
		return hostdrive.Copy{}
	}
	return *p.drive.LastCopy
}

// driveCopyStart bounds when the copy on the drive began: a backup that finished
// while it ran may be missing there.
func (p *recoveryReport) driveCopyStart() time.Time {
	last := p.driveCopy()
	if !last.HomeRecordAt.IsZero() && last.HomeRecordAt.Before(last.CompletedAt) {
		return last.HomeRecordAt
	}
	return last.CompletedAt
}

// newestBefore is the time of the newest backup of the volume that was finished at
// this moment, or that a copy names by a moment while it was taken.
func (p *recoveryReport) newestBefore(volume string, moment time.Time, whileTaken bool) time.Time {
	for _, run := range p.runs {
		known := run.anchor.Snapshot.CreatedAt
		if whileTaken && run.anchor.Quiescence != nil && run.anchor.Quiescence.CaptureStartedAt != nil {
			known = *run.anchor.Quiescence.CaptureStartedAt
		}
		if _, held := run.volumes[volume]; held && !known.After(moment) {
			return run.anchor.Snapshot.CreatedAt
		}
	}
	return time.Time{}
}

func (p *recoveryReport) driveDestination(source string, at time.Time, folders []string) DestinationReceipt {
	last := p.driveCopy()
	result := DestinationReceipt{Place: "drive", Sources: []string{source}, KeyAuthority: KeyOwnerOnly, Independence: driveMatch(folders, p.drive.UUID)}
	if last.CompletedAt.IsZero() {
		return p.settle(result, time.Time{}, failedWith(p.drive.LastError))
	}
	if !last.Recoverable {
		result.KeyAuthority = KeyServer
		result.Gaps = append(result.Gaps, "no-owner-key-on-the-copy")
	} else if last.SealedTo == "" || last.SealedTo != p.key.setupID {
		result.Gaps = append(result.Gaps, "sealed-to-another-key")
	}
	if last.HomeRecordAt.IsZero() {
		result.Gaps = append(result.Gaps, "settings-and-keys-missing")
	}
	return p.settle(result, at, failedWith(p.drive.LastError))
}

func (p *recoveryReport) offsiteDestination(source string, at time.Time, state string) DestinationReceipt {
	offsite := p.scope.Offsite
	result := DestinationReceipt{Place: "off-site", Sources: []string{source}, KeyAuthority: offsite.KeyAuthority, Independence: IndependenceUnknown}
	if offsite.Remote {
		result.Independence = IndependenceConfirmed
	}
	switch {
	case offsite.KeyAuthority != KeyOwnerOnly:
		result.Gaps = append(result.Gaps, "not-owner-only")
	case offsite.KeyMissing:
		result.Gaps = append(result.Gaps, "no-owner-key-on-the-copy")
	case p.keySince.IsZero() || !offsite.HomeRecordAt.IsZero() && offsite.HomeRecordAt.Before(p.keySince):
		result.Gaps = append(result.Gaps, "sealed-to-another-key")
	}
	if offsite.HomeRecordAt.IsZero() {
		result.Gaps = append(result.Gaps, "settings-and-keys-missing")
	}
	return p.settle(result, at, state)
}

func (p *recoveryReport) libraryDestinations(workspace string, item SourceReceipt, known hostdrive.LibraryCopy) []DestinationReceipt {
	var result []DestinationReceipt
	switch {
	case known.Place == hostdrive.PlaceServer:
		local := DestinationReceipt{Place: "this-server", Sources: []string{item.Name}, KeyAuthority: KeyServer, Independence: diskMatch([]string{item.folder}, workspace), Gaps: []string{"on-this-server"}}
		result = append(result, p.settle(local, known.CompletedAt, failedWith(known.LastError)))
	case known.Place == hostdrive.PlaceDrive && p.drive != nil && p.drive.UUID == known.DriveID:
		drive := p.driveDestination(item.Name, known.CompletedAt, []string{item.folder})
		if known.LastError != "" && drive.State == "current" {
			drive.State = "failed"
		}
		result = append(result, drive)
	case known.Place == hostdrive.PlaceDrive:
		lost := DestinationReceipt{Place: "drive", Sources: []string{item.Name}, KeyAuthority: KeyOwnerOnly, Independence: IndependenceUnknown, Gaps: []string{"drive-not-selected"}}
		result = append(result, p.settle(lost, known.CompletedAt, ""))
	}
	if p.scope.Offsite != nil {
		for _, photos := range p.scope.Offsite.Photos {
			if photos.App == item.App && photos.Component == item.component {
				result = append(result, p.offsiteDestination(item.Name, photos.CompletedAt, photos.State))
			}
		}
	}
	return result
}

// settle completes a copy outside the ordinary backup. What a failed run left
// behind is still a copy, so it keeps its time and counts until it is overdue.
func (p *recoveryReport) settle(destination DestinationReceipt, at time.Time, lastRun string) DestinationReceipt {
	unfinished := lastRun == "failed" || lastRun == "running"
	if at.IsZero() {
		destination.State = "missing"
		if unfinished {
			destination.State = lastRun
		}
	} else {
		destination.BackupAt = &at
		destination.State = p.freshness(&at, copyAllowance).State
	}
	if destination.State != "current" && destination.State != "unscheduled" {
		destination.Gaps = append(destination.Gaps, "copy-"+destination.State)
	}
	if unfinished {
		destination.State = lastRun
	}
	switch destination.Independence {
	case IndependenceSameDisk:
		destination.Gaps = append(destination.Gaps, "on-the-same-disk")
	case IndependenceUnknown:
		if destination.Place != "this-server" {
			destination.Gaps = append(destination.Gaps, "independence-unknown")
		}
	}
	if p.key.State != "verified" && destination.Place != "this-server" {
		destination.Gaps = append(destination.Gaps, "owner-key-"+p.key.State)
	}
	return destination
}

func failedWith(lastError string) string {
	if lastError != "" {
		return "failed"
	}
	return ""
}

func (p *recoveryReport) freshness(at *time.Time, allowance time.Duration) BackupReceipt {
	if at == nil || at.IsZero() {
		return BackupReceipt{State: "missing"}
	}
	age := int64(p.now.Sub(*at) / time.Second)
	receipt := BackupReceipt{State: "current", At: at, AgeSeconds: &age}
	if p.interval == 0 {
		receipt.State = "unscheduled"
	} else {
		due := at.Add(p.interval + allowance)
		receipt.DueBy = &due
		if p.now.After(due) {
			receipt.State = "overdue"
		}
	}
	if age < 0 {
		receipt.State, receipt.AgeSeconds = "clock-skew", nil
	}
	return receipt
}

func (p *recoveryReport) checkpoint(sources map[string][]SourceReceipt, declared bool) CheckpointReceipt {
	if len(p.runs) == 0 {
		return CheckpointReceipt{State: "none"}
	}
	newest := p.runs[0]
	at := newest.anchor.Snapshot.CreatedAt
	result := CheckpointReceipt{State: "consistent", AnchorID: newest.anchor.ID, RecordedAt: &at}
	add := func(reason string) {
		if !slices.Contains(result.Reasons, reason) {
			result.Reasons = append(result.Reasons, reason)
		}
		result.State = "partial"
	}
	if !declared {
		add("data-classes-not-declared")
	}
	if newest.anchor.Quiescence == nil || newest.anchor.Quiescence.CaptureStartedAt == nil {
		add("applications-kept-writing")
	}
	for _, class := range recoveryClasses {
		for _, item := range sources[class] {
			switch {
			case item.Kind == kindOwnerMedia || item.Kind == kindOwnerKey || item.Kind == kindHomeRecord:
				// None of them is written together with the applications' data.
			case item.Coverage == "separate-copy":
				add("photos-copied-separately")
			case item.Coverage == "excluded":
				add(item.Reason)
			case !newest.holds(item.Name, p.retained):
				add("newer-data-not-in-this-backup")
			}
		}
	}
	return result
}

func (p *recoveryReport) class(name string, sources []SourceReceipt, declared bool) ClassReceipt {
	result := ClassReceipt{Class: name, Sources: sources, LatestBackup: BackupReceipt{State: "not-applicable"}, LastTested: TestReceipt{State: "not-applicable"}}
	var included, snapshots []SourceReceipt
	excluded := false
	for _, item := range sources {
		switch {
		case item.Kind == kindOwnerKey: // meant to be left out
		case item.Coverage == "excluded":
			excluded = true
		default:
			included = append(included, item)
			if item.Coverage == "snapshot" {
				snapshots = append(snapshots, item)
			}
		}
	}
	switch {
	case !declared && name != classOwnerMedia:
		// Without declared classes nothing says what the snapshot holds of this one.
		result.Coverage = "unknown"
		result.HostLoss.Reasons = []string{"data-classes-not-declared"}
		return result
	case len(included) == 0 && excluded:
		result.Coverage = "excluded"
		result.HostLoss.Reasons = []string{"not-backed-up"}
		return result
	case len(included) == 0:
		result.Coverage = "not-present"
		return result
	}
	result.Coverage = "included"

	allowance := snapshotAllowance
	missing := false
	var oldest *time.Time
	for _, item := range included {
		if item.Coverage != "snapshot" {
			allowance = copyAllowance
		}
		if item.LatestBackupAt == nil {
			missing = true
		} else if oldest == nil || item.LatestBackupAt.Before(*oldest) {
			oldest = item.LatestBackupAt
		}
		for _, destination := range item.destinations {
			result.addDestination(destination)
		}
	}
	if result.LatestBackup = p.freshness(oldest, allowance); missing {
		result.LatestBackup.State = "missing"
	}
	switch {
	case oldest == nil:
		result.Coverage = "waiting"
	case excluded || missing:
		result.Coverage = "partial"
	}

	result.LastTested = p.lastTested(included, snapshots)
	if len(snapshots) != 0 {
		volumes := make([]string, 0, len(snapshots))
		for _, item := range snapshots {
			volumes = append(volumes, item.Name)
		}
		if p.retained != nil {
			points := countPoints(p.runs, volumes, p.retained)
			result.Points = &points
		}
		result.Retention = p.retention(snapshots)
	}
	result.HostLoss = hostLoss(included, excluded)
	return result
}

// retention is the promise for the class: the shortest one of its sources.
func (p *recoveryReport) retention(snapshots []SourceReceipt) *localbackuppolicy.Retention {
	declared, err := p.scope.Policy.ClassifiedSnapshotSources()
	if err != nil {
		return nil
	}
	var result *localbackuppolicy.Retention
	for _, volume := range declared {
		if !slices.ContainsFunc(snapshots, func(item SourceReceipt) bool { return item.Name == volume.VolumeName }) {
			continue
		}
		keep, err := p.scope.Policy.RetentionForDataClass(volume.DataClass)
		if err != nil {
			return nil
		}
		if result == nil {
			result = keep
			continue
		}
		result.KeepDaily, result.KeepWeekly = min(result.KeepDaily, keep.KeepDaily), min(result.KeepWeekly, keep.KeepWeekly)
		result.KeepMonthly, result.KeepYearly = min(result.KeepMonthly, keep.KeepMonthly), min(result.KeepYearly, keep.KeepYearly)
	}
	return result
}

func (c *ClassReceipt) addDestination(next DestinationReceipt) {
	for index := range c.Destinations {
		known := &c.Destinations[index]
		if known.Place == next.Place && known.State == next.State && known.Independence == next.Independence && known.KeyAuthority == next.KeyAuthority &&
			slices.Equal(known.Gaps, next.Gaps) && sameTime(known.BackupAt, next.BackupAt) {
			known.Sources = append(known.Sources, next.Sources...)
			return
		}
	}
	next.Sources = slices.Clone(next.Sources)
	c.Destinations = append(c.Destinations, next)
}

func sameTime(a, b *time.Time) bool {
	return a == nil && b == nil || a != nil && b != nil && a.Equal(*b)
}

// lastTested finds the newest restore test that read every volume of the class
// as it is backed up now. A test of other volumes never counts.
func (p *recoveryReport) lastTested(included, snapshots []SourceReceipt) TestReceipt {
	var untested []string
	for _, item := range included {
		if item.Coverage != "snapshot" {
			untested = append(untested, item.Name)
		}
	}
	result := TestReceipt{State: "never", Untested: untested}
	if len(snapshots) == 0 {
		return result
	}
	for _, run := range p.runs {
		if !slices.ContainsFunc(snapshots, func(item SourceReceipt) bool { return !run.holds(item.Name, p.retained) }) {
			result.Retry = "stackkit backup restore " + run.anchor.ID + " --owner-approve"
			break
		}
	}
	for _, test := range p.tests {
		matching, touched := true, false
		for _, item := range snapshots {
			fingerprint, read := test.volumes[item.Name]
			touched = touched || read
			matching = matching && read && fingerprint == item.fingerprint
		}
		if !touched || !matching && result.State != "never" {
			continue
		}
		expires := test.verifiedAt.Add(RestoreTestMaxAge)
		result.AnchorID, result.PointAt, result.VerifiedAt, result.ExpiresAt = test.anchorID, &test.pointAt, &test.verifiedAt, &expires
		switch {
		case !matching:
			result.State = "source-changed"
			continue // an older test may still fit what is backed up now
		case p.now.After(expires) || test.verifiedAt.After(p.now):
			result.State = "expired"
		case len(untested) != 0:
			result.State = "partial"
		default:
			result.State, result.Retry = "verified", ""
		}
		break
	}
	return result
}

// hostLoss is positive only when one other place for each source replaces it
// without this server.
func hostLoss(included []SourceReceipt, excluded bool) HostLossReceipt {
	result := HostLossReceipt{Protected: true}
	add := func(reasons ...string) {
		result.Protected = false
		for _, reason := range reasons {
			if !slices.Contains(result.Reasons, reason) {
				result.Reasons = append(result.Reasons, reason)
			}
		}
	}
	if excluded {
		add("not-all-data-backed-up")
	}
	for _, item := range included {
		if slices.ContainsFunc(item.destinations, func(d DestinationReceipt) bool { return len(d.Gaps) == 0 }) {
			continue
		}
		elsewhere := false
		for _, destination := range item.destinations {
			if destination.Place != "this-server" {
				elsewhere = true
				add(destination.Gaps...)
			}
		}
		if !elsewhere {
			add("no-copy-outside-this-server")
		}
	}
	return result
}
