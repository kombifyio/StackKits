package coolify

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

func containsForbiddenACMESubstring(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return false
	}
	for _, needle := range forbiddenACMESubstrings {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func formatForbiddenSettingError(service, field, settingName string) error {
	safeKey := sanitizeSettingName(field, settingName)
	return fmt.Errorf("coolify proxy guard: service %q field %q setting %q enables forbidden ACME/TLS or external proxy configuration", service, field, safeKey)
}

func sanitizeSettingName(field, rawKey string) string {
	k := strings.TrimSpace(rawKey)
	if idx := strings.IndexByte(k, '='); idx >= 0 {
		k = strings.TrimSpace(k[:idx])
	}
	if k == "" {
		return "<unnamed>"
	}
	// Never include URLs, credentials, or whitespace-bearing values in diagnostics.
	if strings.Contains(k, "://") || strings.Contains(k, "@") || strings.ContainsAny(k, " \t\r\n") {
		return "<redacted>"
	}
	if (field == "command" || field == "entrypoint") && !strings.HasPrefix(k, "-") {
		return "<arg>"
	}
	return k
}

func validateCommandField(service, field string, value any) error {
	tokens := extractCommandTokens(value)
	for _, tok := range tokens {
		keyPart, valPart, hasEq := strings.Cut(tok, "=")
		if containsForbiddenACMESubstring(keyPart) || (hasEq && containsForbiddenACMESubstring(valPart)) {
			return formatForbiddenSettingError(service, field, keyPart)
		}
	}
	return nil
}

func extractCommandTokens(value any) []string {
	switch v := value.(type) {
	case nil:
		return nil
	case string:
		return strings.Fields(v)
	case []any:
		var out []string
		for _, item := range v {
			out = append(out, extractCommandTokens(item)...)
		}
		return out
	default:
		return []string{fmt.Sprint(v)}
	}
}

func validateKeyValueField(service, field string, value any) error {
	switch v := value.(type) {
	case nil:
		return nil
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if containsForbiddenACMESubstring(k) || valueContainsForbiddenACME(v[k]) {
				return formatForbiddenSettingError(service, field, k)
			}
		}
		return nil
	case []any:
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return fmt.Errorf("coolify proxy guard: service %q %s: non-string entry is not allowed", service, field)
			}
			k, val, hasEq := strings.Cut(s, "=")
			if containsForbiddenACMESubstring(k) || (hasEq && containsForbiddenACMESubstring(val)) {
				return formatForbiddenSettingError(service, field, k)
			}
		}
		return nil
	case string:
		for _, tok := range strings.Fields(v) {
			k, val, hasEq := strings.Cut(tok, "=")
			if containsForbiddenACMESubstring(k) || (hasEq && containsForbiddenACMESubstring(val)) {
				return formatForbiddenSettingError(service, field, k)
			}
		}
		return nil
	default:
		if containsForbiddenACMESubstring(fmt.Sprint(v)) {
			return formatForbiddenSettingError(service, field, "<unnamed>")
		}
		return nil
	}
}

func valueContainsForbiddenACME(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return containsForbiddenACMESubstring(v)
	case []any:
		return slices.ContainsFunc(v, valueContainsForbiddenACME)
	case map[string]any:
		for k, val := range v {
			if containsForbiddenACMESubstring(k) || valueContainsForbiddenACME(val) {
				return true
			}
		}
		return false
	default:
		return containsForbiddenACMESubstring(fmt.Sprint(v))
	}
}
