// Package hakombify carries the kombify Home Assistant integration that
// StackKits mounts into a managed Home Assistant. component/ is an exact copy
// of kombify's own source in kombify-AI-Platform, pinned per file in
// source.json and refreshed only by scripts/vendor-ha-kombify.mjs.
package hakombify

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
)

// TargetDirectory is where Home Assistant loads the integration from.
const TargetDirectory = "/config/custom_components/kombify"

//go:embed source.json
var sourcePin []byte

//go:embed all:component
var component embed.FS

type source struct {
	Repository  string            `json:"repository"`
	Commit      string            `json:"commit"`
	Path        string            `json:"path"`
	Placeholder bool              `json:"placeholder,omitempty"`
	Files       map[string]string `json:"files"`
}

// Files verifies the vendored integration against its pin and returns the
// container-visible files by their path below TargetDirectory, with one digest
// over all of them. It does not write to disk.
func Files() (map[string][]byte, string, error) {
	var pin source
	if err := json.Unmarshal(sourcePin, &pin); err != nil {
		return nil, "", fmt.Errorf("read the kombify integration pin: %w", err)
	}
	files := map[string][]byte{}
	err := fs.WalkDir(component, "component", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		body, err := component.ReadFile(name)
		if err != nil {
			return err
		}
		files[strings.TrimPrefix(name, "component/")] = body
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if len(files) != len(pin.Files) || files["manifest.json"] == nil || files["__init__.py"] == nil {
		return nil, "", errors.New("kombify integration differs from its pinned file set")
	}
	digest := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		sum := sha256.Sum256(files[name])
		if pin.Files[name] != "sha256:"+hex.EncodeToString(sum[:]) {
			return nil, "", fmt.Errorf("kombify integration file %s differs from its pin", name)
		}
		fmt.Fprintf(digest, "%s\x00%x\x00", name, sum)
	}
	return files, "sha256:" + hex.EncodeToString(digest.Sum(nil)), nil
}
