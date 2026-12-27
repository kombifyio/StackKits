package commands

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/runtimeobservation"
	stackverify "github.com/kombifyio/stackkits/internal/verify"
)

func appendArchitectureV2HTTPProbes(
	input architectureV2RuntimeObservationInput,
	stackID string,
	requirements generationartifact.ApplyRequirements,
	hostChannel map[string]string,
	groups map[runtimeObservationScope]*runtimeobservation.Observation,
) error {
	access, err := architectureV2HTTPProbeAccess(input, stackID, requirements)
	if err != nil {
		return err
	}
	ctx := input.Context
	if ctx == nil {
		ctx = context.Background()
	}
	probes, err := stackverify.ProbeHTTPRoutes(ctx, access, input.HTTPClient)
	if err != nil {
		return fmt.Errorf("HTTP route probe requested: %w", err)
	}
	for _, probe := range probes {
		if probe.Vantage != runtimeobservation.VantageVerifierHost {
			return fmt.Errorf("HTTP route probe %q returned an unsupported vantage %q", probe.Key, probe.Vantage)
		}
		evidence, err := runtimeHTTPProbeEvidence(probe)
		if err != nil {
			return err
		}
		scopes := architectureV2HTTPProbeScopes(probe, requirements, groups)
		if len(scopes) == 0 {
			return fmt.Errorf("HTTP route probe %q has no exact plan workload or runtime scope", probe.Key)
		}
		for _, scope := range scopes {
			observation := groups[scope]
			if observation == nil {
				continue
			}
			observation.HTTPProbes = append(observation.HTTPProbes, evidence)
		}
	}
	return nil
}

func architectureV2HTTPProbeFailed(observations []runtimeobservation.Observation) bool {
	for _, observation := range observations {
		for _, probe := range observation.HTTPProbes {
			if probe.Status == runtimeobservation.HTTPProbeUnreachable || !probe.Reached {
				return true
			}
		}
	}
	return false
}

func architectureV2HTTPProbeAccess(
	input architectureV2RuntimeObservationInput,
	stackID string,
	requirements generationartifact.ApplyRequirements,
) (*stackverify.AccessSummary, error) {
	access := input.Access
	if access == nil {
		return nil, errors.New("HTTP route probe requested but the verified Access manifest is unavailable; run stackkit generate/apply first")
	}
	if access.SchemaVersion != "stackkit.access-manifest/v2" && access.SchemaVersion != architectureV2AccessSchemaVersion {
		return nil, fmt.Errorf("HTTP route probe requires a verified Access manifest, got schema %q", access.SchemaVersion)
	}
	if access.StackID != stackID || access.PlanHash != input.Plan.Binding().PlanHash || access.ApplyResultHash != input.Apply.ResultHash {
		return nil, errors.New("HTTP route probe Access manifest is not bound to the verified Plan and Apply result")
	}
	workloadsByService := map[string][]generationartifact.ApplyWorkloadRequirement{}
	for _, workload := range requirements.Workloads {
		key := architectureV2AccessServiceKey(workload.ServiceRef)
		if key != "" {
			workloadsByService[key] = append(workloadsByService[key], workload)
		}
	}
	// Runtime component IDs repeat across platforms (each PaaS has its own
	// postgres), so only a component that is itself a route must have one owner.
	routeKeys := map[string]bool{}
	for _, service := range access.Services {
		routeKeys[architectureV2AccessServiceKey(service.Key)] = true
	}
	runtimeOwnerByService, platformOwners := map[string]string{}, map[string]bool{}
	for _, runtime := range access.RuntimeServices {
		serviceKey := architectureV2AccessServiceKey(runtime.ServiceKey)
		ownerKey := architectureV2AccessServiceKey(runtime.ApplicationKey)
		if serviceKey == "" || ownerKey == "" {
			continue
		}
		platformOwners[ownerKey] = true
		if !routeKeys[serviceKey] {
			continue
		}
		if previous, ok := runtimeOwnerByService[serviceKey]; ok && previous != ownerKey {
			return nil, fmt.Errorf("verified Access runtime service %q maps to multiple Plan workloads", serviceKey)
		}
		runtimeOwnerByService[serviceKey] = ownerKey
	}
	routeProbePaths := architectureV2RouteProbePaths(requirements)
	result := &stackverify.AccessSummary{Services: make([]stackverify.AccessService, 0, len(access.Services))}
	for _, service := range access.Services {
		key := strings.TrimSpace(service.Key)
		url := strings.TrimSpace(service.URL)
		if key == "" || url == "" {
			return nil, errors.New("verified Access manifest contains a route without an exact service key or URL")
		}
		serviceKey := architectureV2AccessServiceKey(key)
		workloadKey := serviceKey
		if ownerKey := runtimeOwnerByService[serviceKey]; ownerKey != "" {
			workloadKey = ownerKey
		}
		candidates := workloadsByService[workloadKey]
		if len(candidates) == 0 {
			if !platformOwners[serviceKey] {
				return nil, fmt.Errorf("verified Access manifest route %q has no exact Plan workload binding", key)
			}
			routeRef := strings.TrimSpace(service.RouteRef)
			if routeRef == "" {
				routeRef = strings.TrimSpace(service.RouteSlug)
				if routeRef != "" {
					routeRef = "route:" + routeRef
				}
			}
			if routeRef == "" {
				return nil, fmt.Errorf("verified Access manifest route %q has no route identity", key)
			}
			result.Services = append(result.Services, stackverify.AccessService{
				Key: key, URL: architectureV2ProbeURL(url, routeProbePaths[routeRef]), ServiceRef: key, RouteRef: routeRef,
			})
			continue
		}
		if len(candidates) > 1 {
			return nil, fmt.Errorf("verified Access manifest route %q maps to multiple Plan workloads", key)
		}
		serviceRef := key
		workloadRef := ""
		if len(candidates) == 1 {
			serviceRef = candidates[0].ServiceRef
			workloadRef = candidates[0].ID
		}
		routeRef := strings.TrimSpace(service.RouteRef)
		if routeRef == "" {
			// Home routes do not carry a network route object; their catalog
			// slug is still part of the verified Access manifest and is the
			// stable route identity available to this verifier.
			routeRef = strings.TrimSpace(service.RouteSlug)
			if routeRef != "" {
				routeRef = "route:" + routeRef
			}
		}
		if routeRef == "" {
			return nil, fmt.Errorf("verified Access manifest route %q has no route identity", key)
		}
		result.Services = append(result.Services, stackverify.AccessService{
			Key: key, URL: architectureV2ProbeURL(url, routeProbePaths[routeRef]), ServiceRef: serviceRef, RouteRef: routeRef, WorkloadRef: workloadRef,
		})
	}
	return result, nil
}

