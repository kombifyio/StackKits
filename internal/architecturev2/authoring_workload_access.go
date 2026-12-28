package architecturev2

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// An external API binding delegates every delivery to its runtime owner.
// A missing endpoint on a container or mixed-delivery alternative is still an error.
func externalControlPlaneOnly(alternative map[string]any) bool {
	runtime, _ := alternative["runtime"].(map[string]any)
	return slices.Equal(planStrings(runtime["allowedKinds"]), []string{"external"}) &&
		slices.Equal(planStrings(runtime["allowedDeliveries"]), []string{"external-control-plane"}) &&
		len(planStrings(runtime["allowedAdapterRefs"])) == 0
}

func selectedWorkloadServiceEndpoint(module, alternative map[string]any) map[string]any {
	route, _ := alternative["route"].(map[string]any)
	units, _ := module["renderUnits"].([]any)
	for _, raw := range units {
		unit, _ := raw.(map[string]any)
		endpoints, _ := unit["serviceEndpoints"].([]any)
		for _, rawEndpoint := range endpoints {
			endpoint, _ := rawEndpoint.(map[string]any)
			if endpoint["serviceRef"] == route["serviceRef"] && endpoint["healthRef"] == route["healthRef"] {
				return endpoint
			}
		}
	}
	return nil
}

// workloadContractHoldsNoData reports whether a workload contract declares an
// explicit, empty dataClasses list.
func workloadContractHoldsNoData(contract map[string]any) bool {
	classes, declared := contract["dataClasses"].([]any)
	return declared && len(classes) == 0
}

const (
	InitialRouteAutomatic   = "automatic"
	InitialRouteNone        = "none"
	InitialRouteUnsupported = "unsupported"
)

// PrivateRemoteAccessCapability is the kit capability of a home whose
// applications enrolled devices also reach away from home.
const PrivateRemoteAccessCapability = "private-remote-access"

// InitialRouteSupport describes whether a kit's automatic initial route
// template is compatible with a workload alternative's catalog endpoint.
type InitialRouteSupport struct {
	Status            string   `json:"status"`
	Exposure          string   `json:"exposure,omitempty"`
	AllowedExposures  []string `json:"allowedExposures,omitempty"`
	Protocol          string   `json:"protocol,omitempty"`
	AllowedProtocols  []string `json:"allowedProtocols,omitempty"`
	RequiredPrivilege string   `json:"requiredPrivilege,omitempty"`
	Reason            string   `json:"reason,omitempty"`
}

func evaluateInitialWorkloadRoute(contract map[string]any, workloadID, moduleRef string, endpoint map[string]any, external bool) InitialRouteSupport {
	if external {
		return InitialRouteSupport{Status: InitialRouteNone}
	}
	if contract == nil || !slices.Contains(planStrings(contract["workloadRefs"]), workloadID) {
		return InitialRouteSupport{Status: InitialRouteNone}
	}
	// A Connect-enrolled Workbench host and a TCP-only service such as
	// Redroid do not receive an initial web route. Other alternatives of
	// the same workload may have a routable HTTPS endpoint.
	if endpoint != nil && (moduleRef == "stackkits-workbench-host-runtime" ||
		(endpoint["upstreamProtocol"] == "tcp" && slices.Equal(planStrings(endpoint["allowedIngressProtocols"]), []string{"tcp"}))) {
		return InitialRouteSupport{Status: InitialRouteNone}
	}
	return evaluateRoutedWorkloadEndpoint(contract, workloadID, endpoint)
}

