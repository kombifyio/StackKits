package resolvedplan

import (
	"fmt"
	"sort"
	"strings"
)

const executionReadinessContractVersion = "1.0.0"

type executionReadinessBlocker struct {
	code string
	refs []string
}

// buildExecutionReadiness reports whether the selected governed contracts are
// implementable by this compiler's renderer. It never turns a support gap into
// a resolve failure: contract-only plans remain useful for shadow planning,
// while generators and apply runtimes get a signed fail-closed decision.
func buildExecutionReadiness(providers, modules, artifacts []any, evidence []string, rendererID, outputRoot string, routeHealth []any, bridges ...map[string]any) (map[string]any, error) {
	artifactIDs, err := indexReadinessArtifacts(artifacts)
	if err != nil {
		return nil, err
	}
	evidenceRefs := stringSet(evidence)
	var generationBlockers, applyOnlyBlockers []executionReadinessBlocker
	artifactOwnershipBlockers, err := moduleArtifactOwnershipBlockers(modules)
	if err != nil {
		return nil, err
	}
	generationBlockers = append(generationBlockers, artifactOwnershipBlockers...)
	for index, raw := range providers {
		generation, applyOnly, err := providerExecutionReadiness(raw, index, artifactIDs, evidenceRefs, rendererID)
		if err != nil {
			return nil, err
		}
		generationBlockers = append(generationBlockers, generation...)
		applyOnlyBlockers = append(applyOnlyBlockers, applyOnly...)
	}
	for index, raw := range modules {
		generation, applyOnly, err := moduleExecutionReadiness(raw, index, artifactIDs, evidenceRefs, rendererID, outputRoot)
		if err != nil {
			return nil, err
		}
		generationBlockers = append(generationBlockers, generation...)
		applyOnlyBlockers = append(applyOnlyBlockers, applyOnly...)
	}
	if len(bridges) > 1 {
		return nil, fail(ErrInvalidInput, "bridge", "execution readiness accepts at most one resolved bridge")
	}
	if len(bridges) == 1 && bridges[0] != nil {
		bridgeBlockers, err := bridgeExecutionReadinessBlockers(bridges[0], modules)
		if err != nil {
			return nil, err
		}
		applyOnlyBlockers = append(applyOnlyBlockers, bridgeBlockers...)
	}
	routeHealthBlockers, err := routeHealthExecutionReadinessBlockers(routeHealth)
	if err != nil {
		return nil, err
	}
	applyOnlyBlockers = append(applyOnlyBlockers, routeHealthBlockers...)

	generationBlockers = normalizeExecutionReadinessBlockers(generationBlockers)
	applyBlockers := normalizeExecutionReadinessBlockers(append(append([]executionReadinessBlocker{}, generationBlockers...), applyOnlyBlockers...))
	return map[string]any{
		"contractVersion": executionReadinessContractVersion,
		"generation":      executionReadinessPhase(generationBlockers),
		"apply":           executionReadinessPhase(applyBlockers),
	}, nil
}

func routeHealthExecutionReadinessBlockers(routeHealth []any) ([]executionReadinessBlocker, error) {
	blockers := make([]executionReadinessBlocker, 0, len(routeHealth)*2)
	for index, raw := range routeHealth {
		gate, err := asObject(raw, fmt.Sprintf("gates.health.route[%d]", index))
		if err != nil {
			return nil, err
		}
		gateID, err := stringField(gate, fmt.Sprintf("gates.health.route[%d]", index), "id")
		if err != nil {
			return nil, err
		}
		routeRef, err := stringField(gate, "gates.health."+gateID, "routeRef")
		if err != nil {
			return nil, err
		}
		poolRef, err := stringField(gate, "gates.health."+gateID, "backendPoolRef")
		if err != nil {
			return nil, err
		}
		execution, err := stringField(gate, "gates.health."+gateID, "execution")
		if err != nil {
			return nil, err
		}
		refs := []string{"route:" + routeRef, "health:" + gateID, "backend-pool:" + poolRef}
		if execution == "probe" {
			continue
		}
		blockers = append(blockers,
			executionReadinessBlocker{code: "route-health-executor-unbound", refs: refs},
			executionReadinessBlocker{code: "health-gate-not-executable", refs: refs},
		)
	}
	return blockers, nil
}

