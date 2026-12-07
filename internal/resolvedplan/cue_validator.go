package resolvedplan

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	cueapi "cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/cuecontext"
	cueerrors "cuelang.org/go/cue/errors"
	"cuelang.org/go/cue/load"
	"cuelang.org/go/cue/parser"
	"golang.org/x/net/publicsuffix"
)

// CUEContractValidator is the non-substitutable schema authority used by
// Compiler. Its state can only be initialized by NewCUEContractValidator, so a
// caller cannot inject a no-op implementation and bypass #KitSpecBinding or
// #ResolvedPlan validation.
type CUEContractValidator struct {
	moduleRoot      string
	authoritySource map[string][]byte
	planAuthority   PlanAuthority
	boundAuthority  *expectedAuthorityBinding
	boundCatalog    *expectedCatalogBodyBinding
	cueContext      *cueapi.Context
	authorityScope  cueapi.Value
	envelopes       map[string]cueapi.Value
	compileMu       sync.Mutex
	initialized     bool
}

// NewCUEContractValidatorFromSources binds validation to an immutable,
// in-memory CUE module. virtualModuleRoot is an absolute namespace only; the
// constructor and subsequent validation never trust or materialize authority
// from that host path.
// Source keys are module-relative slash paths such as cue.mod/module.cue.
func NewCUEContractValidatorFromSources(virtualModuleRoot string, sources map[string][]byte) (*CUEContractValidator, error) {
	return NewCUEContractValidatorFromSourcesForAuthority(virtualModuleRoot, sources, DevelopmentPlanAuthority())
}

// NewCUEContractValidatorFromSourcesForAuthority additionally binds every
// verified plan to one exact product or contract-fixture authority class.
func NewCUEContractValidatorFromSourcesForAuthority(virtualModuleRoot string, sources map[string][]byte, authority PlanAuthority) (*CUEContractValidator, error) {
	if err := validatePlanAuthority(authority); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(virtualModuleRoot) {
		return nil, fmt.Errorf("CUE virtual module root must be absolute: %q", virtualModuleRoot)
	}
	moduleRoot := filepath.Clean(virtualModuleRoot)
	if len(sources) == 0 {
		return nil, fmt.Errorf("CUE in-memory authority sources are required")
	}
	frozen := make(map[string][]byte, len(sources))
	for relativePath, source := range sources {
		cleanPath := filepath.ToSlash(filepath.Clean(relativePath))
		if cleanPath == "." || filepath.IsAbs(relativePath) || strings.HasPrefix(cleanPath, "../") {
			return nil, fmt.Errorf("unsafe CUE authority source path %q", relativePath)
		}
		if len(bytes.TrimSpace(source)) == 0 {
			return nil, fmt.Errorf("CUE authority source %s is empty", cleanPath)
		}
		if _, exists := frozen[cleanPath]; exists {
			return nil, fmt.Errorf("duplicate CUE authority source path %s", cleanPath)
		}
		frozen[cleanPath] = bytes.Clone(source)
	}
	for _, required := range []string{
		"cue.mod/module.cue",
		"foundation/use_case_identity.cue",
		"foundation/architecture_v2_profiles.cue",
		"foundation/architecture_v2.cue",
		"foundation/application_lifecycle.cue",
		"foundation/architecture_v2_definition_binding.cue",
	} {
		if len(frozen[required]) == 0 {
			return nil, fmt.Errorf("CUE in-memory authority is missing %s", required)
		}
	}
	validator := &CUEContractValidator{moduleRoot: moduleRoot, authoritySource: frozen, planAuthority: authority}
	if err := validator.initializeAuthorityScope(); err != nil {
		return nil, fmt.Errorf("load StackKits Architecture v2 in-memory CUE authority: %w", err)
	}
	validator.initialized = true
	if err := validator.validateContract("constructor", "foundation.#ArchitectureAPIVersion"); err != nil {
		return nil, fmt.Errorf("load StackKits Architecture v2 in-memory CUE authority: %w", err)
	}
	return validator, nil
}

