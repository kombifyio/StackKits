package resolvedplan

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
)

const privilegedRouteOwnerDecisionReason = "privileged_route_owner_decision_required"

type PrivilegedRouteOwnerDecision struct {
	accessPolicyRefs []string

	// settlementRefs are every refused policy, uncapped and unfiltered: the
	// settlement of the stored intent must cover each of them at once.
	settlementRefs []string

	// retiredFields are the settings of the stored intent that a later release
	// retired, sorted. The settlement replaces them as well.
	retiredFields []string
}

// SettlementPolicyRefs returns every access policy the refusal names, sorted.
// A settlement replaces the stored intent only when it settles all of them.
func (e *PrivilegedRouteOwnerDecision) SettlementPolicyRefs() []string {
	return slices.Clone(e.settlementRefs)
}

func (e *PrivilegedRouteOwnerDecision) Error() string {
	return privilegedRouteOwnerDecisionReason + ": " + e.ActionableError().Message
}

func (e *PrivilegedRouteOwnerDecision) ActionableStatus() string { return "failed" }

func (e *PrivilegedRouteOwnerDecision) ActionableError() actionableerror.Contract {
	message := "A privileged access policy is not local-only and has no explicit owner opt-in."
	if len(e.accessPolicyRefs) > 0 {
		message = "Privileged access policies without owner opt-in: " + strings.Join(e.accessPolicyRefs, ", ") + "."
	}
	guidance := []string{
		"The owner can choose local-only administration, without opting in to remote access.",
		"Keeping public administration requires an explicit owner decision and a policy that enforces enrolled-device authentication and owner step-up for human access.",
		"Until the owner decides, the saved intent accepts only the settlement of these policies; every other change is refused.",
	}
	if len(e.retiredFields) > 0 {
		guidance = append(guidance, "The saved intent also holds settings this release has retired. The settlement replaces them too: remove lanStepDown from every access policy, then let `stackkit migrate --bootstrap-level` complete the settled StackSpec.")
	}
	detail := actionableerror.New("stackkit_command_failed", privilegedRouteOwnerDecisionReason, message, guidance, false)
	detail.AccessPolicyRefs = slices.Clone(e.accessPolicyRefs)
	return detail
}

// privilegedRouteOwnerDecision reports that privileged policies without the
// owner opt-in are what keeps spec from being accepted: with the opt-in alone
// it is CUE-valid. Settings a later release retired (lanStepDown and
// applicationDefault) hold no decision and do not hide that one; any other
// defect of the stored intent does.
func (v *CUEContractValidator) privilegedRouteOwnerDecision(definitionJSON []byte, spec StackSpecV2) *PrivilegedRouteOwnerDecision {
	current, retiredFields, err := stackspecmigration.WithoutRetiredSettings(spec)
	if err != nil {
		return nil
	}
	access, _ := current["access"].(map[string]any)
	if len(access) == 0 {
		return nil
	}
	lanBound, err := v.normalizeContract("access-lan-bound-privileges", "foundation.#AccessLANBoundPrivilegesV2")
	var privileges []string
	if err != nil || lanBound.Decode(&privileges) != nil {
		return nil
	}
	var diagnosticAccess map[string]any
	var refs, settlementRefs []string
	for ref, raw := range access {
		policy, _ := raw.(map[string]any)
		exposure, _ := policy["exposure"].(string)
		privilege, _ := policy["privilege"].(string)
		value, present := policy["ownerRemoteOptIn"]
		optIn, valid := value.(bool)
		if (exposure != "public" && exposure != "remote-private") || !slices.Contains(privileges, privilege) || (present && (!valid || optIn)) {
			continue
		}
		if diagnosticAccess == nil {
			diagnosticAccess = maps.Clone(access)
		}
		diagnosticPolicy := maps.Clone(policy)
		diagnosticPolicy["ownerRemoteOptIn"] = true
		diagnosticAccess[ref] = diagnosticPolicy
		settlementRefs = append(settlementRefs, ref)
		if actionableerror.IsAccessPolicyRef(ref) {
			refs = append(refs, ref)
		}
	}
	if diagnosticAccess == nil {
		return nil
	}
	diagnosticSpec := StackSpecV2(maps.Clone(current))
	diagnosticSpec["access"] = diagnosticAccess
	diagnosticJSON, err := json.Marshal(diagnosticSpec)
	if err != nil || requireSessionScopableDomain(diagnosticSpec) != nil {
		return nil
	}
	if err := v.validateContract("binding", "foundation.#KitSpecBinding", "{definition: "+string(definitionJSON)+", spec: "+string(diagnosticJSON)+"}"); err != nil {
		return nil
	}
	slices.Sort(refs)
	slices.Sort(settlementRefs)
	return &PrivilegedRouteOwnerDecision{
		accessPolicyRefs: refs[:min(actionableerror.MaxAccessPolicyRefs, len(refs))],
		settlementRefs:   settlementRefs,
		retiredFields:    retiredFields,
	}
}
