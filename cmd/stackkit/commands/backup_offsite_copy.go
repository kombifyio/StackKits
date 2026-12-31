package commands

// The off-site copy of a backup run. The Apply executor binds the S3 target and
// proves it once (nativehost cloud offsite backup); this keeps that repository
// current on every on-demand `backup run`, which is what Homelab dispatches
// daily for a paying customer. The local snapshot is already anchored when any
// of this starts, so nothing here can fail or lose it.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

const (
	offsiteCopySucceeded = "succeeded"
	offsiteCopyFailed    = "failed"

	offsiteWritersStopped = "writers-stopped"
	offsiteLive           = "live"

	// With the lock wait and the local snapshot these stay below the hour
	// Homelab gives a dispatched run.
	offsiteSetupTimeout = 2 * time.Minute
	// The live upload moves the bulk while applications run. Kopia reuses what
	// an interrupted upload already stored, so a large first copy converges
	// over several runs.
	offsiteUploadTimeout = 15 * time.Minute
	// Inside the stop window only the delta since the live upload moves; this
	// bounds the extra downtime.
	offsiteWindowUploadTimeout = 2 * time.Minute
	offsiteWindowTimeout       = 10 * time.Minute
	offsiteMaintenanceTimeout  = 5 * time.Minute

	offsiteStatePath  = ".stackkit/runtime/offsite-copy.json"
	offsiteWindowPath = ".stackkit/runtime/offsite-copy-window.json"
)

// offsiteCopyOutcome states the off-site half of one backup run separately from
// the local snapshot.
type offsiteCopyOutcome struct {
	Usage *hostdrive.OffsiteUsage `json:"usage,omitempty"`
	State string                  `json:"state"`
	Time  time.Time               `json:"time"`
	// Consistency of the newest off-site snapshot this run produced: "live"
	// was read while applications were writing and does not count as success.
	Consistency string `json:"consistency,omitempty"`
	SnapshotID  string `json:"snapshotId,omitempty"`
	Reason      string `json:"reason,omitempty"`
	// ReasonCode is set for a failure the provider of the store can end.
	ReasonCode string `json:"reasonCode,omitempty"`
	// Bucket and StoreID name the attached store this outcome speaks of. StoreID
	// changes when a store was emptied and filled again.
	Bucket  string `json:"bucket,omitempty"`
	StoreID string `json:"storeId,omitempty"`
	// Warning names a retention maintenance failure after a good copy.
	Warning string `json:"warning,omitempty"`
	// Bytes, RecoveryKey and Photos are known for an attached store only.
	Bytes int64 `json:"bytes,omitempty"`
	// RecoveryKey is set when the copies are encrypted with this server's own
	// key: without the Owner's recovery key nobody can open them after a loss.
	RecoveryKey string `json:"recoveryKey,omitempty"`
	// HomeRecordAt is when the settings and keys of this server were stored
	// next to the data. Without them the data of a home opens on no other
	// server. On a Cloud member it is when the copy recorded what it leaves out.
	HomeRecordAt time.Time `json:"homeRecordAt,omitzero"`
	// DoesNotHold names what a Cloud member's copy leaves out. A home's copy
	// leaves this empty.
	DoesNotHold []string              `json:"doesNotHold,omitempty"`
	Photos      []offsitePhotoOutcome `json:"photos,omitempty"`
}

// backupRunResult adds to the snapshot its off-site copy and, on a home that is
// backed up from its last signed Apply, what that backup leaves open.
type backupRunResult struct {
	backuplifecycle.SnapshotAnchor
	Offsite *offsiteCopyOutcome    `json:"offsite,omitempty"`
	Warning *retainedBackupWarning `json:"warning,omitempty"`
	// ChangeReturn is the interrupted change this run settled first.
	ChangeReturn *backupChangeReturn `json:"changeReturn,omitempty"`
}

type offsiteCopyError struct {
	anchor       backuplifecycle.SnapshotAnchor
	outcome      offsiteCopyOutcome
	changeReturn *backupChangeReturn
}

func (e *offsiteCopyError) Error() string {
	return fmt.Sprintf("local backup succeeded (snapshot anchor %s), but the off-site copy failed: %s", e.anchor.ID, e.outcome.Reason)
}

