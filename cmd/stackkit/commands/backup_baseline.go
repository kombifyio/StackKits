package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"

	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localbackupschedule"
	"github.com/kombifyio/stackkits/internal/ownapplication"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/spf13/cobra"
)

// Every homelab backs itself up. Backup is a baseline of the product like the
// security baseline, not an option of a plan: a converged Apply configures the
// local repository, starts the CUE cadence and takes a first snapshot, and
// every later Apply carries both forward. That holds on every server, with or
// without a subscription: Homelab may ask for additional snapshots, but no
// server depends on them. The Owner can stop the schedule with `stackkit backup
// schedule disable`; nothing here overrides that decision.

const (
	backupBaselineAPIVersion = "stackkit.local-backup-baseline/v1"

	// Repository states.
	backupBaselineConfigured     = "configured"
	backupBaselineCarriedForward = "carried-forward"
	backupBaselineCurrent        = "current"
	// Schedule states besides backupBaselineCarriedForward and Current.
	backupBaselineEnabled      = "enabled"
	backupBaselineOwnerStopped = "stopped-by-owner"
	// backupBaselineNoSource is a node whose kit core runs no local backup.
	backupBaselineNoSource = "no-local-source"
)

type backupBaselineResult struct {
	APIVersion string `json:"apiVersion"`
	Repository string `json:"repository"`
	Schedule   string `json:"schedule"`
	// Lifecycle is the account of the application setup this command finished
	// after an upgrade. It is absent when that was not left to do.
	Lifecycle *lifecycleTiersReport `json:"lifecycle,omitempty"`
}

func (r backupBaselineResult) changed() bool {
	return r.Repository == backupBaselineConfigured || r.Repository == backupBaselineCarriedForward ||
		r.Schedule == backupBaselineEnabled || r.Schedule == backupBaselineCarriedForward
}

// backupBaselineScheduleError reports a repository that is ready while its
// timer is not: snapshots can be taken by hand, but none runs by itself.
type backupBaselineScheduleError struct{ cause error }

func (e *backupBaselineScheduleError) Error() string {
	return "the local backup is configured, but its schedule is not running: " + e.cause.Error()
}

func (e *backupBaselineScheduleError) Unwrap() error { return e.cause }

// ensureBackupBaseline configures the local backup or moves it to the
// authority a converged Apply, change set or Advanced reconcile left behind.
// Every Apply re-signs Plan and Apply (an upgraded CLI does so even for an
// unchanged spec), and a change set that adds a workload also selects its data
// volume in the source policy, so whatever was made for the Apply before it no
// longer binds. Owner, authority and repository stay the same, no owner secret
// is needed, and a schedule the Owner stopped stays stopped.
func ensureBackupBaseline(ctx context.Context, workspace string) (backupBaselineResult, error) {
	return ensureBackupBaselineWithAuthority(ctx, workspace, nil)
}

