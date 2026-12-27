package main

import (
	"path"
	"strings"

	"github.com/kombifyio/stackkits/internal/productkits"
)

// kitRoots are the directories whose contents define an active product kit.
var kitRoots = activeKitPaths("", "/")

// architectureAuthoritySources covers every input the embedded authority bundle
// declares in its own manifest sourceHashes. Keying on the "foundation/architecture_v2"
// name prefix missed foundation/application_lifecycle.cue, which is a bundle source
// too: changing it left the bundle and the canonical plan fixtures stale while
// the plan ran neither drift check.
var architectureAuthoritySources = []string{"foundation/", "cue.mod/"}

var coreCUERoots = append(
	[]string{"./foundation/..."},
	append(activeKitPaths("./", "/..."), "./addons/...", "./use-cases/...")...,
)

func activeKitPaths(prefix, suffix string) []string {
	slugs := productkits.Slugs()
	paths := make([]string, len(slugs))
	for index, slug := range slugs {
		paths[index] = prefix + slug + suffix
	}
	return paths
}

type classification struct {
	GoPackages        []string `json:"goPackages,omitempty"`
	GoShared          bool     `json:"goShared,omitempty"`
	CUEModules        []string `json:"cueModules,omitempty"`
	CUEKits           []string `json:"cueKits,omitempty"`
	CUEShared         bool     `json:"cueShared,omitempty"`
	Website           bool     `json:"website,omitempty"`
	WebMCP            bool     `json:"webMcp,omitempty"`
	OpenAPIProjection bool     `json:"openAPIProjection,omitempty"`
	AdvancedContract  bool     `json:"advancedContract,omitempty"`
	ReleaseE2E        bool     `json:"releaseE2E,omitempty"`
	ReleaseGeneral    bool     `json:"releaseGeneral,omitempty"`
	Docs              bool     `json:"docs,omitempty"`
	Unknown           []string `json:"unknown,omitempty"`
}

func anyPathUnder(files []string, prefixes ...string) bool {
	for _, file := range files {
		for _, prefix := range prefixes {
			if strings.HasPrefix(file, prefix) {
				return true
			}
		}
	}
	return false
}

func anyGoPathUnder(files []string, prefix string) bool {
	for _, file := range files {
		if strings.HasPrefix(file, prefix) && strings.HasSuffix(file, ".go") {
			return true
		}
	}
	return false
}

func withoutString(values []string, unwanted string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value != unwanted {
			result = append(result, value)
		}
	}
	return result
}

// Match the whole executable-product provenance scope; private facts and receipt
// changes also need projection. Public repositories have no private table contract.
func useCaseTruthTableAffected(files []string) bool {
	for _, file := range files {
		if file == "AGENTS.md" || file == "README.md" || file == "CHANGELOG.md" || strings.HasPrefix(file, ".beads/") {
			continue
		}
		if strings.HasPrefix(file, "docs/") && !anyPathUnder([]string{file}, "docs/USE_CASE_PACKAGES.md", "docs/use-case-expansion/portfolio.md", "docs/data/use-case-truth-table/", "docs/data/use-case-runtime-evidence/") {
			continue
		}
		return true
	}
	return false
}

// publisherBuildAffected selects the publisher compile for module metadata
// changes and for production Go changes inside its build closure. An unknown
// closure selects it for every production Go change.
func publisherBuildAffected(files []string, moduleChanged bool, closure map[string]struct{}) bool {
	if moduleChanged {
		return true
	}
	for _, file := range files {
		if !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
			continue
		}
		if closure == nil {
			return true
		}
		if _, ok := closure[path.Dir(file)]; ok {
			return true
		}
	}
	return false
}

