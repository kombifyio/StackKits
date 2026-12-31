package capacityfit

import (
	"fmt"
	"math"
	"slices"
)

func Overall(verdicts ...Verdict) Verdict {
	result := Pass
	for _, verdict := range verdicts {
		if verdict == Fail {
			return Fail
		}
		if verdict == Unverified {
			result = Unverified
		} else if verdict == Warning && result == Pass {
			result = Warning
		}
	}
	return result
}

func validateCapacity(capacity NodeCapacity) error {
	if capacity.Origin != Declared && capacity.Origin != Inventory && capacity.Origin != Unavailable {
		return fmt.Errorf("capacity origin must be declared, inventory or unavailable")
	}
	return validateVector(capacity.Values, true)
}

func comparisonMinimum(value float64, origin Origin) float64 {
	if origin == Inventory {
		return math.Ceil(value)
	}
	return value
}

// InventoryMinimum is the exact whole-unit threshold used by current compiler
// inventory admission. It never changes the underlying persisted budgets.
func InventoryMinimum(minimum Vector) Vector {
	var result Vector
	for _, axis := range axes {
		if value := minimum.Value(axis); value != nil {
			result.Set(axis, comparisonMinimum(*value, Inventory))
		}
	}
	return result
}

// AdmitMinimum is the compiler's existing hard numeric gate. It evaluates only
// declared requirements; recommendations and incomplete profile declarations
// stay outside this narrow call, as in the original admission composition.
func AdmitMinimum(minimum Vector, capacity NodeCapacity) (Verdict, error) {
	if err := validateVector(minimum, false); err != nil {
		return "", err
	}
	if err := validateCapacity(capacity); err != nil {
		return "", err
	}
	result := Pass
	for _, axis := range axes {
		wanted := minimum.Value(axis)
		if wanted == nil {
			continue
		}
		observed := capacity.Values.Value(axis)
		if observed == nil {
			result = Overall(result, Unverified)
		} else if *observed < comparisonMinimum(*wanted, capacity.Origin) {
			result = Fail
		}
	}
	return result, nil
}

func validatePolicy(policy *Policy) error {
	if policy == nil {
		return nil
	}
	if policy.Ref == "" {
		return fmt.Errorf("capacity policy requires its CUE source reference")
	}
	if policy.HeadroomFactor != nil && (math.IsNaN(*policy.HeadroomFactor) || *policy.HeadroomFactor <= 0 || *policy.HeadroomFactor > 1) {
		return fmt.Errorf("CUE headroomFactor must be greater than zero and at most one")
	}
	if policy.MaxAlwaysOnPerCPU != nil && (math.IsNaN(*policy.MaxAlwaysOnPerCPU) || math.IsInf(*policy.MaxAlwaysOnPerCPU, 0) || *policy.MaxAlwaysOnPerCPU <= 0) {
		return fmt.Errorf("CUE maxAlwaysOnPerCPU must be finite and positive")
	}
	return nil
}

func Assess(input Input) (Assessment, error) {
	if err := validatePolicy(input.Policy); err != nil {
		return Assessment{}, err
	}
	demands, err := Aggregate(input.Modules)
	if err != nil {
		return Assessment{}, err
	}
	if len(demands) == 0 && (input.StoragePlan == nil || len(input.Modules) != 0) {
		return Assessment{}, fmt.Errorf("capacity assessment requires placed resource-bearing modules")
	}
	capacities := make(map[string]NodeCapacity, len(input.Capacities))
	for _, capacity := range input.Capacities {
		if capacity.NodeRef == "" {
			return Assessment{}, fmt.Errorf("capacity node reference is required")
		}
		if _, duplicate := capacities[capacity.NodeRef]; duplicate {
			return Assessment{}, fmt.Errorf("duplicate capacity node %s", capacity.NodeRef)
		}
		if err := validateCapacity(capacity); err != nil {
			return Assessment{}, err
		}
		capacities[capacity.NodeRef] = capacity
	}
	var residentByNode map[string]residentTotals
	hasResidentPolicy := input.Policy != nil && (input.Policy.HeadroomFactor != nil || input.Policy.MaxAlwaysOnPerCPU != nil)
	if hasResidentPolicy {
		residentByNode = aggregateResidentTotals(input.Modules, len(demands))
	}
	result := Assessment{SchemaVersion: SchemaVersion, Nodes: make([]NodeAssessment, 0, len(demands)), Overall: Pass}
	if input.Policy != nil {
		result.PolicyRef = input.Policy.Ref
	}
	for _, demand := range demands {
		capacity, found := capacities[demand.NodeRef]
		if !found {
			capacity = NodeCapacity{NodeRef: demand.NodeRef, Origin: Unavailable}
		}
		assessment := NodeAssessment{
			NodeRef:     demand.NodeRef,
			Origin:      capacity.Origin,
			Demand:      demand,
			Overall:     Pass,
			Checks:      make([]Check, 0, len(axes)),
			ReasonCodes: []string{},
			Advice:      []string{},
		}
		minimum := Minimum(demand)
		for _, axis := range axes {
			check := Check{Axis: axis, Observed: capacity.Values.Value(axis), Minimum: minimum.Value(axis), Recommended: demand.Recommended.Value(axis)}
			switch {
			case check.Observed == nil:
				check.Status, check.ReasonCode = Unverified, "CAPACITY_UNDECLARED"
			case check.Minimum != nil && *check.Observed < comparisonMinimum(*check.Minimum, capacity.Origin):
				check.Status, check.ReasonCode = Fail, "CAPACITY_BELOW_MINIMUM"
			case check.Minimum == nil || slices.Contains(demand.UnverifiedAxes, axis):
				check.Status, check.ReasonCode = Unverified, "MODULE_CAPACITY_UNDECLARED"
			case check.Recommended != nil && *check.Observed < *check.Recommended:
				check.Status, check.ReasonCode = Warning, "CAPACITY_BELOW_RECOMMENDATION"
			default:
				check.Status, check.ReasonCode = Pass, "CAPACITY_PASS"
			}
			assessment.Checks = append(assessment.Checks, check)
			assessment.Overall = Overall(assessment.Overall, check.Status)
			if check.Status != Pass {
				assessment.ReasonCodes = append(assessment.ReasonCodes, check.ReasonCode)
			}
		}
		if hasResidentPolicy {
			verdict, reasons := evaluateResidentTotals(residentByNode[demand.NodeRef], capacity, *input.Policy)
			assessment.Overall = Overall(assessment.Overall, verdict)
			assessment.ReasonCodes = append(assessment.ReasonCodes, reasons...)
		}
		assessment.ReasonCodes = uniqueStrings(assessment.ReasonCodes)
		switch assessment.Overall {
		case Fail:
			assessment.Advice = []string{"reduce-workloads-on-node", "split-across-nodes"}
		case Unverified:
			assessment.Advice = []string{"complete-capacity-and-profile-facts"}
		case Warning:
			assessment.Advice = []string{"add-recommended-headroom"}
		}
		result.Nodes = append(result.Nodes, assessment)
		result.Overall = Overall(result.Overall, assessment.Overall)
	}
	if input.StoragePlan != nil {
		recommendation, err := RecommendStorage(*input.StoragePlan)
		if err != nil {
			return Assessment{}, err
		}
		result.StorageRecommendation = &recommendation
		result.Overall = Overall(result.Overall, recommendation.Status)
		if len(result.Nodes) > 0 {
			for _, evidence := range recommendation.Evidence {
				if slices.Contains(evidence.TargetRefs, recommendation.SelectedTarget) {
					return WithDataStorageChecks(result, map[string]Check{evidence.NodeRef: evidence.check()})
				}
			}
			return Assessment{}, fmt.Errorf("missing selected storage target")
		}
	}
	return result, nil
}