func ensureBackupBaselineWithAuthority(ctx context.Context, workspace string, preVerified *nativeV2AppliedAuthority) (backupBaselineResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	result := backupBaselineResult{APIVersion: backupBaselineAPIVersion, Repository: backupBaselineNoSource, Schedule: backupBaselineNoSource}
	ctx = admitModernHomeBackup(ctx)
	var (
		initial nativeV2BackupAuthority
		err     error
	)
	if preVerified != nil {
		if reqErr := requireModernBackupSource(workspace, specFile); reqErr != nil {
			err = reqErr
		} else if built, buildErr := buildNativeV2BackupAuthorityFromApplied(workspace, *preVerified); buildErr == nil {
			initial = built
		} else {
			initial, err = inspectHomeBackupAuthorityForRequest(ctx, workspace, specFile)
		}
	} else {
		initial, err = inspectHomeBackupAuthorityForRequest(ctx, workspace, specFile)
	}
	if errors.Is(err, errBackupSourceAbsent) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	err = withLifecycleMutation(workspace, "backup ensure", func() error {
		return withArchitectureV2OutputLock(workspace, initial.OutputRoot, func(tx *confinedfs.Transaction, _ *confinedfs.OutputLock) error {
			var (
				current    nativeV2BackupAuthority
				inspectErr error
			)
			if initial.AppliedAuthority != nil &&
				verifyNativeV2AppliedAuthorityUnchanged(ctx, tx, *initial.AppliedAuthority, nativeV2InspectionOptions{requireApply: true, backup: modernHomeBackupAdmitted(ctx)}) == nil {
				current, inspectErr = buildNativeV2BackupAuthorityFromApplied(workspace, *initial.AppliedAuthority)
			} else {
				current, inspectErr = inspectHomeBackupAuthorityForRequest(ctx, workspace, specFile)
			}
			if inspectErr != nil {
				return inspectErr
			}
			if !sameNativeV2BackupAuthority(initial, current) {
				return errors.New("native v2 backup authority changed while acquiring the output lock")
			}
			var stepErr error
			if result.Repository, stepErr = ensureBackupRepository(ctx, current); stepErr != nil {
				return stepErr
			}
			if result.Schedule, stepErr = ensureBackupSchedule(ctx, current); stepErr != nil {
				return &backupBaselineScheduleError{cause: stepErr}
			}
			return nil
		})
	})
	return result, err
}

func ensureBackupRepository(ctx context.Context, current nativeV2BackupAuthority) (string, error) {
	// The policy already names the volumes of own applications. The component
	// that reads them starts with those of the plan alone.
	if current.Policy.Source.CoreModuleRef != localbackuppolicy.JoinedCloudCoreModuleRef {
		volumes, err := ownapplication.BackupVolumeNames(current.WorkspaceRoot)
		if err != nil {
			return "", err
		}
		if err := nativehost.ReconcileOwnApplicationBackupMounts(ctx, current.WorkspaceRoot, volumes); err != nil {
			return "", err
		}
	}
	service, err := newNativeV2BackupService(current)
	if err != nil {
		return "", err
	}
	operationContext, cancel := nativeV2BackupOperationContext(ctx, backupLongOperationTimeout)
	defer cancel()
	input := backuplifecycle.ConfigureInput{
		OwnerRef: current.OwnerRef, AuthorityRef: current.AuthorityRef,
		Lineage: current.Lineage, PolicyArtifact: append([]byte(nil), current.PolicyArtifact...),
	}
	_, moved, err := service.Rebind(operationContext, input)
	switch {
	case err == nil && moved:
		return backupBaselineCarriedForward, nil
	case err == nil:
		return backupBaselineCurrent, nil
	case !errors.Is(err, os.ErrNotExist):
		return "", err
	}
	if _, err := service.Configure(operationContext, input); err != nil {
		return "", err
	}
	return backupBaselineConfigured, nil
}

func ensureBackupSchedule(ctx context.Context, current nativeV2BackupAuthority) (string, error) {
	existing, err := localbackupschedule.LoadAuthorization(current.WorkspaceRoot)
	known := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if known && existing.State == "disabled" {
		return backupBaselineOwnerStopped, nil
	}
	scheduler, request, binding, err := nativeBackupScheduleInputs(ctx, current)
	if err != nil {
		return "", err
	}
	if known && existing.State == "enabled" && reflect.DeepEqual(existing.Binding, binding) && scheduler.VerifyInstalled(request) == nil {
		if timer, statusErr := scheduler.Status(ctx, current.WorkspaceRoot); statusErr == nil && timer.Enabled && timer.Active {
			return backupBaselineCurrent, nil
		}
	}
	if err := scheduler.Available(ctx); err != nil {
		return "", err
	}
	_, err = activateNativeBackupSchedule(ctx, current, scheduler, request, binding, func() (localbackupschedule.Authorization, error) {
		return localbackupschedule.CarryForwardAuthorization(current.WorkspaceRoot, binding)
	})
	if err != nil {
		return "", err
	}
	if known {
		return backupBaselineCarriedForward, nil
	}
	return backupBaselineEnabled, nil
}