// contractProofAffected selects the packaged contract proof for module
// metadata, Foundation CUE, contract fixtures, the embedded Architecture v2
// authority and production Go changes inside the verifier's build closure. An
// unknown closure selects it for every production Go change.
func contractProofAffected(files []string, moduleChanged bool, closure map[string]struct{}) bool {
	if moduleChanged {
		return true
	}
	for _, file := range files {
		switch {
		case strings.HasPrefix(file, "foundation/") && strings.HasSuffix(file, ".cue"),
			strings.HasPrefix(file, "architecture/v2/fixtures/"),
			strings.HasPrefix(file, "internal/architecturev2/"),
			strings.HasPrefix(file, contractProofPackage+"/"),
			file == contractProofCommand:
			return true
		case !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go"):
			continue
		case closure == nil:
			return true
		}
		if _, ok := closure[path.Dir(file)]; ok {
			return true
		}
	}
	return false
}

func classifyFiles(files []string) classification {
	result := classification{}
	modules := map[string]struct{}{}
	kits := map[string]struct{}{}
	unknown := map[string]struct{}{}

	for _, file := range files {
		parts := strings.Split(file, "/")
		top := parts[0]
		known := false

		if strings.HasSuffix(file, ".go") {
			known = true
		}
		if strings.HasPrefix(file, "cmd/stackkit-capacity-wasm/") || strings.HasPrefix(file, "internal/capacityfit/") {
			result.WebMCP = true
			known = true
		}
		if file == "go.mod" || file == "go.sum" {
			result.GoShared = true
			known = true
		}

		if strings.HasSuffix(file, ".cue") {
			switch top {
			case "foundation", "base", "cue.mod", "schemas", "architecture", "addons":
				result.CUEShared = true
				known = true
			case "modules":
				if len(parts) > 1 {
					modules[parts[1]] = struct{}{}
					known = true
				}
			default:
				if productkits.IsActive(top) {
					kits[top] = struct{}{}
					known = true
				}
			}
		}

		if isAdvancedContractPath(file) {
			result.AdvancedContract = true
			known = true
		}
		if file == "api/openapi/stackkits-v1.yaml" {
			result.OpenAPIProjection = true
			known = true
		} else if file == "install.sh" || file == "base-install.sh" || file == "cloud-install.sh" || file == "install-host-bootstrap.sh" {
			result.Website = true
			known = true
		} else if top == "website" {
			result.Website = true
			known = true
		} else if top == "webmcp" {
			result.WebMCP = true
			known = true
		}
		if top == "docs" || file == "README.md" || file == "CONTRIBUTING.md" || file == "CHANGELOG.md" || file == "ROADMAP.md" || file == "STATUS.md" {
			result.Docs = true
			known = true
		}
		if isReleaseE2EPath(file) {
			result.ReleaseE2E = true
			known = true
		}
		if isGeneralReleasePath(file) {
			result.ReleaseGeneral = true
			known = true
		}

		if !known {
			unknown[file] = struct{}{}
		}
	}

	result.CUEModules = sortedKeys(modules)
	result.CUEKits = sortedKeys(kits)
	result.Unknown = sortedKeys(unknown)
	return result
}

// isAdvancedContractPath reports the machine contracts an orchestrator
// consumes: the stackkit.* JSON Schemas and the Advanced operations catalog.
func isAdvancedContractPath(file string) bool {
	return (strings.HasPrefix(file, "schemas/stackkit-") && strings.HasSuffix(file, ".json")) ||
		strings.HasPrefix(file, "docs/data/advanced-operations/")
}

func isReleaseE2EPath(file string) bool {
	return strings.HasPrefix(file, "scripts/e2e/") ||
		file == "schemas/standalone-oss-e2e-receipt.schema.json"
}

func isGeneralReleasePath(file string) bool {
	if file == ".goreleaser.yaml" || file == "install.sh" || file == "Dockerfile" || file == "scripts/sync-public.sh" ||
		file == "scripts/dev/architecture-v2-generation.mjs" ||
		file == "internal/releaseindex/release-trust-policy.json" {
		return true
	}
	return strings.HasPrefix(file, "scripts/release/") ||
		strings.HasPrefix(file, "scripts/public/") ||
		strings.HasPrefix(file, ".github/workflows/")
}

func normalizePaths(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
		value = strings.TrimPrefix(value, "./")
		value = strings.Trim(value, "/")
		if value != "" {
			result = append(result, value)
		}
	}
	return result
}