type cueBindingError struct {
	cause           error
	profileMismatch bool
}

func (e *cueBindingError) Error() string { return e.cause.Error() }
func (e *cueBindingError) Unwrap() error { return e.cause }

// NewCUEContractValidator binds validation to a concrete StackKits CUE module.
// moduleRoot must contain cue.mod/module.cue, the authority profile projection,
// foundation/architecture_v2.cue, and the semantic Definition binding.
func NewCUEContractValidator(moduleRoot string) (*CUEContractValidator, error) {
	return NewCUEContractValidatorForAuthority(moduleRoot, DevelopmentPlanAuthority())
}

// NewCUEContractValidatorForAuthority binds filesystem-backed validation to
// one exact plan authority class.
func NewCUEContractValidatorForAuthority(moduleRoot string, authority PlanAuthority) (*CUEContractValidator, error) {
	if err := validatePlanAuthority(authority); err != nil {
		return nil, err
	}
	if authority.Class == "product" {
		return nil, fmt.Errorf("graduation-eligible product authority requires immutable in-memory sources matching the pinned product distribution fingerprint")
	}
	absoluteRoot, err := filepath.Abs(moduleRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve CUE module root: %w", err)
	}
	absoluteRoot = filepath.Clean(absoluteRoot)
	for _, required := range []string{
		filepath.Join(absoluteRoot, "cue.mod", "module.cue"),
		filepath.Join(absoluteRoot, "foundation", "use_case_identity.cue"),
		filepath.Join(absoluteRoot, "foundation", "architecture_v2_profiles.cue"),
		filepath.Join(absoluteRoot, "foundation", "architecture_v2.cue"),
		filepath.Join(absoluteRoot, "foundation", "application_lifecycle.cue"),
		filepath.Join(absoluteRoot, "foundation", "architecture_v2_definition_binding.cue"),
	} {
		info, err := os.Stat(required)
		if err != nil {
			return nil, fmt.Errorf("CUE contract authority %s: %w", required, err)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("CUE contract authority %s is not a file", required)
		}
	}

	validator := &CUEContractValidator{moduleRoot: absoluteRoot, planAuthority: authority}
	if err := validator.initializeAuthorityScope(); err != nil {
		return nil, fmt.Errorf("load StackKits Architecture v2 CUE authority: %w", err)
	}
	validator.initialized = true
	if err := validator.validateContract("constructor", "foundation.#ArchitectureAPIVersion"); err != nil {
		return nil, fmt.Errorf("load StackKits Architecture v2 CUE authority: %w", err)
	}
	return validator, nil
}

func (v *CUEContractValidator) normalizeBinding(definition KitDefinition, spec StackSpecV2) (KitDefinition, StackSpecV2, error) {
	definitionJSON, err := json.Marshal(definition)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal KitDefinition: %w", err)
	}
	specJSON, err := json.Marshal(spec)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal StackSpecV2: %w", err)
	}
	value, err := v.normalizeContract("binding", "foundation.#KitSpecBinding", "{definition: "+string(definitionJSON)+", spec: "+string(specJSON)+"}")
	if err != nil {
		if refusal := v.privilegedRouteOwnerDecision(definitionJSON, spec); refusal != nil {
			return nil, nil, refusal
		}
		// If both documents are valid on their own, a failure of the binding is
		// specifically a definition/spec profile mismatch. If either standalone
		// document is invalid (for example an unknown field), preserve that as a
		// general contract-validation failure.
		definitionErr := v.validateContract("definition", "foundation.#KitDefinition", string(definitionJSON))
		specErr := v.validateContract("spec", "foundation.#StackSpecV2", string(specJSON))
		return nil, nil, &cueBindingError{cause: err, profileMismatch: definitionErr == nil && specErr == nil}
	}
	normalizedDefinition, err := decodeCUEField[KitDefinition](value, "definition")
	if err != nil {
		return nil, nil, err
	}
	normalizedSpec, err := decodeCUEField[StackSpecV2](value, "spec")
	if err != nil {
		return nil, nil, err
	}
	if err := requireSessionScopableDomain(normalizedSpec); err != nil {
		return nil, nil, err
	}
	return normalizedDefinition, normalizedSpec, nil
}

