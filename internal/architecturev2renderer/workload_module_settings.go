package architecturev2renderer

import (
	"bytes"
	"encoding/json"

	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/terramatestackgraph"
)

// An application module realizes its own owner settings through settingVariants
// (resolvedplan module_settings.go). The module renderers only know the
// declared component graph, so renderUnit takes the settings off the unit, the
// bundle records them as workload.settings and the delivery parser applies the
// declared variants with the same engine function the node renders with.

// moduleSettingsUnit returns the unit a module renderer receives without the
// module's own settings, and those settings as text.
func moduleSettingsUnit(unit RenderUnit) (RenderUnit, map[string]string, error) {
	module, declared, err := engine.EmbeddedAppModuleV3(unit.moduleID)
	if err != nil || !declared || len(unit.runtimeSettingsJSON) == 0 {
		return unit, nil, err
	}
	path := "resolvedPlan.modules." + unit.moduleID + ".runtime.settings"
	decoder := json.NewDecoder(bytes.NewReader(unit.runtimeSettingsJSON))
	decoder.UseNumber()
	var values map[string]any
	if err := decoder.Decode(&values); err != nil {
		return RenderUnit{}, nil, wrap(ErrInvalidPlan, path, "decode application settings", err)
	}
	if len(values) == 0 {
		return unit, nil, nil
	}
	settings := make(map[string]string, len(values))
	for key, value := range values {
		text, err := engine.AppModuleSettingText(value)
		if err == nil {
			err = module.ModuleSettingValue(key, text)
		}
		if err != nil {
			return RenderUnit{}, nil, wrap(ErrInvalidPlan, path+"."+key, "application setting", err)
		}
		settings[key] = text
	}
	normalized := unit
	normalized.runtimeSettingsJSON = []byte("{}")
	// A Terramate stack unit renders no component (memoryLimitUnit).
	if role, stack := terramatestackgraph.RoleForTemplate(unit.templateRef); stack && role == terramatestackgraph.RoleWorkload {
		return normalized, nil, nil
	}
	return normalized, settings, nil
}

// applyWorkloadModuleSettings applies a bundle's recorded settings to its
// components after checking them against the module declaration.
func applyWorkloadModuleSettings(descriptor *ApplicationDeliveryBundleDescriptor, settings map[string]string, path string) error {
	if len(settings) == 0 {
		return nil
	}
	module, declared, err := engine.EmbeddedAppModuleV3(descriptor.ModuleRef)
	if err != nil || !declared {
		return fail(ErrInvalidPlan, path, "module %s realizes no application setting", descriptor.ModuleRef)
	}
	for key, value := range settings {
		if err := module.ModuleSettingValue(key, value); err != nil {
			return wrap(ErrInvalidPlan, path+"."+key, "application setting", err)
		}
	}
	for _, catalog := range module.Components {
		for index := range descriptor.Components {
			component := &descriptor.Components[index]
			if component.ID != catalog.ID || len(catalog.SettingVariants) == 0 {
				continue
			}
			// The sign-in rights were compared with the declaration before.
			changed, err := engine.AppModuleWithSettings(engine.AppModuleV3Component{
				Command: component.Command, Environment: component.Environment, SecretEnvironment: component.SecretEnvironment,
				Egress: component.Egress, SettingVariants: module.OwnSettingVariants(catalog), Traits: catalog.Traits,
			}, settings)
			if err != nil {
				return wrap(ErrInvalidPlan, path, "application settings of "+component.ID, err)
			}
			component.Command, component.Environment, component.SecretEnvironment, component.Egress =
				changed.Command, changed.Environment, changed.SecretEnvironment, changed.Egress
			component.SettingFiles = changed.SettingFiles
			if client := changed.Traits.PocketIDClient; client != nil && client.Configuration != nil && component.PocketIDClient != nil && component.PocketIDClient.Configuration != nil {
				component.PocketIDClient.Configuration.Body = client.Configuration.Body
			}
		}
	}
	descriptor.Settings = settings
	return nil
}
