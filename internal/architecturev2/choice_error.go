package architecturev2

import (
	"fmt"
	"strings"
)

// ChoiceProblem names what is wrong with an application or profile a person
// selected, or did not select, while authoring intent.
type ChoiceProblem string

const (
	// ChoiceMissing: a use case has no application selected.
	ChoiceMissing ChoiceProblem = "missing"
	// ChoiceUnknownUseCase: the kit does not offer this use case.
	ChoiceUnknownUseCase ChoiceProblem = "unknown_use_case"
	// ChoiceUnknownApplication: the use case does not offer this application.
	ChoiceUnknownApplication ChoiceProblem = "unknown_application"
	// ChoiceNotSelected: an application was named for a use case that is not selected.
	ChoiceNotSelected ChoiceProblem = "not_selected"
	// ChoiceProfileMissing: a module needs a profile and none was selected.
	ChoiceProfileMissing ChoiceProblem = "profile_missing"
	// ChoiceUnknownProfile: the module does not offer this profile.
	ChoiceUnknownProfile ChoiceProblem = "unknown_profile"
)

// ChoiceError is the cause of an invalid_stackspec failure that the person can
// solve by choosing differently. It carries only names from the catalog and the
// rejected input, so adapters can say what is missing in their own words.
type ChoiceError struct {
	Problem ChoiceProblem
	Kit     string
	// Subjects are the use cases or the one module the problem is about.
	Subjects []string
	// Value is the rejected name, empty when nothing was chosen.
	Value string
	// Options are the names the catalog accepts instead.
	Options []string
	// Field is the catalog field of a profile problem, such as computeProfiles.
	Field string
	// NoDefault lists the applications of every use case among Subjects for
	// which the catalog recommends none, so it needs an explicit choice.
	NoDefault map[string][]string
}

func (e *ChoiceError) Error() string {
	subject := strings.Join(e.Subjects, ", ")
	switch e.Problem {
	case ChoiceMissing:
		return fmt.Sprintf("native v2alpha2 requires --use-case-alternative %s=<alternative>", strings.Join(e.Subjects, "=<alternative> --use-case-alternative "))
	case ChoiceUnknownUseCase:
		return fmt.Sprintf("use case %q is not declared by %s", e.Value, e.Kit)
	case ChoiceUnknownApplication:
		return fmt.Sprintf("use case %q does not declare alternative %q", subject, e.Value)
	case ChoiceNotSelected:
		return fmt.Sprintf("use case %q is not selected; add it explicitly first", subject)
	case ChoiceProfileMissing:
		return fmt.Sprintf("module %q requires an explicit %s selection", subject, e.Field)
	case ChoiceUnknownProfile:
		return fmt.Sprintf("module %q does not declare %s profile %q", subject, e.Field, e.Value)
	}
	return "the selection is not valid"
}

func choiceError(choice ChoiceError) error {
	return resolveError(ErrInvalidStackSpec, choice.Error(), &choice)
}

// workloadApplications names the applications a workload contract offers.
func workloadApplications(contract map[string]any) []string {
	alternatives, _ := contract["alternatives"].([]any)
	var ids []string
	for _, raw := range alternatives {
		alternative, _ := raw.(map[string]any)
		if id, _ := alternative["id"].(string); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// withoutDefault returns the applications of those use cases for which neither
// the kit nor the catalog recommends one.
func withoutDefault(ids []string, workloadsByID map[string]map[string]any, seeded map[string]string) map[string][]string {
	result := map[string][]string{}
	for _, id := range ids {
		recommended, _ := workloadsByID[id]["defaultAlternative"].(string)
		if recommended == "" && seeded[id] == "" {
			result[id] = workloadApplications(workloadsByID[id])
		}
	}
	return result
}
