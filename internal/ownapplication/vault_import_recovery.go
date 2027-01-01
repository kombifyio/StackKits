package ownapplication

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationimport"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// importAuthority binds one retained copy of the vault's volume to its import.
func importAuthority(record applicationimport.Record, retained string) (restoreactivation.Authority, restoreactivation.Volume) {
	volume := restoreactivation.Volume{ComponentRef: record.ComponentRef, LogicalName: record.LogicalName, ComposeProject: record.ComposeProject, LiveName: record.LiveVolume, RollbackName: retained}
	return restoreactivation.Authority{
		OperationID: restoreactivation.OwnCheckpointOperationPrefix + "import." + record.OperationID, PlanHash: record.PlanHash,
		KopiaHelperImage: record.HelperImage, Volumes: []string{volume.LiveName}, VolumeDetails: []restoreactivation.Volume{volume},
	}, volume
}

// keepVaultCopy copies the stopped vault's volume into a retained one and proves
// that both are equal. A partial copy of an interrupted run is replaced.
func keepVaultCopy(ctx context.Context, workspace string, record applicationimport.Record, retained string) (*applicationimport.Readback, error) {
	authority, volume := importAuthority(record, retained)
	runtime, err := restoreactivation.NewDockerRuntime(workspace)
	if err != nil {
		return nil, err
	}
	if err = runtime.CleanupRollback(ctx, authority, volume); err != nil {
		return nil, err
	}
	if err = runtime.PrepareRollback(ctx, authority, volume); err != nil {
		return nil, err
	}
	live, err := runtime.DigestVolume(ctx, authority, volume, false)
	if err != nil {
		return nil, err
	}
	readback := &applicationimport.Readback{Files: live.Files, Bytes: live.Bytes, Digest: live.Digest}
	return readback, requireVaultCopy(ctx, workspace, record, retained, readback)
}

func requireVaultCopy(ctx context.Context, workspace string, record applicationimport.Record, retained string, want *applicationimport.Readback) error {
	if want == nil {
		return errors.New("no finished copy is recorded in " + retained)
	}
	authority, volume := importAuthority(record, retained)
	kept, err := restoreactivation.DigestRetainedVolume(ctx, workspace, authority, volume)
	if err != nil {
		return err
	}
	if (applicationimport.Readback{Files: kept.Files, Bytes: kept.Bytes, Digest: kept.Digest}) != *want {
		return errors.New("the retained copy " + retained + " differs from its record")
	}
	return nil
}

// dropVaultCopy removes one retained copy. A copy that stays behind does no harm.
func dropVaultCopy(ctx context.Context, workspace string, record applicationimport.Record, retained string) error {
	authority, volume := importAuthority(record, retained)
	runtime, err := restoreactivation.NewDockerRuntime(workspace)
	if err != nil {
		return err
	}
	return runtime.CleanupRollback(ctx, authority, volume)
}

// retireVaultSetup makes the next setup prepare the owner's account anew: the
// account changes with the data.
func retireVaultSetup(workspace string, record applicationimport.Record) error {
	return applicationlifecycle.Store{Workspace: workspace}.RetireSetupCheckpoint(applicationlifecycle.SetupOperationScope{
		SiteRef: record.SiteRef, NodeRef: record.NodeRef, WorkloadRef: applicationimport.VaultWorkload,
		ActionRef: applicationlifecycle.VaultOwnerInviteActionRef, TargetRef: record.InstanceRef, SubjectKey: "local-owner",
	}, time.Now().UTC())
}

// recoverVaultImport ends an unfinished import: the installed vault gets its
// empty data back and runs, and the original runs as before. Both are tried,
// whatever happens to the other.
func recoverVaultImport(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, record *applicationimport.Record) error {
	ctx = context.WithoutCancel(ctx)
	if err := errors.Join(returnEmptyVault(ctx, workspace, docker, record), startVaultOriginal(ctx, docker, *record)); err != nil {
		record.Phase = applicationimport.PhaseRollbackFail
		return errors.Join(err, applicationimport.Save(workspace, record))
	}
	record.Phase = applicationimport.PhaseRolledBack
	if !record.AdoptedAt.IsZero() {
		record.Phase = applicationimport.PhaseRestored
	}
	if err := applicationimport.Save(workspace, record); err != nil {
		return err
	}
	_ = dropVaultCopy(ctx, workspace, *record, record.EmptyCopy)
	return nil
}

