package commands

import (
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/spf13/cobra"
	"os"
	"slices"
	"strings"
)

// admitCommandBeforeDeployObservability is the lightweight root boundary for
// commands whose real versioned preflight lives in RunE. It classifies intent
// only; CUE resolution, plan/artifact verification, and execution remain owned
// by the command after logging starts.
func admitCommandBeforeDeployObservability(cmd *cobra.Command) error {
	if cmd == nil {
		return nil
	}
	if commandActsOnApplications(cmd) {
		if cmd == removeCmd {
			adoptConventionalInstallerWorkspace(getWorkDir())
		}
		// Whole-deployment removal needs only Docker access, so custody this
		// account cannot read stops it. Every other command meets that custody
		// again before it acts.
		if err := opentofu.RequireNoRetiredPlatform(getWorkDir()); err != nil && (cmd == removeCmd || !errors.Is(err, os.ErrPermission)) {
			return err
		}
	}
	if commandDisablesDeployObservability(cmd) {
		return nil
	}
	switch cmd {
	case generateCmd:
		if err := admitLifecycleMutationBeforeObservability(
			getWorkDir(), "generate", true,
		); err != nil {
			return err
		}
	case verifyCmd:
		if err := admitLifecycleMutationBeforeObservability(
			getWorkDir(), "verify", false,
		); err != nil {
			return err
		}
	}

	if cmd == verifyCmd && verifyOffline {
		return nil
	}
	if cmd == removeCmd && strings.TrimSpace(removeWorkloadRef) == "" && !removeJSON && !removeTerminalEvidenceJSON {
		return nil
	}
	mode, native := map[*cobra.Command]architectureV2ExecutionMode{
		generateCmd: architectureV2Generate,
		planCmd:     architectureV2Plan,
		validateCmd: architectureV2Validate,
		verifyCmd:   architectureV2Verify,
		prepareCmd:  architectureV2Prepare,
		removeCmd:   architectureV2Remove,
	}[cmd]
	if !native {
		return nil
	}
	if err := requireNativeV2StackSpec(getWorkDir(), specFile, mode); err != nil {
		return err
	}
	rawSpec, sourceVersion, handled, err := classifyArchitectureV2ExecutionSpec(getWorkDir(), specFile)
	if err != nil {
		return err
	}
	if !handled {
		return fmt.Errorf("%s: required local StackSpec could not be classified before deploy observability", mode)
	}
	if sourceVersion == stackspecmigration.SourceVersionV1 {
		return newArchitectureV2ExecutionGate().rejectV1Execution(rawSpec, mode)
	}
	if !sourceVersion.IsV2() {
		return fmt.Errorf("%s: required local StackSpec has unsupported version %q", mode, sourceVersion)
	}
	return nil
}

// commandActsOnApplications reports whether a command changes the applications
// of this server or reads their custody to do so. Read-only catalog, status and
// release listings stay available.
func commandActsOnApplications(cmd *cobra.Command) bool {
	path := strings.Fields(cmd.CommandPath())
	if len(path) < 2 {
		return false
	}
	switch path[1] {
	case "generate", "apply", "prepare", "remove", "upgrade", "backup", "service", "app", "application", "setup", "advanced", "addon":
		return true
	case "kit":
		return len(path) > 2 && path[2] == "upgrade"
	case "use-cases":
		return len(path) > 2 && slices.Contains([]string{"add", "configure", "pick", "upgrade"}, path[2])
	}
	return false
}

// unclassifiedStackSpecError explains why no execution authority admits the
// requested StackSpec: it is missing, or present but not classifiable.
func unclassifiedStackSpecError(wd, requestedSpecPath string, mode architectureV2ExecutionMode) error {
	if err := requireNativeV2StackSpec(wd, requestedSpecPath, mode); err != nil {
		return err
	}
	return fmt.Errorf(
		"%s: StackSpec %s exists but could not be classified for execution; repair the file or recreate it with stackkit init",
		mode, requestedSpecPath,
	)
}

