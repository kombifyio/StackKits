package main

import (
	"regexp"
	"sort"
	"strings"
)

const planSchema = "kombify.stackkits/affected-test-plan/v1"

// focusedTestBatchSize bounds CUE-heavy changed-test execution without
// letting one package retain compiler state while another package's
// focused tests run.
const focusedTestBatchSize = 8

// goTestTimeoutArg is the hang guard for one `go test` process. Full
// Architecture v2 catalog evaluation in ./internal/cue is past 90s after
// the Media workload; cmd/stackkit/commands compile plus a generate proof
// also exceeds 90s of test-binary time on a cold Windows cache.
// ./internal/resolvedplan with nested t.Parallel() exceeds 180s on 2-core
// CI when batched with ./internal/architecturev2renderer (PR 1075 Fast Gate).
const goTestTimeoutArg = "-timeout=300s"

const kitInventoryParityTest = "TestProductKitsMatchesCUEDerivedAuthorityProfiles"

// rendererRegistryParityTest proves every catalog render unit hash equals the
// production renderer registry. It lives in ./internal/architecturev2, which a
// renderer-only change leaves compile-only (#2195 merged a stale catalog hash).
const rendererRegistryParityTest = "TestModuleCatalogRenderUnitsAreRegisteredExactlyByTheProductionRegistry"

type testCommand struct {
	Kind   string   `json:"kind"`
	Scope  string   `json:"scope"`
	Argv   []string `json:"argv"`
	Reason string   `json:"reason"`
}

type testPlan struct {
	SchemaVersion  string         `json:"schemaVersion"`
	BaseRef        string         `json:"baseRef"`
	MergeBase      string         `json:"mergeBase"`
	ChangedFiles   []string       `json:"changedFiles"`
	Classification classification `json:"classification"`
	Commands       []testCommand  `json:"commands"`
	Warnings       []string       `json:"warnings,omitempty"`
}

func affectedGoCommands(selection affectedGoSelection, changedTests, changedTestTags map[string][]string) []testCommand {
	type focusedSelection struct {
		pattern string
		tests   []string
		tags    []string
	}
	focusedSelections := []focusedSelection{}
	fullPatterns := []string{}
	budgetedPatterns := []string{}
	compileOnlyPatterns := append([]string(nil), selection.CompileOnly...)
	taggedCompilePatterns := map[string][]string{}
	selectTests := func(pattern string, fallback *[]string) {
		dir := strings.TrimPrefix(pattern, "./")
		if dir == "." {
			dir = "."
		}
		selected, focused := changedTests[dir]
		tags := sortedUnique(changedTestTags[dir])
		if required, packageFallback := selection.Required[dir]; packageFallback {
			*fallback = append(*fallback, pattern)
			if len(tags) == 0 {
				return
			}
			// The default package slice cannot execute publisher-tagged tests.
			// Keep their dropped focus as well as the independent package slice.
			selected, focused = required, true
		}
		tests := sortedUnique(selected)
		if len(tests) == 0 {
			if len(tags) > 0 {
				key := strings.Join(tags, ",")
				taggedCompilePatterns[key] = append(taggedCompilePatterns[key], pattern)
				return
			}
			if focused {
				compileOnlyPatterns = append(compileOnlyPatterns, pattern)
				return
			}
			*fallback = append(*fallback, pattern)
			return
		}
		focusedSelections = append(focusedSelections, focusedSelection{pattern: pattern, tests: tests, tags: tags})
	}
	for _, pattern := range selection.Changed {
		if overSliceBudget(pattern) {
			selectTests(pattern, &budgetedPatterns)
		} else {
			selectTests(pattern, &fullPatterns)
		}
	}
	for _, pattern := range selection.TestOnly {
		selectTests(pattern, &compileOnlyPatterns)
	}

	commands := []testCommand{}
	for _, focused := range focusedSelections {
		for start := 0; start < len(focused.tests); start += focusedTestBatchSize {
			end := min(start+focusedTestBatchSize, len(focused.tests))
			batch := focused.tests[start:end]
			args := []string{"go", "test", "-count=1", goTestTimeoutArg}
			if len(focused.tags) > 0 {
				args = append(args, "-tags", strings.Join(focused.tags, ","))
			}
			args = append(args, "-run", exactTestRegex(batch))
			args = append(args, focused.pattern)
			commands = append(commands, testCommand{
				Kind: "go", Scope: "changed-test-functions", Argv: args,
				Reason: "compile one changed package and run a bounded batch of only test functions changed in this slice",
			})
		}
	}
	for _, pattern := range fullPatterns {
		// The executor's hang guard is per subprocess, while go test's timeout
		// is per package. Combining independently bounded packages incorrectly
		// charges all of them against one package's five-minute allowance.
		args := []string{"go", "test", "-count=1", goTestTimeoutArg}
		commands = append(commands, testCommand{
			Kind: "go", Scope: "changed-packages", Argv: append(args, pattern),
			Reason: "run one changed package under its own unchanged timeout; production changes have no complete explicit test boundary",
		})
	}
	for _, pattern := range budgetedPatterns {
		commands = append(commands, budgetedPackageCommand(pattern, selection.Required[strings.TrimPrefix(pattern, "./")]))
	}
	if len(compileOnlyPatterns) > 0 {
		args := []string{"go", "test", "-count=1", goTestTimeoutArg, "-run", "^$"}
		args = append(args, sortedUnique(compileOnlyPatterns)...)
		commands = append(commands, testCommand{
			Kind: "go", Scope: "changed-compile", Argv: args,
			Reason: "compile changed packages with an explicit compile-only boundary; this is not behavioral execution evidence",
		})
	}
	tagSets := make([]string, 0, len(taggedCompilePatterns))
	for tags := range taggedCompilePatterns {
		tagSets = append(tagSets, tags)
	}
	sort.Strings(tagSets)
	for _, tags := range tagSets {
		args := []string{"go", "test", "-count=1", goTestTimeoutArg, "-tags", tags, "-run", "^$"}
		args = append(args, sortedUnique(taggedCompilePatterns[tags])...)
		commands = append(commands, testCommand{
			Kind: "go", Scope: "changed-compile", Argv: args,
			Reason: "compile changed build-tagged test packages without running unrelated tests",
		})
	}
	if len(selection.Reverse) > 0 {
		args := []string{"go", "test", "-count=1", goTestTimeoutArg, "-run", "^$"}
		args = append(args, selection.Reverse...)
		commands = append(commands, testCommand{
			Kind: "go", Scope: "reverse-dependent-compile", Argv: args,
			Reason: "compile bounded direct reverse dependents without running unrelated test suites",
		})
	}
	return commands
}

func exactTestRegex(names []string) string {
	names = sortedUnique(names)
	escaped := make([]string, 0, len(names))
	for _, name := range names {
		escaped = append(escaped, regexp.QuoteMeta(name))
	}
	return "^(" + strings.Join(escaped, "|") + ")$"
}

func sortedUnique(values []string) []string {
	set := map[string]struct{}{}
	for _, value := range values {
		if value != "" {
			set[value] = struct{}{}
		}
	}
	return sortedKeys(set)
}

func sortedKeys(values map[string]struct{}) []string {
	result := make([]string, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}
