package commands

// The off-site store attached to a running server. The operator who provides
// the store, such as Homelab for a paid plan, delivers its access sealed to
// the server's own recipient key together with how long copies stay there. It
// is no part of the StackSpec or the Plan: a missing or failing store never
// keeps a server from being set up, changed or backed up locally.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/hostcustody"
	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/includedcopy"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

const (
	// A running copy goes on after the command that started it has reported.
	offsiteCopyRunning = "running"
	offsitePhotosWait  = "waiting-for-first-copy"

	offsiteKeyConfigured = "configured"
	offsiteKeyMissing    = "missing"

	// A run reports a small copy right away. A larger one goes on without
	// holding up other operations of this server; 'backup status' tells how it
	// ended.
	attachedCopyWait       = 2 * time.Minute
	attachedCopyStartGrace = 30 * time.Second
	attachedCopyPoll       = 2 * time.Second

	repositoryKeyObject = "StackKitsRepositoryKey.age"

	// offsiteKeyLimit bounds the sealing at the confirmation of a recovery key.
	offsiteKeyLimit = 40 * time.Second
)

// otherKeyRefusal is an import the store does not allow.
type otherKeyRefusal struct{ error }

func (e otherKeyRefusal) Unwrap() error { return e.error }

func (e otherKeyRefusal) ActionableError() actionableerror.Contract {
	return offsiteOtherKeyError(e.Error())
}

func (e otherKeyRefusal) ActionableStatus() string { return "failed" }

// offsitePhotoOutcome is the last known copy of one photo library in the store.
type offsitePhotoOutcome struct {
	App       string    `json:"app"`
	Component string    `json:"component"`
	State     string    `json:"state"`
	Time      time.Time `json:"time,omitzero"`
	Bytes     int64     `json:"bytes,omitempty"`
	Reason    string    `json:"reason,omitempty"`
}

func attachBackupTarget(cmd *cobra.Command, material backupcustody.S3TargetMaterial, policy backupcustody.CopyPolicy, ownerKey, ownerChose bool) error {
	// Home and the Cloud member of a Modern Homelab each attach their own
	// store. Home signs with its Owner key; the member signs with its own.
	ctx := admitModernHomeBackup(commandContext(cmd))
	current, err := inspectHomeBackupAuthority(ctx, getWorkDir(), specFile)
	if err != nil {
		return err
	}
	if hash, err := boundOffsiteTarget(current); err != nil || hash != "" {
		return errors.Join(errors.New("the StackSpec of this server names its own off-site target; import that one without copyPolicy"), err)
	}
	var tried *storeQualification
	if ownerChose { // whoever seals a delivery tried the store
		store, err := qualifyOwnerStore(ctx, material, attachedStoreIs(current.WorkspaceRoot, material))
		if err != nil {
			return err
		}
		tried = &store
	}
	return withLifecycleMutation(current.WorkspaceRoot, "backup target import", func() error {
		if ownerKey {
			if err := requireConfirmedRecovery(current.WorkspaceRoot); err != nil {
				return err
			}
		}
		attached, err := backupcustody.AttachS3Target(current.WorkspaceRoot, material, policy, ownerKey)
		if errors.Is(err, backupcustody.ErrStoreUnderOtherKey) {
			return otherKeyRefusal{err}
		}
		if err != nil {
			return err
		}
		summary := attachedTargetSummary(attached)
		if tried != nil {
			summary["store"] = tried
			summary["places"] = backupPlaces(ctx, current.WorkspaceRoot, localRepositoryFolder(current.Policy))
		}
		return writeCommandResult(cmd, cmd.CommandPath(), summary)
	})
}

// requireConfirmedRecovery refuses copies only the owner can open while it is
// not proven that the owner can: the recovery key is set up, a set it opens is
// written, and the owner confirmed that the key is kept away from the server.
func requireConfirmedRecovery(workspace string) error {
	const operation = "backup target import with ownerKey"
	if err := identity.RequireRecoverySetWritten(workspace, operation); err != nil {
		return err
	}
	readiness, err := identity.LoadRecoverySetReadiness(workspace)
	if err == nil && !readiness.Acknowledged {
		err = fmt.Errorf("%s refused: %w (next: stackkit break-glass acknowledge --owner-approve)", operation, identity.ErrRecoveryNotAcknowledged)
	}
	return err
}

