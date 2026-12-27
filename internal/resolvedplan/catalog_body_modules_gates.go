package resolvedplan

import (
	"fmt"
	"reflect"
)

//nolint:gocyclo // Gate-body validation is the exhaustive fail-closed boundary for provider, module, health, and lifecycle gates.
func validateResolvedGateBodies(plan ResolvedPlan, catalog *indexedCatalog, capabilityProviders map[string]string) error {
	providerValues, err := objectListField(map[string]any(plan), "resolvedPlan", "providers")
	if err != nil {
		return err
	}
	providers, err := indexObjectsByID(providerValues, "resolvedPlan.providers")
	if err != nil {
		return err
	}
	moduleValues, err := objectListField(map[string]any(plan), "resolvedPlan", "modules")
	if err != nil {
		return err
	}
	modules, err := indexObjectsByID(moduleValues, "resolvedPlan.modules")
	if err != nil {
		return err
	}
	nodeSites, nodeKinds, enabledNodes, err := resolvedTopologyIndex(plan)
	if err != nil {
		return err
	}
	providerNodes := make(map[string][]string, len(providers))
	providerSites := make(map[string][]string, len(providers))
	haProviderRef, _, haProviderNodes, err := resolvedHAProviderPlacement(plan)
	if err != nil {
		return err
	}
	for id, provider := range providers {
		supportedKinds, err := stringListField(catalog.providers[id], "catalog.providers."+id, "supportedSiteKinds", true)
		if err != nil {
			return err
		}
		providerNodes[id] = eligibleNodesForKinds(enabledNodes, nodeKinds, supportedKinds)
		if id == haProviderRef {
			providerNodes[id] = haProviderNodes
		}
		providerSites[id], err = stringListField(provider, "resolvedPlan.providers."+id, "siteRefs", true)
		if err != nil {
			return err
		}
	}

	expectedHealth := map[string]map[string]any{}
	appendHealth := func(targetKind, targetRef string, contract map[string]any, siteRefs, nodeRefs []string) error {
		gates, err := materializeContractHealthGates(targetKind, targetRef, contract, siteRefs, nodeRefs, nodeSites)
		if err != nil {
			return err
		}
		for _, gate := range gates {
			gateID := gate["id"].(string)
			if _, duplicate := expectedHealth[gateID]; duplicate {
				return fmt.Errorf("bound catalog projects duplicate health gate %q", gateID)
			}
			expectedHealth[gateID] = gate
		}
		return nil
	}
	for _, capabilityID := range mapKeys(capabilityProviders) {
		providerID := capabilityProviders[capabilityID]
		if err := appendHealth("capability", capabilityID, catalog.capabilities[capabilityID], providerSites[providerID], providerNodes[providerID]); err != nil {
			return err
		}
	}
	for _, providerID := range mapKeys(providers) {
		if err := appendHealth("provider", providerID, catalog.providers[providerID], providerSites[providerID], providerNodes[providerID]); err != nil {
			return err
		}
	}
	for _, moduleID := range mapKeys(modules) {
		siteRefs, err := stringListField(modules[moduleID], "resolvedPlan.modules."+moduleID, "siteRefs", true)
		if err != nil {
			return err
		}
		nodeRefs, err := stringListField(modules[moduleID], "resolvedPlan.modules."+moduleID, "nodeRefs", true)
		if err != nil {
			return err
		}
		if err := appendHealth("module", moduleID, catalog.modules[moduleID], siteRefs, nodeRefs); err != nil {
			return err
		}
	}
	serviceEndpoints, err := indexResolvedServiceEndpoints(objectMapsAsAny(moduleValues))
	if err != nil {
		return err
	}
	if err := bindServiceEndpointHealthContracts(serviceEndpoints, catalog.modules); err != nil {
		return err
	}
	network, err := objectField(map[string]any(plan), "resolvedPlan", "network")
	if err != nil {
		return err
	}
	routes, err := objectListField(network, "resolvedPlan.network", "routes")
	if err != nil {
		return err
	}
	backendPools, err := objectListField(network, "resolvedPlan.network", "backendPools")
	if err != nil {
		return err
	}
	poolsByID, err := indexObjectsByID(backendPools, "resolvedPlan.network.backendPools")
	if err != nil {
		return err
	}
	for routeIndex, route := range routes {
		routePath := fmt.Sprintf("resolvedPlan.network.routes[%d]", routeIndex)
		routeID, err := stringField(route, routePath, "id")
		if err != nil {
			return err
		}
		moduleRef, err := stringField(route, routePath, "moduleRef")
		if err != nil {
			return err
		}
		serviceRef, err := stringField(route, routePath, "serviceRef")
		if err != nil {
			return err
		}
		endpoint, exists := serviceEndpoints[moduleRef][serviceRef]
		if !exists {
			return fmt.Errorf("%s has no bound service endpoint", routePath)
		}
		poolRef, err := stringField(route, routePath, "backendPoolRef")
		if err != nil {
			return err
		}
		backendPool, exists := poolsByID[poolRef]
		if !exists {
			return fmt.Errorf("%s.backendPoolRef %q has no bound pool", routePath, poolRef)
		}
		gate, err := buildRouteHealthGate(routeID, backendPool, endpoint)
		if err != nil {
			return err
		}
		gateID := gate["id"].(string)
		if _, duplicate := expectedHealth[gateID]; duplicate {
			return fmt.Errorf("bound catalog projects duplicate route health gate %q", gateID)
		}
		expectedHealth[gateID] = gate
	}

	gates, err := objectField(map[string]any(plan), "resolvedPlan", "gates")
	if err != nil {
		return err
	}
	healthValues, err := objectListField(gates, "resolvedPlan.gates", "health")
	if err != nil {
		return err
	}
	actualHealth, err := indexObjectsByID(healthValues, "resolvedPlan.gates.health")
	if err != nil {
		return err
	}
	if !sameStringSet(mapKeys(actualHealth), mapKeys(expectedHealth)) {
		return fmt.Errorf("resolvedPlan.gates.health is not the exact selected catalog health projection")
	}
	for _, gateID := range mapKeys(actualHealth) {
		if equal, err := canonicalEqual(actualHealth[gateID], expectedHealth[gateID]); err != nil {
			return err
		} else if !equal {
			return fmt.Errorf("resolvedPlan.gates.health.%s does not match its bound catalog health body", gateID)
		}
	}

	evidenceValues, err := objectListField(gates, "resolvedPlan.gates", "evidence")
	if err != nil {
		return err
	}
	actualEvidence, err := indexObjectsByID(evidenceValues, "resolvedPlan.gates.evidence")
	if err != nil {
		return err
	}
	var scenarios []string
	for _, gate := range evidenceValues {
		scenario, err := stringField(gate, "resolvedPlan.gates.evidence", "scenario")
		if err != nil {
			return err
		}
		scenarios = append(scenarios, scenario)
	}
	scenarios = sortStringsUnique(scenarios)
	healthIDs := mapKeys(expectedHealth)
	artifacts, err := objectField(map[string]any(plan), "resolvedPlan", "generation")
	if err != nil {
		return err
	}
	artifactValues, err := objectListField(artifacts, "resolvedPlan.generation", "artifacts")
	if err != nil {
		return err
	}
	var artifactIDs []string
	for index, artifact := range artifactValues {
		id, err := stringField(artifact, fmt.Sprintf("resolvedPlan.generation.artifacts[%d]", index), "id")
		if err != nil {
			return err
		}
		artifactIDs = append(artifactIDs, id)
	}
	artifactIDs = sortStringsUnique(artifactIDs)
	expectedEvidence := make(map[string]map[string]any, len(scenarios))
	for index, scenario := range scenarios {
		id := fmt.Sprintf("evidence-%03d", index+1)
		expectedEvidence[id] = map[string]any{
			"id": id, "scenario": scenario, "phase": "verify", "producer": "evidence-runner", "required": true,
			"healthGateRefs": stringSliceAny(healthIDs), "artifactRefs": stringSliceAny(artifactIDs),
		}
	}
	if !sameStringSet(mapKeys(actualEvidence), mapKeys(expectedEvidence)) {
		return fmt.Errorf("resolvedPlan.gates.evidence IDs are not the deterministic bound evidence projection")
	}
	for _, gateID := range mapKeys(actualEvidence) {
		if equal, err := canonicalEqual(actualEvidence[gateID], expectedEvidence[gateID]); err != nil {
			return err
		} else if !equal {
			return fmt.Errorf("resolvedPlan.gates.evidence.%s is not the deterministic bound evidence projection", gateID)
		}
	}
	evidenceIDByScenario := make(map[string]string, len(expectedEvidence))
	for gateID, gate := range expectedEvidence {
		evidenceIDByScenario[gate["scenario"].(string)] = gateID
	}
	for _, providerID := range mapKeys(providers) {
		owner, hasOwner, err := optionalObjectField(providers[providerID], "resolvedPlan.providers."+providerID, "owner")
		if err != nil {
			return err
		}
		if !hasOwner {
			continue
		}
		var wantHealthRefs []string
		for gateID, gate := range expectedHealth {
			if gate["targetKind"] == "provider" && gate["targetRef"] == providerID {
				wantHealthRefs = append(wantHealthRefs, gateID)
			}
		}
		wantHealthRefs = sortStringsUnique(wantHealthRefs)
		haveHealthRefs, err := stringListField(owner, "resolvedPlan.providers."+providerID+".owner", "healthGateRefs", true)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(haveHealthRefs, wantHealthRefs) {
			return fmt.Errorf("resolvedPlan.providers.%s.owner.healthGateRefs is not the exact bound provider health projection", providerID)
		}
		providerEvidence, err := stringListField(catalog.providers[providerID], "catalog.providers."+providerID, "evidence", true)
		if err != nil {
			return err
		}
		wantEvidenceRefs := make([]string, 0, len(providerEvidence))
		for _, scenario := range providerEvidence {
			gateID, exists := evidenceIDByScenario[scenario]
			if !exists {
				return fmt.Errorf("bound provider %q evidence scenario %q has no deterministic evidence gate", providerID, scenario)
			}
			wantEvidenceRefs = append(wantEvidenceRefs, gateID)
		}
		wantEvidenceRefs = sortStringsUnique(wantEvidenceRefs)
		haveEvidenceRefs, err := stringListField(owner, "resolvedPlan.providers."+providerID+".owner", "evidenceGateRefs", true)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(haveEvidenceRefs, wantEvidenceRefs) {
			return fmt.Errorf("resolvedPlan.providers.%s.owner.evidenceGateRefs is not the exact bound provider evidence projection", providerID)
		}
	}
	wantApply := map[string]any{
		"requireFreshPlanHash": true, "requireCompatibleCLI": true, "requireCompatibleRuntime": true,
		"requireGenerationArtifacts": true, "requireResolvedSecrets": true,
	}
	haveApply, err := objectField(gates, "resolvedPlan.gates", "apply")
	if err != nil {
		return err
	}
	if equal, err := canonicalEqual(haveApply, wantApply); err != nil {
		return err
	} else if !equal {
		return fmt.Errorf("resolvedPlan.gates.apply does not match the bound compiler gate contract")
	}
	return nil
}