// runAutomaticBackupBaseline runs after a converged Apply, change-set apply or
// Advanced reconcile, beside the automatic owner setup. A failure never undoes
// the converged runtime: it is reported with its remedy, `stackkit status`
// repeats it, and the next Apply or timer run tries again.
func runAutomaticBackupBaseline(ctx context.Context, workspace string) {
	_ = runAutomaticBackupBaselineWithAuthority(ctx, workspace, nil)
}

func runAutomaticBackupBaselineWithAuthority(ctx context.Context, workspace string, preVerified *nativeV2AppliedAuthority) error {
	if strings.TrimSpace(lifecycleJoinOperation) != "" {
		// A joined child of an upgrade runs from a temporary copy of the target
		// release. The upgrade itself ensures the backup through the installed one.
		return nil
	}
	// The timer of the backup set up earlier may run a backup right now. It is
	// no reason to tell the owner that this server has none.
	var result backupBaselineResult
	wait := automaticOwnerSetupLockWait
	err := waitForNodeWriter(ctx, "the local backup", &wait, func() (err error) {
		result, err = ensureBackupBaselineWithAuthority(ctx, workspace, preVerified)
		return err
	})
	reportBackupBaseline(result, err)
	return err
}

// followUpgrade runs the set-up steps of a finished upgrade, as every other
// Apply does by itself: its own Apply ran as a joined child, inside a change
// that was not committed yet and from a temporary copy the backup timer cannot
// call. A command of the previous release cannot read the new generation. It
// lets the target release set the applications up and names the steps that
// update the command and start the backup. A change taken back needs the same,
// because its rollback applied anew.
//
// It returns the account of the application setup for data.lifecycle.
func followUpgrade(ctx context.Context, workspace, release string) *lifecycleTiersReport {
	record, found, err := lifecyclemutation.CompletedUpgrade(workspace)
	if runningRelease(release) || found && runningRelease(record.Target.Version) {
		lifecycle, err := followConvergedApply(ctx, workspace)
		if err != nil {
			printWarning("Upgrade post-apply outcome could not be completed: %v", err)
		}
		return lifecycle
	}
	if err == nil && !found {
		return nil // taken back; the previous release's command follows it up
	}
	pending := latestApplyLedger(workspace)
	if err == nil {
		err = setUpApplicationsAs(ctx, workspace, record.Target)
	}
	if err != nil {
		if pending != nil && pending.Overall == applyledger.OverallPendingPostApply {
			_, publishErr := updateApplyLedger(workspace, *pending, func(current applyledger.Ledger) (applyledger.Ledger, error) {
				if current.Overall != applyledger.OverallPendingPostApply {
					return current, nil
				}
				outcomes := append([]automaticOwnerSetupOutcome{globalPostApplyFailure("upgrade-owner-setup", err)}, pendingPostApplyGlobalHookOutcomes()...)
				return applyPostApplyOutcomesToLedger(current, outcomes), nil
			})
			err = errors.Join(err, publishErr)
		}
		printWarning("the update is complete, but not every application could be set up: %v; update this server's stackkit command and run `stackkit retry-appsetup --all`", err)
		return nil
	}
	return recordedLifecycleReport(workspace)
}

// followRecoveredUpgrade does the same for an operation that a recovery finished
// or whose rollback applied the previous release anew.
func followRecoveredUpgrade(ctx context.Context, workspace string, recovery publicUpgradeTransaction) *lifecycleTiersReport {
	switch {
	case recovery.Rollback.Status == publicUpgradeRollbackRestored:
		return followUpgrade(ctx, workspace, recovery.Rollback.PriorReleaseVersion)
	case recovery.Status == "succeeded":
		return followUpgrade(ctx, workspace, recovery.Target.ReleaseVersion)
	}
	return nil
}

