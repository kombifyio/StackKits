package architecturev2renderer

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

type federationRuntimeExecutorPlan struct {
	StackID                        string                     `json:"stackId"`
	Kit                            executorBundleKit          `json:"kit"`
	Sites                          []executorBundleSite       `json:"sites"`
	ModuleTargets                  []executorBundleTarget     `json:"moduleTargets"`
	ModuleCapabilities             []executorBundleCapability `json:"moduleCapabilities"`
	ControlPlane                   executorBundleControlPlane `json:"controlPlane"`
	FederationLinkPolicy           json.RawMessage            `json:"federationLinkPolicy,omitempty"`
	FederationControlActions       json.RawMessage            `json:"federationControlActions,omitempty"`
	FederationBackupPolicy         json.RawMessage            `json:"federationBackupPolicy,omitempty"`
	FederationObservability        json.RawMessage            `json:"federationObservability,omitempty"`
	FederationLinkRequirements     json.RawMessage            `json:"federationLinkRequirements,omitempty"`
	ExternalFederationLinkBindings json.RawMessage            `json:"externalFederationLinkBindings,omitempty"`
}

func (federationRuntimeExecutorPlan) executorContractPlanMarker() {}

func decodeFederationRuntimeExecutorPlan(raw []byte, path string, spec executorContractBundleSpec) (executorContractPlan, error) {
	var plan federationRuntimeExecutorPlan
	if err := decodeStrict(raw, &plan); err != nil {
		return nil, wrap(ErrInvalidPlan, path, "decode exact Federation executor contract", err)
	}
	if err := validateExecutorContractPlanCommon(plan.StackID, plan.Kit, plan.Sites, plan.ModuleTargets, plan.ModuleCapabilities, plan.ControlPlane, spec, path); err != nil {
		return nil, err
	}
	projections := map[string]json.RawMessage{
		federationLinkModuleID:          plan.FederationLinkPolicy,
		federationControlAgentModuleID:  plan.FederationControlActions,
		federationBackupModuleID:        plan.FederationBackupPolicy,
		federationObservabilityModuleID: plan.FederationObservability,
	}
	for moduleID, projection := range projections {
		if moduleID == spec.moduleID {
			if len(projection) == 0 {
				return nil, fail(ErrInvalidPlan, path, "Federation module %q lacks its exact typed projection", moduleID)
			}
			if err := validateTypedFederationProjection(moduleID, projection, plan.Sites, plan.ControlPlane, path); err != nil {
				return nil, err
			}
			continue
		}
		if len(projection) != 0 {
			return nil, fail(ErrInvalidPlan, path, "Federation module %q received authority owned by %q", spec.moduleID, moduleID)
		}
	}
	if spec.moduleID == federationLinkModuleID {
		if err := validateFederationLinkExecutorProjection(plan, path); err != nil {
			return nil, err
		}
	} else if len(plan.FederationLinkRequirements) != 0 || len(plan.ExternalFederationLinkBindings) != 0 {
		return nil, fail(ErrInvalidPlan, path, "non-link Federation module received the external link projection")
	}
	return plan, nil
}

func projectFederationLinkForInstance(decoded executorContractPlan, unit RenderUnit, path string) (executorContractPlan, error) {
	plan, ok := decoded.(federationRuntimeExecutorPlan)
	if !ok {
		return nil, fail(ErrInvalidPlan, path+".planInputs", "federation-link decoder returned an unexpected plan type")
	}
	siteRef, hasSite := unit.SiteRef()
	nodeRef, hasNode := unit.NodeRef()
	if !hasSite || !hasNode {
		return nil, fail(ErrInvalidPlan, path+".instances", "federation-link runtime requires one exact Site/node instance")
	}
	var target *executorBundleTarget
	for index := range plan.ModuleTargets {
		if plan.ModuleTargets[index].ID == nodeRef && plan.ModuleTargets[index].SiteRef == siteRef {
			if target != nil {
				return nil, fail(ErrDuplicate, path+".moduleTargets", "federation-link instance target is duplicated")
			}
			copy := plan.ModuleTargets[index]
			target = &copy
		}
	}
	if target == nil {
		return nil, fail(ErrInvalidPlan, path+".moduleTargets", "federation-link instance is outside compiler-owned targets")
	}
	plan.ModuleTargets = []executorBundleTarget{*target}
	return plan, nil
}

