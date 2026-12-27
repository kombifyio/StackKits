package coolify

import (
	"fmt"
	"path"
	"strings"
)

func validateEnvFileField(service string, raw any, verified map[string]bool) error {
	switch v := raw.(type) {
	case nil:
		return nil
	case string:
		p := strings.TrimSpace(v)
		if p == "" || verified[p] {
			return nil
		}
		return fmt.Errorf("coolify proxy guard: service %q field %q declares unverified external environment file", service, "env_file")
	case []any:
		for _, item := range v {
			if err := validateEnvFileItem(service, item, verified); err != nil {
				return err
			}
		}
		return nil
	case map[string]any:
		return validateEnvFileItem(service, v, verified)
	default:
		return fmt.Errorf("coolify proxy guard: service %q field %q has unsupported env_file declaration", service, "env_file")
	}
}

func validateEnvFileItem(service string, item any, verified map[string]bool) error {
	switch e := item.(type) {
	case string:
		p := strings.TrimSpace(e)
		if p == "" || verified[p] {
			return nil
		}
		return fmt.Errorf("coolify proxy guard: service %q field %q declares unverified external environment file", service, "env_file")
	case map[string]any:
		rawPath, _ := e["path"].(string)
		p := strings.TrimSpace(rawPath)
		if p != "" && verified[p] {
			return nil
		}
		return fmt.Errorf("coolify proxy guard: service %q field %q declares unverified external environment file", service, "env_file")
	default:
		return fmt.Errorf("coolify proxy guard: service %q field %q declares unverified external environment file", service, "env_file")
	}
}

func validateConfigEntry(service string, entry any, verified map[string]bool) error {
	switch c := entry.(type) {
	case string:
		name := strings.TrimSpace(c)
		if name != "" && verified[name] {
			return nil
		}
		return fmt.Errorf("coolify proxy guard: service %q field %q declares unverified external config source", service, "configs")
	case map[string]any:
		src, _ := c["source"].(string)
		src = strings.TrimSpace(src)
		if src != "" && verified[src] {
			return nil
		}
		return fmt.Errorf("coolify proxy guard: service %q field %q declares unverified external config source", service, "configs")
	default:
		return fmt.Errorf("coolify proxy guard: service %q field %q declares unverified external config source", service, "configs")
	}
}

func validateVolumeEntry(service string, entry any, verified map[string]bool) error {
	var source, target string
	switch v := entry.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return nil
		}
		parts := strings.Split(trimmed, ":")
		switch len(parts) {
		case 1:
			target = strings.TrimSpace(parts[0])
		default:
			source = strings.TrimSpace(parts[0])
			target = strings.TrimSpace(parts[1])
		}
	case map[string]any:
		if s, ok := v["source"].(string); ok {
			source = strings.TrimSpace(s)
		}
		if t, ok := v["target"].(string); ok {
			target = strings.TrimSpace(t)
		}
	default:
		return fmt.Errorf("coolify proxy guard: service %q field %q has unsupported volume entry", service, "volumes")
	}
	if source != "" && verified[source] {
		return nil
	}
	if isForbiddenProxyConfigMount(source) || isForbiddenProxyConfigMount(target) {
		return fmt.Errorf("coolify proxy guard: service %q field %q mounts unverified Traefik/ACME config or state", service, "volumes")
	}
	return nil
}

func isForbiddenProxyConfigMount(rawPath string) bool {
	p := strings.ToLower(strings.TrimSpace(rawPath))
	if p == "" {
		return false
	}
	cleaned := path.Clean(strings.ReplaceAll(p, "\\", "/"))
	base := path.Base(cleaned)
	switch base {
	case "traefik.yml", "traefik.yaml", "traefik.toml", "traefik.json",
		"acme.json", "dynamic.yml", "dynamic.yaml", "dynamic.toml":
		return true
	}
	if cleaned == "/etc/traefik" || strings.HasPrefix(cleaned, "/etc/traefik/") ||
		cleaned == "etc/traefik" || strings.HasPrefix(cleaned, "etc/traefik/") {
		return true
	}
	for _, needle := range []string{"traefik.yml", "traefik.yaml", "traefik.toml", "acme", "letsencrypt", "certresolver"} {
		if strings.Contains(cleaned, needle) {
			return true
		}
	}
	return false
}
