package resolvedplan

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
)

func projectPublicOriginSelection(selection map[string]any, selector string, originSiteRefs []string, path string) (map[string]any, error) {
	result := map[string]any{}
	thresholds := map[string]int{}
	for _, field := range []string{"minSites", "siteFailureDomainSpread", "nodeFailureDomainSpread"} {
		value, err := intField(selection, path, field)
		if err != nil || value < 1 {
			return nil, fail(ErrInvalidInput, path+"."+field, "expected positive integer")
		}
		result[field] = value
		thresholds[field] = value
	}
	stringLists := map[string][]string{}
	for _, field := range []string{"siteKinds", "requiredRoles", "siteFailureDomains"} {
		values, err := stringListField(selection, path, field, field != "requiredRoles")
		if err != nil {
			return nil, err
		}
		unique := sortStringsUnique(values)
		if len(unique) != len(values) {
			return nil, fail(ErrContractConflict, path+"."+field, "values must be unique")
		}
		stringLists[field] = unique
		result[field] = stringSliceAny(unique)
	}
	if len(stringLists["siteKinds"]) == 0 || len(originSiteRefs) < thresholds["minSites"] || len(stringLists["siteFailureDomains"]) < thresholds["siteFailureDomainSpread"] {
		return nil, fail(ErrContractConflict, path, "resolved Site selection is below its declared thresholds")
	}
	for _, kind := range stringLists["siteKinds"] {
		if kind != "home" && kind != "cloud" {
			return nil, fail(ErrContractConflict, path+".siteKinds", "unsupported Site kind %q", kind)
		}
	}
	if selector == "multi-zone" && (thresholds["nodeFailureDomainSpread"] < 2 || len(stringLists["requiredRoles"]) != 0) {
		return nil, fail(ErrContractConflict, path, "multi-zone requires node failure-domain spread >= 2 and no role filter")
	}
	if selector == "edge-pool" && !reflect.DeepEqual(stringLists["requiredRoles"], []string{"edge"}) {
		return nil, fail(ErrContractConflict, path+".requiredRoles", "edge-pool requires exactly the edge role")
	}
	nodeDomains, err := objectListField(selection, path, "nodeFailureDomains")
	if err != nil {
		return nil, err
	}
	projectedDomains := make([]any, 0, len(nodeDomains))
	seen := map[string]struct{}{}
	for index, domain := range nodeDomains {
		domainPath := fmt.Sprintf("%s.nodeFailureDomains[%d]", path, index)
		siteRef, err := stringField(domain, domainPath, "siteRef")
		if err != nil {
			return nil, err
		}
		failureDomain, err := stringField(domain, domainPath, "failureDomain")
		if err != nil {
			return nil, err
		}
		if !contains(originSiteRefs, siteRef) {
			return nil, fail(ErrContractConflict, domainPath+".siteRef", "node failure domain is outside the origin Site set")
		}
		key := siteRef + "\x00" + failureDomain
		if _, duplicate := seen[key]; duplicate {
			return nil, fail(ErrContractConflict, domainPath, "duplicate site-scoped node failure domain")
		}
		seen[key] = struct{}{}
		projectedDomains = append(projectedDomains, map[string]any{"siteRef": siteRef, "failureDomain": failureDomain})
	}
	if len(projectedDomains) < thresholds["nodeFailureDomainSpread"] {
		return nil, fail(ErrContractConflict, path+".nodeFailureDomains", "resolved node failure-domain evidence is below the declared spread")
	}
	sort.Slice(projectedDomains, func(i, j int) bool {
		left, right := projectedDomains[i].(map[string]any), projectedDomains[j].(map[string]any)
		if left["siteRef"] != right["siteRef"] {
			return left["siteRef"].(string) < right["siteRef"].(string)
		}
		return left["failureDomain"].(string) < right["failureDomain"].(string)
	})
	result["nodeFailureDomains"] = projectedDomains
	return result, nil
}

func validatePublicRouteOriginSets(route, pool map[string]any, path string) error {
	sites, err := stringListField(route, path, "originSiteRefs", true)
	if err != nil {
		return err
	}
	nodes, err := stringListField(route, path, "originNodeRefs", true)
	if err != nil {
		return err
	}
	members, err := objectListField(pool, path+".backendPool", "members")
	if err != nil {
		return err
	}
	memberSites, memberNodes, instances := map[string]struct{}{}, map[string]struct{}{}, map[string]struct{}{}
	for index, member := range members {
		memberPath := fmt.Sprintf("%s.backendPool.members[%d]", path, index)
		siteRef, err := stringField(member, memberPath, "siteRef")
		if err != nil {
			return err
		}
		nodeRef, err := stringField(member, memberPath, "nodeRef")
		if err != nil {
			return err
		}
		instanceRef, err := stringField(member, memberPath, "instanceRef")
		if err != nil {
			return err
		}
		if _, duplicate := instances[instanceRef]; duplicate {
			return fail(ErrContractConflict, memberPath+".instanceRef", "backend instance is duplicated")
		}
		instances[instanceRef], memberSites[siteRef], memberNodes[nodeRef] = struct{}{}, struct{}{}, struct{}{}
	}
	if !reflect.DeepEqual(moduleInputStringSet(sites), memberSites) || !reflect.DeepEqual(moduleInputStringSet(nodes), memberNodes) {
		return fail(ErrContractConflict, path+".backendPool.members", "backend member Site and node sets must exactly equal the route origin sets")
	}
	return nil
}

