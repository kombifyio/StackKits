package commands

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localbackupruntime"
	"github.com/spf13/cobra"
)

type nativeV2BackupOperation string

const (
	nativeV2BackupConfigure nativeV2BackupOperation = "configure"
	nativeV2BackupStatus    nativeV2BackupOperation = "status"
	nativeV2BackupRun       nativeV2BackupOperation = "run"
	nativeV2BackupRestore   nativeV2BackupOperation = "restore"
	nativeV2BackupAbandon   nativeV2BackupOperation = "restore-abandon"
)

type nativeV2BackupContinuation func(
	context.Context,
	nativeV2BackupOperation,
	nativeV2BackupAuthority,
	nativeV2BackupRequest,
) (any, error)

type nativeV2BackupRequest struct {
	OperationID      string
	SnapshotAnchorID string
	OwnerApproved    bool
	Scheduled        bool
}

var (
	continueNativeV2Backup                   nativeV2BackupContinuation = continueNativeV2BackupProduction
	inspectNativeV2BackupAuthorityForRequest                            = inspectNativeV2BackupAuthority
	inspectHomeBackupAuthorityForRequest                                = inspectHomeBackupAuthority
)

var nativeV2BackupOperationIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
var nativeV2BackupDigestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func runNativeV2BackupCommand(cmd *cobra.Command, operation nativeV2BackupOperation, requestedOperationID string) error {
	return runNativeV2BackupRequest(cmd, operation, nativeV2BackupRequest{OperationID: requestedOperationID})
}

func runNativeV2BackupRestoreCommand(
	cmd *cobra.Command,
	snapshotAnchorID string,
	requestedOperationID string,
	ownerApproved bool,
) error {
	return runNativeV2BackupRequest(cmd, nativeV2BackupRestore, nativeV2BackupRequest{
		OperationID:      requestedOperationID,
		SnapshotAnchorID: strings.TrimSpace(snapshotAnchorID),
		OwnerApproved:    ownerApproved,
	})
}

func runNativeV2BackupRestoreAbandonCommand(
	cmd *cobra.Command,
	operationID string,
	ownerApproved bool,
) error {
	return runNativeV2BackupRequest(cmd, nativeV2BackupAbandon, nativeV2BackupRequest{
		OperationID:   strings.TrimSpace(operationID),
		OwnerApproved: ownerApproved,
	})
}

const (
	backupRunLockWait = 10 * time.Minute
	// The backup of a timer run has 14 minutes in all, and the service starts
	// again on failure.
	backupScheduledLockWait = 3 * time.Minute
	// backupScheduledChangeWait outlasts an update that downloads every image
	// anew. A run that still finds the server busy starts again a minute later.
	backupScheduledChangeWait = 2 * time.Hour
	backupRunLockPoll         = 5 * time.Second
)

// retryWhileNodeBusy repeats run while another writer holds a node lock and run
// had not started its work.
func retryWhileNodeBusy(ctx context.Context, wait, poll time.Duration, run func() (started bool, err error)) error {
	deadline := time.Now().Add(wait)
	for {
		started, err := run()
		if started || !errors.Is(err, confinedfs.ErrOutputLockBusy) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(poll):
		}
	}
}

func normalizeNativeV2BackupOperationID(operation nativeV2BackupOperation, requested string) (string, error) {
	if operation != nativeV2BackupRun && operation != nativeV2BackupRestore && operation != nativeV2BackupAbandon {
		return "", nil
	}
	requested = strings.TrimSpace(requested)
	if requested == "" {
		if operation == nativeV2BackupAbandon {
			return "", errors.New("restore abandonment requires an exact --operation-id")
		}
		random := make([]byte, 8)
		if _, err := rand.Read(random); err != nil {
			return "", fmt.Errorf("generate backup operation ID: %w", err)
		}
		prefix := "backup-"
		if operation == nativeV2BackupRestore {
			prefix = "restore-"
		}
		requested = prefix + time.Now().UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(random)
	}
	if !nativeV2BackupOperationIDPattern.MatchString(requested) {
		return "", errors.New("--operation-id must be 1-128 portable non-secret characters")
	}
	return requested, nil
}

