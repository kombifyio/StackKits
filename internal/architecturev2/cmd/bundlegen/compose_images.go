package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/engine"
	"gopkg.in/yaml.v3"
)

// Only the immutable image pins in these Compose references are projections.
// Keep all other bytes independent of the renderer checked against the golden.
func projectComposeImages(root, slug string, module catalogRendererModule) error {
	relative := filepath.Join("modules", slug, "golden", "compose.yaml")
	path, err := guardedRepositoryPath(root, relative)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s: expected a regular Compose reference", relative)
	}
	if err := ensureProjectedDirectory(root, filepath.Dir(path)); err != nil {
		return err
	}
	// #nosec G304 -- guarded repository path with a generator-owned module slug.
	source, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var compose struct {
		Services map[string]struct {
			Image yaml.Node
		}
	}
	if err := yaml.Unmarshal(source, &compose); err != nil {
		return fmt.Errorf("read %s: %w", relative, err)
	}
	lines := strings.Split(string(source), "\n")
	changed := false
	for _, component := range module.Runtime.Components {
		newTag, err := pinnedImageRelease(component.Image)
		if err != nil {
			return fmt.Errorf("%s: invalid pin for %s: %w", relative, component.ID, err)
		}
		service, rendered := compose.Services[component.ID]
		delete(compose.Services, component.ID)
		if !rendered && component.EnabledBySetting != "" {
			// The reference shows the default selection.
			continue
		}
		field := service.Image
		next := component.Image.Ref + "@" + component.Image.Digest
		if field.Kind != yaml.ScalarNode || field.Tag != "!!str" || field.Line < 1 || field.Line > len(lines) {
			return fmt.Errorf("%s: missing literal image for %s", relative, component.ID)
		}
		if field.Value == next {
			continue
		}
		ref, digest, _ := strings.Cut(field.Value, "@")
		old := catalogImage{Ref: ref, Digest: digest}
		oldTag, oldErr := pinnedImageRelease(old)
		line := lines[field.Line-1]
		if oldErr != nil || strings.TrimSuffix(ref, oldTag) != strings.TrimSuffix(component.Image.Ref, newTag) ||
			strings.TrimSpace(line) != "image: "+field.Value {
			return fmt.Errorf("%s: review the changed image binding for %s", relative, component.ID)
		}
		lines[field.Line-1] = strings.Replace(line, field.Value, next, 1)
		changed = true
	}
	if len(compose.Services) != 0 {
		return fmt.Errorf("%s: reference contains undeclared services", relative)
	}
	if !changed {
		return nil
	}
	return writeProjectedSource(root, relative, []byte(strings.Join(lines, "\n")))
}

// Project only active default declarations. The directory is the CUE package
// that supplied the declaration, never an inferred slug or a second app list.
func projectAppModuleImages(root string, declarations []appModuleDeclaration, modules []catalogRendererModule, index map[string]int) error {
	owners := make(map[string]string)
	for _, declaration := range declarations {
		app := declaration.module
		position, active := index[app.ModuleRef]
		retired := app.Catalog != nil && app.Catalog.Retired
		if active == retired {
			return fmt.Errorf("%s: catalog presence conflicts with declared retirement status", app.ModuleRef)
		}
		if retired || declaration.goldenSlug == "" {
			continue
		}
		runtime := modules[position].Runtime
		if app.EntryComponent != runtime.EntryComponentRef || len(app.Components) != len(runtime.Components) {
			return fmt.Errorf("%s: declaration differs from the active runtime", app.ModuleRef)
		}
		declared := make(map[string]engine.AppModuleV3Component, len(app.Components))
		for _, component := range app.Components {
			declared[component.ID] = component
		}
		for _, component := range runtime.Components {
			c, ok := declared[component.ID]
			if !ok || catalogImage(c.Image) != component.Image || c.EnabledBySetting != component.EnabledBySetting {
				return fmt.Errorf("%s: unbound image for component %s", app.ModuleRef, component.ID)
			}
			// A second runtime component cannot consume the same declaration.
			delete(declared, component.ID)
		}
		owners[app.ModuleRef] = declaration.goldenSlug
	}
	if err := validateSingleServiceImages(root, modules, index, owners); err != nil {
		return err
	}
	for _, ref := range slices.Sorted(maps.Keys(owners)) {
		if err := projectComposeImages(root, owners[ref], modules[index[ref]]); err != nil {
			return fmt.Errorf("%s requires its Compose reference: %w", ref, err)
		}
	}
	return nil
}

// Single-service recipes have an additional binding in Foundation.
func validateSingleServiceImages(root string, modules []catalogRendererModule, index map[string]int, owners map[string]string) error {
	documents, err := loadCUEJSONDocuments(root, []cueJSONRequest{{Directory: "foundation", Expression: "SingleServiceApplications"}})
	if err != nil {
		return err
	}
	var applications map[string]struct {
		ModuleID string       `json:"moduleID"`
		Image    catalogImage `json:"image"`
	}
	if err := json.Unmarshal(documents[0], &applications); err != nil {
		return fmt.Errorf("decode single-service applications: %w", err)
	}
	for _, slug := range slices.Sorted(maps.Keys(applications)) {
		app := applications[slug]
		position, ok := index[app.ModuleID]
		if !ok || slug == "" || owners[app.ModuleID] != slug || slug == "." || slug == ".." || strings.ContainsAny(slug, `/\`) {
			return fmt.Errorf("invalid single-service binding for %q", slug)
		}
		module := modules[position]
		runtime := module.Runtime
		if runtime.EntryComponentRef != slug || runtime.Image == nil || *runtime.Image != app.Image ||
			len(runtime.Components) != 1 || runtime.Components[0].ID != slug || runtime.Components[0].Image != app.Image {
			return fmt.Errorf("single-service application %q differs from its catalog runtime", slug)
		}
	}
	return nil
}