func evaluateRoutedWorkloadEndpoint(contract map[string]any, workloadID string, endpoint map[string]any) InitialRouteSupport {
	service, _ := endpoint["serviceRef"].(string)
	privilege, _ := endpoint["requiredPrivilege"].(string)
	template, _ := contract["route"].(map[string]any)
	exposure, _ := template["exposure"].(string)
	protocol, _ := template["protocol"].(string)
	if service == "" || template == nil {
		return InitialRouteSupport{
			Status:   InitialRouteUnsupported,
			Exposure: exposure,
			Reason:   fmt.Sprintf("workload %q has no declared endpoint or initial route template", workloadID),
		}
	}
	if _, declared := endpoint["allowedExposures"]; declared {
		allowed := planStrings(endpoint["allowedExposures"])
		if exposure == "" || !slices.Contains(allowed, exposure) {
			return InitialRouteSupport{
				Status:           InitialRouteUnsupported,
				Exposure:         exposure,
				AllowedExposures: allowed,
				Reason:           formatEndpointExposureMismatch(service, exposure, allowed),
			}
		}
	}
	if _, declared := endpoint["allowedIngressProtocols"]; declared {
		allowed := planStrings(endpoint["allowedIngressProtocols"])
		if protocol == "" || !slices.Contains(allowed, protocol) {
			return InitialRouteSupport{
				Status:           InitialRouteUnsupported,
				Exposure:         exposure,
				Protocol:         protocol,
				AllowedProtocols: allowed,
				Reason:           formatEndpointProtocolMismatch(service, protocol, allowed),
			}
		}
	}
	policies, _ := contract["accessPolicies"].(map[string]any)
	policy, policyDeclared := policies[privilege].(map[string]any)
	if !policyDeclared {
		return InitialRouteSupport{
			Status:            InitialRouteUnsupported,
			Exposure:          exposure,
			RequiredPrivilege: privilege,
			Reason:            fmt.Sprintf("endpoint %q requires %q access policy which this kit template does not declare", service, privilege),
		}
	}
	if policyPrivilege, _ := policy["privilege"].(string); policyPrivilege != "" && policyPrivilege != privilege {
		return InitialRouteSupport{
			Status:            InitialRouteUnsupported,
			Exposure:          exposure,
			RequiredPrivilege: privilege,
			Reason:            fmt.Sprintf("kit %q access policy declares privilege %q instead of %q", privilege, policyPrivilege, privilege),
		}
	}
	if policyExposure, _ := policy["exposure"].(string); !initialAccessPolicyExposureMatches(exposure, policyExposure) {
		return InitialRouteSupport{
			Status:   InitialRouteUnsupported,
			Exposure: exposure,
			Reason:   fmt.Sprintf("automatic %s route conflicts with kit access policy exposure %q", exposure, policyExposure),
		}
	}
	return InitialRouteSupport{
		Status:   InitialRouteAutomatic,
		Exposure: exposure,
	}
}

func initialAccessPolicyExposureMatches(routeExposure, policyExposure string) bool {
	switch routeExposure {
	case "public":
		return policyExposure == "public"
	case "remote-private":
		return policyExposure == "remote-private"
	case "local":
		return policyExposure == "local-only" || policyExposure == "remote-private"
	default:
		return false
	}
}

func formatEndpointExposureMismatch(service, exposure string, allowed []string) string {
	if len(allowed) == 0 {
		return fmt.Sprintf("endpoint %q declares no allowed exposures for automatic %s route", service, exposure)
	}
	return fmt.Sprintf("endpoint %q allows %s exposure, not automatic %s route", service, joinHumanOr(allowed), exposure)
}

func formatEndpointProtocolMismatch(service, protocol string, allowed []string) string {
	if len(allowed) == 0 {
		return fmt.Sprintf("endpoint %q declares no allowed ingress protocols for automatic %s route", service, protocol)
	}
	return fmt.Sprintf("endpoint %q allows %s ingress, not automatic %s route", service, joinHumanOr(allowed), protocol)
}

func joinHumanOr(values []string) string {
	switch len(values) {
	case 0:
		return ""
	case 1:
		return values[0]
	case 2:
		return values[0] + " or " + values[1]
	default:
		return strings.Join(values[:len(values)-1], ", ") + " or " + values[len(values)-1]
	}
}

