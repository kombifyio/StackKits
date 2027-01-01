package localbackupschedule

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
)

// UnitNamesForWorkspace derives the package-owned unit identity without
// requiring the workspace to exist. Disable and status use this for cleanup
// and diagnostics after a workspace has been moved or removed.
func UnitNamesForWorkspace(workspace string) (UnitNames, error) {
	canonical, err := absolutePath(workspace, "workspace")
	if err != nil {
		return UnitNames{}, err
	}
	digest := sha256.Sum256([]byte(filepath.ToSlash(canonical)))
	suffix := hex.EncodeToString(digest[:])
	prefix := backupUnitPrefix + suffix
	return UnitNames{Service: prefix + serviceUnitSuffix, Timer: prefix + timerUnitSuffix}, nil
}

// Render produces the exact service and timer files without requiring an
// active systemd manager. Installation, enabling, and status each perform
// the live prerequisite observation separately before their side effect or
// readback.
func (s *Scheduler) Render(request RenderRequest) (RenderedUnits, error) {
	if s == nil {
		return RenderedUnits{}, errors.New("local backup scheduler is not configured")
	}
	workspace, err := existingDirectory(request.WorkspacePath, "workspace")
	if err != nil {
		return RenderedUnits{}, err
	}
	specPath, err := existingFile(request.SpecPath, "StackSpec")
	if err != nil {
		return RenderedUnits{}, err
	}
	if request.CLI == nil {
		return RenderedUnits{}, errors.New("local backup schedule requires a bound StackKit CLI")
	}
	if err := request.CLI.Verify(); err != nil {
		return RenderedUnits{}, fmt.Errorf("verify bound StackKit CLI: %w", err)
	}
	cliPath := request.CLI.Path()
	if _, err := absolutePath(cliPath, "StackKit CLI"); err != nil {
		return RenderedUnits{}, err
	}
	if err := request.Schedule.Validate(); err != nil {
		return RenderedUnits{}, err
	}
	processUID, err := s.currentUID()
	if err != nil {
		return RenderedUnits{}, fmt.Errorf("resolve system service UID: %w", err)
	}
	if err := validateProcessUID(processUID); err != nil {
		return RenderedUnits{}, err
	}
	names, err := UnitNamesForWorkspace(workspace)
	if err != nil {
		return RenderedUnits{}, err
	}
	unitDirectory, err := absolutePath(s.unitDirectory, "systemd unit directory")
	if err != nil {
		return RenderedUnits{}, err
	}
	serviceBytes, err := renderService(names, workspace, specPath, cliPath, processUID)
	if err != nil {
		return RenderedUnits{}, err
	}
	timerBytes, err := renderTimer(names, workspace, request.Schedule)
	if err != nil {
		return RenderedUnits{}, err
	}
	return RenderedUnits{
		Names:         names,
		ServicePath:   filepath.Join(unitDirectory, names.Service),
		TimerPath:     filepath.Join(unitDirectory, names.Timer),
		ServiceBytes:  serviceBytes,
		TimerBytes:    timerBytes,
		WorkspacePath: workspace,
		SpecPath:      specPath,
		ProcessUID:    processUID,
	}, nil
}

func renderService(names UnitNames, workspace, specPath, cliPath, processUID string) ([]byte, error) {
	marker, err := unitOwnershipMarker(workspace, names.Service)
	if err != nil {
		return nil, err
	}
	workspaceArg, err := systemdPathArg(workspace, "workspace")
	if err != nil {
		return nil, err
	}
	workspaceValue, err := systemdPathValue(workspace, "workspace")
	if err != nil {
		return nil, err
	}
	cliArg, err := systemdPathArg(cliPath, "StackKit CLI")
	if err != nil {
		return nil, err
	}
	specArg, err := systemdPathArg(specPath, "StackSpec")
	if err != nil {
		return nil, err
	}
	// Environment expansion applies only to ExecStart, while specifier
	// expansion also applies to WorkingDirectory and ConditionPathIsDirectory.
	execArg := func(value string) string { return strings.ReplaceAll(value, "$", "$$") }
	service := fmt.Sprintf("%s[Unit]\nDescription=StackKits local backup\nConditionPathIsDirectory=%s\nStartLimitIntervalSec=1h\nStartLimitBurst=3\n\n[Service]\nType=oneshot\nUser=%s\nWorkingDirectory=%s\n%sExecStart=%s --chdir %s --spec %s backup run --scheduled --json\nTimeoutStartSec=%ds\nRestart=on-failure\nRestartSec=60s\n\n[Install]\nWantedBy=multi-user.target\n", marker, workspaceValue, processUID, workspaceValue, runtimeprofile.UnitEnvironment(), execArg(cliArg), execArg(workspaceArg), execArg(specArg), serviceTimeoutSec)
	return []byte(service), nil
}

func renderTimer(names UnitNames, workspace string, schedule localbackuppolicy.Schedule) ([]byte, error) {
	marker, err := unitOwnershipMarker(workspace, names.Timer)
	if err != nil {
		return nil, err
	}
	calendar, err := calendarExpression(schedule)
	if err != nil {
		return nil, err
	}
	timer := fmt.Sprintf("%s[Unit]\nDescription=StackKits local backup schedule\n\n[Timer]\nOnCalendar=%s\nOnActiveSec=%ds\nPersistent=true\nRandomizedDelaySec=%ds\nUnit=%s\n\n[Install]\nWantedBy=timers.target\n", marker, calendar, timerFirstRunDelaySec, schedule.JitterSeconds, names.Service)
	return []byte(timer), nil
}

