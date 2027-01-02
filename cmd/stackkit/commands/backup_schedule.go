package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/clibinding"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localbackupschedule"
	"github.com/spf13/cobra"
)

var backupRunScheduled bool

func init() {
	schedule := &cobra.Command{Use: "schedule", Short: "Control the local backup timer", Args: cobra.NoArgs}
	schedule.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
	schedule.PersistentFlags().BoolVar(&backupOutputJSON, "json", false, "Emit stackkit.command-result/v1 JSON")
	var enableApproved, disableApproved bool
	enable := &cobra.Command{Use: "enable", Short: "Turn scheduled backups on again after the owner stopped them", Args: cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		Long: `Turn scheduled backups on again after the owner stopped them.

Every converged Apply starts the schedule by itself and keeps it current, so
this command is only needed after 'stackkit backup schedule disable'.`,
		Example: `  # Start the backup timer of the applied plan again
  stackkit backup schedule enable --owner-approve`,
		RunE: func(cmd *cobra.Command, _ []string) error { return enableNativeBackupSchedule(cmd, enableApproved) }}
	enable.Flags().BoolVar(&enableApproved, "owner-approve", false, "Approve this exact Plan, CLI and local backup cadence")
	disable := &cobra.Command{Use: "disable", Short: "Stop scheduled backups until the owner turns them on again", Args: cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		Example: `  # Stop scheduled snapshots and revoke their authorization
  stackkit backup schedule disable --owner-approve`,
		RunE: func(cmd *cobra.Command, _ []string) error { return disableNativeBackupSchedule(cmd, disableApproved) }}
	disable.Flags().BoolVar(&disableApproved, "owner-approve", false, "Revoke local scheduled backup authority")
	status := &cobra.Command{Use: "status", Short: "Show timer, authorization and last scheduled snapshot separately", Args: cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		Example: `  # Show the timer, its authorization, and the last scheduled snapshot
  stackkit backup schedule status

  # The same status as JSON
  stackkit backup schedule status --json`,
		RunE: statusNativeBackupSchedule}
	schedule.AddCommand(enable, disable, status)
	backupCmd.AddCommand(schedule)
	backupRunCmd.Flags().BoolVar(&backupRunScheduled, "scheduled", false, "Execute only through the current signed local schedule authorization")
	originalRun := backupRunCmd.RunE
	backupRunCmd.RunE = func(cmd *cobra.Command, args []string) error {
		if backupRunScheduled && cmd.Flags().Changed("operation-id") {
			return errors.New("scheduled backup operation IDs are derived from the approved UTC slot")
		}
		if backupRunScheduled {
			last, state, err := awaitRunningChange(cmd.Context(), cmd.ErrOrStderr(), getWorkDir())
			if err != nil {
				return machineAwareCommandError(cmd, err)
			}
			if state != "" {
				return emitNativeV2BackupResult(cmd, nativeV2BackupRun, nativeBackupScheduleNoop{
					APIVersion: "stackkit.local-backup-scheduled-dispatch/v1", State: state, LastExecution: last,
				})
			}
		}
		if strings.TrimSpace(lifecycleJoinOperation) == "" {
			returned, err := settleInterruptedChangeBeforeBackup(cmd.Context(), getWorkDir())
			if err != nil {
				return machineAwareCommandError(cmd, err)
			}
			if returned != nil {
				cmd.SetContext(withBackupChangeReturn(cmd.Context(), returned))
			}
		}
		if backupRunScheduled {
			// Waiting for a change and settling one have limits of their own.
			localbackupschedule.LimitRun()
		}
		// A repository or schedule that did not follow the last Apply or upgrade
		// is repaired by the next run. The run decides on its own evidence, so a
		// failed repair is reported here and refused there.
		if strings.TrimSpace(lifecycleJoinOperation) == "" {
			if _, err := ensureBackupBaseline(cmd.Context(), getWorkDir()); err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "local backup not carried forward before this run: %v\n", err)
			}
		}
		if !backupRunScheduled {
			err := originalRun(cmd, args)
			var offsite *offsiteCopyError
			if err == nil || errors.As(err, &offsite) {
				// The local snapshot exists either way.
				followBackupWithCopies(cmd)
			}
			return err
		}
		if err := runNativeV2BackupRequest(cmd, nativeV2BackupRun, nativeV2BackupRequest{Scheduled: true}); err != nil {
			return err
		}
		writeScheduledRecoverySet(cmd)
		followBackupWithCopies(cmd)
		return nil
	}
}

