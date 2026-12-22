package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localbackupschedule"
	"github.com/kombifyio/stackkits/internal/logging"
	"github.com/kombifyio/stackkits/internal/releaseindex"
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
	if ctx == nil {
		ctx = context.Background()
	}
	result := backupBaselineResult{APIVersion: backupBaselineAPIVersion, Repository: backupBaselineNoSource, Schedule: backupBaselineNoSource}
	initial, err := inspectNativeV2BackupAuthority(ctx, workspace, specFile)
	if errors.Is(err, errBackupSourceAbsent) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	err = withLifecycleMutation(workspace, "backup ensure", func() error {
		return withArchitectureV2OutputLock(workspace, initial.OutputRoot, func(_ *confinedfs.Transaction, _ *confinedfs.OutputLock) error {
			current, inspectErr := inspectNativeV2BackupAuthority(ctx, workspace, specFile)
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
	if strings.TrimSpace(lifecycleJoinOperation) != "" {
		// A joined child of an upgrade runs from a temporary copy of the target
		// release. The upgrade itself ensures the backup through the installed one.
		return
	}
	result, err := ensureBackupBaseline(ctx, workspace)
	reportBackupBaseline(result, err)
}

// ensureBackupAfterUpgrade lets the installed target release carry the local
// backup forward. Its Apply ran as a joined child from a temporary copy, and
// the timer has to call the installed CLI, so only that CLI can bind it. The
// upgrade is already committed and verified; a failure is reported and the
// next Apply or timer run tries again.
func ensureBackupAfterUpgrade(ctx context.Context, workspace string, receipt releaseindex.Receipt) {
	installed := filepath.Join(receipt.InstallDir, executorRecoveryBinaryPath(receipt.Platform))
	args := append(publicUpgradeCommandPrefix(workspace, specFile), "backup", "ensure")
	output, err := exec.CommandContext(ctx, installed, args...).CombinedOutput() // #nosec G204 -- the verified installed release of this upgrade; no PATH lookup or shell.
	if err == nil {
		return
	}
	detail := strings.TrimSpace(logging.RedactText(string(output)))
	if detail == "" {
		detail = err.Error()
	}
	printWarning("the upgrade succeeded, but its local backup was not carried forward: %s; run `%s backup ensure` in %s", detail, installed, workspace)
	rolloutFailure("backup-configure", fmt.Errorf("carry the local backup forward after the upgrade: %w", err))
}

func reportBackupBaseline(result backupBaselineResult, err error) {
	phase, label := "backup-configure", "configure the local backup"
	var scheduleErr *backupBaselineScheduleError
	if errors.As(err, &scheduleErr) {
		phase, label = "backup-schedule", "start the local backup schedule"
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
about ten minutes later. A schedule the owner stopped stays stopped.`,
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
	if err != nil {
		return err
	}
	if backupOutputJSON {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Local backup repository: %s\nLocal backup schedule: %s\n", result.Repository, result.Schedule)
	return err
}