func writeAttachedTargetSummary(cmd *cobra.Command, attached backupcustody.AttachedS3Target) error {
	return writeCommandResult(cmd, cmd.CommandPath(), attachedTargetSummary(attached))
}

func attachedTargetSummary(attached backupcustody.AttachedS3Target) map[string]any {
	return map[string]any{
		"state": "custodied", "backupTargetRef": attached.BackupTargetRef, "custodyAttestationRef": attached.CustodyAttestationRef,
		"copyPolicy": attached.Policy, "ownerKey": attached.OwnerKey, "nextAction": "stackkit backup run",
	}
}

func newBackupTargetCopyCommand() *cobra.Command {
	var operationID string
	command := &cobra.Command{Use: "copy", Short: "Copy the newest local backup to the attached off-site store now", Args: cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		Long: `Copy the newest local backup to the off-site store attached with
'stackkit backup target import' and a copyPolicy.

The copied backup is already consistent, so no application is stopped. The
settings and keys of this server go along, encrypted with the same key, because
the data opens on no other server without them. Every 'stackkit backup run'
starts this copy by itself. An interrupted copy continues with the next run.`,
		Example: `  # Copy the newest backup now instead of after the next backup run
  stackkit backup target copy`,
		RunE: func(cmd *cobra.Command, _ []string) error { return runBackupTargetCopy(cmd, operationID) }}
	command.Flags().StringVar(&operationID, "operation-id", "", "Backup run this copy belongs to")
	return command
}

var errNoAttachedStore = errors.New("no off-site store is attached to this server")

func runBackupTargetCopy(cmd *cobra.Command, operationID string) error {
	if err := requireDriveAccess(); err != nil {
		return err
	}
	ctx, workspace := admitModernHomeBackup(commandContext(cmd)), getWorkDir()
	if _, err := backupcustody.LoadAttachedS3Target(workspace); errors.Is(err, backupcustody.ErrMissing) {
		return errNoAttachedStore
	}
	var outcome offsiteCopyOutcome
	err := hostdrive.WithOffsiteCopy(workspace, func() error {
		attached, err := backupcustody.LoadAttachedS3Target(workspace)
		if errors.Is(err, backupcustody.ErrMissing) {
			return errNoAttachedStore
		}
		if err != nil {
			return err
		}
		defer backupcustody.Clear(attached.Material.Passphrase)
		record := offsiteCopyRecord{OperationID: operationID, BindingHash: attached.Digest(), Outcome: offsiteCopyOutcome{State: offsiteCopyRunning, Time: time.Now().UTC()}}
		if err := writeOffsiteFile(workspace, offsiteStatePath, record); err != nil {
			return err
		}
		// Only now, because it can take over a minute: the backup run that started
		// this copy sees by the record that the copy has begun.
		current, err := inspectHomeBackupAuthority(ctx, workspace, specFile)
		if err != nil {
			record.Outcome = offsiteCopyOutcome{State: offsiteCopyFailed, Time: time.Now().UTC(), Reason: "the homelab on this server could not be read: " + err.Error()}
			return errors.Join(err, writeOffsiteFile(workspace, offsiteStatePath, record))
		}
		included, err := attached.Material.IncludedCopy(attached.BackupTargetRef, attached.CustodyAttestationRef)
		if err != nil {
			return err
		}
		if included != nil {
			// The store comes with a plan: from here on every write of this
			// process passes the plan's grant and the account's allowance.
			ctx = nativehost.WithIncludedOffsite(ctx, included.Offsite())
			record.Outcome = copyIncluded(ctx, cmd, current, attached)
		} else {
			record.Outcome = copyToAttachedTarget(ctx, cmd, current, attached)
		}
		record.Outcome.Bucket = attached.Material.Bucket
		outcome = record.Outcome
		if err := writeOffsiteFile(current.WorkspaceRoot, offsiteStatePath, record); err != nil {
			return err
		}
		var failure error
		switch outcome.State {
		case offsiteCopySucceeded:
		case offsiteCopyPaused, offsiteCopyUnverified:
			failure = fmt.Errorf("the off-site copy waits: %s", outcome.Reason)
		default:
			failure = fmt.Errorf("the off-site copy failed: %s", outcome.Reason)
		}
		// The photos do not wait for a problem beside the data.
		libraries := separatePhotoLibrariesOf(current.WorkspaceRoot, current.Policy)
		if outcome.SnapshotID == "" || !attached.Policy.Photos || len(libraries) == 0 {
			if failure == nil {
				failure = forgetFormerStoreKey(current.WorkspaceRoot, attached)
			}
			return failure
		}
		if included != nil && !includedLibraries(current.Policy, libraries) {
			return errors.Join(failure, hostdrive.ErrOffsiteUnverified)
		}
		store, clean, err := attachedStore(ctx, current.WorkspaceRoot, attached)
		if err != nil {
			return errors.Join(failure, err)
		}
		photosErr := hostdrive.CopyLibrariesOffsite(ctx, current.WorkspaceRoot, store, outcome.StoreID, libraries, kopiaImage(), cmd.ErrOrStderr())
		clean()
		if included != nil {
			// The data arrived whole. What the photos met is told beside it.
			record.Outcome = settleIncludedPhotos(ctx, cmd, current, attached, outcome)
			outcome = record.Outcome
			photosErr = errors.Join(photosErr, writeOffsiteFile(current.WorkspaceRoot, offsiteStatePath, record))
		}
		failure = errors.Join(failure, photosErr)
		if failure == nil {
			failure = forgetFormerStoreKey(current.WorkspaceRoot, attached)
		}
		return failure
	})
	if err != nil {
		return err
	}
	return writeCommandResult(cmd, cmd.CommandPath(), outcome)
}

