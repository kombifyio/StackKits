package main

import (
	"path"
	"sort"
	"strings"
)

type goPackage struct {
	ImportPath   string
	Dir          string
	Imports      []string
	TestImports  []string
	XTestImports []string
}

type plannerInput struct {
	BaseRef           string
	MergeBase         string
	ChangedFiles      []string
	CoreCUERoots      []string
	StatusSurfaceGate bool
	// WebsiteSource is false in the curated public export, which ships the
	// installers but not website/ or its dependency scripts.
	WebsiteSource   bool
	GoPackages      []goPackage
	MaxReverse      int
	GoListWarning   string
	ChangedTests    map[string][]string
	ChangedTestTags map[string][]string
	// PublisherOnly records packages whose changed production files are excluded
	// by the ordinary Go build and owned exclusively by the publisher build.
	// Values are the actual publisher-only tests discovered from Go metadata.
	PublisherOnly map[string][]string
	// PublisherPresent records that the tag-gated publisher entry point
	// exists. PublisherClosure holds the repository package directories its
	// publisher build compiles; nil means the graph is unknown.
	PublisherPresent bool
	PublisherClosure map[string]struct{}
	// ContractProofPresent records that the packaged Architecture v2 contract
	// proof exists. ContractProofClosure holds the repository package
	// directories its verifier builds; nil means the graph is unknown.
	ContractProofPresent bool
	ContractProofClosure map[string]struct{}
	TestDiscoveryWarning string
	// InertGoFiles are changed Go files that both the selected base and the
	// current revision parse as declaration-free metadata (for example a
	// go:generate comment carrier). They cannot change package behavior, so
	// their package is compile-checked instead of running the unrelated suite.
	InertGoFiles []string
}

func slicesContain(values []string, want string) bool {
	index := sort.SearchStrings(values, want)
	return index < len(values) && values[index] == want
}

type affectedGoSelection struct {
	Changed     []string
	TestOnly    []string
	CompileOnly []string
	Reverse     []string
	// Required keeps the tests a dropped focused selection or public boundary
	// selected in a package that fell back to the package slice.
	Required map[string][]string
}

func affectedGoSelectionFor(files []string, packages []goPackage, maxReverse int) affectedGoSelection {
	return affectedGoSelectionWithInert(files, packages, maxReverse, nil)
}

// affectedGoSelectionWithInert reuses the generated-projection compile-only
// path for declaration-free metadata files. A metadata file stays inert only
// when no real production file shares its package; any production change in the
// same package restores ordinary changed-package or changed-test selection.
func affectedGoSelectionWithInert(files []string, packages []goPackage, maxReverse int, inertFiles []string) affectedGoSelection {
	dirToPackage := map[string]goPackage{}
	changedImports := map[string]struct{}{}
	changedPatterns := map[string]struct{}{}
	generatedOnlyPatterns := map[string]bool{}
	testOnlyPatterns := map[string]bool{}
	reversePatterns := map[string]struct{}{}
	productionChange := map[string]struct{}{}
	inert := make(map[string]struct{}, len(inertFiles))
	for _, file := range inertFiles {
		inert[file] = struct{}{}
	}

	for _, pkg := range packages {
		dir := strings.Trim(strings.ReplaceAll(pkg.Dir, "\\", "/"), "/")
		if dir == "" {
			dir = "."
		}
		pkg.Dir = dir
		dirToPackage[dir] = pkg
	}

	for _, file := range files {
		embeddedReleaseTrustPolicy := file == "internal/releaseindex/release-trust-policy.json"
		if !strings.HasSuffix(file, ".go") && !embeddedReleaseTrustPolicy {
			continue
		}
		_, isInert := inert[file]
		dir := path.Dir(file)
		pattern := packagePattern(dir)
		changedPatterns[pattern] = struct{}{}
		if _, seen := generatedOnlyPatterns[pattern]; !seen {
			generatedOnlyPatterns[pattern] = true
			testOnlyPatterns[pattern] = true
		}
		if embeddedReleaseTrustPolicy || strings.HasSuffix(file, "_test.go") || (!isGeneratedGoProjection(file) && !isInert) {
			generatedOnlyPatterns[pattern] = false
		}
		if embeddedReleaseTrustPolicy || (!strings.HasSuffix(file, "_test.go") && !isInert) {
			testOnlyPatterns[pattern] = false
		}
		if pkg, ok := dirToPackage[dir]; ok {
			changedImports[pkg.ImportPath] = struct{}{}
			if embeddedReleaseTrustPolicy || (!strings.HasSuffix(file, "_test.go") && !isInert) {
				productionChange[pkg.ImportPath] = struct{}{}
			}
		}
	}

	if maxReverse > 0 && len(productionChange) > 0 {
		dependents := []string{}
		for _, pkg := range packages {
			if _, alreadyChanged := changedImports[pkg.ImportPath]; alreadyChanged {
				continue
			}
			if importsAny(pkg, productionChange) {
				dependents = append(dependents, packagePattern(pkg.Dir))
			}
		}
		dependents = sortedUnique(dependents)
		if len(dependents) > maxReverse {
			dependents = dependents[:maxReverse]
		}
		for _, dependent := range dependents {
			reversePatterns[dependent] = struct{}{}
		}
	}

	compileOnlyPatterns := map[string]struct{}{}
	testPatterns := map[string]struct{}{}
	for pattern, generatedOnly := range generatedOnlyPatterns {
		if generatedOnly {
			delete(changedPatterns, pattern)
			compileOnlyPatterns[pattern] = struct{}{}
			delete(reversePatterns, pattern)
		} else if testOnlyPatterns[pattern] {
			delete(changedPatterns, pattern)
			testPatterns[pattern] = struct{}{}
			delete(reversePatterns, pattern)
		}
	}
	return affectedGoSelection{
		Changed: sortedKeys(changedPatterns), TestOnly: sortedKeys(testPatterns),
		CompileOnly: sortedKeys(compileOnlyPatterns), Reverse: sortedKeys(reversePatterns),
	}
}

func isGeneratedGoProjection(file string) bool {
	return strings.HasSuffix(file, "_gen.go") || strings.HasSuffix(file, "_generated.go")
}

func importsAny(pkg goPackage, targets map[string]struct{}) bool {
	imports := make([]string, 0, len(pkg.Imports)+len(pkg.TestImports)+len(pkg.XTestImports))
	imports = append(imports, pkg.Imports...)
	imports = append(imports, pkg.TestImports...)
	imports = append(imports, pkg.XTestImports...)
	for _, imported := range imports {
		if _, ok := targets[imported]; ok {
			return true
		}
	}
	return false
}

func packagePattern(dir string) string {
	if dir == "." || dir == "" {
		return "."
	}
	return "./" + strings.Trim(strings.ReplaceAll(dir, "\\", "/"), "/")
}
