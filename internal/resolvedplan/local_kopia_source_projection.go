package resolvedplan

import (
	"encoding/json"
	"fmt"
	"net/netip"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// localKopiaRenderInputTarget keeps the logical unit placement available while
// binding the source. The source value is logical-unit scoped; the renderer
// filters its explicit application records again for each node-local instance.
// This is necessary because a node-local unit may materialize one value for
// several instances, while the emitted policy must remain instance-local.
func localKopiaRenderInputTarget(unit map[string]any, path string) (moduleRenderInputTarget, error) {
	siteRefs, err := stringListField(unit, path, "siteRefs", true)
	if err != nil {
		return moduleRenderInputTarget{}, err
	}
	nodeRefs, err := stringListField(unit, path, "nodeRefs", true)
	if err != nil {
		return moduleRenderInputTarget{}, err
	}
	if len(siteRefs) == 0 || len(nodeRefs) == 0 {
		return moduleRenderInputTarget{}, fmt.Errorf("local Kopia backup source requires a non-empty node-local render placement")
	}
	return moduleRenderInputTarget{siteRefs: siteRefs, nodeRefs: nodeRefs}, nil
}

// localKopiaBackupSourceProjection is the compiler-owned public projection of
// all backup-enabled application allocations admitted to a lifecycle owner. Placement and
// volume identity are retained in every record; the renderer later narrows the
// aggregate logical value to its exact node-local instance. Runtime graphs are
// copied from the already-resolved module contracts; they are never inferred
// from generated Compose output.
func localKopiaBackupSourceProjection(nodes, workloads, modules []any, _ []string, _ []string, coreModuleRef string, data map[string]any, lifecycles []any, backupPolicy map[string]any) (map[string]any, bool, error) {
	nodeSites, err := localKopiaNodeSites(nodes)
	if err != nil {
		return nil, false, err
	}
	applications, runtimes, err := localKopiaApplicationProjection(nodeSites, workloads, modules, lifecycles)
	if err != nil {
		return nil, false, err
	}
	source, err := localbackuppolicy.GovernedSourceWithApplicationVolumesAndRuntimesForCoreModule(coreModuleRef, applications, runtimes)
	if err != nil {
		return nil, false, fmt.Errorf("build governed local Kopia source projection: %w", err)
	}
	if selected, present := backupPolicy["marketplaceServices"]; present {
		raw, err := json.Marshal(selected)
		if err != nil {
			return nil, false, err
		}
		var services []localbackuppolicy.MarketplaceService
		if err := json.Unmarshal(raw, &services); err != nil {
			return nil, false, err
		}
		for _, service := range services {
			if nodeSites[service.NodeRef] != service.SiteRef {
				return nil, false, fmt.Errorf("Marketplace store source is outside the resolved node placement")
			}
			selectedMarketplace := false
			for _, graph := range runtimes {
				if graph.WorkloadRef == "marketplace" && graph.SiteRef == service.SiteRef && graph.NodeRef == service.NodeRef {
					selectedMarketplace = true
				}
			}
			if !selectedMarketplace {
				return nil, false, fmt.Errorf("Marketplace store data requires the installed Marketplace on that exact node")
			}
		}
		source, err = source.WithMarketplaceServices(services)
		if err != nil {
			return nil, false, err
		}
	}
	objectives, err := ProjectRecoveryObjectives(data, applications)
	if err != nil {
		return nil, false, fmt.Errorf("project governed recovery objectives: %w", err)
	}
	projection := localbackuppolicy.BackupSourceProjection{Source: source}
	if len(objectives) > 0 {
		projection.RecoveryObjectiveProjection = &localbackuppolicy.RecoveryObjectiveProjection{
			APIVersion: localbackuppolicy.RecoveryObjectiveProjectionAPIVersion,
			Objectives: objectives,
		}
	}
	encoded, err := json.Marshal(projection)
	if err != nil {
		return nil, false, fmt.Errorf("encode governed local Kopia source projection: %w", err)
	}
	var value map[string]any
	if err := json.Unmarshal(encoded, &value); err != nil {
		return nil, false, fmt.Errorf("decode governed local Kopia source projection: %w", err)
	}
	return value, true, nil
}

func localKopiaNodeSites(nodes []any) (map[string]string, error) {
	result := make(map[string]string, len(nodes))
	for index, raw := range nodes {
		path := fmt.Sprintf("resolvedPlan.nodes[%d]", index)
		node, err := asObject(raw, path)
		if err != nil {
			return nil, err
		}
		nodeRef, err := stringField(node, path, "id")
		if err != nil {
			return nil, err
		}
		siteRef, err := stringField(node, path, "siteRef")
		if err != nil {
			return nil, err
		}
		if _, exists := result[nodeRef]; exists {
			return nil, fmt.Errorf("resolved node %q is declared more than once", nodeRef)
		}
		result[nodeRef] = siteRef
	}
	return result, nil
}

func localKopiaApplicationProjection(nodeSites map[string]string, workloads, modules, lifecycles []any) ([]localbackuppolicy.ApplicationVolume, []localbackuppolicy.ApplicationRuntime, error) {
	applications := make([]localbackuppolicy.ApplicationVolume, 0)
	runtimes := make([]localbackuppolicy.ApplicationRuntime, 0)
	moduleByID, err := localKopiaRuntimeModules(modules)
	if err != nil {
		return nil, nil, err
	}
	for index, raw := range workloads {
		path := fmt.Sprintf("resolvedPlan.workloads[%d]", index)
		workload, err := asObject(raw, path)
		if err != nil {
			return nil, nil, err
		}
		kind, err := stringField(workload, path, "kind")
		if err != nil {
			return nil, nil, err
		}
		if kind != "application" {
			continue
		}
		alternative, err := objectField(workload, path, "alternative")
		if err != nil {
			return nil, nil, err
		}
		runtime, exists, err := optionalObjectField(alternative, path+".alternative", "runtime")
		if err != nil {
			return nil, nil, err
		}
		if !exists {
			continue
		}
		moduleRef, err := stringField(alternative, path+".alternative", "moduleRef")
		if err != nil {
			return nil, nil, err
		}
		nativeMarketplace := moduleRef == localbackuppolicy.MarketplaceModuleRef
		adapter, exists, err := optionalObjectField(runtime, path+".alternative.runtime", "adapter")
		if err != nil {
			return nil, nil, err
		}
		if !exists && !nativeMarketplace {
			continue
		}
		adapterRef := ""
		if exists {
			adapterID, err := stringField(adapter, path+".alternative.runtime.adapter", "id")
			if err != nil {
				return nil, nil, err
			}
			if nativeMarketplace {
				return nil, nil, fmt.Errorf("native Marketplace backup cannot acquire a workload adapter")
			}
			adapterRef = adapterID
			if adapterID != "standalone-compose" && adapterID != "coolify" && adapterID != "komodo" && adapterID != "runtipi" && adapterID != "dokploy" {
				continue
			}
		}
		workloadRef, err := stringField(workload, path, "id")
		if err != nil {
			return nil, nil, err
		}
		if nativeMarketplace && workloadRef != "marketplace" {
			return nil, nil, fmt.Errorf("native Marketplace backup names another workload")
		}
		if adapterRef == "coolify" || adapterRef == "komodo" || adapterRef == "dokploy" {
			supported, err := localKopiaApplicationBackupSupported(lifecycles, workloadRef, adapterRef)
			if err != nil {
				return nil, nil, err
			}
			if !supported {
				continue
			}
		}
		// Runtipi source selection reaches its separate native group factory.
		// The catalog's support row stays unchanged; effect admission requires
		// exact retained source/image/helper qualification and signed custody.
		siteRefs, err := stringListField(workload, path, "siteRefs", true)
		if err != nil {
			return nil, nil, err
		}
		nodeRefs, err := stringListField(workload, path, "nodeRefs", true)
		if err != nil {
			return nil, nil, err
		}
		infrastructure, exists, err := optionalObjectField(alternative, path+".alternative", "infrastructure")
		if err != nil {
			return nil, nil, err
		}
		if !exists {
			continue
		}
		selected, err := localKopiaWorkloadBackupAllocations(infrastructure, path+".alternative.infrastructure")
		if err != nil {
			return nil, nil, err
		}
		if len(selected) == 0 {
			continue
		}
		module, exists := moduleByID[moduleRef]
		if !exists {
			return nil, nil, fmt.Errorf("Standalone-Compose workload %q backup selection has no resolved module %q", workloadRef, moduleRef)
		}
		components, err := localKopiaRuntimeComponents(module, "resolvedPlan.modules."+moduleRef)
		if err != nil {
			return nil, nil, err
		}
		activeComponents := make(map[string]struct{}, len(components))
		for _, component := range components {
			activeComponents[component.ComponentRef] = struct{}{}
		}
		for _, nodeRef := range nodeRefs {
			siteRef, exists := nodeSites[nodeRef]
			if !exists {
				return nil, nil, fmt.Errorf("Standalone-Compose workload %q targets unresolved node %q", workloadRef, nodeRef)
			}
			if !contains(siteRefs, siteRef) {
				return nil, nil, fmt.Errorf("Standalone-Compose workload %q node %q is outside its declared Site placement", workloadRef, nodeRef)
			}
			runtimes = append(runtimes, localbackuppolicy.ApplicationRuntime{
				RuntimeAdapterRef: func() string {
					if adapterRef == "coolify" || adapterRef == "komodo" || adapterRef == "runtipi" || adapterRef == "dokploy" {
						return adapterRef
					}
					return ""
				}(),
				WorkloadRef: workloadRef, SiteRef: siteRef, NodeRef: nodeRef,
				ComposeProject: localbackuppolicy.ApplicationComposeProjectName(workloadRef, nodeRef),
				Components:     append([]localbackuppolicy.ApplicationRuntimeComponent(nil), components...),
			})
			for _, allocation := range selected {
				if _, active := activeComponents[allocation.componentRef]; !active {
					continue
				}
				applications = append(applications, localbackuppolicy.ApplicationVolume{
					WorkloadRef: workloadRef, SiteRef: siteRef, NodeRef: nodeRef,
					ComposeProject: localbackuppolicy.ApplicationComposeProjectName(workloadRef, nodeRef),
					ComponentRef:   allocation.componentRef, VolumeRef: allocation.volumeRef,
					LogicalName: localbackuppolicy.ApplicationLogicalVolumeName(workloadRef, allocation.componentRef, allocation.volumeRef),
					VolumeName:  localbackuppolicy.ApplicationVolumeName(workloadRef, nodeRef, allocation.componentRef, allocation.volumeRef),
					Target:      allocation.target, Class: allocation.class, Backup: true,
					DataClasses: append([]string(nil), allocation.dataClasses...), DataBindingRef: allocation.dataBindingRef,
					CacheSubpaths:   append([]string(nil), allocation.cacheSubpaths...),
					BackupDataClass: allocation.backupDataClass,
				})
			}
		}
	}
	return applications, runtimes, nil
}

// The lifecycle delivery is the compiler's canonical projection of the exact
// selected alternative/adapter compatibility row, rebound to catalog authority.
func localKopiaApplicationBackupSupported(lifecycles []any, workloadRef, adapterRef string) (bool, error) {
	matches := 0
	supported := false
	for index, raw := range lifecycles {
		path := fmt.Sprintf("resolvedPlan.applicationLifecycles[%d]", index)
		lifecycle, err := asObject(raw, path)
		if err != nil {
			return false, err
		}
		if lifecycle["workloadRef"] != workloadRef {
			continue
		}
		matches++
		delivery, err := objectField(lifecycle, path, "delivery")
		if err != nil {
			return false, err
		}
		if delivery["adapterRef"] != adapterRef {
			return false, fmt.Errorf("%s.delivery differs from the selected backup adapter", path)
		}
		capabilities, err := objectField(delivery, path+".delivery", "capabilities")
		if err != nil {
			return false, err
		}
		var valid bool
		supported, valid = capabilities["backupRestore"].(bool)
		if !valid {
			return false, fmt.Errorf("%s.delivery.capabilities.backupRestore must be an explicit boolean", path)
		}
	}
	if matches != 1 {
		return false, fmt.Errorf("Coolify backup requires exactly one selected lifecycle delivery for workload %q", workloadRef)
	}
	return supported, nil
}

func localKopiaRuntimeModules(modules []any) (map[string]map[string]any, error) {
	result := make(map[string]map[string]any, len(modules))
	for index, raw := range modules {
		path := fmt.Sprintf("resolvedPlan.modules[%d]", index)
		module, err := asObject(raw, path)
		if err != nil {
			return nil, err
		}
		id, err := stringField(module, path, "id")
		if err != nil {
			return nil, err
		}
		if _, exists := result[id]; exists {
			return nil, fmt.Errorf("resolved module %q is declared more than once", id)
		}
		result[id] = module
	}
	return result, nil
}

func localKopiaRuntimeComponents(module map[string]any, path string) ([]localbackuppolicy.ApplicationRuntimeComponent, error) {
	runtime, err := objectField(module, path, "runtime")
	if err != nil {
		return nil, err
	}
	rawComponents, err := objectListField(runtime, path+".runtime", "components")
	if err != nil {
		return nil, fmt.Errorf("%s.runtime.components is required for a selected backup graph: %w", path, err)
	}
	components := make([]localbackuppolicy.ApplicationRuntimeComponent, 0, len(rawComponents))
	for index, raw := range rawComponents {
		componentPath := fmt.Sprintf("%s.runtime.components[%d]", path, index)
		component, err := asObject(raw, componentPath)
		if err != nil {
			return nil, err
		}
		// An optional component renders only while its owner setting is
		// true (the kombify AI connector); the backup graph must name exactly
		// the rendered components, or every backup refuses the workload.
		setting, gated, err := optionalStringField(component, componentPath, "enabledBySetting")
		if err != nil {
			return nil, err
		}
		if gated && !localKopiaModuleSettingOn(module, setting) {
			continue
		}
		id, err := stringField(component, componentPath, "id")
		if err != nil {
			return nil, err
		}
		role, err := stringField(component, componentPath, "role")
		if err != nil {
			return nil, err
		}
		lifecycle, err := stringField(component, componentPath, "lifecycle")
		if err != nil {
			return nil, err
		}
		healthFailure, _, err := optionalStringField(component, componentPath, "healthFailure")
		if err != nil {
			return nil, err
		}
		image, err := objectField(component, componentPath, "image")
		if err != nil {
			return nil, err
		}
		imageRef, err := stringField(image, componentPath+".image", "ref")
		if err != nil {
			return nil, err
		}
		imageDigest, err := stringField(image, componentPath+".image", "digest")
		if err != nil {
			return nil, err
		}
		dependsOn, err := stringListField(component, componentPath, "dependsOn", false)
		if err != nil {
			return nil, err
		}
		components = append(components, localbackuppolicy.ApplicationRuntimeComponent{
			ComponentRef: id, Role: role, Lifecycle: lifecycle, HealthFailure: healthFailure,
			ImageRef: imageRef, ImageDigest: imageDigest,
			DependsOn: append([]string(nil), dependsOn...),
		})
	}
	return components, nil
}

// localKopiaModuleSettingOn reports whether a render unit of the module enables
// the owner setting: true for boolean toggles, or a canonical RFC 1918 IPv4
// address for homekit-bridge-ip; an absent or empty setting is off.
func localKopiaModuleSettingOn(module map[string]any, setting string) bool {
	units, _ := module["renderUnits"].([]any)
	for _, raw := range units {
		unit, _ := raw.(map[string]any)
		values, _ := unit["values"].(map[string]any)
		if enabled, _ := values[setting].(bool); enabled {
			return true
		}
		if setting == "homekit-bridge-ip" {
			if ip, _ := values[setting].(string); ip != "" {
				if addr, err := netip.ParseAddr(ip); err == nil && addr.Is4() && addr.IsPrivate() && addr.String() == ip {
					return true
				}
			}
		}
	}
	return false
}

type localKopiaBackupAllocation struct {
	componentRef, volumeRef, target, class, dataBindingRef string
	dataClasses, cacheSubpaths                             []string
	backupDataClass                                        string
}

func localKopiaWorkloadBackupAllocations(infrastructure map[string]any, path string) ([]localKopiaBackupAllocation, error) {
	storage, err := objectField(infrastructure, path, "storageAllocation")
	if err != nil {
		return nil, err
	}
	storageAllocations, err := objectListField(storage, path+".storageAllocation", "allocations")
	if err != nil {
		return nil, err
	}
	binding, err := objectField(infrastructure, path, "dataBinding")
	if err != nil {
		return nil, err
	}
	bindingRef, err := stringField(binding, path+".dataBinding", "bindingRef")
	if err != nil {
		return nil, err
	}
	backupSource, err := objectField(infrastructure, path, "backupSource")
	if err != nil {
		return nil, err
	}
	sourceAllocations, err := objectListField(backupSource, path+".backupSource", "allocations")
	if err != nil {
		return nil, err
	}
	sourceClasses := make(map[string][]string, len(sourceAllocations))
	sourceBackupClasses := make(map[string]string, len(sourceAllocations))
	for index, source := range sourceAllocations {
		sourcePath := fmt.Sprintf("%s.backupSource.allocations[%d]", path, index)
		componentRef, err := stringField(source, sourcePath, "componentRef")
		if err != nil {
			return nil, err
		}
		volumeRef, err := stringField(source, sourcePath, "volumeRef")
		if err != nil {
			return nil, err
		}
		classes, err := stringListField(source, sourcePath, "dataClasses", true)
		if err != nil {
			return nil, err
		}
		key := componentRef + "/" + volumeRef
		if _, exists := sourceClasses[key]; exists {
			return nil, fmt.Errorf("%s repeats backup source %q", sourcePath, key)
		}
		sourceClasses[key] = classes
		if value, exists := source["backupDataClass"]; exists {
			semantic, ok := value.(string)
			if !ok || !localbackuppolicy.ValidBackupDataClass(semantic) {
				return nil, fmt.Errorf("%s.backupDataClass is not a semantic backup class", sourcePath)
			}
			sourceBackupClasses[key] = semantic
		}
	}
	selected := make([]localKopiaBackupAllocation, 0, len(storageAllocations))
	seenStorage := make(map[string]struct{}, len(storageAllocations))
	for index, allocation := range storageAllocations {
		allocationPath := fmt.Sprintf("%s.storageAllocation.allocations[%d]", path, index)
		backup, err := boolFieldDefault(allocation, allocationPath, "backup", false)
		if err != nil {
			return nil, err
		}
		if !backup {
			continue
		}
		componentRef, err := stringField(allocation, allocationPath, "componentRef")
		if err != nil {
			return nil, err
		}
		volumeRef, err := stringField(allocation, allocationPath, "volumeRef")
		if err != nil {
			return nil, err
		}
		key := componentRef + "/" + volumeRef
		if _, exists := seenStorage[key]; exists {
			return nil, fmt.Errorf("%s repeats backup-enabled storage allocation %q", allocationPath, key)
		}
		seenStorage[key] = struct{}{}
		classes, err := stringListField(allocation, allocationPath, "dataClasses", true)
		if err != nil {
			return nil, err
		}
		if source, exists := sourceClasses[key]; !exists || !equalStringSets(source, classes) {
			return nil, fmt.Errorf("%s is not an exact backup-source allocation", allocationPath)
		} else {
			delete(sourceClasses, key)
		}
		class, err := stringField(allocation, allocationPath, "class")
		if err != nil {
			return nil, err
		}
		if class != "persistent" {
			return nil, fmt.Errorf("%s backup-enabled allocation must be persistent", allocationPath)
		}
		target, err := stringField(allocation, allocationPath, "target")
		if err != nil {
			return nil, err
		}
		allocationBindingRef, err := stringField(allocation, allocationPath, "dataBindingRef")
		if err != nil {
			return nil, err
		}
		if allocationBindingRef != bindingRef {
			return nil, fmt.Errorf("%s dataBindingRef does not match the workload data binding", allocationPath)
		}
		cacheSubpaths, err := stringListField(allocation, allocationPath, "cacheSubpaths", false)
		if err != nil {
			return nil, err
		}
		selected = append(selected, localKopiaBackupAllocation{
			componentRef: componentRef, volumeRef: volumeRef, target: target, class: class,
			dataBindingRef: allocationBindingRef, dataClasses: classes, cacheSubpaths: cacheSubpaths,
			backupDataClass: sourceBackupClasses[key],
		})
	}
	if len(sourceClasses) != 0 {
		return nil, fmt.Errorf("%s.backupSource.allocations contains an unbound backup source", path)
	}
	return selected, nil
}
