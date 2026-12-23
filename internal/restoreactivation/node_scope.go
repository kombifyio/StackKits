package restoreactivation

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/productkits"
)

// joinedCloudNodeScope names the joined Cloud core inside a node-scoped view
// only. It is no product kit: an unscoped Modern Homelab plan never selects a
// core here and keeps ErrCoreBackupSourceAbsent.
const joinedCloudNodeScope = "modern-homelab/joined-cloud-node"

// nodeRecoveryPlan is the part of a Modern Homelab plan that runs on one node.
// It keeps the binding and the artifacts of the complete verified plan, so a
// graph derived from it still names exactly the generation that is applied.
type nodeRecoveryPlan struct {
	recoveryPlanData
	canonical []byte
}

func (plan nodeRecoveryPlan) Canonical() []byte { return plan.canonical }

// deriveTransferRuntimeGraph derives the runtime graph an application transfer
// activates against. A Modern Homelab runs a different core on Home and on its
// Cloud server, so its graph is read from the part of the plan on this node.
// Every other kit has one node and keeps the complete-plan derivation.
func deriveTransferRuntimeGraph(workspace string, plan generationartifact.VerifiedPlan, manifest generationartifact.ArtifactManifest, operation, siteRef, nodeRef string) (RuntimeRecoveryGraph, error) {
	scoped, err := scopeRecoveryPlanToNode(plan, siteRef, nodeRef)
	if err != nil {
		return RuntimeRecoveryGraph{}, err
	}
	derived, err := deriveRuntimeRecoveryGraph(workspace, scoped, manifest, operation)
	if err != nil {
		return RuntimeRecoveryGraph{}, err
	}
	return cloneRuntimeRecoveryGraph(derived.graph), nil
}

func scopeRecoveryPlanToNode(plan recoveryPlanData, siteRef, nodeRef string) (recoveryPlanData, error) {
	var document map[string]any
	if err := json.Unmarshal(plan.Canonical(), &document); err != nil {
		return nil, fmt.Errorf("restoreactivation: decode verified plan for its node scope: %w", err)
	}
	kit, err := object(document, "kit")
	if err != nil {
		return nil, errors.New("restoreactivation: plan kit identity is absent")
	}
	if text(kit, "slug") != productkits.Modern {
		return plan, nil
	}
	if siteRef == "" || nodeRef == "" {
		return nil, errors.New("restoreactivation: a Modern Homelab graph requires the exact local node")
	}
	kept, err := scopeWorkloadsToNode(document, siteRef, nodeRef)
	if err != nil {
		return nil, err
	}
	if err := scopeLifecycles(document, kept); err != nil {
		return nil, err
	}
	kitSlug, err := scopeCoreToNode(document, siteRef, nodeRef)
	if err != nil {
		return nil, err
	}
	document["kit"] = map[string]any{"slug": kitSlug}
	canonical, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	return nodeRecoveryPlan{recoveryPlanData: plan, canonical: canonical}, nil
}

// scopeWorkloadsToNode keeps the workloads placed on exactly this node. A
// workload that spans nodes has no single owner of its data and is refused.
func scopeWorkloadsToNode(document map[string]any, siteRef, nodeRef string) (map[string]bool, error) {
	workloads, err := array(document, "workloads")
	if err != nil {
		return nil, errors.New("restoreactivation: plan workloads are absent")
	}
	local := make([]any, 0, len(workloads))
	kept := map[string]bool{}
	for _, raw := range workloads {
		workload, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("restoreactivation: plan workload is not an object")
		}
		nodes, err := stringArray(workload, "nodeRefs")
		if err != nil || !slices.Contains(nodes, nodeRef) {
			continue
		}
		sites, err := stringArray(workload, "siteRefs")
		if err != nil || len(nodes) != 1 || !slices.Equal(sites, []string{siteRef}) {
			if text(workload, "kind") == "application" {
				return nil, fmt.Errorf("restoreactivation: Application %q is not placed on exactly this node", text(workload, "id"))
			}
			continue
		}
		local = append(local, workload)
		kept[text(workload, "id")] = true
	}
	document["workloads"] = local
	return kept, nil
}

func scopeLifecycles(document map[string]any, kept map[string]bool) error {
	lifecycles, err := array(document, "applicationLifecycles")
	if err != nil {
		return errors.New("restoreactivation: Application lifecycle authority is absent")
	}
	local := make([]any, 0, len(lifecycles))
	for _, raw := range lifecycles {
		lifecycle, ok := raw.(map[string]any)
		if !ok {
			return errors.New("restoreactivation: Application lifecycle is not an object")
		}
		if kept[text(lifecycle, "workloadRef")] {
			local = append(local, lifecycle)
		}
	}
	document["applicationLifecycles"] = local
	return nil
}