// attachedStore resolves the key of the copies: the provider's, the one this
// server made for the owner alone, or this server's own when it holds neither.
// A store that comes with a plan is reached through its authority only; the
// caller's clean-up ends that access.
func attachedStore(ctx context.Context, workspace string, attached backupcustody.AttachedS3Target) (hostdrive.OffsiteStore, func(), error) {
	material, keep := attached.Material, attached.Policy.Retention
	passphrase, clean := material.Passphrase, func() {}
	if len(passphrase) == 0 {
		_, own, err := backupcustody.Load(workspace)
		if err != nil {
			return hostdrive.OffsiteStore{}, clean, err
		}
		passphrase, clean = own, func() { backupcustody.Clear(own) }
	}
	store := hostdrive.OffsiteStore{
		Endpoint: material.Endpoint, Bucket: material.Bucket, Prefix: material.Prefix, Region: material.Region,
		AccessKeyID: material.AccessKeyID, SecretAccessKey: material.SecretAccessKey, Passphrase: passphrase,
		Keep: hostdrive.OffsiteKeep{Daily: keep.KeepDaily, Weekly: keep.KeepWeekly, Monthly: keep.KeepMonthly, Yearly: keep.KeepYearly},
	}
	if material.Included == nil {
		return store, clean, nil
	}
	bound, _ := nativehost.IncludedOffsite(ctx)
	included := includedcopy.From(bound)
	var err error
	if included == nil {
		if included, err = material.IncludedCopy(attached.BackupTargetRef, attached.CustodyAttestationRef); err != nil {
			clean()
			return hostdrive.OffsiteStore{}, func() {}, err
		}
	}
	mediator, err := included.Serve(material.Bucket)
	if err != nil {
		clean()
		return hostdrive.OffsiteStore{}, func() {}, err
	}
	key := clean
	return mediator.Store(store), func() { mediator.Close(); key() }, nil
}