func emitNativeV2BackupResult(cmd *cobra.Command, operation nativeV2BackupOperation, result any) error {
	if backupOutputJSON {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	if noop, ok := result.(nativeBackupScheduleNoop); ok {
		reason := "the approved schedule has no pending UTC slot"
		if noop.State == nativeBackupNothingToProtect {
			reason = "this server runs no application with data"
		}
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "No new snapshot: %s.\n", reason)
		return err
	}
	if retained, ok := result.(retainedBackupStatus); ok {
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Warning: %s (%s)\nShowing backups for the last verified Apply.\n", retained.Warning.Message, retained.Warning.ReasonCode); err != nil {
			return err
		}
		result = backupStatusWithOffsite{RepositoryStatus: retained.RepositoryStatus, Offsite: retained.Offsite, RecoveryReceipts: retained.RecoveryReceipts}
	}
	if status, ok := result.(backupStatusWithOffsite); operation == nativeV2BackupStatus && ok {
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Repository ready: %t\nConsistency: %s\n", status.Ready, status.Consistency); err != nil {
			return err
		}
		if coverage := status.Coverage; coverage != nil {
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Recovery mode: %s\nSelected source volumes: %s\nPolicy exclusions: %s\nIndependent off-host recovery: %s\nApplication data/client recovery: %s\n",
				coverage.RecoveryMode, strings.Join(coverage.ManagedVolumeNames, ", "), strings.Join(coverage.ExcludePaths, ", "),
				coverage.OffHostRecovery, coverage.ApplicationRecovery); err != nil {
				return err
			}
		}
		if status.History != nil {
			if status.History.Issue != "" {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "History: %s\n", status.History.Issue); err != nil {
					return err
				}
			}
			if len(status.History.RecoveryPoints) != 0 {
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), "Recovery points (their content is checked before a restore):"); err != nil {
					return err
				}
				for _, point := range status.History.RecoveryPoints {
					plan := "historical plan"
					if point.CurrentPlan {
						plan = "current plan"
					}
					if point.Unchecked {
						plan += ", not checked"
					}
					if _, err := fmt.Fprintf(cmd.OutOrStdout(), "  %s  %s  [%s, %s]\n",
						point.RecordedAt.Format(time.RFC3339), point.EvidenceID, plan, point.State); err != nil {
						return err
					}
				}
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), "Select a point with: stackkit backup restore <snapshot-anchor-id> --owner-approve"); err != nil {
					return err
				}
			}
			for _, event := range []struct {
				label string
				age   backuplifecycle.EvidenceAge
			}{{"Snapshot receipt", status.History.Snapshot}, {"Staged restore receipt", status.History.StagedRestore}} {
				text := event.age.State
				if event.age.RecordedAt != nil {
					text += " at " + event.age.RecordedAt.Format(time.RFC3339)
					if !event.age.CurrentPlan {
						text += " [historical plan]"
					}
				}
				if event.age.AgeSeconds != nil {
					text += fmt.Sprintf(" (%s ago)", (time.Duration(*event.age.AgeSeconds) * time.Second).String())
				}
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", event.label, text); err != nil {
					return err
				}
			}
			if availability := status.History.Availability; availability != nil {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Snapshot manifest: %s", availability.State); err != nil {
					return err
				}
				if availability.Reason != "" {
					if _, err := fmt.Fprintf(cmd.OutOrStdout(), " (%s)", availability.Reason); err != nil {
						return err
					}
				}
				if _, err := fmt.Fprintln(cmd.OutOrStdout()); err != nil {
					return err
				}
			}
			for _, objective := range status.History.RecoveryObjectives {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Recovery objective %s: snapshot age %s (limit %ds); application recovery %s (limit %ds)\n",
					objective.BindingRef, objective.DataLoss.State, objective.DataLoss.LimitSeconds,
					objective.RecoveryTime.State, objective.RecoveryTime.LimitSeconds); err != nil {
					return err
				}
			}
		}
		if offsite := status.Offsite; offsite != nil {
			text := "no copy yet"
			if offsite.State != "" {
				text = offsite.State + " at " + offsite.Time.Format(time.RFC3339)
			}
			if offsite.Reason != "" {
				text += " (" + offsite.Reason + ")"
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Off-site copy: %s\n", text); err != nil {
				return err
			}
		}
		if err := printRecoveryReceipts(cmd.OutOrStdout(), status.RecoveryReceipts); err != nil {
			return err
		}
		_, err := fmt.Fprintln(cmd.OutOrStdout(), "A recorded receipt or present manifest does not prove complete backup content or successful application recovery.")
		return err
	}
	if copied, ok := result.(backupRunResult); ok && copied.Offsite != nil {
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "Native v2 backup %s completed\nOff-site copy: %s (%s)\n", operation, copied.Offsite.State, copied.Offsite.Consistency)
		return err
	}
	if restored, ok := result.(backuplifecycle.RestoreResult); ok && operation == nativeV2BackupRestore {
		// The staged copy is not live yet. Without this ID the owner could not
		// take the step that brings the data back.
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "The backup is checked and ready beside the live data; nothing has changed yet.\nBring it back with: stackkit backup restore activate %s --owner-approve\nOne application only: add --workload <name>\n", restored.ID)
		return err
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "Native v2 backup %s completed\n", operation)
	return err
}

// backupStatusWithOffsite adds the copy in an attached store, when there is one.
type backupStatusWithOffsite struct {
	backuplifecycle.RepositoryStatus
	Offsite *attachedCopyStatus `json:"offsite,omitempty"`
	// RecoveryReceipts say for each kind of data what a restore brings back.
	RecoveryReceipts *localbackupruntime.RecoveryReceipts `json:"recoveryReceipts,omitempty"`
}

type retainedBackupStatus struct {
	backuplifecycle.RepositoryStatus
	Offsite          *attachedCopyStatus                  `json:"offsite,omitempty"`
	RecoveryReceipts *localbackupruntime.RecoveryReceipts `json:"recoveryReceipts,omitempty"`
	AppliedPlanHash  string                               `json:"appliedPlanHash"`
	Warning          retainedBackupWarning                `json:"warning"`
}

type retainedBackupWarning struct {
	ReasonCode       string   `json:"reasonCode"`
	Message          string   `json:"message"`
	AccessPolicyRefs []string `json:"accessPolicyRefs,omitempty"`
}
