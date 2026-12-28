package resolvedplan

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/kombifyio/stackkits/foundation"
)

// ManagedAddressParentDomain is the single Go parameter naming the managed
// parent domain for automatic homelab addresses (from foundation/architecture_v2.cue).
var ManagedAddressParentDomain = foundation.ManagedAddressParentDomain

// ManagedSignInParentDomain is the single Go parameter naming the dedicated
// parent domain for managed homelab sign-in origins (from foundation/architecture_v2.cue).
// DefaultSignInOriginHost keeps the shipped id.<domainBase> derivation until
// the managed sign-in name service exists.
var ManagedSignInParentDomain = foundation.ManagedSignInParentDomain

// Compiler owns an immutable governed catalog and produces ResolvedPlan v1.
// It is safe for concurrent use after construction.
type Compiler struct {
	catalog *indexedCatalog
	options Options
}

// NewCompiler validates and freezes the governed contract catalog.
func NewCompiler(catalog Catalog, options Options) (*Compiler, error) {
	if err := validateCompilerOptions(&options); err != nil {
		return nil, err
	}
	if err := validateExplicitImplementationInterfaceContracts(catalog); err != nil {
		return nil, err
	}
	normalizedCatalog := withCatalogDefaults(catalog)
	if !options.CatalogIsNormalizedExport {
		var err error
		normalizedCatalog, err = options.ContractValidator.normalizeCatalog(catalog)
		if err != nil {
			return nil, fail(ErrContractValidation, "catalog", "CUE #ArchitectureV2CatalogContract rejected catalog: %v", err)
		}
	}
	if err := validateCatalogModuleProfileComponents(normalizedCatalog); err != nil {
		return nil, err
	}
	indexed, err := options.ContractValidator.bindExpectedCatalogBodies(normalizedCatalog)
	if err != nil {
		return nil, fail(ErrContractValidation, "catalog.authority", "bind compiler to governed catalog bodies: %v", err)
	}
	boundAuthority, err := options.ContractValidator.bindExpectedAuthority(normalizedCatalog, options.AuthorityDefinitions, options)
	if err != nil {
		return nil, fail(ErrContractValidation, "catalog.authority", "bind compiler to governed authority projection: %v", err)
	}
	options.PlanAuthority = boundAuthority
	options.AuthorityDefinitions = nil
	return &Compiler{catalog: indexed, options: options}, nil
}

func validateCompilerOptions(options *Options) error {
	options.CompilerVersion = strings.TrimSpace(options.CompilerVersion)
	if options.CompilerVersion == "" {
		return fail(ErrInvalidInput, "options.compilerVersion", "compiler version is required")
	}
	if options.ContractValidator == nil || !options.ContractValidator.initialized {
		return fail(ErrInvalidInput, "options.contractValidator", "a concrete CUE contract validator is required")
	}
	if len(options.AuthorityDefinitions) == 0 {
		return fail(ErrInvalidInput, "options.authorityDefinitions", "at least one service-owned KitDefinition is required")
	}
	if err := validatePlanAuthority(options.PlanAuthority); err != nil {
		return err
	}
	if !samePlanAuthorityClass(options.ContractValidator.planAuthority, options.PlanAuthority) {
		return fail(ErrInvalidInput, "options.planAuthority", "compiler authority must exactly match its CUE validator authority")
	}
	if err := validateMinimumVersions(*options); err != nil {
		return err
	}
	if strings.TrimSpace(options.RendererID) == "" || strings.TrimSpace(options.RendererVersion) == "" {
		return fail(ErrInvalidInput, "options.renderer", "renderer ID and version are required")
	}
	if err := validateAuthorityCompilerNamespace(*options); err != nil {
		return err
	}
	return nil
}

func validateAuthorityCompilerNamespace(options Options) error {
	switch options.PlanAuthority.Class {
	case "product":
		if options.RendererID != "stackkit" ||
			!strings.HasPrefix(options.CompilerVersion, "stackkits-resolver/") ||
			strings.TrimPrefix(options.CompilerVersion, "stackkits-resolver/") != options.RendererVersion {
			return fail(ErrInvalidInput, "options.compilerVersion", "product authority requires the exact stackkits-resolver/<rendererVersion> and stackkit renderer namespace")
		}
	case "contract-fixture":
		if options.RendererID != "stackkit-contract-fixture" ||
			!strings.HasPrefix(options.CompilerVersion, "stackkits-contract-fixture/") ||
			strings.TrimPrefix(options.CompilerVersion, "stackkits-contract-fixture/") != options.RendererVersion {
			return fail(ErrInvalidInput, "options.compilerVersion", "contract-fixture authority requires its exact compiler and renderer namespace")
		}
	}
	return nil
}

