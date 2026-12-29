package resolvedplan

import "github.com/kombifyio/stackkits/internal/usecasecatalog"

// An application module realizes most owner settings itself, through the
// settingVariants of its components. The workload alternative lists them as
// inputs.settings.moduleRefs. Their values travel in the module runtime
// (runtime.settings), which is fingerprinted, and the workload bundle records
// them; no render unit names them. A plan without one is byte-identical to a
// plan of a module that declares none.

func workloadSettingsContract(alternative map[string]any) map[string]any {
	inputs, _ := alternative["inputs"].(map[string]any)
	contract, _ := inputs["settings"].(map[string]any)
	return contract
}

// splitModuleSettings separates the settings the module realizes from those
// its render units and the generic overrides take.
func splitModuleSettings(alternative, settings map[string]any) (module, plan map[string]any) {
	refs, _ := workloadSettingsContract(alternative)["moduleRefs"].([]any)
	if len(refs) == 0 {
		return nil, settings
	}
	module, plan = map[string]any{}, make(map[string]any, len(settings))
	for key, value := range settings {
		if anyStringListContains(refs, key) {
			module[key] = value
			continue
		}
		plan[key] = value
	}
	return module, plan
}

// applyModuleSettings puts the module's own settings into its runtime.
func applyModuleSettings(settings, runtime map[string]any) error {
	if len(settings) == 0 {
		return nil
	}
	cloned, err := cloneObject(settings, true)
	if err != nil {
		return err
	}
	runtime["settings"] = cloned
	return nil
}

// projectBoundModuleSettings reconstructs the runtime settings of a resolved
// plan from its workload selection and the bound catalog alternative.
func projectBoundModuleSettings(plan ResolvedPlan, catalog *indexedCatalog, moduleID string, runtime map[string]any) error {
	workloads, err := objectListOptional(map[string]any(plan), "workloads")
	if err != nil {
		return fail(ErrInvalidInput, "resolvedPlan.workloads", "%v", err)
	}
	for _, workload := range workloads {
		resolved, _ := workload["alternative"].(map[string]any)
		if resolved["moduleRef"] != moduleID {
			continue
		}
		id, _ := workload["id"].(string)
		alternativeID, _ := resolved["id"].(string)
		alternative, err := workloadAlternative(catalog.workloads[id], id, alternativeID)
		if err != nil {
			return err
		}
		settings, _ := workload["settings"].(map[string]any)
		moduleSettings, _ := splitModuleSettings(alternative, settings)
		return applyModuleSettings(moduleSettings, runtime)
	}
	return nil
}

// checkWorkloadSettingValues refuses a value outside the type and bounds the
// catalog declares for it.
func checkWorkloadSettingValues(workloadID string, workload *resolvedWorkloadSelection) error {
	path := "spec.workloads." + workloadID + ".settings."
	if key, err := usecasecatalog.CheckConfigurationSettings(workload.alternative, workload.settings); err != nil {
		return fail(ErrInvalidInput, path+key, "%v", err)
	}
	module, _ := splitModuleSettings(workload.alternative, workload.settings)
	for key := range module {
		if workload.runtimeAdapterID != componentReleaseAdapter {
			return fail(ErrInvalidInput, path+key, "an application setting requires the %s runtime adapter", componentReleaseAdapter)
		}
	}
	return nil
}