// awaitRunningChange lets a change that runs on this server end before the
// timer's backup begins. An update or a rollout takes longer than the backup may
// wait for a lock, and it replaces what the backup would have read before.
//
// A state that is not empty ends the run without a backup. Without one that is
// due there is nothing to wait for, and the change starts the timer anew when it
// is done. A change that does not end is an error of this run, and systemd starts
// it again a minute later. After three such runs the backup is given up on
// record, and the run ends without an error so that systemd leaves it at that;
// the next change that ends well, or the next slot, begins anew.
func awaitRunningChange(ctx context.Context, notes io.Writer, workspace string) (last *localbackupschedule.ScheduledExecution, state string, err error) {
	deadline, slot := time.Now().Add(backupScheduledChangeWait), localbackupschedule.DueSlot(workspace)
	for announced := false; ; announced = true {
		running, err := lifecyclemutation.Running(workspace)
		if err != nil || !running {
			return nil, "", nil // Whatever is wrong, the run says itself.
		}
		if !announced {
			if last, nothingDue := localbackupschedule.NothingDue(workspace); nothingDue {
				return last, "no-snapshot-due", nil
			}
			if localbackupschedule.LoadChangeWait(workspace).GaveUp(workspace) {
				_, _ = fmt.Fprintln(notes, "the scheduled backup was given up, because a change of this server is still running")
				return nil, nativeBackupGaveUp, nil
			}
			_, _ = fmt.Fprintln(notes, "the scheduled backup waits until the running change of this server ends")
		}
		if time.Now().After(deadline) {
			waited := fmt.Sprintf("the scheduled backup did not start, because a change of this server has been running for more than %.0f hours", backupScheduledChangeWait.Hours())
			gaveUp, err := localbackupschedule.WaitedInVain(workspace, slot)
			if err != nil {
				return nil, "", fmt.Errorf("%s; that could not be recorded: %w", waited, err)
			}
			if gaveUp {
				_, _ = fmt.Fprintln(notes, waited+"; it is given up until a change ends or the next backup is due")
				return nil, nativeBackupGaveUp, nil
			}
			return nil, "", errors.New(waited + "; it is tried again in a minute")
		}
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		case <-time.After(backupRunLockPoll):
		}
	}
}

// nativeBackupGaveUp is the scheduled run that no longer waits for a change.
const nativeBackupGaveUp = "gave-up-waiting"

// writeScheduledRecoverySet keeps the Owner's recovery set as current as the
// scheduled backups (homelab identity target §9): after each scheduled
// snapshot it writes a new set, uploads it to the bound S3 backup target when
// there is one, and keeps the local copy otherwise. A failure is reported and
// leaves the snapshot result unchanged; the next slot writes again.
func writeScheduledRecoverySet(cmd *cobra.Command) {
	root := getWorkDir()
	status, err := identity.LoadRecoveryStatus(root)
	if err != nil || !status.Configured {
		return
	}
	destinations := recoverySetDestinations{}
	destinations.backupTarget = hasBackupTarget(cmd.Context())
	written, err := writeRecoverySetEverywhere(cmd.Context(), root, destinations, "")
	if err != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "scheduled recovery set not written: %v (retry: stackkit break-glass write)\n", err)
		return
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "scheduled recovery set written: %s %s\n", written.BundlePath, written.BackupTargetObject)
}