// setUpApplicationsAs runs the application setup of the installed target release.
func setUpApplicationsAs(ctx context.Context, workspace string, target lifecyclemutation.ReleaseAuthority) error {
	receipt, err := forwardPublicUpgradeTargetReceipt(ctx, workspace, target)
	if err != nil {
		return err
	}
	return withPublicUpgradeInstalledExecutable(ctx, receipt, func(binary string) error {
		_, err := newPublicUpgradeTransactionRunner().Run(ctx, binary,
			append(publicUpgradeCommandPrefix(workspace, specFile), "retry-appsetup", "--all"), workspace)
		return err
	})
}

// runningRelease reports whether this command is the given public release.
func runningRelease(target string) bool {
	return strings.TrimPrefix(version, "v") == strings.TrimPrefix(target, "v")
}

func reportBackupBaseline(result backupBaselineResult, err error) {
	phase, label := "backup-configure", "configure the local backup"
	var scheduleErr *backupBaselineScheduleError
	if errors.As(err, &scheduleErr) {
		phase, label = "backup-schedule", "start the local backup schedule"
	}
	if err != nil && isModernCloudBackupError(err) {
		// Nothing to try again: the Cloud server of a Modern Homelab has no
		// local backup until B1.
		printWarning("%s", modernCloudBackupMessage)
		rolloutEvent(phase, "skipped", modernCloudBackupMessage, map[string]string{"reasonCode": reasonModernCloudBackupNotAvailable})
		return
	}
	if err != nil {
		printWarning("this server is not backed up by itself yet: %v; run `stackkit backup ensure` to try again", err)
		rolloutFailure(phase, fmt.Errorf("%s: %w", label, err))
		return
	}
	switch {
	case result.Repository == backupBaselineNoSource:
		return
	case result.Schedule == backupBaselineOwnerStopped:
		printWarning("%s", backupScheduleStoppedAttention)
	case result.Schedule == backupBaselineEnabled:
		printInfo("Backup is on: from now on this server takes its snapshots by itself.")
	}
	if result.changed() {
		rolloutEvent("backup-configure", "succeeded", "local backup follows the converged Apply", map[string]string{
			"repository": result.Repository, "schedule": result.Schedule,
		})
	}
}

const backupScheduleStoppedAttention = "Scheduled backups are off because the owner stopped them; turn them on again with `stackkit backup schedule enable --owner-approve`."

const backupScheduleMissingAttention = "No snapshot runs by itself because the backup schedule was not started; run `stackkit backup ensure` to start it and see the reason."

var backupEnsureCmd = &cobra.Command{
	Use:         "ensure",
	Short:       "Set up or repair the standard local backup",
	Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	Args:        cobra.NoArgs,
	Long: `Set up or repair the standard local backup of this server.

Every converged Apply does this by itself. The command configures the local
repository, starts the schedule of the applied Plan and carries both forward to
the current Apply and CLI. A server without any snapshot takes its first one
about ten minutes later. A schedule the owner stopped stays stopped.
After an update that the previous release's command ran, it also finishes the
setup of the applications.`,
	Example: `  # Set up the local backup, or repair it after a failed automatic setup
  stackkit backup ensure

  # The same, with the result as JSON
  stackkit backup ensure --json`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return machineAwareCommandError(cmd, runBackupEnsure(cmd))
	},
}

func init() {
	backupEnsureCmd.Flags().BoolVar(&backupOutputJSON, "json", false, "Emit stackkit.command-result/v1 JSON")
	backupCmd.AddCommand(backupEnsureCmd)
}

func runBackupEnsure(cmd *cobra.Command) error {
	result, err := ensureBackupBaseline(cmd.Context(), getWorkDir())
	if result.Repository == backupBaselineCarriedForward {
		// Nothing followed up the last Apply: a command of the previous release
		// ran the upgrade. Its person or the Guard runs this one next.
		var setupErr error
		if result.Lifecycle, setupErr = followConvergedApply(cmd.Context(), getWorkDir()); setupErr != nil {
			return errors.Join(err, setupErr)
		}
	}
	if err != nil {
		return err
	}
	if backupOutputJSON {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Local backup repository: %s\nLocal backup schedule: %s\n", result.Repository, result.Schedule)
	return err
}