func copyToAttachedTarget(ctx context.Context, cmd *cobra.Command, current nativeV2BackupAuthority, attached backupcustody.AttachedS3Target) offsiteCopyOutcome {
	outcome := offsiteCopyOutcome{State: offsiteCopyFailed, Time: time.Now().UTC()}
	fail := func(err error) offsiteCopyOutcome {
		outcome.Reason = err.Error()
		return outcome
	}
	store, clean, err := attachedStore(ctx, current.WorkspaceRoot, attached)
	if err != nil {
		return fail(errors.New("the key of the off-site copies does not verify"))
	}
	defer clean()
	_, local, err := backupcustody.Load(current.WorkspaceRoot)
	if err != nil {
		return fail(errors.New("this server has no local backup to copy yet"))
	}
	defer backupcustody.Clear(local)
	if attached.OwnerKey {
		// Nobody else can open these copies, so the owner's way in comes first.
		if err := proveOwnerKeyStored(ctx, current.WorkspaceRoot, attached, store, cmd.ErrOrStderr()); err != nil {
			if errors.Is(err, backupcustody.ErrStoreUnderOtherKey) {
				outcome.ReasonCode = offsiteStoreOtherKey
				return fail(err)
			}
			outcome.RecoveryKey = offsiteKeyMissing
			return fail(fmt.Errorf("only the owner could open these copies, and the owner's key is not next to them: %w", err))
		}
		outcome.RecoveryKey = offsiteKeyConfigured
	}
	// Read before the upload, which can take hours: the record belongs to the
	// backup that is copied and not to what the home became meanwhile.
	recordedAt := time.Now().UTC().Truncate(time.Second)
	record, recordErr := homeRecord(current, recordedAt)
	defer clear(record)
	copied, err := hostdrive.CopyRepositoryOffsite(ctx, localRepositoryFolder(current.Policy), local, store, func() ([][]string, error) {
		return finishedRunOperations(ctx, current.WorkspaceRoot)
	}, kopiaImage(), cmd.ErrOrStderr())
	if err != nil {
		return fail(err)
	}
	recoveryKey := outcome.RecoveryKey
	outcome = offsiteCopyOutcome{State: offsiteCopySucceeded, RecoveryKey: recoveryKey, Time: copied.SnapshotAt, Consistency: offsiteWritersStopped,
		SnapshotID: copied.SnapshotID, StoreID: copied.StoreID, Bytes: copied.Bytes}
	if len(attached.Material.Passphrase) == 0 {
		switch err := keepSealedRepositoryKey(ctx, current.WorkspaceRoot, attached, local); {
		case err == nil:
			outcome.RecoveryKey = offsiteKeyConfigured
		case errors.Is(err, identity.ErrRecoveryNotConfigured):
			outcome.RecoveryKey = offsiteKeyMissing
		default:
			outcome.Warning = "the sealed key was not stored next to the copies; the next run tries again"
		}
	}
	if err = recordErr; err == nil {
		err = hostdrive.StoreHomeRecord(ctx, store, copied, record, recordedAt, kopiaImage(), cmd.ErrOrStderr())
	}
	if err != nil {
		outcome.State, outcome.Time = offsiteCopyFailed, time.Now().UTC()
		if isModernCloudMember(current.WorkspaceRoot) {
			outcome.Reason = "the data arrived, but this Cloud server's copy could not record what it leaves out: " + err.Error()
		} else {
			outcome.Reason = "the data arrived, but not the settings and keys of this server, without which it opens on no other server: " + err.Error()
		}
		return outcome
	}
	outcome.HomeRecordAt = recordedAt
	if isModernCloudMember(current.WorkspaceRoot) {
		outcome.DoesNotHold = append([]string(nil), identity.MemberCopyOmissions...)
	}
	// Only now: until the data and its record are whole in the store, an earlier
	// copy may be the only one that brings this server back.
	if err := hostdrive.CleanUpOffsite(ctx, store, copied, kopiaImage(), cmd.ErrOrStderr()); err != nil {
		if outcome.Warning != "" {
			outcome.Warning += "; "
		}
		outcome.Warning += "older copies in the store were not cleaned up; the next run tries again: " + err.Error()
	}
	return outcome
}

// finishedRunOperations returns the operation tags of the snapshots of every
// finished backup run of this server.
func finishedRunOperations(ctx context.Context, workspace string) ([][]string, error) {
	runs, err := backuplifecycle.FinishedRuns(ctx, workspace)
	if err != nil {
		return nil, err
	}
	operations := make([][]string, 0, len(runs))
	for _, run := range runs {
		operations = append(operations, backupexec.SnapshotOperationIDs(run.OperationID, run.Sources))
	}
	return operations, nil
}