func projectPublicRouteHealthProbe(input, route, pool map[string]any, path string, alreadyPublic bool) (map[string]any, error) {
	kind, err := stringField(input, path, "kind")
	if err != nil {
		return nil, err
	}
	protocol, err := stringField(input, path, "protocol")
	if err != nil {
		return nil, err
	}
	port, err := intField(input, path, "port")
	if err != nil {
		return nil, err
	}
	timeoutSeconds, err := intField(input, path, "timeoutSeconds")
	if err != nil {
		return nil, err
	}
	if timeoutSeconds < 1 || timeoutSeconds > 300 {
		return nil, fail(ErrContractConflict, path+".timeoutSeconds", "timeout must be between 1 and 300 seconds")
	}
	if !alreadyPublic {
		execution, err := stringField(input, path, "execution")
		if err != nil {
			return nil, err
		}
		if execution != "probe" {
			return nil, fail(ErrContractConflict, path+".execution", "v3 renderer input requires an executable probe descriptor")
		}
		routeID, err := stringField(route, path, "id")
		if err != nil {
			return nil, err
		}
		poolID, err := stringField(pool, path, "id")
		if err != nil {
			return nil, err
		}
		for field, expected := range map[string]string{"targetKind": "route", "targetRef": routeID, "routeRef": routeID, "backendPoolRef": poolID} {
			actual, err := stringField(input, path, field)
			if err != nil {
				return nil, err
			}
			if actual != expected {
				return nil, fail(ErrContractConflict, path+"."+field, "route health gate is not bound to the exact route and backend pool")
			}
		}
	}
	routeProtocol, err := stringField(route, path, "upstreamProtocol")
	if err != nil {
		return nil, err
	}
	poolProtocol, err := stringField(pool, path, "upstreamProtocol")
	if err != nil {
		return nil, err
	}
	routePort, err := intField(route, path, "targetPort")
	if err != nil {
		return nil, err
	}
	poolPort, err := intField(pool, path, "targetPort")
	if err != nil {
		return nil, err
	}
	if protocol != routeProtocol || protocol != poolProtocol || port != routePort || port != poolPort {
		return nil, fail(ErrContractConflict, path, "health probe protocol and port do not match the exact route backend pool")
	}
	result := map[string]any{"kind": kind, "protocol": protocol, "port": port, "timeoutSeconds": timeoutSeconds}
	switch kind {
	case "http":
		if protocol != "http" && protocol != "https" {
			return nil, fail(ErrContractConflict, path+".protocol", "http probe requires http or https")
		}
		method, err := stringField(input, path, "method")
		if err != nil || method != "GET" {
			return nil, fail(ErrContractConflict, path+".method", "http probe requires GET")
		}
		redirects, exists := input["followRedirects"]
		if !exists || redirects != false {
			return nil, fail(ErrContractConflict, path+".followRedirects", "http probe redirects must be disabled")
		}
		probePath, err := stringField(input, path, "path")
		if err != nil || !strings.HasPrefix(probePath, "/") {
			return nil, fail(ErrContractConflict, path+".path", "http probe path must be absolute")
		}
		statuses, exists := input["expectedStatuses"].([]any)
		if !exists || len(statuses) == 0 {
			return nil, fail(ErrContractConflict, path+".expectedStatuses", "http probe requires expected statuses")
		}
		seen := map[int]struct{}{}
		for index := range statuses {
			status, err := intField(map[string]any{"status": statuses[index]}, path+".expectedStatuses", "status")
			if err != nil || status < 100 || status > 599 {
				return nil, fail(ErrContractConflict, fmt.Sprintf("%s.expectedStatuses[%d]", path, index), "invalid HTTP status")
			}
			if _, duplicate := seen[status]; duplicate {
				return nil, fail(ErrContractConflict, path+".expectedStatuses", "statuses must be unique")
			}
			seen[status] = struct{}{}
		}
		result["method"], result["followRedirects"] = "GET", false
		result["path"], result["expectedStatuses"] = probePath, statuses
	case "tcp":
		if protocol != "tcp" {
			return nil, fail(ErrContractConflict, path+".protocol", "tcp probe requires tcp")
		}
	default:
		return nil, fail(ErrContractConflict, path+".kind", "v3 renderer input requires http or tcp probe")
	}
	return result, nil
}

func projectPublicBackendPool(pool map[string]any, path string) (map[string]any, error) {
	protocol, err := stringField(pool, path, "upstreamProtocol")
	if err != nil {
		return nil, err
	}
	port, err := intField(pool, path, "targetPort")
	if err != nil {
		return nil, err
	}
	members, err := objectListField(pool, path, "members")
	if err != nil {
		return nil, err
	}
	projectedMembers := make([]any, 0, len(members))
	for index, member := range members {
		memberPath := fmt.Sprintf("%s.members[%d]", path, index)
		projected := map[string]any{}
		for _, field := range []string{"siteRef", "nodeRef", "instanceRef"} {
			value, err := stringField(member, memberPath, field)
			if err != nil {
				return nil, err
			}
			projected[field] = value
		}
		projectedMembers = append(projectedMembers, projected)
	}
	return map[string]any{"upstreamProtocol": protocol, "targetPort": port, "members": projectedMembers}, nil
}