// scopeCoreToNode keeps the one core whose source policy renders on this node
// and narrows its aggregate source to that node, as the renderer does for the
// policy artifact it emits there.
func scopeCoreToNode(document map[string]any, siteRef, nodeRef string) (string, error) {
	modules, err := array(document, "modules")
	if err != nil {
		return "", errors.New("restoreactivation: plan modules are absent")
	}
	kept := make([]any, 0, len(modules))
	selected := ""
	for _, raw := range modules {
		module, ok := raw.(map[string]any)
		if !ok {
			return "", errors.New("restoreactivation: plan module is not an object")
		}
		source, known := coreBackupSourceForModule(text(module, "id"))
		if !known {
			kept = append(kept, module)
			continue
		}
		local, err := narrowCoreSourcePolicy(module, source, siteRef, nodeRef)
		if err != nil {
			return "", err
		}
		if !local {
			continue
		}
		if selected != "" {
			return "", errors.New("restoreactivation: this node runs more than one kit core")
		}
		selected = source.kitSlug
		kept = append(kept, module)
	}
	if selected == "" {
		return "", fmt.Errorf("%w on node %q", ErrCoreBackupSourceAbsent, nodeRef)
	}
	document["modules"] = kept
	return selected, nil
}

func narrowCoreSourcePolicy(module map[string]any, profile coreBackupSource, siteRef, nodeRef string) (bool, error) {
	units, err := array(module, "renderUnits")
	if err != nil {
		return false, errors.New("restoreactivation: the kit core render units are absent")
	}
	for _, raw := range units {
		unit, ok := raw.(map[string]any)
		if !ok {
			return false, errors.New("restoreactivation: core render unit is not an object")
		}
		if text(unit, "id") != "source-policy" {
			continue
		}
		instances, err := array(unit, "instances")
		if err != nil {
			return false, errors.New("restoreactivation: backup source-policy instances are absent")
		}
		local := make([]any, 0, 1)
		for _, rawInstance := range instances {
			instance, ok := rawInstance.(map[string]any)
			if !ok {
				return false, errors.New("restoreactivation: backup source-policy instance is not an object")
			}
			if text(instance, "siteRef") == siteRef && text(instance, "nodeRef") == nodeRef {
				local = append(local, instance)
			}
		}
		if len(local) == 0 {
			return false, nil
		}
		unit["instances"] = local
		values, err := object(unit, "values")
		if err != nil {
			return false, errors.New("restoreactivation: backup source-policy values are absent")
		}
		narrowed, err := narrowSourceProjection(values["backup-source"], profile.moduleID, siteRef, nodeRef)
		if err != nil {
			return false, err
		}
		values["backup-source"] = narrowed
		return true, nil
	}
	return false, nil
}

func narrowSourceProjection(raw any, coreModuleRef, siteRef, nodeRef string) (map[string]any, error) {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var source localbackuppolicy.Source
	if err := json.Unmarshal(encoded, &source); err != nil {
		return nil, fmt.Errorf("restoreactivation: decode backup source authority: %w", err)
	}
	if source.CoreModuleRef != coreModuleRef {
		return nil, errors.New("restoreactivation: backup source authority is not bound to the core of this node")
	}
	if err := localbackuppolicy.ValidateSourceProjection(source); err != nil {
		return nil, fmt.Errorf("restoreactivation: backup source authority is not the governed projection: %w", err)
	}
	volumes, err := localbackuppolicy.ApplicationVolumesForTarget(source.ApplicationVolumes, siteRef, nodeRef)
	if err != nil {
		return nil, err
	}
	runtimes, err := localbackuppolicy.ApplicationRuntimesForTarget(source.ApplicationRuntimes, siteRef, nodeRef)
	if err != nil {
		return nil, err
	}
	services, err := localbackuppolicy.MarketplaceServicesForTarget(source.MarketplaceServices, siteRef, nodeRef)
	if err != nil {
		return nil, err
	}
	local, err := localbackuppolicy.GovernedSourceWithApplicationVolumesAndRuntimesForCoreModule(coreModuleRef, volumes, runtimes)
	if err != nil {
		return nil, err
	}
	if local, err = local.WithMarketplaceServices(services); err != nil {
		return nil, err
	}
	if encoded, err = json.Marshal(local); err != nil {
		return nil, err
	}
	var narrowed map[string]any
	if err := json.Unmarshal(encoded, &narrowed); err != nil {
		return nil, err
	}
	return narrowed, nil
}
