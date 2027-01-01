package confinedfs

import (
	"errors"
	"os"
)

// OutputLockHeld says whether another process holds the lock of outputRoot at
// this moment. It creates nothing and never takes the lock, so a command that
// starts at the same moment still gets it. Where the system does not show who
// holds a lock, it tries and releases it at once.
func (t *Transaction) OutputLockHeld(outputRoot string) (bool, error) {
	canonical, err := validatePortablePath(outputRoot, false)
	if err != nil {
		return false, wrap(ErrInvalidPath, "inspect-output-lock", outputRoot, "invalid output root", err)
	}
	release, err := t.begin("inspect-output-lock")
	if err != nil {
		return false, err
	}
	lockPath, err := t.outputLockPath(canonical)
	if err != nil {
		release()
		return false, err
	}
	info, err := t.root.fs.Lstat(nativePath(lockPath))
	release()
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, wrap(ErrIO, "inspect-output-lock", lockPath, "inspect output lock file", err)
	}
	if held, known := platformOutputLockHeld(info); known {
		return held, nil
	}
	lock, err := t.TryAcquireOutputLock(outputRoot)
	if errors.Is(err, ErrOutputLockBusy) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, lock.Release()
}
