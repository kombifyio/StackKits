package localbackupschedule

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

func ensureUnitDirectory(directory string) error {
	directory, err := absolutePath(directory, "systemd unit directory")
	if err != nil {
		return err
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return fmt.Errorf("inspect systemd unit directory: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("systemd unit directory must be an existing non-symlink directory")
	}
	return nil
}

func verifyInstallTargets(rendered RenderedUnits) error {
	for _, target := range []struct {
		path   string
		bytes  []byte
		marker []byte
	}{
		{rendered.ServicePath, rendered.ServiceBytes, unitOwnershipMarkerFor(rendered, rendered.Names.Service)},
		{rendered.TimerPath, rendered.TimerBytes, unitOwnershipMarkerFor(rendered, rendered.Names.Timer)},
	} {
		existing, err := readUnit(target.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if bytes.Equal(existing, target.bytes) {
			continue
		}
		if !hasUnitOwnershipMarker(existing, target.marker) {
			return errors.New("refusing to replace a foreign systemd unit")
		}
	}
	return nil
}

func verifyOwnedUnitFiles(workspace string, names UnitNames, servicePath, timerPath string) error {
	for _, target := range []struct {
		path string
		name string
	}{
		{servicePath, names.Service},
		{timerPath, names.Timer},
	} {
		content, err := readUnit(target.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		marker, err := unitOwnershipMarker(workspace, target.name)
		if err != nil {
			return err
		}
		if !hasUnitOwnershipMarker(content, []byte(marker)) {
			return errors.New("refusing to control a foreign systemd unit")
		}
	}
	return nil
}

func writeUnitIfChanged(path string, content, marker []byte) (bool, error) {
	if existing, err := readUnit(path); err == nil {
		if bytes.Equal(existing, content) {
			return false, nil
		}
		if !hasUnitOwnershipMarker(existing, marker) {
			return false, errors.New("refusing to replace a foreign systemd unit")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := writeUnitAtomic(path, content); err != nil {
		return false, err
	}
	return true, nil
}

func readUnit(path string) ([]byte, error) {
	directory, err := absolutePath(filepath.Dir(path), "systemd unit directory")
	if err != nil {
		return nil, err
	}
	if err := ensureUnitDirectory(directory); err != nil {
		return nil, err
	}
	root, err := confinedfs.Open(directory)
	if err != nil {
		return nil, fmt.Errorf("open confined systemd unit directory: %w", err)
	}
	defer root.Close()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer transaction.Close()
	content, _, err := transaction.ReadStable(filepath.Base(path))
	if err != nil {
		return nil, err
	}
	if err := transaction.VerifyPathIdentity(); err != nil {
		return nil, err
	}
	return content, nil
}

func snapshotUnit(path string) ([]byte, bool, error) {
	content, err := readUnit(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return content, true, nil
}

func rollbackInstalledUnits(rendered RenderedUnits, service []byte, serviceExisted bool, timer []byte, timerExisted bool) error {
	var firstErr error
	if err := rollbackUnit(rendered.ServicePath, service, serviceExisted, rendered.ServiceBytes); err != nil && firstErr == nil {
		firstErr = err
	}
	if err := rollbackUnit(rendered.TimerPath, timer, timerExisted, rendered.TimerBytes); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func rollbackUnit(path string, previous []byte, existed bool, installed []byte) error {
	current, err := readUnit(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !existed {
			return nil
		}
		return err
	}
	if !bytes.Equal(current, installed) {
		return errors.New("refusing to roll back a systemd unit changed by another writer")
	}
	if !existed {
		if err := removeUnitIfContent(path, installed); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove newly installed systemd unit: %w", err)
		}
		return nil
	}
	return writeUnitAtomic(path, previous)
}

func writeUnitAtomic(path string, content []byte) error {
	directory, err := absolutePath(filepath.Dir(path), "systemd unit directory")
	if err != nil {
		return err
	}
	if err := ensureUnitDirectory(directory); err != nil {
		return err
	}
	root, err := confinedfs.Open(directory)
	if err != nil {
		return fmt.Errorf("open confined systemd unit directory: %w", err)
	}
	defer root.Close()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	// PID 1 reads these units as root. Reuse the common atomic writer; the
	// lifecycle lock serializes StackKits writers for this workspace pair.
	result, err := view.WriteAtomic0600(filepath.Base(path), content)
	if err != nil {
		return fmt.Errorf("install systemd unit: %w", err)
	}
	if !result.Installed || !result.FileSynced {
		return errors.New("systemd unit was not durably installed")
	}
	return nil
}

func removeUnitIfContent(path string, expected []byte) error {
	directory, err := absolutePath(filepath.Dir(path), "systemd unit directory")
	if err != nil {
		return err
	}
	if err := ensureUnitDirectory(directory); err != nil {
		return err
	}
	root, err := confinedfs.Open(directory)
	if err != nil {
		return fmt.Errorf("open confined systemd unit directory: %w", err)
	}
	defer root.Close()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer transaction.Close()
	name := filepath.Base(path)
	content, _, err := transaction.ReadStable(name)
	if err != nil {
		return err
	}
	if !bytes.Equal(content, expected) {
		return errors.New("refusing to remove a systemd unit changed by another writer")
	}
	if err := transaction.VerifyPathIdentity(); err != nil {
		return err
	}
	return transaction.RemoveTree(name)
}

func unitOwnershipMarker(workspace, unitName string) (string, error) {
	canonical, err := absolutePath(workspace, "workspace")
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(filepath.ToSlash(canonical)))
	return fmt.Sprintf("# Managed-By=%s\n# Workspace-Digest=sha256:%s\n# Unit-Name=%s\n", unitOwnershipVersion, hex.EncodeToString(digest[:]), unitName), nil
}

func unitOwnershipMarkerFor(rendered RenderedUnits, unitName string) []byte {
	marker, err := unitOwnershipMarker(rendered.WorkspacePath, unitName)
	if err != nil {
		return nil
	}
	return []byte(marker)
}

func hasUnitOwnershipMarker(content, marker []byte) bool {
	return len(marker) > 0 && bytes.HasPrefix(content, marker)
}