func returnEmptyVault(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, record *applicationimport.Record) error {
	if err := docker.StopHelpers(ctx, "import-vault-"+record.OperationID); err != nil {
		return err
	}
	volumeExists, err := docker.VolumeExists(ctx, record.LiveVolume)
	if err != nil {
		return err
	}
	if !volumeExists { // Removed by hand: there is nothing left to put back.
		record.Replacing = false
		return nil
	}
	installed, err := vaultInstalled(ctx, docker, *record)
	if err != nil || !installed && !record.Replacing {
		return err
	}
	authority, volume := importAuthority(*record, record.EmptyCopy)
	if err = restoreactivation.HoldApplicationProject(ctx, workspace, authority, record.ComposeProject); err != nil {
		return fmt.Errorf("stop the installed vault: %w", err)
	}
	if record.Replacing {
		// The imported data leaves the volume only while its own copy is intact.
		if !record.AdoptedAt.IsZero() {
			if err = requireVaultCopy(ctx, workspace, *record, record.ImportedCopy, record.Imported); err != nil {
				return err
			}
		}
		if err = requireVaultCopy(ctx, workspace, *record, record.EmptyCopy, record.Empty); err != nil {
			return err
		}
		runtime, err := restoreactivation.NewDockerRuntime(workspace)
		if err != nil {
			return err
		}
		if err = runtime.RestoreVolume(ctx, authority, volume); err != nil {
			return fmt.Errorf("put the empty vault back: %w", err)
		}
		live, err := runtime.DigestVolume(ctx, authority, volume, false)
		if err != nil {
			return err
		}
		if (applicationimport.Readback{Files: live.Files, Bytes: live.Bytes, Digest: live.Digest}) != *record.Empty {
			return errors.New("the empty vault put back differs from its copy; the installed vault stays stopped")
		}
		if err = retireVaultSetup(workspace, *record); err != nil {
			return err
		}
		record.Replacing = false
		if err = applicationimport.Save(workspace, record); err != nil {
			return err
		}
	}
	if err = restoreactivation.ResumeApplicationProject(ctx, workspace, record.ComposeProject); err != nil {
		return fmt.Errorf("start the installed vault: %w", err)
	}
	return nil
}

// vaultInstalled reports whether the vault the import filled still exists: the
// owner may have removed it since.
func vaultInstalled(ctx context.Context, docker nativehost.OwnAdoptionDocker, record applicationimport.Record) (bool, error) {
	exists, err := docker.VolumeExists(ctx, record.LiveVolume)
	if err != nil || !exists {
		return false, err
	}
	peers, err := docker.ComposePeers(ctx, record.ComposeProject)
	return len(peers) != 0, err
}

// startVaultOriginal starts the original as it was. One that was removed by hand
// cannot start; its data source is still there.
func startVaultOriginal(ctx context.Context, docker nativehost.OwnAdoptionDocker, record applicationimport.Record) error {
	exists, err := docker.ContainerExists(ctx, record.ContainerID)
	if err != nil || !exists {
		return err
	}
	err = docker.SetRestartPolicy(ctx, record.ContainerID, record.OriginalRestartPolicy)
	if err != nil {
		err = fmt.Errorf("restore the original's restart policy: %w", err)
	}
	if record.OriginalRunning {
		if startErr := docker.Start(ctx, record.ContainerID); startErr != nil {
			err = errors.Join(err, fmt.Errorf("start the original: %w", startErr))
		}
	}
	return err
}

// restoreVaultOriginal returns to the original. After a finished import the
// imported vault is kept as a second copy first, with everything saved since;
// an unfinished one is only recovered.
func restoreVaultOriginal(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, req AdoptionRequest) (AdoptionResult, error) {
	record, err := vaultImportRecord(ctx, workspace, docker, req, "--restore-original")
	if err != nil {
		return emptyAdoptionResult("restore-original"), err
	}
	switch record.Phase {
	case applicationimport.PhaseRestored, applicationimport.PhaseRolledBack:
		result := importResult(ctx, docker, "restore-original", record)
		result.Notice = "The original is already back (" + record.Phase + ")."
		return result, nil
	case applicationimport.PhaseReleased:
		return importResult(ctx, docker, "restore-original", record), errors.New("the original was released (removed); there is nothing to restore")
	}
	err = lifecyclemutation.WithSnapshotMutation(workspace, lifecyclemutation.JoinRequest{}, record.ResumeOperation(), func() error {
		if record, err = currentImport(workspace, record); err != nil {
			return err
		}
		if err = clearVaultReads(workspace); err != nil {
			return err
		}
		if record.Phase == applicationimport.PhaseAdopted {
			if time.Now().After(record.RetainUntil) {
				return fmt.Errorf("the retention window ended at %s; the original is still kept, but the installed vault has been in use since; release the original or export your entries first", record.RetainUntil.Format(time.RFC3339))
			}
			if err = requireStoppedOriginal(ctx, docker, record, "restored"); err != nil {
				return err
			}
		}
		if record.Phase == applicationimport.PhaseAdopted || record.Phase == applicationimport.PhaseKeeping {
			if err = keepImportedVault(ctx, workspace, docker, &record); err != nil {
				return err
			}
		}
		return recoverVaultImport(ctx, workspace, docker, &record)
	})
	result := importResult(ctx, docker, "restore-original", record)
	if err != nil {
		return result, err
	}
	result.Notice = "The original is back with its own restart policy, and the installed vault is empty as before the import."
	installed, installedErr := vaultInstalled(ctx, docker, record)
	switch {
	case result.OriginalState == "absent":
		result.Notice = "The installed vault is as before the import. The original container was removed in the meantime; its data is still in " + record.DataSource + "."
	case record.Imported != nil:
		result.Notice += " Entries saved since the import exist only in the volume " + record.ImportedCopy + ". StackKits removes it only together with all data of this homelab."
	case installedErr == nil && !installed:
		result.Notice = "The original is back with its own restart policy. The installed vault was removed since the import, so nothing was changed there."
	}
	return result, nil
}

