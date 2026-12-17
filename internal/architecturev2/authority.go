package architecturev2

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"

	cueapi "cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/load"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/internal/usecasecatalog"
)

type authorityProfile struct {
	Slug    stackspecmigration.KitProfile `json:"slug"`
	Package string                        `json:"package"`
}

type cueAuthority struct {
	moduleRoot      string
	contractSources map[string][]byte
	definitions     map[stackspecmigration.KitProfile]resolvedplan.KitDefinition
	catalog         resolvedplan.Catalog
	modulesByID     map[string]map[string]any
	workloadsByID   map[string]map[string]any
	planAuthority   resolvedplan.PlanAuthority
	// useCaseCapabilities is the embedded product projection of
	// UseCaseCatalog capability modules, keyed by use case. Filesystem and
	// contract-fixture authorities do not carry it.
	platformCatalog     usecasecatalog.PlatformCatalog
	pickerUseCases      []usecasecatalog.UseCase
	useCaseCapabilities map[string][]usecasecatalog.Capability
	// moduleLoads is the declared load (ADR-0037 vocabulary) of each module per
	// compute profile, projected from the same use-case fits; absent for a
	// module that no use case tier declares.
	moduleLoads map[string]map[string]usecasecatalog.UseCaseLoad
	// catalogIsNormalizedExport marks the embedded product bundle: its catalog
	// is the hash-verified, CUE-exported document, not a caller value.
	catalogIsNormalizedExport bool

	moduleProfilesOnce sync.Once
	moduleProfiles     []ModuleProfileCatalogEntry
	moduleProfilesErr  error
}

func indexCatalogModules(catalog resolvedplan.Catalog) (map[string]map[string]any, error) {
	byID := make(map[string]map[string]any, len(catalog.Modules))
	for _, module := range catalog.Modules {
		metadata, _ := module["metadata"].(map[string]any)
		if id, ok := metadata["id"].(string); ok && id != "" {
			if _, exists := byID[id]; exists {
				return nil, fmt.Errorf("duplicate catalog module id %q", id)
			}
			byID[id] = module
		}
	}
	return byID, nil
}

func indexCatalogWorkloads(catalog resolvedplan.Catalog) (map[string]map[string]any, error) {
	byID := make(map[string]map[string]any, len(catalog.Workloads))
	for _, workload := range catalog.Workloads {
		metadata, _ := workload["metadata"].(map[string]any)
		if id, ok := metadata["id"].(string); ok && id != "" {
			if _, exists := byID[id]; exists {
				return nil, fmt.Errorf("duplicate catalog workload id %q", id)
			}
			byID[id] = workload
		}
	}
	return byID, nil
}

