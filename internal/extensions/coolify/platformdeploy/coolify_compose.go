package platformdeploy

import (
	"encoding/base64"
	"net"
	"net/url"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/kombifyio/stackkits/internal/deploymentcontract"
)

func coolifyServicePayload(manifest deploymentcontract.AppManifest, cfg HTTPConfig) map[string]any {
	compose := normalizeComposeYAML(manifest.ComposeYAML)
	resourceName := coolifyServiceResourceName(manifest.Name, compose)
	payload := map[string]any{
		"name":                              resourceName,
		"description":                       "Managed by StackKit",
		"docker_compose_raw":                base64.StdEncoding.EncodeToString([]byte(compose)),
		"instant_deploy":                    false,
		"is_container_label_escape_enabled": true,
	}
	if cfg.ProjectUUID != "" {
		payload["project_uuid"] = cfg.ProjectUUID
	}
	if cfg.ServerID != "" {
		payload["server_uuid"] = cfg.ServerID
	}
	if cfg.EnvironmentUUID != "" {
		payload["environment_uuid"] = cfg.EnvironmentUUID
	}
	if cfg.EnvironmentID != "" {
		payload["environment_name"] = cfg.EnvironmentID
	}
	if cfg.DestinationUUID != "" {
		payload["destination_uuid"] = cfg.DestinationUUID
	}
	if route := coolifyServiceRoute(manifest); route != "" {
		payload["urls"] = []map[string]string{{
			"name": resourceName,
			"url":  route,
		}}
	}
	return payload
}

func coolifyServiceResourceName(appName, compose string) string {
	firstService, appNameExists := firstComposeServiceName(compose, appName)
	if appNameExists || firstService == "" {
		return appName
	}
	return firstService
}

func firstComposeServiceName(compose, appName string) (string, bool) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(compose), &root); err != nil || len(root.Content) == 0 {
		return "", false
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		return "", false
	}
	for i := 0; i+1 < len(doc.Content); i += 2 {
		if doc.Content[i].Value != "services" {
			continue
		}
		services := doc.Content[i+1]
		if services.Kind != yaml.MappingNode || len(services.Content) == 0 {
			return "", false
		}
		first := ""
		for j := 0; j+1 < len(services.Content); j += 2 {
			name := services.Content[j].Value
			if first == "" {
				first = name
			}
			if name == appName {
				return first, true
			}
		}
		return first, false
	}
	return "", false
}

func composeServiceNames(compose string) []string {
	return composeServiceNamesMatching(compose, func(string, *yaml.Node) bool {
		return true
	})
}

func composeLongRunningServiceNames(compose string) []string {
	return composeServiceNamesMatching(compose, func(_ string, service *yaml.Node) bool {
		return !composeServiceIsOneShot(service)
	})
}

func composeServiceNamesMatching(compose string, include func(string, *yaml.Node) bool) []string {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(normalizeComposeYAML(compose)), &root); err != nil || len(root.Content) == 0 {
		return nil
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(doc.Content); i += 2 {
		if doc.Content[i].Value != "services" {
			continue
		}
		services := doc.Content[i+1]
		if services.Kind != yaml.MappingNode {
			return nil
		}
		names := make([]string, 0, len(services.Content)/2)
		for j := 0; j+1 < len(services.Content); j += 2 {
			name := strings.TrimSpace(services.Content[j].Value)
			if name != "" && include(name, services.Content[j+1]) {
				names = append(names, name)
			}
		}
		return names
	}
	return nil
}

func composeServiceIsOneShot(service *yaml.Node) bool {
	if service == nil || service.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(service.Content); i += 2 {
		if service.Content[i].Value != "restart" {
			continue
		}
		value := strings.Trim(strings.ToLower(strings.TrimSpace(service.Content[i+1].Value)), `"'`)
		return value == "no" || value == "false"
	}
	return false
}

func coolifyServiceResourceNames(payload map[string]any) map[string]struct{} {
	resources := make(map[string]struct{})
	for _, key := range []string{"applications", "databases"} {
		items, _ := payload[key].([]any)
		for _, item := range items {
			resource, _ := item.(map[string]any)
			if name := firstString(resource, "name"); name != "" {
				resources[name] = struct{}{}
			}
		}
	}
	return resources
}

func missingServiceResources(expected []string, actual map[string]struct{}) []string {
	missing := make([]string, 0)
	for _, name := range expected {
		if _, ok := actual[name]; !ok {
			missing = append(missing, name)
		}
	}
	return missing
}

func coolifyServiceRoute(manifest deploymentcontract.AppManifest) string {
	route := strings.TrimSpace(manifest.RouteURL)
	if route == "" {
		route = strings.TrimSpace(manifest.URL)
	}
	if route == "" {
		route = strings.TrimSpace(manifest.Host)
	}
	if route == "" {
		return ""
	}
	if !(strings.HasPrefix(route, "http://") || strings.HasPrefix(route, "https://")) {
		route = "https://" + route
	}
	if coolifyRouteHasExplicitPath(route) {
		return ""
	}
	return coolifyRouteWithInternalPort(route, manifest.Port)
}

func coolifyRouteHasExplicitPath(route string) bool {
	parsed, err := url.Parse(route)
	if err != nil {
		return false
	}
	path := strings.TrimSpace(parsed.EscapedPath())
	return path != "" && path != "/"
}

func coolifyRouteWithInternalPort(route string, port int) string {
	if port <= 0 {
		return route
	}
	parsed, err := url.Parse(route)
	if err != nil || parsed.Host == "" || parsed.Port() != "" {
		return route
	}
	if coolifyRoutePortIsDefault(parsed.Scheme, port) {
		return route
	}
	host := parsed.Hostname()
	if host == "" {
		return route
	}
	parsed.Host = net.JoinHostPort(host, strconv.Itoa(port))
	return parsed.String()
}

func coolifyRoutePortIsDefault(scheme string, port int) bool {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "http":
		return port == 80
	case "https":
		return port == 443
	default:
		return false
	}
}

func normalizeComposeYAML(compose string) string {
	compose = strings.ReplaceAll(compose, "\r\n", "\n")
	compose = strings.Trim(compose, "\n")
	lines := strings.Split(compose, "\n")
	minIndent := -1
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := 0
		for indent < len(line) && line[indent] == ' ' {
			indent++
		}
		if minIndent == -1 || indent < minIndent {
			minIndent = indent
		}
	}
	if minIndent > 0 {
		for i, line := range lines {
			if strings.TrimSpace(line) == "" {
				continue
			}
			if len(line) >= minIndent {
				lines[i] = line[minIndent:]
			}
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n")) + "\n"
}
