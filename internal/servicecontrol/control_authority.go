package servicecontrol

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/deploymentcontract"
	"github.com/kombifyio/stackkits/internal/extensions/coolify/platformdeploy"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

type runtimeAuthority struct {
	PlanHash            string
	ServiceContractHash string
	Services            map[string]serviceDefinition
}

// runtimeTarget is the resolved runtime of one declared service.
type runtimeTarget struct {
	Workspace     string
	CustodyDigest string
	Adapter       string
	RuntimeRef    string
	ComposePath   string
	ExternalID    string
	HTTPConfig    platformdeploy.HTTPConfig
}

func (c *Controller) authority() (runtimeAuthority, error) {
	var raw []byte
	if len(c.retainedPlan) > 0 {
		raw = c.retainedPlan
	} else {
		info, err := os.Lstat(c.planPath)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_unavailable", Message: "canonical ResolvedPlan is not a regular owner-custodied file"}
		}
		raw, err = os.ReadFile(c.planPath)
		if err != nil {
			return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_unavailable", Message: "read canonical ResolvedPlan: " + err.Error()}
		}
	}
	if _, err := resolvedplan.DecodeCanonicalPlan(raw); err != nil {
		return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_invalid", Message: "verify canonical ResolvedPlan: " + err.Error()}
	}
	if err := c.verifyPlan(raw); err != nil {
		return runtimeAuthority{}, &Error{ReasonCode: ReasonPlanChanged, Message: "canonical ResolvedPlan differs from the CUE-verified execution authority"}
	}
	return projectServiceAuthority(raw)
}

// ProjectPlanControls shares the controller projection with manifests built from
// an independently verified canonical ResolvedPlan. It does not authorize execution.
func ProjectPlanControls(raw []byte) (map[string][]Control, error) {
	authority, err := projectServiceAuthority(raw)
	if err != nil {
		return nil, err
	}
	controls := map[string][]Control{}
	for _, definition := range authority.Services {
		controls[definition.ModuleID] = append(controls[definition.ModuleID], definition)
	}
	for moduleID := range controls {
		sort.Slice(controls[moduleID], func(i, j int) bool { return controls[moduleID][i].Key < controls[moduleID][j].Key })
	}
	return controls, nil
}

func projectServiceAuthority(raw []byte) (runtimeAuthority, error) {
	var plan servicePlanProjection
	if json.Unmarshal(raw, &plan) != nil || !cursorPattern.MatchString(plan.PlanHash) {
		return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_invalid", Message: "canonical ResolvedPlan has no valid planHash"}
	}
	declared := make([]serviceDefinition, 0)
	for _, module := range plan.Modules {
		for _, definition := range module.ServiceControls {
			definition.ModuleID = module.ID
			declared = append(declared, definition)
		}
	}
	definitions := make([]serviceDefinition, 0)
	services := map[string]serviceDefinition{}
	serviceRefs := map[string]struct{}{}
	componentRefs := map[string]struct{}{}
	for _, candidates := range [][]serviceDefinition{declared, plan.applicationServiceControls(declared)} {
		for _, candidate := range candidates {
			definition, err := normalizeServiceDefinition(candidate)
			if err != nil {
				return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_invalid", Message: err.Error()}
			}
			if _, duplicate := services[definition.Key]; duplicate {
				return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_invalid", Message: "canonical ResolvedPlan controls a service more than once"}
			}
			if _, duplicate := serviceRefs[definition.ServiceRef]; duplicate {
				return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_invalid", Message: "canonical ResolvedPlan controls a service endpoint more than once"}
			}
			for _, componentRef := range definition.ComponentRefs {
				componentIdentity := definition.RuntimeRef + "\x00" + componentRef
				if _, duplicate := componentRefs[componentIdentity]; duplicate {
					return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_invalid", Message: "canonical ResolvedPlan assigns a runtime component more than once"}
				}
				componentRefs[componentIdentity] = struct{}{}
			}
			services[definition.Key] = definition
			serviceRefs[definition.ServiceRef] = struct{}{}
			definitions = append(definitions, definition)
		}
	}
	sort.Slice(definitions, func(i, j int) bool { return definitions[i].Key < definitions[j].Key })
	hash, err := serviceContractHash(definitions)
	if err != nil {
		return runtimeAuthority{}, &Error{ReasonCode: "resolved_plan_invalid", Message: "hash service controls: " + err.Error()}
	}
	return runtimeAuthority{PlanHash: plan.PlanHash, ServiceContractHash: hash, Services: services}, nil
}

func normalizeServiceDefinition(candidate serviceDefinition) (serviceDefinition, error) {
	rawKey, rawServiceRef, rawAdapter, rawRuntimeRef := candidate.Key, candidate.ServiceRef, candidate.Adapter, candidate.RuntimeRef
	candidate.Key = strings.TrimSpace(candidate.Key)
	candidate.ServiceRef = strings.TrimSpace(candidate.ServiceRef)
	candidate.Adapter = strings.TrimSpace(candidate.Adapter)
	candidate.RuntimeRef = strings.TrimSpace(candidate.RuntimeRef)
	if candidate.Key != rawKey || candidate.Key != normalizeServiceKey(candidate.Key) || candidate.ServiceRef != rawServiceRef ||
		candidate.Adapter != rawAdapter || candidate.RuntimeRef != rawRuntimeRef {
		return serviceDefinition{}, errors.New("canonical ResolvedPlan has a non-canonical service-control identity")
	}
	if !contractIDPattern.MatchString(candidate.Key) || !contractIDPattern.MatchString(candidate.ServiceRef) || !contractIDPattern.MatchString(candidate.RuntimeRef) {
		return serviceDefinition{}, errors.New("canonical ResolvedPlan has an invalid service-control identity")
	}
	if candidate.Adapter != "compose" && candidate.Adapter != "coolify" && candidate.Adapter != applicationComposeAdapter {
		return serviceDefinition{}, errors.New("canonical ResolvedPlan has an unsupported service-control adapter")
	}
	componentRefs, err := normalizedContractIDs(candidate.ComponentRefs)
	if err != nil {
		return serviceDefinition{}, fmt.Errorf("canonical ResolvedPlan service %s components: %w", candidate.Key, err)
	}
	actions, err := normalizedActions(candidate.AllowedActions)
	if err != nil {
		return serviceDefinition{}, fmt.Errorf("canonical ResolvedPlan service %s actions: %w", candidate.Key, err)
	}
	if candidate.Critical && slices.Contains(actions, ActionStop) {
		return serviceDefinition{}, fmt.Errorf("canonical ResolvedPlan critical service %s allows stop", candidate.Key)
	}
	candidate.ComponentRefs, candidate.AllowedActions = componentRefs, actions
	return candidate, nil
}