type residentTotals struct {
	residentRAM float64
	alwaysOn    int
	unknownLoad bool
	unknownRAM  bool
}

// aggregateResidentTotals computes resident RAM and always-on counts per node
// in a single pass over input.Modules (preserving exact input module iteration
// order for floating-point addition and deduplicating duplicate NodeRefs within
// one module to match slices.Contains(module.NodeRefs, nodeRef)).
func aggregateResidentTotals(modules []Module, nodeHint int) map[string]residentTotals {
	byNode := make(map[string]residentTotals, nodeHint)
	for _, module := range modules {
		if len(module.NodeRefs) == 0 {
			continue
		}
		var deltaRAM float64
		var deltaAlwaysOn int
		var modUnknownLoad, modUnknownRAM bool
		if module.Load == nil {
			modUnknownLoad = true
		} else {
			switch module.Load.Residency {
			case "always-on":
				deltaAlwaysOn = 1
				switch module.Load.Baseline {
				case "none", "idle-resident":
				case "active-resident":
					ram := 0.0
					hasRAM := false
					if module.Compute.Reservation.RAMGB != nil {
						ram = *module.Compute.Reservation.RAMGB
						hasRAM = true
					}
					for _, orthogonal := range module.OrthogonalReservations {
						if orthogonal.RAMGB != nil {
							ram += *orthogonal.RAMGB
							hasRAM = true
						}
					}
					if !hasRAM {
						modUnknownRAM = true
					} else {
						deltaRAM = ram
					}
				default:
					modUnknownLoad = true
				}
			case "on-demand", "scheduled":
				continue
			default:
				modUnknownLoad = true
			}
		}
		for i, nodeRef := range module.NodeRefs {
			if i > 0 && slices.Contains(module.NodeRefs[:i], nodeRef) {
				continue
			}
			tot := byNode[nodeRef]
			tot.alwaysOn += deltaAlwaysOn
			tot.residentRAM += deltaRAM
			tot.unknownLoad = tot.unknownLoad || modUnknownLoad
			tot.unknownRAM = tot.unknownRAM || modUnknownRAM
			byNode[nodeRef] = tot
		}
	}
	return byNode
}

// Resident limits exist only when supplied by CUE. Missing load or reservation
// facts remain unknown, but a known lower bound exceeding the host still fails.
func evaluateResidentTotals(totals residentTotals, capacity NodeCapacity, policy Policy) (Verdict, []string) {
	result := Pass
	var reasons []string
	if policy.HeadroomFactor != nil {
		if observed := capacity.Values.RAMGB; observed != nil && totals.residentRAM > *observed**policy.HeadroomFactor {
			return Fail, []string{"RESIDENT_LOAD_EXCEEDS_HOST"}
		}
		if capacity.Values.RAMGB == nil || totals.unknownRAM {
			result = Unverified
			reasons = append(reasons, "RESIDENT_BUDGET_UNDECLARED")
		}
	}
	if policy.MaxAlwaysOnPerCPU != nil {
		if observed := capacity.Values.CPUCores; observed != nil && float64(totals.alwaysOn) > *observed**policy.MaxAlwaysOnPerCPU {
			return Fail, []string{"RESIDENT_LOAD_EXCEEDS_HOST"}
		}
		if capacity.Values.CPUCores == nil {
			result = Unverified
			reasons = append(reasons, "CAPACITY_UNDECLARED")
		}
	}
	if totals.unknownLoad {
		result = Unverified
		reasons = append(reasons, "MODULE_LOAD_UNDECLARED")
	}
	return result, reasons
}
