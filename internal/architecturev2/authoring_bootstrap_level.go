package architecturev2

import (
	"fmt"
	"strings"
)

// applyInitialBootstrapLevel materializes an explicit install.bootstrapLevel
// into every new StackSpec. CUE carries no default, so init and install always
// write one: the operator's explicit choice (explicit_stack_override unless a
// caller names another provenance, such as the Unifier's unifier_proposal) or
// the system default tailored.
func applyInitialBootstrapLevel(spec map[string]any, level, source string) error {
	level = strings.ToLower(strings.TrimSpace(level))
	source = strings.TrimSpace(source)
	switch level {
	case "":
		if source != "" {
			return fmt.Errorf("bootstrap level source %q needs an explicit bootstrap level", source)
		}
		level, source = "tailored", "system_default"
	case "clean", "identity", "tailored":
		if source == "" {
			source = "explicit_stack_override"
		}
	default:
		return fmt.Errorf("invalid bootstrap level %q: expected \"clean\", \"identity\" or \"tailored\"", level)
	}
	switch source {
	case "unifier_proposal", "system_default", "explicit_stack_override", "upgrade_migrated":
	default:
		return fmt.Errorf("invalid bootstrap level source %q", source)
	}
	install, _ := spec["install"].(map[string]any)
	if install == nil {
		install = map[string]any{}
		spec["install"] = install
	}
	install["bootstrapLevel"] = level
	install["bootstrapLevelSource"] = source
	return nil
}

// applyHostBaseline writes the #SystemIntentV2 host baseline the operator
// chose. Empty values keep the CUE defaults; CUE validates the result.
func applyHostBaseline(spec map[string]any, timezone, locale string) {
	timezone, locale = strings.TrimSpace(timezone), strings.TrimSpace(locale)
	if timezone == "" && locale == "" {
		return
	}
	system, _ := spec["system"].(map[string]any)
	if system == nil {
		system = map[string]any{}
		spec["system"] = system
	}
	if timezone != "" {
		system["timezone"] = timezone
	}
	if locale != "" {
		system["locale"] = locale
	}
}
