package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/parser"

	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// discoverAppModules finds the top-level AppModuleV3 exports of packages
// rooted at modules/*/module.cue, including variants in companion CUE files.
func discoverAppModules(repoRoot string) ([]string, error) {
	packages, err := filepath.Glob(filepath.Join(repoRoot, "modules", "*", "module.cue"))
	if err != nil {
		return nil, err
	}
	var declarations []string
	for _, moduleFile := range packages {
		path := filepath.Dir(moduleFile)
		files, err := filepath.Glob(filepath.Join(path, "*.cue"))
		if err != nil {
			return nil, err
		}
		fields := map[string]bool{}
		for _, file := range files {
			source, err := parser.ParseFile(file, nil)
			if err != nil {
				return nil, err
			}
			for _, decl := range source.Decls {
				field, ok := decl.(*ast.Field)
				if !ok {
					continue
				}
				name, _, err := ast.LabelName(field.Label)
				if err != nil || field.Optional.IsValid() || !strings.HasPrefix(name, engine.AppModuleV3Field) || fields[name] {
					continue
				}
				fields[name] = true
				declarations = append(declarations, "modules/"+filepath.Base(path)+"#"+name)
			}
		}
	}
	return declarations, nil
}

type appModuleDeclaration struct {
	// Each directory has one default Compose reference. A companion variant
	// has a separate module ID and must never overwrite that reference.
	goldenSlug string
	module     engine.AppModuleV3
	raw        []byte
}

func loadAppModuleDeclarations(repoRoot string) ([]appModuleDeclaration, error) {
	directories, err := discoverAppModules(repoRoot)
	if err != nil {
		return nil, err
	}
	exported, err := engine.ExportAppModulesV3(repoRoot, directories...)
	if err != nil {
		return nil, err
	}
	declarations := make([]appModuleDeclaration, 0, len(exported))
	seen := make(map[string]string, len(exported))
	for index, raw := range exported {
		path := directories[index]
		module, err := engine.DecodeAppModuleV3(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if err := engine.CheckAppModuleV3Settings(module); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if previous, duplicate := seen[module.ModuleRef]; duplicate {
			return nil, fmt.Errorf("duplicate AppModuleV3 moduleRef %s in %s and %s", module.ModuleRef, previous, path)
		}
		seen[module.ModuleRef] = path
		declaration := appModuleDeclaration{module: module, raw: raw}
		if dir, field, found := strings.Cut(path, "#"); found && field == engine.AppModuleV3Field {
			declaration.goldenSlug = filepath.Base(dir)
		}
		declarations = append(declarations, declaration)
	}
	return declarations, nil
}

// emitAppModuleFacts projects the declaration-owned catalog fields for the
// application facts generator. It reads the CUE sources being documented.
func emitAppModuleFacts(repoRoot string) error {
	modules, err := loadAppModuleDeclarations(repoRoot)
	if err != nil {
		return err
	}
	facts := make(map[string]engine.AppModuleCatalogFacts, len(modules))
	for _, declaration := range modules {
		facts[declaration.module.ModuleRef] = engine.DeriveAppModuleCatalogFacts(declaration.module)
	}
	return json.NewEncoder(os.Stdout).Encode(facts)
}

// The generator embeds the preceding declarations before writing their
// replacements. Even an editorial change produces a new profile hash.
// Retain the old name/hash pair for applied bundles, never for a new plan.
func checkProfileContinuity(previous, next engine.AppModuleV3) error {
	if previous.Catalog == nil || len(previous.Catalog.ComputeProfiles) == 0 {
		return nil
	}
	if next.Catalog == nil || len(next.Catalog.ComputeProfiles) == 0 || previous.EntryComponent != next.EntryComponent {
		return fmt.Errorf("%s: removal of a profiled workload needs an applied-bundle reader", previous.ModuleRef)
	}
	before, err := resolvedplan.ModuleComputeProfileHashes(previous.ModuleRef, previous.EntryComponent, previous.Catalog.ComputeProfiles)
	if err != nil {
		return err
	}
	after, err := resolvedplan.ModuleComputeProfileHashes(next.ModuleRef, next.EntryComponent, next.Catalog.ComputeProfiles)
	if err != nil {
		return err
	}
	check := func(name, hash string) error {
		if after[name] != hash && !slices.Contains(next.Catalog.RetainedProfileHashes[name], hash) {
			return fmt.Errorf("%s: preserve applied profile %s in catalog.retainedProfileHashes.%s", next.ModuleRef, hash, name)
		}
		return nil
	}
	for name, hash := range before {
		if err := check(name, hash); err != nil {
			return err
		}
	}
	for name, hashes := range previous.Catalog.RetainedProfileHashes {
		for _, hash := range hashes {
			if err := check(name, hash); err != nil {
				return err
			}
		}
	}
	return nil
}

// writeAppModuleDeclarations exports each production declaration into the
// engine's embedded directory, so the installed CLI decodes JSON instead of
// evaluating CUE. A file no production module owns is removed.
func writeAppModuleDeclarations(repoRoot string, catalog []catalogRendererModule, index map[string]int) error {
	modules, err := loadAppModuleDeclarations(repoRoot)
	if err != nil {
		return err
	}
	if err := projectAppModuleImages(repoRoot, modules, catalog, index); err != nil {
		return err
	}
	for _, declaration := range modules {
		previous, found, err := engine.EmbeddedAppModuleV3(declaration.module.ModuleRef)
		if err != nil {
			return err
		}
		if found {
			if err := checkProfileContinuity(previous, declaration.module); err != nil {
				return err
			}
		}
	}
	owned := make(map[string]bool, len(modules))
	for _, declaration := range modules {
		var formatted bytes.Buffer
		if err := json.Indent(&formatted, declaration.raw, "", "  "); err != nil {
			return err
		}
		formatted.WriteByte('\n')
		name := declaration.module.ModuleRef + ".json"
		if err := writeProjectedSource(repoRoot, filepath.Join(engine.EmbeddedAppModuleV3Dir, name), formatted.Bytes()); err != nil {
			return err
		}
		owned[name] = true
	}
	entries, err := os.ReadDir(filepath.Join(repoRoot, filepath.FromSlash(engine.EmbeddedAppModuleV3Dir)))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if owned[entry.Name()] {
			continue
		}
		if err := removeProjectedSource(repoRoot, filepath.Join(engine.EmbeddedAppModuleV3Dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}