func validateFederationLinkExecutorProjection(plan federationRuntimeExecutorPlan, path string) error {
	if len(plan.FederationLinkRequirements) == 0 || len(plan.ExternalFederationLinkBindings) == 0 {
		return fail(ErrInvalidPlan, path, "Federation link executor requires both requirement and external binding projections")
	}
	var requirements map[string]map[string]any
	if err := json.Unmarshal(plan.FederationLinkRequirements, &requirements); err != nil {
		return wrap(ErrInvalidPlan, path+".federationLinkRequirements", "decode closed federation link requirements", err)
	}
	if len(requirements) != 1 {
		return fail(ErrInvalidPlan, path+".federationLinkRequirements", "must contain exactly the inter-site-link requirement")
	}
	requirement, ok := requirements[federationLinkCapability]
	if !ok {
		return fail(ErrInvalidPlan, path+".federationLinkRequirements", "must contain the inter-site-link requirement")
	}
	allowedRequirement := map[string]struct{}{
		"apiVersion": {}, "kind": {}, "stackId": {}, "capabilityRef": {}, "contractOwnerRef": {}, "capabilityContractHash": {},
		"homeSiteRefs": {}, "cloudSiteRefs": {}, "targetNodes": {}, "bridgeContractHash": {}, "policy": {}, "specHash": {}, "requirementsHash": {},
	}
	for key := range requirement {
		if _, allowed := allowedRequirement[key]; !allowed {
			return fail(ErrInvalidPlan, path+".federationLinkRequirements.inter-site-link."+key, "field is outside the closed federation link requirement")
		}
	}
	if requirement["apiVersion"] != "stackkit.federation-link-requirement/v1" || requirement["kind"] != "FederationLinkRequirement" || requirement["stackId"] != plan.StackID || requirement["capabilityRef"] != federationLinkCapability {
		return fail(ErrInvalidPlan, path+".federationLinkRequirements.inter-site-link", "identity does not match the exact executor contract")
	}
	capabilityContractHash := ""
	for _, capability := range plan.ModuleCapabilities {
		if capability.ID == federationLinkCapability {
			capabilityContractHash = capability.ContractHash
			break
		}
	}
	if requirement["contractOwnerRef"] != "stackkits-federation-link" || requirement["capabilityContractHash"] != capabilityContractHash {
		return fail(ErrInvalidPlan, path+".federationLinkRequirements.inter-site-link.contractOwnerRef", "requirement is outside the selected federation-link authority")
	}
	wantHash, err := resolvedplan.ComputeFederationLinkRequirementHash(resolvedplan.FederationLinkRequirement(requirement))
	if err != nil || requirement["requirementsHash"] != wantHash {
		return fail(ErrInvalidPlan, path+".federationLinkRequirements.inter-site-link.requirementsHash", "does not match the canonical requirement body")
	}
	wantHome, wantCloud := []string{}, []string{}
	for _, site := range plan.Sites {
		if site.Kind == "home" {
			wantHome = append(wantHome, site.ID)
		}
		if site.Kind == "cloud" {
			wantCloud = append(wantCloud, site.ID)
		}
	}
	wantTargets := make([]map[string]any, 0, len(plan.ModuleTargets))
	for _, target := range plan.ModuleTargets {
		wantTargets = append(wantTargets, map[string]any{"siteRef": target.SiteRef, "nodeRef": target.ID})
	}
	for field, want := range map[string]any{"homeSiteRefs": wantHome, "cloudSiteRefs": wantCloud} {
		haveJSON, _ := json.Marshal(requirement[field])
		wantJSON, _ := json.Marshal(want)
		if !bytes.Equal(haveJSON, wantJSON) {
			return fail(ErrInvalidPlan, path+".federationLinkRequirements.inter-site-link."+field, "widens or mismatches the exact module target scope")
		}
	}
	var linkPolicy federationLinkPolicyProjection
	if err := decodeStrict(plan.FederationLinkPolicy, &linkPolicy); err != nil {
		return wrap(ErrInvalidPlan, path+".federationLinkPolicy", "decode exact federation link policy", err)
	}
	wantPolicy := map[string]any{
		"defaultDeny": true, "initiation": "home-outbound", "trafficMode": linkPolicy.Overlay.TrafficMode,
		"routeScope": "declared-flows-only", "allowDefaultRoute": false, "allowBroadLAN": false,
		"credentialCustody": "external", "fabricLifecycle": "external",
	}
	havePolicyJSON, _ := json.Marshal(requirement["policy"])
	wantPolicyJSON, _ := json.Marshal(wantPolicy)
	if !bytes.Equal(havePolicyJSON, wantPolicyJSON) {
		return fail(ErrInvalidPlan, path+".federationLinkRequirements.inter-site-link.policy", "widens or contradicts the exact federation link policy")
	}
	requirementTargets, ok := requirement["targetNodes"].([]any)
	if !ok || len(requirementTargets) == 0 {
		return fail(ErrInvalidPlan, path+".federationLinkRequirements.inter-site-link.targetNodes", "must carry the compiler-owned Site/node target pairs")
	}
	requirementTargetIDs := make(map[string]struct{}, len(requirementTargets))
	for index, rawTarget := range requirementTargets {
		target, ok := rawTarget.(map[string]any)
		nodeRef, nodeOK := target["nodeRef"].(string)
		siteRef, siteOK := target["siteRef"].(string)
		if !ok || !nodeOK || !siteOK || siteRef == "" || nodeRef == "" {
			return fail(ErrInvalidPlan, fmt.Sprintf("%s.federationLinkRequirements.inter-site-link.targetNodes[%d]", path, index), "must be an exact Site/node pair")
		}
		if _, duplicate := requirementTargetIDs[nodeRef]; duplicate {
			return fail(ErrDuplicate, fmt.Sprintf("%s.federationLinkRequirements.inter-site-link.targetNodes[%d].nodeRef", path, index), "federation target node is duplicated")
		}
		requirementTargetIDs[nodeRef] = struct{}{}
	}
	for index, member := range plan.ControlPlane.Members {
		if _, exists := requirementTargetIDs[member]; !exists {
			return fail(ErrInvalidPlan, fmt.Sprintf("%s.controlPlane.members[%d]", path, index), "control member is outside the exact federation target closure")
		}
	}
	if len(plan.ModuleTargets) > 1 {
		haveJSON, _ := json.Marshal(requirementTargets)
		wantJSON, _ := json.Marshal(wantTargets)
		if !bytes.Equal(haveJSON, wantJSON) {
			return fail(ErrInvalidPlan, path+".federationLinkRequirements.inter-site-link.targetNodes", "widens or mismatches the exact module target scope")
		}
	} else {
		localJSON, _ := json.Marshal(wantTargets[0])
		localMatches := 0
		for _, rawTarget := range requirementTargets {
			targetJSON, _ := json.Marshal(rawTarget)
			if bytes.Equal(targetJSON, localJSON) {
				localMatches++
			}
		}
		if localMatches != 1 {
			return fail(ErrInvalidPlan, path+".federationLinkRequirements.inter-site-link.targetNodes", "does not contain the exact node-local instance target")
		}
	}
	var bindings map[string]map[string]any
	if err := json.Unmarshal(plan.ExternalFederationLinkBindings, &bindings); err != nil {
		return wrap(ErrInvalidPlan, path+".externalFederationLinkBindings", "decode closed external federation link bindings", err)
	}
	if len(bindings) == 0 {
		return nil
	}
	if len(bindings) != 1 {
		return fail(ErrInvalidPlan, path+".externalFederationLinkBindings", "must contain only the exact inter-site-link binding")
	}
	binding, ok := bindings[federationLinkCapability]
	if !ok {
		return fail(ErrInvalidPlan, path+".externalFederationLinkBindings", "contains no exact inter-site-link binding")
	}
	allowedBinding := map[string]struct{}{
		"apiVersion": {}, "kind": {}, "bindingRef": {}, "fabricRef": {}, "custodyAttestationRef": {}, "stackId": {}, "capabilityRef": {},
		"contractOwnerRef": {}, "capabilityContractHash": {}, "homeSiteRefs": {}, "cloudSiteRefs": {}, "targetNodes": {}, "bridgeContractHash": {},
		"requirementsHash": {}, "stackkitsVersion": {}, "candidateDigest": {}, "specHash": {}, "issuedAt": {}, "bindingHash": {},
	}
	for key := range binding {
		if _, allowed := allowedBinding[key]; !allowed {
			return fail(ErrInvalidPlan, path+".externalFederationLinkBindings.inter-site-link."+key, "field is outside the closed external federation link binding")
		}
	}
	for _, field := range []string{"stackId", "capabilityRef", "contractOwnerRef", "capabilityContractHash", "homeSiteRefs", "cloudSiteRefs", "targetNodes", "bridgeContractHash", "requirementsHash", "specHash"} {
		haveJSON, _ := json.Marshal(binding[field])
		wantJSON, _ := json.Marshal(requirement[field])
		if !bytes.Equal(haveJSON, wantJSON) {
			return fail(ErrInvalidPlan, path+".externalFederationLinkBindings.inter-site-link."+field, "does not exactly match the provider-free requirement")
		}
	}
	wantBindingHash, err := resolvedplan.ComputeExternalFederationLinkBindingHash(resolvedplan.ExternalFederationLinkBinding(binding))
	if err != nil || binding["bindingHash"] != wantBindingHash {
		return fail(ErrInvalidPlan, path+".externalFederationLinkBindings.inter-site-link.bindingHash", "does not match the canonical binding body")
	}
	if err := resolvedplan.ValidateExternalFederationLinkBinding(
		resolvedplan.ExternalFederationLinkBinding(binding),
		resolvedplan.FederationLinkRequirement(requirement),
	); err != nil {
		return wrap(ErrInvalidPlan, path+".externalFederationLinkBindings.inter-site-link", "binding violates the closed external custody contract", err)
	}
	return nil
}