type nativeBackupScheduleStatus struct {
	APIVersion           string                             `json:"apiVersion"`
	Authorization        *localbackupschedule.Authorization `json:"authorization,omitempty"`
	AuthorizationCurrent bool                               `json:"authorizationCurrent"`
	Timer                *localbackupschedule.UnitStatus    `json:"timer,omitempty"`
	State                string                             `json:"state"`
	Reason               string                             `json:"reason,omitempty"`
	// ChangeReturn is the last interrupted change a backup settled, or tried to.
	ChangeReturn *backupChangeReturn `json:"changeReturn,omitempty"`
	// GaveUpWaiting is when a backup was last given up because a change did not
	// end. It is empty again after the next backup.
	GaveUpWaiting *time.Time `json:"gaveUpWaiting,omitempty"`
}

// nativeBackupNothingToProtect is the scheduled run of a server whose source
// policy names no volume.
const nativeBackupNothingToProtect = "nothing-to-protect"

type nativeBackupScheduleNoop struct {
	APIVersion      string                                  `json:"apiVersion"`
	State           string                                  `json:"state"`
	SnapshotCreated bool                                    `json:"snapshotCreated"`
	LastExecution   *localbackupschedule.ScheduledExecution `json:"lastExecution,omitempty"`
	ChangeReturn    *backupChangeReturn                     `json:"changeReturn,omitempty"`
}

func nativeBackupScheduleInputs(ctx context.Context, authority nativeV2BackupAuthority) (*localbackupschedule.Scheduler, localbackupschedule.RenderRequest, localbackupschedule.AuthorizationBinding, error) {
	if (authority.AppliedAuthority == nil && authority.Retained == nil) || authority.Policy.Schedule == nil {
		return nil, localbackupschedule.RenderRequest{}, localbackupschedule.AuthorizationBinding{}, errors.New("local scheduling requires a signed native Apply with CUE backup schedule intent")
	}
	// After an update this still is the release before. Homelab or the person
	// replaces the file, and the first run of the timer carries its new version and
	// checksum forward before it takes the snapshot.
	cli, err := clibinding.BindInstalled(ctx, version, gitCommit)
	if err != nil {
		return nil, localbackupschedule.RenderRequest{}, localbackupschedule.AuthorizationBinding{}, err
	}
	specPath, _, _, err := config.NewLoader(authority.WorkspaceRoot).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return nil, localbackupschedule.RenderRequest{}, localbackupschedule.AuthorizationBinding{}, err
	}
	scheduler := localbackupschedule.New(localbackupschedule.Options{})
	request := localbackupschedule.RenderRequest{WorkspacePath: authority.WorkspaceRoot, SpecPath: specPath, Schedule: *authority.Policy.Schedule, CLI: cli}
	units, err := scheduler.Render(request)
	if err != nil {
		return nil, localbackupschedule.RenderRequest{}, localbackupschedule.AuthorizationBinding{}, err
	}
	binding := localbackupschedule.AuthorizationBinding{
		OwnerRef: authority.OwnerRef, AuthorityRef: authority.AuthorityRef, Lineage: authority.Lineage,
		PolicyDigest: authority.PolicyDigest, WorkspaceRoot: authority.WorkspaceRoot, SpecPath: specPath,
		ProcessUID: units.ProcessUID, CLI: cli.Identity(), Schedule: *authority.Policy.Schedule,
		UnitName: units.Names.Timer, UnitDigest: units.Digest(),
	}
	return scheduler, request, binding, nil
}

func enableNativeBackupSchedule(cmd *cobra.Command, ownerApproved bool) error {
	if !ownerApproved {
		return errors.New("backup schedule enable requires --owner-approve")
	}
	ctx, workspace := admitModernHomeBackup(cmd.Context()), getWorkDir()
	initial, err := inspectHomeBackupAuthorityForRequest(ctx, workspace, specFile)
	if err != nil {
		return err
	}
	var result localbackupschedule.Authorization
	err = withLifecycleMutation(workspace, "backup schedule enable", func() error {
		return withArchitectureV2OutputLock(workspace, initial.OutputRoot, func(_ *confinedfs.Transaction, _ *confinedfs.OutputLock) error {
			current, err := inspectHomeBackupAuthorityForRequest(ctx, workspace, specFile)
			if err != nil {
				return err
			}
			if !sameNativeV2BackupAuthority(initial, current) {
				return errors.New("backup schedule authority changed while acquiring the output lock")
			}
			scheduler, request, binding, err := nativeBackupScheduleInputs(ctx, current)
			if err != nil {
				return err
			}
			result, err = activateNativeBackupSchedule(ctx, current, scheduler, request, binding, func() (localbackupschedule.Authorization, error) {
				return localbackupschedule.PrepareAuthorization(workspace, binding, ownerApproved)
			})
			return err
		})
	})
	if err != nil {
		return err
	}
	return emitNativeBackupSchedule(cmd, "enabled", result)
}

