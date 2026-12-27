package resolvedplan

import "github.com/kombifyio/stackkits/internal/capacityfit"

//nolint:gocyclo // Eligibility is the conjunction of all site, node, role, inventory, and provider constraints.
func moduleNodeMatchesContract(moduleID string, contract map[string]any, node nodeView, context moduleTargetContext) (bool, error) {
	path := "catalog.modules." + moduleID
	selection, hasSelection, err := optionalObjectField(contract, path, "nodeSelection")
	if err != nil {
		return false, err
	}
	if hasSelection {
		authority, err := stringField(selection, path+".nodeSelection", "authority")
		if err != nil {
			return false, err
		}
		switch authority {
		case "any":
		case "control-authority-site":
			if node.siteRef != context.authoritySiteRef {
				return false, nil
			}
		case "non-control-authority-sites":
			if node.siteRef == context.authoritySiteRef {
				return false, nil
			}
		default:
			return false, fail(ErrContractConflict, path+".nodeSelection.authority", "unsupported authority selector %q", authority)
		}

		membership, err := stringField(selection, path+".nodeSelection", "controlPlaneMembers")
		if err != nil {
			return false, err
		}
		_, isMember := context.controlMembers[node.id]
		switch membership {
		case "any":
		case "only":
			if !isMember {
				return false, nil
			}
		case "exclude":
			if isMember {
				return false, nil
			}
		default:
			return false, fail(ErrContractConflict, path+".nodeSelection.controlPlaneMembers", "unsupported control-plane membership selector %q", membership)
		}

		requiredRoles, err := stringListField(selection, path+".nodeSelection", "requiredRoles", false)
		if err != nil {
			return false, err
		}
		for _, role := range requiredRoles {
			if !contains(node.roles, role) {
				return false, nil
			}
		}
		labels, hasLabels, err := optionalObjectField(selection, path+".nodeSelection", "matchLabels")
		if err != nil {
			return false, err
		}
		if hasLabels {
			nodeLabels, _, err := optionalObjectField(node.object, "spec.nodes."+node.id, "labels")
			if err != nil {
				return false, err
			}
			for key, wanted := range labels {
				if nodeLabels[key] != wanted {
					return false, nil
				}
			}
		}
	}

	requirements, hasRequirements, err := optionalObjectField(contract, path, "runtimeRequirements")
	if err != nil || !hasRequirements {
		return !hasRequirements, err
	}
	return moduleNodeSatisfiesRuntimeRequirements(moduleID, requirements, node)
}

func moduleNodeSatisfiesRuntimeRequirements(moduleID string, requirements map[string]any, node nodeView) (bool, error) {
	path := "catalog.modules." + moduleID + ".runtimeRequirements"
	hardware, err := objectField(node.object, "spec.nodes."+node.id, "hardware")
	if err != nil {
		return false, err
	}
	if allowed, err := stringListField(requirements, path, "allowedArchitectures", false); err != nil {
		return false, err
	} else if len(allowed) > 0 {
		arch, err := stringField(hardware, "spec.nodes."+node.id+".hardware", "arch")
		if err != nil {
			return false, err
		}
		if !contains(allowed, arch) {
			return false, nil
		}
	}
	if allowed, err := stringListField(requirements, path, "allowedVirtualization", false); err != nil {
		return false, err
	} else if len(allowed) > 0 {
		virtualization, err := stringField(hardware, "spec.nodes."+node.id+".hardware", "virtualization")
		if err != nil {
			return false, err
		}
		if !contains(allowed, virtualization) {
			return false, nil
		}
	}
	return true, nil
}

func evaluateRuntimeAdmission(requirements map[string]any, nodeRefs []string, nodes []nodeView) (map[string]any, error) {
	status := "ready"
	for _, nodeID := range nodeRefs {
		var node nodeView
		found := false
		for _, candidate := range nodes {
			if candidate.id == nodeID {
				node = candidate
				found = true
				break
			}
		}
		if !found {
			return nil, fail(ErrInvalidInput, "inventory.nodes."+nodeID, "placed module node is absent from the spec")
		}
		nodeStatus, err := nodeRuntimeAdmission(requirements, node)
		if err != nil {
			return nil, err
		}
		status = mergeRuntimeAdmissionStatus(status, nodeStatus)
	}
	return map[string]any{"status": status}, nil
}

