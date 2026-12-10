package resolvedplan

import "strings"

// D-2026-12-10-02: compiler release provenance is not a compatibility gate.
// Publication dates are not carried by stored plans, so compatibility is
// decided mechanically by the full CUE schema, Definition and catalog checks.
// Keep compiler namespaces separate; product and fixture authorities never mix.
func (v *CUEContractValidator) requireBoundCompiler(plan ResolvedPlan) error {
	if v == nil || v.boundAuthority == nil || v.boundAuthority.compiler == "" {
		return nil
	}
	compiler, ok := plan["compilerVersion"].(string)
	if !ok || compiler == "" {
		return nil
	} // Full schema validation reports this.
	namespace, _, found := strings.Cut(compiler, "/")
	expectedNamespace, _, _ := strings.Cut(v.boundAuthority.compiler, "/")
	if found && namespace == expectedNamespace {
		return nil
	}
	return &CompilerVersionMismatchError{PlanCompiler: compiler, AuthorityCompiler: v.boundAuthority.compiler}
}
