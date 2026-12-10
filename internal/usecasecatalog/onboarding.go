package usecasecatalog

import (
	"fmt"
	"slices"
	"strings"
)

// firstStepKinds is the closed vocabulary of foundation.#UseCaseFirstStepKind.
var firstStepKinds = []string{"install_client", "connect_backup", "import_from", "invite_household", "show_on_screen"}

// maxOnboardingItems caps a use case's templates and first steps: the
// creation card holds one row of four, and simplicity beats completeness.
const maxOnboardingItems = 4

// validateOnboarding checks what CUE cannot express without the setting
// values: every template value fits its declared setting, every template and
// first step names a backend of the use case, and every preselected first step
// applies to the template's backend. CUE checks the same joins where it can;
// this keeps a generated catalog honest even when a projection skips CUE.
func validateOnboarding(useCase string, components []Component, settings []Setting, templates []Template, steps []FirstStep) error {
	backends := map[string]bool{}
	for _, component := range components {
		if component.Role == "primary" || component.Role == "alternative" {
			backends[component.ID] = true
		}
	}
	if len(steps) > maxOnboardingItems {
		return fmt.Errorf("use case %s declares %d first steps; at most %d", useCase, len(steps), maxOnboardingItems)
	}
	stepByID := map[string]FirstStep{}
	for _, step := range steps {
		if _, duplicate := stepByID[step.ID]; duplicate {
			return fmt.Errorf("use case %s declares first step %q twice", useCase, step.ID)
		}
		stepByID[step.ID] = step
		if !slices.Contains(firstStepKinds, step.Kind) {
			return fmt.Errorf("use case %s first step %s has unknown kind %q", useCase, step.ID, step.Kind)
		}
		if (step.Kind == "import_from") != (step.Source != "") {
			return fmt.Errorf("use case %s first step %s: only an import_from step names a source, and it must", useCase, step.ID)
		}
		if len(step.Alternatives) == 0 || strings.TrimSpace(step.Completion) == "" || !copyComplete(step.Label) || !copyComplete(step.Summary) {
			return fmt.Errorf("use case %s first step %s needs alternatives, a completion predicate and copy in de and en", useCase, step.ID)
		}
		for _, alternative := range step.Alternatives {
			if !backends[alternative] {
				return fmt.Errorf("use case %s first step %s names %q, which is not a backend of the use case", useCase, step.ID, alternative)
			}
		}
	}
	if len(templates) == 0 {
		return nil
	}
	if len(templates) < 2 || len(templates) > maxOnboardingItems {
		return fmt.Errorf("use case %s declares %d templates; between 2 and %d", useCase, len(templates), maxOnboardingItems)
	}
	settingByID := map[string]Setting{}
	for _, setting := range settings {
		settingByID[setting.ID] = setting
	}
	seen := map[string]bool{}
	recommended := 0
	for _, template := range templates {
		if seen[template.ID] {
			return fmt.Errorf("use case %s declares template %q twice", useCase, template.ID)
		}
		seen[template.ID] = true
		if template.Recommended {
			recommended++
		}
		if !copyComplete(template.Label) || !copyComplete(template.Summary) {
			return fmt.Errorf("use case %s template %s needs copy in de and en", useCase, template.ID)
		}
		if !backends[template.Alternative] {
			return fmt.Errorf("use case %s template %s starts with %q, which is not a backend of the use case", useCase, template.ID, template.Alternative)
		}
		for id, value := range template.Settings {
			setting, ok := settingByID[id]
			if !ok {
				return fmt.Errorf("use case %s template %s sets %q, which the use case does not declare", useCase, template.ID, id)
			}
			if !settingAccepts(setting, value) {
				return fmt.Errorf("use case %s template %s sets %s to a value the setting does not accept", useCase, template.ID, id)
			}
		}
		for _, ref := range template.FirstSteps {
			step, ok := stepByID[ref]
			if !ok {
				return fmt.Errorf("use case %s template %s preselects unknown first step %q", useCase, template.ID, ref)
			}
			if !slices.Contains(step.Alternatives, template.Alternative) {
				return fmt.Errorf("use case %s template %s preselects first step %s, which does not apply to %s", useCase, template.ID, ref, template.Alternative)
			}
		}
	}
	if recommended != 1 {
		return fmt.Errorf("use case %s marks %d templates recommended; exactly one", useCase, recommended)
	}
	return nil
}

// settingAccepts reports whether a template may fix value for setting: a bool
// for a toggle, a declared option for a choice. Free text is never a template
// value, because it belongs to one homelab.
func settingAccepts(setting Setting, value any) bool {
	switch setting.Kind {
	case "toggle":
		_, ok := value.(bool)
		return ok
	case "choice":
		id, ok := value.(string)
		return ok && slices.ContainsFunc(setting.Options, func(option SettingOption) bool { return option.ID == id })
	default:
		return false
	}
}

func copyComplete(text Copy) bool {
	return strings.TrimSpace(text.De) != "" && strings.TrimSpace(text.En) != ""
}
