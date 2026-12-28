package commands

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/kombifyio/stackkits/pkg/models"
)

// testIptablesNAT checks if iptables can access the NAT table.
func testIptablesNAT() bool {
	cmd := exec.Command("iptables", "--wait", "-t", "nat", "-L", "-n")
	return cmd.Run() == nil
}

// detectStorageDriver tests which Docker storage driver the system supports.
func detectStorageDriver() string {
	// Test overlay2: try mounting an overlay filesystem
	testDir, err := os.MkdirTemp("", "stackkit-overlay-test-")
	if err != nil {
		printWarning("Could not create private overlay probe directory: %v", err)
	} else {
		cleanup := true
		defer func() {
			if cleanup {
				if err := os.RemoveAll(testDir); err != nil {
					printWarning("Could not remove overlay probe directory: %v", err)
				}
			}
		}()
		prepared := true
		for _, name := range []string{"lower", "upper", "work", "merged"} {
			if err := os.Mkdir(filepath.Join(testDir, name), 0700); err != nil {
				printWarning("Could not prepare overlay probe: %v", err)
				prepared = false
				break
			}
		}
		if prepared {
			mountCmd := exec.Command("mount", "-t", "overlay", "overlay",
				"-o", fmt.Sprintf("lowerdir=%s/lower,upperdir=%s/upper,workdir=%s/work", testDir, testDir, testDir),
				testDir+"/merged") // #nosec G204 -- Only this process-owned private probe directory supplies the mount paths; no shell is used.
			if mountCmd.Run() == nil {
				if err := exec.Command("umount", testDir+"/merged").Run(); err != nil { // #nosec G204 -- This unmounts only the process-owned probe mount without a shell.
					cleanup = false
					printWarning("Could not unmount overlay probe; retained %s: %v", testDir, err)
				}
				return models.StorageOverlay2
			}
		}
	}

	// overlay2 not supported — try fuse-overlayfs
	if _, err := exec.LookPath("fuse-overlayfs"); err == nil {
		printInfo("overlay2 not available — using fuse-overlayfs")
		return models.StorageFuseOverlay
	}

	// Last resort: vfs (no copy-on-write, uses more disk, but works everywhere)
	printWarning("overlay2 not available — using vfs storage driver (slower, uses more disk)")
	return models.StorageVFS
}

// detectBridgeSupport tests if the kernel allows creating bridge network interfaces.
func detectBridgeSupport() bool {
	testBridge := "sk-br-test"
	createCmd := exec.Command("ip", "link", "add", "name", testBridge, "type", "bridge")
	if err := createCmd.Run(); err != nil {
		printWarning("Bridge networking not available — Docker will use host networking")
		return false
	}
	if err := exec.Command("ip", "link", "delete", testBridge).Run(); err != nil {
		printWarning("Could not remove bridge probe %s: %v", testBridge, err)
	}
	return true
}