func (e *offsiteCopyError) ActionableError() actionableerror.Contract {
	if e.outcome.ReasonCode == offsiteStoreOtherKey {
		return offsiteOtherKeyError(e.Error())
	}
	return actionableerror.New("stackkit_command_failed", "backup_offsite_copy_failed", e.Error(), []string{
		"Check the off-site target with `stackkit backup target status`, then run `stackkit backup run` again with the same operation ID; it keeps the local snapshot and copies off site again.",
		"If the reason is that a part of this server was saved again after that backup, run `stackkit backup run` without an operation ID instead: only a new backup can be copied then.",
	}, true)
}

// offsiteStoreOtherKey tells the provider of the store that the owner's key
// needs a new, empty one. The local backup of the run succeeded.
const offsiteStoreOtherKey = "backup_offsite_store_other_key"

func offsiteOtherKeyError(message string) actionableerror.Contract {
	return actionableerror.New("stackkit_command_failed", offsiteStoreOtherKey, message, []string{
		"Nothing in the store was changed. Keep it, with the recovery key of the time, as long as you need its copies.",
		"Attach a new, empty store with `stackkit backup target import`.",
	}, false)
}

func (e *offsiteCopyError) ActionableStatus() string { return "failed" }

func (e *offsiteCopyError) result() any {
	return struct {
		actionableerror.Contract
		backuplifecycle.SnapshotAnchor
		Offsite      offsiteCopyOutcome  `json:"offsite"`
		ChangeReturn *backupChangeReturn `json:"changeReturn,omitempty"`
	}{e.ActionableError(), e.anchor, e.outcome, e.changeReturn}
}

type offsiteCopyRecord struct {
	OperationID string             `json:"operationId"`
	BindingHash string             `json:"bindingHash"`
	Outcome     offsiteCopyOutcome `json:"outcome"`
}

// offsiteWindowRecord exists only while the off-site copy holds writers stopped.
type offsiteWindowRecord struct {
	OperationID string                             `json:"operationId"`
	ApplyResult string                             `json:"applyResultHash"`
	Journal     backuplifecycle.SnapshotQuiescence `json:"journal"`
}

// boundOffsiteTarget reports the binding hash of the off-site target the
// applied Plan binds to this node, or "" when there is none.
func boundOffsiteTarget(current nativeV2BackupAuthority) (string, error) {
	if current.Retained != nil && slices.Contains(current.Retained.apply.OffsiteTargetSites, current.Retained.owner.Binding.SiteRef) {
		// The target's custody is bound to the plan it was approved for. A copy
		// that cannot run is reported, never left out.
		return "", errors.New("the stored StackSpec no longer verifies, so the off-site target cannot be opened; the copy continues after the next Apply")
	}
	if current.AppliedAuthority == nil || current.Policy.Source.CoreModuleRef != localbackuppolicy.CloudCoreModuleRef {
		return "", nil
	}
	owner := current.AppliedAuthority.Owner.Binding
	hash := ""
	for _, binding := range current.Plan.ApplyRequirements().BackupTargetBindings {
		if binding.SiteRef != owner.SiteRef || len(binding.TargetNodeRefs) != 1 || binding.TargetNodeRefs[0] != owner.NodeRef {
			continue
		}
		if hash != "" {
			return "", errors.New("backup target authority is ambiguous")
		}
		hash = binding.BindingHash
	}
	return hash, nil
}

// copyBackupOffsite returns nil on a server without a bound off-site target.
func copyBackupOffsite(ctx context.Context, current nativeV2BackupAuthority, operationID string, interrupted error) *offsiteCopyOutcome {
	bindingHash, err := boundOffsiteTarget(current)
	if err == nil && bindingHash == "" {
		if included, ok := nativehost.IncludedOffsite(ctx); ok {
			return copyIncludedHome(ctx, current, operationID, included)
		}
		return nil
	}
	failed := func(reason string) *offsiteCopyOutcome {
		return &offsiteCopyOutcome{State: offsiteCopyFailed, Time: time.Now().UTC(), Reason: reason}
	}
	if err != nil {
		return failed(err.Error())
	}
	if interrupted != nil {
		return failed("applications stopped by an earlier off-site copy have not resumed")
	}
	// A redelivered run whose copy already succeeded must not stop writers again.
	var previous offsiteCopyRecord
	if readOffsiteFile(current.WorkspaceRoot, offsiteStatePath, &previous) == nil && previous.OperationID == operationID &&
		previous.BindingHash == bindingHash && previous.Outcome.State == offsiteCopySucceeded {
		return &previous.Outcome
	}
	outcome := runOffsiteCopy(ctx, current)
	outcome.Time = time.Now().UTC()
	if err := writeOffsiteFile(current.WorkspaceRoot, offsiteStatePath, offsiteCopyRecord{OperationID: operationID, BindingHash: bindingHash, Outcome: outcome}); err != nil && outcome.Warning == "" {
		outcome.Warning = "the off-site result was not recorded; a retry copies again"
	}
	return &outcome
}

