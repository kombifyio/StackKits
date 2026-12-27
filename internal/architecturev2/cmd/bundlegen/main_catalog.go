package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	cueapi "cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/load"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/scaffold"
	"gopkg.in/yaml.v3"
)

type cueJSONRequest struct {
	Directory  string
	Expression string
}

// loadCUEJSONDocuments loads every distinct CUE package once. Product bundle
// generation used to call load.Instances separately for the catalog and each
// Kit Definition, repeatedly parsing the same imported authority graph.
func loadCUEJSONDocuments(moduleRoot string, requests []cueJSONRequest) ([][]byte, error) {
	if len(requests) == 0 {
		return [][]byte{}, nil
	}
	directories := make([]string, 0, len(requests))
	directoryIndex := make(map[string]int, len(requests))
	for _, request := range requests {
		directory, err := cleanCUEPackageDirectory(request.Directory)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(request.Expression) == "" {
			return nil, fmt.Errorf("CUE document request requires an expression for %s", directory)
		}
		if _, exists := directoryIndex[directory]; exists {
			continue
		}
		directoryIndex[directory] = len(directories)
		directories = append(directories, directory)
	}
	args := make([]string, len(directories))
	for index, directory := range directories {
		args[index] = "./" + directory
	}
	instances := load.Instances(args, &load.Config{
		Dir: moduleRoot, ModuleRoot: moduleRoot,
	})
	if len(instances) != len(directories) {
		return nil, fmt.Errorf("CUE loader returned %d instances for %d requested package directories", len(instances), len(directories))
	}
	context := cuecontext.New()
	roots := make([]cueapi.Value, len(instances))
	for index, instance := range instances {
		if instance.Err != nil {
			return nil, fmt.Errorf("load CUE package %s: %w", directories[index], instance.Err)
		}
		roots[index] = context.BuildInstance(instance)
		if err := roots[index].Err(); err != nil {
			return nil, fmt.Errorf("build CUE package %s: %w", directories[index], err)
		}
	}
	result := make([][]byte, len(requests))
	for index, request := range requests {
		directory, err := cleanCUEPackageDirectory(request.Directory)
		if err != nil {
			return nil, err
		}
		root := roots[directoryIndex[directory]]
		value := root.LookupPath(cueapi.ParsePath(request.Expression))
		if err := value.Validate(cueapi.Concrete(true)); err != nil {
			return nil, fmt.Errorf("validate %s.%s: %w", directory, request.Expression, err)
		}
		data, err := value.MarshalJSON()
		if err != nil {
			return nil, fmt.Errorf("marshal %s.%s: %w", directory, request.Expression, err)
		}
		result[index] = data
	}
	return result, nil
}

func cleanCUEPackageDirectory(raw string) (string, error) {
	native := filepath.FromSlash(strings.TrimSpace(raw))
	if native == "" || filepath.IsAbs(native) || filepath.VolumeName(native) != "" {
		return "", fmt.Errorf("CUE package directory must be a non-empty repository-relative path")
	}
	directory := filepath.ToSlash(filepath.Clean(native))
	if directory == "." || directory == ".." || strings.HasPrefix(directory, "../") || strings.HasPrefix(directory, "/") {
		return "", fmt.Errorf("CUE package directory escapes the repository: %q", raw)
	}
	return directory, nil
}