// requireSessionScopableDomain refuses a network.domain.base that is its own
// public suffix: a single label such as "home" (the list's default rule) or a
// listed suffix such as "home.arpa". The login broker scopes its session
// cookie to the domain, and browsers never share a cookie scoped to a public
// suffix, so every protected service would loop back to login.
func requireSessionScopableDomain(spec StackSpecV2) error {
	network, _ := spec["network"].(map[string]any)
	domain, _ := network["domain"].(map[string]any)
	base, _ := domain["base"].(string)
	base = strings.Trim(strings.ToLower(strings.TrimSpace(base)), ".")
	if base == "" {
		return nil
	}
	if suffix, _ := publicsuffix.PublicSuffix(base); suffix == base {
		return fmt.Errorf("network.domain.base %q is a public suffix, so no browser shares a login session across its services;"+
			" use a domain with at least two labels below the suffix, such as lab.home", base)
	}
	return nil
}

// NormalizeStackSpecBinding validates desired intent against the canonical
// StackSpec contract and the selected Kit Definition without inventing host
// inventory or compiling a target-specific ResolvedPlan.
func (v *CUEContractValidator) NormalizeStackSpecBinding(definition KitDefinition, spec StackSpecV2) (StackSpecV2, error) {
	_, normalized, err := v.normalizeBinding(definition, spec)
	return normalized, err
}

func (v *CUEContractValidator) normalizeDefinition(definition KitDefinition) (KitDefinition, error) {
	definitionJSON, err := json.Marshal(definition)
	if err != nil {
		return nil, fmt.Errorf("marshal KitDefinition: %w", err)
	}
	value, err := v.normalizeContract("definition", "foundation.#KitDefinition", string(definitionJSON))
	if err != nil {
		return nil, err
	}
	data, err := value.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("export normalized KitDefinition: %w", err)
	}
	return DecodeDocument[KitDefinition](data)
}

func (v *CUEContractValidator) normalizeInventory(inventory InventoryFacts) (InventoryFacts, error) {
	inventoryJSON, err := json.Marshal(inventory)
	if err != nil {
		return nil, fmt.Errorf("marshal InventoryFacts: %w", err)
	}
	value, err := v.normalizeContract("inventory", "foundation.#InventoryFacts", string(inventoryJSON))
	if err != nil {
		return nil, err
	}
	data, err := value.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("export normalized InventoryFacts: %w", err)
	}
	return DecodeDocument[InventoryFacts](data)
}

func (v *CUEContractValidator) normalizeResolvedSystem(system map[string]any) (map[string]any, error) {
	systemJSON, err := json.Marshal(system)
	if err != nil {
		return nil, fmt.Errorf("marshal resolved system: %w", err)
	}
	value, err := v.normalizeContract("resolved-system", "foundation.#ResolvedSystemPlanV2", string(systemJSON))
	if err != nil {
		return nil, err
	}
	data, err := value.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("export normalized resolved system: %w", err)
	}
	return DecodeDocument[map[string]any](data)
}

// withCatalogDefaults replaces absent catalog sections with empty ones, the
// shape the CUE contract and every consumer expect.
func withCatalogDefaults(catalog Catalog) Catalog {
	if catalog.Capabilities == nil {
		catalog.Capabilities = []CapabilityContract{}
	}
	if catalog.Providers == nil {
		catalog.Providers = []CapabilityProvider{}
	}
	if catalog.AddOns == nil {
		catalog.AddOns = []AddOnContract{}
	}
	if catalog.Modules == nil {
		catalog.Modules = []ModuleContract{}
	}
	if catalog.Workloads == nil {
		catalog.Workloads = []WorkloadContract{}
	}
	if catalog.ApplicationLifecycles == nil {
		catalog.ApplicationLifecycles = []ApplicationLifecycleContract{}
	}
	if catalog.PrivilegedInterfaceApprovals == nil {
		catalog.PrivilegedInterfaceApprovals = []PrivilegedInterfaceApproval{}
	}
	if catalog.RILActionPrimitives == nil {
		catalog.RILActionPrimitives = []RILActionPrimitiveContract{}
	}
	if catalog.RILActionExecutors == nil {
		catalog.RILActionExecutors = []RILActionExecutorContract{}
	}
	return catalog
}