func runOffsiteCopy(ctx context.Context, current nativeV2BackupAuthority) (outcome offsiteCopyOutcome) {
	outcome.State = offsiteCopyFailed
	fail := func(step string, err error) offsiteCopyOutcome {
		outcome.Reason = offsiteFailureReason(step, err)
		return outcome
	}
	authority, root, _, err := inspectBackupTargetAuthority(ctx)
	if err != nil {
		return fail("off-site target authority does not verify", nil)
	}
	material, err := backupcustody.LoadS3Target(root, authority)
	if err != nil {
		return fail("off-site target custody does not verify", nil)
	}
	defer backupcustody.Clear(material.Passphrase)
	target := hostdrive.OffsiteTarget{BackupTargetRef: authority.Binding.BackupTargetRef, CustodyAttestationRef: authority.Binding.CustodyAttestationRef, Prefix: material.Prefix}
	check := func() error {
		var err error
		outcome.Usage, err = nativehost.CheckCloudOffsite(ctx, target, current.Policy)
		return err
	}
	if err := check(); err != nil {
		return pausedCopy(outcome, err)
	}
	if m, ok := nativehost.IncludedOffsite(ctx); ok {
		defer func() { outcome = settleIncludedCopy(ctx, m, target, outcome) }()
	}
	bindings, err := nativeBackupApplicationBindings(ctx, current)
	if err != nil {
		return fail("application backup sources do not verify", nil)
	}
	engine, err := backupexec.NewDockerV2OffsiteEngineForPolicyWithApplicationBindings(current.Policy, bindings)
	if err != nil {
		return fail("off-site backup engine is unavailable", nil)
	}
	settler, err := backupexec.NewDockerV2SnapshotSettlerWithApplicationBindings(current.Policy.SourceProjection(), bindings)
	if err != nil {
		return fail("off-site backup engine is unavailable", nil)
	}
	sources, err := current.Policy.SnapshotSources()
	if err != nil {
		return fail("backup source policy does not verify", nil)
	}
	source := current.Policy.Source.ContainerPath
	excludes := current.Policy.SourceProjection().ExcludePaths

	setup, cancelSetup := context.WithTimeout(ctx, offsiteSetupTimeout)
	defer cancelSetup()
	if _, err := engine.ConnectS3Repository(setup, backupexec.S3Repository{
		Endpoint: material.Endpoint, Bucket: material.Bucket, Prefix: material.Prefix, Region: material.Region,
		AccessKeyID: material.AccessKeyID, SecretAccessKey: material.SecretAccessKey,
	}, material.Passphrase); err != nil {
		return fail("off-site repository connection failed", err)
	}
	// Own applications extend the source after the Apply that set the policy.
	if status, err := engine.SourcePolicy(setup, source, excludes, material.Passphrase); err != nil || !status.Exact {
		if err := engine.ConfigureSourcePolicy(setup, source, excludes, material.Passphrase); err != nil {
			return fail("off-site source policy did not configure", err)
		}
	}

	operation, err := newOffsiteOperationID()
	if err != nil {
		return fail("off-site operation ID could not be generated", nil)
	}
	// Every attempt has its own operation ID: an unfinished earlier set must
	// never be mistaken for this one.
	snapshot := func(parent context.Context, phase string, limit time.Duration) (backupexec.Snapshot, error) {
		bounded, cancel := context.WithTimeout(parent, limit)
		defer cancel()
		taken, err := engine.CreateSnapshot(bounded, backupexec.SnapshotRequest{
			Source: source, Description: "StackKits off-site copy (" + phase + ")",
			OperationID: operation + "-" + phase, Sources: sources,
		}, material.Passphrase)
		if err == nil {
			return taken, nil
		}
		if errors.Is(bounded.Err(), context.DeadlineExceeded) {
			err = offsiteBoundError(limit)
		}
		// Killing the docker CLI does not stop Kopia inside the container.
		settleCtx, cancelSettle := context.WithTimeout(context.WithoutCancel(parent), backupexec.QuickOperationTimeout)
		defer cancelSettle()
		if settleErr := settler(settleCtx); settleErr != nil {
			outcome.Warning = "the Kopia service did not settle after the unfinished upload"
		}
		return backupexec.Snapshot{}, err
	}

	live, err := snapshot(ctx, offsiteLive, offsiteUploadTimeout)
	if err != nil {
		return fail("off-site upload failed", err)
	}
	outcome.Consistency, outcome.SnapshotID = offsiteLive, live.ID
	// The live delta can fill the allowance. Never stop applications just to
	// discover that no more data can be admitted.
	if err := check(); err != nil {
		return pausedCopy(outcome, err)
	}

	runtime, err := newNativeV2BackupRuntime(current)
	if err != nil {
		return fail("applications could not be stopped for a consistent copy", nil)
	}
	window, cancelWindow := context.WithTimeout(ctx, offsiteWindowTimeout)
	defer cancelWindow()
	var uploadErr error
	windowErr := withGameServersHeld(window, current.WorkspaceRoot, false, func() error {
		return runtime.WhileWritersStopped(window, operation, offsiteWindowJournal(current, operation), func(stopped context.Context) error {
			taken, err := snapshot(stopped, offsiteWritersStopped, offsiteWindowUploadTimeout)
			if err != nil {
				uploadErr = err
				return err
			}
			outcome.Consistency, outcome.SnapshotID = offsiteWritersStopped, taken.ID
			return nil
		})
	})
	if windowErr != nil {
		var pending offsiteWindowRecord
		switch {
		case readOffsiteFile(current.WorkspaceRoot, offsiteWindowPath, &pending) == nil:
			return fail("applications did not resume after the off-site copy; the next backup run retries", nil)
		case uploadErr != nil:
			return fail("only a live copy is off site, the consistent one failed", uploadErr)
		default:
			return fail("only a live copy is off site, applications could not be stopped for a consistent one", nil)
		}
	}
	outcome.State = offsiteCopySucceeded

	// Kopia expires snapshots by the source policy as it creates them; only
	// maintenance frees their storage. A failure here does not undo the copy.
	maintenance, cancelMaintenance := context.WithTimeout(ctx, offsiteMaintenanceTimeout)
	defer cancelMaintenance()
	if _, err := engine.MaintenanceRunFull(maintenance, material.Passphrase); err != nil {
		outcome.Warning = offsiteFailureReason("off-site retention maintenance did not run", err)
		if errors.Is(maintenance.Err(), context.DeadlineExceeded) {
			settleCtx, cancelSettle := context.WithTimeout(context.WithoutCancel(ctx), backupexec.QuickOperationTimeout)
			defer cancelSettle()
			_ = settler(settleCtx)
		}
	}
	return outcome
}

