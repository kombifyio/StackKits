package resolvedplan

// Bootstrap level resolution (ADR-0055 §2-§3). The applied ResolvedPlan is the
// single execution authority for application setup depth: install.mode bare
// clamps every level to clean, an explicit workload override wins over the
// level of its use case and the stack-wide install.bootstrapLevel, and every resolved value carries its
// provenance.

const (
	bootstrapLevelClean               = "clean"
	bootstrapSourceExplicitOverride   = "explicit_stack_override"
	bootstrapSourceBareClamp          = "bare_clamp"
	bootstrapSourceWorkloadOverride   = "workload_override"
	bootstrapInstallModeBare          = "bare"
	bootstrapLevelSpecPath            = "spec.install.bootstrapLevel"
	bootstrapLevelSourceSpecPath      = "spec.install.bootstrapLevelSource"
	bootstrapLevelMissingGuidance     = "install.bootstrapLevel is required (clean, identity or tailored); run `stackkit migrate --bootstrap-level` on a spec authored before the bootstrap-level cutover"
	bootstrapLevelUnknownValueMessage = "bootstrap level %q is not clean, identity or tailored"
)

var (
	bootstrapLevels       = map[string]struct{}{"clean": {}, "identity": {}, "tailored": {}}
	bootstrapLevelSources = map[string]struct{}{"unifier_proposal": {}, "system_default": {}, "explicit_stack_override": {}, "upgrade_migrated": {}}
)

// resolvedInstallBootstrap is the stack-wide level as the plan applies it.
type resolvedInstallBootstrap struct {
	mode   string
	level  string
	source string
}

// resolveInstallBootstrapLevel fails closed on a spec that never chose a
// level. CUE carries no default, so a missing field here means the spec
// predates the cutover.
func resolveInstallBootstrapLevel(install map[string]any) (resolvedInstallBootstrap, error) {
	mode, err := stringField(install, "spec.install", "mode")
	if err != nil {
		return resolvedInstallBootstrap{}, err
	}
	level, exists, err := optionalStringField(install, "spec.install", "bootstrapLevel")
	if err != nil {
		return resolvedInstallBootstrap{}, err
	}
	if !exists || level == "" {
		return resolvedInstallBootstrap{}, fail(ErrInvalidInput, bootstrapLevelSpecPath, bootstrapLevelMissingGuidance)
	}
	if _, known := bootstrapLevels[level]; !known {
		return resolvedInstallBootstrap{}, fail(ErrInvalidInput, bootstrapLevelSpecPath, bootstrapLevelUnknownValueMessage, level)
	}
	source, exists, err := optionalStringField(install, "spec.install", "bootstrapLevelSource")
	if err != nil {
		return resolvedInstallBootstrap{}, err
	}
	if !exists || source == "" {
		source = bootstrapSourceExplicitOverride
	} else if _, known := bootstrapLevelSources[source]; !known {
		return resolvedInstallBootstrap{}, fail(ErrInvalidInput, bootstrapLevelSourceSpecPath, "bootstrap level source %q is not unifier_proposal, system_default, explicit_stack_override or upgrade_migrated", source)
	}
	if mode == bootstrapInstallModeBare && level != bootstrapLevelClean {
		level, source = bootstrapLevelClean, bootstrapSourceBareClamp
	}
	return resolvedInstallBootstrap{mode: mode, level: level, source: source}, nil
}

// WorkloadSetupLevel resolves already validated desired choices for an
// authoring preview. It uses the same inheritance as the execution plan.
func WorkloadSetupLevel(mode, stack, group, workload string) string {
	install := resolvedInstallBootstrap{mode: mode, level: stack}
	level, _ := install.workloadBootstrapLevel(workload, group)
	return level
}

// workloadBootstrapLevel resolves one workload: bare clamp, then the
// workload's explicit override, then the explicit level of the primary
// workload of its use case, then the stack-wide level.
func (install resolvedInstallBootstrap) workloadBootstrapLevel(override, group string) (string, string) {
	if install.mode == bootstrapInstallModeBare {
		return bootstrapLevelClean, bootstrapSourceBareClamp
	}
	if override != "" {
		return override, bootstrapSourceWorkloadOverride
	}
	if group != "" {
		return group, bootstrapSourceGroupOverride
	}
	return install.level, install.source
}

func selectionBootstrapLevel(selection map[string]any, path string) (string, error) {
	level, exists, err := optionalStringField(selection, path, "bootstrapLevel")
	if err != nil || !exists {
		return "", err
	}
	if _, known := bootstrapLevels[level]; !known {
		return "", fail(ErrInvalidInput, path+".bootstrapLevel", bootstrapLevelUnknownValueMessage, level)
	}
	return level, nil
}
