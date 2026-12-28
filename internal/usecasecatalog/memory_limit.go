package usecasecatalog

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
)

// The bounds of the workload setting `memoryLimit.<componentId>`
// (resolvedplan memory_limit.go) are decided here, so the resolver, the node
// check and the released catalog read one rule.
const (
	memoryLimitMaximumFactor = 3
	// memoryLimitCeilingMiB keeps the arithmetic far from overflow.
	memoryLimitCeilingMiB = math.MaxInt32
)

var memoryQuantityPattern = regexp.MustCompile(`^([1-9][0-9]*)(m|g)$`)

// CatalogMemoryLimit is one component of a catalog module whose limit an owner
// may raise, with the catalog default and the highest admitted value.
type CatalogMemoryLimit struct {
	ComponentID string `json:"componentId"`
	Default     string `json:"default"`
	Maximum     string `json:"maximum"`
}

func memoryMiB(quantity string) (int64, bool) {
	match := memoryQuantityPattern.FindStringSubmatch(quantity)
	if match == nil {
		return 0, false
	}
	value, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil || value > memoryLimitCeilingMiB {
		return 0, false
	}
	if match[2] == "g" {
		value *= 1024
	}
	return value, value <= memoryLimitCeilingMiB
}

// RaisedMemoryLimit returns the limit a request gives a component: the request
// itself, held at the maximum, or "" when the catalog default has reached it.
// Neither end is an error, so a release that changes a default never stops at a
// limit raised earlier.
func RaisedMemoryLimit(catalogDefault, requested string) (string, error) {
	base, ok := memoryMiB(catalogDefault)
	if !ok {
		return "", fmt.Errorf("the catalog default %q is no memory quantity", catalogDefault)
	}
	value, ok := memoryMiB(requested)
	if !ok {
		return "", fmt.Errorf("%q is no memory quantity such as 1536m or 4g", requested)
	}
	if value <= base {
		return "", nil
	}
	if value > memoryLimitMaximumFactor*base {
		return memoryMaximum(catalogDefault), nil
	}
	return requested, nil
}

func memoryMaximum(catalogDefault string) string {
	match := memoryQuantityPattern.FindStringSubmatch(catalogDefault)
	if match == nil {
		return ""
	}
	value, _ := strconv.ParseInt(match[1], 10, 64)
	return strconv.FormatInt(memoryLimitMaximumFactor*value, 10) + match[2]
}

// ComponentMemoryDefault returns the catalog limit of a runtime component an
// owner may raise, or why it keeps it.
func ComponentMemoryDefault(module, component map[string]any) (string, error) {
	resources, _ := component["resources"].(map[string]any)
	limit, _ := resources["memoryLimit"].(string)
	switch {
	case component["lifecycle"] != "daemon":
		return "", fmt.Errorf("only a running application container takes a memory limit")
	case component["enabledBySetting"] != nil:
		return "", fmt.Errorf("an optional helper of the application keeps its catalog limit")
	case limit == "":
		return "", fmt.Errorf("the component declares no memory limit")
	case takesComputeProfile(module):
		return "", fmt.Errorf("the limit is fixed by the module's compute profile")
	}
	return limit, nil
}

// takesComputeProfile reports a module whose renderer receives the selected
// compute profile and takes its container ceilings from it.
func takesComputeProfile(module map[string]any) bool {
	units, _ := module["renderUnits"].([]any)
	for _, rawUnit := range units {
		unit, _ := rawUnit.(map[string]any)
		bindings, _ := unit["inputBindings"].([]any)
		if slices.ContainsFunc(bindings, func(raw any) bool {
			binding, _ := raw.(map[string]any)
			return binding["targetRef"] == "compute-profile"
		}) {
			return true
		}
	}
	return false
}

// CatalogMemoryLimits lists the components of a catalog module whose limit may
// be raised, in component ID order.
func CatalogMemoryLimits(module map[string]any) []CatalogMemoryLimit {
	runtime, _ := module["runtime"].(map[string]any)
	components, _ := runtime["components"].([]any)
	var limits []CatalogMemoryLimit
	for _, raw := range components {
		component, _ := raw.(map[string]any)
		limit, err := ComponentMemoryDefault(module, component)
		if err != nil {
			continue
		}
		id, _ := component["id"].(string)
		limits = append(limits, CatalogMemoryLimit{ComponentID: id, Default: limit, Maximum: memoryMaximum(limit)})
	}
	sort.Slice(limits, func(i, j int) bool { return limits[i].ComponentID < limits[j].ComponentID })
	return limits
}
