package architecturev2

import (
	"fmt"
	"slices"
	"sort"

	"github.com/kombifyio/stackkits/internal/capacityfit"
)

// reportResolvedPlan judges a compiled plan. A workload is infeasible when the
// compiler dropped a node the spec pinned, a selected module is not admitted on
// its nodes, or a node it runs on fails a capacity axis; it is unknown when the
// evidence that would settle it is missing; otherwise it is feasible.
func (s *Service) reportResolvedPlan(report *FeasibilityReport, requested []requestedWorkload, spec, inventory map[string]any, result Result) {
	plan := result.Plan
	modulesByID := map[string]map[string]any{}
	rawModules, _ := plan["modules"].([]any)
	for _, raw := range rawModules {
		if module, ok := raw.(map[string]any); ok {
			if id, _ := module["id"].(string); id != "" {
				modulesByID[id] = module
			}
		}
	}
	requestedByID := map[string]requestedWorkload{}
	for _, workload := range requested {
		requestedByID[workload.id] = workload
	}

	assessed, assessErr := s.assessCompiledCapacity(result)
	nodes := map[string]capacityfit.NodeAssessment{}
	if assessErr == nil {
		for _, node := range assessed.Assessment.Nodes {
			nodes[node.NodeRef] = node
			report.Nodes = append(report.Nodes, FeasibilityNode{
				NodeRef: node.NodeRef, Verdict: string(node.Overall), ReasonCodes: nonNilStrings(node.ReasonCodes),
			})
			for _, code := range []string{"MODULE_LOAD_UNDECLARED", "RESIDENT_BUDGET_UNDECLARED", "DATA_CAPACITY_INTENT_MISSING"} {
				if slices.Contains(node.ReasonCodes, code) {
					report.Advisories = append(report.Advisories, FeasibilityAdvisory{Code: code, NodeRef: node.NodeRef})
				}
			}
		}
	} else {
		report.Errors = append(report.Errors, FeasibilityIssue{
			Code: ReasonAssessmentUnavailable, Path: "resolvedPlan.modules",
			Message: "the compiled plan carries no assessable resource demand: " + assessErr.Error(),
		})
	}
	specNodes := specNodeFacts(spec)
	inventoryNodes, _ := inventory["nodes"].(map[string]any)

	workloads, _ := plan["workloads"].([]any)
	sort.SliceStable(workloads, func(i, j int) bool { return planWorkloadID(workloads[i]) < planWorkloadID(workloads[j]) })
	for _, raw := range workloads {
		workload, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := workload["id"].(string)
		alternative, _ := workload["alternative"].(map[string]any)
		moduleRef, _ := alternative["moduleRef"].(string)
		resolved := planStrings(workload["nodeRefs"])
		pinned := requestedByID[id].nodeRefs
		builder := newVerdictBuilder(id, []string{moduleRef}, pinned, resolved)

		for _, nodeRef := range pinned {
			if slices.Contains(resolved, nodeRef) {
				continue
			}
			builder.add(droppedNodeReason(id, nodeRef, resolved, specNodes), effectInfeasible)
		}
		module := modulesByID[moduleRef]
		hasData := len(planStrings(workload["dataClasses"])) > 0
		for _, nodeRef := range resolved {
			s.addNodeReasons(builder, moduleRef, module, hasData, nodeRef, nodes, inventoryNodes)
		}
		s.addModuleReasons(builder, moduleRef, module, resolved, inventoryNodes)
		report.Workloads = append(report.Workloads, builder.finish())
	}
	report.Outcome = feasibilityOutcome(report.Workloads, ownedError)
}

func planWorkloadID(raw any) string {
	workload, _ := raw.(map[string]any)
	id, _ := workload["id"].(string)
	return id
}

func planStrings(value any) []string {
	items, _ := value.([]any)
	result := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			result = append(result, text)
		}
	}
	return result
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

type specNodeFact struct{ enabled bool }

