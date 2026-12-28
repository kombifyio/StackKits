package architecturev2renderer

import (
	"bytes"
	"encoding/json"

	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/terramatestackgraph"
)

// A plan may raise the memory limit of an application container (resolvedplan
// memory_limit.go). The module renderers only know the declared limits, so
// renderUnit hands them those, the bundle records the raised ones as
// workload.memoryLimitOverrides and the delivery parser puts them back.

// memoryLimitUnit returns the unit a module renderer receives with every
// component at its declared limit, and the raised limits it took off. A limit
// that is no admitted raise stays for the renderer to judge.
func memoryLimitUnit(unit RenderUnit) (RenderUnit, map[string]string, error) {
	// A Terramate stack unit names no component limit (releaseUnit).
	if role, stack := terramatestackgraph.RoleForTemplate(unit.templateRef); stack && role == terramatestackgraph.RoleWorkload || len(unit.runtimeComponentsJSON) == 0 {
		return unit, nil, nil
	}
	module, declared, err := engine.EmbeddedAppModuleV3(unit.moduleID)
	if err != nil || !declared {
		return unit, nil, err
	}
	path := "resolvedPlan.modules." + unit.moduleID + ".renderUnits." + unit.id + ".runtime.components"
	decoder := json.NewDecoder(bytes.NewReader(unit.runtimeComponentsJSON))
	decoder.UseNumber()
	var components []map[string]any
	if err := decoder.Decode(&components); err != nil {
		return RenderUnit{}, nil, wrap(ErrInvalidPlan, path, "decode component graph", err)
	}
	overrides := map[string]string{}
	for _, component := range components {
		id, _ := component["id"].(string)
		resources, _ := component["resources"].(map[string]any)
		limit, _ := resources["memoryLimit"].(string)
		if !module.AdmitsMemoryRaise(id, limit) {
			continue
		}
		for _, catalog := range module.Components {
			if catalog.ID == id {
				resources["memoryLimit"] = catalog.Resources.MemoryLimit
			}
		}
		overrides[id] = limit
	}
	if len(overrides) == 0 {
		return unit, nil, nil
	}
	encoded, err := json.Marshal(components)
	if err != nil {
		return RenderUnit{}, nil, wrap(ErrRendererFailure, path, "encode default component graph", err)
	}
	normalized := unit
	normalized.runtimeComponentsJSON = encoded
	return normalized, overrides, nil
}

// withMemoryLimitOverrides records the raised limits in the one workload bundle
// a module renderer produced.
func withMemoryLimitOverrides(unit RenderUnit, overrides map[string]string, outputs []UnitOutput) ([]UnitOutput, error) {
	path := "resolvedPlan.modules." + unit.moduleID + ".renderUnits." + unit.id + ".outputs"
	recorded := 0
	result := make([]UnitOutput, len(outputs))
	for index, output := range outputs {
		result[index] = output
		var bundle selectedPaaSWorkloadBundle
		if decodeStrict(output.Bytes, &bundle) != nil || bundle.Workload.ModuleRef != unit.moduleID {
			continue
		}
		canonical, err := json.Marshal(bundle)
		if err != nil || !bytes.Equal(append(canonical, '\n'), output.Bytes) {
			return nil, fail(ErrRendererFailure, path, "workload bundle %q is not in canonical form for a memory limit", output.Ref)
		}
		recorded++
		bundle.Workload.MemoryLimitOverrides = overrides
		data, err := json.Marshal(bundle)
		if err != nil {
			return nil, wrap(ErrRendererFailure, path, "marshal workload bundle memory limits", err)
		}
		result[index] = UnitOutput{Ref: output.Ref, Bytes: append(data, '\n')}
	}
	if recorded != 1 {
		return nil, fail(ErrRendererFailure, path, "module %s delivers no single workload bundle for its memory limits", unit.moduleID)
	}
	return result, nil
}

// applyWorkloadMemoryLimits puts a bundle's recorded limits on their components
// after checking them against the module declaration.
func applyWorkloadMemoryLimits(descriptor *ApplicationDeliveryBundleDescriptor, overrides map[string]string, path string) error {
	if len(overrides) == 0 {
		return nil
	}
	module, declared, err := engine.EmbeddedAppModuleV3(descriptor.ModuleRef)
	if err != nil || !declared {
		return fail(ErrInvalidPlan, path, "module %s admits no memory limit", descriptor.ModuleRef)
	}
	applied := 0
	for index := range descriptor.Components {
		component := &descriptor.Components[index]
		limit, raised := overrides[component.ID]
		if !raised {
			continue
		}
		if !module.AdmitsMemoryRaise(component.ID, limit) || component.Resources == nil {
			return fail(ErrInvalidPlan, path, "memory limit of %s is no admitted raise", component.ID)
		}
		resources := *component.Resources
		resources.MemoryLimit = limit
		component.Resources = &resources
		applied++
	}
	if applied != len(overrides) {
		return fail(ErrInvalidPlan, path, "names a component the bundle does not carry")
	}
	return nil
}