func validatePlanAuthority(authority PlanAuthority) error {
	if authority.CatalogHash != "" || authority.AuthorityFingerprint != "" {
		return fail(ErrInvalidInput, "options.planAuthority", "semantic authorityFingerprint and catalogHash are compiler-derived per plan")
	}
	switch authority.Class {
	case "product":
		if authority.Document != "catalog" || !authority.GraduationEligible ||
			authority.Issuer != "stackkits-product-authority/v1" {
			return fail(ErrInvalidInput, "options.planAuthority", "product authority requires the pinned issuer")
		}
	case "contract-fixture":
		if authority.Document != "contractFixtureCatalog" || authority.GraduationEligible ||
			authority.Issuer != "stackkits-contract-fixture-authority/v1" {
			return fail(ErrInvalidInput, "options.planAuthority", "contract-fixture authority requires document contractFixtureCatalog and graduationEligible=false")
		}
	case "development":
		if authority.Document != "catalog" || authority.GraduationEligible ||
			authority.Issuer != "stackkits-development-authority/v1" {
			return fail(ErrInvalidInput, "options.planAuthority", "development authority requires document catalog and graduationEligible=false")
		}
	default:
		return fail(ErrInvalidInput, "options.planAuthority.class", "unsupported plan authority class %q", authority.Class)
	}
	return nil
}

func samePlanAuthorityClass(left, right PlanAuthority) bool {
	return left.Class == right.Class && left.Document == right.Document &&
		left.GraduationEligible == right.GraduationEligible && left.Issuer == right.Issuer &&
		left.AuthorityFingerprint == right.AuthorityFingerprint && left.CatalogHash == right.CatalogHash
}

func validateMinimumVersions(options Options) error {
	for optionPath, version := range map[string]string{
		"options.minimumCLIVersion":       options.MinimumCLIVersion,
		"options.minimumRuntimeVersion":   options.MinimumRuntimeVersion,
		"options.minimumGeneratorVersion": options.MinimumGeneratorVersion,
	} {
		if _, err := parseSemanticVersion(version); err != nil {
			return fail(ErrInvalidInput, optionPath, "semantic version is required: %v", err)
		}
	}
	return nil
}

// ValidateIntent runs the complete compiler with synthetic Inventory. The
// resulting plan is private to validation because it cannot bind a real host.
func (c *Compiler) ValidateIntent(definition KitDefinition, spec StackSpecV2) (string, error) {
	plan, err := c.compile(Input{Definition: definition, Spec: spec}, true)
	if err != nil {
		return "", err
	}
	return plan["specHash"].(string), nil
}

// CompilerVersion identifies the exact compiler that produced the validation.
func (c *Compiler) CompilerVersion() string {
	return c.options.CompilerVersion
}

func (c *Compiler) placeholderInventory(spec StackSpecV2) InventoryFacts {
	// Node-local render units may require a daemon identity. Derive daemon
	// references from the governed placements and use inert socket paths.
	daemonRefs := map[string]struct{}{}
	for _, module := range c.catalog.modules {
		units, _ := module["renderUnits"].([]any)
		for _, rawUnit := range units {
			unit, _ := rawUnit.(map[string]any)
			placement, _ := unit["placement"].(map[string]any)
			if daemonRef, ok := placement["daemonRef"].(string); ok {
				daemonRefs[daemonRef] = struct{}{}
			}
		}
	}
	daemons := make(map[string]any, len(daemonRefs))
	for index, ref := range sortedSet(daemonRefs) {
		daemons[ref] = map[string]any{
			"instanceRef": ref,
			"engine":      "docker",
			"socketPath":  fmt.Sprintf("/run/stackkit-validation/daemon-%d.sock", index),
		}
	}
	// Capacity and kernel features are optional observations. Leaving them
	// unknown preserves their normal unverified admission state.
	nodes, _ := spec["nodes"].([]any) // Already normalized by #KitSpecBinding.
	facts := make(map[string]any, len(nodes))
	for index, rawNode := range nodes {
		node := rawNode.(map[string]any)
		hardware := node["hardware"].(map[string]any)
		// 198.18.0.0/15 is reserved for benchmarking. Give every node
		// a deterministic, distinct unicast address for node-site listeners.
		offset := index + 1
		address := netip.AddrFrom4([4]byte{198, byte(18 + (offset >> 16)), byte(offset >> 8), byte(offset)})
		facts[node["id"].(string)] = map[string]any{
			"siteAddress":    address.String(),
			"arch":           hardware["arch"],
			"runtimeDaemons": daemons,
		}
	}
	return InventoryFacts{"schemaVersion": "stackkit.inventory/v1", "nodes": facts}
}

