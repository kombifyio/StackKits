//go:build linux

package hostdrive

import (
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// writeNASProbeAsUser verifies that a non-root application UID/GID can create,
// write, read back and remove a file on the mounted share. Running as root
// alone misses root_squash/ownership mismatches that break containerized apps.
func writeNASProbeAsUser(ctx context.Context, point string, uid, gid uint32) error {
	if os.Geteuid() != 0 || uid == 0 {
		return nil
	}
	probePath := filepath.Join(point, bindingProbePrefix+"app-"+rand.Text())
	payload := rand.Text()
	// #nosec G204 -- fixed shell probe on validated mount point with random filename, no untrusted interpolation.
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c",
		`set -eu; printf '%s' "$2" > "$1"; test "$(cat "$1")" = "$2"; rm -f "$1"`,
		"sh", probePath, payload)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{Uid: uid, Gid: gid},
	}
	if err := cmd.Run(); err != nil {
		_ = os.Remove(probePath)
		return os.ErrPermission
	}
	return nil
}
