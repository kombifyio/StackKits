package commands

import (
	"context"
	"errors"
	"os"
	"reflect"

	"github.com/kombifyio/stackkits/internal/backuplifecycle"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localbackupschedule"
)

// architectureV2BackupStatus is the additive `backup` projection of
// `stackkit status`. Backup is a baseline of every server, so any state in
// which this server does not back itself up is an attention with its remedy.
// It reads the configuration, the schedule and the copy on a connected drive
// without touching Kopia. Every Apply carries configuration and schedule
// forward; `stale` therefore means that this step failed.
type architectureV2BackupStatus struct {
	APIVersion string `json:"apiVersion"`
	// Configuration: not-configured, bound, stale or unavailable.
	Configuration string `json:"configuration"`
	// Schedule: not-configured, prepared, enabled, disabled, stale or
	// unavailable.
	Schedule string `json:"schedule"`
	// DriveCopy is the second copy on a drive the owner connected.
	DriveCopy *driveCopyStatus `json:"driveCopy,omitempty"`
	// Photos are copied on their own, because a library can be larger than
	// everything else on the server.
	Photos *photoCopiesResult `json:"photos,omitempty"`
	// Attention carries the exact commands that resolve a state in which this
	// server is not backed up.
	Attention []string `json:"attention,omitempty"`
	// Reason explains an unavailable axis; never an owner secret.
	Reason string `json:"reason,omitempty"`
}

const (
	architectureV2BackupStatusAPIVersion = "stackkit.backup-binding-status/v1"
	backupBindingNotConfigured           = "not-configured"
	backupBindingBound                   = "bound"
	backupBindingStale                   = "stale"
	backupBindingUnavailable             = "unavailable"
)

// readArchitectureV2BackupStatus never makes status unavailable: a workspace
// without backup authority (no Apply yet, or a kit without a local Kopia
// policy) reports nil unless a configuration or schedule record exists that
// the owner should know about.
func readArchitectureV2BackupStatus(ctx context.Context, workspace string) *architectureV2BackupStatus {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = admitModernHomeBackup(ctx)
	authority, authorityErr := inspectHomeBackupAuthority(ctx, workspace, specFile)
	schedule, scheduleErr := localbackupschedule.LoadAuthorization(workspace)
	result := buildArchitectureV2BackupStatus(ctx, workspace, authority, authorityErr, schedule, scheduleErr)
	if result != nil && authorityErr == nil {
		copied := readDriveCopyStatus(workspace, scheduleMaximumCopyAge(authority.Policy.Schedule))
		if copied.State != driveCopyNotSelected || authority.Policy.SourceProjection().CoreModuleRef != localbackuppolicy.CloudCoreModuleRef {
			// A rented server has no drive the owner could connect.
			result.DriveCopy = &copied
		}
		if photos := readPhotoCopies(workspace, authority.Policy); len(photos.Photos) != 0 {
			result.Photos = &photos
		}
	}
	return result
}

func buildArchitectureV2BackupStatus(
	ctx context.Context,
	workspace string,
	authority nativeV2BackupAuthority,
	authorityErr error,
	schedule localbackupschedule.Authorization,
	scheduleErr error,
) *architectureV2BackupStatus {
	result := &architectureV2BackupStatus{
		APIVersion:    architectureV2BackupStatusAPIVersion,
		Configuration: backupBindingUnavailable,
		Schedule:      backupBindingUnavailable,
	}
	hasSchedule := scheduleErr == nil
	if cloud := (*modernCloudBackupError)(nil); errors.As(authorityErr, &cloud) {
		result.Reason = modernCloudBackupMessage
		result.Attention = cloud.Guidance()
		return result
	}
	if authorityErr != nil {
		if !hasSchedule && errors.Is(scheduleErr, os.ErrNotExist) {
			return nil
		}
		result.Reason = "backup authority unavailable: " + backupRefusalText(authorityErr)
	} else {
		input := backuplifecycle.StatusInput{
			OwnerRef: authority.OwnerRef, AuthorityRef: authority.AuthorityRef,
			Lineage: authority.Lineage, PolicyArtifact: append([]byte(nil), authority.PolicyArtifact...),
		}
		var stale *backuplifecycle.ConfigurationBindingError
		switch _, err := backuplifecycle.InspectConfigurationBinding(authority.WorkspaceRoot, input); {
		case err == nil:
			result.Configuration = backupBindingBound
		case errors.Is(err, os.ErrNotExist):
			result.Configuration = backupBindingNotConfigured
			result.Attention = append(result.Attention, (&backuplifecycle.NotConfiguredError{}).Guidance()...)
		case errors.As(err, &stale):
			result.Configuration = backupBindingStale
			result.Attention = append(result.Attention, stale.Guidance()[0])
		default:
			result.Reason = "backup configuration unavailable: " + err.Error()
		}
	}
	switch {
	case hasSchedule:
		result.Schedule = schedule.State
		if authorityErr != nil {
			break
		}
		if schedule.State == "disabled" {
			result.Attention = append(result.Attention, backupScheduleStoppedAttention)
			break
		}
		if !scheduleBindingFollowsAuthority(ctx, authority, schedule.Binding) {
			result.Schedule = backupBindingStale
			result.Attention = append(result.Attention, (&localbackupschedule.StaleAuthorizationError{}).Guidance()...)
			break
		}
		if schedule.State != "enabled" {
			// Prepared, but its timer never started.
			result.Attention = append(result.Attention, backupScheduleMissingAttention)
		}
	case errors.Is(scheduleErr, os.ErrNotExist):
		result.Schedule = backupBindingNotConfigured
		if result.Configuration == backupBindingBound {
			result.Attention = append(result.Attention, backupScheduleMissingAttention)
		}
	default:
		if result.Reason == "" {
			result.Reason = "backup schedule authorization unavailable: " + scheduleErr.Error()
		}
	}
	return result
}

// scheduleBindingFollowsAuthority compares the approved schedule binding with
// the current authority. The Apply lineage and policy digest are always
// comparable; the packaged-CLI identity is compared only when this process
// is that packaged CLI, which is the case on a host and never in a dev build.
func scheduleBindingFollowsAuthority(ctx context.Context, current nativeV2BackupAuthority, approved localbackupschedule.AuthorizationBinding) bool {
	if !reflect.DeepEqual(approved.Lineage, current.Lineage) || approved.PolicyDigest != current.PolicyDigest {
		return false
	}
	if _, _, binding, err := nativeBackupScheduleInputs(ctx, current); err == nil {
		return reflect.DeepEqual(binding, approved)
	}
	return true
}
