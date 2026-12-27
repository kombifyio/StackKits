package applicationlifecycle

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// ContractFromResolvedPlan returns the only lifecycle contract runtimes may
// consume. The selected application and package are read from the compiled,
// authority-bound projection.
func ContractFromResolvedPlan(plan resolvedplan.ResolvedPlan, workloadRef string) (Contract, error) {
	if !contractIDPattern.MatchString(workloadRef) {
		return Contract{}, errors.New("application lifecycle workload reference is invalid")
	}
	contracts, err := ContractsFromResolvedPlan(plan)
	if err != nil {
		return Contract{}, err
	}
	for _, contract := range contracts {
		if contract.WorkloadRef == workloadRef {
			return contract, nil
		}
	}
	return Contract{}, fmt.Errorf("ResolvedPlan has no lifecycle for application workload %q", workloadRef)
}

// ContractsFromResolvedPlan returns the complete, deterministically ordered
// application lifecycle projection from one verified canonical ResolvedPlan.
func ContractsFromResolvedPlan(plan resolvedplan.ResolvedPlan) ([]Contract, error) {
	planHash, ok := plan["planHash"].(string)
	if !ok || !digestPattern.MatchString(planHash) {
		return nil, errors.New("application lifecycle requires a canonical ResolvedPlan hash")
	}
	raw, ok := plan["applicationLifecycles"].([]any)
	if !ok {
		return nil, errors.New("ResolvedPlan applicationLifecycles is missing")
	}
	contracts := make([]Contract, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for index, item := range raw {
		object, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("ResolvedPlan applicationLifecycles[%d] is not an object", index)
		}
		contract, err := decodeContract(object, planHash)
		if err != nil {
			return nil, fmt.Errorf("decode ResolvedPlan applicationLifecycles[%d]: %w", index, err)
		}
		if _, duplicate := seen[contract.WorkloadRef]; duplicate {
			return nil, fmt.Errorf("ResolvedPlan has duplicate lifecycle for application workload %q", contract.WorkloadRef)
		}
		seen[contract.WorkloadRef] = struct{}{}
		contracts = append(contracts, contract)
	}
	sort.Slice(contracts, func(i, j int) bool {
		return contracts[i].WorkloadRef < contracts[j].WorkloadRef
	})
	return contracts, nil
}