// VerifyNormalizedCatalog reports whether catalog is exactly what the governed
// CUE #ArchitectureV2CatalogContract normalizes it to, so a trusted producer's
// export can skip re-evaluating that contract. It runs the full CUE
// normalization and is meant for generation and test gates, not for runtime.
func (v *CUEContractValidator) VerifyNormalizedCatalog(catalog Catalog) error {
	normalized, err := v.normalizeCatalog(catalog)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(normalized, withCatalogDefaults(catalog)) {
		return fmt.Errorf("catalog differs from its CUE-normalized form")
	}
	return nil
}

func (v *CUEContractValidator) normalizeCatalog(catalog Catalog) (Catalog, error) {
	catalog = withCatalogDefaults(catalog)
	document := map[string]any{
		"capabilities":                 catalog.Capabilities,
		"providers":                    catalog.Providers,
		"addons":                       catalog.AddOns,
		"modules":                      catalog.Modules,
		"workloads":                    catalog.Workloads,
		"applicationLifecycles":        catalog.ApplicationLifecycles,
		"privilegedInterfaceApprovals": catalog.PrivilegedInterfaceApprovals,
		"rilActionExecutors":           catalog.RILActionExecutors,
		"rilActionPrimitives":          catalog.RILActionPrimitives,
	}
	// A nil slice means the caller did not provide an authority value. Let CUE
	// materialize its governed minimal default instead of inventing one in Go.
	if catalog.PlanArtifacts != nil {
		document["planArtifacts"] = catalog.PlanArtifacts
	}
	catalogJSON, err := json.Marshal(document)
	if err != nil {
		return Catalog{}, fmt.Errorf("marshal Architecture v2 catalog: %w", err)
	}
	value, err := v.normalizeContract("catalog", "foundation.#ArchitectureV2CatalogContract", string(catalogJSON))
	if err != nil {
		return Catalog{}, err
	}
	data, err := value.MarshalJSON()
	if err != nil {
		return Catalog{}, fmt.Errorf("export normalized Architecture v2 catalog: %w", err)
	}
	var normalized Catalog
	decoder := json.NewDecoder(bytesReader(data))
	decoder.UseNumber()
	var wire struct {
		Capabilities                 []CapabilityContract           `json:"capabilities"`
		Providers                    []CapabilityProvider           `json:"providers"`
		AddOns                       []AddOnContract                `json:"addons"`
		Modules                      []ModuleContract               `json:"modules"`
		Workloads                    []WorkloadContract             `json:"workloads"`
		ApplicationLifecycles        []ApplicationLifecycleContract `json:"applicationLifecycles"`
		PrivilegedInterfaceApprovals []PrivilegedInterfaceApproval  `json:"privilegedInterfaceApprovals"`
		RILActionExecutors           []RILActionExecutorContract    `json:"rilActionExecutors"`
		RILActionPrimitives          []RILActionPrimitiveContract   `json:"rilActionPrimitives"`
		PlanArtifacts                []PlanArtifactContract         `json:"planArtifacts"`
	}
	if err := decoder.Decode(&wire); err != nil {
		return Catalog{}, fmt.Errorf("decode normalized Architecture v2 catalog: %w", err)
	}
	normalized.Capabilities = wire.Capabilities
	normalized.Providers = wire.Providers
	normalized.AddOns = wire.AddOns
	normalized.Modules = wire.Modules
	normalized.Workloads = wire.Workloads
	normalized.ApplicationLifecycles = wire.ApplicationLifecycles
	normalized.PrivilegedInterfaceApprovals = wire.PrivilegedInterfaceApprovals
	normalized.RILActionExecutors = wire.RILActionExecutors
	normalized.RILActionPrimitives = wire.RILActionPrimitives
	normalized.PlanArtifacts = wire.PlanArtifacts
	return normalized, nil
}