func specNodeFacts(spec map[string]any) map[string]specNodeFact {
	facts := map[string]specNodeFact{}
	nodes, _ := spec["nodes"].([]any)
	for _, raw := range nodes {
		node, _ := raw.(map[string]any)
		if id, _ := node["id"].(string); id != "" {
			enabled, declared := node["enabled"].(bool)
			facts[id] = specNodeFact{enabled: !declared || enabled}
		}
	}
	return facts
}

// droppedNodeReason explains why a pinned node is absent from the resolved
// placement. The compiler narrows silently; the proposal must not.
func droppedNodeReason(workload, nodeRef string, resolved []string, specNodes map[string]specNodeFact) FeasibilityReason {
	fact, declared := specNodes[nodeRef]
	switch {
	case !declared:
		return FeasibilityReason{Code: ReasonNodeRefUnknown, NodeRef: nodeRef,
			Message: fmt.Sprintf("workload %q pins node %q, which the StackSpec does not declare", workload, nodeRef)}
	case !fact.enabled:
		return FeasibilityReason{Code: ReasonNodeRefDisabled, NodeRef: nodeRef,
			Message: fmt.Sprintf("workload %q pins node %q, which is disabled", workload, nodeRef)}
	default:
		return FeasibilityReason{Code: ReasonNodeRefNotEligible, NodeRef: nodeRef,
			Message: fmt.Sprintf("workload %q pins node %q, but it resolved only to %v: the node does not satisfy the workload's site kind, required roles or module placement", workload, nodeRef, resolved)}
	}
}

// addModuleReasons judges the module-level runtime admission the compiler
// already computed against the same inventory.
func (s *Service) addModuleReasons(builder *verdictBuilder, moduleRef string, module map[string]any, nodeRefs []string, inventoryNodes map[string]any) {
	if module == nil {
		builder.add(FeasibilityReason{Code: ReasonDemandUndeclared, Message: fmt.Sprintf("module %q is not part of the compiled plan", moduleRef)}, effectUnknown)
		return
	}
	if _, declared := module["computeProfileBinding"]; !declared {
		builder.add(FeasibilityReason{Code: ReasonDemandUndeclared, Message: fmt.Sprintf("module %q declares no compute profile, so its resource demand is unknown", moduleRef)}, effectUnknown)
	}
	admission, _ := module["runtimeAdmission"].(map[string]any)
	status, _ := admission["status"].(string)
	requirements, _ := module["runtimeRequirements"].(map[string]any)
	switch status {
	case "unsatisfied":
		reasons := unsatisfiedAdmissionReasons(moduleRef, requirements, nodeRefs, inventoryNodes)
		if len(reasons) == 0 && builder.effect < effectInfeasible {
			reasons = []FeasibilityReason{{Code: ReasonRuntimeUnsatisfied, Message: fmt.Sprintf("module %q does not satisfy the requirements of its nodes %v in the inventory", moduleRef, nodeRefs)}}
		}
		for _, reason := range reasons {
			builder.add(reason, effectInfeasible)
		}
	case "unverified":
		reasons := missingAdmissionFacts(moduleRef, requirements, nodeRefs, inventoryNodes)
		if len(reasons) == 0 {
			reasons = []FeasibilityReason{{Code: ReasonRuntimeUnverified, Message: fmt.Sprintf("module %q cannot be admitted on %v: the inventory lacks facts its runtime requirements need", moduleRef, nodeRefs)}}
		}
		for _, reason := range reasons {
			builder.add(reason, effectUnknown)
		}
	}
}

func inventoryFacts(inventoryNodes map[string]any, nodeRef string) map[string]any {
	facts, _ := inventoryNodes[nodeRef].(map[string]any)
	return facts
}

