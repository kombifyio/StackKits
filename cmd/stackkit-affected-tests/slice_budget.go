package main

import "strings"

const budgetedPackageScope = "changed-packages-budgeted"

// sliceBudgetSlowTests registers packages whose full test suite cannot fit the
// affected slice budget (AGENTS.md Kombify Development Standard rule 8: below
// two minutes target, five minutes hard) together with their measured slow
// top-level tests.
//
// A changed package without a focused selection normally runs its whole
// suite. A registered package runs with these tests skipped instead. A slow
// test still runs when it changes, when a changed file is bound to it, when a
// public boundary requires it, and in `mise run test:full`. A stale name only
// makes that fallback slower; it never removes a test that is still fast.
var sliceBudgetSlowTests = map[string][]string{
	"cmd/stackkit/commands": {
		"TestFederationControlCLISignsExactHomeAction",
		"TestSecretsRevealRequiresDeclaredOwnerCustody",
	},
	// Each of these evaluates the Architecture v2 CUE authority and took at
	// least one second with two CPUs. The generation-target and Terramate tests
	// need more than 4.5 GB of memory.
	"internal/architecturev2": {
		"TestAuthorizedRenderAndManagedOutputTransaction",
		"TestInitialStackSpecsResolveEveryAdvertisedGenerationTarget",
		"TestManagedOutputRejectsDotRootAndSymlinkedExistingTree",
		"TestTerramateStacksCoverEveryComposeBearingModuleInOrder",
		"TestVerifiedApplyAuthorizationOneShotExpiryAndTOCTOU",
		"TestVerifyCanonicalPlanRejectsRehashedFalseReadyState",
	},
	"internal/cue": {
		"TestArchitectureV2NegativeFixtures",
	},
}

func overSliceBudget(pattern string) bool {
	return len(sliceBudgetSlowTests[strings.TrimPrefix(pattern, "./")]) > 0
}

// budgetedPackageCommand is the package-slice fallback for a package over the
// slice budget. Tests that a public boundary requires stay in the run.
func budgetedPackageCommand(pattern string, required []string) testCommand {
	skip := sliceBudgetSlowTests[strings.TrimPrefix(pattern, "./")]
	for _, name := range required {
		skip = withoutString(skip, name)
	}
	args := []string{"go", "test", "-count=1", goTestTimeoutArg}
	if len(skip) > 0 {
		args = append(args, "-skip", exactTestRegex(skip))
	}
	return testCommand{
		Kind: "go", Scope: budgetedPackageScope, Argv: append(args, pattern),
		Reason: "run a changed package that is over the slice budget without its registered slow tests; they run when changed, bound, or required by a public boundary, and in mise run test:full",
	}
}