func decodeContract(object map[string]any, planHash string) (Contract, error) {
	contract := Contract{PlanHash: planHash}
	var (
		ok  bool
		err error
	)
	if contract.WorkloadRef, ok = object["workloadRef"].(string); !ok || !contractIDPattern.MatchString(contract.WorkloadRef) {
		return Contract{}, errors.New("resolved application lifecycle workloadRef is invalid")
	}
	if id, _ := object["id"].(string); id != contract.WorkloadRef {
		return Contract{}, errors.New("resolved application lifecycle identity differs from workloadRef")
	}
	if contract.PackageRef, ok = object["packageRef"].(string); !ok || !contractIDPattern.MatchString(contract.PackageRef) {
		return Contract{}, errors.New("resolved application lifecycle packageRef is invalid")
	}
	if contract.Version, ok = object["version"].(string); !ok || strings.TrimSpace(contract.Version) == "" {
		return Contract{}, errors.New("resolved application lifecycle version is invalid")
	}
	if contract.ContractHash, ok = object["contractHash"].(string); !ok || !digestPattern.MatchString(contract.ContractHash) {
		return Contract{}, errors.New("resolved application lifecycle contractHash is invalid")
	}
	delivery, ok := object["delivery"].(map[string]any)
	if !ok {
		return Contract{}, errors.New("resolved application lifecycle delivery authority is invalid")
	}
	if contract.Delivery.Kind, ok = delivery["kind"].(string); !ok {
		return Contract{}, errors.New("resolved application lifecycle delivery kind is invalid")
	}
	switch contract.Delivery.Kind {
	case "stackkit", "external-control-plane":
		if len(delivery) != 1 {
			return Contract{}, errors.New("resolved application lifecycle delivery contains undeclared authority")
		}
	case "application-adapter", "selected-paas":
		if contract.Delivery.AdapterRef, ok = delivery["adapterRef"].(string); !ok ||
			!contractIDPattern.MatchString(contract.Delivery.AdapterRef) {
			return Contract{}, errors.New("resolved application lifecycle delivery adapterRef is invalid")
		}
	default:
		return Contract{}, errors.New("resolved application lifecycle delivery kind is invalid")
	}
	if contract.Delivery.Kind == "application-adapter" || contract.Delivery.Kind == "selected-paas" {
		capabilities, valid := delivery["capabilities"].(map[string]any)
		if !valid {
			return Contract{}, errors.New("resolved application lifecycle delivery capabilities are invalid")
		}
		readCapability := func(name string) (bool, error) {
			value, exists := capabilities[name]
			if !exists {
				return false, fmt.Errorf("resolved application lifecycle delivery capability %q is missing", name)
			}
			result, valid := value.(bool)
			if !valid {
				return false, fmt.Errorf("resolved application lifecycle delivery capability %q is invalid", name)
			}
			return result, nil
		}
		decodedCapabilities := DeliveryCapabilities{}
		if decodedCapabilities.Deployment, err = readCapability("deployment"); err != nil {
			return Contract{}, err
		}
		if decodedCapabilities.RouteTLS, err = readCapability("routeTLS"); err != nil {
			return Contract{}, err
		}
		if decodedCapabilities.StatusEvidence, err = readCapability("statusEvidence"); err != nil {
			return Contract{}, err
		}
		if decodedCapabilities.BackupRestore, err = readCapability("backupRestore"); err != nil {
			return Contract{}, err
		}
		if len(capabilities) != 4 {
			return Contract{}, errors.New("resolved application lifecycle delivery capabilities contain undeclared authority")
		}
		if len(delivery) != 3 {
			return Contract{}, errors.New("resolved application lifecycle delivery contains undeclared authority")
		}
		contract.Delivery.Capabilities = &decodedCapabilities
	}

	lifecycle, ok := object["lifecycle"].(map[string]any)
	if !ok {
		return Contract{}, errors.New("resolved application lifecycle body is invalid")
	}
	if raw, exists := lifecycle["adoption"]; exists {
		body, err := json.Marshal(raw)
		if err != nil {
			return Contract{}, err
		}
		var adoption AdoptionContract
		if err := json.Unmarshal(body, &adoption); err != nil || !IsSupportedAdoptionProfile(adoption.ProfileRef) || !digestPattern.MatchString(adoption.ImageDigest) {
			return Contract{}, errors.New("resolved application adoption contract is invalid")
		}
		contract.Adoption = &adoption
	}
	stages, ok := lifecycle["stages"].(map[string]any)
	if !ok || len(stages) < len(requiredStages) || len(stages) > len(requiredStages)+len(optionalStages) {
		return Contract{}, errors.New("resolved application lifecycle must contain the seven standard stages and only the admitted optional stages")
	}
	contract.Stages = make(map[string]StageContract, len(stages))
	for name := range stages {
		if _, required := requiredStages[name]; required {
			continue
		}
		if _, optional := optionalStages[name]; !optional {
			return Contract{}, fmt.Errorf("resolved application lifecycle stage %q is unknown", name)
		}
	}
	for name := range requiredStages {
		rawStage, ok := stages[name].(map[string]any)
		if !ok {
			return Contract{}, fmt.Errorf("resolved application lifecycle stage %q is missing", name)
		}
		stage, err := decodeStage(name, rawStage)
		if err != nil {
			return Contract{}, err
		}
		contract.Stages[name] = stage
	}
	for name := range optionalStages {
		rawStage, ok := stages[name]
		if !ok {
			continue
		}
		object, ok := rawStage.(map[string]any)
		if !ok {
			return Contract{}, fmt.Errorf("resolved application lifecycle stage %q is invalid", name)
		}
		stage, err := decodeStage(name, object)
		if err != nil {
			return Contract{}, err
		}
		contract.Stages[name] = stage
	}
	return contract, nil
}