// keepImportedVault stops the vault and keeps what it holds now. When that fails
// the vault goes on with its imported data.
func keepImportedVault(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, record *applicationimport.Record) error {
	installed, err := vaultInstalled(ctx, docker, *record)
	if err != nil || !installed {
		return err
	}
	if open, found, err := applicationrelease.OpenFor(workspace, applicationimport.VaultWorkload); err != nil {
		return err
	} else if found {
		return errors.New("the vault's release change " + open.OperationID + " is not finished; finish it first")
	}
	live := nativehost.OwnAdoptionMount{Type: "volume", Source: record.LiveVolume}
	_, bytes, free, err := docker.Measure(ctx, record.HelperImage, "import-vault-"+record.OperationID, live)
	if err != nil {
		return fmt.Errorf("measure the installed vault: %w", err)
	}
	if free < checkpointFree(bytes) {
		return fmt.Errorf("%w: the second copy of the installed vault needs %d bytes free on the Docker volume filesystem; %d are free (nothing was stopped)", errCheckpointSpace, checkpointFree(bytes), free)
	}
	authority, _ := importAuthority(*record, record.ImportedCopy)
	record.Phase = applicationimport.PhaseKeeping
	if err = applicationimport.Save(workspace, record); err != nil {
		return err
	}
	if err = restoreactivation.HoldApplicationProject(ctx, workspace, authority, record.ComposeProject); err == nil {
		record.Imported, err = keepVaultCopy(ctx, workspace, *record, record.ImportedCopy)
	}
	if err == nil {
		record.Phase, record.Replacing = applicationimport.PhaseReturning, true
		if err = applicationimport.Save(workspace, record); err == nil {
			return nil
		}
	}
	// The copy goes only after the record says that the vault's own volume holds
	// the imported data. Until then everything stays as it is for a retry.
	ctx = context.WithoutCancel(ctx)
	record.Phase, record.Replacing, record.Imported = applicationimport.PhaseAdopted, false, nil
	if saveErr := applicationimport.Save(workspace, record); saveErr != nil {
		return errors.Join(err, saveErr)
	}
	_ = dropVaultCopy(ctx, workspace, *record, record.ImportedCopy)
	return errors.Join(fmt.Errorf("keep a copy of the imported vault: %w; the installed vault goes on with it", err),
		restoreactivation.ResumeApplicationProject(ctx, workspace, record.ComposeProject))
}

// releaseVaultOriginal removes the stopped original once a backup holds the
// imported data. Its volume or folder stays.
func releaseVaultOriginal(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, req AdoptionRequest) (AdoptionResult, error) {
	record, err := vaultImportRecord(ctx, workspace, docker, req, "--release-original")
	if err != nil {
		return emptyAdoptionResult("release-original"), err
	}
	if record.Phase == applicationimport.PhaseReleased {
		result := importResult(ctx, docker, "release-original", record)
		result.Notice = "The original was already released."
		return result, nil
	}
	err = lifecyclemutation.WithIdleMutation(workspace, lifecyclemutation.JoinRequest{}, func() error {
		if record, err = currentImport(workspace, record); err != nil {
			return err
		}
		if record.Phase != applicationimport.PhaseAdopted {
			return fmt.Errorf("the import is %s; only a finished import releases its original", record.Phase)
		}
		backup, err := importBackup(ctx, workspace, record)
		if err != nil {
			return err
		}
		if backup.State != "succeeded" {
			return errors.New("import_backup_missing: no backup has finished since the import; run `stackkit backup run` first, the original stays")
		}
		// An original that is already gone was removed by a former, interrupted release.
		exists, err := docker.ContainerExists(ctx, record.ContainerID)
		if err != nil {
			return err
		}
		if exists {
			if err = requireStoppedOriginal(ctx, docker, record, "released"); err != nil {
				return err
			}
			if err = docker.Remove(ctx, record.ContainerID); err != nil {
				return fmt.Errorf("remove the original: %w", err)
			}
		}
		if err = dropVaultCopy(ctx, workspace, record, record.EmptyCopy); err != nil {
			return fmt.Errorf("remove the copy of the empty vault: %w", err)
		}
		record.Phase = applicationimport.PhaseReleased
		return applicationimport.Save(workspace, &record)
	})
	result := importResult(ctx, docker, "release-original", record)
	if err != nil {
		if strings.HasPrefix(err.Error(), "import_backup_missing") {
			result.Outcome, result.Notice = "refused", "Nothing has changed. Run `stackkit backup run` first."
			result.Rows = []AdoptionRow{{Code: "import_backup_missing", Field: "backup", Status: RowRefused, Reason: "no backup has finished since the import"}}
		}
		return result, err
	}
	result.Notice = "The original container is removed. Its data source (" + record.DataSource + ") is kept; delete it yourself when you no longer need it."
	return result, nil
}