func loadCUEAuthority(moduleRoot string) (*cueAuthority, error) {
	absoluteRoot, err := filepath.Abs(moduleRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve module root: %w", err)
	}
	authority := &cueAuthority{
		moduleRoot:    filepath.Clean(absoluteRoot),
		planAuthority: resolvedplan.DevelopmentPlanAuthority(),
	}
	// Load ./foundation once to extract both ArchitectureV2AuthorityProfiles
	// and ArchitectureV2Catalog from a single CUE evaluation, then batch-load
	// all profile packages in one load.Instances call sharing one cue.Context.
	cueCtx := cuecontext.New()
	foundationVal, err := authority.buildPackage(cueCtx, "foundation")
	if err != nil {
		return nil, fmt.Errorf("load base.ArchitectureV2AuthorityProfiles: %w", err)
	}
	profilesData, err := exportCUEExpressionJSON(foundationVal, "ArchitectureV2AuthorityProfiles")
	if err != nil {
		return nil, fmt.Errorf("load base.ArchitectureV2AuthorityProfiles: %w", err)
	}
	profiles, err := decodeAuthorityProfiles(profilesData)
	if err != nil {
		return nil, fmt.Errorf("load base.ArchitectureV2AuthorityProfiles: %w", err)
	}
	authority.definitions = make(map[stackspecmigration.KitProfile]resolvedplan.KitDefinition, len(profiles))

	catalogData, err := exportCUEExpressionJSON(foundationVal, "ArchitectureV2Catalog")
	if err != nil {
		return nil, fmt.Errorf("load base.ArchitectureV2Catalog: %w", err)
	}
	authority.catalog, err = decodeCatalogBytes(catalogData)
	if err != nil {
		return nil, fmt.Errorf("decode base.ArchitectureV2Catalog: %w", err)
	}
	authority.modulesByID, err = indexCatalogModules(authority.catalog)
	if err != nil {
		return nil, fmt.Errorf("index base.ArchitectureV2Catalog: %w", err)
	}
	authority.workloadsByID, err = indexCatalogWorkloads(authority.catalog)
	if err != nil {
		return nil, fmt.Errorf("index base.ArchitectureV2Catalog: %w", err)
	}

	profileArgs := make([]string, len(profiles))
	for i, profile := range profiles {
		profileArgs[i] = "./" + filepath.ToSlash(profile.Package)
	}
	profileInstances := load.Instances(profileArgs, &load.Config{
		Dir:        authority.moduleRoot,
		ModuleRoot: authority.moduleRoot,
	})
	if len(profileInstances) != len(profiles) {
		return nil, fmt.Errorf("CUE loader returned %d instances, want %d", len(profileInstances), len(profiles))
	}
	for i, profile := range profiles {
		inst := profileInstances[i]
		if inst.Err != nil {
			return nil, fmt.Errorf("load %s.Definition: %w", profile.Slug, inst.Err)
		}
		root := cueCtx.BuildInstance(inst)
		if err := root.Err(); err != nil {
			return nil, fmt.Errorf("load %s.Definition: %w", profile.Slug, err)
		}
		data, err := exportCUEExpressionJSON(root, "Definition")
		if err != nil {
			return nil, fmt.Errorf("load %s.Definition: %w", profile.Slug, err)
		}
		document, err := resolvedplan.DecodeDocument[map[string]any](data)
		if err != nil {
			return nil, fmt.Errorf("load %s.Definition: %w", profile.Slug, err)
		}
		definition := resolvedplan.KitDefinition(document)
		metadata, ok := document["metadata"].(map[string]any)
		slug, slugOK := metadata["slug"].(string)
		if !ok || !slugOK || slug != string(profile.Slug) {
			return nil, fmt.Errorf("%s.Definition exports metadata.slug %q", profile.Slug, metadata["slug"])
		}
		authority.definitions[profile.Slug] = definition
	}
	return authority, nil
}

// loadCUEContractFixtureAuthority loads only the non-product fixture package,
// its distinct Definition, and its catalog. Product service startup never
// parses this package and therefore cannot be broken by fixture drift.
func loadCUEContractFixtureAuthority(moduleRoot string) (*cueAuthority, error) {
	absoluteRoot, err := filepath.Abs(moduleRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve module root: %w", err)
	}
	authority := &cueAuthority{
		moduleRoot:    filepath.Clean(absoluteRoot),
		definitions:   make(map[stackspecmigration.KitProfile]resolvedplan.KitDefinition, 1),
		planAuthority: resolvedplan.ContractFixturePlanAuthority(),
	}
	fixtureRoot, err := authority.buildPackage(cuecontext.New(), "architecture/v2/contractfixture")
	if err != nil {
		return nil, fmt.Errorf("load contractfixture.ContractFixtureDefinition: %w", err)
	}
	definitionData, err := exportCUEExpressionJSON(fixtureRoot, "ContractFixtureDefinition")
	if err != nil {
		return nil, fmt.Errorf("load contractfixture.ContractFixtureDefinition: %w", err)
	}
	definitionDocument, err := resolvedplan.DecodeDocument[map[string]any](definitionData)
	if err != nil {
		return nil, fmt.Errorf("load contractfixture.ContractFixtureDefinition: %w", err)
	}
	if err := validateContractFixtureDefinition(definitionDocument); err != nil {
		return nil, err
	}
	authority.definitions[stackspecmigration.KitProfileBasement] = resolvedplan.KitDefinition(definitionDocument)
	catalogData, err := exportCUEExpressionJSON(fixtureRoot, "ArchitectureV2ContractFixtureCatalog")
	if err != nil {
		return nil, fmt.Errorf("load contractfixture.ArchitectureV2ContractFixtureCatalog: %w", err)
	}
	authority.catalog, err = decodeCatalogBytes(catalogData)
	if err != nil {
		return nil, fmt.Errorf("decode contractfixture.ArchitectureV2ContractFixtureCatalog: %w", err)
	}
	authority.modulesByID, err = indexCatalogModules(authority.catalog)
	if err != nil {
		return nil, fmt.Errorf("index contractfixture.ArchitectureV2ContractFixtureCatalog: %w", err)
	}
	authority.workloadsByID, err = indexCatalogWorkloads(authority.catalog)
	if err != nil {
		return nil, fmt.Errorf("index contractfixture.ArchitectureV2ContractFixtureCatalog: %w", err)
	}
	return authority, nil
}

