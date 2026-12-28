package resolvedplan

import (
	"slices"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/usecasecatalog"
)

// An application that runs out of memory takes a higher limit through the
// generic workload setting `memoryLimit.<componentId>` ("4g", "1536m"). One
// scalar per component, so a caller that edits only scalar settings can write
// it. It only raises: a value the default has reached is inert, a value above
// three times the default is held there (usecasecatalog.RaisedMemoryLimit), so
// a StackKits update may move its own limit either way. Reservation and
// CPU keep their declaration.
//
// Like `release`, it is projected into the module runtime before it is
// fingerprinted; the renderers receive the catalog default and the bundle
// records the override.
const MemoryLimitSettingPrefix = "memoryLimit."

func memoryLimitKeys(settings map[string]any) []string {
	var keys []string
	for key := range settings {
		if strings.HasPrefix(key, MemoryLimitSettingPrefix) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// applyMemoryLimits raises the limit of every component the settings name.
func applyMemoryLimits(moduleID string, settings, module, runtime map[string]any) error {
	components, _ := runtime["components"].([]any)
	for _, key := range memoryLimitKeys(settings) {
		path := "catalog.modules." + moduleID + ".settings." + key
		id := strings.TrimPrefix(key, MemoryLimitSettingPrefix)
		index := slices.IndexFunc(components, func(raw any) bool {
			component, _ := raw.(map[string]any)
			return component["id"] == id
		})
		if index < 0 {
			return fail(ErrInvalidInput, path, "component %q does not exist", id)
		}
		component, _ := components[index].(map[string]any)
		catalogDefault, err := usecasecatalog.ComponentMemoryDefault(module, component)
		if err != nil {
			return fail(ErrInvalidInput, path, "%v", err)
		}
		requested, ok := settings[key].(string)
		if !ok {
			return fail(ErrInvalidInput, path, "requires a memory quantity such as 1536m or 4g")
		}
		raised, err := usecasecatalog.RaisedMemoryLimit(catalogDefault, requested)
		if err != nil {
			return fail(ErrInvalidInput, path, "%v", err)
		}
		if raised != "" {
			resources, _ := component["resources"].(map[string]any)
			resources["memoryLimit"] = raised
		}
	}
	return nil
}
