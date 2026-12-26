package resolvedplan

import (
	"fmt"
)

type planContracts struct {
	capabilities          []any
	providers             []any
	workloads             []any
	applicationLifecycles []any
	modules               []any
	runtimeNetworks       []any
	evidence              []string
	providerSites         map[string][]string
	providerNodes         map[string][]string
	moduleSites           map[string][]string
	moduleNodes           map[string][]string
	resourceDemand        []any
}

func (c *Compiler) buildPlanContracts(spec *specView, resolved *resolution) (planContracts, error) {
	var contracts planContracts
	var err error
	if contracts.capabilities, contracts.evidence, err = c.buildCapabilities(spec, resolved); err != nil {
		return contracts, err
	}
	var providerEvidence []string
	if contracts.providers, providerEvidence, contracts.providerSites, contracts.providerNodes, err = c.buildProviders(spec, resolved); err != nil {
		return contracts, err
	}
	contracts.evidence = append(contracts.evidence, providerEvidence...)
	if contracts.modules, contracts.runtimeNetworks, contracts.moduleSites, contracts.moduleNodes, err = c.buildModules(spec, resolved, contracts.providerSites, contracts.providerNodes); err != nil {
		return contracts, err
	}
	if contracts.resourceDemand, err = aggregateModuleResourceDemand(contracts.modules); err != nil {
		return contracts, err
	}
	if !spec.legacyComputeTier {
		if err := applyModuleResourceAdmission(contracts.modules, contracts.resourceDemand, spec.nodes); err != nil {
			return contracts, err
		}
	}
	if contracts.workloads, err = c.buildWorkloads(spec, resolved, contracts.modules); err != nil {
		return contracts, err
	}
	if contracts.applicationLifecycles, err = c.buildApplicationLifecycles(contracts.workloads); err != nil {
		return contracts, err
	}
	contracts.evidence = append(contracts.evidence, collectModuleEvidence(c.catalog, sortedStringMapKeys(contracts.moduleSites))...)
	return contracts, nil
}

type planDeployment struct {
	install     map[string]any
	generation  map[string]any
	artifacts   []any
	source      map[string]any
	system      map[string]any
	storage     map[string]any
	network     map[string]any
	routeHealth []any
	gates       map[string]any
	placement   []any
	identity    map[string]any
}

func (c *Compiler) buildPlanDeployment(profile *profileView, spec *specView, resolved *resolution, contracts planContracts, hashes planHashes, sourceIntentHash string) (planDeployment, error) {
	var deployment planDeployment
	var err error
	if deployment.install, err = c.buildInstall(spec, resolved); err != nil {
		return deployment, err
	}
	if deployment.generation, deployment.artifacts, err = c.buildGeneration(profile, spec, hashes.definition, contracts.modules); err != nil {
		return deployment, err
	}
	if deployment.source, err = buildSource(spec, sourceIntentHash, hashes.spec, hashes.inventory, hashes.definition); err != nil {
		return deployment, err
	}
	if deployment.system, err = buildSystem(spec); err != nil {
		return deployment, err
	}
	// Materialize the exact CUE defaults before deriving an external-host
	// requirements hash. The hash must be reproducible from the persisted plan,
	// not from an earlier partially defaulted intent representation.
	if deployment.system, err = c.options.ContractValidator.normalizeResolvedSystem(deployment.system); err != nil {
		return deployment, fmt.Errorf("normalize resolved system for external host admission: %w", err)
	}
	if deployment.storage, err = cloneObject(spec.storage, true); err != nil {
		return deployment, err
	}
	if deployment.network, deployment.routeHealth, err = buildNetwork(profile, spec, resolved, contracts.modules, contracts.providerSites, c.catalog); err != nil {
		return deployment, err
	}
	nodeSites := make(map[string]string, len(spec.nodeByID))
	for nodeRef, node := range spec.nodeByID {
		nodeSites[nodeRef] = node.siteRef
	}
	if deployment.gates, err = buildGates(profile, resolved, c.catalog, contracts.providerSites, contracts.providerNodes, contracts.moduleSites, contracts.moduleNodes, nodeSites, deployment.artifacts, deployment.routeHealth); err != nil {
		return deployment, err
	}
	if deployment.placement, err = buildPlacement(contracts.workloads); err != nil {
		return deployment, err
	}
	deployment.identity, err = buildIdentity(profile, spec)
	return deployment, err
}

