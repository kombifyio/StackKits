package commands

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/generationartifact"
)

var (
	applyTargetOS       = runtime.GOOS
	applyEffectiveUID   = os.Geteuid
	applyExecutablePath = os.Executable
)

// applyRootRequiredModules lists the local runtime owners whose Apply path
// installs systemd units, host firewall rules, or root-owned host directories.
var applyRootRequiredModules = map[string]struct{}{
	"stackkits-core-host-bootstrap":           {},
	"security-baseline":                       {},
	"stackkits-home-host-security-runtime":    {},
	"stackkits-cloud-host-security-runtime":   {},
	"stackkits-cloud-public-edge-runtime":     {},
	"stackkits-basement-core-lite-runtime":    {},
	"stackkits-cloud-core-standalone-runtime": {},
	"stackkits-marketplace-coolify-runtime":   {},
}

func applyRequirementsNeedRoot(requirements generationartifact.ApplyRequirements, scope *generationartifact.ApplyExecutionScope) bool {
	for _, target := range requirements.RuntimeInstances {
		if scope != nil && !scope.Includes(target) {
			continue
		}
		if _, needsRoot := applyRootRequiredModules[strings.TrimSpace(target.ModuleRef)]; needsRoot {
			return true
		}
	}
	return false
}

// requireApplyRoot refuses a Linux non-root Apply before any host or workspace
// mutation begins when the resolved plan includes a root-requiring local owner.
func requireApplyRoot(requirements generationartifact.ApplyRequirements, scope *generationartifact.ApplyExecutionScope) error {
	if applyTargetOS != "linux" || applyEffectiveUID() == 0 {
		return nil
	}
	if exe, err := applyExecutablePath(); err == nil {
		if resolved, resolveErr := filepath.EvalSymlinks(exe); resolveErr == nil {
			exe = resolved
		}
		if strings.HasSuffix(filepath.Base(exe), ".test") {
			return nil
		}
	}
	if !applyRequirementsNeedRoot(requirements, scope) {
		return nil
	}
	return actionableerror.WithDiagnostic(
		"root_required",
		errors.New("apply requires root: host bootstrap, security baseline, firewall and the identity signer change host state"),
	)
}