// unsatisfiedAdmissionReasons names the requirement a node provably misses.
// Capacity axes are reported by the node assessment, so only the facts that
// assessment does not cover appear here.
func unsatisfiedAdmissionReasons(moduleRef string, requirements map[string]any, nodeRefs []string, inventoryNodes map[string]any) []FeasibilityReason {
	var reasons []FeasibilityReason
	wanted, hasLevel := requirementInt(requirements, "minAMD64MicroarchitectureLevel")
	for _, nodeRef := range nodeRefs {
		facts := inventoryFacts(inventoryNodes, nodeRef)
		if !hasLevel || facts["arch"] != "amd64" {
			continue
		}
		if observed, known := requirementInt(facts, "amd64MicroarchitectureLevel"); known && observed < wanted {
			reasons = append(reasons, FeasibilityReason{
				Code: ReasonAMD64LevelBelowMinimum, NodeRef: nodeRef,
				Message: fmt.Sprintf("module %q needs amd64 microarchitecture level %d; node %q reports level %d", moduleRef, wanted, nodeRef, observed),
			})
		}
	}
	return reasons
}

// missingAdmissionFacts lists the inventory facts a module's requirements need
// and a node does not report.
func missingAdmissionFacts(moduleRef string, requirements map[string]any, nodeRefs []string, inventoryNodes map[string]any) []FeasibilityReason {
	var reasons []FeasibilityReason
	needs := func(nodeRef, fact, why string) {
		reasons = append(reasons, FeasibilityReason{
			Code: ReasonInventoryFactMissing, NodeRef: nodeRef,
			Message: fmt.Sprintf("module %q needs %s, but node %q reports no %s", moduleRef, why, nodeRef, fact),
		})
	}
	required := planStrings(requirements["requireInventoryFacts"])
	_, hasLevel := requirementInt(requirements, "minAMD64MicroarchitectureLevel")
	_, hasFilesystem := requirements["storageFilesystem"].(map[string]any)
	for _, nodeRef := range nodeRefs {
		facts := inventoryFacts(inventoryNodes, nodeRef)
		for _, fact := range required {
			if value, exists := facts[fact]; !exists || value == nil {
				needs(nodeRef, fact, "this fact")
			}
		}
		if hasLevel && facts["arch"] == "amd64" {
			if _, known := requirementInt(facts, "amd64MicroarchitectureLevel"); !known {
				needs(nodeRef, "amd64MicroarchitectureLevel", "an observed amd64 microarchitecture level")
			}
		}
		if hasFilesystem {
			if _, known := facts["storageCapacity"].(map[string]any); !known {
				needs(nodeRef, "storageCapacity", "the observed free space and filesystem of its data root")
			}
		}
	}
	return reasons
}

func requirementInt(values map[string]any, name string) (int, bool) {
	switch number := values[name].(type) {
	case float64:
		return int(number), true
	case int:
		return number, true
	case interface{ Int64() (int64, error) }:
		parsed, err := number.Int64()
		return int(parsed), err == nil
	}
	return 0, false
}

