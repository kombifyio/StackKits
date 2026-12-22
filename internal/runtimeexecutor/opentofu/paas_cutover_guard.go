package opentofu

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/actionableerror"
)

// ErrLegacyPaaSDetected is returned fail-closed when a workspace holds retired
// Layer-2 PaaS workload roots (Komodo, Dokploy, Runtipi, Coolify-core) or
// legacy Full-Core Coolify 4.1.2 services, preventing dual active copies
// (ADR-0054 §2, CONSTITUTION.md rule 12).
var ErrLegacyPaaSDetected = errors.New("retired legacy PaaS workload or Full-Core Coolify 4.1.2 detected; nothing was changed")

// LegacyPaaSFinding describes one retired PaaS root or Full-Core Coolify 4.1.2
// runtime artifact detected in a workspace.
type LegacyPaaSFinding struct {
	RelativePath string `json:"relativePath"`
	Kind         string `json:"kind"` // "legacy-paas-root" or "legacy-full-core-coolify-4.1"
	Execution    string `json:"execution"`
	Remediation  string `json:"remediation"`
}

// retiredPlatformDirs are the runtime directories the retired platforms kept
// beside their applications.
var retiredPlatformDirs = map[string]string{
	"komodo": "komodo", "dokploy": "dokploy", "dokploy-provider": "dokploy", "marketplace-runtipi": "runtipi",
}

var retiredPlatformExecutions = map[string]string{
	"komodo-provider": "komodo", "dokploy-provider": "dokploy", "runtipi-api": "runtipi",
}

// fullCoreCoolifyImage identifies the core that carried Coolify 4.1.2 itself.
// The Marketplace Coolify runs outside the core on 4.7.5 or later.
const fullCoreCoolifyImage = "coollabsio/coolify:4.1."

// RequireNoRetiredPlatform refuses a workspace whose applications a removed
// platform still manages, or whose core still contains Coolify 4.1.2. This
// release has no executor for them: it could neither stop, back up nor remove
// them, only start second copies beside them.
// Custody this account cannot read is reported as os.ErrPermission.
func RequireNoRetiredPlatform(workspace string) error {
	runtimeDir := filepath.Join(workspace, ".stackkit", "runtime")
	var found []string
	// A platform already found is reported even when a later path is unreadable.
	var unread error
	note := func(err error) {
		if err != nil && !errors.Is(err, os.ErrNotExist) && (unread == nil || errors.Is(unread, os.ErrPermission)) {
			unread = fmt.Errorf("inspect the workload managers of this homelab: %w", err)
		}
	}
	for directory, platform := range retiredPlatformDirs {
		info, err := os.Lstat(filepath.Join(runtimeDir, directory))
		if err == nil && info.IsDir() {
			found = append(found, platform)
		}
		note(err)
	}
	applications, err := os.ReadDir(filepath.Join(runtimeDir, ApplicationsDir))
	note(err)
	for _, application := range applications {
		if !application.IsDir() {
			continue
		}
		directory := filepath.Join(runtimeDir, ApplicationsDir, application.Name())
		var custody struct {
			Manager    string `json:"manager"`
			Deployment struct {
				Platform string `json:"platform"`
			} `json:"deployment"`
		}
		note(readWorkloadRecord(filepath.Join(directory, "platform-deployment.json"), &custody))
		var marker RootMarker
		note(readWorkloadRecord(filepath.Join(directory, "opentofu", MarkerFile), &marker))
		for _, platform := range []string{"komodo", "dokploy", "runtipi"} {
			if custody.Manager == platform || custody.Deployment.Platform == platform || retiredPlatformExecutions[marker.Execution] == platform {
				found = append(found, platform)
			}
		}
	}
	for _, core := range []string{"basement-core", "cloud-core"} {
		for _, name := range []string{ComposeFile, filepath.Join("opentofu", ConfigFile)} {
			raw, err := os.ReadFile(filepath.Join(runtimeDir, core, name)) //nolint:gosec // fixed workspace custody path
			note(err)
			if strings.Contains(string(raw), fullCoreCoolifyImage) {
				found = append(found, "Full-Core Coolify 4.1")
			}
		}
	}
	if len(found) == 0 {
		return unread
	}
	slices.Sort(found)
	return actionableerror.WithDiagnostic(actionableerror.ReasonRetiredPlatformPresent,
		fmt.Errorf("%w: %s", ErrLegacyPaaSDetected, strings.Join(slices.Compact(found), ", ")))
}

// readWorkloadRecord decodes a record when it exists. A malformed one is left
// to its owner, which validates it in full.
func readWorkloadRecord(path string, record any) error {
	raw, err := os.ReadFile(path) //nolint:gosec // fixed workspace custody path
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_ = json.Unmarshal(raw, record)
	return nil
}
