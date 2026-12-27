package resolvedplan

import (
	"fmt"
	"sort"
)

func resolvePublicationServiceEndpoint(index resolvedServiceEndpointIndex, serviceRef, authoritySiteRef string, nodeSites map[string]string, path string) (resolvedServiceEndpoint, error) {
	moduleRefs := make([]string, 0, len(index))
	for moduleRef := range index {
		moduleRefs = append(moduleRefs, moduleRef)
	}
	sort.Strings(moduleRefs)
	candidates := make([]resolvedServiceEndpoint, 0, 1)
	for _, moduleRef := range moduleRefs {
		catalogEndpoint, exists := index[moduleRef][serviceRef]
		if !exists {
			continue
		}
		if catalogEndpoint.originSelector == "multi-zone" || catalogEndpoint.originSelector == "edge-pool" {
			return resolvedServiceEndpoint{}, fail(ErrContractConflict, path+".serviceRef", "bridge publications require one exact source Site; selector %q needs a separately versioned bridge contract", catalogEndpoint.originSelector)
		}
		endpoint, err := resolveRouteServiceEndpoint(index, moduleRef, serviceRef, authoritySiteRef, nodeSites, path)
		if err != nil {
			return resolvedServiceEndpoint{}, err
		}
		candidates = append(candidates, endpoint)
	}
	if len(candidates) == 0 {
		return resolvedServiceEndpoint{}, fail(ErrUnrealizedModule, path+".serviceRef", "service %q is not exported by any selected module", serviceRef)
	}
	if len(candidates) != 1 {
		return resolvedServiceEndpoint{}, fail(ErrContractConflict, path+".serviceRef", "service %q is ambiguously exported by %d selected modules", serviceRef, len(candidates))
	}
	return candidates[0], nil
}

func resolvedNodeSiteIndex(nodes []nodeView) map[string]string {
	result := make(map[string]string, len(nodes))
	for _, node := range nodes {
		result[node.id] = node.siteRef
	}
	return result
}

func validateBridgePublicationProjection(plan ResolvedPlan, catalogModules ...map[string]map[string]any) error {
	bridge, exists, err := optionalObjectField(map[string]any(plan), "resolvedPlan", "bridge")
	if err != nil || !exists {
		return err
	}
	modules, err := objectListField(map[string]any(plan), "resolvedPlan", "modules")
	if err != nil {
		return err
	}
	providers, err := objectListField(map[string]any(plan), "resolvedPlan", "providers")
	if err != nil {
		return err
	}
	nodeSites, _, _, err := resolvedTopologyIndex(plan)
	if err != nil {
		return err
	}
	selectedSiteRefs, err := resolvedPlanSiteRefs(plan)
	if err != nil {
		return err
	}
	controlPlane, err := objectField(map[string]any(plan), "resolvedPlan", "controlPlane")
	if err != nil {
		return err
	}
	authoritySiteRef, err := stringField(controlPlane, "resolvedPlan.controlPlane", "authoritySiteRef")
	if err != nil {
		return err
	}
	data, err := objectField(map[string]any(plan), "resolvedPlan", "data")
	if err != nil {
		return err
	}
	// The compiler omits access when the spec declares no policy; a bridge
	// without publications then has no policy to bind.
	access, _, err := optionalObjectField(map[string]any(plan), "resolvedPlan", "access")
	if err != nil {
		return err
	}
	want, err := resolveBridgePlan(bridge, objectMapsAsAny(modules), selectedSiteRefs, authoritySiteRef, nodeSites, data, access, objectMapsAsAny(providers), catalogModules...)
	if err != nil {
		return fmt.Errorf("recompute resolvedPlan.bridge publications: %w", err)
	}
	if equal, err := canonicalEqual(bridge, want); err != nil {
		return err
	} else if !equal {
		haveHash, _ := canonicalHash(bridge, false)
		wantHash, _ := canonicalHash(want, false)
		return fmt.Errorf("resolvedPlan.bridge is not the exact catalog-owned publication projection (%s != %s)", haveHash, wantHash)
	}
	return nil
}

func resolvedPlanSiteRefs(plan ResolvedPlan) ([]string, error) {
	sites, err := objectListField(map[string]any(plan), "resolvedPlan", "sites")
	if err != nil {
		return nil, err
	}
	result := make([]string, 0, len(sites))
	for index, site := range sites {
		ref, err := stringField(site, fmt.Sprintf("resolvedPlan.sites[%d]", index), "id")
		if err != nil {
			return nil, err
		}
		result = append(result, ref)
	}
	return result, nil
}