func normalizedContractIDs(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, errors.New("must not be empty")
	}
	result := append([]string(nil), values...)
	for index := range result {
		trimmed := strings.TrimSpace(result[index])
		if trimmed != result[index] {
			return nil, errors.New("contains a non-canonical component reference")
		}
		result[index] = trimmed
		if !contractIDPattern.MatchString(result[index]) {
			return nil, errors.New("contains an invalid component reference")
		}
	}
	sort.Strings(result)
	for index := 1; index < len(result); index++ {
		if result[index] == result[index-1] {
			return nil, errors.New("contains a duplicate component reference")
		}
	}
	return result, nil
}

func normalizedActions(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, errors.New("must not be empty")
	}
	allowed := map[string]struct{}{ActionStart: {}, ActionStop: {}, ActionRestart: {}, ActionLogs: {}}
	result := append([]string(nil), values...)
	for index := range result {
		trimmed := strings.TrimSpace(result[index])
		if trimmed != result[index] {
			return nil, errors.New("contains a non-canonical action")
		}
		result[index] = trimmed
		if _, ok := allowed[result[index]]; !ok {
			return nil, errors.New("contains an unsupported action")
		}
	}
	sort.Strings(result)
	for index := 1; index < len(result); index++ {
		if result[index] == result[index-1] {
			return nil, errors.New("contains a duplicate action")
		}
	}
	return result, nil
}

func serviceContractHash(definitions []serviceDefinition) (string, error) {
	payload, err := json.Marshal(struct {
		APIVersion string              `json:"apiVersion"`
		Services   []serviceDefinition `json:"services"`
	}{APIVersion: "stackkit.service-control/v2", Services: definitions})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func (c *Controller) runtimeTarget(definition serviceDefinition, authority runtimeAuthority) (runtimeTarget, error) {
	custodyDigest := ""
	if definition.Adapter == applicationComposeAdapter || definition.Adapter == "coolify" {
		project := "stackkit-" + definition.RuntimeRef
		present, err := deploymentcontract.HasOwnerHostDeployment(c.workspace, project)
		if err != nil {
			return runtimeTarget{}, err
		}
		if present {
			state, err := deploymentcontract.LoadOwnerHostDeployment(c.workspace, project)
			if err != nil {
				return runtimeTarget{}, err
			}
			custodyDigest = hostDeploymentDigest(state)
			wanted := definition.Adapter
			if b := state.PlanBinding; b != nil {
				if b.PlanHash != authority.PlanHash || b.ServiceContractHash != authority.ServiceContractHash ||
					b.ServiceKey != definition.Key || b.RuntimeRef != definition.RuntimeRef || b.SourceAdapter != definition.Adapter || b.ArtifactDigest != state.ArtifactDigest {
					return runtimeTarget{}, &Error{ReasonCode: ReasonPlanChanged, Message: "service control differs from the signed manager/applied-plan binding"}
				}
			}
			if wanted == applicationComposeAdapter {
				wanted = standaloneComposeRuntimeAdapter
			}
			if err := deploymentcontract.RequireHostDeploymentManager(state, wanted); err != nil {
				return runtimeTarget{}, &Error{ReasonCode: "workload_manager_conflict", Message: err.Error()}
			}
		}
	}
	if definition.Adapter == "compose" || definition.Adapter == applicationComposeAdapter {
		path := filepath.Join(c.workspace, ".stackkit", "runtime", definition.RuntimeRef, "compose.yaml")
		if definition.Adapter == applicationComposeAdapter {
			path = applicationComposePath(c.workspace, definition.RuntimeRef)
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return runtimeTarget{}, &Error{ReasonCode: ReasonRuntimeUnavailable, Retryable: true, Message: "declared Compose runtime is unavailable"}
		}
		return runtimeTarget{Adapter: definition.Adapter, RuntimeRef: definition.RuntimeRef, ComposePath: filepath.Clean(path)}, nil
	}
	if definition.Adapter == "coolify" {
		cfg, ref, err := nativehost.LoadOwnedCoolifyServiceConfig(context.Background(), c.workspace, "stackkit-"+definition.RuntimeRef)
		if err != nil {
			return runtimeTarget{}, err
		}
		return runtimeTarget{Workspace: c.workspace, CustodyDigest: custodyDigest, Adapter: definition.Adapter, RuntimeRef: definition.RuntimeRef, ExternalID: ref.ExternalID, HTTPConfig: cfg}, nil
	}
	return runtimeTarget{}, &Error{ReasonCode: ReasonRuntimeUnavailable, Message: "service control has no runtime owner for adapter " + strconv.Quote(definition.Adapter)}
}

func normalizeServiceKey(value string) string { return strings.ToLower(strings.TrimSpace(value)) }
