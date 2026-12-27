package main

import "strings"

func buildPlan(input plannerInput) testPlan {
	maxReverse := input.MaxReverse
	if maxReverse < 0 {
		maxReverse = 0
	}

	files := sortedUnique(normalizePaths(input.ChangedFiles))
	classes := classifyFiles(files)
	coreRoots := input.CoreCUERoots
	if coreRoots == nil {
		coreRoots = coreCUERoots
	}
	commands := []testCommand{{
		Kind:   "hygiene",
		Scope:  "changed-files",
		Argv:   []string{"git", "diff", "--check", input.MergeBase, "--", ".", homelabPathspec},
		Reason: "catch whitespace errors only in the candidate diff",
	}}
	goSelection := affectedGoSelectionWithInert(files, input.GoPackages, maxReverse, input.InertGoFiles)
	if classes.GoShared {
		changed := make(map[string]struct{}, len(goSelection.Changed))
		for _, pattern := range goSelection.Changed {
			changed[pattern] = struct{}{}
		}
		for _, anchor := range []string{"./internal/architecturev2", "./internal/resolvedplan"} {
			if _, alreadyChanged := changed[anchor]; !alreadyChanged {
				goSelection.Reverse = append(goSelection.Reverse, anchor)
			}
		}
		goSelection.Reverse = sortedUnique(goSelection.Reverse)
	}
	focusedTests := focusedGoTests(files, input.ChangedTests)
	publicBoundaryCommands := applyPublicTestBoundaries(files, input.InertGoFiles, &goSelection, focusedTests, input.PublisherOnly)
	// This executable is js/wasm-only. The WebMCP build compiles and executes
	// its real target; a native go test has no buildable source files.
	const capacityWasmPattern = "./cmd/stackkit-capacity-wasm"
	goSelection.Changed = withoutString(goSelection.Changed, capacityWasmPattern)
	goSelection.CompileOnly = withoutString(goSelection.CompileOnly, capacityWasmPattern)
	goSelection.Reverse = withoutString(goSelection.Reverse, capacityWasmPattern)
	testTags := make(map[string][]string, len(input.ChangedTestTags))
	for dir, tags := range input.ChangedTestTags {
		testTags[dir] = tags
	}
	for dir, tests := range input.PublisherOnly {
		delete(goSelection.Required, dir)
		focusedTests[dir] = sortedUnique(append(focusedTests[dir], tests...))
		testTags[dir] = []string{"publisher"}
	}
	// Architecture v2 CUE changes must keep the embedded authority and renderer
	// buildable. Bundle drift is `mise run generate:architecture-v2`. A CUE-only
	// slice therefore compile-checks those packages instead of executing
	// unrelated historical tests. Direct Go changes retain their normal
	// changed-package or focused-test selection.
	if anyPathUnder(files, architectureAuthoritySources...) {
		const authorityPackage = "internal/architecturev2"
		const authorityPattern = "./" + authorityPackage
		if !anyGoPathUnder(files, authorityPackage+"/") {
			// Bundle drift is `mise run generate:architecture-v2`. Compile the
			// embed so a missing generated file still fails closed. Do not
			// select a Go test that does not exist.
			goSelection.Changed = withoutString(goSelection.Changed, authorityPattern)
			goSelection.Reverse = withoutString(goSelection.Reverse, authorityPattern)
			goSelection.CompileOnly = sortedUnique(append(goSelection.CompileOnly, authorityPattern))
			delete(focusedTests, authorityPackage)
		}

		const rendererPackage = "internal/architecturev2renderer"
		const rendererPattern = "./" + rendererPackage
		if !anyGoPathUnder(files, rendererPackage+"/") {
			goSelection.Changed = withoutString(goSelection.Changed, rendererPattern)
			goSelection.Reverse = withoutString(goSelection.Reverse, rendererPattern)
			goSelection.CompileOnly = sortedUnique(append(goSelection.CompileOnly, rendererPattern))
		}
	}
	// A kit root holds the documents that define what a kit IS: its
	// KitDefinition (stackfile.cue), its exported metadata (stackkit.yaml) and
	// its reality grading (mode_matrix.cue). CUE vet validates them; a kit edit
	// additionally runs the Go product-kit inventory parity boundary. Bundle
	// drift stays on `mise run generate:architecture-v2`.
	if anyPathUnder(files, kitRoots...) {
		const authorityPattern = "./internal/architecturev2"
		goSelection.CompileOnly = withoutString(goSelection.CompileOnly, authorityPattern)
		goSelection.Reverse = withoutString(goSelection.Reverse, authorityPattern)
		if !slicesContain(goSelection.Changed, authorityPattern) {
			goSelection.Changed = sortedUnique(append(goSelection.Changed, authorityPattern))
		}
		focusedTests["internal/architecturev2"] = sortedUnique(append(
			focusedTests["internal/architecturev2"],
			kitInventoryParityTest,
		))
	}
	// A renderer contract hash and its catalog literal change on opposite sides
	// of the package boundary: a renderer schema edit or a catalog edit runs the
	// parity proof, unless the whole authority package already runs.
	if anyGoPathUnder(files, "internal/architecturev2renderer/") || anyPathUnder(files, "foundation/architecture_v2") {
		const authorityPattern = "./internal/architecturev2"
		// An explicit empty focus is the compile-only marker, not a full run.
		_, focused := focusedTests["internal/architecturev2"]
		fullyRun := slicesContain(goSelection.Changed, authorityPattern) && !focused
		if !fullyRun {
			goSelection.CompileOnly = withoutString(goSelection.CompileOnly, authorityPattern)
			goSelection.Reverse = withoutString(goSelection.Reverse, authorityPattern)
			goSelection.TestOnly = withoutString(goSelection.TestOnly, authorityPattern)
			if !slicesContain(goSelection.Changed, authorityPattern) {
				goSelection.Changed = sortedUnique(append(goSelection.Changed, authorityPattern))
			}
			focusedTests["internal/architecturev2"] = sortedUnique(append(
				focusedTests["internal/architecturev2"],
				rendererRegistryParityTest,
			))
		}
	}
	goPatterns := sortedUnique(append(append(append([]string(nil), goSelection.Changed...), goSelection.CompileOnly...), goSelection.Reverse...))
	classes.GoPackages = append([]string(nil), goPatterns...)
	commands = append(commands, affectedGoCommands(goSelection, focusedTests, testTags)...)
	commands = append(commands, publicBoundaryCommands...)
	if input.PublisherPresent && publisherBuildAffected(files, classes.GoShared, input.PublisherClosure) {
		commands = append(commands, testCommand{
			Kind:  "go",
			Scope: "publisher-compile",
			Argv:  []string{"go", "test", "-count=1", goTestTimeoutArg, "-tags", "publisher", "-run", "^$", packagePattern(publisherCommandDir)},
			Reason: "compile the tag-gated publisher (mise run build:publisher) when go.mod, go.sum or a package in its build closure changes; " +
				"the ordinary build never sees its publisher-only sources",
		})
	}
	if input.ContractProofPresent && contractProofAffected(files, classes.GoShared, input.ContractProofClosure) {
		commands = append(commands,
			testCommand{
				Kind:   "contract",
				Scope:  "contract-proof-cli",
				Argv:   []string{"node", cliBuildScript, "--target", "stackkit"},
				Reason: "build the development CLI (mise run build:cli) for the packaged contract proof",
			},
			testCommand{
				Kind:   "contract",
				Scope:  "contract-proof",
				Argv:   []string{"./build/stackkit", "contract-proof", "--repo-root", "."},
				Reason: "reproduce the packaged Architecture v2 contract fixture the public release candidate verifies, after a module, Foundation CUE, fixture, authority or verifier change",
			},
		)
	}

	if classes.CUEShared {
		commands = append(commands, testCommand{
			Kind:   "cue",
			Scope:  "shared-contract-and-core-consumers",
			Argv:   append([]string{"cue", "vet", "-c=false"}, coreRoots...),
			Reason: "shared CUE schemas can affect each core kit but intentionally remain incomplete until bound to concrete plans",
		})
	} else if len(classes.CUEKits) > 0 {
		args := []string{"cue", "vet"}
		for _, kit := range classes.CUEKits {
			args = append(args, "./"+kit+"/...")
		}
		commands = append(commands, testCommand{
			Kind:   "cue",
			Scope:  "changed-kits",
			Argv:   args,
			Reason: "validate only changed kit roots",
		})
	}
	if len(classes.CUEModules) > 0 {
		args := []string{"cue", "vet", "-c=false"}
		for _, module := range classes.CUEModules {
			args = append(args, "./modules/"+module+"/...")
		}
		commands = append(commands, testCommand{
			Kind:   "cue",
			Scope:  "changed-modules",
			Argv:   args,
			Reason: "validate only changed module slugs",
		})
	}

	if classes.Website && input.WebsiteSource {
		commands = append(commands,
			testCommand{
				Kind:   "website",
				Scope:  "dependencies",
				Argv:   []string{"node", "scripts/ensure-website-deps.mjs"},
				Reason: "prepare locked website and linked WebMCP dependencies when absent or changed",
			},
			testCommand{
				Kind:   "website",
				Scope:  "source",
				Argv:   []string{"pnpm", "--dir", "website", "run", "check"},
				Reason: "type-check and validate website source without building",
			},
			testCommand{
				Kind:   "website",
				Scope:  "public-boundary",
				Argv:   []string{"node", "scripts/release/check-website.mjs", "source"},
				Reason: "validate the private/public website source boundary",
			},
		)
		if websiteBuildAffected(files) {
			// CI-CD-PLATFORM-STANDARD §4.6: a bundler config or dependency
			// change can break only the production build, which typechecking
			// never runs. Same command Render's buildCommand runs in website/.
			commands = append(commands, testCommand{
				Kind:   "website",
				Scope:  "production-build",
				Argv:   []string{"env", "NODE_ENV=production", "pnpm", "--dir", "website", "run", "build"},
				Reason: "run the deploy's production build when bundler config or dependency manifests change",
			})
		}
	}
	if classes.WebMCP {
		commands = append(commands,
			testCommand{
				Kind:   "website",
				Scope:  "webmcp-dependencies",
				Argv:   []string{"pnpm", "--dir", "webmcp", "install", "--frozen-lockfile"},
				Reason: "install the locked public WebMCP contract toolchain on a clean runner",
			},
			testCommand{
				Kind:   "website",
				Scope:  "webmcp-contract",
				Argv:   []string{"pnpm", "--dir", "webmcp", "run", "check"},
				Reason: "build the generated schemas, authority projection and browser-tool contract",
			},
			testCommand{
				Kind:   "website",
				Scope:  "webmcp-reference-dependencies",
				Argv:   []string{"pnpm", "--dir", "webmcp/reference-host", "install", "--frozen-lockfile"},
				Reason: "install the locked public reference-host toolchain on a clean runner",
			},
			testCommand{
				Kind:   "website",
				Scope:  "webmcp-reference-check",
				Argv:   []string{"pnpm", "--dir", "webmcp/reference-host", "run", "check"},
				Reason: "type-check the public reference host against the shared planner component",
			},
			testCommand{
				Kind:   "website",
				Scope:  "webmcp-reference-build",
				Argv:   []string{"pnpm", "--dir", "webmcp/reference-host", "run", "build"},
				Reason: "build the independently reproducible public reference host",
			},
		)
	}
	if classes.OpenAPIProjection {
		commands = append(commands, testCommand{
			Kind:   "contract",
			Scope:  "stackaction-generated-openapi",
			Argv:   []string{"go", "run", "./internal/contractgen/stackactiongen/cmd", "-repo-root", ".", "-check"},
			Reason: "verify the CUE-owned StackAction regions of the canonical OpenAPI contract",
		})
	}
	statusSurfacesChanged := anyPathUnder(files,
		"scripts/derive-status-surfaces.mjs",
		"README.md",
		"STATUS.md",
		"docs/RELEASE.md",
		".goreleaser.yaml",
		"basement-kit/stackkit.yaml",
		"cloud-kit/stackkit.yaml",
		"modern-homelab/stackkit.yaml",
	)
	warnings := []string{}
	if classes.Website && !input.WebsiteSource {
		warnings = append(warnings, "website checks are not applicable to a repository surface without website/")
	}
	if statusSurfacesChanged && !input.StatusSurfaceGate {
		warnings = append(warnings, "private-only status-surface gate is not applicable to this curated repository surface")
	}
	if input.GoListWarning != "" {
		warnings = append(warnings, input.GoListWarning)
	}
	if input.TestDiscoveryWarning != "" {
		warnings = append(warnings, input.TestDiscoveryWarning)
	}
	if len(classes.Unknown) > 0 {
		warnings = append(warnings, "unknown paths receive hygiene checks only; the planner never falls back to go test ./...")
	}
	if input.StatusSurfaceGate && useCaseTruthTableAffected(files) {
		commands = append(commands, testCommand{
			Kind: "node", Scope: "use-case-table-parity",
			Argv:   []string{"node", "scripts/docs/use-case-overview.mjs", "--check", "--tables-only"},
			Reason: "execute the documentation CLI and check shared CUE-derived tables without runtime or test claims",
		})
	}

	for _, command := range commands {
		if command.Scope == budgetedPackageScope {
			warnings = append(warnings, command.Argv[len(command.Argv)-1]+" is over the affected slice budget: this slice skips its unselected registered slow tests, which run in mise run test:full")
		}
	}
	if len(files) == 0 {
		warnings = append(warnings, "no changes relative to the selected merge base or in the working tree")
	}

	return testPlan{
		SchemaVersion:  planSchema,
		BaseRef:        input.BaseRef,
		MergeBase:      input.MergeBase,
		ChangedFiles:   files,
		Classification: classes,
		Commands:       commands,
		Warnings:       warnings,
	}
}

// anyPathUnder reports whether any changed file lives under one of the given
// directory prefixes. Paths are repository-relative and slash-separated.
// websiteBuildAffected reports changes that only the production build can
// prove: framework/bundler config and dependency manifests. Component and
// library edits stay on the type-check.
func websiteBuildAffected(files []string) bool {
	for _, file := range files {
		switch file {
		case "website/package.json", "website/pnpm-lock.yaml", "website/pnpm-workspace.yaml":
			return true
		}
		if strings.HasPrefix(file, "website/svelte.config.") || strings.HasPrefix(file, "website/vite.config.") {
			return true
		}
	}
	return false
}
