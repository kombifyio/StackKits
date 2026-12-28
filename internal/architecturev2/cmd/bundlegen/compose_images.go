package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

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
		service, rendered := compose.Services[component.ID]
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
		newTag, newErr := pinnedImageRelease(component.Image)
		line := lines[field.Line-1]
		if oldErr != nil || newErr != nil || strings.TrimSuffix(ref, oldTag) != strings.TrimSuffix(component.Image.Ref, newTag) ||
			strings.TrimSpace(line) != "image: "+field.Value {
			return fmt.Errorf("%s: review the changed image binding for %s", relative, component.ID)
		}
		lines[field.Line-1] = strings.Replace(line, field.Value, next, 1)
		changed = true
	}
	if !changed {
		return nil
	}
	return writeProjectedSource(root, relative, []byte(strings.Join(lines, "\n")))
}

// Each single-service recipe selects its runtime in Foundation. Project only
// the image into its Compose reference so the independently authored topology
// still has to match the renderer byte for byte.
func projectSingleServiceImages(root string, modules []catalogRendererModule, index map[string]int) error {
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
		if !ok || slug == "" || slug == "." || slug == ".." || strings.ContainsAny(slug, `/\`) {
			return fmt.Errorf("invalid single-service binding for %q", slug)
		}
		module := modules[position]
		runtime := module.Runtime
		if runtime.EntryComponentRef != slug || runtime.Image == nil || *runtime.Image != app.Image ||
			len(runtime.Components) != 1 || runtime.Components[0].ID != slug || runtime.Components[0].Image != app.Image {
			return fmt.Errorf("single-service application %q differs from its catalog runtime", slug)
		}
		if err := projectComposeImages(root, slug, module); err != nil {
			return fmt.Errorf("single-service application %q requires its Compose reference: %w", slug, err)
		}
	}
	return nil
}
