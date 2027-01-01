//go:build !linux

package confinedfs

import "os"

func platformOutputLockHeld(os.FileInfo) (held, known bool) { return false, false }
