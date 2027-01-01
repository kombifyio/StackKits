package localbackupschedule

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
)

// Disable idempotently disables and stops the workspace timer. Unit files are
// retained for an explicit re-enable or a later owner-authorized replacement.
func (s *Scheduler) Disable(ctx context.Context, workspace string) error {
	if err := s.requireSystemd(ctx); err != nil {
		return err
	}
	names, servicePath, timerPath, err := s.unitPaths(workspace)
	if err != nil {
		return err
	}
	if err := verifyOwnedUnitFiles(workspace, names, servicePath, timerPath); err != nil {
		return err
	}
	if _, err := s.run(ctx, "systemctl", "disable", "--now", names.Timer); err != nil {
		status, statusErr := s.statusForUnits(ctx, names)
		if statusErr == nil && !status.Enabled && !status.Active {
			return nil
		}
		return fmt.Errorf("disable local backup timer: %w", err)
	}
	status, err := s.statusForUnits(ctx, names)
	if err != nil {
		return err
	}
	if status.Enabled || status.Active {
		return errors.New("local backup timer remained enabled or active after disable")
	}
	return nil
}

// ClearStarts forgets how often the backup of the workspace was started lately,
// and how often it waited in vain. Every change of the server sets the timer up
// again, and each time that starts one more run; without this, a few changes
// within an hour use up the starts systemd allows, and the backup that is due
// does not run. Call it only when the schedule is in force again. A failure
// changes nothing about the schedule.
func (s *Scheduler) ClearStarts(ctx context.Context, workspace string) {
	forgetChangeWait(workspace)
	if names, err := UnitNamesForWorkspace(workspace); err == nil {
		_, _ = s.run(ctx, "systemctl", "reset-failed", names.Service)
	}
}

// CheckRemoveAccess verifies before destructive teardown whether this process
// has the host privileges and systemd access needed to remove any existing
// workspace-owned backup systemd unit files. It returns nil on non-Linux hosts
// using the default unit directory or when neither unit file exists.
func (s *Scheduler) CheckRemoveAccess(ctx context.Context, workspace string) error {
	if s == nil {
		return errors.New("local backup scheduler is not configured")
	}
	if runtime.GOOS != "linux" && s.unitDirectory == defaultUnitDirectory {
		return nil
	}
	names, servicePath, timerPath, err := s.unitPaths(workspace)
	if err != nil {
		return err
	}
	_, serviceStatErr := os.Lstat(servicePath)
	_, timerStatErr := os.Lstat(timerPath)
	if errors.Is(serviceStatErr, os.ErrNotExist) && errors.Is(timerStatErr, os.ErrNotExist) {
		return nil
	}
	if serviceStatErr != nil && !errors.Is(serviceStatErr, os.ErrNotExist) {
		return serviceStatErr
	}
	if timerStatErr != nil && !errors.Is(timerStatErr, os.ErrNotExist) {
		return timerStatErr
	}
	if s.unitDirectory == defaultUnitDirectory && os.Geteuid() != 0 {
		return errors.New("removing local backup systemd units requires root; rerun with sudo")
	}
	if err := s.requireSystemd(ctx); err != nil {
		return err
	}
	return verifyOwnedUnitFiles(workspace, names, servicePath, timerPath)
}

// Remove idempotently disables, stops, and deletes the workspace-owned systemd
// backup timer and service units. It returns nil on non-Linux hosts using the
// default unit directory or when neither unit file exists, and refuses to touch
// foreign unit files lacking this workspace's marker. Callers are responsible
// for revoking any workspace backup schedule authorization alongside removal.
func (s *Scheduler) Remove(ctx context.Context, workspace string) error {
	if s == nil {
		return errors.New("local backup scheduler is not configured")
	}
	if runtime.GOOS != "linux" && s.unitDirectory == defaultUnitDirectory {
		return nil
	}
	names, servicePath, timerPath, err := s.unitPaths(workspace)
	if err != nil {
		return err
	}
	_, serviceStatErr := os.Lstat(servicePath)
	_, timerStatErr := os.Lstat(timerPath)
	if errors.Is(serviceStatErr, os.ErrNotExist) && errors.Is(timerStatErr, os.ErrNotExist) {
		return nil
	}
	if serviceStatErr != nil && !errors.Is(serviceStatErr, os.ErrNotExist) {
		return serviceStatErr
	}
	if timerStatErr != nil && !errors.Is(timerStatErr, os.ErrNotExist) {
		return timerStatErr
	}
	if s.unitDirectory == defaultUnitDirectory && os.Geteuid() != 0 {
		return errors.New("removing local backup systemd units requires root; rerun with sudo")
	}
	if err := s.requireSystemd(ctx); err != nil {
		return err
	}
	if err := verifyOwnedUnitFiles(workspace, names, servicePath, timerPath); err != nil {
		return err
	}
	_, disableErr := s.run(ctx, "systemctl", "disable", "--now", names.Timer)
	_, _ = s.run(ctx, "systemctl", "stop", names.Service)
	if err := os.Remove(timerPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove local backup timer unit: %w", err)
	}
	if err := os.Remove(servicePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove local backup service unit: %w", err)
	}
	if _, err := s.run(ctx, "systemctl", "daemon-reload"); err != nil {
		return fmt.Errorf("reload systemd after removing local backup units: %w", err)
	}
	if activeOut, activeErr := s.run(ctx, "systemctl", "is-active", names.Timer); activeErr == nil && normalizeUnitState(activeOut) == "active" {
		if disableErr != nil {
			return fmt.Errorf("local backup timer remained active after removal: %w", disableErr)
		}
		return errors.New("local backup timer remained active after removal")
	}
	return nil
}

// Status reads the exact workspace timer without enabling, disabling, or
// changing any unit.
func (s *Scheduler) Status(ctx context.Context, workspace string) (UnitStatus, error) {
	if err := s.requireSystemd(ctx); err != nil {
		return UnitStatus{}, err
	}
	names, servicePath, timerPath, err := s.unitPaths(workspace)
	if err != nil {
		return UnitStatus{}, err
	}
	if err := verifyOwnedUnitFiles(workspace, names, servicePath, timerPath); err != nil {
		return UnitStatus{}, err
	}
	return s.statusForUnits(ctx, names)
}

func (s *Scheduler) statusForUnits(ctx context.Context, names UnitNames) (UnitStatus, error) {
	enabledOutput, enabledErr := s.run(ctx, "systemctl", "is-enabled", names.Timer)
	activeOutput, activeErr := s.run(ctx, "systemctl", "is-active", names.Timer)
	enabledState := normalizeUnitState(enabledOutput)
	activeState := normalizeUnitState(activeOutput)
	status := UnitStatus{
		Names: names, EnabledState: enabledState, ActiveState: activeState,
		Enabled: enabledState == "enabled" || enabledState == "enabled-runtime",
		Active:  activeState == "active",
	}
	if enabledState == "unknown" {
		return status, errors.Join(errors.New("local backup timer enabled state is unverified"), enabledErr)
	}
	if activeState == "unknown" {
		return status, errors.Join(errors.New("local backup timer active state is unverified"), activeErr)
	}
	return status, nil
}

func normalizeUnitState(output []byte) string {
	fields := strings.Fields(string(output))
	if len(fields) != 1 {
		return "unknown"
	}
	value := strings.ToLower(fields[0])
	for _, allowed := range []string{
		"enabled", "enabled-runtime", "disabled", "static", "indirect", "masked", "generated", "transient", "not-found",
		"active", "inactive", "failed", "activating", "deactivating", "maintenance", "unknown",
	} {
		if value == allowed {
			return value
		}
	}
	return "unknown"
}