// offsiteBoundError is an upload this file stopped at its own time bound.
type offsiteBoundError time.Duration

func (e offsiteBoundError) Error() string {
	return fmt.Sprintf("upload did not finish within %s; a later run continues it", time.Duration(e))
}

// offsiteFailureReason keeps a fixed step message and appends only Kopia's
// redacted diagnostic or this file's own bounded-upload message.
func offsiteFailureReason(step string, err error) string {
	if err == nil {
		return step
	}
	var bound offsiteBoundError
	if errors.As(err, &bound) {
		return step + ": " + bound.Error()
	}
	detail, ok := backupexec.SafeDiagnostic(err)
	if !ok {
		return step
	}
	const limit = 400
	if runes := []rune(detail); len(runes) > limit {
		detail = string(runes[:limit]) + "..."
	}
	return step + ": " + detail
}

func newOffsiteOperationID() (string, error) {
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return "offsite-" + hex.EncodeToString(random), nil
}

func offsiteWindowJournal(current nativeV2BackupAuthority, operation string) func(backuplifecycle.SnapshotQuiescence) error {
	return func(journal backuplifecycle.SnapshotQuiescence) error {
		if journal.Phase == "restored" {
			err := os.Remove(filepath.Join(current.WorkspaceRoot, filepath.FromSlash(offsiteWindowPath)))
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		return writeOffsiteFile(current.WorkspaceRoot, offsiteWindowPath, offsiteWindowRecord{
			OperationID: operation, ApplyResult: current.Lineage.ApplyResultHash, Journal: journal,
		})
	}
}

// resumeOffsiteWindow starts the writers a killed off-site copy left stopped.
func resumeOffsiteWindow(current nativeV2BackupAuthority) error {
	var pending offsiteWindowRecord
	if err := readOffsiteFile(current.WorkspaceRoot, offsiteWindowPath, &pending); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	persist := offsiteWindowJournal(current, pending.OperationID)
	// A later Apply recreated and started the containers this journal names.
	if pending.ApplyResult != current.Lineage.ApplyResultHash {
		return persist(backuplifecycle.SnapshotQuiescence{Phase: "restored"})
	}
	runtime, err := newNativeV2BackupRuntime(current)
	if err != nil {
		return err
	}
	return runtime.ResumeWriters(pending.OperationID, pending.Journal, persist)
}

func readOffsiteFile(workspace, path string, value any) error {
	raw, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(path))) // #nosec G304 -- Fixed path inside the workspace.
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, value)
}

