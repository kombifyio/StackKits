// Command rendererhashsync keeps the Foundation catalog's render-unit
// contract hashes in step with the renderers compiled into this build.
//
// Several workload renderers bind their image release into the contract
// schema, so an image bump (tool-update-pr.yml, stackkit-publisher module
// bump) changes the renderer's contract hash. The catalog records that hash
// per render unit; a stale one makes every generation of the module fail with
// "renderer contract ... is not registered exactly" (vaultwarden after #5733).
//
// `mise run generate:architecture-v2` runs it with -write right after the
// authority phase, which regenerates workload_images_gen.go and the authority
// catalog it reads. When it moves a hash it regenerates the authority once
// and verifies that every render unit is then registered exactly. A unit is
// moved only when exactly one registered contract shares its kind,
// rendererRef, templateRef and version; anything else fails closed.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

const (
	catalogJSONPath   = "internal/architecturev2/authority_bundle/catalog.json"
	catalogCUEPattern = "foundation/architecture_v2_*.cue"
)

func main() {
	write := flag.Bool("write", false, "rewrite stale contract hashes in "+catalogCUEPattern)
	flag.Parse()
	if err := run(*write); err != nil {
		fmt.Fprintln(os.Stderr, "rendererhashsync:", err)
		os.Exit(1)
	}
}

func run(write bool) (err error) {
	registry, err := architecturev2renderer.NewProductRegistry()
	if err != nil {
		return fmt.Errorf("build product registry: %w", err)
	}
	moves, err := staleHashes(registry)
	if err != nil {
		return err
	}
	if len(moves) == 0 {
		fmt.Println("renderer contract hashes: in step")
		return nil
	}
	if !write {
		return fmt.Errorf("%d stale renderer contract hash(es); run mise run generate:architecture-v2", len(moves))
	}
	edits, err := catalogEdits(moves)
	if err != nil {
		return err
	}
	// Validate the full edit set first. Restore every touched catalog file
	// if a write, regeneration or final registry check fails.
	for _, edit := range edits {
		defer func() {
			if err != nil {
				err = errors.Join(err, edit.write(edit.original))
			}
		}()
		if err := edit.write(edit.updated); err != nil {
			return err
		}
	}
	// The contract hash is catalog data only; regenerating the authority
	// changes no renderer, so this process's registry stays current. The
	// authority phase before this one rewrote workload_images_gen.go, which
	// bundlegen links, so its cached tool is prepared again first.
	for _, phase := range []string{"prepare-authority-tool", "authority"} {
		regenerate := exec.Command("node", "scripts/dev/architecture-v2-generation.mjs", phase)
		regenerate.Stdout, regenerate.Stderr = os.Stdout, os.Stderr
		if err := regenerate.Run(); err != nil {
			return fmt.Errorf("regenerate the authority (%s) after moving renderer contract hashes: %w", phase, err)
		}
	}
	remaining, err := staleHashes(registry)
	if err != nil {
		return err
	}
	if len(remaining) > 0 {
		return fmt.Errorf("%d renderer contract hash(es) still stale after regenerating the authority", len(remaining))
	}
	fmt.Printf("renderer contract hashes: moved %d in %s and regenerated the authority\n", len(moves), catalogCUEPattern)
	return nil
}

// staleHashes maps each stale catalog contract hash to the one registered
// contract that shares its identity, or fails closed.
func staleHashes(registry *architecturev2renderer.Registry) (map[string]string, error) {
	type identity struct{ kind, rendererRef, templateRef, version string }
	registered := map[identity][]string{}
	for _, contract := range registry.Contracts() {
		key := identity{contract.Kind, contract.RendererRef, contract.TemplateRef, contract.Version}
		registered[key] = append(registered[key], contract.ContractHash)
	}

	raw, err := os.ReadFile(catalogJSONPath)
	if err != nil {
		return nil, err
	}
	var catalog struct {
		Modules []struct {
			Metadata struct {
				ID string `json:"id"`
			} `json:"metadata"`
			RenderUnits []struct {
				ID           string `json:"id"`
				Kind         string `json:"kind"`
				RendererRef  string `json:"rendererRef"`
				TemplateRef  string `json:"templateRef"`
				Version      string `json:"version"`
				ContractHash string `json:"contractHash"`
			} `json:"renderUnits"`
		} `json:"modules"`
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		return nil, fmt.Errorf("read %s: %w", catalogJSONPath, err)
	}

	moves := map[string]string{} // stale hash -> registered hash
	exact := map[string]bool{}   // hashes carried by an exactly registered unit
	var problems []string
	for _, module := range catalog.Modules {
		for _, unit := range module.RenderUnits {
			contract := architecturev2renderer.RendererContract{Kind: unit.Kind, RendererRef: unit.RendererRef,
				TemplateRef: unit.TemplateRef, Version: unit.Version, ContractHash: unit.ContractHash}
			if registry.HasExact(contract) {
				exact[unit.ContractHash] = true
				continue
			}
			where := fmt.Sprintf("module %q unit %q (%s@%s)", module.Metadata.ID, unit.ID, unit.TemplateRef, unit.Version)
			candidates := registered[identity{unit.Kind, unit.RendererRef, unit.TemplateRef, unit.Version}]
			if len(candidates) != 1 {
				problems = append(problems, fmt.Sprintf("%s: %d registered contracts share its identity; nothing to move to", where, len(candidates)))
				continue
			}
			if previous, ok := moves[unit.ContractHash]; ok && previous != candidates[0] {
				problems = append(problems, fmt.Sprintf("%s: stale hash %s maps to two registered hashes", where, unit.ContractHash))
				continue
			}
			moves[unit.ContractHash] = candidates[0]
			fmt.Printf("%s: %s -> %s\n", where, unit.ContractHash, candidates[0])
		}
	}
	// The rewrite replaces the hash literal, so it must not also belong to a
	// unit that is registered exactly under it.
	for hash := range moves {
		if exact[hash] {
			problems = append(problems, fmt.Sprintf("stale hash %s is also carried by an exactly registered unit", hash))
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return nil, fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return moves, nil
}

type catalogEdit struct {
	path              string
	mode              os.FileMode
	original, updated []byte
}

func (edit catalogEdit) write(source []byte) error {
	// #nosec G703 -- Only regular files selected by the fixed Foundation glob.
	return os.WriteFile(edit.path, source, edit.mode)
}

// Match each authored contractHash once, even when one move's destination
// happens to be another move's source. Never rewrite a digest in an image.
func catalogEdits(moves map[string]string) ([]catalogEdit, error) {
	paths, err := filepath.Glob(catalogCUEPattern)
	if err != nil {
		return nil, err
	}
	literal := regexp.MustCompile(`contractHash:\s*"(sha256:[0-9a-f]{64})"`)
	found := map[string]bool{}
	var edits []catalogEdit
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("expected a regular Foundation source: %s", path)
		}
		// #nosec G304 -- Only regular files selected by the fixed Foundation glob.
		source, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		updated := literal.ReplaceAllFunc(source, func(field []byte) []byte {
			hash := literal.FindSubmatch(field)[1]
			next, ok := moves[string(hash)]
			if !ok {
				return field
			}
			found[string(hash)] = true
			return bytes.Replace(field, hash, []byte(next), 1)
		})
		if !bytes.Equal(source, updated) {
			edits = append(edits, catalogEdit{path, info.Mode().Perm(), source, updated})
		}
	}
	var missing []string
	for hash := range moves {
		if !found[hash] {
			missing = append(missing, hash)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("stale hashes missing from %s: %s", catalogCUEPattern, strings.Join(missing, ", "))
	}
	return edits, nil
}
