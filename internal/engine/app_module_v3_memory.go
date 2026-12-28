package engine

import "github.com/kombifyio/stackkits/internal/usecasecatalog"

// RaisableMemoryLimit returns the declared memory limit of a component an
// owner may raise with `memoryLimit.<componentId>`. A helper, a one-shot and a
// component whose ceiling is fixed elsewhere keep theirs.
func (c AppModuleV3Component) RaisableMemoryLimit() (string, bool) {
	if c.Lifecycle != "daemon" || c.EnabledBySetting != "" || c.ResourcesFromComputeProfile ||
		c.Security != nil && (c.Security.MemLimit != "" || c.Security.MemswapLimit != "") ||
		c.Resources == nil || c.Resources.MemoryLimit == "" {
		return "", false
	}
	return c.Resources.MemoryLimit, true
}

// AdmitsMemoryRaise reports whether limit is an admitted raise of the declared
// limit of one component.
func (m AppModuleV3) AdmitsMemoryRaise(componentID, limit string) bool {
	for _, component := range m.Components {
		if component.ID != componentID {
			continue
		}
		declared, raisable := component.RaisableMemoryLimit()
		if !raisable {
			return false
		}
		raised, err := usecasecatalog.RaisedMemoryLimit(declared, limit)
		return err == nil && raised != "" && raised == limit
	}
	return false
}