func (c *Compiler) validateAndResolveInputs(input Input, intentOnly bool) (*profileView, *specView, *resolution, error) {
	// Inspect the caller's discriminator before CUE normalization so a native
	// v2alpha2 document cannot be mistaken for a legacy document after defaults
	// are materialized. The forward contract has no global compute selector.
	rawSpecAPI, err := stringField(map[string]any(input.Spec), "spec", "apiVersion")
	if err != nil {
		return nil, nil, nil, err
	}
	if rawSpecAPI == architectureAPIVersionV2Alpha2 {
		rawInstall, exists, err := optionalObjectField(map[string]any(input.Spec), "spec", "install")
		if err != nil {
			return nil, nil, nil, err
		}
		if exists {
			if _, declared := rawInstall["computeTier"]; declared {
				return nil, nil, nil, fail(ErrInvalidInput, "spec.install.computeTier", "global computeTier is legacy-only; select computeProfile on every module")
			}
		}
	}
	for _, document := range []struct {
		path  string
		value map[string]any
	}{{"definition", input.Definition}, {"spec", input.Spec}, {"inventory", input.Inventory}} {
		if err := validateSecretReferences(document.value, document.path, ""); err != nil {
			return nil, nil, nil, err
		}
	}
	if err := validateRawInventoryRuntimeDaemonSocketPaths(input.Inventory); err != nil {
		return nil, nil, nil, err
	}
	normalizedDefinition, normalizedSpec, err := c.options.ContractValidator.normalizeBinding(input.Definition, input.Spec)
	if err != nil {
		var refusal *PrivilegedRouteOwnerDecision
		if errors.As(err, &refusal) {
			return nil, nil, nil, &CompileError{Code: ErrContractValidation, Path: "input.binding", Message: "CUE #KitSpecBinding rejected definition/spec: " + refusal.Error(), cause: refusal}
		}
		code := ErrContractValidation
		var bindingErr *cueBindingError
		if errors.As(err, &bindingErr) && bindingErr.profileMismatch {
			code = ErrProfileMismatch
		}
		return nil, nil, nil, &CompileError{Code: code, Path: "input.binding", Message: "CUE #KitSpecBinding rejected definition/spec: " + err.Error(), cause: err}
	}
	if intentOnly {
		input.Inventory = c.placeholderInventory(normalizedSpec)
	}
	normalizedInventory, err := c.options.ContractValidator.normalizeInventory(input.Inventory)
	if err != nil {
		return nil, nil, nil, &CompileError{Code: ErrContractValidation, Path: "input.inventory", Message: "CUE #InventoryFacts rejected inventory: " + err.Error(), cause: err}
	}
	normalizedInput := Input{Definition: normalizedDefinition, Spec: normalizedSpec, Inventory: normalizedInventory}
	profile, spec, err := validateInputs(normalizedInput)
	if err != nil {
		return nil, nil, nil, err
	}
	resolved, err := resolveContracts(profile, spec, c.catalog)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := c.resolveSetupGraph(profile, spec, resolved); err != nil {
		return nil, nil, nil, err
	}
	return profile, spec, resolved, nil
}

// Compile resolves one profile-bound desired spec and its observed inventory.
// The returned plan contains no plaintext secret values and its planHash covers
// the complete plan except the planHash field itself.
func (c *Compiler) Compile(input Input) (ResolvedPlan, error) {
	return c.compile(input, false)
}

func (c *Compiler) compile(input Input, intentOnly bool) (ResolvedPlan, error) {
	sourceIntentHash, err := canonicalHash(input.Spec, true)
	if err != nil {
		return nil, fmt.Errorf("source intent hash: %w", err)
	}
	profile, spec, resolved, err := c.validateAndResolveInputs(input, intentOnly)
	if err != nil {
		return nil, err
	}
	plan, err := c.buildPlan(profile, spec, resolved, sourceIntentHash)
	if err != nil {
		return nil, err
	}
	normalizedPlan, err := c.options.ContractValidator.normalizePlan(plan)
	if err != nil {
		return nil, fail(ErrContractValidation, "resolvedPlan", "CUE #ResolvedPlan rejected compiler output: %v", err)
	}
	delete(normalizedPlan, "planHash")
	planHash, err := canonicalHash(normalizedPlan, true)
	if err != nil {
		return nil, fmt.Errorf("normalized plan hash: %w", err)
	}
	if !isCanonicalSHA256(planHash) {
		return nil, fail(ErrContractValidation, "resolvedPlan.planHash", "computed planHash is not a canonical sha256 digest")
	}
	// #ResolvedPlan constrains planHash purely as #ContentHash and no CUE
	// validation, definition binding, authority binding, or catalog body check
	// derives any other field from planHash, so setting the canonical digest on
	// the already-normalized plan preserves exact CUE fixed-point normalization
	// without running a redundant full second CUE evaluation.
	normalizedPlan["planHash"] = planHash
	return normalizedPlan, nil
}