// requireNativeV2StackSpec prevents commands from interpreting a missing intent
// document as permission to act on defaults. A lifecycle begins from an
// explicitly initialized v2 StackSpec or, for managed apply, from the
// separately verified fetch flow.
func requireNativeV2StackSpec(wd, requestedSpecPath string, mode architectureV2ExecutionMode) error {

	loader := config.NewLoader(wd)
	resolvedPath, displayPath, _, err := loader.ResolveStackSpecPathForRead(requestedSpecPath)
	if err != nil {
		return fmt.Errorf("%s: resolve required StackSpec v2: %w", mode, err)
	}
	info, err := os.Stat(resolvedPath)
	if err == nil {
		if info.IsDir() {
			return fmt.Errorf("%s: required StackSpec v2 path %s is a directory", mode, displayPath)
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return fmt.Errorf("%s: inspect required StackSpec v2 %s: %w", mode, displayPath, err)
	}
	return missingNativeStackSpecError(wd, displayPath, mode)
}

// admitApplyBeforeDeployObservability classifies local intent before the root
// command creates deploy logs, rollout receipts, or telemetry.
func admitApplyBeforeDeployObservability(wd, requestedSpecPath string) error {
	if err := admitLifecycleMutationBeforeObservability(
		wd, "apply", true,
	); err != nil {
		return err
	}

	if err := requireNativeV2StackSpec(wd, requestedSpecPath, architectureV2Apply); err != nil {
		return err
	}

	rawSpec, sourceVersion, handled, err := classifyArchitectureV2ExecutionSpec(wd, requestedSpecPath)
	if err != nil {
		if handled && len(rawSpec) > 0 {
			if candidateErr := newArchitectureV2ExecutionGate().admitApplyCandidate(rawSpec, nil); candidateErr != nil {
				return candidateErr
			}
		}
		return err
	}
	if !handled {
		return fmt.Errorf("apply: required local StackSpec could not be classified before deploy observability")
	}
	if sourceVersion == stackspecmigration.SourceVersionV1 {
		v1Err := newArchitectureV2ExecutionGate().rejectV1Execution(rawSpec, architectureV2Apply)
		if len(architecturev2.CandidateIssues(v1Err)) != 0 {
			return &applyCandidateRejection{v1Err}
		}
		return v1Err
	}
	if !sourceVersion.IsV2() {
		return fmt.Errorf("apply: required local StackSpec has unsupported version %q", sourceVersion)
	}
	return nil
}

func classifyArchitectureV2ExecutionSpec(wd, requestedSpecPath string) ([]byte, stackspecmigration.SourceVersion, bool, error) {
	loader := config.NewLoader(wd)
	specPath, _, _, err := loader.ResolveStackSpecPathForRead(requestedSpecPath)
	if err != nil {
		return nil, "", false, nil
	}
	rawSpec, err := os.ReadFile(specPath) // #nosec G304 -- This reads the active StackSpec selected by the local CLI workspace loader.
	if err != nil {
		return nil, "", false, nil
	}

	document, readErr := stackspecmigration.Read(rawSpec)
	if readErr != nil {
		if claimsNonLegacyAPIVersion(rawSpec) {
			return rawSpec, "", true, fmt.Errorf("architecture v2 execution classification: %w", readErr)
		}
		return rawSpec, "", true, fmt.Errorf("StackSpec execution classification: %w", readErr)
	}
	if document.Version == stackspecmigration.SourceVersionV1 {
		return rawSpec, document.Version, true, nil
	}
	if !document.Version.IsV2() || document.V2 == nil {
		return rawSpec, "", true, fmt.Errorf("architecture v2 execution classification returned no canonical v2 identity")
	}
	if err := runtimeprofile.AdmitSpec(document.V2.DataProfile); err != nil {
		return rawSpec, document.Version, true, err
	}
	return rawSpec, document.Version, true, nil
}