// addNodeReasons applies the node's capacity assessment to one workload.
// A failed axis makes every workload that counts toward it infeasible; missing
// evidence makes only the workloads it concerns unknown. An undeclared data
// budget is no missing evidence but absent intent, so it stays a reason only.
func (s *Service) addNodeReasons(builder *verdictBuilder, moduleRef string, module map[string]any, hasData bool, nodeRef string, nodes map[string]capacityfit.NodeAssessment, inventoryNodes map[string]any) {
	if _, observed := inventoryNodes[nodeRef]; !observed {
		builder.add(FeasibilityReason{Code: ReasonInventoryNodeMissing, NodeRef: nodeRef,
			Message: fmt.Sprintf("the inventory has no entry for node %q, so nothing about it can be verified", nodeRef)}, effectUnknown)
		return
	}
	node, assessed := nodes[nodeRef]
	if !assessed {
		builder.add(FeasibilityReason{Code: ReasonCapacityUnassessed, NodeRef: nodeRef,
			Message: fmt.Sprintf("the capacity of node %q was not assessed", nodeRef)}, effectUnknown)
		return
	}
	unverifiedModule := slices.Contains(node.Demand.UnverifiedModuleRefs, moduleRef)
	fromChecks := map[string]bool{}
	for _, check := range node.Checks {
		fromChecks[check.ReasonCode] = true
		axis := string(check.Axis)
		if check.Axis == capacityfit.DataStorage && !hasData {
			continue
		}
		reason := FeasibilityReason{Code: check.ReasonCode, NodeRef: nodeRef, Axis: axis, Message: capacityMessage(check, nodeRef)}
		switch check.Status {
		case capacityfit.Fail:
			builder.add(reason, effectInfeasible)
		case capacityfit.Warning:
			builder.add(reason, effectNone)
		case capacityfit.Unverified:
			if check.ReasonCode == "MODULE_CAPACITY_UNDECLARED" && !unverifiedModule {
				continue
			}
			// No declared data budget is no demand to miss: the host floor still
			// counts storage, a declared budget that does not fit stays a failure,
			// and the advisory names the unbudgeted node. A budget is user intent,
			// so none is assumed.
			if check.ReasonCode == "DATA_CAPACITY_INTENT_MISSING" {
				builder.add(reason, effectNone)
				continue
			}
			builder.add(reason, effectUnknown)
		}
	}
	profile, _ := module["computeProfile"].(string)
	_, loadDeclared := s.authority.moduleLoads[moduleRef][profile]
	for _, code := range node.ReasonCodes {
		if fromChecks[code] {
			continue
		}
		switch code {
		case reasonResidentLoadExceedsHost:
			builder.add(FeasibilityReason{Code: code, NodeRef: nodeRef, Source: SourcePolicy,
				Message: fmt.Sprintf("the always-on and active-resident modules on node %q exceed its observed CPU or memory under the kit's resident-load policy", nodeRef)}, effectInfeasible)
		case "MODULE_LOAD_UNDECLARED":
			if !loadDeclared {
				builder.add(FeasibilityReason{Code: code, NodeRef: nodeRef,
					Message: fmt.Sprintf("module %q declares no load for its compute profile, so the resident-load policy cannot count it on node %q", moduleRef, nodeRef)}, effectNone)
			}
		case "RESIDENT_BUDGET_UNDECLARED":
			builder.add(FeasibilityReason{Code: code, NodeRef: nodeRef,
				Message: fmt.Sprintf("the resident memory budget of node %q is incomplete: a resident module declares no RAM reservation or the node reports no RAM", nodeRef)}, effectNone)
		}
	}
}

func capacityMessage(check capacityfit.Check, nodeRef string) string {
	number := func(value *float64) string {
		if value == nil {
			return "unknown"
		}
		return fmt.Sprintf("%g", *value)
	}
	switch check.ReasonCode {
	case "CAPACITY_BELOW_MINIMUM":
		return fmt.Sprintf("node %q reports %s %s; the modules placed on it need at least %s", nodeRef, check.Axis, number(check.Observed), number(check.Minimum))
	case "CAPACITY_BELOW_RECOMMENDATION":
		return fmt.Sprintf("node %q reports %s %s; %s is recommended for the modules placed on it", nodeRef, check.Axis, number(check.Observed), number(check.Recommended))
	case "CAPACITY_UNDECLARED":
		return fmt.Sprintf("node %q reports no %s in the inventory", nodeRef, check.Axis)
	case "MODULE_CAPACITY_UNDECLARED":
		return fmt.Sprintf("a module placed on node %q declares no complete %s demand", nodeRef, check.Axis)
	case "DATA_CAPACITY_UNSATISFIED":
		return fmt.Sprintf("node %q has %s GiB free for application data; the declared data budget needs %s GiB", nodeRef, number(check.Observed), number(check.Minimum))
	case "DATA_CAPACITY_UNVERIFIED":
		return fmt.Sprintf("node %q reports no free space for its application data root", nodeRef)
	case "DATA_CAPACITY_INTENT_MISSING":
		return fmt.Sprintf("the StackSpec declares no data capacity budget for the application data on node %q", nodeRef)
	}
	return fmt.Sprintf("node %q %s: %s", nodeRef, check.Axis, check.ReasonCode)
}
