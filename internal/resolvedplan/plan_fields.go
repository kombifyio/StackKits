package resolvedplan

import "fmt"

func (c *Compiler) buildInstall(spec *specView, resolved *resolution) (map[string]any, error) {
	install, err := cloneObject(spec.install, true)
	if err != nil {
		return nil, err
	}
	bootstrap, err := resolveInstallBootstrapLevel(install)
	if err != nil {
		return nil, err
	}
	install["bootstrapLevel"] = bootstrap.level
	install["bootstrapLevelSource"] = bootstrap.source
	platform, err := objectField(install, "spec.install", "platform")
	if err != nil {
		return nil, err
	}
	management, err := stringField(platform, "spec.install.platform", "management")
	if err != nil {
		return nil, err
	}
	if management == "selected-provider" {
		if providerRef, exists, err := optionalStringField(platform, "spec.install.platform", "providerRef"); err != nil {
			return nil, err
		} else if exists {
			if !contains(resolved.providerIDs, providerRef) {
				return nil, fail(ErrUnrealizedCapability, "spec.install.platform.providerRef", "selected-provider management references provider %q, which is not selected by this resolution", providerRef)
			}
		} else {
			provider, exists := resolved.providerByCap["runtime-paas"]
			if !exists {
				return nil, fail(ErrUnrealizedCapability, "spec.install.platform.providerRef", "selected-provider management requires an explicit providerRef or resolved runtime-paas capability")
			}
			platform["providerRef"] = provider
		}
	}
	if spec.legacyComputeTier {
		computeTier, err := computeTierFromInstall(install)
		if err != nil {
			return nil, err
		}
		if _, err := loadKitComputeTierGraph(spec.originalDefinition, computeTier); err != nil {
			return nil, err
		}
		// This is the compatibility adapter's sole materialization point. A
		// native v2alpha2 plan has no global computeTier field.
		install["computeTier"] = computeTier
	} else {
		delete(install, "computeTier")
	}
	return install, nil
}

func (c *Compiler) buildGeneration(profile *profileView, spec *specView, definitionHash string, modules []any) (map[string]any, []any, error) {
	strategy, err := stringField(spec.generation, "spec.generation", "strategy")
	if err != nil {
		return nil, nil, err
	}
	target, err := stringField(spec.generation, "spec.generation", "target")
	if err != nil {
		return nil, nil, err
	}
	outputRoot, err := stringField(spec.generation, "spec.generation", "outputRoot")
	if err != nil {
		return nil, nil, err
	}
	contractVersion, err := stringField(profile.generation, "definition.generation", "contractVersion")
	if err != nil {
		return nil, nil, err
	}
	artifacts, err := deriveGenerationArtifacts(c.catalog.planArtifacts, modules, target, outputRoot)
	if err != nil {
		return nil, nil, err
	}
	return map[string]any{
		"contractVersion": contractVersion, "strategy": strategy, "target": target,
		"outputRoot": outputRoot, "profileContractHash": definitionHash,
		"renderer":  map[string]any{"id": c.options.RendererID, "version": c.options.RendererVersion},
		"artifacts": artifacts, "rawSpecFallback": false,
	}, artifacts, nil
}

func (c *Compiler) buildCompatibility(specAPIVersion string) map[string]any {
	result := map[string]any{
		"minCLI": c.options.MinimumCLIVersion, "minRuntime": c.options.MinimumRuntimeVersion,
		"minGenerator":   c.options.MinimumGeneratorVersion,
		"specAPIVersion": specAPIVersion, "planAPIVersion": "stackkit.resolved-plan/v1",
	}
	if specAPIVersion == architectureAPIVersionV2Alpha1 {
		result["legacyComputeTierAdapter"] = map[string]any{
			"id": "stackkits-legacy-compute-tier-v1", "source": "install.computeTier", "target": "modules.computeProfile",
		}
	}
	return result
}