// architectureV2RouteProbePaths indexes each route's own verified HTTP
// health-gate path (declared once on the module's service endpoint and
// carried onto the route by the resolved-plan compiler) by route identity.
// A route whose backing endpoint has no declared HTTP probe, or whose probe
// path is the route root, is left out: the bare route URL already covers it.
func architectureV2RouteProbePaths(requirements generationartifact.ApplyRequirements) map[string]string {
	paths := map[string]string{}
	for _, requirement := range requirements.HealthRequirements {
		if requirement.TargetKind != "route" || requirement.Probe == nil {
			continue
		}
		routeRef := strings.TrimSpace(requirement.RouteRef)
		probePath := strings.TrimSpace(requirement.Probe.Path)
		if routeRef == "" || probePath == "" || probePath == "/" {
			continue
		}
		paths[routeRef] = probePath
	}
	return paths
}

// architectureV2ProbeURL applies a route's own declared HTTP health-gate path
// to the verified route URL for the probe request only. It never overrides a
// URL that already carries an explicit non-root path: that path was chosen
// deliberately (for example a verified Cloud edge route) and must not gain a
// second, conflicting one.
func architectureV2ProbeURL(rawURL, probePath string) string {
	if probePath == "" {
		return rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Path != "" && parsed.Path != "/") {
		return rawURL
	}
	parsed.Path = probePath
	return parsed.String()
}

func architectureV2HTTPProbeScopes(
	probe stackverify.HTTPRouteProbe,
	requirements generationartifact.ApplyRequirements,
	groups map[runtimeObservationScope]*runtimeobservation.Observation,
) []runtimeObservationScope {
	seen := map[runtimeObservationScope]bool{}
	result := []runtimeObservationScope{}
	if workloadRef := strings.TrimSpace(probe.WorkloadRef); workloadRef != "" {
		for _, workload := range requirements.Workloads {
			if workload.ID != workloadRef {
				continue
			}
			if architectureV2AccessServiceKey(workload.ServiceRef) != architectureV2AccessServiceKey(probe.ServiceRef) {
				return nil
			}
			for candidate := range groups {
				if scopeMatches(workload.SiteRefs, workload.NodeRefs, candidate) {
					seen[candidate] = true
					result = append(result, candidate)
				}
			}
			break
		}
		return sortedRuntimeObservationScopes(result)
	}
	serviceRef := architectureV2AccessServiceKey(probe.ServiceRef)
	if serviceRef == "" {
		serviceRef = architectureV2AccessServiceKey(probe.Key)
	}
	if serviceRef == "" {
		return nil
	}
	matchedWorkloads := 0
	for _, workload := range requirements.Workloads {
		if architectureV2AccessServiceKey(workload.ServiceRef) != serviceRef {
			continue
		}
		matchedWorkloads++
		for candidate := range groups {
			if scopeMatches(workload.SiteRefs, workload.NodeRefs, candidate) && !seen[candidate] {
				seen[candidate] = true
				result = append(result, candidate)
			}
		}
	}
	if matchedWorkloads == 1 {
		return sortedRuntimeObservationScopes(result)
	}
	if matchedWorkloads == 0 && strings.TrimSpace(probe.WorkloadRef) == "" && len(groups) > 0 {
		for candidate := range groups {
			if !seen[candidate] {
				result = append(result, candidate)
			}
		}
		return sortedRuntimeObservationScopes(result)
	}
	return nil
}

func sortedRuntimeObservationScopes(scopes []runtimeObservationScope) []runtimeObservationScope {
	sort.Slice(scopes, func(i, j int) bool {
		if scopes[i].site != scopes[j].site {
			return scopes[i].site < scopes[j].site
		}
		if scopes[i].node != scopes[j].node {
			return scopes[i].node < scopes[j].node
		}
		return scopes[i].channel < scopes[j].channel
	})
	return scopes
}
