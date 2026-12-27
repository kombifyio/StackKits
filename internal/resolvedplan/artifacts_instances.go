package resolvedplan

import (
	"fmt"
	"sort"
)

type moduleRenderInstancePlacement struct {
	scope          string
	cardinality    string
	nodeRefs       []string
	siteRefs       []string
	daemonBindings map[string]map[string]any
}

func parseModuleRenderInstances(unit map[string]any, unitPath, unitID string, logicalOutputs map[string]struct{}) ([]moduleRenderInstance, error) {
	placement, err := parseModuleRenderInstancePlacement(unit, unitPath)
	if err != nil {
		return nil, err
	}
	rawInstances, err := objectListField(unit, unitPath, "instances")
	if err != nil {
		return nil, err
	}
	if len(rawInstances) == 0 {
		return nil, fail(ErrContractConflict, unitPath+".instances", "render unit has no executable instances")
	}
	if placement.scope == "node-local" && len(rawInstances) != len(placement.nodeRefs) {
		return nil, fail(ErrContractConflict, unitPath+".instances", "node-local render instances must map one-to-one to the %d resolved nodes", len(placement.nodeRefs))
	}

	instances := make([]moduleRenderInstance, 0, len(rawInstances))
	seenIDs := make(map[string]struct{}, len(rawInstances))
	seenNodes := make(map[string]struct{}, len(rawInstances))
	for instanceIndex, rawInstance := range rawInstances {
		instancePath := fmt.Sprintf("%s.instances[%d]", unitPath, instanceIndex)
		instance, err := parseModuleRenderInstance(
			rawInstance, instancePath, unitID, len(rawInstances), logicalOutputs,
			placement, seenIDs, seenNodes,
		)
		if err != nil {
			return nil, err
		}
		instances = append(instances, instance)
	}
	if placement.scope == "node-local" && len(seenNodes) != len(placement.nodeRefs) {
		return nil, fail(ErrContractConflict, unitPath+".instances", "node-local render instances do not cover every resolved unit node")
	}
	if placement.cardinality == "one-per-daemon" && len(placement.daemonBindings) != len(rawInstances) {
		return nil, fail(ErrContractConflict, unitPath+".instances", "daemon render instances do not map one-to-one to resolved daemon bindings")
	}
	sort.Slice(instances, func(i, j int) bool { return instances[i].id < instances[j].id })
	return instances, nil
}

func parseModuleRenderInstancePlacement(unit map[string]any, unitPath string) (moduleRenderInstancePlacement, error) {
	placement, err := objectField(unit, unitPath, "placement")
	if err != nil {
		return moduleRenderInstancePlacement{}, err
	}
	placementScope, err := stringField(placement, unitPath+".placement", "scope")
	if err != nil {
		return moduleRenderInstancePlacement{}, err
	}
	cardinality, err := stringField(placement, unitPath+".placement", "cardinality")
	if err != nil {
		return moduleRenderInstancePlacement{}, err
	}
	authority := moduleRenderInstancePlacement{
		scope:          placementScope,
		cardinality:    cardinality,
		daemonBindings: map[string]map[string]any{},
	}
	var nodeRefs, siteRefs []string
	if placementScope == "node-local" {
		nodeRefs, err = stringListField(unit, unitPath, "nodeRefs", true)
		if err != nil {
			return moduleRenderInstancePlacement{}, err
		}
		siteRefs, err = stringListField(unit, unitPath, "siteRefs", true)
		if err != nil {
			return moduleRenderInstancePlacement{}, err
		}
	}
	authority.nodeRefs = nodeRefs
	authority.siteRefs = siteRefs
	if cardinality == "one-per-daemon" {
		authority.daemonBindings, err = indexModuleRenderDaemonBindings(unit, unitPath)
		if err != nil {
			return moduleRenderInstancePlacement{}, err
		}
	}
	return authority, nil
}