func validateContractFixtureDefinition(document map[string]any) error {
	metadata, ok := document["metadata"].(map[string]any)
	if !ok {
		return fmt.Errorf("contractfixture.ContractFixtureDefinition has no metadata object")
	}
	slug, ok := metadata["slug"].(string)
	if !ok || slug != string(stackspecmigration.KitProfileBasement) {
		return fmt.Errorf("contractfixture.ContractFixtureDefinition exports metadata.slug %q, want %q", metadata["slug"], stackspecmigration.KitProfileBasement)
	}
	return nil
}

func decodeAuthorityProfiles(data []byte) ([]authorityProfile, error) {
	var profiles []authorityProfile
	decoder := json.NewDecoder(bytesReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&profiles); err != nil {
		return nil, err
	}
	if len(profiles) == 0 {
		return nil, fmt.Errorf("authority profile set is empty")
	}
	seen := make(map[stackspecmigration.KitProfile]struct{}, len(profiles))
	for index, profile := range profiles {
		if strings.TrimSpace(string(profile.Slug)) == "" || strings.TrimSpace(profile.Package) == "" {
			return nil, fmt.Errorf("authority profile %d requires slug and package", index)
		}
		if filepath.Base(profile.Package) != profile.Package || profile.Package == "." || profile.Package == ".." {
			return nil, fmt.Errorf("authority profile %s has unsafe package directory %q", profile.Slug, profile.Package)
		}
		if _, duplicate := seen[profile.Slug]; duplicate {
			return nil, fmt.Errorf("authority profile %s is duplicated", profile.Slug)
		}
		seen[profile.Slug] = struct{}{}
	}
	return profiles, nil
}

func (a *cueAuthority) buildPackage(cueCtx *cueapi.Context, directory string) (cueapi.Value, error) {
	instances := load.Instances([]string{"./" + filepath.ToSlash(directory)}, &load.Config{
		Dir:        a.moduleRoot,
		ModuleRoot: a.moduleRoot,
	})
	if len(instances) != 1 {
		return cueapi.Value{}, fmt.Errorf("CUE loader returned %d instances, want 1", len(instances))
	}
	if instances[0].Err != nil {
		return cueapi.Value{}, instances[0].Err
	}
	root := cueCtx.BuildInstance(instances[0])
	if err := root.Err(); err != nil {
		return cueapi.Value{}, err
	}
	return root, nil
}

func exportCUEExpressionJSON(root cueapi.Value, expression string) ([]byte, error) {
	value := root.LookupPath(cueapi.ParsePath(expression))
	if err := value.Validate(cueapi.Concrete(true)); err != nil {
		return nil, fmt.Errorf("%s is not a concrete contract: %w", expression, err)
	}
	data, err := value.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("export %s: %w", expression, err)
	}
	return data, nil
}

func decodeCatalogBytes(data []byte) (resolvedplan.Catalog, error) {
	decoder := json.NewDecoder(bytesReader(data))
	decoder.UseNumber()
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
	if err := decoder.Decode(&wire); err != nil {
		return resolvedplan.Catalog{}, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return resolvedplan.Catalog{}, fmt.Errorf("catalog contains multiple JSON values")
		}
		return resolvedplan.Catalog{}, fmt.Errorf("invalid trailing catalog data: %w", err)
	}
	return resolvedplan.Catalog{
		Capabilities:                 wire.Capabilities,
		Providers:                    wire.Providers,
		AddOns:                       wire.AddOns,
		Modules:                      wire.Modules,
		Workloads:                    wire.Workloads,
		ApplicationLifecycles:        wire.ApplicationLifecycles,
		PrivilegedInterfaceApprovals: wire.PrivilegedInterfaceApprovals,
		RILActionExecutors:           wire.RILActionExecutors,
		RILActionPrimitives:          wire.RILActionPrimitives,
		PlanArtifacts:                wire.PlanArtifacts,
	}, nil
}
