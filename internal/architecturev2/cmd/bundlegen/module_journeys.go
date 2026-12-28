package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Facts-backed modules are checked against the new scaffold, before it
// replaces the old module.cue. For hand-authored contracts the evaluated
// service definition itself is authoritative.
func validateContractJourneys(root string, scaffolded map[string]bool) error {
	markers, err := filepath.Glob(filepath.Join(root, "modules", "*", "tests", ".custom-journey"))
	if err != nil {
		return err
	}
	var requests []cueJSONRequest
	var dirs []string
	for _, marker := range markers {
		dir := filepath.Dir(marker)
		if scaffolded[dir] {
			continue
		}
		if err := ensureProjectedDirectory(root, dir); err != nil {
			return err
		}
		slug := filepath.Base(filepath.Dir(dir))
		requests = append(requests, cueJSONRequest{Directory: "modules/" + slug, Expression: "Contract.services"})
		dirs = append(dirs, dir)
	}
	docs, err := loadCUEJSONDocuments(root, requests)
	if err != nil {
		return err
	}
	for i, doc := range docs {
		var services map[string]struct{ Image, Tag string }
		if err := json.Unmarshal(doc, &services); err != nil {
			return fmt.Errorf("read %s: %w", requests[i].Directory, err)
		}
		pins := make(map[string]string)
		for name, service := range services {
			tag, digest, pinned := strings.Cut(service.Tag, "@")
			if !pinned {
				return fmt.Errorf("%s service %s needs an immutable journey image", requests[i].Directory, name)
			}
			ref := service.Image + ":" + tag
			if _, err := pinnedImageRelease(catalogImage{Ref: ref, Digest: digest}); err != nil {
				return fmt.Errorf("%s service %s: %w", requests[i].Directory, name, err)
			}
			pins[name] = ref + "@" + digest
		}
		if err := checkJourneyImages(dirs[i], pins); err != nil {
			return err
		}
	}
	return nil
}

// Only the module's own pinned services belong to its release. Additional
// services in a scenario can be independent test fixtures.
func checkJourneyImages(dir string, pins map[string]string) error {
	if len(pins) == 0 {
		return fmt.Errorf("custom journey %s has no pinned services", dir)
	}
	for _, name := range []string{".custom-journey", "reference-compose.yml", "integration_test.sh"} {
		path := filepath.Join(dir, name)
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("custom journey requires a regular %s", path)
		}
	}
	path := filepath.Join(dir, "reference-compose.yml")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var compose struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&compose); err != nil {
		return fmt.Errorf("read custom journey compose %s: %w", path, err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("custom journey %s must contain exactly one Compose document", path)
	}
	for name, pin := range pins {
		if compose.Services[name].Image != pin {
			return fmt.Errorf("custom journey %s service %s image differs from catalog", path, name)
		}
	}
	return nil
}