// activateNativeBackupSchedule brings one prepared schedule into force under
// the caller's lifecycle and output locks. An activation that stops halfway
// leaves the authorization prepared: a prepared schedule never dispatches a
// snapshot, it is not mistaken for one the Owner stopped, and the next Apply,
// timer run or `stackkit backup ensure` completes it.
func activateNativeBackupSchedule(
	ctx context.Context,
	current nativeV2BackupAuthority,
	scheduler *localbackupschedule.Scheduler,
	request localbackupschedule.RenderRequest,
	binding localbackupschedule.AuthorizationBinding,
	prepare func() (localbackupschedule.Authorization, error),
) (localbackupschedule.Authorization, error) {
	// The existing lifecycle checks current repository configuration and
	// source custody. A timer cannot turn an unconfigured backup green.
	repositoryResult, err := continueNativeV2Backup(ctx, nativeV2BackupStatus, current, nativeV2BackupRequest{})
	if err != nil {
		return localbackupschedule.Authorization{}, err
	}
	repositoryStatus, ok := repositoryResult.(backuplifecycle.RepositoryStatus)
	if !ok || !repositoryStatus.Ready {
		return localbackupschedule.Authorization{}, errors.New("backup repository is not ready for scheduled snapshots")
	}
	if _, err := prepare(); err != nil {
		return localbackupschedule.Authorization{}, err
	}
	if _, err := scheduler.Install(ctx, request); err != nil {
		return localbackupschedule.Authorization{}, err
	}
	if err := scheduler.Enable(ctx, request); err != nil {
		return localbackupschedule.Authorization{}, err
	}
	authorization, err := localbackupschedule.ActivateAuthorization(current.WorkspaceRoot, binding)
	if err == nil && !backupRunScheduled {
		// A backup that keeps failing must still end after three starts, so a run
		// of the timer never clears its own count.
		scheduler.ClearStarts(ctx, request.WorkspacePath)
	}
	return authorization, err
}

func disableNativeBackupSchedule(cmd *cobra.Command, ownerApproved bool) error {
	if !ownerApproved {
		return errors.New("backup schedule disable requires --owner-approve")
	}
	workspace := getWorkDir()
	var result localbackupschedule.Authorization
	err := withLifecycleMutation(workspace, "backup schedule disable", func() error {
		var revokeErr error
		result, revokeErr = localbackupschedule.DisableAuthorization(workspace, ownerApproved)
		if revokeErr != nil {
			revokeErr = fmt.Errorf("revoke backup schedule authorization: %w", revokeErr)
		}
		// Stop future timer dispatch even if the signed authorization cannot
		// be updated. Neither independent failure may suppress the other action.
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		timerErr := localbackupschedule.New(localbackupschedule.Options{}).Disable(cleanupCtx, workspace)
		return errors.Join(revokeErr, timerErr)
	})
	if err != nil {
		return fmt.Errorf("backup schedule disable is incomplete: %w", err)
	}
	return emitNativeBackupSchedule(cmd, "disabled", result)
}