// verifyVaultImport reads the import back and asks the running vault again.
func verifyVaultImport(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, req AdoptionRequest, hooks VaultHooks) (AdoptionResult, error) {
	record, err := vaultImportRecord(ctx, workspace, docker, req, "")
	if err != nil {
		return emptyAdoptionResult("verify"), err
	}
	result := importResult(ctx, docker, "verify", record)
	if record.Phase == applicationimport.PhaseAdopted || record.Phase == applicationimport.PhaseReleased {
		backup, err := importBackup(ctx, workspace, record)
		if err != nil {
			return result, err
		}
		result.Target.Backup = &backup
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err = hooks.OwnerRegistered(ctx); err != nil {
			result.Outcome, result.Notice = "unhealthy", "Adopted, but the installed vault does not answer as expected: "+err.Error()
			return result, nil
		}
		result.Admissible, result.Outcome = true, "verified"
	}
	result.Notice = "Import " + record.Phase + "; original " + result.OriginalState + "."
	return result, nil
}

// vaultImportRecord loads the one import and requires the named container to be
// its original. A change also needs the owner's approval.
func vaultImportRecord(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, req AdoptionRequest, change string) (applicationimport.Record, error) {
	if change != "" && (!req.OwnerApproved || !operationID.MatchString(req.OperationID)) {
		return applicationimport.Record{}, errors.New(change + " requires --owner-approve and a stable --operation-id")
	}
	record, found, err := applicationimport.Load(workspace)
	if err != nil {
		return record, err
	}
	if !found {
		return record, errors.New("no import into the vault is recorded")
	}
	if req.Container != "" && !matchesContainer(ctx, docker, req.Container, record.ContainerID) {
		return record, errors.New("the container differs from the recorded import")
	}
	return record, nil
}

// currentImport reads the record again under the lifecycle lock.
func currentImport(workspace string, seen applicationimport.Record) (applicationimport.Record, error) {
	record, found, err := applicationimport.Load(workspace)
	if err == nil && (!found || record.OperationID != seen.OperationID || record.Phase != seen.Phase) {
		err = errors.New("the import changed since it was read; repeat the command")
	}
	return record, err
}

func requireStoppedOriginal(ctx context.Context, docker nativehost.OwnAdoptionDocker, record applicationimport.Record, verb string) error {
	if state := originalState(ctx, docker, record.ContainerID); state != "exited" && state != "created" {
		return fmt.Errorf("the original is %s; only a stopped original is %s", state, verb)
	}
	return nil
}

func importResult(ctx context.Context, docker nativehost.OwnAdoptionDocker, phase string, record applicationimport.Record) AdoptionResult {
	result := emptyAdoptionResult(phase)
	result.ContainerID, result.Outcome = record.ContainerID, outcomeForPhase(record.Phase)
	result.OriginalState = originalState(ctx, docker, record.ContainerID)
	result.Target = &ImportTarget{
		WorkloadRef: applicationimport.VaultWorkload, Release: record.Release, SourceRelease: record.SourceRelease,
		Volume: record.LiveVolume, Accounts: record.Accounts, Organizations: record.Organizations, Attachments: record.Attachments,
		ConfigFileLeft: record.ConfigFileLeft,
	}
	if !record.AdoptedAt.IsZero() {
		result.Target.OwnerAccount, result.RetainUntil = "registered", &record.RetainUntil
	}
	if record.Imported != nil {
		result.Target.KeptVolume = record.ImportedCopy
	}
	return result
}
