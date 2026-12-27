package coolify

import (
	"fmt"
	"strconv"
	"strings"
)

func validatePortEntry(service string, entry any) error {
	switch v := entry.(type) {
	case int:
		if v == 80 || v == 443 {
			return fmt.Errorf("coolify proxy guard: service %q binds forbidden host port %d", service, v)
		}
		return nil
	case uint64:
		if v == 80 || v == 443 {
			return fmt.Errorf("coolify proxy guard: service %q binds forbidden host port %d", service, v)
		}
		return nil
	case string:
		return validateShortPortSpec(service, v)
	case map[string]any:
		published, hasPublished := v["published"]
		if !hasPublished || published == nil {
			return nil
		}
		switch p := published.(type) {
		case int:
			if p == 80 || p == 443 {
				return fmt.Errorf("coolify proxy guard: service %q binds forbidden host port %d", service, p)
			}
			return nil
		case string:
			return validatePortRange(service, p)
		default:
			return fmt.Errorf("coolify proxy guard: service %q has unsupported published port type %T", service, published)
		}
	default:
		return fmt.Errorf("coolify proxy guard: service %q has unsupported port entry type %T", service, entry)
	}
}

func validateShortPortSpec(service, spec string) error {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return nil
	}
	// Strip protocol suffix (e.g. /tcp, /udp).
	if slash := strings.IndexByte(trimmed, '/'); slash >= 0 {
		trimmed = trimmed[:slash]
	}
	// Handle bracketed IPv6 host binding like [::]:443:443 or [fd00::1]:80:80.
	if strings.HasPrefix(trimmed, "[") {
		end := strings.IndexByte(trimmed, ']')
		if end < 0 {
			return fmt.Errorf("coolify proxy guard: service %q has malformed IPv6 port binding", service)
		}
		rest := strings.TrimPrefix(trimmed[end+1:], ":")
		parts := strings.Split(rest, ":")
		if len(parts) == 0 {
			return nil
		}
		return validatePortRange(service, parts[0])
	}
	parts := strings.Split(trimmed, ":")
	switch len(parts) {
	case 1:
		// Single port e.g. "80" or "80-82" publishes the same host port or
		// allocates; treat explicit 80/443 as forbidden fail-closed.
		return validatePortRange(service, parts[0])
	case 2:
		// host:container
		return validatePortRange(service, parts[0])
	case 3:
		// ip:host:container
		return validatePortRange(service, parts[1])
	default:
		return fmt.Errorf("coolify proxy guard: service %q has malformed port mapping", service)
	}
}

func validatePortRange(service, raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	startStr, endStr, isRange := strings.Cut(trimmed, "-")
	startPort, err := strconv.Atoi(strings.TrimSpace(startStr))
	if err != nil {
		return fmt.Errorf("coolify proxy guard: service %q has non-numeric host port", service)
	}
	endPort := startPort
	if isRange {
		endPort, err = strconv.Atoi(strings.TrimSpace(endStr))
		if err != nil {
			return fmt.Errorf("coolify proxy guard: service %q has non-numeric host port range", service)
		}
	}
	if startPort > endPort {
		startPort, endPort = endPort, startPort
	}
	if (80 >= startPort && 80 <= endPort) || (443 >= startPort && 443 <= endPort) {
		return fmt.Errorf("coolify proxy guard: service %q binds forbidden host port range %q (Kit-Traefik owns 80/443)", service, raw)
	}
	return nil
}