func statusNativeBackupSchedule(cmd *cobra.Command, _ []string) error {
	ctx, workspace := admitModernHomeBackup(cmd.Context()), getWorkDir()
	result := nativeBackupScheduleStatus{APIVersion: "stackkit.local-backup-schedule-status/v1", State: "not-configured", ChangeReturn: lastBackupChangeReturn(workspace), GaveUpWaiting: localbackupschedule.LoadChangeWait(workspace).GaveUpAt}
	record, err := localbackupschedule.LoadAuthorization(workspace)
	if errors.Is(err, os.ErrNotExist) {
		return emitNativeBackupSchedule(cmd, result.State, result)
	}
	if err != nil {
		return err
	}
	result.Authorization, result.State = &record, record.State
	if status, err := localbackupschedule.New(localbackupschedule.Options{}).Status(ctx, workspace); err == nil {
		result.Timer = &status
	} else {
		result.Reason = "timer-unavailable"
	}
	if current, err := inspectHomeBackupAuthorityForRequest(ctx, workspace, specFile); err == nil {
		if scheduler, request, binding, err := nativeBackupScheduleInputs(ctx, current); err == nil && reflect.DeepEqual(binding, record.Binding) {
			result.AuthorizationCurrent = true
			if err := scheduler.VerifyInstalled(request); err != nil {
				result.AuthorizationCurrent = false
				if result.Reason == "" {
					result.Reason = "timer-artifact-drift"
				}
			}
		}
	}
	if !result.AuthorizationCurrent && result.Reason == "" {
		result.Reason = "local-authority-changed"
	}
	return emitNativeBackupSchedule(cmd, result.State, result)
}

// authorizeScheduledNativeBackup runs only after the common lifecycle/output
// locks and current backup authority have been acquired. It never calls Kopia.
func authorizeScheduledNativeBackup(ctx context.Context, current nativeV2BackupAuthority) (localbackupschedule.Authorization, bool, error) {
	scheduler, request, binding, err := nativeBackupScheduleInputs(ctx, current)
	if err != nil {
		return localbackupschedule.Authorization{}, false, err
	}
	if err := scheduler.VerifyInstalled(request); err != nil {
		return localbackupschedule.Authorization{}, false, err
	}
	return localbackupschedule.BeginScheduledAttempt(current.WorkspaceRoot, binding)
}

func completeScheduledNativeBackup(current nativeV2BackupAuthority, record localbackupschedule.Authorization, result any) error {
	anchor, ok := result.(backuplifecycle.SnapshotAnchor)
	if !ok {
		return errors.New("scheduled backup returned no signed snapshot anchor")
	}
	_, err := localbackupschedule.CompleteScheduledAttempt(current.WorkspaceRoot, record.Binding, anchor)
	return err
}

func emitNativeBackupSchedule(cmd *cobra.Command, state string, result any) error {
	if backupOutputJSON {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Local backup schedule: %s\n", state)
	if status, ok := result.(nativeBackupScheduleStatus); ok {
		if status.Reason != "" {
			fmt.Fprintf(cmd.OutOrStdout(), "Attention: %s\n", status.Reason)
		}
		if status.Timer != nil {
			fmt.Fprintf(cmd.OutOrStdout(), "Timer: %s / %s\n", status.Timer.EnabledState, status.Timer.ActiveState)
		}
		if status.Authorization != nil && status.Authorization.Execution != nil {
			execution := status.Authorization.Execution
			fmt.Fprintf(cmd.OutOrStdout(), "Last scheduled attempt: %s (%s)\n", execution.State, execution.Slot.Format(time.RFC3339))
			if execution.SnapshotAnchorID != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "Snapshot receipt: %s\n", execution.SnapshotAnchorID)
			}
		} else {
			fmt.Fprintln(cmd.OutOrStdout(), "Scheduled snapshot receipt: unverified")
		}
		if status.GaveUpWaiting != nil {
			fmt.Fprintf(cmd.OutOrStdout(), "Last backup given up at %s: a change of this server did not end\n", status.GaveUpWaiting.Format(time.RFC3339))
		}
		if returned := status.ChangeReturn; returned != nil {
			fmt.Fprintf(cmd.OutOrStdout(), "Interrupted change %s: %s\n", returned.OperationID, returned.describe())
		}
	}
	return nil
}
