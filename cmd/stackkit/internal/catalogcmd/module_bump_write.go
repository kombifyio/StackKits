//go:build publisher

package catalogcmd

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

// A bump is validated entirely in memory. Publish complete files only after
// validation, keeping the previous image if an optional journey cannot move.
type imageUpdate struct {
	path          string
	before, after []byte
}

func (update imageUpdate) install() (bool, error) {
	root, err := confinedfs.Open(filepath.Dir(update.path))
	if err != nil {
		return false, err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return false, err
	}
	defer tx.Close()
	name := filepath.Base(update.path)
	current, _, err := tx.ReadStableBounded(name, int64(len(update.before)))
	if err != nil {
		return false, fmt.Errorf("cannot confirm image source %s is unchanged since validation: %w", update.path, err)
	}
	if !bytes.Equal(current, update.before) {
		return false, fmt.Errorf("image source %s changed during validation", update.path)
	}
	view, err := root.View(".")
	if err != nil {
		return false, err
	}
	result, err := view.ReplaceAtomic(name, update.after)
	return result.Installed, err
}

func (update imageUpdate) rollback() error {
	_, err := (imageUpdate{path: update.path, before: update.after, after: update.before}).install()
	if err != nil {
		return fmt.Errorf("restore image source %s: %w", update.path, err)
	}
	return nil
}

func (update imageUpdate) publish(journey *imageUpdate) error {
	// Serialize cooperating publishers through the whole write and any
	// rollback. Keep the advisory lock out of the sources and never acquire
	// it on a preview. An editor can still change a file, so compare bytes.
	cache, err := os.UserCacheDir()
	if err != nil {
		return fmt.Errorf("locate publisher lock directory: %w", err)
	}
	directory := filepath.Join(cache, "stackkit-publisher")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	root, err := confinedfs.Open(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	key := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(update.path))))
	lock, err := tx.TryAcquireOutputLock(fmt.Sprintf("image-%x", key))
	if err != nil {
		return fmt.Errorf("lock publisher image source: %w", err)
	}
	defer lock.Close()

	installed, err := update.install()
	if err != nil {
		if installed {
			return errors.Join(err, update.rollback())
		}
		return err
	}
	if journey != nil {
		installed, err = journey.install()
		if err != nil {
			err = fmt.Errorf("write custom journey: %w", err)
			if installed {
				err = errors.Join(err, journey.rollback())
			}
			return errors.Join(err, update.rollback())
		}
	}
	return nil
}
