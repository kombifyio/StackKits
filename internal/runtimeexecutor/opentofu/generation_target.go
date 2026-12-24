package opentofu

import (
	"fmt"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// RequireAppliedGenerationTarget refuses a generation target that this release
// cannot apply. StackKits applies every plan through OpenTofu roots; the direct
// Compose Apply of the compose target was removed (ADR-0045 §6, P4).
func RequireAppliedGenerationTarget(target string) error {
	if nativehost.GenerationTargetExecutesOpenTofu(target) {
		return nil
	}
	return actionableerror.WithDiagnostic(actionableerror.ReasonGenerationTargetNotApplied,
		fmt.Errorf("generation target %q is not applied through OpenTofu", target))
}
