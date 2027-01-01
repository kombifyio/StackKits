package engine

import (
	"slices"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// personalizationRefsByModule names the personalize/* adapters that brand a
// released platform module. An application names its adapter in its own
// declaration. Preview and execution read the same two sources, so a module
// outside both is shown without personalization and never reported as tailored.
var personalizationRefsByModule = map[string][]string{
	"stackkits-basement-core-lite-runtime":    {PersonalizeBaseHubBranding, PersonalizeTinyAuthBranding, PersonalizePocketIDBranding},
	"stackkits-cloud-core-standalone-runtime": {PersonalizeBaseHubBranding, PersonalizeTinyAuthBranding, PersonalizePocketIDBranding},
	"stackkits-homepage-runtime":              {PersonalizeHomepageTailoring},
	"stackkits-uptime-kuma-runtime":           {PersonalizeUptimeKumaTailoring},
	"stackkits-homarr-runtime":                {PersonalizeHomarrTailoring},
}

// PersonalizationRefsForModule returns the adapters that tailor moduleRef.
func PersonalizationRefsForModule(moduleRef string) []string {
	return personalizationRefsByModule[moduleRef]
}

// SetupDeclarationForModule projects the setup facts of one released module
// from its embedded #AppModuleV3 declaration for the plan's setup graph.
func SetupDeclarationForModule(moduleRef string) (resolvedplan.SetupDeclaration, error) {
	declaration := resolvedplan.SetupDeclaration{PersonalizationRefs: PersonalizationRefsForModule(moduleRef)}
	module, declared, err := EmbeddedAppModuleV3(moduleRef)
	if err != nil || !declared {
		return declaration, err
	}
	if ref := module.Lifecycle.OptionalPersonalizationRef; ref != "" {
		declaration.PersonalizationRefs = append(slices.Clone(declaration.PersonalizationRefs), ref)
	}
	declaration.AlternativeRef = module.AlternativeRef
	declaration.ActionRefs = module.Lifecycle.SetupActionRefs
	declaration.MinFunctionalLevel = module.Lifecycle.MinFunctionalLevel
	for _, requirement := range module.Capabilities.RequiresWorkloads {
		level := requirement.MinFunctionalLevel
		if level == "" {
			level = string(PersonalizationBootstrapClean)
		}
		declaration.Requires = append(declaration.Requires, resolvedplan.SetupRequirement{
			WorkloadRef: requirement.WorkloadRef, AlternativeRef: requirement.AlternativeRef, MinFunctionalLevel: level,
		})
	}
	return declaration, nil
}