func bridgeExecutionReadinessBlockers(bridge map[string]any, modules []any) ([]executionReadinessBlocker, error) {
	publications, err := objectListOptional(bridge, "publications")
	if err != nil {
		return nil, err
	}
	// Runtime-only seams never make a fully materializable plan generation-
	// blocked. They remain Apply blockers until the exact selected module owns
	// executable, bound enforcement.
	var blockers []executionReadinessBlocker
	linkBound, err := exactBoundModuleEnforcement(modules, "stackkits-federation-link-runtime", "stackkits-federation-link-executor")
	if err != nil {
		return nil, err
	}
	if !linkBound {
		blockers = append(blockers, executionReadinessBlocker{code: "bridge-overlay-unverified", refs: []string{"bridge:overlay"}})
	}
	controlBound, err := exactBoundModuleEnforcement(modules, "stackkits-federation-control-agent-runtime", "stackkits-federation-control-agent-executor")
	if err != nil {
		return nil, err
	}
	if !controlBound {
		blockers = append(blockers, executionReadinessBlocker{code: "bridge-control-agent-unverified", refs: []string{"bridge:control-agent"}})
	}
	policyBound, err := exactBoundModuleEnforcement(modules, "stackkits-modern-federation-policy-manifest", "stackkits-modern-federation-policy-enforcer")
	if err != nil {
		return nil, err
	}
	// This owner proves only local policy and partition enforcement. The
	// independently evaluated external Federation-link binding remains
	// fail-closed and cannot be satisfied by this declaration.
	if !policyBound {
		blockers = append(blockers,
			executionReadinessBlocker{code: "policy-enforcement-unverified", refs: []string{"bridge:policy"}},
			executionReadinessBlocker{code: "partition-policy-enforcement-unverified", refs: []string{"bridge:partition-policy"}},
		)
	}
	homeIdentityBound, err := exactBoundModuleEnforcement(modules, "stackkits-modern-home-identity-trust-policy-manifest", "stackkits-modern-home-identity-trust-enforcer")
	if err != nil {
		return nil, err
	}
	cloudIdentityBound, err := exactBoundModuleEnforcement(modules, "stackkits-modern-cloud-identity-verifier-policy-manifest", "stackkits-modern-cloud-identity-verifier-enforcer")
	if err != nil {
		return nil, err
	}
	if !homeIdentityBound || !cloudIdentityBound {
		blockers = append(blockers, executionReadinessBlocker{code: "device-verifier-unbound", refs: []string{"identity:edge-device-verifier"}})
	}
	publicationBound, err := exactBoundModuleEnforcement(modules, "stackkits-bridge-publication-runtime", "stackkits-bridge-publication-executor")
	if err != nil {
		return nil, err
	}
	for index, publication := range publications {
		publicationPath := fmt.Sprintf("bridge.publications[%d]", index)
		serviceRef, err := stringField(publication, publicationPath, "serviceRef")
		if err != nil {
			return nil, err
		}
		healthGateRef, err := stringField(publication, publicationPath, "healthGateRef")
		if err != nil {
			return nil, err
		}
		publicationRef := "publication:" + serviceRef
		_, hasProbe, err := optionalObjectField(publication, publicationPath, "healthProbe")
		if err != nil {
			return nil, err
		}
		if !publicationBound || !hasProbe {
			blockers = append(blockers,
				executionReadinessBlocker{code: "health-gate-not-executable", refs: []string{publicationRef, "health:" + healthGateRef}},
			)
		}
	}
	return blockers, nil
}

func exactBoundModuleEnforcement(modules []any, moduleID, ownerRef string) (bool, error) {
	matches := 0
	bound := false
	for index, raw := range modules {
		module, err := asObject(raw, fmt.Sprintf("modules[%d]", index))
		if err != nil {
			return false, err
		}
		id, _ := module["id"].(string)
		if id != moduleID {
			continue
		}
		matches++
		runtime, runtimeOK := module["runtime"].(map[string]any)
		requirement, requirementOK := module["enforcementRequirement"].(map[string]any)
		bound = runtimeOK && requirementOK &&
			runtime["execution"] == "executable" &&
			requirement["status"] == "bound" &&
			requirement["ownerRef"] == ownerRef
	}
	if matches > 1 {
		return false, fail(ErrContractConflict, "modules."+moduleID, "selected module appears more than once")
	}
	return matches == 1 && bound, nil
}

func realizationApplyBlockers(level, ref string, support map[string]any, supportPath, missingSupportCode string, evidenceRefs map[string]struct{}) ([]executionReadinessBlocker, error) {
	if level != "apply-ready" {
		return []executionReadinessBlocker{{code: missingSupportCode, refs: []string{ref}}}, nil
	}
	evidenceSupport, err := objectField(support, supportPath, "evidence")
	if err != nil {
		return nil, err
	}
	requiredEvidence, err := stringListField(evidenceSupport, supportPath+".evidence", "requiredRefs", true)
	if err != nil {
		return nil, err
	}
	var blockers []executionReadinessBlocker
	for _, evidenceRef := range requiredEvidence {
		if _, exists := evidenceRefs[evidenceRef]; !exists {
			blockers = append(blockers, executionReadinessBlocker{code: "required-evidence-missing", refs: []string{ref, "evidence:" + evidenceRef}})
		}
	}
	return blockers, nil
}

func normalizeExecutionReadinessBlockers(blockers []executionReadinessBlocker) []executionReadinessBlocker {
	unique := make(map[string]executionReadinessBlocker, len(blockers))
	for _, blocker := range blockers {
		blocker.refs = sortStringsUnique(blocker.refs)
		key := blocker.code + "\x00" + strings.Join(blocker.refs, "\x00")
		unique[key] = blocker
	}
	result := make([]executionReadinessBlocker, 0, len(unique))
	for _, blocker := range unique {
		result = append(result, blocker)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].code != result[j].code {
			return result[i].code < result[j].code
		}
		return strings.Join(result[i].refs, "\x00") < strings.Join(result[j].refs, "\x00")
	})
	return result
}

func executionReadinessPhase(blockers []executionReadinessBlocker) map[string]any {
	status := "ready"
	if len(blockers) > 0 {
		status = "blocked"
	}
	encoded := make([]any, 0, len(blockers))
	for _, blocker := range blockers {
		encoded = append(encoded, map[string]any{"code": blocker.code, "refs": stringSliceAny(blocker.refs)})
	}
	return map[string]any{"status": status, "blockers": encoded}
}