func decodeStage(name string, object map[string]any) (StageContract, error) {
	stage := StageContract{Name: name}
	if actual, _ := object["name"].(string); actual != name {
		return StageContract{}, fmt.Errorf("resolved application lifecycle stage %q has a mismatched name", name)
	}
	var err error
	if stage.Operations, err = stringList(object["operations"]); err != nil || len(stage.Operations) == 0 {
		return StageContract{}, fmt.Errorf("resolved application lifecycle stage %q operations are invalid", name)
	}
	if stage.Phases, err = stringList(object["phases"]); err != nil || len(stage.Phases) == 0 {
		return StageContract{}, fmt.Errorf("resolved application lifecycle stage %q phases are invalid", name)
	}
	if stage.Evidence, err = stringList(object["evidence"]); err != nil || len(stage.Evidence) == 0 {
		return StageContract{}, fmt.Errorf("resolved application lifecycle stage %q evidence is invalid", name)
	}
	var ok bool
	if stage.Mutation, ok = object["mutation"].(bool); !ok {
		return StageContract{}, fmt.Errorf("resolved application lifecycle stage %q mutation is invalid", name)
	}
	if stage.Destructive, ok = object["destructive"].(bool); !ok {
		return StageContract{}, fmt.Errorf("resolved application lifecycle stage %q destructive is invalid", name)
	}
	if stage.OwnerApproval, ok = object["ownerApproval"].(bool); !ok {
		return StageContract{}, fmt.Errorf("resolved application lifecycle stage %q ownerApproval is invalid", name)
	}
	return stage, nil
}

func validateContract(contract Contract) error {
	if !contractIDPattern.MatchString(contract.WorkloadRef) || !contractIDPattern.MatchString(contract.PackageRef) ||
		!digestPattern.MatchString(contract.PlanHash) || !digestPattern.MatchString(contract.ContractHash) ||
		strings.TrimSpace(contract.Version) == "" || len(contract.Stages) < len(requiredStages) || len(contract.Stages) > len(requiredStages)+len(optionalStages) {
		return errors.New("application lifecycle contract is incomplete")
	}
	switch contract.Delivery.Kind {
	case "stackkit", "external-control-plane":
		if contract.Delivery.AdapterRef != "" || contract.Delivery.Capabilities != nil {
			return errors.New("application lifecycle delivery contract is invalid")
		}
	case "application-adapter", "selected-paas":
		if !contractIDPattern.MatchString(contract.Delivery.AdapterRef) || contract.Delivery.Capabilities == nil {
			return errors.New("application lifecycle delivery contract is invalid")
		}
	default:
		return errors.New("application lifecycle delivery contract is invalid")
	}
	for name := range requiredStages {
		if stage, ok := contract.Stages[name]; !ok || stage.Name != name ||
			len(stage.Operations) == 0 || len(stage.Phases) == 0 {
			return fmt.Errorf("application lifecycle contract stage %q is incomplete", name)
		}
	}
	for name, stage := range contract.Stages {
		if _, required := requiredStages[name]; required {
			continue
		}
		if _, optional := optionalStages[name]; !optional {
			return fmt.Errorf("application lifecycle contract stage %q is unknown", name)
		}
		if stage.Name != name || len(stage.Operations) == 0 || len(stage.Phases) == 0 {
			return fmt.Errorf("application lifecycle contract stage %q is incomplete", name)
		}
	}
	return nil
}

func stringList(value any) ([]string, error) {
	raw, ok := value.([]any)
	if !ok {
		return nil, errors.New("value is not a list")
	}
	result := make([]string, len(raw))
	for index, item := range raw {
		text, ok := item.(string)
		if !ok || strings.TrimSpace(text) == "" {
			return nil, errors.New("list contains an invalid string")
		}
		result[index] = text
	}
	return result, nil
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