func (v *CUEContractValidator) validatePlan(plan ResolvedPlan) error {
	_, err := v.normalizePlanSchema(plan)
	return err
}

// ValidateCanonicalPlan re-runs the governed CUE #ResolvedPlan contract and
// requires the supplied plan to already equal the fully normalized result.
// This is deliberately a method on the non-substitutable concrete validator:
// downstream apply/generation gates cannot claim semantic verification from a
// self-consistent planHash alone or inject a no-op schema validator.
func (v *CUEContractValidator) ValidateCanonicalPlan(plan ResolvedPlan) error {
	if err := v.requireBoundCompiler(plan); err != nil {
		return err
	}
	normalized, err := v.normalizePlan(plan)
	if err != nil {
		return err
	}
	originalJSON, err := plan.MarshalCanonical()
	if err != nil {
		return fmt.Errorf("marshal supplied ResolvedPlan: %w", err)
	}
	normalizedJSON, err := normalized.MarshalCanonical()
	if err != nil {
		return fmt.Errorf("marshal CUE-normalized ResolvedPlan: %w", err)
	}
	if !bytes.Equal(originalJSON, normalizedJSON) {
		return fmt.Errorf("ResolvedPlan is CUE-valid only after normalization; canonical authority-bound plan shape is required")
	}
	return nil
}

func (v *CUEContractValidator) normalizePlan(plan ResolvedPlan) (ResolvedPlan, error) {
	normalized, planJSON, err := v.normalizePlanSchemaWithJSON(plan)
	if err != nil {
		return nil, err
	}
	if err := v.validateBoundDefinitionJSON(normalized, planJSON); err != nil {
		return nil, fmt.Errorf("ResolvedPlan Definition binding rejected plan: %w", err)
	}
	if err := v.validateBoundAuthority(normalized); err != nil {
		return nil, fmt.Errorf("ResolvedPlan authority projection rejected plan: %w", err)
	}
	if err := v.validateBoundCatalogBodies(normalized); err != nil {
		return nil, fmt.Errorf("ResolvedPlan catalog body binding rejected plan: %w", err)
	}
	return normalized, nil
}

// validateBoundDefinition selects the expected normalized Definition from the
// service-owned authority binding. The persisted plan never supplies this
// document, so recomputing planHash cannot replace or weaken its kit semantics.
func (v *CUEContractValidator) validateBoundDefinition(plan ResolvedPlan) error {
	return v.validateBoundDefinitionJSON(plan, nil)
}

func (v *CUEContractValidator) validateBoundDefinitionJSON(plan ResolvedPlan, planJSON []byte) error {
	if v == nil || v.boundAuthority == nil || len(v.boundAuthority.definitions) == 0 {
		return nil
	}
	kit, err := objectField(map[string]any(plan), "resolvedPlan", "kit")
	if err != nil {
		return err
	}
	slug, err := stringField(kit, "resolvedPlan.kit", "slug")
	if err != nil {
		return err
	}
	expected, exists := v.boundAuthority.definitions[slug]
	if !exists {
		return fmt.Errorf("resolvedPlan.kit.slug %q is not owned by this Definition authority", slug)
	}
	if len(planJSON) == 0 {
		planJSON, err = json.Marshal(plan)
		if err != nil {
			return fmt.Errorf("marshal ResolvedPlan for Definition binding: %w", err)
		}
	}
	definitionJSON := expected.definitionJSON
	if definitionJSON == "" {
		rawDef, err := json.Marshal(expected.normalized)
		if err != nil {
			return fmt.Errorf("marshal authority KitDefinition %s: %w", slug, err)
		}
		definitionJSON = string(rawDef)
	}
	_, err = v.normalizeContract(
		"plan-definition-binding", "foundation.#ResolvedPlanDefinitionBinding",
		"{definition: "+definitionJSON+", plan: "+string(planJSON)+"}",
	)
	return err
}

