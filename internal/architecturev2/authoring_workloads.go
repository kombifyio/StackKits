package architecturev2

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
)

// refuseSharedExclusiveNodeUseCases stops init early when a use case that
// needs a dedicated node (#WorkloadContractV2.exclusiveNode) is selected with
// another application use case: the initial spec has one node, so the plan
// could never resolve.
func refuseSharedExclusiveNodeUseCases(catalog resolvedplan.Catalog, selections map[string]useCaseWorkloadSelection) error {
	var exclusive, applications []string
	for _, candidate := range catalog.Workloads {
		object := map[string]any(candidate)
		metadata, _ := object["metadata"].(map[string]any)
		id, _ := metadata["id"].(string)
		if _, selected := selections[id]; !selected {
			continue
		}
		if flag, _ := object["exclusiveNode"].(bool); flag {
			exclusive = append(exclusive, id)
		} else if kind, _ := object["kind"].(string); kind == "application" {
			applications = append(applications, id)
		}
	}
	if len(exclusive) == 0 || len(exclusive)+len(applications) < 2 {
		return nil
	}
	sort.Strings(exclusive)
	others := append(append([]string{}, exclusive[1:]...), applications...)
	sort.Strings(others)
	return resolveError(ErrInvalidStackSpec, fmt.Sprintf("use case %q needs a dedicated node and cannot share the initial node with %s; initialize it in its own StackSpec (its own node), or add a separate node and set placement.nodeRefs", exclusive[0], strings.Join(others, ", ")), nil)
}

// resolveUseCaseWorkloadSelections maps requested use-case IDs onto the kit's
// declared workloads and the catalog alternative for the selected computeTier.
// Omitted fits and unknown IDs fail closed.
func resolveUseCaseWorkloadSelections(
	profile stackspecmigration.KitProfile,
	definition resolvedplan.KitDefinition,
	catalog resolvedplan.Catalog,
	useCases []string,
	platform string,
	computeTier string,
) (map[string]useCaseWorkloadSelection, error) {
	platform = strings.TrimSpace(platform)
	computeTier = strings.TrimSpace(computeTier)
	if computeTier == "" {
		computeTier = installComputeTierStandard
	}
	if len(useCases) == 0 {
		if platform != "" {
			return nil, resolveError(ErrInvalidStackSpec, "--platform selects the runtime adapter for chosen use cases; combine it with --use-case (e.g. --use-case photos --platform coolify)", nil)
		}
		return nil, nil
	}
	declared := map[string]bool{}
	if policy, ok := definition["workloads"].(map[string]any); ok {
		for _, field := range []string{"required", "defaults", "optional"} {
			if list, ok := policy[field].([]any); ok {
				for _, entry := range list {
					if id, ok := entry.(string); ok {
						declared[id] = true
					}
				}
			}
		}
	}

	workloadsByID, err := indexCatalogWorkloads(catalog)
	if err != nil {
		return nil, resolveError(ErrAuthorityLoad, err.Error(), err)
	}
	selections := make(map[string]useCaseWorkloadSelection, len(useCases))
	for _, useCase := range useCases {
		useCase = strings.TrimSpace(useCase)
		if useCase == "" {
			continue
		}
		if !declared[useCase] {
			return nil, choiceError(ChoiceError{Problem: ChoiceUnknownUseCase, Kit: string(profile), Value: useCase})
		}
		contract := workloadsByID[useCase]
		alternativeID := ""
		if contract != nil {
			fit := resolvedplan.CatalogWorkloadComputeTierFit(contract, computeTier)
			if fit.Declared && !fit.Included {
				reason := fit.Reason
				if reason == "" {
					reason = "catalog omits this use case on the selected graph"
				}
				return nil, resolveError(ErrInvalidStackSpec, fmt.Sprintf("use case %q is not included on computeTier %q: %s", useCase, computeTier, reason), nil)
			}
			if fit.Declared && fit.Included && fit.AlternativeID != "" {
				alternativeID = fit.AlternativeID
			} else {
				alternativeID, _ = contract["defaultAlternative"].(string)
			}
		}
		if strings.TrimSpace(alternativeID) == "" {
			return nil, resolveError(ErrAuthorityLoad, fmt.Sprintf("workload %q has no governed catalog alternative for computeTier %q", useCase, computeTier), nil)
		}
		if platform != "" {
			allowed := workloadAlternativeAllowedAdapterRefs(contract, alternativeID)
			if !containsStringValue(allowed, platform) {
				return nil, resolveError(ErrInvalidStackSpec, fmt.Sprintf("platform %q is not an allowed runtime adapter for use case %q (alternative %q); allowed: %s", platform, useCase, alternativeID, strings.Join(allowed, ", ")), nil)
			}
		}
		selections[useCase] = useCaseWorkloadSelection{
			Alternative:        alternativeID,
			RuntimeAdapterRef:  platform,
			RequiredSecretRefs: workloadAlternativeRequiredSecretRefs(contract, alternativeID),
		}
	}
	return selections, nil
}