func indexModuleRenderDaemonBindings(unit map[string]any, unitPath string) (map[string]map[string]any, error) {
	rawBindings, err := objectListField(unit, unitPath, "daemonBindings")
	if err != nil {
		return nil, err
	}
	daemonBindings := make(map[string]map[string]any, len(rawBindings))
	for index, binding := range rawBindings {
		bindingPath := fmt.Sprintf("%s.daemonBindings[%d]", unitPath, index)
		nodeRef, err := stringField(binding, bindingPath, "nodeRef")
		if err != nil {
			return nil, err
		}
		if _, duplicate := daemonBindings[nodeRef]; duplicate {
			return nil, fail(ErrContractConflict, bindingPath+".nodeRef", "node %q has duplicate daemon bindings", nodeRef)
		}
		daemonBindings[nodeRef] = binding
	}
	return daemonBindings, nil
}

func parseModuleRenderInstance(
	rawInstance map[string]any,
	instancePath, unitID string,
	instanceCount int,
	logicalOutputs map[string]struct{},
	placement moduleRenderInstancePlacement,
	seenIDs, seenNodes map[string]struct{},
) (moduleRenderInstance, error) {
	instanceID, err := stringField(rawInstance, instancePath, "id")
	if err != nil {
		return moduleRenderInstance{}, err
	}
	if _, duplicate := seenIDs[instanceID]; duplicate {
		return moduleRenderInstance{}, fail(ErrContractConflict, instancePath+".id", "render instance %q is duplicated", instanceID)
	}
	seenIDs[instanceID] = struct{}{}
	scope, err := stringField(rawInstance, instancePath, "scope")
	if err != nil {
		return moduleRenderInstance{}, err
	}
	if scope != placement.scope {
		return moduleRenderInstance{}, fail(ErrContractConflict, instancePath+".scope", "render instance scope %q does not match placement scope %q", scope, placement.scope)
	}
	switch scope {
	case "module":
		if err := validateModuleScopedRenderInstance(rawInstance, instancePath, instanceID, unitID, instanceCount); err != nil {
			return moduleRenderInstance{}, err
		}
	case "node-local":
		if err := validateNodeLocalRenderInstance(rawInstance, instancePath, instanceID, unitID, placement, seenNodes); err != nil {
			return moduleRenderInstance{}, err
		}
	default:
		return moduleRenderInstance{}, fail(ErrContractConflict, instancePath+".scope", "unsupported render instance scope %q", scope)
	}
	outputs, err := parseModuleRenderInstanceOutputs(rawInstance, instancePath, logicalOutputs)
	if err != nil {
		return moduleRenderInstance{}, err
	}
	return moduleRenderInstance{id: instanceID, scope: scope, outputs: outputs}, nil
}

func validateModuleScopedRenderInstance(rawInstance map[string]any, instancePath, instanceID, unitID string, instanceCount int) error {
	if instanceCount != 1 || instanceID != unitID+"-logical" {
		return fail(ErrContractConflict, instancePath, "module-scoped render unit must have exactly canonical instance %q", unitID+"-logical")
	}
	for _, forbidden := range []string{"siteRef", "nodeRef", "daemonRef", "daemonInstanceRef", "daemonEngine", "daemonSocketPath"} {
		if _, exists := rawInstance[forbidden]; exists {
			return fail(ErrContractConflict, instancePath+"."+forbidden, "module-scoped render instance cannot fabricate locality")
		}
	}
	return nil
}

