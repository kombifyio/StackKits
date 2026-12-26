package resolvedplan

import (
	"fmt"
)

func (c *Compiler) buildPlan(profile *profileView, spec *specView, resolved *resolution, sourceIntentHash string) (ResolvedPlan, error) {
	hashes, err := buildPlanHashes(spec)
	if err != nil {
		return nil, err
	}
	contracts, err := c.buildPlanContracts(spec, resolved)
	if err != nil {
		return nil, err
	}
	deployment, err := c.buildPlanDeployment(profile, spec, resolved, contracts, hashes, sourceIntentHash)
	if err != nil {
		return nil, err
	}
	if err := c.attachProviderOwnerGateRefs(contracts.providers, deployment.gates); err != nil {
		return nil, err
	}
	topology, err := c.buildPlanTopology(profile, spec, resolved)
	if err != nil {
		return nil, err
	}
	if err := applyDataCapacityAdmission(
		contracts.modules, contracts.workloads, topology.data, deployment.storage, deployment.system, spec.nodes,
	); err != nil {
		return nil, err
	}
	if err := applyStorageFilesystemAdmission(contracts.modules, deployment.storage, deployment.system, spec.nodes); err != nil {
		return nil, err
	}
	if err := applyAcceleratorAdmission(contracts.modules, spec.nodes); err != nil {
		return nil, err
	}
	if err := applySandboxRuntimeAdmission(contracts.modules, spec.nodes); err != nil {
		return nil, err
	}
	if err := applyHostKernelCapabilityAdmission(contracts.modules, spec.nodes); err != nil {
		return nil, err
	}
	privilegedInterfaceApprovals, err := c.resolvePrivilegedInterfaceApprovals(contracts.modules, deployment.gates)
	if err != nil {
		return nil, err
	}
	planEvidence := append(append([]string(nil), profile.evidence...), contracts.evidence...)
	planEvidence = sortStringsUnique(append(planEvidence, availabilityEvidence(profile, spec)...))
	outputRoot, err := stringField(deployment.generation, "generation", "outputRoot")
	if err != nil {
		return nil, err
	}
	resolvedBridge, err := buildResolvedBridgePlan(spec, contracts.modules, contracts.providers, topology, c.catalog.modules)
	if err != nil {
		return nil, err
	}
	resolvedKit := map[string]any{"slug": profile.slug, "version": profile.version, "definitionHash": hashes.definition}
	identityTrust, err := buildResolvedIdentityTrust(profile.identityTrust, spec, contracts)
	if err != nil {
		return nil, err
	}
	backupPolicy, err := cloneObject(spec.backupPolicy, true)
	if err != nil {
		return nil, err
	}
	if err := validateRecoveryObjectives(topology.data, backupPolicy, contracts.workloads); err != nil {
		return nil, err
	}
	driftPolicy, err := cloneObject(spec.driftPolicy, true)
	if err != nil {
		return nil, err
	}
	notifications, err := buildNotificationProjection(spec.notifications)
	if err != nil {
		return nil, err
	}
	brandProjection, err := buildBrandProjection(spec.originalSpec)
	if err != nil {
		return nil, err
	}
	localReachability, homeLANDiscovery, err := buildHomeNetworkProjections(spec, deployment.network, topology.sites)
	if err != nil {
		return nil, err
	}
	externalHostBindings, hostConformanceReceipts, err := buildExternalHostProjection(spec, hashes.spec, hashes.inventory, deployment.system)
	if err != nil {
		return nil, err
	}
	homeAccessRequirements, externalHomeAccessBindings, err := buildHomeAccessProjection(
		spec, hashes.spec, topology.sites, topology.nodes, contracts.capabilities, contracts.modules,
	)
	if err != nil {
		return nil, err
	}
	backupTargetRequirements, externalBackupTargetBindings, err := buildBackupTargetProjection(
		spec, hashes.spec, topology.sites, topology.nodes, contracts.capabilities, contracts.modules,
	)
	if err != nil {
		return nil, err
	}
	homeBackupTargetRequirements, externalHomeBackupTargetBindings, err := buildHomeBackupTargetProjection(
		spec, hashes.spec, topology.sites, topology.nodes, contracts.capabilities, contracts.modules,
	)
	if err != nil {
		return nil, err
	}
	federationLinkRequirements, externalFederationLinkBindings, err := buildFederationLinkProjection(
		spec, hashes.spec, topology.sites, topology.nodes, contracts.capabilities, contracts.modules, resolvedBridge,
	)
	if err != nil {
		return nil, err
	}
	if err := validateWorkloadCompanionPlacement(contracts.workloads, contracts.modules); err != nil {
		return nil, err
	}
	if err := bindResolvedModulePlanInputs(contracts.modules, modulePlanInputSource{
		stackID: spec.stackID, kit: resolvedKit, sites: topology.sites,
		controlPlane: topology.controlPlane, bridge: resolvedBridge,
		identity: deployment.identity, identityTrust: identityTrust, data: topology.data, failurePolicy: topology.failurePolicy,
		backupPolicy: backupPolicy, driftPolicy: driftPolicy, observability: spec.observability,
		localReachability: localReachability, homeLANDiscovery: homeLANDiscovery,
		homeAccessRequirements: homeAccessRequirements, externalHomeAccessBindings: externalHomeAccessBindings,
		backupTargetRequirements: backupTargetRequirements, externalBackupTargetBindings: externalBackupTargetBindings,
		homeBackupTargetRequirements: homeBackupTargetRequirements, externalHomeBackupTargetBindings: externalHomeBackupTargetBindings,
		federationLinkRequirements: federationLinkRequirements, externalFederationLinkBindings: externalFederationLinkBindings,
		availability: topology.availability,
		nodes:        topology.nodes, capabilities: contracts.capabilities, providers: contracts.providers,
		install: deployment.install, system: deployment.system, storage: deployment.storage, network: deployment.network, gates: deployment.gates,
	}); err != nil {
		return nil, err
	}
	if err := bindResolvedModuleRenderInputs(contracts.modules, moduleRenderInputSource{
		backupPolicy:  backupPolicy,
		stackID:       spec.stackID,
		kit:           resolvedKit,
		sites:         topology.sites,
		controlPlane:  topology.controlPlane,
		identity:      deployment.identity,
		identityTrust: identityTrust,
		data:          topology.data,
		failurePolicy: topology.failurePolicy,
		network:       deployment.network,
		gates:         deployment.gates,
		install:       deployment.install,
		system:        deployment.system,
		storage:       deployment.storage,
		nodes:         topology.nodes,
		workloads:     contracts.workloads,
		lifecycles:    contracts.applicationLifecycles,
		modules:       contracts.modules,
		dataProfile:   spec.originalSpec["dataProfile"],
	}); err != nil {
		return nil, err
	}
	executionReadiness, err := buildExecutionReadiness(contracts.providers, contracts.modules, deployment.artifacts, planEvidence, c.options.RendererID, outputRoot, deployment.routeHealth, resolvedBridge)
	if err != nil {
		return nil, err
	}

	plan := ResolvedPlan{
		"apiVersion":                       "stackkit.resolved-plan/v1",
		"kind":                             "ResolvedPlan",
		"stackId":                          spec.stackID,
		"kit":                              resolvedKit,
		"compilerVersion":                  c.options.CompilerVersion,
		"sourceIntentHash":                 sourceIntentHash,
		"specHash":                         hashes.spec,
		"inventoryHash":                    hashes.inventory,
		"install":                          deployment.install,
		"compatibility":                    c.buildCompatibility(spec.apiVersion),
		"generation":                       deployment.generation,
		"source":                           deployment.source,
		"sites":                            topology.sites,
		"nodes":                            topology.nodes,
		"externalHostBindings":             externalHostBindings,
		"hostConformanceReceipts":          hostConformanceReceipts,
		"homeAccessRequirements":           homeAccessRequirements,
		"externalHomeAccessBindings":       externalHomeAccessBindings,
		"backupTargetRequirements":         backupTargetRequirements,
		"externalBackupTargetBindings":     externalBackupTargetBindings,
		"homeBackupTargetRequirements":     homeBackupTargetRequirements,
		"externalHomeBackupTargetBindings": externalHomeBackupTargetBindings,
		"federationLinkRequirements":       federationLinkRequirements,
		"externalFederationLinkBindings":   externalFederationLinkBindings,
		"controlPlane":                     topology.controlPlane,
		"capabilities":                     contracts.capabilities,
		"providers":                        contracts.providers,
		"workloads":                        contracts.workloads,
		"applicationLifecycles":            contracts.applicationLifecycles,
		"modules":                          contracts.modules,
		"resourceDemand":                   contracts.resourceDemand,
		"runtimeNetworks":                  contracts.runtimeNetworks,
		"privilegedInterfaceApprovals":     privilegedInterfaceApprovals,
		"placement":                        deployment.placement,
		"availability":                     topology.availability,
		"identity":                         deployment.identity,
		"identityTrust":                    identityTrust,
		"data":                             topology.data,
		"failurePolicy":                    topology.failurePolicy,
		"backupPolicy":                     backupPolicy,
		"driftPolicy":                      driftPolicy,
		"system":                           deployment.system,
		"storage":                          deployment.storage,
		"network":                          deployment.network,
		"homeLANDiscovery":                 homeLANDiscovery,
		"gates":                            deployment.gates,
		"executionReadiness":               executionReadiness,
		"evidence":                         planEvidence,
	}
	if spec.observability != nil {
		plan["observability"] = spec.observability
	}
	if notifications != nil {
		plan["notifications"] = notifications
	}
	// Derived, non-authoritative render input; omitted while the stack has no
	// Stack Identity, so plans without one keep their exact hash.
	if brandProjection != nil {
		plan["brandProjection"] = brandProjection
	}
	// Preserve the canonical profile record without adding defaults to older
	// Standard specs. These fields participate in the resolved plan hash.
	for _, key := range []string{"dataProfile", "edition", "loc", "offlineBundle"} {
		if value, exists := spec.originalSpec[key]; exists {
			plan[key] = value
		}
	}
	if placement, _ := spec.originalSpec["placement"].(map[string]any); placement["mode"] == "local-only" {
		plan["homeOnly"] = true
	}
	return c.finalizePlan(plan, spec, resolved, resolvedBridge)
}