func nodeRuntimeAdmission(requirements map[string]any, node nodeView) (string, error) {
	status := "ready"
	requiredFacts, err := stringListField(requirements, "runtimeRequirements", "requireInventoryFacts", false)
	if err != nil {
		return "", err
	}
	for _, fact := range requiredFacts {
		// Spec declarations are intent, not observed inventory evidence.
		if value, exists := node.inventoryFacts[fact]; !exists || value == nil {
			status = mergeRuntimeAdmissionStatus(status, "unverified")
		}
	}
	minimum, capacity := capacityfit.Vector{}, capacityfit.Vector{}
	for _, axis := range []struct {
		requirement string
		fact        string
		axis        capacityfit.Axis
	}{{"minCpuCores", "cpuCores", capacityfit.CPU}, {"minRamGB", "ramGB", capacityfit.RAM}, {"minStorageGB", "storageGB", capacityfit.Storage}} {
		if _, exists := requirements[axis.requirement]; !exists {
			continue
		}
		wanted, err := intField(requirements, "runtimeRequirements", axis.requirement)
		if err != nil {
			return "", err
		}
		minimum.Set(axis.axis, float64(wanted))
		observed, attested, err := inventoryIntFact(node.inventoryFacts, axis.fact)
		if err != nil {
			return "", err
		}
		if attested {
			capacity.Set(axis.axis, float64(observed))
		}
	}
	verdict, err := capacityfit.AdmitMinimum(minimum, capacityfit.NodeCapacity{NodeRef: node.id, Origin: capacityfit.Inventory, Values: capacity})
	if err != nil {
		return "", fail(ErrInvalidInput, "runtimeRequirements", "%v", err)
	}
	switch verdict {
	case capacityfit.Fail:
		status = mergeRuntimeAdmissionStatus(status, "unsatisfied")
	case capacityfit.Unverified:
		status = mergeRuntimeAdmissionStatus(status, "unverified")
	}
	if _, exists := requirements["minAMD64MicroarchitectureLevel"]; exists {
		wanted, err := intField(requirements, "runtimeRequirements", "minAMD64MicroarchitectureLevel")
		if err != nil {
			return "", err
		}
		architecture, attested, err := optionalStringField(node.inventoryFacts, "inventory", "arch")
		if err != nil {
			return "", err
		}
		if !attested {
			return mergeRuntimeAdmissionStatus(status, "unverified"), nil
		}
		if architecture == "arm64" {
			return status, nil
		}
		if architecture != "amd64" {
			return mergeRuntimeAdmissionStatus(status, "unverified"), nil
		}
		observed, observedOK, err := inventoryIntFact(node.inventoryFacts, "amd64MicroarchitectureLevel")
		if err != nil {
			return "", err
		}
		if !observedOK {
			return mergeRuntimeAdmissionStatus(status, "unverified"), nil
		}
		if observed < 1 || observed > 4 {
			return "", fail(ErrInvalidInput, "inventory.amd64MicroarchitectureLevel", "observed amd64 microarchitecture level must be between 1 and 4")
		}
		if observed < wanted {
			status = mergeRuntimeAdmissionStatus(status, "unsatisfied")
		}
	}
	return status, nil
}

func mergeRuntimeAdmissionStatus(current, next string) string {
	if current == "unsatisfied" || next == "unsatisfied" {
		return "unsatisfied"
	}
	if current == "unverified" || next == "unverified" {
		return "unverified"
	}
	return "ready"
}

func inventoryIntFact(facts map[string]any, name string) (int, bool, error) {
	if facts == nil {
		return 0, false, nil
	}
	if _, exists := facts[name]; !exists {
		return 0, false, nil
	}
	value, err := intField(facts, "inventory", name)
	return value, true, err
}
