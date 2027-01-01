package ownapplication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationimport"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// adoptIntoVault runs one approved plan. Everything from the last check to the
// verified vault happens under the lifecycle lock.
func adoptIntoVault(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, req AdoptionRequest, hooks VaultHooks) (AdoptionResult, error) {
	if !req.OwnerApproved || !importOperationID.MatchString(req.OperationID) {
		return AdoptionResult{}, errors.New("adopt requires --owner-approve and a stable --operation-id of at most 64 letters, digits, dots, underscores or hyphens")
	}
	if !regexp.MustCompile(`^sha256:[a-f0-9]{64}$`).MatchString(req.PlanDigest) {
		return AdoptionResult{}, errors.New("adopt requires the --plan-digest of the reviewed plan; nothing is stopped without it")
	}
	prior, found, err := applicationimport.Load(workspace)
	if err != nil {
		return AdoptionResult{}, err
	}
	// A retried, completed import answers from its record.
	if found && prior.OperationID == req.OperationID && prior.PlanDigest == req.PlanDigest && (prior.Phase == applicationimport.PhaseAdopted || prior.Phase == applicationimport.PhaseReleased) {
		result := importResult(ctx, docker, "adopt", prior)
		result.Outcome, result.Admissible, result.Notice = "adopted", true, "Already adopted by this operation."
		return result, nil
	}
	var result AdoptionResult
	err = lifecyclemutation.WithIdleMutation(workspace, lifecyclemutation.JoinRequest{}, func() (err error) {
		result, err = importIntoVault(ctx, workspace, docker, req, hooks)
		return err
	})
	return result, err
}

func importIntoVault(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, req AdoptionRequest, hooks VaultHooks) (AdoptionResult, error) {
	prior, found, err := applicationimport.Load(workspace)
	if err != nil {
		return AdoptionResult{}, err
	}
	if found && prior.Phase == applicationimport.PhaseAdopted {
		return AdoptionResult{}, errors.New("the installed vault already holds the data of container " + prior.ContainerID[:12] + "; restore or release that original first")
	}
	if err = clearVaultReads(workspace); err != nil {
		return AdoptionResult{}, err
	}
	v, err := planVaultImport(ctx, workspace, docker, req, hooks)
	if err != nil {
		return AdoptionResult{}, err
	}
	if !v.result.Admissible {
		return v.result, errors.New("the plan is not admissible; see the refused rows (nothing was stopped)")
	}
	if v.result.PlanDigest != req.PlanDigest {
		v.refuse("import_plan_stale", "plan", "", "the container, the installed vault or a setting changed since the review")
		v.result.Admissible, v.result.Outcome, v.result.Notice = false, "refused", "Nothing has changed. Plan again."
		return v.result, errors.New("import_plan_stale: the container, the installed vault or a setting changed since the review; plan again (nothing was stopped)")
	}
	sum := sha256.Sum256([]byte(req.OperationID))
	suffix := hex.EncodeToString(sum[:8])
	record := applicationimport.Record{
		OperationID: req.OperationID, PlanDigest: req.PlanDigest, Phase: applicationimport.PhaseHolding,
		ContainerID: v.from.ID, OriginalRunning: v.running, OriginalRestartPolicy: v.restart,
		DataSource: v.result.Data.Source, SourceRelease: v.result.Target.SourceRelease,
		SiteRef: v.target.SiteRef, NodeRef: v.target.NodeRef, InstanceRef: v.target.InstanceRef, Release: v.target.Release,
		ComposeProject: v.target.ComposeProject, ComponentRef: v.target.ComponentRef, LogicalName: v.target.LogicalName,
		PlanHash: v.target.PlanHash, HelperImage: req.HelperImage, LiveVolume: v.target.LiveVolume,
		EmptyCopy: v.target.LiveVolume + "-before-import-" + suffix, ImportedCopy: v.target.LiveVolume + "-imported-" + suffix,
	}
	for _, name := range []string{record.EmptyCopy, record.ImportedCopy} {
		exists, err := docker.VolumeExists(ctx, name)
		if err != nil {
			return v.result, err
		}
		if exists {
			return v.result, errors.New("volume " + name + " of an earlier import with this operation ID still exists; use a new --operation-id (nothing was stopped)")
		}
	}
	if err = applicationimport.Save(workspace, &record); err != nil {
		return v.result, err
	}
	v.result.Phase = "adopt"
	if cause := v.execute(ctx, &record); cause != nil {
		recovery := recoverVaultImport(ctx, workspace, docker, &record)
		result := importResult(ctx, docker, "adopt", record)
		result.Rows, result.PlanDigest = v.result.Rows, req.PlanDigest
		if recovery != nil {
			result.Notice = "The import failed and its recovery is not finished. The original and its data are kept. Retry with --restore-original."
			return result, fmt.Errorf("rollback_failed: the import failed (%w) and its recovery is incomplete: %v; retry it with --restore-original", cause, recovery)
		}
		result.Notice = "The import failed. The original runs as before and the installed vault is empty as before."
		return result, fmt.Errorf("rolled_back: the import failed; the original and the installed vault are as before: %w", cause)
	}
	result := importResult(ctx, docker, "adopt", record)
	result.Admissible, result.Rows, result.Data, result.DowntimeSeconds, result.PlanDigest = true, v.result.Rows, v.result.Data, v.result.DowntimeSeconds, req.PlanDigest
	result.Notice = "Adopted: the installed vault holds the original's accounts and entries. Sign in at its address with the same e-mail address and master password. The original is stopped and kept; --restore-original returns to it until " + record.RetainUntil.Format(time.RFC3339) + ", --release-original removes it after your confirmation. Nothing is deleted automatically."
	return result, nil
}