// normalizePlanSchema is an internal CUE-contract-only seam used by compiler
// schema tests. Runtime persistence and generation boundaries always call
// normalizePlan/ValidateCanonicalPlan and therefore still require the bound
// catalog, Definition, compiler, and renderer authority projection.
func (v *CUEContractValidator) normalizePlanSchema(plan ResolvedPlan) (ResolvedPlan, error) {
	normalized, _, err := v.normalizePlanSchemaWithJSON(plan)
	return normalized, err
}

func (v *CUEContractValidator) normalizePlanSchemaWithJSON(plan ResolvedPlan) (ResolvedPlan, []byte, error) {
	planJSON, err := json.Marshal(plan)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal ResolvedPlan: %w", err)
	}
	authorityJSON, err := json.Marshal(v.planAuthority)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal expected plan authority: %w", err)
	}
	value, err := v.normalizeContract("plan", "foundation.#ResolvedPlanValidation", "{plan: "+string(planJSON)+"}", "{plan: {authority: "+string(authorityJSON)+"}}")
	if err != nil {
		return nil, nil, err
	}
	validatedPlan := value.LookupPath(cueapi.ParsePath("plan"))
	if err := validatedPlan.Err(); err != nil {
		return nil, nil, fmt.Errorf("select validated ResolvedPlan: %w", err)
	}
	data, err := validatedPlan.MarshalJSON()
	if err != nil {
		return nil, nil, fmt.Errorf("export normalized ResolvedPlan: %w", err)
	}
	normalized, err := DecodeDocument[ResolvedPlan](data)
	if err != nil {
		return nil, nil, err
	}
	return normalized, data, nil
}

func (v *CUEContractValidator) validateContract(label, contract string, inputs ...string) error {
	_, err := v.normalizeContract(label, contract, inputs...)
	return err
}

// normalizeContract unifies one governed contract (a foundation reference)
// with concrete data documents and returns the fully validated result.
//
// cue.Context indexes every compiled file, together with the graph evaluated
// on it, for the Context's lifetime. Compiling each envelope as a file would
// therefore pin every evaluated plan (hundreds of MB per resolution) to the
// long-lived authority scope. Instead one small envelope file per contract
// shape is compiled once, the data is built as an unindexed expression, and
// the unified root is a fresh vertex that the GC reclaims once the caller
// drops the result. The envelope keeps the file-root evaluation the contracts
// were written for.
func (v *CUEContractValidator) normalizeContract(label, contract string, inputs ...string) (cueapi.Value, error) {
	if v == nil || !v.initialized || v.moduleRoot == "" || v.cueContext == nil {
		return cueapi.Value{}, fmt.Errorf("CUE contract validator is not initialized")
	}
	if err := v.rejectInMemoryHostFiles(); err != nil {
		return cueapi.Value{}, err
	}
	v.compileMu.Lock()
	defer v.compileMu.Unlock()
	virtualFile := filepath.Join(v.moduleRoot, ".stackkit-cue-validator", label+".cue")
	envelopeKey := fmt.Sprintf("%s\x00%d", contract, len(inputs))
	envelope, cached := v.envelopes[envelopeKey]
	if !cached {
		var source strings.Builder
		source.WriteString("value: " + contract)
		for index := range inputs {
			fmt.Fprintf(&source, " & input%d", index)
		}
		source.WriteString("\n")
		for index := range inputs {
			fmt.Fprintf(&source, "input%d: _\n", index)
		}
		envelope = v.cueContext.CompileString(source.String(), cueapi.Scope(v.authorityScope), cueapi.Filename(virtualFile))
		if v.envelopes == nil {
			v.envelopes = map[string]cueapi.Value{}
		}
		v.envelopes[envelopeKey] = envelope
	}
	root := envelope
	if len(inputs) > 0 {
		var document strings.Builder
		document.WriteString("{")
		for index, input := range inputs {
			if index > 0 {
				document.WriteString(", ")
			}
			fmt.Fprintf(&document, "input%d: %s", index, input)
		}
		document.WriteString("}")
		data, err := parser.ParseExpr(virtualFile, document.String())
		if err != nil {
			return cueapi.Value{}, err
		}
		root = envelope.Unify(v.cueContext.BuildExpr(data))
	}
	// All() ensures every regular field in validation envelopes is evaluated,
	// including the regular projections of package-hidden cross-graph proofs.
	// A concrete public projection alone is insufficient for those envelopes.
	if err := root.Validate(cueapi.Concrete(true), cueapi.All()); err != nil {
		details := strings.TrimSpace(cueerrors.Details(err, nil))
		if details != "" && details != err.Error() {
			return cueapi.Value{}, fmt.Errorf("%s: %w", details, err)
		}
		return cueapi.Value{}, err
	}
	value := root.LookupPath(cueapi.ParsePath("value"))
	if err := value.Err(); err != nil {
		return cueapi.Value{}, err
	}
	return value, nil
}

