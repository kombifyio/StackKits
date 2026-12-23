package resolvedplan

import (
	"errors"
	"slices"
	"strings"

	cueerrors "cuelang.org/go/cue/errors"
)

// RefusedStackSpecFields names the StackSpec fields a contract refusal is
// about, for example access.cloud-public-admin.exposure, sorted. It is empty
// when the refusal names none and never carries a stored value.
func RefusedStackSpecFields(err error) []string {
	var fields []string
	var decision *PrivilegedRouteOwnerDecision
	if errors.As(err, &decision) {
		for _, ref := range decision.SettlementPolicyRefs() {
			fields = append(fields, "access."+ref+".exposure")
		}
		fields = append(fields, decision.retiredFields...)
	}
	var refusal cueerrors.Error
	if errors.As(err, &refusal) {
		for _, entry := range cueerrors.Errors(refusal) {
			path := entry.Path()
			root := slices.Index(path, "spec")
			if root < 0 || root > 1 || root == len(path)-1 {
				continue
			}
			labels := slices.Clone(path[root+1:])
			for index, label := range labels {
				labels[index] = strings.Trim(label, `"`)
			}
			fields = append(fields, strings.Join(labels, "."))
		}
	}
	slices.Sort(fields)
	fields = slices.Compact(fields)
	// A refused choice is reported at the choice and at its members; only the
	// member is a field to correct.
	return slices.DeleteFunc(slices.Clone(fields), func(field string) bool {
		return slices.ContainsFunc(fields, func(other string) bool { return strings.HasPrefix(other, field+".") })
	})
}
