//go:build publisher

package catalogcmd

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	skcue "github.com/kombifyio/stackkits/internal/cue"
	"github.com/kombifyio/stackkits/internal/engine"
)

// A service and its canonical image coordinates from the module contract.
type watchService struct {
	slug    string
	service skcue.ServiceDef
	binding foundationOwnedImage
}

type releaseOwners struct {
	bound    map[foundationOwnedImage]watchService
	declared []watchService
	bundled  map[string]map[string]struct {
		ID string `json:"id"`
	}
	declarations string
}

// The same nginx digest can serve an application gateway and two Hub roles.
// Follow the publisher's authored image bindings. A repository alone never
// determines an owner or the application to which a qualification applies.
func readReleaseOwners(modulesDir string, contracts []skcue.ModuleContract) (releaseOwners, error) {
	owners := releaseOwners{bound: map[foundationOwnedImage]watchService{}}
	absDir, err := filepath.Abs(modulesDir)
	if err != nil {
		return owners, err
	}
	owners.declarations = filepath.Join(filepath.Dir(absDir), engine.EmbeddedAppModuleV3Dir)
	instance, err := loadFoundation(filepath.Dir(absDir), nil)
	if err != nil {
		return owners, err
	}
	foundation := cuecontext.New().BuildInstance(instance)
	if err := foundation.Err(); err != nil {
		return owners, fmt.Errorf("read release sources: %w", err)
	}
	bundled := foundation.LookupPath(cue.MakePath(cue.Str("ApplicationBundledProjects")))
	if err := bundled.Decode(&owners.bundled); err != nil {
		return owners, fmt.Errorf("read bundled application owners: %w", err)
	}
	for _, contract := range contracts {
		slug := contract.Metadata.Name
		if !filepath.IsLocal(slug) || slug == "." || filepath.Base(slug) != slug {
			return owners, fmt.Errorf("invalid release module directory %q", slug)
		}
		dir := filepath.Join(modulesDir, slug)
		path, err := confinedfs.ResolveModuleArtifactPath(dir, "module.cue")
		if err != nil {
			return owners, err
		}
		// #nosec G304 -- A fixed module.cue under the selected publisher module directory.
		source, err := os.ReadFile(path)
		if err != nil {
			return owners, err
		}
		names := make([]string, 0, len(contract.Services))
		for k := range contract.Services {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, key := range names {
			service := contract.Services[key]
			if service.Name == "" {
				service.Name = key
			}
			if service.Image == "" {
				if service.Upstream != nil {
					return owners, fmt.Errorf("missing image for %s/%s", slug, key)
				}
				continue
			}
			repo, err := name.NewRepository(service.Image)
			if err != nil {
				return owners, fmt.Errorf("%s/%s image: %w", slug, key, err)
			}
			if hint := service.Upstream; hint != nil && hint.RegistryImage != "" {
				upstream, parseErr := name.NewRepository(hint.RegistryImage)
				if parseErr != nil || upstream.Name() != repo.Name() {
					return owners, fmt.Errorf("%s/%s upstream registry differs from its image", slug, key)
				}
			}
			entry := watchService{slug: slug, service: service}
			owner, err := factsImageOwner(dir, service.Name)
			// Literal services without an imported image may use computed names.
			// Only the two supported Foundation projections need a CUE owner.
			if err == nil && owner == nil && (bytes.Contains(source, []byte("ArchitectureV2ModuleImages")) || bytes.Contains(source, []byte("SingleServiceModules"))) {
				owner, err = foundationImageOwner(path, source, service.Name)
			}
			if err != nil {
				return owners, fmt.Errorf("identify release owner %s/%s: %w", slug, key, err)
			}
			if owner != nil {
				entry.binding = *owner
				if owner.singleService {
					entry.binding, err = singleServiceRuntimeOwner(foundation, slug, service.Image, service.Tag)
					if err != nil {
						return owners, err
					}
				}
				if prior, ok := owners.bound[entry.binding]; ok {
					return owners, fmt.Errorf("ambiguous %s/%s release owners %s/%s and %s/%s", entry.binding.module, entry.binding.component, prior.slug, prior.service.Name, slug, key)
				}
				owners.bound[entry.binding] = entry
			}
			if service.Upstream != nil {
				owners.declared = append(owners.declared, entry)
			}
		}
	}
	return owners, nil
}

func (owners releaseOwners) isBundled(module, component string) bool {
	return owners.bundled[module][component].ID != ""
}

// Resolve variants from the generated declarations of the selected tree.
// An older publisher binary must not contribute its own application graph.
func (owners releaseOwners) declaration(key foundationOwnedImage, ref, digest string) (engine.AppModuleV3, error) {
	var zero engine.AppModuleV3
	if !fs.ValidPath(key.module) || strings.Contains(key.module, "/") {
		return zero, fmt.Errorf("invalid release module ID %q", key.module)
	}
	data, err := fs.ReadFile(os.DirFS(owners.declarations), key.module+".json")
	if err != nil {
		return zero, fmt.Errorf("read release declaration for %s: %w", key.module, err)
	}
	mod, err := engine.DecodeAppModuleV3(data)
	if err != nil {
		return zero, err
	}
	for _, c := range mod.Components {
		if mod.ModuleRef == key.module && mod.EntryComponent == key.component && c.ID == key.component &&
			c.Image.Ref == ref && c.Image.Digest == digest {
			return mod, nil
		}
	}
	return zero, fmt.Errorf("release declaration disagrees with catalog entry %s/%s", key.module, key.component)
}

func (owners releaseOwners) entry(key foundationOwnedImage, ref, digest string, repository name.Repository) (watchService, bool, error) {
	if entry, ok := owners.bound[key]; ok {
		return entry, true, nil
	}
	if owners.isBundled(key.module, key.component) {
		return watchService{}, false, nil
	}
	// A variant such as Immich Lite shares its alternative's service
	// contract, but retains its own catalog ID, pin and admitted releases.
	mod, err := owners.declaration(key, ref, digest)
	if err != nil {
		return watchService{}, false, err
	}
	var selected watchService
	for _, candidate := range owners.bound {
		if candidate.slug != mod.AlternativeRef || candidate.binding.component != key.component {
			continue
		}
		tag, pin, _ := strings.Cut(candidate.service.Tag, "@")
		primary, err := owners.declaration(candidate.binding, candidate.service.Image+":"+tag, pin)
		if err != nil {
			return watchService{}, false, err
		}
		repo, err := name.NewRepository(candidate.service.Image)
		if err != nil || repo.Name() != repository.Name() || primary.WorkloadRef != mod.WorkloadRef || primary.AlternativeRef != mod.AlternativeRef {
			return watchService{}, false, fmt.Errorf("variant %s has incompatible release owner %s", key.module, candidate.binding.module)
		}
		if selected.slug != "" {
			return watchService{}, false, fmt.Errorf("ambiguous variant service for %s/%s", key.module, key.component)
		}
		selected = candidate
	}
	return selected, selected.slug != "", nil
}

func (owner watchService) checkPin(ref, digest string) error {
	tag, pinned, _ := strings.Cut(owner.service.Tag, "@")
	if owner.service.Image+":"+tag != ref || pinned != digest || validateObservedImage(tag, pinned) != nil {
		return fmt.Errorf("catalog pin for %s/%s differs from %s/%s", owner.binding.module, owner.binding.component, owner.slug, owner.service.Name)
	}
	return nil
}