type planTopology struct {
	sites         []any
	nodes         []any
	controlPlane  map[string]any
	availability  map[string]any
	failurePolicy map[string]any
	data          map[string]any
}

func (c *Compiler) buildPlanTopology(profile *profileView, spec *specView, resolved *resolution) (planTopology, error) {
	var topology planTopology
	var err error
	if topology.sites, err = cloneSites(spec.sites); err != nil {
		return topology, err
	}
	if topology.nodes, err = cloneNodes(spec.nodes); err != nil {
		return topology, err
	}
	if topology.controlPlane, err = cloneObject(spec.controlPlane, true); err != nil {
		return topology, err
	}
	if topology.availability, err = buildResolvedAvailability(profile, spec); err != nil {
		return topology, err
	}
	if topology.failurePolicy, err = cloneObject(spec.partitionPolicy, true); err != nil {
		return topology, err
	}
	topology.data, err = c.buildData(profile, spec, resolved)
	return topology, err
}

func (c *Compiler) buildCapabilities(spec *specView, resolved *resolution) ([]any, []string, error) {
	result := make([]any, 0, len(resolved.capabilityIDs))
	var evidence []string
	for _, id := range resolved.capabilityIDs {
		contract := c.catalog.capabilities[id]
		supported, err := stringListField(contract, "catalog.capabilities."+id, "supportedSiteKinds", true)
		if err != nil {
			return nil, nil, err
		}
		eligible := false
		for kind := range spec.siteKinds {
			if contains(supported, kind) {
				eligible = true
				break
			}
		}
		if !eligible {
			return nil, nil, fail(ErrUnrealizedCapability, "capabilities."+id, "capability contract does not support any selected site kind")
		}
		contractHash, err := canonicalHash(contract, true)
		if err != nil {
			return nil, nil, err
		}
		entry := map[string]any{"id": id, "providerRef": resolved.providerByCap[id], "contractHash": contractHash}
		if tlsProfile, exists, err := optionalObjectField(contract, "catalog.capabilities."+id, "tlsProfile"); err != nil {
			return nil, nil, err
		} else if exists {
			entry["tlsProfile"], err = cloneObject(tlsProfile, true)
			if err != nil {
				return nil, nil, err
			}
		}
		if settings := resolved.settingsByCap[id]; len(settings) > 0 {
			clean, err := cloneObject(settings, true)
			if err != nil {
				return nil, nil, err
			}
			delete(clean, "providerRef")
			if len(clean) > 0 {
				entry["settings"] = clean
			}
		}
		if refs := resolved.secretRefsByCap[id]; len(refs) > 0 {
			entry["secretRefs"] = refs
		}
		result = append(result, entry)
		contractEvidence, err := stringListField(contract, "catalog.capabilities."+id, "evidence", false)
		if err != nil {
			return nil, nil, err
		}
		evidence = append(evidence, contractEvidence...)
	}
	return result, evidence, nil
}

func cloneSites(sites []siteView) ([]any, error) {
	result := make([]any, 0, len(sites))
	for _, site := range sites {
		clone, err := cloneObject(site.object, true)
		if err != nil {
			return nil, err
		}
		result = append(result, clone)
	}
	return result, nil
}

func cloneNodes(nodes []nodeView) ([]any, error) {
	result := make([]any, 0, len(nodes))
	for _, node := range nodes {
		clone, err := cloneObject(node.object, true)
		if err != nil {
			return nil, err
		}
		clone["enabled"] = node.enabled
		if roles, ok := clone["roles"].([]any); ok {
			var strings []string
			for _, role := range roles {
				strings = append(strings, fmt.Sprint(role))
			}
			clone["roles"] = stringSliceAny(sortStringsUnique(strings))
		}
		result = append(result, clone)
	}
	return result, nil
}

func stringSliceAny(values []string) []any {
	result := make([]any, len(values))
	for i := range values {
		result[i] = values[i]
	}
	return result
}
