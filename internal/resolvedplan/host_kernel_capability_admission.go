package resolvedplan

import (
	"fmt"
	"slices"
)

// applyHostKernelCapabilityAdmission admits a module whose component requires
// Linux host kernel device interfaces (kvm, android-binder) against the
// capabilities attested on each placed node. Like sandbox-runtime admission it
// only ever tightens runtimeAdmission: an unobserved node is unverified; an
// observed node lacking a required interface is unsatisfied so Apply fails
// closed before installing an emulator that cannot run.
func applyHostKernelCapabilityAdmission(modules []any, nodes []nodeView) error {
	nodeByID := make(map[string]nodeView, len(nodes))
	for _, node := range nodes {
		nodeByID[node.id] = node
	}
	for index, raw := range modules {
		path := fmt.Sprintf("resolvedPlan.modules[%d]", index)
		module, err := asObject(raw, path)
		if err != nil {
			return err
		}
		required, err := moduleHostKernelCapabilities(module, path)
		if err != nil {
			return err
		}
		if len(required) == 0 {
			continue
		}
		nodeRefs, err := stringListField(module, path, "nodeRefs", true)
		if err != nil {
			return err
		}
		status := "ready"
		for _, nodeRef := range nodeRefs {
			node, exists := nodeByID[nodeRef]
			if !exists {
				return fail(ErrInvalidInput, path+".nodeRefs", "placed module node is absent from the inventory")
			}
			nodeStatus, err := hostKernelCapabilityNodeAdmission(required, node.inventoryFacts)
			if err != nil {
				return err
			}
			status = mergeRuntimeAdmissionStatus(status, nodeStatus)
		}
		if existing, ok := module["runtimeAdmission"].(map[string]any); ok {
			existingStatus, err := stringField(existing, path+".runtimeAdmission", "status")
			if err != nil {
				return err
			}
			status = mergeRuntimeAdmissionStatus(status, existingStatus)
		}
		module["runtimeAdmission"] = map[string]any{"status": status}
	}
	return nil
}

func moduleHostKernelCapabilities(module map[string]any, path string) ([]string, error) {
	runtime, declared, err := optionalObjectField(module, path, "runtime")
	if err != nil || !declared {
		return nil, err
	}
	rawComponents, exists := runtime["components"]
	if !exists {
		return nil, nil
	}
	components, ok := rawComponents.([]any)
	if !ok {
		return nil, fail(ErrInvalidInput, path+".runtime.components", "must be a list")
	}
	var required []string
	for position, entry := range components {
		componentPath := fmt.Sprintf("%s.runtime.components[%d]", path, position)
		component, err := asObject(entry, componentPath)
		if err != nil {
			return nil, err
		}
		rawCaps, hasCaps := component["hostKernelCapabilities"]
		if !hasCaps || rawCaps == nil {
			continue
		}
		caps, ok := rawCaps.([]any)
		if !ok {
			return nil, fail(ErrInvalidInput, componentPath+".hostKernelCapabilities", "must be a list")
		}
		for capIndex, rawCap := range caps {
			name, ok := rawCap.(string)
			if !ok {
				return nil, fail(ErrInvalidInput, fmt.Sprintf("%s.hostKernelCapabilities[%d]", componentPath, capIndex), "must be a string")
			}
			if !slices.Contains(required, name) {
				required = append(required, name)
			}
		}
	}
	return required, nil
}

func hostKernelCapabilityNodeAdmission(required []string, facts map[string]any) (string, error) {
	raw, observed := facts["hostKernelCapabilities"]
	if !observed || raw == nil {
		return "unverified", nil
	}
	entries, ok := raw.([]any)
	if !ok {
		return "", fail(ErrInvalidInput, "inventory.hostKernelCapabilities", "must be a list")
	}
	available := make([]string, 0, len(entries))
	for position, entry := range entries {
		name, ok := entry.(string)
		if !ok {
			return "", fail(ErrInvalidInput, fmt.Sprintf("inventory.hostKernelCapabilities[%d]", position), "must be a string")
		}
		available = append(available, name)
	}
	for _, capability := range required {
		if !slices.Contains(available, capability) {
			return "unsatisfied", nil
		}
	}
	return "ready", nil
}