func writeOffsiteFile(workspace, path string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	target := filepath.Join(workspace, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(target), ".offsite-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temporary.Name()) }()
	_, writeErr := temporary.Write(raw)
	if err := errors.Join(writeErr, temporary.Sync(), temporary.Close()); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), target)
}

// A pause belongs to the remote copy only. The caller has already anchored
// the local snapshot; only a succeeded copy suppresses a retry.
func pausedCopy(outcome offsiteCopyOutcome, err error) offsiteCopyOutcome {
	outcome.State, outcome.ReasonCode = "unverified", "remote_copy_usage_unavailable"
	reason := hostdrive.ErrOffsiteUnverified
	switch {
	case errors.Is(err, hostdrive.ErrOffsiteLimit):
		outcome.State, outcome.ReasonCode = "paused", "remote_copy_cap_exceeded"
		reason = hostdrive.ErrOffsiteLimit
	case errors.Is(err, hostdrive.ErrOffsiteNotIncluded):
		outcome.State, outcome.ReasonCode = "paused", "remote_copy_not_included"
		reason = hostdrive.ErrOffsiteNotIncluded
	}
	outcome.Reason = reason.Error() + ". Local backups continue. The next eligible run retries automatically. A second local disk needs no upgrade."
	return outcome
}

func settleIncludedCopy(ctx context.Context, m hostdrive.IncludedOffsite, target hostdrive.OffsiteTarget, outcome offsiteCopyOutcome) offsiteCopyOutcome {
	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_, usage, err := m.Check(settle, target)
	outcome.Usage = usage
	if outcome.State == offsiteCopyFailed && outcome.ReasonCode != offsiteStoreOtherKey {
		if err != nil {
			return pausedCopy(outcome, err)
		}
		outcome.State, outcome.ReasonCode = "paused", "remote_copy_failed"
		outcome.Reason += ". Local backups continue. The next eligible run retries automatically."
	}
	return outcome
}

