package localbackupschedule

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Install writes the exact unit pair and reloads the observed local systemd
// manager. It does not enable or start the timer; callers must perform that
// owner-approved action explicitly through Enable.
func (s *Scheduler) Install(ctx context.Context, request RenderRequest) (RenderedUnits, error) {
	if err := s.requireSystemd(ctx); err != nil {
		return RenderedUnits{}, err
	}
	rendered, err := s.Render(request)
	if err != nil {
		return RenderedUnits{}, err
	}
	if err := ensureUnitDirectory(s.unitDirectory); err != nil {
		return RenderedUnits{}, err
	}
	if err := verifyInstallTargets(rendered); err != nil {
		return RenderedUnits{}, err
	}
	previousService, serviceExisted, err := snapshotUnit(rendered.ServicePath)
	if err != nil {
		return RenderedUnits{}, err
	}
	previousTimer, timerExisted, err := snapshotUnit(rendered.TimerPath)
	if err != nil {
		return RenderedUnits{}, err
	}
	changedService, err := writeUnitIfChanged(rendered.ServicePath, rendered.ServiceBytes, unitOwnershipMarkerFor(rendered, rendered.Names.Service))
	if err != nil {
		return RenderedUnits{}, err
	}
	changedTimer, err := writeUnitIfChanged(rendered.TimerPath, rendered.TimerBytes, unitOwnershipMarkerFor(rendered, rendered.Names.Timer))
	if err != nil {
		rollbackErr := rollbackUnit(rendered.ServicePath, previousService, serviceExisted, rendered.ServiceBytes)
		if rollbackErr != nil {
			rollbackErr = fmt.Errorf("restore service unit after failed timer install: %w", rollbackErr)
		}
		return RenderedUnits{}, errors.Join(err, rollbackErr)
	}
	if changedService || changedTimer {
		if _, err := s.run(ctx, "systemctl", "daemon-reload"); err != nil {
			rollbackErr := rollbackInstalledUnits(rendered, previousService, serviceExisted, previousTimer, timerExisted)
			if rollbackErr != nil {
				return RenderedUnits{}, fmt.Errorf("reload local systemd manager: %w (unit rollback failed: %v)", err, rollbackErr)
			}
			if _, rollbackReloadErr := s.run(ctx, "systemctl", "daemon-reload"); rollbackReloadErr != nil {
				return RenderedUnits{}, fmt.Errorf("reload local systemd manager: %w (restored units but rollback reload failed: %v)", err, rollbackReloadErr)
			}
			return RenderedUnits{}, fmt.Errorf("reload local systemd manager: %w", err)
		}
	}
	return rendered, nil
}

// VerifyInstalled re-renders the exact request and checks both unit files.
// Scheduled invocations use this immediately before their lifecycle call so
// a replaced CLI, workspace, spec path, or cadence cannot be silently used.
func (s *Scheduler) VerifyInstalled(request RenderRequest) error {
	if err := s.requireSystemd(context.Background()); err != nil {
		return err
	}
	rendered, err := s.Render(request)
	if err != nil {
		return err
	}
	if err := verifyInstalledUnits(rendered); err != nil {
		return err
	}
	return s.verifyEffectiveUnits(context.Background(), rendered)
}

// Enable idempotently enables and starts the exact workspace timer after
// checking that the installed unit bytes still match the requested CLI,
// workspace, user, and schedule.
func (s *Scheduler) Enable(ctx context.Context, request RenderRequest) error {
	if err := s.requireSystemd(ctx); err != nil {
		return err
	}
	rendered, err := s.Render(request)
	if err != nil {
		return err
	}
	if err := verifyInstalledUnits(rendered); err != nil {
		return err
	}
	if err := s.verifyEffectiveUnits(ctx, rendered); err != nil {
		return err
	}
	wasActive, statusErr := s.statusForUnits(ctx, rendered.Names)
	if statusErr != nil {
		return statusErr
	}
	if _, err := s.run(ctx, "systemctl", "enable", "--now", rendered.Names.Timer); err != nil {
		return fmt.Errorf("enable local backup timer: %w", err)
	}
	if wasActive.Active {
		if _, err := s.run(ctx, "systemctl", "restart", rendered.Names.Timer); err != nil {
			return fmt.Errorf("refresh local backup timer cadence: %w", err)
		}
	}
	status, err := s.statusForUnits(ctx, rendered.Names)
	if err != nil {
		return err
	}
	if !status.Enabled || !status.Active {
		return errors.New("local backup timer did not become enabled and active")
	}
	return nil
}

