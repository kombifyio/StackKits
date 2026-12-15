//go:build linux

package appsetup

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// A Compose host port can be recycled. Bind the private handover to the
// live Docker cgroup for the exact container observed during setup. The boot
// ID and the cgroup inode distinguish a restart with the same container ID.
// Only the two standard cgroup v2 layouts are admitted. No Docker API access
// is needed by the consumer. root is empty on the host.
func homeContainerGeneration(root, containerID string) string {
	if len(containerID) != 64 || strings.ToLower(containerID) != containerID {
		return ""
	}
	if _, err := hex.DecodeString(containerID); err != nil {
		return ""
	}
	if root == "" {
		root = "/"
	}
	raw, err := os.ReadFile(filepath.Join(root, "proc/sys/kernel/random/boot_id"))
	boot := strings.TrimSpace(string(raw))
	if err != nil || len(boot) != 36 {
		return ""
	}
	base := filepath.Join(root, "sys/fs/cgroup")
	for _, path := range []string{
		filepath.Join(base, "system.slice", "docker-"+containerID+".scope"),
		filepath.Join(base, "docker", containerID),
	} {
		dir, err := os.OpenRoot(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return ""
		}
		defer dir.Close()
		info, err := dir.Stat(".")
		if err != nil {
			return ""
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		events, err := dir.ReadFile("cgroup.events")
		if err != nil || !ok || stat.Ino == 0 || !strings.Contains("\n"+string(events)+"\n", "\npopulated 1\n") {
			return ""
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("ha-container/v1/%s/%s/%d", boot, containerID, stat.Ino)))
		return hex.EncodeToString(sum[:])
	}
	return ""
}