// homeRecord reads what this server knows beside the data of its applications.
// On a home, only with it can a new server become this home again. On the
// Cloud server of a Modern Homelab the record holds no workspace file, and
// says what it does not hold.
func homeRecord(current nativeV2BackupAuthority, now time.Time) ([]byte, error) {
	specPath, displayPath, _, err := config.NewLoader(current.WorkspaceRoot).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(specPath); err != nil || !info.Mode().IsRegular() {
		return nil, errors.Join(errors.New("the StackSpec of this server is not a file"), err)
	}
	spec, err := os.ReadFile(specPath) // #nosec G304 -- the StackSpec this command runs with.
	if err != nil {
		return nil, err
	}
	plan := current.Plan.Canonical()
	if len(plan) == 0 {
		plan = current.HistoricalPlan.Canonical()
	}
	if len(plan) == 0 && current.Retained != nil {
		plan = current.Retained.plan()
	}
	delivered, err := hostcustody.ListWalletItems(backupcustody.HostStore(current.WorkspaceRoot))
	if err != nil {
		return nil, err
	}
	walletItems := make([]string, 0, len(delivered))
	for _, item := range delivered {
		walletItems = append(walletItems, item.ItemRef)
	}
	return identity.HomeRecord{StackKitsVersion: version, Spec: spec, SpecPath: displayPath, Plan: plan, BackupPolicy: current.PolicyArtifact, WalletItems: walletItems,
		MemberCopy: isModernCloudMember(current.WorkspaceRoot)}.
		Archive(current.WorkspaceRoot, now)
}

// proveOwnerKeyStored opens the store with the key this server made for it, puts
// that key, sealed to the owner's recovery key, next to the copies and reads it
// back. A store the key does not open is left exactly as it is, above all its
// sealed key: this server lost the seed it had when the copies were written, or
// is another server, and that object is the owner's only way to them. While a new
// recovery key waits for the owner's confirmation, the key sealed to the
// confirmed one stays: the owner may not have kept the new one.
func proveOwnerKeyStored(ctx context.Context, workspace string, attached backupcustody.AttachedS3Target, store hostdrive.OffsiteStore, log io.Writer) error {
	readiness, err := identity.LoadRecoverySetReadiness(workspace)
	if err != nil {
		return err
	}
	stored, err := backupcustody.GetTargetObject(ctx, attached.Material, repositoryKeyObject, 64<<10)
	missing := errors.Is(err, backupcustody.ErrMissing)
	if err != nil && !missing {
		return err
	}
	opened := store.Open(ctx, kopiaImage(), log)
	switch {
	case errors.Is(opened, hostdrive.ErrOffsiteOtherKey), errors.Is(opened, hostdrive.ErrOffsiteStoreEmpty) && !missing:
		return backupcustody.ErrStoreUnderOtherKey
	case opened != nil && !errors.Is(opened, hostdrive.ErrOffsiteStoreEmpty):
		return opened
	}
	if !readiness.Acknowledged {
		if missing {
			return errors.New("the recovery key is not confirmed yet; set it up again and confirm it")
		}
		return nil
	}
	if opened != nil {
		if err := store.CreateRepository(ctx, kopiaImage(), log); err != nil {
			return err
		}
	}
	sealed, err := storeSealedRepositoryKey(ctx, workspace, attached, attached.Material.Passphrase)
	if err != nil {
		return err
	}
	stored, err = backupcustody.GetTargetObject(ctx, attached.Material, repositoryKeyObject, 64<<10)
	if err == nil && !bytes.Equal(stored, sealed) {
		return errors.New("the store did not keep the sealed key as it was written")
	}
	return err
}

// storeSealedRepositoryKey puts the key of the copies, sealed to the recovery
// key identity.RecoveryRecipient returns, next to them. On a joined server that
// key is Home's, from the Owner-signed statement. Without it nobody could open
// the copies once the server is gone.
func storeSealedRepositoryKey(ctx context.Context, workspace string, attached backupcustody.AttachedS3Target, passphrase []byte) ([]byte, error) {
	recipient, err := identity.RecoveryRecipient(workspace)
	if err != nil {
		return nil, err
	}
	sealed, err := hostdrive.SealKey(recipient, passphrase)
	if err != nil {
		return nil, err
	}
	if err := backupcustody.PutTargetObject(ctx, attached.Material, repositoryKeyObject, sealed); err != nil {
		return nil, err
	}
	note := backupcustody.SealedStoreKey{BackupTargetRef: attached.BackupTargetRef, RecoverySetupID: identity.RecoverySetupID(recipient.String())}
	if before := backupcustody.ReadSealedStoreKey(workspace); before != nil {
		note.Former = before.Former
		if before.BackupTargetRef != note.BackupTargetRef && note.Former == nil {
			note.Former = before
		}
	}
	return sealed, writeOffsiteFile(workspace, backupcustody.SealedStoreKeyPath, note)
}