func (v *CUEContractValidator) rejectInMemoryHostFiles() error {
	if len(v.authoritySource) == 0 {
		return nil
	}
	if _, err := os.Stat(v.moduleRoot); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	return filepath.Walk(v.moduleRoot, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info == nil || info.IsDir() {
			return nil
		}
		return fmt.Errorf("CUE in-memory authority rejected host file %s", path)
	})
}

// initializeAuthorityScope loads and compiles the immutable base authority
// once. Validation expressions are subsequently compiled in that exact scope
// instead of reloading and rebuilding the full CUE module for every check.
// Besides bounding test/runtime cost, this prevents same-process filesystem
// changes from silently replacing the authority after construction.
func (v *CUEContractValidator) initializeAuthorityScope() error {
	if v == nil || v.moduleRoot == "" {
		return fmt.Errorf("CUE contract validator module root is required")
	}
	config := &load.Config{Dir: v.moduleRoot, ModuleRoot: v.moduleRoot}
	if len(v.authoritySource) > 0 {
		overlay := make(map[string]load.Source, len(v.authoritySource))
		allowedFiles := make(map[string]struct{}, len(v.authoritySource))
		for relativePath, authoritySource := range v.authoritySource {
			absolutePath := filepath.Join(v.moduleRoot, filepath.FromSlash(relativePath))
			overlay[absolutePath] = load.FromBytes(bytes.Clone(authoritySource))
			allowedFiles[filepath.Clean(absolutePath)] = struct{}{}
		}
		config.Overlay = overlay
		// load.Overlay merges with the host filesystem. ParseFile closes that
		// seam: a same-user file created under the virtual root is rejected
		// rather than becoming additional CUE authority.
		config.ParseFile = func(name string, src interface{}, config parser.Config) (*ast.File, error) {
			if _, ok := allowedFiles[filepath.Clean(name)]; !ok {
				return nil, fmt.Errorf("CUE in-memory authority rejected host file %s", name)
			}
			file, err := parser.ParseFile(name, src, config)
			if err == nil && v.planAuthority.Class == "product" {
				omitConcreteProjections(file)
			}
			return file, err
		}
	}
	instances := load.Instances([]string{"./foundation"}, config)
	if len(instances) != 1 {
		return fmt.Errorf("CUE loader returned %d instances, want 1", len(instances))
	}
	if instances[0].Err != nil {
		return instances[0].Err
	}
	ctx := cuecontext.New()
	base := ctx.BuildInstance(instances[0])
	if err := base.Validate(cueapi.All()); err != nil {
		return err
	}
	scope := ctx.CompileString("foundation: _")
	scope = scope.FillPath(cueapi.ParsePath("foundation"), base)
	if err := scope.Err(); err != nil {
		return err
	}
	v.cueContext = ctx
	v.authorityScope = scope
	return nil
}

func decodeCUEField[T ~map[string]any](value cueapi.Value, path string) (T, error) {
	field := value.LookupPath(cueapi.ParsePath(path))
	if err := field.Err(); err != nil {
		return nil, err
	}
	data, err := field.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("export normalized %s: %w", path, err)
	}
	return DecodeDocument[T](data)
}