func freezeCatalog(catalog Catalog) (Catalog, error) {
	frozen := Catalog{}
	for _, artifact := range catalog.PlanArtifacts {
		if err := validateSecretReferences(map[string]any(artifact), "catalog.planArtifacts", ""); err != nil {
			return Catalog{}, err
		}
		clone, err := cloneObject(map[string]any(artifact), false)
		if err != nil {
			return Catalog{}, err
		}
		frozen.PlanArtifacts = append(frozen.PlanArtifacts, PlanArtifactContract(clone))
	}
	for _, contract := range catalog.Capabilities {
		if err := validateSecretReferences(map[string]any(contract), "catalog.capabilities", ""); err != nil {
			return Catalog{}, err
		}
		clone, err := cloneObject(map[string]any(contract), false)
		if err != nil {
			return Catalog{}, err
		}
		frozen.Capabilities = append(frozen.Capabilities, CapabilityContract(clone))
	}
	for _, provider := range catalog.Providers {
		if err := validateSecretReferences(map[string]any(provider), "catalog.providers", ""); err != nil {
			return Catalog{}, err
		}
		clone, err := cloneObject(map[string]any(provider), false)
		if err != nil {
			return Catalog{}, err
		}
		frozen.Providers = append(frozen.Providers, CapabilityProvider(clone))
	}
	for _, addon := range catalog.AddOns {
		if err := validateSecretReferences(map[string]any(addon), "catalog.addons", ""); err != nil {
			return Catalog{}, err
		}
		clone, err := cloneObject(map[string]any(addon), false)
		if err != nil {
			return Catalog{}, err
		}
		frozen.AddOns = append(frozen.AddOns, AddOnContract(clone))
	}
	for _, module := range catalog.Modules {
		if err := validateSecretReferences(map[string]any(module), "catalog.modules", ""); err != nil {
			return Catalog{}, err
		}
		clone, err := cloneObject(map[string]any(module), false)
		if err != nil {
			return Catalog{}, err
		}
		frozen.Modules = append(frozen.Modules, ModuleContract(clone))
	}
	for _, workload := range catalog.Workloads {
		if err := validateSecretReferences(map[string]any(workload), "catalog.workloads", ""); err != nil {
			return Catalog{}, err
		}
		clone, err := cloneObject(map[string]any(workload), false)
		if err != nil {
			return Catalog{}, err
		}
		frozen.Workloads = append(frozen.Workloads, WorkloadContract(clone))
	}
	for _, lifecycle := range catalog.ApplicationLifecycles {
		if err := validateSecretReferences(map[string]any(lifecycle), "catalog.applicationLifecycles", ""); err != nil {
			return Catalog{}, err
		}
		clone, err := cloneObject(map[string]any(lifecycle), false)
		if err != nil {
			return Catalog{}, err
		}
		frozen.ApplicationLifecycles = append(frozen.ApplicationLifecycles, ApplicationLifecycleContract(clone))
	}
	for _, approval := range catalog.PrivilegedInterfaceApprovals {
		if err := validateSecretReferences(map[string]any(approval), "catalog.privilegedInterfaceApprovals", ""); err != nil {
			return Catalog{}, err
		}
		clone, err := cloneObject(map[string]any(approval), false)
		if err != nil {
			return Catalog{}, err
		}
		frozen.PrivilegedInterfaceApprovals = append(frozen.PrivilegedInterfaceApprovals, PrivilegedInterfaceApproval(clone))
	}
	for _, executor := range catalog.RILActionExecutors {
		if err := validateSecretReferences(map[string]any(executor), "catalog.rilActionExecutors", ""); err != nil {
			return Catalog{}, err
		}
		clone, err := cloneObject(map[string]any(executor), false)
		if err != nil {
			return Catalog{}, err
		}
		frozen.RILActionExecutors = append(frozen.RILActionExecutors, RILActionExecutorContract(clone))
	}
	for _, primitive := range catalog.RILActionPrimitives {
		if err := validateSecretReferences(map[string]any(primitive), "catalog.rilActionPrimitives", ""); err != nil {
			return Catalog{}, err
		}
		clone, err := cloneObject(map[string]any(primitive), false)
		if err != nil {
			return Catalog{}, err
		}
		frozen.RILActionPrimitives = append(frozen.RILActionPrimitives, RILActionPrimitiveContract(clone))
	}
	return frozen, nil
}
