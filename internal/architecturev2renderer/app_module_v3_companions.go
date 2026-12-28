package architecturev2renderer

import (
	"maps"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/engine"
)

// The compiler supplies the selected workload and alternative. The module
// owns the entire wiring, including any override of a standalone default.
// Companions that need custody still require their dedicated renderer.
func appModuleCompanionWiring(entry engine.AppModuleV3Component) ([]selectedPaaSCompanionEnvironment, error) {
	var wiring []selectedPaaSCompanionEnvironment
	seen := map[engine.AppModuleCompanion]bool{}
	for _, addon := range entry.Companions {
		choice := engine.AppModuleCompanion{WorkloadRef: addon.WorkloadRef, AlternativeRef: addon.AlternativeRef}
		if choice.WorkloadRef == "" || choice.AlternativeRef == "" || seen[choice] {
			return nil, fail(ErrInvalidPlan, "companions", "requires distinct workload and alternative pairs")
		}
		seen[choice] = true
		if len(addon.SecretEnvironment) != 0 || len(addon.Environment)+len(addon.TrustedAuthorities) == 0 {
			return nil, fail(ErrInvalidPlan, "companions", "requires declared environment values or trusted authorities without custody")
		}
		if len(addon.TrustedAuthorities) > 0 && !slices.Contains(slices.Collect(maps.Values(entry.EnvironmentFromRoute)), "https-trusted-authorities") {
			return nil, fail(ErrInvalidPlan, "companions", "trusted authorities require a route binding")
		}
		for name := range addon.Environment {
			_, routed := entry.EnvironmentFromRoute[name]
			_, owned := entry.OwnerEnvironment[name]
			_, protected := entry.SecretEnvironment[name]
			if routed || owned || protected || slices.Contains(entry.SettingEnvironment, name) || slices.Contains(entry.RestoreActivationEnvironment, name) {
				return nil, fail(ErrInvalidPlan, "companions", "%s has a separate binding", name)
			}
		}
		wiring = append(wiring, selectedPaaSCompanionEnvironment{
			WorkloadRef: addon.WorkloadRef, AlternativeRef: addon.AlternativeRef, Environment: maps.Clone(addon.Environment),
		})
	}
	return wiring, nil
}

func materializeAppModuleCompanions(entry engine.AppModuleV3Component, target *selectedPaaSRuntimeComponent, selected []workloadCompanion, path string) ([]string, error) {
	if target == nil {
		return nil, fail(ErrInvalidPlan, path, "missing companion entry component")
	}
	if !maps.Equal(target.Environment, entry.Environment) {
		return nil, fail(ErrInvalidPlan, path, "companion wiring cannot replace other environment bindings")
	}
	var choices []engine.AppModuleCompanion
	for _, pick := range selected {
		if _, ok := companionEntry(target.CompanionEnvironment, pick); !ok || len(pick.Custody) != 0 {
			return nil, fail(ErrInvalidPlan, path, "companion selection has no declared wiring")
		}
		choices = append(choices, engine.AppModuleCompanion{WorkloadRef: pick.WorkloadRef, AlternativeRef: pick.AlternativeRef})
	}
	projected, hosts := engine.AppModuleWithCompanions(entry, choices)
	target.Environment = maps.Clone(projected.Environment)
	target.CompanionEnvironment = nil
	return hosts, nil
}

// A rendered bundle has no selection list. Recognize only complete declared
// selections, then reproduce all environment values from the same pure
// projection used at render time. Compare before restoring the declared
// defaults for the regular component graph check.
func verifyAppModuleCompanions(entry engine.AppModuleV3Component, wiring []selectedPaaSCompanionEnvironment, target *selectedPaaSRuntimeComponent,
	route *applicationDeliveryRoute, catalog engine.AppModuleV3CatalogMeta, path string) error {
	if target == nil || len(target.CompanionEnvironment) != 0 || len(target.CompanionSecretEnvironment) != 0 {
		return fail(ErrInvalidPlan, path, "expected a materialized entry without companion declarations")
	}
	// Every present binding names the same authorities. An omitted binding
	// can only pass the route check below when originUnsetAdmitted allows it.
	var authoritiesValue string
	haveAuthorities := false
	for name, source := range entry.EnvironmentFromRoute {
		if source != "https-trusted-authorities" || route == nil {
			continue
		}
		value, present := target.Environment[name]
		if !present {
			continue
		}
		if haveAuthorities && authoritiesValue != value {
			return fail(ErrInvalidPlan, path, "trusted authority bindings disagree")
		}
		authoritiesValue, haveAuthorities = value, true
	}
	var hosts []string
	if haveAuthorities {
		base, err := appModuleRouteEnvValue("https-trusted-authorities", route)
		if err != nil {
			return err
		}
		if extra, ok := strings.CutPrefix(authoritiesValue, base+" "); ok {
			hosts = strings.Fields(extra)
		}
	}
	var choices []engine.AppModuleCompanion
	seen := map[string]bool{}
	for _, addon := range entry.Companions {
		if !completeAppModuleCompanion(addon, target.Environment, hosts) {
			continue
		}
		if seen[addon.WorkloadRef] {
			return fail(ErrInvalidPlan, path, "conflicting companion alternatives for %s", addon.WorkloadRef)
		}
		seen[addon.WorkloadRef] = true
		choices = append(choices, engine.AppModuleCompanion{WorkloadRef: addon.WorkloadRef, AlternativeRef: addon.AlternativeRef})
	}
	projected, authorities := engine.AppModuleWithCompanions(entry, choices)
	if route != nil || !catalog.OriginOptional {
		if err := verifyAndStripAppModuleRouteEnv(target, entry.EnvironmentFromRoute, route, catalog.OriginUnsetAdmitted, path, authorities...); err != nil {
			return err
		}
	}
	if !maps.Equal(projected.Environment, target.Environment) {
		return fail(ErrInvalidPlan, path, "environment differs from the declared delivery route and companion wiring")
	}
	target.Environment = maps.Clone(entry.Environment)
	target.CompanionEnvironment = wiring
	return nil
}

func completeAppModuleCompanion(addon engine.AppModuleV3Companion, environment map[string]string, hosts []string) bool {
	for name, expected := range addon.Environment {
		if got, ok := environment[name]; !ok || got != expected {
			return false
		}
	}
	for _, host := range addon.TrustedAuthorities {
		if !slices.Contains(hosts, host) {
			return false
		}
	}
	return true
}