// forgetFormerStoreKey drops what the server noted about the store before the
// attached one, which holds a complete copy now.
func forgetFormerStoreKey(workspace string, attached backupcustody.AttachedS3Target) error {
	note := backupcustody.ReadSealedStoreKey(workspace)
	switch {
	case note == nil:
		return nil
	case len(attached.Material.Passphrase) != 0 && !attached.OwnerKey:
		return os.Remove(filepath.Join(workspace, filepath.FromSlash(backupcustody.SealedStoreKeyPath))) // its provider holds the key
	case note.Former == nil || note.BackupTargetRef != attached.BackupTargetRef:
		return nil
	}
	note.Former = nil
	return writeOffsiteFile(workspace, backupcustody.SealedStoreKeyPath, *note)
}

// keepSealedRepositoryKey stores this server's own key next to copies it has
// just written with it. While a new recovery key is not confirmed, the one that
// lies there stays.
func keepSealedRepositoryKey(ctx context.Context, workspace string, attached backupcustody.AttachedS3Target, passphrase []byte) error {
	if readiness, err := identity.LoadRecoverySetReadiness(workspace); err == nil && readiness.Configured && !readiness.Acknowledged {
		switch _, err := backupcustody.GetTargetObject(ctx, attached.Material, repositoryKeyObject, 64<<10); {
		case err == nil:
			return nil
		case !errors.Is(err, backupcustody.ErrMissing):
			return err
		}
	}
	_, err := storeSealedRepositoryKey(ctx, workspace, attached, passphrase)
	return err
}

// sealOffsiteKeyAgain gives the attached store a recovery key the owner has just
// confirmed, without waiting for the next copy, which a paused plan never makes.
// The store has to open with this server's key first. When it cannot be reached
// the former recovery key goes on opening the copies, the state of the recovery
// says so (backupcustody.NeedsFormerRecoveryKey), and the next copy tries again.
func sealOffsiteKeyAgain(ctx context.Context, workspace string, log io.Writer) error {
	attached, err := backupcustody.LoadAttachedS3Target(workspace)
	if errors.Is(err, backupcustody.ErrMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	defer backupcustody.Clear(attached.Material.Passphrase)
	if len(attached.Material.Passphrase) != 0 && !attached.OwnerKey {
		return nil // its provider holds the key
	}
	ctx, cancel := context.WithTimeout(ctx, offsiteKeyLimit)
	defer cancel()
	store, clean, err := attachedStore(ctx, workspace, attached)
	if err != nil {
		return err
	}
	defer clean()
	switch err := store.Open(ctx, kopiaImage(), log); {
	case errors.Is(err, hostdrive.ErrOffsiteStoreEmpty):
		return nil // the first copy brings it
	case err != nil:
		return err
	}
	_, err = storeSealedRepositoryKey(ctx, workspace, attached, store.Passphrase)
	return err
}

// copyToAttachedTargetAfterRun starts the copy of the backup that just
// finished and waits a while for it. It returns nil on a server without an
// attached store. A large copy goes on by itself and is reported as running;
// asking again with the same operation ID takes no second backup.
func copyToAttachedTargetAfterRun(ctx context.Context, current nativeV2BackupAuthority, operationID string) *offsiteCopyOutcome {
	workspace := current.WorkspaceRoot
	failed := func(reason string) *offsiteCopyOutcome {
		return &offsiteCopyOutcome{State: offsiteCopyFailed, Time: time.Now().UTC(), Reason: reason}
	}
	attached, err := backupcustody.LoadAttachedS3Target(workspace)
	if errors.Is(err, backupcustody.ErrMissing) {
		return nil
	}
	if err != nil {
		return failed("off-site target custody does not verify")
	}
	backupcustody.Clear(attached.Material.Passphrase)
	running := func() *offsiteCopyOutcome {
		return &offsiteCopyOutcome{State: offsiteCopyRunning, Time: time.Now().UTC()}
	}
	known := func() (offsiteCopyOutcome, bool) {
		var record offsiteCopyRecord
		err := readOffsiteFile(workspace, offsiteStatePath, &record)
		return record.Outcome, err == nil && record.OperationID == operationID && record.BindingHash == attached.Digest()
	}
	busy := hostdrive.OffsiteCopyRunning(workspace)
	outcome, mine := known()
	switch {
	case mine && outcome.State == offsiteCopySucceeded:
		return withOffsitePhotos(current, attached, outcome, busy)
	case busy && !mine:
		// An earlier copy still uploads. The next run brings what is newer.
		return running()
	case !busy:
		if err := startBackgroundCopy(ctx, workspace, "backup", "target", "copy", "--operation-id", operationID); err != nil {
			return failed("the off-site copy could not be started: " + err.Error())
		}
	}
	started, deadline := time.Now(), time.Now().Add(attachedCopyWait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return running()
		case <-time.After(attachedCopyPoll):
		}
		// The lock is asked first: a copy that ends in between has then
		// already written its result.
		busy = hostdrive.OffsiteCopyRunning(workspace)
		outcome, mine = known()
		if mine && outcome.State != offsiteCopyRunning && (busy || outcome.Time.After(started) || outcome.State == offsiteCopySucceeded) {
			return withOffsitePhotos(current, attached, outcome, busy)
		}
		if !busy && time.Since(started) > attachedCopyStartGrace {
			return failed("the off-site copy ended without a result")
		}
	}
	return running()
}

