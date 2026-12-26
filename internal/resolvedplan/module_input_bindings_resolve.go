package resolvedplan

import (
	"fmt"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

func bindResolvedModuleRenderInputs(modules []any, source moduleRenderInputSource) error {
	for moduleIndex, rawModule := range modules {
		module, err := asObject(rawModule, fmt.Sprintf("modules[%d]", moduleIndex))
		if err != nil {
			return err
		}
		moduleID, err := stringField(module, fmt.Sprintf("modules[%d]", moduleIndex), "id")
		if err != nil {
			return err
		}
		units, err := objectListField(module, "modules."+moduleID, "renderUnits")
		if err != nil {
			return err
		}
		for unitIndex, unit := range units {
			unitPath := fmt.Sprintf("modules.%s.renderUnits[%d]", moduleID, unitIndex)
			bindings, err := moduleRenderInputBindings(unit, unitPath)
			if err != nil {
				return err
			}
			target := moduleRenderInputTarget{}
			for _, binding := range bindings {
				if binding.sourceRef != moduleInputSourceLocalKopiaBackup {
					continue
				}
				target, err = localKopiaRenderInputTarget(unit, unitPath)
				if err != nil {
					return err
				}
				break
			}
			values, err := objectField(unit, unitPath, "values")
			if err != nil {
				return err
			}
			for _, binding := range bindings {
				if _, exists := values[binding.targetRef]; exists {
					return fail(ErrContractConflict, unitPath+".values."+binding.targetRef, "compiler-bound public input was already populated")
				}
				value, available, err := source.resolve(binding, moduleID, target)
				if err != nil {
					// The cause stays reachable (errors.Is), e.g. the joined
					// Cloud core's route refusal from bindDeliveryRouteCore.
					return &CompileError{Code: ErrContractConflict, Path: unitPath + ".inputBindings." + binding.targetRef, Message: err.Error(), cause: err}
				}
				if !available {
					if binding.required {
						return fail(ErrUnrealizedModule, unitPath+".inputBindings."+binding.targetRef, "required resolved-plan source %q is unavailable", binding.sourceRef)
					}
					value = binding.defaultValue
				}
				normalized, err := normalizeJSON(value, false, unitPath+".values."+binding.targetRef)
				if err != nil {
					return err
				}
				values[binding.targetRef] = normalized
			}
			unit["inputBindings"] = moduleRenderInputBindingsAny(bindings)
			unit["values"] = values
		}
	}
	return nil
}

func (source moduleRenderInputSource) resolve(binding moduleRenderInputBinding, moduleID string, target moduleRenderInputTarget) (any, bool, error) {
	switch binding.sourceRef {
	case moduleInputSourceDeviceEnrollment:
		if source.identity == nil {
			return nil, false, nil
		}
		value, exists := source.identity["deviceEnrollment"]
		if !exists || value == nil {
			return nil, false, nil
		}
		projected, err := projectPublicDeviceEnrollment(value, "resolvedPlan.identity.deviceEnrollment")
		return projected, err == nil, err
	case moduleInputSourceHomeAuthority:
		if source.identityTrust == nil || source.kit == nil || source.sites == nil || source.stackID == "" {
			return nil, false, nil
		}
		projected, err := projectPublicHomeDeviceAuthority(
			source.identityTrust, source.kit, source.sites, source.stackID,
			"resolvedPlan.identityTrust.homeDeviceAuthority", false,
		)
		return projected, err == nil, err
	case moduleInputSourceBasementVerify:
		if source.identityTrust == nil || source.kit == nil || source.sites == nil || source.stackID == "" {
			return nil, false, nil
		}
		projected, err := projectPublicBasementIdentityVerification(
			source.identityTrust, source.kit, source.sites, source.stackID,
			"resolvedPlan.identityTrust.basementVerification", false,
		)
		return projected, err == nil, err
	case moduleInputSourceCloudAuthority:
		if source.identityTrust == nil || source.kit == nil || source.sites == nil || source.stackID == "" {
			return nil, false, nil
		}
		projected, err := projectPublicCloudIdentityAuthority(
			source.identityTrust, source.kit, source.sites, source.stackID,
			"resolvedPlan.identityTrust.cloudAuthority", false,
		)
		return projected, err == nil, err
	case moduleInputSourceModernHome:
		if source.identityTrust == nil || source.failurePolicy == nil || source.kit == nil || source.sites == nil || source.stackID == "" {
			return nil, false, nil
		}
		projected, err := projectPublicModernHomeIdentityAuthority(
			source.identityTrust, source.failurePolicy, source.kit, source.sites, source.stackID,
			"resolvedPlan.identityTrust.modernHomeAuthority", false,
		)
		return projected, err == nil, err
	case moduleInputSourceModernCloud:
		if source.identityTrust == nil || source.failurePolicy == nil || source.kit == nil || source.sites == nil || source.stackID == "" {
			return nil, false, nil
		}
		projected, err := projectPublicModernCloudIdentityVerification(
			source.identityTrust, source.failurePolicy, source.kit, source.sites, source.stackID,
			"resolvedPlan.identityTrust.modernCloudVerification", false,
		)
		return projected, err == nil, err
	case moduleInputSourceHomeAccess:
		if source.network == nil || source.sites == nil || source.stackID == "" {
			return nil, false, nil
		}
		projected, err := projectPublicHomeAccessEnforcement(
			source.stackID, source.network, source.sites, "resolvedPlan.access.homeEnforcement",
		)
		return projected, err == nil, err
	case moduleInputSourceLocalAutonomy:
		if source.stackID == "" || source.kit == nil || source.sites == nil || source.controlPlane == nil ||
			source.identity == nil || source.data == nil || source.failurePolicy == nil {
			return nil, false, nil
		}
		projected, err := projectPublicLocalAutonomyPolicy(
			source.stackID, source.kit, source.sites, source.controlPlane, source.identity, source.data, source.failurePolicy,
			"resolvedPlan.localAutonomy.policy",
		)
		return projected, err == nil, err
	case moduleInputSourceNetworkRoutes:
		if source.network == nil {
			return nil, false, nil
		}
		if _, exists := source.network["routes"]; !exists {
			return nil, false, nil
		}
		projected, err := projectPublicRouteListFromNetwork(source.network, source.gates, "resolvedPlan.network", true, true)
		if err != nil {
			return nil, false, err
		}
		// Core ACLs consume the route list, while application renderers consume
		// one module route. Both must carry the same selected routing owner;
		// otherwise deny-default TinyAuth drops every application host.
		for _, raw := range projected {
			route, ok := raw.(map[string]any)
			if !ok {
				return nil, false, fmt.Errorf("resolved route projection is not an object")
			}
			if err := bindDeliveryRouteCore(route, source.workloads); err != nil {
				return nil, false, err
			}
		}
		return projected, true, nil
	case moduleInputSourceNetworkModuleRoute:
		if source.network == nil {
			return nil, false, nil
		}
		if _, exists := source.network["routes"]; !exists {
			return nil, false, nil
		}
		// A platform module that no workload selects
		// binds only the routes its spec names by exact moduleRef.
		serviceRef, selected, err := selectedWorkloadServiceForModule(source.workloads, moduleID)
		if err != nil {
			return nil, false, err
		}
		projected, err := projectPublicRouteListFromNetwork(source.network, source.gates, "resolvedPlan.network", true, true)
		if err != nil {
			return nil, false, err
		}
		matches := make([]map[string]any, 0, 3)
		for _, raw := range projected {
			route, ok := raw.(map[string]any)
			if !ok {
				return nil, false, fmt.Errorf("resolved route projection is not an object")
			}
			if route["moduleRef"] == moduleID && (!selected || route["serviceRef"] == serviceRef) {
				matches = append(matches, route)
			}
		}
		if len(matches) == 0 {
			return nil, false, nil
		}
		priority := map[string]int{"local": 1, "remote-private": 2, "public": 3}
		bestPriority := 0
		best := make([]map[string]any, 0, 1)
		for _, route := range matches {
			exposure, _ := route["exposure"].(string)
			value := priority[exposure]
			if value > bestPriority {
				bestPriority, best = value, []map[string]any{route}
			} else if value == bestPriority {
				best = append(best, route)
			}
		}
		if bestPriority == 0 || len(best) != 1 {
			return nil, false, fmt.Errorf("module %q has %d equally preferred resolved delivery routes", moduleID, len(best))
		}
		if err := bindDeliveryRouteCore(best[0], source.workloads); err != nil {
			return nil, false, err
		}
		return best[0], true, nil
	case moduleInputSourceCloudHostNetwork:
		if source.network == nil || source.kit == nil {
			return nil, false, nil
		}
		projected, err := projectPublicCloudHostSecurityNetwork(source.network, source.kit, "resolvedPlan.network.cloudHostSecurity", false)
		return projected, err == nil, err
	case moduleInputSourceHostBootstrap:
		if source.install == nil || source.system == nil {
			return nil, false, nil
		}
		projected, err := projectPublicHostBootstrapRuntime(
			map[string]any{"install": source.install, "system": source.system},
			"resolvedPlan.host.bootstrapRuntime", false,
		)
		return projected, err == nil, err
	case moduleInputSourceStorageHostRoots:
		if source.storage == nil {
			return nil, false, nil
		}
		projected, err := projectPublicHostStorageRoots(source.storage, "resolvedPlan.storage.hostRoots", false)
		return projected, err == nil, err
	case moduleInputSourceStorageBackup:
		if source.storage == nil {
			return nil, false, nil
		}
		projected, err := projectPublicLocalBackupRoot(source.storage, "resolvedPlan.storage.backupRoot", false)
		return projected, err == nil, err
	case moduleInputSourceLocalKopiaBackup:
		if len(target.siteRefs) == 0 || len(target.nodeRefs) == 0 {
			return nil, false, fmt.Errorf("local Kopia backup source requires one exact node-local render target")
		}
		if _, err := localbackuppolicy.GovernedSourceForCoreModule(moduleID); err != nil {
			return nil, false, fmt.Errorf("local Kopia backup source is not owned by a supported Basement core profile: %w", err)
		}
		return localKopiaBackupSourceProjection(source.nodes, source.workloads, source.modules, target.siteRefs, target.nodeRefs, moduleID, source.data, source.lifecycles, source.backupPolicy, source.optionalComponentRuns)
	case moduleInputSourceWorkloadCompanions:
		if source.workloads == nil || source.modules == nil {
			return nil, false, nil
		}
		companions, err := workloadCompanionsForModule(source.workloads, source.modules, moduleID)
		return companions, err == nil, err
	case moduleInputSourceComputeProfile:
		return selectedModuleComputeProfileInput(source.modules, moduleID)
	default:
		return nil, false, fmt.Errorf("unsupported resolved-plan input source %q", binding.sourceRef)
	}
}

func selectedWorkloadServiceForModule(workloads []any, moduleID string) (string, bool, error) {
	for index, raw := range workloads {
		workload, err := asObject(raw, fmt.Sprintf("workloads[%d]", index))
		if err != nil {
			return "", false, err
		}
		alternative, err := objectField(workload, fmt.Sprintf("workloads[%d]", index), "alternative")
		if err != nil {
			return "", false, err
		}
		ref, err := stringField(alternative, fmt.Sprintf("workloads[%d].alternative", index), "moduleRef")
		if err != nil {
			return "", false, err
		}
		if ref != moduleID {
			continue
		}
		route, err := objectField(alternative, fmt.Sprintf("workloads[%d].alternative", index), "route")
		if err != nil {
			return "", false, err
		}
		serviceRef, err := stringField(route, fmt.Sprintf("workloads[%d].alternative.route", index), "serviceRef")
		if err != nil {
			return "", false, err
		}
		return serviceRef, true, nil
	}
	return "", false, nil
}
