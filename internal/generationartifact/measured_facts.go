package generationartifact

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// freeSpaceFact changes with every file written and never needs a new plan.
const freeSpaceFact = "storageCapacity.freeGiB"

// measuredNodeFacts are the hardware and network facts StackKits measures on a
// server. Its architecture, its site and its Docker engine are not among them:
// another one of those is another server.
var measuredNodeFacts = []string{
	"accelerators", "amd64MicroarchitectureLevel", "containerRuntimes", "cpuCores",
	"hostKernelCapabilities", "observedOS", "ramGB", "siteAddress", "storageGB", "virtualization",
}

// MeasuredFactsChanged compares this plan completely with a newer resolution.
// It returns the facts of nodeRef that changed, and an error when anything else
// did: a setting, an application, an image, an open port, or the Docker engine
// of a server. A listener may differ only by the server's own address, from the
// recorded one to the one measured now.
//
// Whether the hardware still carries the applications is part of a plan too. It
// follows from the facts, so the caller asks next.RequireReady for it.
func (p VerifiedPlan) MeasuredFactsChanged(next VerifiedPlan, nodeRef string) ([]string, error) {
	before, err := decodeResolution(p)
	if err != nil {
		return nil, err
	}
	after, err := decodeResolution(next)
	if err != nil {
		return nil, err
	}
	recorded, measured := planNode(before, nodeRef), planNode(after, nodeRef)
	if len(recorded) == 0 || len(measured) == 0 {
		return nil, errors.New("the plan records no measured facts of this server")
	}
	var changed []string
	oldAddress, _ := recorded["siteAddress"].(string)
	newAddress, _ := measured["siteAddress"].(string)
	for _, fact := range measuredNodeFacts {
		if reflect.DeepEqual(recorded[fact], measured[fact]) || fact == "observedOS" && !sameSystem(recorded[fact], measured[fact]) {
			continue
		}
		changed = append(changed, fact)
		restoreField(measured, recorded, fact)
	}
	old, _ := recorded["storageCapacity"].(map[string]any)
	current, _ := measured["storageCapacity"].(map[string]any)
	if old != nil && current != nil {
		for _, fact := range []string{"freeGiB", "filesystemClass", "filesystemType", "supportsOwnership"} {
			if !reflect.DeepEqual(old[fact], current[fact]) {
				changed = append(changed, "storageCapacity."+fact)
				restoreField(current, old, fact)
			}
		}
	}
	if oldAddress != "" && newAddress != "" {
		restoreListenerAddress(before, after, oldAddress, newAddress)
	}
	restoreDerived(before, after)
	if !reflect.DeepEqual(before, after) {
		return changed, fail(ErrBindingMismatch, "resolvedPlan", "more than the measured facts of this server changed since the plan was made")
	}
	return changed, nil
}

// LostHostFeatures names the devices and processor or kernel features nodeRef
// had in this plan and has no longer, or has less of, in a newer one.
func (p VerifiedPlan) LostHostFeatures(next VerifiedPlan, nodeRef string) []string {
	before, beforeErr := decodeResolution(p)
	after, afterErr := decodeResolution(next)
	if beforeErr != nil || afterErr != nil {
		return nil
	}
	old, current := planNode(before, nodeRef), planNode(after, nodeRef)
	var lost []string
	for _, fact := range []struct{ field, label string }{
		{"accelerators", "accelerator"}, {"hostKernelCapabilities", "kernel feature"}, {"containerRuntimes", "container runtime"},
	} {
		now := namedFacts(current[fact.field])
		for name, value := range namedFacts(old[fact.field]) {
			if found, exists := now[name]; !exists {
				lost = append(lost, fact.label+" "+name)
			} else if !reflect.DeepEqual(found, value) {
				lost = append(lost, fact.label+" "+name+" as it was at the last Apply")
			}
		}
	}
	slices.Sort(lost)
	oldLevel, newLevel := fmt.Sprint(old["amd64MicroarchitectureLevel"]), fmt.Sprint(current["amd64MicroarchitectureLevel"])
	if old["amd64MicroarchitectureLevel"] != nil && oldLevel != newLevel && (current["amd64MicroarchitectureLevel"] == nil || newLevel < oldLevel) {
		lost = append(lost, "processor level x86-64-v"+oldLevel)
	}
	return lost
}