func validateNodeLocalRenderInstance(
	rawInstance map[string]any,
	instancePath, instanceID, unitID string,
	placement moduleRenderInstancePlacement,
	seenNodes map[string]struct{},
) error {
	siteRef, err := stringField(rawInstance, instancePath, "siteRef")
	if err != nil {
		return err
	}
	nodeRef, err := stringField(rawInstance, instancePath, "nodeRef")
	if err != nil {
		return err
	}
	if !contains(placement.nodeRefs, nodeRef) || !contains(placement.siteRefs, siteRef) {
		return fail(ErrContractConflict, instancePath, "render instance locality %q/%q is outside its resolved unit placement", siteRef, nodeRef)
	}
	if _, duplicate := seenNodes[nodeRef]; duplicate {
		return fail(ErrContractConflict, instancePath+".nodeRef", "node %q owns more than one render instance", nodeRef)
	}
	seenNodes[nodeRef] = struct{}{}
	expectedID := unitID + "-node-" + nodeRef
	if placement.cardinality == "one-per-daemon" {
		expectedID, err = validateDaemonRenderInstance(rawInstance, instancePath, expectedID, siteRef, nodeRef, placement.daemonBindings)
		if err != nil {
			return err
		}
	} else if err := validateNonDaemonRenderInstance(rawInstance, instancePath); err != nil {
		return err
	}
	if instanceID != expectedID {
		return fail(ErrContractConflict, instancePath+".id", "render instance ID %q does not match exact placement identity %q", instanceID, expectedID)
	}
	return nil
}

func validateDaemonRenderInstance(
	rawInstance map[string]any,
	instancePath, expectedID, siteRef, nodeRef string,
	daemonBindings map[string]map[string]any,
) (string, error) {
	daemonRef, err := stringField(rawInstance, instancePath, "daemonRef")
	if err != nil {
		return "", err
	}
	daemonInstanceRef, err := stringField(rawInstance, instancePath, "daemonInstanceRef")
	if err != nil {
		return "", err
	}
	daemonEngine, err := stringField(rawInstance, instancePath, "daemonEngine")
	if err != nil {
		return "", err
	}
	daemonSocketPath, err := stringField(rawInstance, instancePath, "daemonSocketPath")
	if err != nil {
		return "", err
	}
	if err := validateUnixSocketPath(daemonSocketPath, instancePath+".daemonSocketPath", ErrContractConflict); err != nil {
		return "", err
	}
	expectedID += "-daemon-" + daemonInstanceRef
	binding, exists := daemonBindings[nodeRef]
	if !exists {
		return "", fail(ErrContractConflict, instancePath, "daemon render instance has no resolved daemon binding")
	}
	bindingSiteRef, err := stringField(binding, instancePath+".daemonBinding", "siteRef")
	if err != nil {
		return "", err
	}
	bindingDaemonRef, err := stringField(binding, instancePath+".daemonBinding", "daemonRef")
	if err != nil {
		return "", err
	}
	bindingInstanceRef, err := stringField(binding, instancePath+".daemonBinding", "instanceRef")
	if err != nil {
		return "", err
	}
	bindingEngine, err := stringField(binding, instancePath+".daemonBinding", "engine")
	if err != nil {
		return "", err
	}
	bindingSocketPath, err := stringField(binding, instancePath+".daemonBinding", "socketPath")
	if err != nil {
		return "", err
	}
	if bindingSiteRef != siteRef || bindingDaemonRef != daemonRef || bindingInstanceRef != daemonInstanceRef || bindingEngine != daemonEngine || bindingSocketPath != daemonSocketPath {
		return "", fail(ErrContractConflict, instancePath, "daemon render instance drifts from its exact resolved daemon binding")
	}
	return expectedID, nil
}

func validateNonDaemonRenderInstance(rawInstance map[string]any, instancePath string) error {
	if _, exists := rawInstance["daemonRef"]; exists {
		return fail(ErrContractConflict, instancePath+".daemonRef", "non-daemon render instance cannot select a daemon")
	}
	if _, exists := rawInstance["daemonInstanceRef"]; exists {
		return fail(ErrContractConflict, instancePath+".daemonInstanceRef", "non-daemon render instance cannot select a daemon")
	}
	if _, exists := rawInstance["daemonEngine"]; exists {
		return fail(ErrContractConflict, instancePath+".daemonEngine", "non-daemon render instance cannot select a daemon engine")
	}
	if _, exists := rawInstance["daemonSocketPath"]; exists {
		return fail(ErrContractConflict, instancePath+".daemonSocketPath", "non-daemon render instance cannot select a daemon socket path")
	}
	return nil
}
