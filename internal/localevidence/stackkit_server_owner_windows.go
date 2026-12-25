//go:build windows

package localevidence

import "os"

// Windows is not a Core target. Docker Desktop maps bind mounts as root, so
// development renders run the server as root.
func stackKitServerCredentialOwner(directory string) (string, bool) {
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() {
		return "", false
	}
	return "0:0", true
}

// chownToCustodyOwner has nothing to do on Windows, where the server runs as
// root (stackKitServerCredentialOwner).
func chownToCustodyOwner(_, _ string) error { return nil }

// ownedByInstallation has nothing to compare on Windows.
func ownedByInstallation(_ string, _ os.FileInfo) bool { return true }

// HandCoreCustodyToWorkspaceOwner has nothing to do on Windows, where the
// server runs as root (stackKitServerCredentialOwner).
func HandCoreCustodyToWorkspaceOwner(_ string, _ ...string) error { return nil }

// HandWorkspaceFileToOwner has nothing to do on Windows, where the server runs
// as root (stackKitServerCredentialOwner).
func HandWorkspaceFileToOwner(_, _ string) error { return nil }