func calendarExpression(schedule localbackuppolicy.Schedule) (string, error) {
	if err := schedule.Validate(); err != nil {
		return "", err
	}
	minute := fmt.Sprintf("%02d", schedule.MinuteUTC)
	switch schedule.Cadence {
	case "hourly":
		return fmt.Sprintf("*-*-* *:%s:00 UTC", minute), nil
	case "daily":
		return fmt.Sprintf("*-*-* %02d:%s:00 UTC", *schedule.HourUTC, minute), nil
	case "weekly":
		weekday, ok := map[string]string{
			"sunday": "Sun", "monday": "Mon", "tuesday": "Tue", "wednesday": "Wed",
			"thursday": "Thu", "friday": "Fri", "saturday": "Sat",
		}[schedule.WeekdayUTC]
		if !ok {
			return "", errors.New("weekly backup schedule has no canonical UTC weekday")
		}
		return fmt.Sprintf("%s *-*-* %02d:%s:00 UTC", weekday, *schedule.HourUTC, minute), nil
	default:
		return "", errors.New("backup schedule cadence is unsupported")
	}
}

// LatestSlot returns the most recent governed UTC slot at or before now. It
// deliberately does not apply timer jitter: jitter affects when systemd
// starts the service, while the scheduled operation remains bound to the
// deterministic cadence slot.
func LatestSlot(schedule localbackuppolicy.Schedule, now time.Time) (time.Time, error) {
	if err := schedule.Validate(); err != nil {
		return time.Time{}, err
	}
	if now.IsZero() {
		return time.Time{}, errors.New("scheduled backup slot requires a current UTC time")
	}
	now = now.UTC()
	var candidate time.Time
	switch schedule.Cadence {
	case "hourly":
		candidate = time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), schedule.MinuteUTC, 0, 0, time.UTC)
		if candidate.After(now) {
			candidate = candidate.Add(-time.Hour)
		}
	case "daily":
		candidate = time.Date(now.Year(), now.Month(), now.Day(), *schedule.HourUTC, schedule.MinuteUTC, 0, 0, time.UTC)
		if candidate.After(now) {
			candidate = candidate.AddDate(0, 0, -1)
		}
	case "weekly":
		target := map[string]time.Weekday{
			"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday,
			"wednesday": time.Wednesday, "thursday": time.Thursday,
			"friday": time.Friday, "saturday": time.Saturday,
		}[schedule.WeekdayUTC]
		daysBack := (int(now.Weekday()) - int(target) + 7) % 7
		date := now.AddDate(0, 0, -daysBack)
		candidate = time.Date(date.Year(), date.Month(), date.Day(), *schedule.HourUTC, schedule.MinuteUTC, 0, 0, time.UTC)
		if candidate.After(now) {
			candidate = candidate.AddDate(0, 0, -7)
		}
	default:
		return time.Time{}, errors.New("backup schedule cadence is unsupported")
	}
	return candidate, nil
}

func absolutePath(value, label string) (string, error) {
	if strings.TrimSpace(value) == "" || !filepath.IsAbs(value) || strings.ContainsAny(value, "\x00\r\n") {
		return "", fmt.Errorf("%s must be an absolute path", label)
	}
	clean := filepath.Clean(value)
	if clean == "." || !filepath.IsAbs(clean) {
		return "", fmt.Errorf("%s must be an absolute path", label)
	}
	return clean, nil
}

func existingDirectory(value, label string) (string, error) {
	clean, err := absolutePath(value, label)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return "", fmt.Errorf("inspect %s: %w", label, err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s must be an existing non-symlink directory", label)
	}
	return clean, nil
}

// Scalar directory directives resolve specifiers but do not parse shell-style
// quotes or backslash escapes. Keep their encoding separate from ExecStart.
func systemdPathValue(value, label string) (string, error) {
	clean, err := absolutePath(value, label)
	if err != nil {
		return "", err
	}
	value = filepath.ToSlash(clean)
	if strings.TrimSpace(value) != value || strings.Contains(value, `\`) ||
		strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("%s cannot be represented by a systemd directory directive", label)
	}
	return strings.ReplaceAll(value, `%`, `%%`), nil
}

func systemdPathArg(value, label string) (string, error) {
	clean, err := absolutePath(value, label)
	if err != nil {
		return "", err
	}
	value = filepath.ToSlash(clean)
	if strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsControl(r)
	}) >= 0 {
		return "", fmt.Errorf("%s contains a control character", label)
	}
	if !strings.ContainsAny(value, " \t\"\\%$") {
		return value, nil
	}
	value = strings.ReplaceAll(value, `%`, `%%`)
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	return `"` + value + `"`, nil
}

func validateProcessUID(value string) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("system service requires a numeric effective UID")
	}
	parsed, err := strconv.ParseUint(value, 10, 64)
	if err != nil || strconv.FormatUint(parsed, 10) != value {
		return errors.New("system service requires a canonical numeric effective UID")
	}
	return nil
}

func currentProcessUID() (string, error) {
	uid := os.Geteuid()
	if uid < 0 {
		return "", errors.New("current process has no local effective UID")
	}
	return strconv.Itoa(uid), nil
}

func existingFile(value, label string) (string, error) {
	clean, err := absolutePath(value, label)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return "", fmt.Errorf("inspect %s: %w", label, err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s must be an existing non-symlink file", label)
	}
	return clean, nil
}