// execute replaces the empty vault's data. The caller recovers on any error.
func (v *vaultImport) execute(ctx context.Context, record *applicationimport.Record) error {
	enter := func(phase string) error {
		record.Phase = phase
		return applicationimport.Save(v.workspace, record)
	}
	authority, _ := importAuthority(*record, record.EmptyCopy)
	if err := restoreactivation.HoldApplicationProject(ctx, v.workspace, authority, record.ComposeProject); err != nil {
		return fmt.Errorf("stop the installed vault: %w", err)
	}
	// Both vaults are read again once stopped: only that answer is final.
	v.to.State.Running = false
	empty, err := v.emptyVault(ctx)
	if err = errors.Join(err, v.refused()); err != nil {
		return err
	}
	if record.Empty, err = keepVaultCopy(ctx, v.workspace, *record, record.EmptyCopy); err != nil {
		return fmt.Errorf("keep a copy of the empty vault: %w", err)
	}
	if err = enter(applicationimport.PhaseStopping); err != nil {
		return err
	}
	if err = v.docker.SetRestartPolicy(ctx, record.ContainerID, "no"); err != nil {
		return fmt.Errorf("disable the original's restart policy: %w", err)
	}
	if err = v.docker.Stop(ctx, record.ContainerID); err != nil {
		return fmt.Errorf("stop the original: %w", err)
	}
	v.from.State.Running = false
	original, err := readVault(ctx, v.workspace, v.docker, v.from, v.target.OwnerEmail)
	if err != nil {
		return fmt.Errorf("read the stopped original: %w", err)
	}
	record.Replacing = true
	if err = enter(applicationimport.PhaseReplacing); err != nil {
		return err
	}
	label := v.label(record.OperationID)
	if err = v.docker.Copy(ctx, record.HelperImage, label, *v.source, record.LiveVolume); err != nil {
		return fmt.Errorf("copy data: %w", err)
	}
	before, err := v.docker.Digest(ctx, record.HelperImage, label, *v.source)
	if err != nil {
		return fmt.Errorf("checksum the source: %w", err)
	}
	after, err := v.docker.Digest(ctx, record.HelperImage, label, nativehost.OwnAdoptionMount{Type: "volume", Source: record.LiveVolume})
	if err != nil {
		return fmt.Errorf("checksum the copy: %w", err)
	}
	if before != after {
		return errors.New("the copy differs from its source")
	}
	v.result.Data.Digest = after
	if err = v.docker.RemoveFile(ctx, record.HelperImage, label, record.LiveVolume, "config.json"); err != nil {
		return fmt.Errorf("leave the original's settings file behind: %w", err)
	}
	copied, err := readVault(ctx, v.workspace, v.docker, v.to, v.target.OwnerEmail)
	if err != nil {
		return fmt.Errorf("read the copied vault: %w", err)
	}
	if copied.files != original.files || copied.configFile {
		return errors.New("the installed vault does not hold exactly the original's database")
	}
	copied.settings = original.settings
	v.checkSource(copied, empty)
	if err = v.refused(); err != nil {
		return err
	}
	record.Accounts, record.Organizations, record.Attachments, record.ConfigFileLeft = copied.accounts, copied.organizations, copied.attachments, original.configFile
	if err = enter(applicationimport.PhaseStarting); err != nil {
		return err
	}
	// The prepared invitation belongs to the account that was just replaced.
	if err = retireVaultSetup(v.workspace, *record); err != nil {
		return err
	}
	if err = restoreactivation.ResumeApplicationProject(ctx, v.workspace, record.ComposeProject); err != nil {
		return fmt.Errorf("start the installed vault: %w", err)
	}
	if err = v.hooks.OwnerRegistered(ctx); err != nil {
		return fmt.Errorf("check the started vault: %w", err)
	}
	record.Replacing, record.AdoptedAt = false, time.Now().UTC()
	record.RetainUntil = record.AdoptedAt.Add(adoptionRetention)
	if err = enter(applicationimport.PhaseAdopted); err != nil {
		record.Replacing, record.AdoptedAt, record.RetainUntil = true, time.Time{}, time.Time{}
	}
	return err
}

// refused returns the first refused row of an admitted plan as an error.
func (v *vaultImport) refused() error {
	for _, row := range v.result.Rows {
		if row.Status == RowRefused {
			return errors.New(row.Code + ": " + row.Reason)
		}
	}
	return nil
}