// copyIncludedHome reuses the already attached store and the node's key.
// The scoped authority must stay with this process, never an unrestricted
// background command. An own store with another binding is never replaced.
func copyIncludedHome(ctx context.Context, current nativeV2BackupAuthority, operationID string, m hostdrive.IncludedOffsite) *offsiteCopyOutcome {
	workspace := current.WorkspaceRoot
	outcome := offsiteCopyOutcome{Time: time.Now().UTC()}
	err := hostdrive.WithOffsiteCopy(workspace, func() error {
		attached, err := backupcustody.LoadAttachedS3Target(workspace)
		if err != nil {
			return hostdrive.ErrOffsiteUnverified
		}
		defer backupcustody.Clear(attached.Material.Passphrase)
		target := hostdrive.OffsiteTarget{BackupTargetRef: attached.BackupTargetRef, CustodyAttestationRef: attached.CustodyAttestationRef, Prefix: attached.Material.Prefix}
		if m.Target != target {
			return hostdrive.ErrOffsiteUnverified
		}
		var previous offsiteCopyRecord
		if readOffsiteFile(workspace, offsiteStatePath, &previous) == nil && previous.BindingHash == attached.Digest() && previous.OperationID == operationID && previous.Outcome.State == offsiteCopySucceeded {
			outcome = *withOffsitePhotos(current, attached, previous.Outcome, false)
			return nil
		}
		run, cancel := context.WithTimeout(ctx, offsiteUploadTimeout)
		defer cancel()
		terms, usage, err := m.Check(run, target)
		outcome.Usage = usage
		if err == nil {
			outcome, err = copyIncludedSources(run, current, attached, terms)
			outcome = settleIncludedCopy(ctx, m, target, outcome)
		}
		if err != nil {
			outcome = pausedCopy(outcome, err)
		}
		record := offsiteCopyRecord{OperationID: operationID, BindingHash: attached.Digest(), Outcome: outcome}
		if err := writeOffsiteFile(workspace, offsiteStatePath, record); err != nil {
			outcome.Warning = "the off-site result was not recorded; a retry copies again"
		}
		if outcome.StoreID != "" {
			outcome = *withOffsitePhotos(current, attached, outcome, false)
		}
		return nil
	})
	if err != nil {
		outcome = pausedCopy(outcome, err)
	}
	return &outcome
}

func copyIncludedSources(ctx context.Context, current nativeV2BackupAuthority, attached backupcustody.AttachedS3Target, terms hostdrive.OffsiteTerms) (offsiteCopyOutcome, error) {
	outcome := offsiteCopyOutcome{Time: time.Now().UTC()}
	keep := attached.Policy.Retention
	if terms.Photos != attached.Policy.Photos || terms.Daily != keep.KeepDaily || terms.Weekly != keep.KeepWeekly ||
		terms.Monthly != keep.KeepMonthly || terms.Yearly != keep.KeepYearly {
		return outcome, hostdrive.ErrOffsiteUnverified
	}
	if !localbackuppolicy.IsCloudCore(current.Policy.Source.CoreModuleRef) && len(attached.Material.Passphrase) != 0 && !attached.OwnerKey {
		return outcome, hostdrive.ErrOffsiteUnverified
	}
	sources, err := current.Policy.SnapshotSources()
	if err != nil || len(sources) == 0 {
		return outcome, hostdrive.ErrOffsiteUnverified
	}
	var paths []string
	for _, source := range sources {
		if nativehost.IncludedSource(current.Policy, source, terms.Photos) {
			paths = append(paths, source.Path)
		}
	}
	if len(paths) == 0 {
		return outcome, hostdrive.ErrOffsiteUnverified
	}
	ctx = hostdrive.WithIncludedSources(ctx, paths)
	outcome = copyToAttachedTarget(ctx, backupCmd, current, attached)
	outcome.Bucket = attached.Material.Bucket
	if outcome.State != offsiteCopySucceeded {
		return outcome, nil
	}
	if libraries := separatePhotoLibrariesOf(current.WorkspaceRoot, current.Policy); terms.Photos && len(libraries) != 0 {
		for _, library := range libraries {
			if !nativehost.IncludedSource(current.Policy, localbackuppolicy.SnapshotSource{VolumeName: library.Volume, DataClass: "photos"}, true) {
				return outcome, hostdrive.ErrOffsiteUnverified
			}
		}
		store, clean, err := attachedStore(current.WorkspaceRoot, attached)
		if err != nil {
			return outcome, hostdrive.ErrOffsiteUnverified
		}
		defer clean()
		if err := hostdrive.CopyLibrariesOffsite(ctx, current.WorkspaceRoot, store, outcome.StoreID, libraries, kopiaImage(), backupCmd.ErrOrStderr()); err != nil {
			outcome.State, outcome.Reason = offsiteCopyFailed, "the photo copy did not finish"
		}
	}
	if outcome.State == offsiteCopySucceeded {
		if err := forgetFormerStoreKey(current.WorkspaceRoot, attached); err != nil {
			outcome.Warning = "the former store's key record remains on this server"
		}
	}
	return outcome, nil
}
