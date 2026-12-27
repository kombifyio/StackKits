package resolvedplan

import "fmt"

// resolveBridgeOriginMTLSTargets closes the node-local origin proxy placement
// over the selected workload origins. HA control members that do not host a
// published workload must not receive an empty proxy contract or health gate.
func resolveBridgeOriginMTLSTargets(spec *specView, resolved *resolution, eligibleNodeRefs []string) ([]string, []string, error) {
	if spec.bridge == nil {
		return nil, nil, fail(ErrUnresolvedPlacement, "spec.bridge", "origin mTLS runtime requires an explicit publication")
	}
	publications, err := objectListOptional(spec.bridge, "publications")
	if err != nil {
		return nil, nil, err
	}
	if len(publications) == 0 {
		return nil, nil, fail(ErrUnresolvedPlacement, "spec.bridge.publications", "origin mTLS runtime requires at least one publication")
	}
	eligible := stringSet(eligibleNodeRefs)
	selectedNodes := map[string]struct{}{}
	for index, publication := range publications {
		path := fmt.Sprintf("spec.bridge.publications[%d]", index)
		serviceRef, err := stringField(publication, path, "serviceRef")
		if err != nil {
			return nil, nil, err
		}
		matches := 0
		for _, workload := range resolved.workloads {
			route, err := objectField(workload.alternative, "catalog.workloads."+workload.id+".alternative", "route")
			if err != nil {
				return nil, nil, err
			}
			workloadServiceRef, err := stringField(route, "catalog.workloads."+workload.id+".alternative.route", "serviceRef")
			if err != nil {
				return nil, nil, err
			}
			if workloadServiceRef != serviceRef {
				continue
			}
			matches++
			for _, nodeRef := range workload.nodeRefs {
				if _, ok := eligible[nodeRef]; !ok {
					return nil, nil, fail(ErrUnresolvedPlacement, path+".serviceRef", "published workload origin node %q is outside the origin mTLS runtime envelope", nodeRef)
				}
				selectedNodes[nodeRef] = struct{}{}
			}
		}
		if matches != 1 {
			return nil, nil, fail(ErrUnresolvedPlacement, path+".serviceRef", "publication service %q must bind exactly one selected workload origin, got %d", serviceRef, matches)
		}
	}
	nodeRefs := sortedSet(selectedNodes)
	siteRefs := make([]string, 0, len(nodeRefs))
	for _, nodeRef := range nodeRefs {
		node, exists := spec.nodeByID[nodeRef]
		if !exists {
			return nil, nil, fail(ErrUnresolvedPlacement, "spec.nodes", "published workload origin node %q is absent", nodeRef)
		}
		siteRefs = append(siteRefs, node.siteRef)
	}
	return sortStringsUnique(siteRefs), nodeRefs, nil
}

func runtimeAdapterTargetsModule(resolved *resolution, moduleID string) bool {
	for _, workload := range resolved.workloads {
		if workload.runtimeAdapterModuleID == moduleID {
			return true
		}
	}
	return false
}

func resolveRuntimeAdapterModuleTargets(spec *specView, resolved *resolution, moduleID string, eligibleNodeRefs []string) ([]string, []string, error) {
	eligible := stringSet(eligibleNodeRefs)
	selectedNodes := map[string]struct{}{}
	for _, workload := range resolved.workloads {
		if workload.runtimeAdapterModuleID != moduleID {
			continue
		}
		for _, nodeRef := range workload.nodeRefs {
			if _, ok := eligible[nodeRef]; !ok {
				return nil, nil, fail(ErrUnresolvedPlacement, "spec.workloads."+workload.id+".placement", "runtime adapter module %q cannot target workload node %q", moduleID, nodeRef)
			}
			selectedNodes[nodeRef] = struct{}{}
		}
	}
	if len(selectedNodes) == 0 {
		return nil, nil, fail(ErrUnresolvedPlacement, "catalog.modules."+moduleID, "runtime adapter module has no selected workload targets")
	}
	nodeRefs := sortedSet(selectedNodes)
	siteRefs := make([]string, 0, len(nodeRefs))
	for _, nodeRef := range nodeRefs {
		siteRefs = append(siteRefs, spec.nodeByID[nodeRef].siteRef)
	}
	return sortStringsUnique(siteRefs), nodeRefs, nil
}

func resolveModuleProvider(moduleID, selectedProvider string, contract map[string]any) (string, error) {
	if selectedProvider == "" {
		return "", fail(ErrUnrealizedModule, "catalog.modules."+moduleID, "selected module has no governing selected provider")
	}
	declaredProvider, hasProvider, err := optionalStringField(contract, "catalog.modules."+moduleID, "providerRef")
	if err != nil {
		return "", err
	}
	if hasProvider && selectedProvider != "" && declaredProvider != selectedProvider {
		return "", fail(ErrContractConflict, "catalog.modules."+moduleID+".providerRef", "module belongs to %q but provider realization selected it for %q", declaredProvider, selectedProvider)
	}
	if selectedProvider == "" && hasProvider {
		return declaredProvider, nil
	}
	return selectedProvider, nil
}

func resolveModuleTargets(moduleID, providerID string, contract map[string]any, spec *specView, providerNodes map[string][]string) ([]string, []string, error) {
	return resolveModuleTargetsWithInventoryAttestation(moduleID, providerID, contract, spec, providerNodes, true)
}

func resolveModuleTargetsWithInventoryAttestation(moduleID, providerID string, contract map[string]any, spec *specView, providerNodes map[string][]string, attestInventory bool) ([]string, []string, error) {
	supportedKinds, err := stringListField(contract, "catalog.modules."+moduleID, "supportedSiteKinds", true)
	if err != nil {
		return nil, nil, err
	}
	controlMembers, err := stringListField(spec.controlPlane, "spec.controlPlane", "members", true)
	if err != nil {
		return nil, nil, err
	}
	context := moduleTargetContext{
		authoritySiteRef: spec.authoritySiteRef,
		controlMembers:   moduleTargetStringSet(controlMembers),
		attestInventory:  attestInventory,
	}
	var siteRefs, nodeRefs []string
	for _, node := range spec.nodes {
		if !node.enabled || !contains(supportedKinds, node.siteKind) {
			continue
		}
		if providerID != "" && !contains(providerNodes[providerID], node.id) {
			continue
		}
		matches, err := moduleNodeMatchesContract(moduleID, contract, node, context)
		if err != nil {
			return nil, nil, err
		}
		if !matches {
			continue
		}
		nodeRefs = append(nodeRefs, node.id)
		siteRefs = append(siteRefs, node.siteRef)
	}
	siteRefs, nodeRefs = sortStringsUnique(siteRefs), sortStringsUnique(nodeRefs)
	if len(siteRefs) == 0 || len(nodeRefs) == 0 {
		return nil, nil, fail(ErrUnrealizedModule, "catalog.modules."+moduleID, "module has no eligible target nodes")
	}
	return siteRefs, nodeRefs, nil
}

type moduleTargetContext struct {
	authoritySiteRef string
	controlMembers   map[string]struct{}
	attestInventory  bool
}

func intersectStrings(left, right []string) []string {
	allowed := stringSet(right)
	var result []string
	for _, value := range left {
		if _, exists := allowed[value]; exists {
			result = append(result, value)
		}
	}
	return sortStringsUnique(result)
}

func moduleTargetStringSet(values []string) map[string]struct{} {
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		result[value] = struct{}{}
	}
	return result
}