func decodeResolvedPlanCatalog(data []byte) (resolvedplan.Catalog, error) {
	var wire struct {
		Capabilities                 []resolvedplan.CapabilityContract           `json:"capabilities"`
		Providers                    []resolvedplan.CapabilityProvider           `json:"providers"`
		AddOns                       []resolvedplan.AddOnContract                `json:"addons"`
		Modules                      []resolvedplan.ModuleContract               `json:"modules"`
		Workloads                    []resolvedplan.WorkloadContract             `json:"workloads"`
		ApplicationLifecycles        []resolvedplan.ApplicationLifecycleContract `json:"applicationLifecycles"`
		PrivilegedInterfaceApprovals []resolvedplan.PrivilegedInterfaceApproval  `json:"privilegedInterfaceApprovals"`
		RILActionExecutors           []resolvedplan.RILActionExecutorContract    `json:"rilActionExecutors"`
		RILActionPrimitives          []resolvedplan.RILActionPrimitiveContract   `json:"rilActionPrimitives"`
		PlanArtifacts                []resolvedplan.PlanArtifactContract         `json:"planArtifacts"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&wire); err != nil {
		return resolvedplan.Catalog{}, err
	}
	return resolvedplan.Catalog{
		Capabilities: wire.Capabilities, Providers: wire.Providers, AddOns: wire.AddOns,
		Modules: wire.Modules, Workloads: wire.Workloads, ApplicationLifecycles: wire.ApplicationLifecycles,
		PrivilegedInterfaceApprovals: wire.PrivilegedInterfaceApprovals,
		RILActionExecutors:           wire.RILActionExecutors,
		RILActionPrimitives:          wire.RILActionPrimitives,
		PlanArtifacts:                wire.PlanArtifacts,
	}, nil
}

// Referenced module facts consume the same compiled CUE image authority as the
// runtime renderer. Other legacy facts retain their existing scaffold workflow.
func writeReferencedModuleScaffolds(repoRoot, bundleRoot string) error {
	catalog, err := os.ReadFile(filepath.Join(bundleRoot, "catalog.json"))
	if err != nil {
		return err
	}
	paths, err := filepath.Glob(filepath.Join(repoRoot, "modules", "*", "module_facts.json"))
	if err != nil {
		return err
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var raw struct {
			Services []struct {
				ImageSource *scaffold.FactsImageSource `json:"imageSource"`
			} `json:"services"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return fmt.Errorf("read module facts %s: %w", path, err)
		}
		referenced := false
		for _, service := range raw.Services {
			referenced = referenced || service.ImageSource != nil
		}
		if !referenced {
			continue
		}
		facts, err := scaffold.LoadFactsWithCatalog(data, catalog)
		if err != nil {
			return fmt.Errorf("resolve module facts %s: %w", path, err)
		}
		if facts.Slug != filepath.Base(filepath.Dir(path)) {
			return fmt.Errorf("module facts slug differs from directory: %s", path)
		}
		artifacts, err := scaffold.Render(facts)
		if err != nil {
			return err
		}
		// The marker travels with a module-owned journey. Public export removes
		// tests; a later go generate there may create the scaffold baseline.
		testDir := filepath.Join(filepath.Dir(path), "tests")
		if err := ensureProjectedDirectory(repoRoot, testDir); err != nil {
			return err
		}
		marker := filepath.Join(testDir, ".custom-journey")
		customJourney := false
		if info, err := os.Lstat(marker); err == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("custom journey marker is not a regular file: %s", marker)
			}
			customJourney = true
			for _, name := range []string{"reference-compose.yml", "integration_test.sh"} {
				journey := filepath.Join(filepath.Dir(marker), name)
				info, err := os.Lstat(journey)
				if err != nil || !info.Mode().IsRegular() {
					return fmt.Errorf("custom journey requires a regular %s", journey)
				}
			}
			composePath := filepath.Join(testDir, "reference-compose.yml")
			composeData, err := os.ReadFile(composePath)
			if err != nil {
				return err
			}
			var compose struct {
				Services map[string]struct {
					Image string `yaml:"image"`
				} `yaml:"services"`
			}
			if err := yaml.Unmarshal(composeData, &compose); err != nil {
				return fmt.Errorf("read custom journey compose %s: %w", composePath, err)
			}
			for _, service := range facts.Services {
				if service.ImageSource != nil && compose.Services[service.Name].Image != service.Image+":"+service.Tag {
					return fmt.Errorf("custom journey %s service %s image differs from catalog", composePath, service.Name)
				}
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		for name, content := range artifacts {
			if customJourney && (name == "tests/reference-compose.yml" || name == "tests/integration_test.sh") {
				continue
			}
			if err := writeProjectedSource(repoRoot, filepath.Join("modules", facts.Slug, name), []byte(content)); err != nil {
				return err
			}
		}
	}
	return nil
}