const systemdEffectiveProperties = "FragmentPath,DropInPaths,NeedDaemonReload,LoadState"

func (s *Scheduler) verifyEffectiveUnits(ctx context.Context, rendered RenderedUnits) error {
	for _, target := range []struct {
		name string
		path string
	}{
		{rendered.Names.Service, rendered.ServicePath},
		{rendered.Names.Timer, rendered.TimerPath},
	} {
		output, err := s.run(ctx, "systemctl", "show", "--property="+systemdEffectiveProperties, target.name)
		if err != nil {
			return fmt.Errorf("inspect effective systemd unit: %w", err)
		}
		properties, err := parseSystemdProperties(output)
		if err != nil {
			return err
		}
		fragment, ok := properties["FragmentPath"]
		if !ok || !sameAbsolutePath(fragment, target.path) {
			return errors.New("effective systemd unit fragment differs from the owned unit")
		}
		if dropIns := strings.TrimSpace(properties["DropInPaths"]); dropIns != "" {
			return errors.New("effective systemd unit has unsupported drop-in overrides")
		}
		if strings.TrimSpace(properties["NeedDaemonReload"]) != "no" {
			return errors.New("effective systemd unit still requires daemon reload")
		}
		if strings.TrimSpace(properties["LoadState"]) != "loaded" {
			return errors.New("effective systemd unit is not successfully loaded")
		}
	}
	return nil
}

func parseSystemdProperties(output []byte) (map[string]string, error) {
	properties := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || key == "" || strings.ContainsAny(key, " \t\r\n") {
			return nil, errors.New("systemd effective unit properties are malformed")
		}
		if _, exists := properties[key]; exists {
			return nil, errors.New("systemd effective unit properties contain duplicates")
		}
		properties[key] = value
	}
	for _, key := range []string{"FragmentPath", "DropInPaths", "NeedDaemonReload", "LoadState"} {
		if _, ok := properties[key]; !ok {
			return nil, errors.New("systemd effective unit properties are incomplete")
		}
	}
	return properties, nil
}

func sameAbsolutePath(left, right string) bool {
	leftPath, err := absolutePath(strings.TrimSpace(left), "systemd fragment path")
	if err != nil {
		return false
	}
	rightPath, err := absolutePath(right, "owned systemd fragment path")
	if err != nil {
		return false
	}
	return filepath.Clean(leftPath) == filepath.Clean(rightPath)
}

func verifyInstalledUnits(rendered RenderedUnits) error {
	service, err := readUnit(rendered.ServicePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrUnitNotInstalled
		}
		return err
	}
	timer, err := readUnit(rendered.TimerPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrUnitNotInstalled
		}
		return err
	}
	if !hasUnitOwnershipMarker(service, unitOwnershipMarkerFor(rendered, rendered.Names.Service)) ||
		!hasUnitOwnershipMarker(timer, unitOwnershipMarkerFor(rendered, rendered.Names.Timer)) {
		return errors.New("installed local backup units are not owned by this workspace scheduler")
	}
	if !bytes.Equal(service, rendered.ServiceBytes) || !bytes.Equal(timer, rendered.TimerBytes) {
		return errors.New("installed local backup units differ from the requested workspace authority")
	}
	return nil
}
