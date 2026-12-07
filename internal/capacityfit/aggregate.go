package capacityfit

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

func Max(left, right Vector) Vector {
	var result Vector
	for _, axis := range axes {
		a, b := left.Value(axis), right.Value(axis)
		switch {
		case a == nil && b == nil:
			continue
		case a == nil:
			result.Set(axis, *b)
		case b == nil || *a >= *b:
			result.Set(axis, *a)
		default:
			result.Set(axis, *b)
		}
	}
	return result
}

func Add(left, right Vector) Vector {
	var result Vector
	for _, axis := range axes {
		a, b := left.Value(axis), right.Value(axis)
		if a == nil && b == nil {
			continue
		}
		value := 0.0
		if a != nil {
			value += *a
		}
		if b != nil {
			value += *b
		}
		result.Set(axis, value)
	}
	return result
}

// Minimum preserves exact budgets; only the inventory comparison rounds up,
// since current inventory facts attest whole cores/GiB.
func Minimum(demand Demand) Vector { return Max(demand.HostFloor, demand.Reservation) }

func uniqueStrings(values []string) []string {
	if len(values) <= 1 {
		if values == nil {
			return nil
		}
		return slices.Clone(values)
	}
	values = slices.Clone(values)
	sort.Strings(values)
	return slices.Compact(values)
}

// Aggregate uses a stable module order for floating-point budget sums. Plans
// normalize module sets before verification; that must not change their demand.
func Aggregate(modules []Module) ([]Demand, error) {
	modules = slices.Clone(modules)
	slices.SortStableFunc(modules, func(left, right Module) int {
		return strings.Compare(left.ID, right.ID)
	})
	byNode := make(map[string]*Demand, len(modules))
	for _, module := range modules {
		if module.ID == "" {
			return nil, fmt.Errorf("module id is required")
		}
		switch module.CapacityDeclaration {
		case "", "declared", "partial", "not_declared":
		default:
			return nil, fmt.Errorf("module %s has an invalid capacity declaration", module.ID)
		}
		if err := validateVector(module.Compute.HostFloor, false); err != nil {
			return nil, fmt.Errorf("module %s: %w", module.ID, err)
		}
		if err := validateVector(module.Compute.Reservation, false); err != nil {
			return nil, fmt.Errorf("module %s: %w", module.ID, err)
		}
		if err := validateVector(module.Compute.Recommended, false); err != nil {
			return nil, fmt.Errorf("module %s: %w", module.ID, err)
		}
		if err := validateVector(module.Compute.Headroom, false); err != nil {
			return nil, fmt.Errorf("module %s: %w", module.ID, err)
		}
		reservation := module.Compute.Reservation
		recommended := Max(module.Compute.Recommended, reservation)
		minimum := Max(module.Compute.HostFloor, reservation)
		var incomplete [len(axes)]bool
		notDeclared := module.CapacityDeclaration == "not_declared"
		for i, axis := range axes {
			incomplete[i] = notDeclared || minimum.Value(axis) == nil
		}
		for _, orthogonal := range module.OrthogonalReservations {
			if err := validateVector(orthogonal, false); err != nil {
				return nil, fmt.Errorf("module %s orthogonal profile: %w", module.ID, err)
			}
			reservation, recommended = Add(reservation, orthogonal), Add(recommended, orthogonal)
			for i, axis := range axes {
				incomplete[i] = incomplete[i] || orthogonal.Value(axis) == nil
			}
		}
		for _, nodeRef := range module.NodeRefs {
			if nodeRef == "" {
				return nil, fmt.Errorf("module %s has an empty node reference", module.ID)
			}
			entry := byNode[nodeRef]
			if entry == nil {
				entry = &Demand{NodeRef: nodeRef, ModuleRefs: []string{}, UnverifiedModuleRefs: []string{}, UnverifiedAxes: []Axis{}}
				byNode[nodeRef] = entry
			}
			entry.ModuleRefs = append(entry.ModuleRefs, module.ID)
			unverified := false
			for i, axis := range axes {
				if incomplete[i] {
					unverified = true
					if !slices.Contains(entry.UnverifiedAxes, axis) {
						entry.UnverifiedAxes = append(entry.UnverifiedAxes, axis)
					}
				}
			}
			if unverified {
				entry.UnverifiedModuleRefs = append(entry.UnverifiedModuleRefs, module.ID)
			}
			entry.HostFloor = Max(entry.HostFloor, module.Compute.HostFloor)
			entry.Reservation = Add(entry.Reservation, reservation)
			entry.Recommended = Add(entry.Recommended, recommended)
			entry.Headroom = Add(entry.Headroom, module.Compute.Headroom)
		}
	}
	nodes := make([]string, 0, len(byNode))
	for nodeRef := range byNode {
		nodes = append(nodes, nodeRef)
	}
	sort.Strings(nodes)
	result := make([]Demand, 0, len(nodes))
	for _, nodeRef := range nodes {
		entry := byNode[nodeRef]
		entry.Recommended = Max(Minimum(*entry), Add(entry.Recommended, entry.Headroom))
		if err := validateVector(entry.HostFloor, false); err != nil {
			return nil, fmt.Errorf("node %s aggregate: %w", nodeRef, err)
		}
		if err := validateVector(entry.Reservation, false); err != nil {
			return nil, fmt.Errorf("node %s aggregate: %w", nodeRef, err)
		}
		if err := validateVector(entry.Recommended, false); err != nil {
			return nil, fmt.Errorf("node %s aggregate: %w", nodeRef, err)
		}
		if err := validateVector(entry.Headroom, false); err != nil {
			return nil, fmt.Errorf("node %s aggregate: %w", nodeRef, err)
		}
		// modules was already sorted by module.ID, so ModuleRefs and
		// UnverifiedModuleRefs are already in sorted order.
		entry.ModuleRefs = slices.Compact(entry.ModuleRefs)
		entry.UnverifiedModuleRefs = slices.Compact(entry.UnverifiedModuleRefs)
		slices.Sort(entry.UnverifiedAxes)
		result = append(result, *entry)
	}
	return result, nil
}