// projectInitialWorkloadAccess runs only while materializing new native intent.
// The kit owns selection/access defaults, the selected module owns its endpoint
// and data classes, and the domain is read from the already overridden intent.
// The site is resolved before the route: a workload on a cloud site of a kit
// that declares selectedWorkloadAccess.cloudSite is evaluated against that
// Cloud shape, and its data is bound to the cloud site only with consent.
//
//nolint:gocyclo // One fail-closed projection: site, route, access, data and capabilities per workload.
func projectInitialWorkloadAccess(spec, authoring map[string]any, selections map[string]useCaseWorkloadSelection, placement initialCloudPlacement) error {
	contract, declared := authoring["selectedWorkloadAccess"].(map[string]any)
	if !declared {
		if !placement.empty() {
			return resolveError(ErrInvalidStackSpec, "this kit declares no Cloud site for workloads", nil)
		}
		return nil
	}
	cloudSite, cloudDeclared := contract["cloudSite"].(map[string]any)
	if !cloudDeclared && !placement.empty() {
		return resolveError(ErrInvalidStackSpec, "this kit declares no Cloud site for workloads", nil)
	}
	cloudRouted, consumed, bindingSites := map[string]bool{}, map[string]bool{}, map[string]string{}
	refs, _ := contract["workloadRefs"].([]any)
	for _, rawRef := range refs {
		id, _ := rawRef.(string)
		selection, selected := selections[id]
		if !selected {
			continue
		}
		endpoint := selection.ServiceEndpoint
		site, siteErr := initialWorkloadSiteRef(spec, id, placement.sites)
		cloudKind := siteErr == nil && initialSiteKind(spec, site) == "cloud"
		// A kit without a Cloud site projection authors cloud placements only
		// when the cloud is its data authority (Cloud Kit); any other kit
		// refuses rather than fall through to its home access defaults.
		if cloudKind && !cloudDeclared {
			if authority, _ := nestedString(spec, "data", "defaultAuthority"); authority != "cloud" {
				return resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q cannot be placed on cloud site %q: this kit declares no Cloud site for workloads", id, site), nil)
			}
		}
		onCloud := cloudDeclared && cloudKind
		effective := contract
		if onCloud {
			if !selection.CloudEligible {
				return resolveError(ErrInvalidStackSpec, cloudIneligibleText(id, site, selection.ModuleRef, selection.CloudIneligibility), nil)
			}
			domain, _ := nestedString(spec, "network", "domain", "base")
			if isLocalOnlySpec(spec, domain) {
				return resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q cannot be placed on a cloud site of a local-only homelab", id), nil)
			}
			if privilege, _ := endpoint["requiredPrivilege"].(string); endpoint != nil && !selection.ExternalControlPlane {
				policies, _ := cloudSite["accessPolicies"].(map[string]any)
				if _, ok := policies[privilege].(map[string]any); !ok {
					return resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q has no cloud access policy for privilege %q", id, privilege), nil)
				}
			}
			effective = cloudSiteAccessContract(contract, cloudSite)
		}
		if selection.ExternalControlPlane {
			if endpoint != nil {
				return fmt.Errorf("externally managed workload %q cannot declare a local endpoint", id)
			}
			continue
		}
		routeSupport := evaluateInitialWorkloadRoute(effective, id, selection.ModuleRef, endpoint, false)
		if routeSupport.Status == InitialRouteNone {
			continue
		}
		if routeSupport.Status != InitialRouteAutomatic {
			if selection.Alternative != "" {
				return resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q alternative %q cannot use this kit's automatic initial route (%s)", id, selection.Alternative, routeSupport.Reason), nil)
			}
			return resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q cannot use this kit's automatic initial route (%s)", id, routeSupport.Reason), nil)
		}
		service, _ := endpoint["serviceRef"].(string)
		privilege, _ := endpoint["requiredPrivilege"].(string)
		policies, _ := effective["accessPolicies"].(map[string]any)
		rawPolicy, _ := policies[privilege].(map[string]any)
		policy := maps.Clone(rawPolicy)
		template, _ := effective["route"].(map[string]any)
		domain, err := nestedString(spec, "network", "domain", "base")
		if err != nil || strings.TrimSpace(domain) == "" {
			return fmt.Errorf("workload %q requires a declared network domain", id)
		}
		// In an explicitly chosen local-only homelab (lab.home, local-only
		// placement or full-local profile) nothing leaves the LAN. A cloud
		// placement was refused above for such a homelab.
		if !onCloud && isLocalOnlySpec(spec, domain) && policy["exposure"] == "remote-private" {
			policy["exposure"] = "local-only"
			delete(policy, "ownerRemoteOptIn")
			if policy["privilege"] == "user" && policy["authentication"] == "human+device" {
				policy["authentication"] = "human"
				policy["enrolledDeviceRequired"] = false
			}
		}
		if siteErr != nil {
			return siteErr
		}
		dataContract, declaresData := endpoint["data"].(map[string]any)
		// A workload that holds no data (its contract declares no data
		// classes) and whose endpoint declares no data contract gets its
		// route without a data binding; every other workload must declare one.
		if declaresData || !selection.HoldsNoData {
			bindingRef, _ := dataContract["bindingRef"].(string)
			classes, _ := dataContract["requiredClasses"].([]any)
			if bindingRef == "" || len(classes) == 0 {
				return fmt.Errorf("workload %q has no declared endpoint data binding", id)
			}
			// Consent is checked before any existing binding is consulted: a
			// binding seeded by the kit never stands in for the person's consent.
			if onCloud && !placement.consent[id] {
				return resolveError(ErrInvalidStackSpec, "cloud_data_consent_required: "+id, nil)
			}
			if prior, claimed := bindingSites[bindingRef]; claimed && prior != site {
				return resolveError(ErrInvalidStackSpec, fmt.Sprintf("data binding %q is shared by workloads placed on different sites", bindingRef), nil)
			}
			bindingSites[bindingRef] = site
			data := initialAuthoringObject(spec, "data")
			bindings := initialAuthoringObject(data, "bindings")
			if onCloud {
				bindings[bindingRef] = cloudDataBinding(id, site, classes)
				consumed[id] = true
			} else if _, exists := bindings[bindingRef]; !exists {
				bindings[bindingRef] = map[string]any{"classes": classes, "primarySiteRef": site}
			}
		}
		routes := initialAuthoringObject(spec, "routes")
		for _, rawRoute := range routes {
			route, _ := rawRoute.(map[string]any)
			if route["serviceRef"] == service {
				return fmt.Errorf("workload %q already has an initial route; resolve the duplicate authoring contract", id)
			}
		}
		policyRef := service + "-initial-access"
		policy, retained := retainInitialAccessPolicy(spec, policyRef, policy)
		if !retained {
			return fmt.Errorf("workload %q initial access policy conflicts with existing intent", id)
		}
		route := maps.Clone(template)
		route["serviceRef"], route["moduleRef"] = service, selection.ModuleRef
		route["host"], route["accessPolicyRef"] = service+"."+domain, policyRef
		if !onCloud && servesAwayFromHome(spec, endpoint, policy) && route["exposure"] == "local" {
			route["exposure"] = "remote-private"
		}
		routeRef := service + "-initial-https"
		if _, exists := routes[routeRef]; exists {
			return fmt.Errorf("workload %q initial route conflicts with existing intent", id)
		}
		routes[routeRef] = route
		capabilities, _ := effective["enableCapabilities"].([]any)
		var enable []string
		for _, raw := range capabilities {
			capability, _ := raw.(string)
			enable = append(enable, capability)
		}
		if err := appendNestedStringList(spec, enable, "capabilities", "enable"); err != nil {
			return err
		}
		if onCloud {
			cloudRouted[id] = true
		}
	}
	return refuseUnplacedCloudChoices(spec, placement, cloudRouted, consumed)
}