type useCaseWorkloadSelection struct {
	MinimumTLSVersion    string
	ServiceEndpoint      map[string]any
	ExternalControlPlane bool
	ModuleRef            string
	CoreServiceRefs      []string
	Alternative          string
	RuntimeAdapterRef    string
	RequiredSecretRefs   []string
	PlatformManagement   string
	// HoldsNoData marks a workload contract that declares no data classes;
	// its private route needs no data binding.
	HoldsNoData bool
	// CloudEligible is the selected module's Cloud-site eligibility, the
	// predicate the use-case catalog exports as cloudEligible, and
	// CloudIneligibility the reason when it is not.
	CloudEligible      bool
	CloudIneligibility string
}

func containsStringValue(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// workloadAlternativeAllowedAdapterRefs returns runtime.allowedAdapterRefs of
// the selected workload alternative.
func workloadAlternativeAllowedAdapterRefs(contract map[string]any, alternativeID string) []string {
	alternatives, _ := contract["alternatives"].([]any)
	for _, raw := range alternatives {
		alternative, _ := raw.(map[string]any)
		if alternative == nil {
			continue
		}
		if id, _ := alternative["id"].(string); id != alternativeID {
			continue
		}
		runtime, _ := alternative["runtime"].(map[string]any)
		if runtime == nil {
			return nil
		}
		rawRefs, _ := runtime["allowedAdapterRefs"].([]any)
		refs := make([]string, 0, len(rawRefs))
		for _, entry := range rawRefs {
			if ref, ok := entry.(string); ok {
				refs = append(refs, ref)
			}
		}
		return refs
	}
	return nil
}

// workloadAlternativeRequiredSecretRefs returns the secret input refs the
// selected alternative declares as required (alternative.inputs.secretInputs.
// requiredRefs). The initial spec satisfies them with the canonical opaque
// convention secret://workloads/<workload>/<ref>, except fixed platform custody
// slots selected by workloadSecretReference.
func workloadAlternativeRequiredSecretRefs(contract map[string]any, alternativeID string) []string {
	alternatives, _ := contract["alternatives"].([]any)
	for _, raw := range alternatives {
		alternative, _ := raw.(map[string]any)
		if alternative == nil {
			continue
		}
		if id, _ := alternative["id"].(string); id != alternativeID {
			continue
		}
		inputs, _ := alternative["inputs"].(map[string]any)
		if inputs == nil {
			return nil
		}
		secretInputs, _ := inputs["secretInputs"].(map[string]any)
		if secretInputs == nil {
			return nil
		}
		rawRefs, _ := secretInputs["requiredRefs"].([]any)
		refs := make([]string, 0, len(rawRefs))
		for _, entry := range rawRefs {
			if ref, ok := entry.(string); ok && strings.TrimSpace(ref) != "" {
				refs = append(refs, ref)
			}
		}
		return refs
	}
	return nil
}

func sortedSelectionKeys(values map[string]useCaseWorkloadSelection) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func workloadSecretReference(workloadRef, slot string) string {
	if workloadRef == "wiki" && slot == "registry-auth" {
		return architecturev2renderer.WikiRegistrySecretRef
	}
	return fmt.Sprintf("secret://workloads/%s/%s", workloadRef, slot)
}

// Use the same alternative, placement, capacity and access checks as other
// native workloads. Do not retain a second copy of their selection in intent.
func (a *cueAuthority) resolvePlatformServices(kit string, o *AuthoringOverrides) error {
	o.UseCases = slices.Clone(o.UseCases)
	o.UseCaseAlternatives = maps.Clone(o.UseCaseAlternatives)
	if o.UseCaseAlternatives == nil {
		o.UseCaseAlternatives = map[string]string{}
	}
	choices := o.PlatformServices
	o.PlatformServices = map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(choices)) {
		option, err := a.platformCatalog.Select(kit, id, choices[id])
		if err != nil {
			return err
		}
		workload := option.WorkloadRef
		if workload == "" {
			o.PlatformServices[id] = option.ID
			continue
		}
		if other, ok := o.UseCaseAlternatives[workload]; ok && other != option.ID {
			return fmt.Errorf("platform service %s conflicts with %s=%s", id, workload, other)
		}
		if !slices.Contains(o.UseCases, workload) {
			o.UseCases = append(o.UseCases, workload)
		}
		o.UseCaseAlternatives[workload] = option.ID
	}
	return nil
}
