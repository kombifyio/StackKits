package resolvedplan

import (
	"fmt"
	"sort"
	"strings"
)

func buildGates(profile *profileView, resolved *resolution, catalog *indexedCatalog, providerSites, providerNodes, moduleSites, moduleNodes map[string][]string, nodeSites map[string]string, artifacts, routeHealth []any) (map[string]any, error) {
	var health []any
	var healthIDs []string
	appendHealth := func(targetKind, targetRef string, contract map[string]any, siteRefs, nodeRefs []string) error {
		gates, err := materializeContractHealthGates(targetKind, targetRef, contract, siteRefs, nodeRefs, nodeSites)
		if err != nil {
			return err
		}
		for _, gate := range gates {
			gateID := gate["id"].(string)
			health = append(health, gate)
			healthIDs = append(healthIDs, gateID)
		}
		return nil
	}
	for _, capability := range resolved.capabilityIDs {
		providerID := resolved.providerByCap[capability]
		if err := appendHealth("capability", capability, catalog.capabilities[capability], providerSites[providerID], providerNodes[providerID]); err != nil {
			return nil, err
		}
	}
	for _, provider := range resolved.providerIDs {
		if err := appendHealth("provider", provider, catalog.providers[provider], providerSites[provider], providerNodes[provider]); err != nil {
			return nil, err
		}
	}
	for _, module := range sortedStringMapKeys(moduleSites) {
		if err := appendHealth("module", module, catalog.modules[module], moduleSites[module], moduleNodes[module]); err != nil {
			return nil, err
		}
	}
	for index, rawGate := range routeHealth {
		gate, err := asObject(rawGate, fmt.Sprintf("routeHealth[%d]", index))
		if err != nil {
			return nil, err
		}
		gateID, err := stringField(gate, fmt.Sprintf("routeHealth[%d]", index), "id")
		if err != nil {
			return nil, err
		}
		health = append(health, gate)
		healthIDs = append(healthIDs, gateID)
	}
	if len(health) == 0 {
		return nil, fail(ErrUnrealizedCapability, "gates.health", "selected contracts provide no governed health gate")
	}
	sort.Slice(health, func(i, j int) bool {
		return health[i].(map[string]any)["id"].(string) < health[j].(map[string]any)["id"].(string)
	})
	healthIDs = sortStringsUnique(healthIDs)
	artifactIDs := make([]string, 0, len(artifacts))
	for _, rawArtifact := range artifacts {
		artifact := rawArtifact.(map[string]any)
		artifactIDs = append(artifactIDs, fmt.Sprint(artifact["id"]))
	}
	artifactIDs = sortStringsUnique(artifactIDs)
	scenarios := sortStringsUnique(append(profile.evidence, collectContractEvidence(resolved, catalog, sortedStringMapKeys(moduleSites))...))
	evidence := make([]any, 0, len(scenarios))
	for i, scenario := range scenarios {
		evidence = append(evidence, map[string]any{
			"id": fmt.Sprintf("evidence-%03d", i+1), "scenario": scenario,
			"phase": "verify", "producer": "evidence-runner", "required": true,
			"healthGateRefs": stringSliceAny(healthIDs), "artifactRefs": stringSliceAny(artifactIDs),
		})
	}
	return map[string]any{
		"health": health, "evidence": evidence,
		"apply": map[string]any{
			"requireFreshPlanHash": true, "requireCompatibleCLI": true, "requireCompatibleRuntime": true,
			"requireGenerationArtifacts": true, "requireResolvedSecrets": true,
		},
	}, nil
}

func materializeContractHealthGates(targetKind, targetRef string, contract map[string]any, siteRefs, nodeRefs []string, nodeSites map[string]string) ([]map[string]any, error) {
	healthContracts, err := objectListOptional(contract, "health")
	if err != nil {
		return nil, err
	}
	var result []map[string]any
	for _, healthContract := range healthContracts {
		healthID, err := stringField(healthContract, "health", "id")
		if err != nil {
			return nil, err
		}
		contractHash, err := canonicalHash(healthContract, true)
		if err != nil {
			return nil, err
		}
		scope, _ := healthContract["scope"].(string)
		if scope == "each-node" {
			if targetKind != "module" || len(nodeRefs) == 0 {
				return nil, fail(ErrContractConflict, "health."+healthID+".scope", "each-node health is valid only for a placed module")
			}
			for _, nodeRef := range sortStringsUnique(nodeRefs) {
				siteRef := nodeSites[nodeRef]
				if siteRef == "" || !contains(siteRefs, siteRef) {
					return nil, fail(ErrUnresolvedPlacement, "health."+healthID+".nodeRefs", "node %q has no exact module Site binding", nodeRef)
				}
				gate, err := cloneObject(healthContract, true)
				if err != nil {
					return nil, err
				}
				gateID := contractID(targetKind + "-" + targetRef + "-" + healthID + "-node-" + nodeRef)
				gate["id"], gate["sourceRef"], gate["contractHash"], gate["targetKind"], gate["targetRef"] = gateID, healthID, contractHash, targetKind, targetRef
				gate["siteRefs"], gate["nodeRefs"], gate["required"] = []any{siteRef}, []any{nodeRef}, true
				result = append(result, gate)
			}
			continue
		}
		gate, err := cloneObject(healthContract, true)
		if err != nil {
			return nil, err
		}
		gateID := contractID(targetKind + "-" + targetRef + "-" + healthID)
		gate["id"], gate["sourceRef"], gate["contractHash"], gate["targetKind"], gate["targetRef"] = gateID, healthID, contractHash, targetKind, targetRef
		gate["siteRefs"], gate["required"] = stringSliceAny(siteRefs), true
		if len(nodeRefs) > 0 {
			gate["nodeRefs"] = stringSliceAny(nodeRefs)
		}
		result = append(result, gate)
	}
	return result, nil
}

func collectContractEvidence(resolved *resolution, catalog *indexedCatalog, moduleIDs []string) []string {
	var evidence []string
	for _, capability := range resolved.capabilityIDs {
		values, _ := stringListField(catalog.capabilities[capability], "catalog.capabilities."+capability, "evidence", false)
		evidence = append(evidence, values...)
	}
	for _, provider := range resolved.providerIDs {
		values, _ := stringListField(catalog.providers[provider], "catalog.providers."+provider, "evidence", false)
		evidence = append(evidence, values...)
	}
	for _, addon := range resolved.addonIDs {
		values, _ := stringListField(catalog.addons[addon], "catalog.addons."+addon, "evidence", false)
		evidence = append(evidence, values...)
	}
	evidence = append(evidence, collectModuleEvidence(catalog, moduleIDs)...)
	return evidence
}

func collectModuleEvidence(catalog *indexedCatalog, moduleIDs []string) []string {
	var evidence []string
	for _, module := range moduleIDs {
		values, _ := stringListField(catalog.modules[module], "catalog.modules."+module, "evidence", false)
		evidence = append(evidence, values...)
	}
	return evidence
}

func objectListOptional(object map[string]any, name string) ([]map[string]any, error) {
	if _, exists := object[name]; !exists {
		return nil, nil
	}
	return objectListField(object, "contract", name)
}

func contractID(value string) string {
	value = strings.ToLower(value)
	var builder strings.Builder
	previousDash := false
	for _, character := range value {
		valid := character >= 'a' && character <= 'z' || character >= '0' && character <= '9'
		if valid {
			builder.WriteRune(character)
			previousDash = false
		} else if !previousDash && builder.Len() > 0 {
			builder.WriteByte('-')
			previousDash = true
		}
	}
	return strings.Trim(builder.String(), "-")
}