// servesAwayFromHome reports whether an application's home route also belongs
// on the remote listener: the homelab has selected its remote reach, the
// access rule admits enrolled devices from outside and the module allows it.
// Without the selected capability the route stays on the LAN, because a
// remote-private route is refused on a node without a reach path.
func servesAwayFromHome(spec map[string]any, endpoint, policy map[string]any) bool {
	capabilities, _ := spec["capabilities"].(map[string]any)
	return policy["exposure"] == "remote-private" &&
		slices.Contains(planStrings(endpoint["allowedExposures"]), "remote-private") &&
		slices.Contains(planStrings(capabilities["enable"]), PrivateRemoteAccessCapability)
}

// retainInitialAccessPolicy adds the Kit's initial access policy, or keeps a
// retained one that still carries every required field. A retained policy that
// only keeps the service on the home network is narrower than the Kit's and
// stays as it is. It returns the policy that applies.
func retainInitialAccessPolicy(spec map[string]any, policyRef string, policy map[string]any) (map[string]any, bool) {
	access := initialAuthoringObject(spec, "access")
	existing, exists := access[policyRef]
	if !exists {
		access[policyRef] = maps.Clone(policy)
		return policy, true
	}
	retained, ok := existing.(map[string]any)
	if !ok {
		return nil, false
	}
	homeOnly := retained["exposure"] == "local-only"
	for key, required := range policy {
		if homeOnly && (key == "exposure" || key == "ownerRemoteOptIn") {
			continue
		}
		if !reflect.DeepEqual(retained[key], required) {
			return nil, false
		}
	}
	return retained, true
}

func initialAuthoringObject(parent map[string]any, field string) map[string]any {
	if object, ok := parent[field].(map[string]any); ok {
		return object
	}
	object := map[string]any{}
	parent[field] = object
	return object
}

func isLocalOnlySpec(spec map[string]any, domain string) bool {
	if resolvedplan.IsLocalOnlyZone(domain) {
		return true
	}
	if profile, _ := spec["dataProfile"].(string); strings.EqualFold(strings.TrimSpace(profile), "full-local") {
		return true
	}
	if placement, ok := spec["placement"].(map[string]any); ok {
		if mode, _ := placement["mode"].(string); strings.EqualFold(strings.TrimSpace(mode), "local-only") {
			return true
		}
	}
	return false
}