// namedFacts reads a list of plain names, or of objects by their vendor or name.
func namedFacts(value any) map[string]any {
	named := map[string]any{}
	list, _ := value.([]any)
	for _, entry := range list {
		switch fact := entry.(type) {
		case string:
			named[fact] = fact
		case map[string]any:
			for _, key := range []string{"vendor", "name"} {
				if name, _ := fact[key].(string); name != "" {
					named[name] = fact
					break
				}
			}
		}
	}
	return named
}

// OnlyFreeSpace reports that a comparison found nothing a new plan is for.
func OnlyFreeSpace(changed []string) bool {
	return !slices.ContainsFunc(changed, func(fact string) bool { return fact != freeSpaceFact })
}

func decodeResolution(plan VerifiedPlan) (map[string]any, error) {
	raw, err := executionResolution(plan.canonical, plan.binding.CompilerVersion)
	if err != nil {
		return nil, err
	}
	var document map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	err = decoder.Decode(&document)
	return document, err
}

func planNode(plan map[string]any, nodeRef string) map[string]any {
	document := plan
	for _, key := range []string{"source", "inventory", "document", "nodes", nodeRef} {
		document, _ = document[key].(map[string]any)
	}
	return document
}

// sameSystem admits another version of the same distribution, or a system an
// earlier release did not record.
func sameSystem(before, after any) bool {
	old, _ := before.(map[string]any)
	current, _ := after.(map[string]any)
	return old == nil || current != nil && old["family"] == current["family"] && old["distribution"] == current["distribution"]
}

func restoreField(target, source map[string]any, field string) {
	if value, exists := source[field]; exists {
		target[field] = value
	} else {
		delete(target, field)
	}
}

func restoreListenerAddress(before, after map[string]any, oldAddress, newAddress string) {
	recorded, current := planList(before, "network", "runtimeListeners"), planList(after, "network", "runtimeListeners")
	if len(recorded) != len(current) {
		return
	}
	for index := range current {
		old, _ := recorded[index].(map[string]any)
		listener, _ := current[index].(map[string]any)
		if old != nil && listener != nil && old["bindAddress"] == oldAddress && listener["bindAddress"] == newAddress {
			listener["bindAddress"] = oldAddress
		}
	}
}

func planList(plan map[string]any, section, field string) []any {
	parent, _ := plan[section].(map[string]any)
	list, _ := parent[field].([]any)
	return list
}

// restoreDerived takes over what follows from the compared facts: the hash of
// the Inventory, and whether the hardware carries the selected modules.
func restoreDerived(before, after map[string]any) {
	restoreField(after, before, "inventoryHash")
	for _, path := range [][2]string{{"fleetLifecycle", "inventoryHash"}, {"executionReadiness", "apply"}} {
		old, _ := before[path[0]].(map[string]any)
		current, _ := after[path[0]].(map[string]any)
		if old != nil && current != nil {
			restoreField(current, old, path[1])
		}
	}
	oldSource, _ := before["source"].(map[string]any)
	newSource, _ := after["source"].(map[string]any)
	oldInventory, _ := oldSource["inventory"].(map[string]any)
	newInventory, _ := newSource["inventory"].(map[string]any)
	if oldInventory != nil && newInventory != nil {
		restoreField(newInventory, oldInventory, "hash")
	}
	oldModules, _ := before["modules"].([]any)
	newModules, _ := after["modules"].([]any)
	if len(oldModules) != len(newModules) {
		return
	}
	for index := range newModules {
		old, _ := oldModules[index].(map[string]any)
		module, _ := newModules[index].(map[string]any)
		if old != nil && module != nil {
			restoreField(module, old, "runtimeAdmission")
		}
	}
}
