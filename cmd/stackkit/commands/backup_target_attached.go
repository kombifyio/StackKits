package commands

// The off-site store attached to a running server. The operator who provides
// the store, such as Homelab for a paid plan, delivers its access sealed to
// the server's own recipient key together with how long copies stay there. It
// is no part of the StackSpec or the Plan: a missing or failing store never
// keeps a server from being set up, changed or backed up locally.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/hostdrive"
	"github.com/kombifyio/stackkits/internal/identity"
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
)

// offsitePhotoOutcome is the last known copy of one photo library in the store.
type offsitePhotoOutcome struct {
	App       string    `json:"app"`
	Component string    `json:"component"`
	State     string    `json:"state"`
	Time      time.Time `json:"time,omitzero"`
	Bytes     int64     `json:"bytes,omitempty"`
	Reason    string    `json:"reason,omitempty"`
}

func attachBackupTarget(cmd *cobra.Command, material backupcustody.S3TargetMaterial, policy backupcustody.CopyPolicy) error {
	current, err := inspectHomeBackupAuthority(commandContext(cmd), getWorkDir(), specFile)
	if err != nil {
		return err
	}
	if hash, err := boundOffsiteTarget(current); err != nil || hash != "" {
		return errors.Join(errors.New("the StackSpec of this server names its own off-site target; import that one without copyPolicy"), err)
	}
	return withLifecycleMutation(current.WorkspaceRoot, "backup target import", func() error {
		attached, err := backupcustody.AttachS3Target(current.WorkspaceRoot, material, policy)
		if err != nil {
			return err
		}
		return writeAttachedTargetSummary(cmd, attached)
	})
}

func writeAttachedTargetSummary(cmd *cobra.Command, attached backupcustody.AttachedS3Target) error {
	return writeCommandResult(cmd, cmd.CommandPath(), map[string]any{
		"state": "custodied", "backupTargetRef": attached.BackupTargetRef, "custodyAttestationRef": attached.CustodyAttestationRef,
		"copyPolicy": attached.Policy, "nextAction": "stackkit backup run",
	})
}

func newBackupTargetCopyCommand() *cobra.Command {
	var operationID string
	command := &cobra.Command{Use: "copy", Short: "Copy the newest local backup to the attached off-site store now", Args: cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		Long: `Copy the newest local backup to the off-site store attached with
'stackkit backup target import' and a copyPolicy.

The copied backup is already consistent, so no application is stopped. Every
'stackkit backup run' starts this copy by itself. An interrupted copy
continues with the next run.`,
		Example: `  # Copy the newest backup now instead of after the next backup run
  stackkit backup target copy`,
		RunE: func(cmd *cobra.Command, _ []string) error { return runBackupTargetCopy(cmd, operationID) }}
	command.Flags().StringVar(&operationID, "operation-id", "", "Backup run this copy belongs to")
	return command
}

func runBackupTargetCopy(cmd *cobra.Command, operationID string) error {
	if err := requireDriveAccess(); err != nil {
		return err
	}
	ctx := commandContext(cmd)
	current, err := inspectHomeBackupAuthority(ctx, getWorkDir(), specFile)
	if err != nil {
		return err
	}
	var outcome offsiteCopyOutcome
	err = hostdrive.WithOffsiteCopy(current.WorkspaceRoot, func() error {
		attached, err := backupcustody.LoadAttachedS3Target(current.WorkspaceRoot)
		if errors.Is(err, backupcustody.ErrMissing) {
			return errors.New("no off-site store is attached to this server")
		}
		if err != nil {
			return err
		}
		defer backupcustody.Clear(attached.Material.Passphrase)
		record := offsiteCopyRecord{OperationID: operationID, BindingHash: attached.Digest(), Outcome: offsiteCopyOutcome{State: offsiteCopyRunning, Time: time.Now().UTC()}}
		if err := writeOffsiteFile(current.WorkspaceRoot, offsiteStatePath, record); err != nil {
			return err
		}
		record.Outcome = copyToAttachedTarget(ctx, cmd, current, attached)
		outcome = record.Outcome
		if err := writeOffsiteFile(current.WorkspaceRoot, offsiteStatePath, record); err != nil {
			return err
		}
		if outcome.State != offsiteCopySucceeded {
			return fmt.Errorf("the off-site copy failed: %s", outcome.Reason)
		}
		libraries := separatePhotoLibraries(current.Policy)
		if !attached.Policy.Photos || len(libraries) == 0 {
			return nil
		}
		store, clean, err := attachedStore(current.WorkspaceRoot, attached)
		if err != nil {
			return err
		}
		defer clean()
		return hostdrive.CopyLibrariesOffsite(ctx, current.WorkspaceRoot, store, libraries, kopiaImage(), cmd.ErrOrStderr())
	})
	if err != nil {
		return err
	}
	return writeCommandResult(cmd, cmd.CommandPath(), outcome)
}

