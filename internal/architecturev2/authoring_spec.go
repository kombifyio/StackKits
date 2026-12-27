package architecturev2

import (
	"fmt"
	"strings"
)

// initialWorkloadSiteRef returns the caller's explicit site choice first, then
// the workload's data binding site, then the default data authority.
func initialWorkloadSiteRef(spec map[string]any, workloadID string, chosen map[string]string) (string, error) {
	if siteRef, ok := chosen[workloadID]; ok {
		return requireInitialSite(spec, siteRef)
	}
	data, _ := spec["data"].(map[string]any)
	if bindings, ok := data["bindings"].(map[string]any); ok {
		if binding, ok := bindings[workloadID].(map[string]any); ok {
			if siteRef, _ := binding["primarySiteRef"].(string); strings.TrimSpace(siteRef) != "" {
				return requireInitialSite(spec, siteRef)
			}
		}
	}
	defaultAuthority, _ := data["defaultAuthority"].(string)
	if strings.TrimSpace(defaultAuthority) == "" {
		return "", fmt.Errorf("workload %q has neither data binding nor default data authority", workloadID)
	}
	return requireInitialSite(spec, defaultAuthority)
}

func requireInitialSite(spec map[string]any, siteRef string) (string, error) {
	siteRef = strings.TrimSpace(siteRef)
	sites, _ := spec["sites"].([]any)
	for _, raw := range sites {
		site, _ := raw.(map[string]any)
		if id, _ := site["id"].(string); id == siteRef {
			return siteRef, nil
		}
	}
	return "", fmt.Errorf("initial data authority references unknown site %q", siteRef)
}

// projectCloudInitialPublicRouteHosts keeps the CUE-owned default service
// routes bound to the operator-selected domain. Initial authoring starts from
// a concrete Definition projection, so CUE cannot re-evaluate a route host
// after the narrow domain override is applied here.
func projectCloudInitialPublicRouteHosts(spec map[string]any, domainBase string) error {
	routes, ok := spec["routes"].(map[string]any)
	if !ok || len(routes) == 0 {
		return fmt.Errorf("routes are not an object with a declared Cloud service route")
	}
	for routeID, rawRoute := range routes {
		route, ok := rawRoute.(map[string]any)
		if !ok || route == nil {
			return fmt.Errorf("routes.%s is not an object", routeID)
		}
		exposure, _ := route["exposure"].(string)
		if exposure != "public" {
			continue
		}
		serviceRef, ok := route["serviceRef"].(string)
		if !ok || strings.TrimSpace(serviceRef) == "" {
			return fmt.Errorf("routes.%s has no serviceRef", routeID)
		}
		route["host"] = serviceRef + "." + strings.TrimSpace(domainBase)
	}
	return nil
}

func projectModernInitialPublicationHosts(spec map[string]any, domainBase string) error {
	bridge, ok := spec["bridge"].(map[string]any)
	if !ok || bridge == nil {
		return fmt.Errorf("bridge is not an object")
	}
	publications, ok := bridge["publications"].([]any)
	if !ok {
		return fmt.Errorf("bridge.publications is not a list")
	}
	// The initial intent may publish nothing; each publication it carries is
	// served under its service name on the chosen domain.
	for index, rawPublication := range publications {
		publication, ok := rawPublication.(map[string]any)
		if !ok || publication == nil {
			return fmt.Errorf("bridge.publications[%d] is not an object", index)
		}
		serviceRef, ok := publication["serviceRef"].(string)
		if !ok || strings.TrimSpace(serviceRef) == "" {
			return fmt.Errorf("bridge.publications[%d] has no serviceRef", index)
		}
		publication["host"] = serviceRef + "." + strings.TrimSpace(domainBase)
	}
	return nil
}

func setNestedBool(document map[string]any, value bool, path ...string) error {
	if len(path) == 0 {
		return fmt.Errorf("path is empty")
	}
	current := document
	for index, segment := range path[:len(path)-1] {
		nextValue, exists := current[segment]
		if !exists {
			next := make(map[string]any)
			current[segment] = next
			current = next
			continue
		}
		next, ok := nextValue.(map[string]any)
		if !ok || next == nil {
			return fmt.Errorf("%s is not an object", strings.Join(path[:index+1], "."))
		}
		current = next
	}
	current[path[len(path)-1]] = value
	return nil
}

func nestedString(document map[string]any, path ...string) (string, error) {
	current := document
	for index, segment := range path {
		value, exists := current[segment]
		if !exists {
			return "", fmt.Errorf("%s is missing", strings.Join(path[:index+1], "."))
		}
		if index == len(path)-1 {
			text, ok := value.(string)
			if !ok {
				return "", fmt.Errorf("%s is not a string", strings.Join(path, "."))
			}
			return text, nil
		}
		next, ok := value.(map[string]any)
		if !ok || next == nil {
			return "", fmt.Errorf("%s is not an object", strings.Join(path[:index+1], "."))
		}
		current = next
	}
	return "", fmt.Errorf("path is empty")
}

// appendNestedStringList appends values to a list of strings at path,
// deduplicating while preserving order (existing entries first).
func appendNestedStringList(document map[string]any, values []string, path ...string) error {
	if len(path) == 0 {
		return fmt.Errorf("path is empty")
	}
	current := document
	for index, segment := range path[:len(path)-1] {
		nextValue, exists := current[segment]
		if !exists {
			next := make(map[string]any)
			current[segment] = next
			current = next
			continue
		}
		next, ok := nextValue.(map[string]any)
		if !ok || next == nil {
			return fmt.Errorf("%s is not an object", strings.Join(path[:index+1], "."))
		}
		current = next
	}
	leaf := path[len(path)-1]
	existing := []any{}
	if raw, exists := current[leaf]; exists {
		list, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("%s is not a list", strings.Join(path, "."))
		}
		existing = list
	}
	seen := make(map[string]bool, len(existing)+len(values))
	for _, entry := range existing {
		if s, ok := entry.(string); ok {
			seen[s] = true
		}
	}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		existing = append(existing, value)
		seen[value] = true
	}
	current[leaf] = existing
	return nil
}

func setNestedString(document map[string]any, value string, path ...string) error {
	if len(path) == 0 {
		return fmt.Errorf("path is empty")
	}
	current := document
	for index, segment := range path[:len(path)-1] {
		nextValue, exists := current[segment]
		if !exists {
			next := make(map[string]any)
			current[segment] = next
			current = next
			continue
		}
		next, ok := nextValue.(map[string]any)
		if !ok || next == nil {
			return fmt.Errorf("%s is not an object", strings.Join(path[:index+1], "."))
		}
		current = next
	}
	current[path[len(path)-1]] = value
	return nil
}