func buildSource(spec *specView, sourceIntentHash, specHash, inventoryHash, definitionHash string) (map[string]any, error) {
	inventoryDocument, err := canonicalInventoryDocument(spec.originalInventory)
	if err != nil {
		return nil, err
	}
	source, err := cloneObject(spec.source, true)
	if err != nil {
		return nil, err
	}
	kind, err := stringField(source, "spec.source", "kind")
	if err != nil {
		return nil, err
	}
	resolved := map[string]any{
		"kind":              kind,
		"intent":            map[string]any{"apiVersion": spec.apiVersion, "hash": sourceIntentHash},
		"normalizedSpec":    map[string]any{"apiVersion": spec.apiVersion, "hash": specHash},
		"inventory":         map[string]any{"apiVersion": "stackkit.inventory/v1", "hash": inventoryHash, "document": inventoryDocument},
		"kitDefinitionHash": definitionHash,
	}
	if ref, exists, err := optionalStringField(source, "spec.source", "ref"); err != nil {
		return nil, err
	} else if exists {
		resolved["ref"] = ref
	}
	if migration, exists, err := optionalObjectField(source, "spec.source", "migration"); err != nil {
		return nil, err
	} else if exists {
		clone, err := cloneObject(migration, true)
		if err != nil {
			return nil, err
		}
		resolved["migration"] = clone
	}
	return resolved, nil
}

func buildSystem(spec *specView) (map[string]any, error) {
	host, err := cloneObject(spec.system, true)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"host": host}
	if spec.container != nil {
		container, err := cloneObject(spec.container, true)
		if err != nil {
			return nil, err
		}
		result["container"] = container
	}
	return result, nil
}

func buildNetworkCore(profile *profileView, spec *specView, resolved *resolution, modules []any, providerSites map[string][]string, catalog *indexedCatalog) (map[string]any, []any, []any, []any, error) {
	configuration, err := cloneObject(spec.network, true)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	serviceEndpoints, err := indexResolvedServiceEndpoints(modules)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("index resolved service endpoints: %w", err)
	}
	if err := bindServiceEndpointHealthContracts(serviceEndpoints, catalog.modules); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("bind service endpoint health contracts: %w", err)
	}
	routes, backendPools, routeHealth, err := buildRoutes(profile, spec, resolved, modules, providerSites, serviceEndpoints, catalog)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return configuration, routes, backendPools, routeHealth, nil
}

func buildNetwork(profile *profileView, spec *specView, resolved *resolution, modules []any, providerSites map[string][]string, catalog *indexedCatalog) (map[string]any, []any, error) {
	configuration, routes, backendPools, routeHealth, err := buildNetworkCore(profile, spec, resolved, modules, providerSites, catalog)
	if err != nil {
		return nil, nil, err
	}
	runtimeListeners, err := buildRuntimeListeners(modules, routes, spec.originalInventory)
	if err != nil {
		return nil, nil, err
	}
	return map[string]any{"configuration": configuration, "routes": routes, "backendPools": backendPools, "runtimeListeners": runtimeListeners}, routeHealth, nil
}

func buildRoutes(profile *profileView, spec *specView, resolved *resolution, modules []any, providerSites map[string][]string, serviceEndpoints resolvedServiceEndpointIndex, catalog *indexedCatalog) ([]any, []any, []any, error) {
	if len(spec.routes) == 0 {
		return []any{}, []any{}, []any{}, nil
	}
	routes := make([]any, 0, len(spec.routes))
	backendPools := make([]any, 0, len(spec.routes))
	routeHealth := make([]any, 0, len(spec.routes))
	for _, routeID := range sortedStringMapKeys(spec.routes) {
		route, backendPool, healthGate, err := buildRoute(profile, spec, resolved, modules, providerSites, serviceEndpoints, catalog, routeID)
		if err != nil {
			return nil, nil, nil, err
		}
		routes = append(routes, route)
		backendPools = append(backendPools, backendPool)
		routeHealth = append(routeHealth, healthGate)
	}
	if err := validateApplicationAudiences(routes); err != nil {
		return nil, nil, nil, err
	}
	// The sign-in site itself is validated by buildIdentity; an invalid one
	// fails there, so only a compiled host takes part in the collision check.
	identitySpec, _ := spec.originalSpec["identity"].(map[string]any)
	signInHost := ""
	if signIn, err := CompileSignInSite(specDomainBase(spec), identitySpec); err == nil && signIn != nil {
		signInHost, _ = signIn["host"].(string)
	}
	if err := validateRouteHostCollisions(routes, signInHost); err != nil {
		return nil, nil, nil, err
	}
	owned, err := specOwnedZones(spec)
	if err != nil {
		return nil, nil, nil, err
	}
	stampSparseOwnedZoneRoutes(owned, routes)
	return routes, backendPools, routeHealth, nil
}