// attachedStore resolves the key of the copies: the provider's, or this
// server's own when the provider holds none.
func attachedStore(workspace string, attached backupcustody.AttachedS3Target) (hostdrive.OffsiteStore, func(), error) {
	material, keep := attached.Material, attached.Policy.Retention
	passphrase, clean := material.Passphrase, func() {}
	if len(passphrase) == 0 {
		_, own, err := backupcustody.Load(workspace)
		if err != nil {
			return hostdrive.OffsiteStore{}, clean, err
		}
		passphrase, clean = own, func() { backupcustody.Clear(own) }
	}
	return hostdrive.OffsiteStore{
		Endpoint: material.Endpoint, Bucket: material.Bucket, Prefix: material.Prefix, Region: material.Region,
		AccessKeyID: material.AccessKeyID, SecretAccessKey: material.SecretAccessKey, Passphrase: passphrase,
		Keep: hostdrive.OffsiteKeep{Daily: keep.KeepDaily, Weekly: keep.KeepWeekly, Monthly: keep.KeepMonthly, Yearly: keep.KeepYearly},
	}, clean, nil
}

func copyToAttachedTarget(ctx context.Context, cmd *cobra.Command, current nativeV2BackupAuthority, attached backupcustody.AttachedS3Target) offsiteCopyOutcome {
	outcome := offsiteCopyOutcome{State: offsiteCopyFailed, Time: time.Now().UTC()}
	fail := func(err error) offsiteCopyOutcome {
		outcome.Reason = err.Error()
		return outcome
	}
	store, clean, err := attachedStore(current.WorkspaceRoot, attached)
	if err != nil {
		return fail(errors.New("the key of the off-site copies does not verify"))
	}
	defer clean()
	_, local, err := backupcustody.Load(current.WorkspaceRoot)
	if err != nil {
		return fail(errors.New("this server has no local backup to copy yet"))
	}
	defer backupcustody.Clear(local)
	copied, err := hostdrive.CopyRepositoryOffsite(ctx, localRepositoryFolder(current.Policy), local, store, kopiaImage(), cmd.ErrOrStderr())
	if err != nil {
		return fail(err)
	}
	outcome = offsiteCopyOutcome{State: offsiteCopySucceeded, Time: copied.SnapshotAt, Consistency: offsiteWritersStopped,
		SnapshotID: copied.SnapshotID, Bytes: copied.Bytes, Warning: copied.Warning}
	if len(attached.Material.Passphrase) == 0 {
		switch err := storeSealedRepositoryKey(ctx, current.WorkspaceRoot, local); {
		case err == nil:
			outcome.RecoveryKey = offsiteKeyConfigured
		case errors.Is(err, identity.ErrRecoveryNotConfigured):
			outcome.RecoveryKey = offsiteKeyMissing
		default:
			outcome.Warning = "the sealed key was not stored next to the copies; the next run tries again"
		}
	}
	return outcome
}

// storeSealedRepositoryKey puts this server's own repository key, sealed to
// the Owner's recovery key, next to the copies. Without it nobody, not even the
// Owner, could open them once the server is gone.
func storeSealedRepositoryKey(ctx context.Context, workspace string, passphrase []byte) error {
	recipient, err := identity.RecoveryRecipient(workspace)
	if err != nil {
		return err
	}
	sealed, err := hostdrive.SealKey(recipient, passphrase)
	if err != nil {
		return err
	}
	_, err = backupcustody.PutAttachedTargetObject(ctx, workspace, repositoryKeyObject, sealed)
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
	copies := hostdrive.LoadOffsiteLibraryCopies(current.WorkspaceRoot)
	for _, library := range separatePhotoLibraries(current.Policy) {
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