func (c *Compiler) finalizePlan(plan ResolvedPlan, spec *specView, resolved *resolution, resolvedBridge map[string]any) (ResolvedPlan, error) {
	if spec.fleetRef != "" {
		plan["fleetRef"] = spec.fleetRef
	}
	if len(resolved.addonSelection) > 0 {
		plan["addons"] = resolved.addonSelection
	}
	if spec.access != nil {
		access, err := cloneObject(spec.access, true)
		if err != nil {
			return nil, err
		}
		plan["access"] = access
	}
	if resolvedBridge != nil {
		plan["bridge"] = resolvedBridge
	}
	semanticAuthority, err := deriveSemanticPlanAuthority(plan, c.catalog, c.options.PlanAuthority)
	if err != nil {
		return nil, fmt.Errorf("derive semantic plan authority: %w", err)
	}
	plan["authority"] = serializedPlanAuthority(semanticAuthority)
	planHash, err := canonicalHash(plan, true)
	if err != nil {
		return nil, fmt.Errorf("plan hash: %w", err)
	}
	plan["planHash"] = planHash
	return plan, nil
}

func buildResolvedBridgePlan(spec *specView, modules, providers []any, topology planTopology, catalogModules ...map[string]map[string]any) (map[string]any, error) {
	if spec.bridge == nil {
		return nil, nil
	}
	selectedSiteRefs := make([]string, 0, len(spec.sites))
	for _, site := range spec.sites {
		selectedSiteRefs = append(selectedSiteRefs, site.id)
	}
	return resolveBridgePlan(
		spec.bridge,
		modules,
		selectedSiteRefs,
		spec.authoritySiteRef,
		resolvedNodeSiteIndex(spec.nodes),
		topology.data,
		spec.access,
		providers,
		catalogModules...,
	)
}

func serializedPlanAuthority(authority PlanAuthority) map[string]any {
	result := map[string]any{
		"class": authority.Class, "document": authority.Document,
		"graduationEligible": authority.GraduationEligible, "issuer": authority.Issuer,
		"catalogHash": authority.CatalogHash,
	}
	if authority.AuthorityFingerprint != "" {
		result["authorityFingerprint"] = authority.AuthorityFingerprint
	}
	return result
}

type planHashes struct {
	definition string
	spec       string
	inventory  string
}

func buildPlanHashes(spec *specView) (planHashes, error) {
	var hashes planHashes
	var err error
	if hashes.definition, err = canonicalHash(spec.originalDefinition, true); err != nil {
		return hashes, fmt.Errorf("definition hash: %w", err)
	}
	if hashes.spec, err = canonicalHash(spec.originalSpec, true); err != nil {
		return hashes, fmt.Errorf("spec hash: %w", err)
	}
	if hashes.inventory, err = canonicalInventoryHash(spec.originalInventory); err != nil {
		return hashes, fmt.Errorf("inventory hash: %w", err)
	}
	return hashes, nil
}