func withOffsitePhotos(current nativeV2BackupAuthority, attached backupcustody.AttachedS3Target, outcome offsiteCopyOutcome, busy bool) *offsiteCopyOutcome {
	if !attached.Policy.Photos {
		return &outcome
	}
	copies := hostdrive.LoadOffsiteLibraryCopies(current.WorkspaceRoot, outcome.StoreID)
	for _, library := range separatePhotoLibrariesOf(current.WorkspaceRoot, current.Policy) {
		known := copies[library.Volume]
		photos := offsitePhotoOutcome{App: library.App, Component: library.Component, Time: known.CompletedAt, Bytes: known.Bytes, Reason: known.LastError, State: offsiteCopySucceeded}
		switch {
		case busy:
			photos.State, photos.Reason = offsiteCopyRunning, ""
		case known.LastError != "":
			photos.State = offsiteCopyFailed
		case known.CompletedAt.IsZero():
			photos.State = offsitePhotosWait
		}
		outcome.Photos = append(outcome.Photos, photos)
	}
	return &outcome
}

// attachedCopyStatus is the copy to the attached store as 'backup status'
// reports it, with the backup run it belongs to.
type attachedCopyStatus struct {
	OperationID string `json:"operationId,omitempty"`
	offsiteCopyOutcome
}

// inspectAttachedCopy returns nil on a server without an attached store. A
// store without a copy yet has no operation and no state.
func inspectAttachedCopy(current nativeV2BackupAuthority) *attachedCopyStatus {
	workspace := current.WorkspaceRoot
	attached, err := backupcustody.LoadAttachedS3Target(workspace)
	if err != nil {
		return nil
	}
	backupcustody.Clear(attached.Material.Passphrase)
	busy := hostdrive.OffsiteCopyRunning(workspace)
	var record offsiteCopyRecord
	if err := readOffsiteFile(workspace, offsiteStatePath, &record); err != nil || record.BindingHash != attached.Digest() {
		return &attachedCopyStatus{}
	}
	if record.Outcome.State == offsiteCopyRunning && !busy {
		record.Outcome = offsiteCopyOutcome{State: offsiteCopyFailed, Time: record.Outcome.Time, Reason: "the off-site copy ended without a result"}
	}
	return &attachedCopyStatus{OperationID: record.OperationID, offsiteCopyOutcome: *withOffsitePhotos(current, attached, record.Outcome, busy)}
}

// hasBackupTarget reports whether this server has a verified off-site target,
// bound by its Plan or attached to it.
func hasBackupTarget(ctx context.Context) bool {
	if _, _, _, err := inspectBackupTargetAuthority(ctx); err == nil {
		return true
	}
	attached, err := backupcustody.LoadAttachedS3Target(getWorkDir())
	backupcustody.Clear(attached.Material.Passphrase)
	return err == nil
}

// putBackupTargetObject stores one encrypted object at the off-site target.
// noTarget reports that this server has none.
func putBackupTargetObject(ctx context.Context, name string, body []byte) (object string, noTarget bool, err error) {
	authority, workspace, _, boundErr := inspectBackupTargetAuthority(ctx)
	if boundErr == nil {
		object, err = backupcustody.PutS3TargetObject(ctx, workspace, authority, name, body)
		return object, false, err
	}
	object, err = backupcustody.PutAttachedTargetObject(ctx, getWorkDir(), name, body)
	if errors.Is(err, backupcustody.ErrMissing) || errors.Is(err, os.ErrNotExist) {
		return "", true, boundErr
	}
	return object, false, err
}
