package resolvedplan

import (
	"errors"
	"fmt"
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

// Compile resolves one profile-bound desired spec and its observed inventory.
// The returned plan contains no plaintext secret values and its planHash covers
// the complete plan except the planHash field itself.
func (c *Compiler) Compile(input Input) (ResolvedPlan, error) {
	sourceIntentHash, err := canonicalHash(input.Spec, true)
	if err != nil {
		return nil, fmt.Errorf("source intent hash: %w", err)
	}
	// Inspect the caller's discriminator before CUE normalization so a native
	// v2alpha2 document cannot be mistaken for a legacy document after defaults
	// are materialized. The forward contract has no global compute selector.
	rawSpecAPI, err := stringField(map[string]any(input.Spec), "spec", "apiVersion")
	if err != nil {
		return nil, err
	}
	if rawSpecAPI == architectureAPIVersionV2Alpha2 {
		rawInstall, exists, err := optionalObjectField(map[string]any(input.Spec), "spec", "install")
		if err != nil {
			return nil, err
		}
		if exists {
			if _, declared := rawInstall["computeTier"]; declared {
				return nil, fail(ErrInvalidInput, "spec.install.computeTier", "global computeTier is legacy-only; select computeProfile on every module")
			}
		}
	}
	for _, document := range []struct {
		path  string
		value map[string]any
	}{{"definition", input.Definition}, {"spec", input.Spec}, {"inventory", input.Inventory}} {
		if err := validateSecretReferences(document.value, document.path, ""); err != nil {
			return nil, err
		}
	}
	if err := validateRawInventoryRuntimeDaemonSocketPaths(input.Inventory); err != nil {
		return nil, err
	}
	normalizedDefinition, normalizedSpec, err := c.options.ContractValidator.normalizeBinding(input.Definition, input.Spec)
	if err != nil {
		var refusal *PrivilegedRouteOwnerDecision
		if errors.As(err, &refusal) {
			return nil, &CompileError{Code: ErrContractValidation, Path: "input.binding", Message: "CUE #KitSpecBinding rejected definition/spec: " + refusal.Error(), cause: refusal}
		}
		code := ErrContractValidation
		var bindingErr *cueBindingError
		if errors.As(err, &bindingErr) && bindingErr.profileMismatch {
			code = ErrProfileMismatch
		}
		return nil, &CompileError{Code: code, Path: "input.binding", Message: "CUE #KitSpecBinding rejected definition/spec: " + err.Error(), cause: err}
	}
	normalizedInventory, err := c.options.ContractValidator.normalizeInventory(input.Inventory)
	if err != nil {
		return nil, fail(ErrContractValidation, "input.inventory", "CUE #InventoryFacts rejected inventory: %v", err)
	}
	normalizedInput := Input{Definition: normalizedDefinition, Spec: normalizedSpec, Inventory: normalizedInventory}
	profile, spec, err := validateInputs(normalizedInput)
	if err != nil {
		return nil, err
	}
	resolved, err := resolveContracts(profile, spec, c.catalog)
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

func (c *Compiler) buildPlan(profile *profileView, spec *specView, resolved *resolution, sourceIntentHash string) (ResolvedPlan, error) {
	hashes, err := buildPlanHashes(spec)
	if err != nil {
		return nil, err
	}
	contracts, err := c.buildPlanContracts(spec, resolved)
	if err != nil {
		return nil, err
	}
	deployment, err := c.buildPlanDeployment(profile, spec, resolved, contracts, hashes, sourceIntentHash)
	if err != nil {
		return nil, err
	}
	if err := c.attachProviderOwnerGateRefs(contracts.providers, deployment.gates); err != nil {
		return nil, err
	}
	topology, err := c.buildPlanTopology(profile, spec, resolved)
	if err != nil {
		return nil, err
	}
	if err := applyDataCapacityAdmission(
		contracts.modules, contracts.workloads, topology.data, deployment.storage, deployment.system, spec.nodes,
	); err != nil {
		return nil, err
	}
	if err := applyStorageFilesystemAdmission(contracts.modules, deployment.storage, deployment.system, spec.nodes); err != nil {
		return nil, err
	}
	if err := applyAcceleratorAdmission(contracts.modules, spec.nodes); err != nil {
		return nil, err
	}
	if err := applySandboxRuntimeAdmission(contracts.modules, spec.nodes); err != nil {
		return nil, err
	}
	if err := applyHostKernelCapabilityAdmission(contracts.modules, spec.nodes); err != nil {
		return nil, err
	}
	privilegedInterfaceApprovals, err := c.resolvePrivilegedInterfaceApprovals(contracts.modules, deployment.gates)
	if err != nil {
		return nil, err
	}
	planEvidence := append(append([]string(nil), profile.evidence...), contracts.evidence...)
	planEvidence = sortStringsUnique(append(planEvidence, availabilityEvidence(profile, spec)...))
	outputRoot, err := stringField(deployment.generation, "generation", "outputRoot")
	if err != nil {
		return nil, err
	}
	resolvedBridge, err := buildResolvedBridgePlan(spec, contracts.modules, contracts.providers, topology, c.catalog.modules)
	if err != nil {
		return nil, err
	}
	resolvedKit := map[string]any{"slug": profile.slug, "version": profile.version, "definitionHash": hashes.definition}
	identityTrust, err := buildResolvedIdentityTrust(profile.identityTrust, spec, contracts)
	if err != nil {
		return nil, err
	}
	backupPolicy, err := cloneObject(spec.backupPolicy, true)
	if err != nil {
		return nil, err
	}
	if err := validateRecoveryObjectives(topology.data, backupPolicy, contracts.workloads); err != nil {
		return nil, err
	}
	driftPolicy, err := cloneObject(spec.driftPolicy, true)
	if err != nil {
		return nil, err
	}
	notifications, err := buildNotificationProjection(spec.notifications)
	if err != nil {
		return nil, err
	}
	brandProjection, err := buildBrandProjection(spec.originalSpec)
	if err != nil {
		return nil, err
	}
	localReachability, homeLANDiscovery, err := buildHomeNetworkProjections(spec, deployment.network, topology.sites)
	if err != nil {
		return nil, err
	}
	externalHostBindings, hostConformanceReceipts, err := buildExternalHostProjection(spec, hashes.spec, hashes.inventory, deployment.system)
	if err != nil {
		return nil, err
	}
	homeAccessRequirements, externalHomeAccessBindings, err := buildHomeAccessProjection(
		spec, hashes.spec, topology.sites, topology.nodes, contracts.capabilities, contracts.modules,
	)
	if err != nil {
		return nil, err
	}
	backupTargetRequirements, externalBackupTargetBindings, err := buildBackupTargetProjection(
		spec, hashes.spec, topology.sites, topology.nodes, contracts.capabilities, contracts.modules,
	)
	if err != nil {
		return nil, err
	}
	homeBackupTargetRequirements, externalHomeBackupTargetBindings, err := buildHomeBackupTargetProjection(
		spec, hashes.spec, topology.sites, topology.nodes, contracts.capabilities, contracts.modules,
	)
	if err != nil {
		return nil, err
	}
	federationLinkRequirements, externalFederationLinkBindings, err := buildFederationLinkProjection(
		spec, hashes.spec, topology.sites, topology.nodes, contracts.capabilities, contracts.modules, resolvedBridge,
	)
	if err != nil {
		return nil, err
	}
	if err := validateWorkloadCompanionPlacement(contracts.workloads, contracts.modules); err != nil {
		return nil, err
	}
	if err := bindResolvedModulePlanInputs(contracts.modules, modulePlanInputSource{
		stackID: spec.stackID, kit: resolvedKit, sites: topology.sites,
		controlPlane: topology.controlPlane, bridge: resolvedBridge,
		identity: deployment.identity, identityTrust: identityTrust, data: topology.data, failurePolicy: topology.failurePolicy,
		backupPolicy: backupPolicy, driftPolicy: driftPolicy, observability: spec.observability,
		localReachability: localReachability, homeLANDiscovery: homeLANDiscovery,
		homeAccessRequirements: homeAccessRequirements, externalHomeAccessBindings: externalHomeAccessBindings,
		backupTargetRequirements: backupTargetRequirements, externalBackupTargetBindings: externalBackupTargetBindings,
		homeBackupTargetRequirements: homeBackupTargetRequirements, externalHomeBackupTargetBindings: externalHomeBackupTargetBindings,
		federationLinkRequirements: federationLinkRequirements, externalFederationLinkBindings: externalFederationLinkBindings,
		availability: topology.availability,
		nodes:        topology.nodes, capabilities: contracts.capabilities, providers: contracts.providers,
		install: deployment.install, system: deployment.system, storage: deployment.storage, network: deployment.network, gates: deployment.gates,
	}); err != nil {
		return nil, err
	}
	if err := bindResolvedModuleRenderInputs(contracts.modules, moduleRenderInputSource{
		backupPolicy:  backupPolicy,
		stackID:       spec.stackID,
		kit:           resolvedKit,
		sites:         topology.sites,
		controlPlane:  topology.controlPlane,
		identity:      deployment.identity,
		identityTrust: identityTrust,
		data:          topology.data,
		failurePolicy: topology.failurePolicy,
		network:       deployment.network,
		gates:         deployment.gates,
		install:       deployment.install,
		system:        deployment.system,
		storage:       deployment.storage,
		nodes:         topology.nodes,
		workloads:     contracts.workloads,
		lifecycles:    contracts.applicationLifecycles,
		modules:       contracts.modules,
		dataProfile:   spec.originalSpec["dataProfile"],
	}); err != nil {
		return nil, err
	}
	executionReadiness, err := buildExecutionReadiness(contracts.providers, contracts.modules, deployment.artifacts, planEvidence, c.options.RendererID, outputRoot, deployment.routeHealth, resolvedBridge)
	if err != nil {
		return nil, err
	}

	plan := ResolvedPlan{
		"apiVersion":                       "stackkit.resolved-plan/v1",
		"kind":                             "ResolvedPlan",
		"stackId":                          spec.stackID,
		"kit":                              resolvedKit,
		"compilerVersion":                  c.options.CompilerVersion,
		"sourceIntentHash":                 sourceIntentHash,
		"specHash":                         hashes.spec,
		"inventoryHash":                    hashes.inventory,
		"install":                          deployment.install,
		"compatibility":                    c.buildCompatibility(spec.apiVersion),
		"generation":                       deployment.generation,
		"source":                           deployment.source,
		"sites":                            topology.sites,
		"nodes":                            topology.nodes,
		"externalHostBindings":             externalHostBindings,
		"hostConformanceReceipts":          hostConformanceReceipts,
		"homeAccessRequirements":           homeAccessRequirements,
		"externalHomeAccessBindings":       externalHomeAccessBindings,
		"backupTargetRequirements":         backupTargetRequirements,
		"externalBackupTargetBindings":     externalBackupTargetBindings,
		"homeBackupTargetRequirements":     homeBackupTargetRequirements,
		"externalHomeBackupTargetBindings": externalHomeBackupTargetBindings,
		"federationLinkRequirements":       federationLinkRequirements,
		"externalFederationLinkBindings":   externalFederationLinkBindings,
		"controlPlane":                     topology.controlPlane,
		"capabilities":                     contracts.capabilities,
		"providers":                        contracts.providers,
		"workloads":                        contracts.workloads,
		"applicationLifecycles":            contracts.applicationLifecycles,
		"modules":                          contracts.modules,
		"resourceDemand":                   contracts.resourceDemand,
		"runtimeNetworks":                  contracts.runtimeNetworks,
		"privilegedInterfaceApprovals":     privilegedInterfaceApprovals,
		"placement":                        deployment.placement,
		"availability":                     topology.availability,
		"identity":                         deployment.identity,
		"identityTrust":                    identityTrust,
		"data":                             topology.data,
		"failurePolicy":                    topology.failurePolicy,
		"backupPolicy":                     backupPolicy,
		"driftPolicy":                      driftPolicy,
		"system":                           deployment.system,
		"storage":                          deployment.storage,
		"network":                          deployment.network,
		"homeLANDiscovery":                 homeLANDiscovery,
		"gates":                            deployment.gates,
		"executionReadiness":               executionReadiness,
		"evidence":                         planEvidence,
	}
	if spec.observability != nil {
		plan["observability"] = spec.observability
	}
	if notifications != nil {
		plan["notifications"] = notifications
	}
	// Derived, non-authoritative render input; omitted while the stack has no
	// Stack Identity, so plans without one keep their exact hash.
	if brandProjection != nil {
		plan["brandProjection"] = brandProjection
	}
	// Preserve the canonical profile record without adding defaults to older
	// Standard specs. These fields participate in the resolved plan hash.
	for _, key := range []string{"dataProfile", "edition", "loc", "offlineBundle"} {
		if value, exists := spec.originalSpec[key]; exists {
			plan[key] = value
		}
	}
	if placement, _ := spec.originalSpec["placement"].(map[string]any); placement["mode"] == "local-only" {
		plan["homeOnly"] = true
	}
	return c.finalizePlan(plan, spec, resolved, resolvedBridge)
}

func (c *Compiler) finalizePlan(plan ResolvedPlan, spec *specView, resolved *resolution, resolvedBridge map[string]any) (ResolvedPlan, error) {
	if spec.fleetRef != "" {
		plan["fleetRef"] = spec.fleetRef
	}
	if len(resolved.addonSelection) > 0 {
		plan["addons"] = resolved.addonSelection
	}
	if spec.access != nil {
		access, err := cloneObject(spec.access, true)
		if err != nil {
			return nil, err
		}
		plan["access"] = access
	}
	if resolvedBridge != nil {
		plan["bridge"] = resolvedBridge
	}
	semanticAuthority, err := deriveSemanticPlanAuthority(plan, c.catalog, c.options.PlanAuthority)
	if err != nil {
		return nil, fmt.Errorf("derive semantic plan authority: %w", err)
	}
	plan["authority"] = serializedPlanAuthority(semanticAuthority)
	planHash, err := canonicalHash(plan, true)
	if err != nil {
		return nil, fmt.Errorf("plan hash: %w", err)
	}
	plan["planHash"] = planHash
	return plan, nil
}

func buildResolvedBridgePlan(spec *specView, modules, providers []any, topology planTopology, catalogModules ...map[string]map[string]any) (map[string]any, error) {
	if spec.bridge == nil {
		return nil, nil
	}
	selectedSiteRefs := make([]string, 0, len(spec.sites))
	for _, site := range spec.sites {
		selectedSiteRefs = append(selectedSiteRefs, site.id)
	}
	return resolveBridgePlan(
		spec.bridge,
		modules,
		selectedSiteRefs,
		spec.authoritySiteRef,
		resolvedNodeSiteIndex(spec.nodes),
		topology.data,
		spec.access,
		providers,
		catalogModules...,
	)
}

func serializedPlanAuthority(authority PlanAuthority) map[string]any {
	result := map[string]any{
		"class": authority.Class, "document": authority.Document,
		"graduationEligible": authority.GraduationEligible, "issuer": authority.Issuer,
		"catalogHash": authority.CatalogHash,
	}
	if authority.AuthorityFingerprint != "" {
		result["authorityFingerprint"] = authority.AuthorityFingerprint
	}
	return result
}

type planHashes struct {
	definition string
	spec       string
	inventory  string
}

func buildPlanHashes(spec *specView) (planHashes, error) {
	var hashes planHashes
	var err error
	if hashes.definition, err = canonicalHash(spec.originalDefinition, true); err != nil {
		return hashes, fmt.Errorf("definition hash: %w", err)
	}
	if hashes.spec, err = canonicalHash(spec.originalSpec, true); err != nil {
		return hashes, fmt.Errorf("spec hash: %w", err)
	}
	if hashes.inventory, err = canonicalInventoryHash(spec.originalInventory); err != nil {
		return hashes, fmt.Errorf("inventory hash: %w", err)
	}
	return hashes, nil
}

type planContracts struct {
	capabilities          []any
	providers             []any
	workloads             []any
	applicationLifecycles []any
	modules               []any
	runtimeNetworks       []any
	evidence              []string
	providerSites         map[string][]string
	providerNodes         map[string][]string
	moduleSites           map[string][]string
	moduleNodes           map[string][]string
	resourceDemand        []any
}

func (c *Compiler) buildPlanContracts(spec *specView, resolved *resolution) (planContracts, error) {
	var contracts planContracts
	var err error
	if contracts.capabilities, contracts.evidence, err = c.buildCapabilities(spec, resolved); err != nil {
		return contracts, err
	}
	var providerEvidence []string
	if contracts.providers, providerEvidence, contracts.providerSites, contracts.providerNodes, err = c.buildProviders(spec, resolved); err != nil {
		return contracts, err
	}
	contracts.evidence = append(contracts.evidence, providerEvidence...)
	if contracts.modules, contracts.runtimeNetworks, contracts.moduleSites, contracts.moduleNodes, err = c.buildModules(spec, resolved, contracts.providerSites, contracts.providerNodes); err != nil {
		return contracts, err
	}
	if contracts.resourceDemand, err = aggregateModuleResourceDemand(contracts.modules); err != nil {
		return contracts, err
	}
	if !spec.legacyComputeTier {
		if err := applyModuleResourceAdmission(contracts.modules, contracts.resourceDemand, spec.nodes); err != nil {
			return contracts, err
		}
	}
	if contracts.workloads, err = c.buildWorkloads(spec, resolved, contracts.modules); err != nil {
		return contracts, err
	}
	if contracts.applicationLifecycles, err = c.buildApplicationLifecycles(contracts.workloads); err != nil {
		return contracts, err
	}
	contracts.evidence = append(contracts.evidence, collectModuleEvidence(c.catalog, sortedStringMapKeys(contracts.moduleSites))...)
	return contracts, nil
}

type planDeployment struct {
	install     map[string]any
	generation  map[string]any
	artifacts   []any
	source      map[string]any
	system      map[string]any
	storage     map[string]any
	network     map[string]any
	routeHealth []any
	gates       map[string]any
	placement   []any
	identity    map[string]any
}

func (c *Compiler) buildPlanDeployment(profile *profileView, spec *specView, resolved *resolution, contracts planContracts, hashes planHashes, sourceIntentHash string) (planDeployment, error) {
	var deployment planDeployment
	var err error
	if deployment.install, err = c.buildInstall(spec, resolved); err != nil {
		return deployment, err
	}
	if deployment.generation, deployment.artifacts, err = c.buildGeneration(profile, spec, hashes.definition, contracts.modules); err != nil {
		return deployment, err
	}
	if deployment.source, err = buildSource(spec, sourceIntentHash, hashes.spec, hashes.inventory, hashes.definition); err != nil {
		return deployment, err
	}
	if deployment.system, err = buildSystem(spec); err != nil {
		return deployment, err
	}
	// Materialize the exact CUE defaults before deriving an external-host
	// requirements hash. The hash must be reproducible from the persisted plan,
	// not from an earlier partially defaulted intent representation.
	if deployment.system, err = c.options.ContractValidator.normalizeResolvedSystem(deployment.system); err != nil {
		return deployment, fmt.Errorf("normalize resolved system for external host admission: %w", err)
	}
	if deployment.storage, err = cloneObject(spec.storage, true); err != nil {
		return deployment, err
	}
	if deployment.network, deployment.routeHealth, err = buildNetwork(profile, spec, resolved, contracts.modules, contracts.providerSites, c.catalog); err != nil {
		return deployment, err
	}
	nodeSites := make(map[string]string, len(spec.nodeByID))
	for nodeRef, node := range spec.nodeByID {
		nodeSites[nodeRef] = node.siteRef
	}
	if deployment.gates, err = buildGates(profile, resolved, c.catalog, contracts.providerSites, contracts.providerNodes, contracts.moduleSites, contracts.moduleNodes, nodeSites, deployment.artifacts, deployment.routeHealth); err != nil {
		return deployment, err
	}
	if deployment.placement, err = buildPlacement(contracts.workloads); err != nil {
		return deployment, err
	}
	deployment.identity, err = buildIdentity(profile, spec)
	return deployment, err
}

type planTopology struct {
	sites         []any
	nodes         []any
	controlPlane  map[string]any
	availability  map[string]any
	failurePolicy map[string]any
	data          map[string]any
}

func (c *Compiler) buildPlanTopology(profile *profileView, spec *specView, resolved *resolution) (planTopology, error) {
	var topology planTopology
	var err error
	if topology.sites, err = cloneSites(spec.sites); err != nil {
		return topology, err
	}
	if topology.nodes, err = cloneNodes(spec.nodes); err != nil {
		return topology, err
	}
	if topology.controlPlane, err = cloneObject(spec.controlPlane, true); err != nil {
		return topology, err
	}
	if topology.availability, err = buildResolvedAvailability(profile, spec); err != nil {
		return topology, err
	}
	if topology.failurePolicy, err = cloneObject(spec.partitionPolicy, true); err != nil {
		return topology, err
	}
	topology.data, err = c.buildData(profile, spec, resolved)
	return topology, err
}

func (c *Compiler) buildCapabilities(spec *specView, resolved *resolution) ([]any, []string, error) {
	result := make([]any, 0, len(resolved.capabilityIDs))
	var evidence []string
	for _, id := range resolved.capabilityIDs {
		contract := c.catalog.capabilities[id]
		supported, err := stringListField(contract, "catalog.capabilities."+id, "supportedSiteKinds", true)
		if err != nil {
			return nil, nil, err
		}
		eligible := false
		for kind := range spec.siteKinds {
			if contains(supported, kind) {
				eligible = true
				break
			}
		}
		if !eligible {
			return nil, nil, fail(ErrUnrealizedCapability, "capabilities."+id, "capability contract does not support any selected site kind")
		}
		contractHash, err := canonicalHash(contract, true)
		if err != nil {
			return nil, nil, err
		}
		entry := map[string]any{"id": id, "providerRef": resolved.providerByCap[id], "contractHash": contractHash}
		if tlsProfile, exists, err := optionalObjectField(contract, "catalog.capabilities."+id, "tlsProfile"); err != nil {
			return nil, nil, err
		} else if exists {
			entry["tlsProfile"], err = cloneObject(tlsProfile, true)
			if err != nil {
				return nil, nil, err
			}
		}
		if settings := resolved.settingsByCap[id]; len(settings) > 0 {
			clean, err := cloneObject(settings, true)
			if err != nil {
				return nil, nil, err
			}
			delete(clean, "providerRef")
			if len(clean) > 0 {
				entry["settings"] = clean
			}
		}
		if refs := resolved.secretRefsByCap[id]; len(refs) > 0 {
			entry["secretRefs"] = refs
		}
		result = append(result, entry)
		contractEvidence, err := stringListField(contract, "catalog.capabilities."+id, "evidence", false)
		if err != nil {
			return nil, nil, err
		}
		evidence = append(evidence, contractEvidence...)
	}
	return result, evidence, nil
}

func (c *Compiler) buildProviders(spec *specView, resolved *resolution) ([]any, []string, map[string][]string, map[string][]string, error) {
	result := make([]any, 0, len(resolved.providerIDs))
	providerSites := make(map[string][]string, len(resolved.providerIDs))
	providerNodes := make(map[string][]string, len(resolved.providerIDs))
	var evidence []string
	for _, id := range resolved.providerIDs {
		provider, err := c.buildProvider(spec, resolved, id)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		result = append(result, provider.entry)
		providerSites[id] = provider.siteRefs
		providerNodes[id] = provider.nodeRefs
		evidence = append(evidence, provider.evidence...)
	}
	return result, evidence, providerSites, providerNodes, nil
}

type builtProvider struct {
	entry    map[string]any
	evidence []string
	siteRefs []string
	nodeRefs []string
}

func (c *Compiler) buildProvider(spec *specView, resolved *resolution, id string) (builtProvider, error) {
	contract := c.catalog.providers[id]
	version, err := metadataVersion(contract, "catalog.providers."+id)
	if err != nil {
		return builtProvider{}, err
	}
	supported, err := stringListField(contract, "catalog.providers."+id, "supportedSiteKinds", true)
	if err != nil {
		return builtProvider{}, err
	}
	siteRefs, nodeRefs := providerTargetRefs(spec, supported)
	if resolved.availability != nil && id == resolved.availability.providerRef && resolved.availability.selector == "control-plane-members" {
		siteRefs, nodeRefs, err = controlPlaneMemberTargetRefs(spec, supported)
		if err != nil {
			return builtProvider{}, err
		}
	}
	if len(siteRefs) == 0 || len(nodeRefs) == 0 {
		return builtProvider{}, fail(ErrUnrealizedCapability, "providers."+id, "provider has no enabled target nodes")
	}
	contractHash, err := canonicalHash(contract, true)
	if err != nil {
		return builtProvider{}, err
	}
	realization, err := objectField(contract, "catalog.providers."+id, "realization")
	if err != nil {
		return builtProvider{}, err
	}
	resolvedRealization, err := cloneObject(realization, true)
	if err != nil {
		return builtProvider{}, err
	}
	kind, err := stringField(realization, "catalog.providers."+id+".realization", "kind")
	if err != nil {
		return builtProvider{}, err
	}
	providerEvidence, err := stringListField(contract, "catalog.providers."+id, "evidence", false)
	if err != nil {
		return builtProvider{}, err
	}
	owner, err := buildProviderOwner(id, kind, version, contractHash, contract, realization, providerEvidence, resolved)
	if err != nil {
		return builtProvider{}, err
	}
	entry := map[string]any{
		"id": id, "version": version, "contractHash": contractHash,
		"provides":           stringSliceAny(providerCapabilities(id, resolved)),
		"workloadRefs":       stringSliceAny(providerWorkloads(id, resolved)),
		"runtimeAdapterRefs": stringSliceAny(providerRuntimeAdapters(id, resolved)),
		"siteRefs":           stringSliceAny(siteRefs), "realization": resolvedRealization,
	}
	if rawIssuers, exists := contract["certificateIssuers"]; exists {
		cloned, err := cloneObject(map[string]any{"certificateIssuers": rawIssuers}, true)
		if err != nil {
			return builtProvider{}, err
		}
		entry["certificateIssuers"] = cloned["certificateIssuers"]
	}
	for _, field := range []string{"overlayContracts", "remoteActionContracts"} {
		if rawContracts, exists := contract[field]; exists {
			cloned, err := cloneObject(map[string]any{field: rawContracts}, true)
			if err != nil {
				return builtProvider{}, err
			}
			entry[field] = cloned[field]
		}
	}
	if owner != nil {
		entry["owner"] = owner
	}
	return builtProvider{entry: entry, evidence: providerEvidence, siteRefs: siteRefs, nodeRefs: nodeRefs}, nil
}

func providerRuntimeAdapters(providerID string, resolved *resolution) []string {
	var adapters []string
	for _, workload := range resolved.workloads {
		if workload.runtimeAdapterProviderID == providerID && workload.runtimeAdapterID != "" {
			adapters = append(adapters, workload.runtimeAdapterID)
		}
	}
	return sortStringsUnique(adapters)
}

func providerWorkloads(providerID string, resolved *resolution) []string {
	var workloads []string
	for id, workload := range resolved.workloads {
		if workload.providerID == providerID {
			workloads = append(workloads, id)
		}
	}
	return sortStringsUnique(workloads)
}

func providerCapabilities(providerID string, resolved *resolution) []string {
	var provides []string
	for capability, provider := range resolved.providerByCap {
		if provider == providerID {
			provides = append(provides, capability)
		}
	}
	return sortStringsUnique(provides)
}

func providerTargetRefs(spec *specView, supported []string) ([]string, []string) {
	var siteRefs, nodeRefs []string
	for _, node := range spec.nodes {
		if !node.enabled || !contains(supported, node.siteKind) {
			continue
		}
		nodeRefs = append(nodeRefs, node.id)
		siteRefs = append(siteRefs, node.siteRef)
	}
	return sortStringsUnique(siteRefs), sortStringsUnique(nodeRefs)
}

func controlPlaneMemberTargetRefs(spec *specView, supported []string) ([]string, []string, error) {
	members, err := stringListField(spec.controlPlane, "spec.controlPlane", "members", true)
	if err != nil {
		return nil, nil, err
	}
	var siteRefs, nodeRefs []string
	for _, member := range members {
		node, exists := spec.nodeByID[member]
		if !exists || !node.enabled || !contains(supported, node.siteKind) {
			return nil, nil, fail(ErrUnrealizedCapability, "spec.controlPlane.members", "HA provider cannot target control member %q", member)
		}
		nodeRefs = append(nodeRefs, node.id)
		siteRefs = append(siteRefs, node.siteRef)
	}
	return sortStringsUnique(siteRefs), sortStringsUnique(nodeRefs), nil
}

func buildProviderOwner(providerID, kind, version, contractHash string, contract, realization map[string]any, evidence []string, resolved *resolution) (map[string]any, error) {
	switch kind {
	case "host", "external":
		return buildHostExternalProviderOwner(providerID, kind, version, contractHash, contract, realization, evidence, resolved)
	case "modules", "none", "contract", "topology":
		return nil, nil
	default:
		return nil, fail(ErrInvalidInput, "catalog.providers."+providerID+".realization.kind", "unsupported realization %q", kind)
	}
}

func buildHostExternalProviderOwner(providerID, kind, version, contractHash string, contract, realization map[string]any, evidence []string, resolved *resolution) (map[string]any, error) {
	path := "catalog.providers." + providerID + ".realization"
	ownerRef, err := stringField(realization, path, "ownerRef")
	if err != nil {
		return nil, err
	}
	if ownerRef != providerID {
		return nil, fail(ErrContractConflict, path+".ownerRef", "ownerRef must identify the provider contract itself until a governed owner catalog exists")
	}
	support, err := objectField(realization, path, "realizationSupport")
	if err != nil {
		return nil, err
	}
	resolvedSupport, err := cloneObject(support, true)
	if err != nil {
		return nil, err
	}
	ownerInputs, err := resolveProviderOwnerInputs(providerID, realization, resolved)
	if err != nil {
		return nil, err
	}
	healthContracts, err := objectListOptional(contract, "health")
	if err != nil {
		return nil, err
	}
	if len(healthContracts) == 0 || len(evidence) == 0 {
		return nil, fail(ErrUnrealizedCapability, path+".ownerRef", "host/external owner requires governed health and evidence contracts")
	}
	return map[string]any{
		"ref": ownerRef, "kind": kind, "version": version, "contractHash": contractHash,
		"realizationSupport": resolvedSupport, "inputs": ownerInputs,
	}, nil
}

func resolveProviderOwnerInputs(providerID string, realization map[string]any, resolved *resolution) (map[string]any, error) {
	bindings, exists, err := optionalObjectField(realization, "catalog.providers."+providerID+".realization", "inputBindings")
	if err != nil {
		return nil, err
	}
	values := map[string]any{}
	secretRefs := map[string]any{}
	if !exists {
		return map[string]any{"values": values, "secretRefs": secretRefs}, nil
	}
	for _, inputRef := range sortedStringMapKeys(bindings) {
		binding, err := asObject(bindings[inputRef], "catalog.providers."+providerID+".realization.inputBindings."+inputRef)
		if err != nil {
			return nil, err
		}
		source, err := stringField(binding, "catalog.providers."+providerID+".realization.inputBindings."+inputRef, "source")
		if err != nil {
			return nil, err
		}
		capabilityRef, err := stringField(binding, "catalog.providers."+providerID+".realization.inputBindings."+inputRef, "capabilityRef")
		if err != nil {
			return nil, err
		}
		if resolved.providerByCap[capabilityRef] != providerID {
			return nil, fail(ErrContractConflict, "catalog.providers."+providerID+".realization.inputBindings."+inputRef+".capabilityRef", "input binding capability %q is not selected through this provider", capabilityRef)
		}
		key, err := stringField(binding, "catalog.providers."+providerID+".realization.inputBindings."+inputRef, "key")
		if err != nil {
			return nil, err
		}
		switch source {
		case "capability-setting":
			value, bound := resolved.settingsByCap[capabilityRef][key]
			if !bound {
				continue
			}
			clone, err := cloneObject(map[string]any{"value": value}, true)
			if err != nil {
				return nil, err
			}
			values[inputRef] = clone["value"]
		case "capability-secret":
			value, bound := resolved.secretRefsByCap[capabilityRef][key]
			if bound {
				secretRefs[inputRef] = value
			}
		default:
			return nil, fail(ErrInvalidInput, "catalog.providers."+providerID+".realization.inputBindings."+inputRef+".source", "unsupported owner input source %q", source)
		}
	}
	return map[string]any{"values": values, "secretRefs": secretRefs}, nil
}

func (c *Compiler) attachProviderOwnerGateRefs(providers []any, gates map[string]any) error {
	healthGates, err := objectListField(gates, "gates", "health")
	if err != nil {
		return err
	}
	evidenceGates, err := objectListField(gates, "gates", "evidence")
	if err != nil {
		return err
	}
	healthByProvider := make(map[string][]string)
	for _, gate := range healthGates {
		targetKind, err := stringField(gate, "gates.health", "targetKind")
		if err != nil {
			return err
		}
		if targetKind != "provider" {
			continue
		}
		targetRef, err := stringField(gate, "gates.health", "targetRef")
		if err != nil {
			return err
		}
		gateID, err := stringField(gate, "gates.health", "id")
		if err != nil {
			return err
		}
		healthByProvider[targetRef] = append(healthByProvider[targetRef], gateID)
	}
	evidenceByScenario := make(map[string]string, len(evidenceGates))
	for _, gate := range evidenceGates {
		scenario, err := stringField(gate, "gates.evidence", "scenario")
		if err != nil {
			return err
		}
		gateID, err := stringField(gate, "gates.evidence", "id")
		if err != nil {
			return err
		}
		evidenceByScenario[scenario] = gateID
	}
	for _, rawProvider := range providers {
		provider, err := asObject(rawProvider, "providers")
		if err != nil {
			return err
		}
		rawOwner, exists := provider["owner"]
		if !exists {
			continue
		}
		owner, err := asObject(rawOwner, "providers.owner")
		if err != nil {
			return err
		}
		providerID, err := stringField(provider, "providers", "id")
		if err != nil {
			return err
		}
		healthRefs := sortStringsUnique(healthByProvider[providerID])
		if len(healthRefs) == 0 {
			return fail(ErrUnrealizedCapability, "providers."+providerID+".owner.healthGateRefs", "owner has no provider health gate")
		}
		scenarios, err := stringListField(c.catalog.providers[providerID], "catalog.providers."+providerID, "evidence", true)
		if err != nil {
			return err
		}
		evidenceRefs := make([]string, 0, len(scenarios))
		for _, scenario := range scenarios {
			gateID, exists := evidenceByScenario[scenario]
			if !exists {
				return fail(ErrUnrealizedCapability, "providers."+providerID+".owner.evidenceGateRefs", "owner evidence scenario %q has no resolved gate", scenario)
			}
			evidenceRefs = append(evidenceRefs, gateID)
		}
		owner["healthGateRefs"] = stringSliceAny(healthRefs)
		owner["evidenceGateRefs"] = stringSliceAny(sortStringsUnique(evidenceRefs))
	}
	return nil
}

func (c *Compiler) buildWorkloads(spec *specView, resolved *resolution, modules []any) ([]any, error) {
	installBootstrap, err := resolveInstallBootstrapLevel(spec.install)
	if err != nil {
		return nil, err
	}
	result := make([]any, 0, len(resolved.workloadIDs))
	moduleByID := make(map[string]map[string]any, len(modules))
	for _, rawModule := range modules {
		module := rawModule.(map[string]any)
		id, err := stringField(module, "modules", "id")
		if err != nil {
			return nil, err
		}
		moduleByID[id] = module
	}
	for _, id := range resolved.workloadIDs {
		selection := resolved.workloads[id]
		path := "catalog.workloads." + id
		version, err := metadataVersion(selection.contract, path)
		if err != nil {
			return nil, err
		}
		contractHash, err := canonicalHash(selection.contract, true)
		if err != nil {
			return nil, err
		}
		alternativeHash, err := canonicalHash(selection.alternative, true)
		if err != nil {
			return nil, err
		}
		kind, err := stringField(selection.contract, path, "kind")
		if err != nil {
			return nil, err
		}
		functionalCapabilities, err := stringListField(selection.contract, path, "functionalCapabilities", true)
		if err != nil {
			return nil, err
		}
		dataClasses, err := stringListField(selection.contract, path, "dataClasses", false)
		if err != nil {
			return nil, err
		}
		route, err := objectField(selection.alternative, path+".alternatives."+selection.alternativeID, "route")
		if err != nil {
			return nil, err
		}
		setup, err := objectField(selection.alternative, path+".alternatives."+selection.alternativeID, "setup")
		if err != nil {
			return nil, err
		}
		module, exists := moduleByID[selection.moduleID]
		if !exists {
			return nil, fail(ErrUnrealizedModule, "spec.workloads."+id, "resolved workload module %q is missing", selection.moduleID)
		}
		runtime, err := objectField(module, "modules."+selection.moduleID, "runtime")
		if err != nil {
			return nil, err
		}
		resolvedRuntime := map[string]any{}
		for _, field := range []string{"kind", "delivery"} {
			value, err := stringField(runtime, "modules."+selection.moduleID+".runtime", field)
			if err != nil {
				return nil, err
			}
			resolvedRuntime[field] = value
		}
		if selection.runtimeAdapterID != "" {
			adapterProvider := c.catalog.providers[selection.runtimeAdapterProviderID]
			adapterModule := c.catalog.modules[selection.runtimeAdapterModuleID]
			providerVersion, err := metadataVersion(adapterProvider, "catalog.providers."+selection.runtimeAdapterProviderID)
			if err != nil {
				return nil, err
			}
			providerHash, err := canonicalHash(adapterProvider, true)
			if err != nil {
				return nil, err
			}
			moduleVersion, err := metadataVersion(adapterModule, "catalog.modules."+selection.runtimeAdapterModuleID)
			if err != nil {
				return nil, err
			}
			moduleHash, err := canonicalHash(adapterModule, true)
			if err != nil {
				return nil, err
			}
			resolvedRuntime["adapter"] = map[string]any{
				"id":                   selection.runtimeAdapterID,
				"providerRef":          selection.runtimeAdapterProviderID,
				"providerVersion":      providerVersion,
				"providerContractHash": providerHash,
				"moduleRef":            selection.runtimeAdapterModuleID,
				"moduleVersion":        moduleVersion,
				"moduleContractHash":   moduleHash,
			}
			resolvedRuntime["fallback"] = map[string]any{
				"adapterRefs":          append([]string{}, selection.runtimeAdapterFallbackIDs...),
				"identityCommitPolicy": "fallback-before-identity-commit",
				"failurePolicy":        "complete-independent-graph",
			}
		}
		settings, err := cloneObject(selection.settings, true)
		if err != nil {
			return nil, err
		}
		secretRefs, err := cloneObject(selection.secretRefs, true)
		if err != nil {
			return nil, err
		}
		resolvedRoute, err := cloneObject(route, true)
		if err != nil {
			return nil, err
		}
		resolvedSetup, err := cloneObject(setup, true)
		if err != nil {
			return nil, err
		}
		resolvedAlternative := map[string]any{
			"id": selection.alternativeID, "contractHash": alternativeHash,
			"providerRef": selection.providerID, "moduleRef": selection.moduleID,
			"route": resolvedRoute, "runtime": resolvedRuntime, "setup": resolvedSetup,
		}
		if infrastructure, exists, err := optionalObjectField(selection.alternative, path+".alternatives."+selection.alternativeID, "infrastructure"); err != nil {
			return nil, err
		} else if exists {
			resolvedInfrastructure, err := cloneObject(infrastructure, true)
			if err != nil {
				return nil, err
			}
			resolvedAlternative["infrastructure"] = resolvedInfrastructure
		}
		resolvedWorkload := map[string]any{
			"id": id, "version": version, "contractHash": contractHash, "kind": kind,
			"functionalCapabilities": stringSliceAny(functionalCapabilities),
			"dataClasses":            stringSliceAny(dataClasses),
			"alternative":            resolvedAlternative,
			"siteRefs":               stringSliceAny(selection.siteRefs), "nodeRefs": stringSliceAny(selection.nodeRefs),
			"settings": settings, "secretRefs": secretRefs,
		}
		resolvedWorkload["bootstrapLevel"], resolvedWorkload["bootstrapLevelSource"] = installBootstrap.workloadBootstrapLevel(selection.bootstrapLevel)
		if selection.exclusiveNode {
			resolvedWorkload["exclusiveNode"] = true
		}
		result = append(result, resolvedWorkload)
	}
	return result, nil
}

func (c *Compiler) buildApplicationLifecycles(workloads []any) ([]any, error) {
	result := make([]any, 0, len(workloads))
	for index, rawWorkload := range workloads {
		workload, ok := rawWorkload.(map[string]any)
		if !ok {
			return nil, fail(ErrInvalidInput, fmt.Sprintf("workloads[%d]", index), "must be an object")
		}
		id, err := stringField(workload, fmt.Sprintf("workloads[%d]", index), "id")
		if err != nil {
			return nil, err
		}
		kind, err := stringField(workload, fmt.Sprintf("workloads[%d]", index), "kind")
		if err != nil {
			return nil, err
		}
		if kind != "application" {
			continue
		}
		contract, exists := c.catalog.applicationLifecycles[id]
		if !exists {
			return nil, fail(ErrInvalidInput, "catalog.applicationLifecycles", "selected application workload %q has no lifecycle contract", id)
		}
		version, err := metadataVersion(contract, "catalog.applicationLifecycles."+id)
		if err != nil {
			return nil, err
		}
		contractHash, err := canonicalHash(contract, true)
		if err != nil {
			return nil, err
		}
		workloadRef, err := stringField(contract, "catalog.applicationLifecycles."+id, "workloadRef")
		if err != nil {
			return nil, err
		}
		packageRef, err := stringField(contract, "catalog.applicationLifecycles."+id, "packageRef")
		if err != nil {
			return nil, err
		}
		lifecycle, err := objectField(contract, "catalog.applicationLifecycles."+id, "lifecycle")
		if err != nil {
			return nil, err
		}
		resolvedLifecycle, err := cloneObject(lifecycle, true)
		if err != nil {
			return nil, err
		}
		delivery, err := c.applicationLifecycleDelivery(workload, id, fmt.Sprintf("workloads[%d]", index))
		if err != nil {
			return nil, err
		}
		result = append(result, map[string]any{
			"id": id, "version": version, "contractHash": contractHash,
			"workloadRef": workloadRef, "packageRef": packageRef,
			"delivery": delivery, "lifecycle": resolvedLifecycle,
		})
	}
	return result, nil
}

func (c *Compiler) applicationLifecycleDelivery(
	resolvedWorkload map[string]any,
	workloadID string,
	path string,
) (map[string]any, error) {
	resolvedAlternative, err := objectField(resolvedWorkload, path, "alternative")
	if err != nil {
		return nil, err
	}
	alternativeID, err := stringField(resolvedAlternative, path+".alternative", "id")
	if err != nil {
		return nil, err
	}
	resolvedRuntime, err := objectField(resolvedAlternative, path+".alternative", "runtime")
	if err != nil {
		return nil, err
	}
	deliveryKind, err := stringField(resolvedRuntime, path+".alternative.runtime", "delivery")
	if err != nil {
		return nil, err
	}
	delivery := map[string]any{"kind": deliveryKind}
	if deliveryKind != "application-adapter" && deliveryKind != "selected-paas" {
		return delivery, nil
	}
	resolvedAdapter, exists, err := optionalObjectField(resolvedRuntime, path+".alternative.runtime", "adapter")
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fail(
			ErrContractConflict,
			path+".alternative.runtime.adapter",
			"application workload %q requires one exact delivery adapter",
			workloadID,
		)
	}
	adapterRef, err := stringField(resolvedAdapter, path+".alternative.runtime.adapter", "id")
	if err != nil {
		return nil, err
	}

	catalogWorkload, exists := c.catalog.workloads[workloadID]
	if !exists {
		return nil, fail(ErrInvalidInput, "catalog.workloads", "selected application workload %q is absent", workloadID)
	}
	alternatives, err := objectListField(catalogWorkload, "catalog.workloads."+workloadID, "alternatives")
	if err != nil {
		return nil, err
	}
	var selectedAlternative map[string]any
	for index, alternative := range alternatives {
		candidateID, candidateErr := stringField(
			alternative,
			fmt.Sprintf("catalog.workloads.%s.alternatives[%d]", workloadID, index),
			"id",
		)
		if candidateErr != nil {
			return nil, candidateErr
		}
		if candidateID == alternativeID {
			if selectedAlternative != nil {
				return nil, fail(
					ErrContractConflict,
					"catalog.workloads."+workloadID+".alternatives",
					"application alternative %q is duplicated",
					alternativeID,
				)
			}
			selectedAlternative = alternative
		}
	}
	if selectedAlternative == nil {
		return nil, fail(
			ErrContractConflict,
			"catalog.workloads."+workloadID+".alternatives",
			"selected application alternative %q is absent",
			alternativeID,
		)
	}
	catalogRuntime, err := objectField(
		selectedAlternative,
		"catalog.workloads."+workloadID+".alternatives."+alternativeID,
		"runtime",
	)
	if err != nil {
		return nil, err
	}
	compatibility, err := objectListField(
		catalogRuntime,
		"catalog.workloads."+workloadID+".alternatives."+alternativeID+".runtime",
		"compatibility",
	)
	if err != nil {
		return nil, err
	}
	var capabilities map[string]any
	for index, row := range compatibility {
		rowPath := fmt.Sprintf(
			"catalog.workloads.%s.alternatives.%s.runtime.compatibility[%d]",
			workloadID,
			alternativeID,
			index,
		)
		rowAdapterRef, rowErr := stringField(row, rowPath, "adapterRef")
		if rowErr != nil {
			return nil, rowErr
		}
		if rowAdapterRef != adapterRef {
			continue
		}
		if capabilities != nil {
			return nil, fail(
				ErrContractConflict,
				rowPath,
				"delivery adapter %q has duplicate compatibility rows",
				adapterRef,
			)
		}
		rawCapabilities, rowErr := objectField(row, rowPath, "capabilities")
		if rowErr != nil {
			return nil, rowErr
		}
		capabilities, rowErr = cloneObject(rawCapabilities, true)
		if rowErr != nil {
			return nil, rowErr
		}
	}
	if capabilities == nil {
		return nil, fail(
			ErrContractConflict,
			"catalog.workloads."+workloadID+".alternatives."+alternativeID+".runtime.compatibility",
			"selected delivery adapter %q has no compatibility row",
			adapterRef,
		)
	}
	delivery["adapterRef"] = adapterRef
	delivery["capabilities"] = capabilities
	return delivery, nil
}

func buildPlacement(workloads []any) ([]any, error) {
	if len(workloads) == 0 {
		return []any{}, nil
	}
	result := make([]any, 0, len(workloads))
	for _, rawWorkload := range workloads {
		workload, err := asObject(rawWorkload, "workloads")
		if err != nil {
			return nil, err
		}
		id, err := stringField(workload, "workloads", "id")
		if err != nil {
			return nil, err
		}
		siteRefs, err := stringListField(workload, "workloads."+id, "siteRefs", true)
		if err != nil {
			return nil, err
		}
		nodeRefs, err := stringListField(workload, "workloads."+id, "nodeRefs", true)
		if err != nil {
			return nil, err
		}
		result = append(result, map[string]any{
			"workloadRef": id, "siteRefs": stringSliceAny(siteRefs),
			"nodeRefs": stringSliceAny(nodeRefs),
			"reason":   "matched explicit site, node, and role constraints",
		})
	}
	return result, nil
}

func buildIdentity(profile *profileView, spec *specView) (map[string]any, error) {
	domain, err := objectField(spec.network, "spec.network", "domain")
	if err != nil {
		return nil, err
	}
	domainBase, err := stringField(domain, "spec.network.domain", "base")
	if err != nil {
		return nil, err
	}
	explicitSignInOrigin := ""
	if identitySpec, ok := spec.originalSpec["identity"].(map[string]any); ok {
		if raw, ok := identitySpec["signInOrigin"].(string); ok {
			explicitSignInOrigin = strings.TrimSpace(raw)
		}
	}
	if err := ValidateExplicitSignInOrigin(domainBase, explicitSignInOrigin); err != nil {
		return nil, fail(ErrInvalidInput, "spec.identity.signInOrigin", "%v", err)
	}
	origin := identityOrigin(domainBase, explicitSignInOrigin)
	identity := map[string]any{
		"humanAuthoritySiteRef":   spec.authoritySiteRef,
		"possessionBoundSessions": true,
		"lanLocationIsIdentity":   false,
		"origin":                  origin,
	}
	identitySpec, _ := spec.originalSpec["identity"].(map[string]any)
	signIn, err := CompileSignInSite(domainBase, identitySpec)
	if err != nil {
		return nil, err
	}
	if signIn != nil {
		identity["signIn"] = signIn
	}
	if spec.deviceEnrollment != nil {
		device, err := cloneObject(spec.deviceEnrollment, true)
		if err != nil {
			return nil, err
		}
		authority, err := stringField(device, "spec.deviceEnrollment", "authoritySiteRef")
		if err != nil {
			return nil, err
		}
		identity["deviceAuthoritySiteRef"] = authority
		identity["deviceEnrollment"] = device
	}
	var edgeRefs []string
	for _, site := range spec.sites {
		if contains(profile.bridgeEdgeKinds, site.kind) {
			edgeRefs = append(edgeRefs, site.id)
		}
	}
	if edgeRefs = sortStringsUnique(edgeRefs); len(edgeRefs) > 0 {
		identity["edgeVerifierSiteRefs"] = stringSliceAny(edgeRefs)
	}
	return identity, nil
}

// CompileSignInSite compiles the homelab's immutable sign-in site
// (#KeyBoundSignInV1, platform-ko3uj5 slice 2) from spec.identity:
//
//   - signInOwnerKey (written once at init) derives the key-bound site
//     h<hash>.kombifyid.com from the Authority's Owner key. The site depends on
//     the key only: no network.domain.base or service address enters it.
//   - In explicit local-only mode (domain lab.home) the same name is served at
//     home only: Owner CA certificates, LAN DNS and no outbound registration.
//   - signInDomainOverride is the explicit expert choice of an own-domain site;
//     it never names kombify.me or kombifyid.com and is refused in local-only.
//
// A spec with neither (a homelab initialized before key-bound names) compiles
// without signIn. Giving both fails closed.
func CompileSignInSite(domainBase string, identitySpec map[string]any) (map[string]any, error) {
	ownerKey, _ := identitySpec["signInOwnerKey"].(string)
	override, _ := identitySpec["signInDomainOverride"].(string)
	ownerKey = strings.TrimSpace(ownerKey)
	override = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(override), "."))
	if ownerKey == "" && override == "" {
		return nil, nil
	}
	if ownerKey != "" && override != "" {
		return nil, fail(ErrInvalidInput, "spec.identity", "signInOwnerKey and signInDomainOverride are mutually exclusive: a homelab has exactly one sign-in site")
	}
	_, baseSource := ResolveIdentityOrigin(domainBase, "")
	localOnly := baseSource == "local-only"
	if ownerKey != "" {
		site, err := foundation.SignInSiteForEncodedOwnerKey(ownerKey)
		if err != nil {
			return nil, fail(ErrInvalidInput, "spec.identity.signInOwnerKey", "%v", err)
		}
		signIn := map[string]any{
			"source":         "key-bound",
			"ownerPublicKey": ownerKey,
			"site":           site,
			// The key-bound site is itself the Pocket ID host: one level under
			// kombifyid.com, inside its *.kombifyid.com edge certificate.
			"host":                 site,
			"serving":              "public",
			"certificates":         "publicly-trusted",
			"outboundRegistration": true,
		}
		if localOnly {
			signIn["serving"] = "home-only"
			signIn["certificates"] = "homelab-root"
			signIn["outboundRegistration"] = false
		}
		return signIn, nil
	}
	if localOnly {
		return nil, fail(ErrInvalidInput, "spec.identity.signInDomainOverride", "a local-only homelab signs in at its key-bound name served at home; an own-domain sign-in site needs a publicly trusted certificate")
	}
	if !validDNSHostname(override) || !validDNSHostname(foundation.SignInOriginHostPrefix+override) {
		return nil, fail(ErrInvalidInput, "spec.identity.signInDomainOverride", "%q is not a valid DNS name", override)
	}
	if foundation.IsManagedAddressName(override) || foundation.IsManagedSignInName(override) {
		return nil, fail(ErrInvalidInput, "spec.identity.signInDomainOverride", "%q is a kombify-managed name; the expert override names an own domain only", override)
	}
	if identityOriginReservedName(override) {
		return nil, fail(ErrInvalidInput, "spec.identity.signInDomainOverride", "%q is a reserved name and never carries a publicly trusted certificate", override)
	}
	return map[string]any{
		"source":               "expert-override",
		"site":                 override,
		"host":                 foundation.SignInOriginHostPrefix + override,
		"serving":              "public",
		"certificates":         "publicly-trusted",
		"outboundRegistration": false,
	}, nil
}

// DefaultSignInOriginHost is the single place deriving a homelab's sign-in
// host when spec.identity.signInOrigin is not explicitly supplied. Moving the
// sign-in origin to ManagedSignInParentDomain (kombifyid.com) or an
// identity-key hash changes this one function (and #IdentityOriginV1 in
// foundation/architecture_v2.cue).
func DefaultSignInOriginHost(domainBase string) string {
	return "id." + strings.TrimSuffix(strings.TrimSpace(domainBase), ".")
}

// ValidateExplicitSignInOrigin enforces that an explicit sign-in origin matches
// what DefaultSignInOriginHost derives. Until router and certificate renderers
// serve a separate sign-in host, every differing host is refused fail-closed.
func ValidateExplicitSignInOrigin(domainBase, explicitSignInOrigin string) error {
	explicit := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(explicitSignInOrigin), "."))
	if explicit == "" {
		return nil
	}
	if !strings.Contains(explicit, ".") || strings.ContainsAny(explicit, " \t\r\n/:@") {
		return fmt.Errorf("%q is not a valid sign-in origin host (expected a DNS host such as id.example.com)", explicit)
	}
	if _, source := ResolveIdentityOrigin(domainBase, explicit); source == "reserved-name" {
		return fmt.Errorf("%q cannot be the sign-in origin: a reserved name never carries a publicly trusted certificate", explicit)
	}
	normalizedBase := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domainBase), "."))
	if normalizedBase != "" {
		derived := strings.ToLower(DefaultSignInOriginHost(normalizedBase))
		if explicit != derived {
			return fmt.Errorf("sign-in origin %q is not supported for homelab %q in this release; only the derived sign-in origin %q is served", explicit, normalizedBase, derived)
		}
	}
	return nil
}

// ClassifyIdentityOrigin derives the sign-in host, its source (kombify-me,
// own-domain, local-only or reserved-name) and certificate class
// (publicly-trusted or homelab-root) strictly from the resolved sign-in host,
// not from domainBase (#IdentityOriginV1, homelab identity target §5).
func ClassifyIdentityOrigin(domainBase, explicitSignInOrigin string) (host, source, certificates string) {
	host = strings.TrimSuffix(strings.TrimSpace(explicitSignInOrigin), ".")
	if host == "" {
		host = DefaultSignInOriginHost(domainBase)
	}
	lowerHost := strings.ToLower(host)
	managedAddressSuffix := "." + strings.ToLower(ManagedAddressParentDomain)
	managedSignInSuffix := "." + strings.ToLower(ManagedSignInParentDomain)
	switch {
	case lowerHost == "id.lab.home" || lowerHost == "lab.home":
		return host, "local-only", "homelab-root"
	case identityOriginReservedName(lowerHost):
		return host, "reserved-name", "homelab-root"
	case strings.HasSuffix(lowerHost, managedAddressSuffix) || strings.HasSuffix(lowerHost, managedSignInSuffix):
		return host, "kombify-me", "publicly-trusted"
	default:
		return host, "own-domain", "publicly-trusted"
	}
}

// identityOrigin derives the Pocket ID host, and with it the passkey relying
// party (#IdentityOriginV1, homelab identity target §5). An explicit sign-in
// origin input takes precedence over the default derivation so service
// addresses remain decoupled from the homelab's sign-in origin.
func identityOrigin(domainBase, explicitSignInOrigin string) map[string]any {
	host, source, certificates := ClassifyIdentityOrigin(domainBase, explicitSignInOrigin)
	return map[string]any{
		"name":         domainBase,
		"host":         host,
		"source":       source,
		"certificates": certificates,
	}
}

// ResolveIdentityOrigin returns the sign-in host and source for domainBase
// with an optional explicit sign-in origin override.
func ResolveIdentityOrigin(domainBase, explicitSignInOrigin string) (host, source string) {
	host, source, _ = ClassifyIdentityOrigin(domainBase, explicitSignInOrigin)
	return host, source
}

// IdentityOriginOf is the identity origin a homelab name gives: the Pocket ID
// host and its source (kombify-me, own-domain, local-only or reserved-name),
// exactly as the compiler derives it (#IdentityOriginV1). Init uses it to
// decide the origin before any passkey binds to it.
func IdentityOriginOf(domainBase string) (host, source string) {
	return ResolveIdentityOrigin(domainBase, "")
}

// PublicIdentityDomain reports whether a homelab name is one the internet
// knows: an address under kombify.me or an own domain.
func PublicIdentityDomain(domainBase string) bool {
	_, source := IdentityOriginOf(domainBase)
	return source == "kombify-me" || source == "own-domain"
}

// identityOriginReservedName mirrors #IdentityOriginReservedNamePattern.
func identityOriginReservedName(lower string) bool {
	for _, suffix := range []string{"localhost", "local", "internal", "arpa", "test", "invalid", "example", "home", "lan"} {
		if lower == suffix || strings.HasSuffix(lower, "."+suffix) {
			return true
		}
	}
	return false
}

func (c *Compiler) buildData(profile *profileView, spec *specView, resolved *resolution) (map[string]any, error) {
	data := map[string]any{"defaultAuthority": profile.dataAuthority}
	var err error
	if spec.data != nil {
		data, err = cloneObject(spec.data, true)
		if err != nil {
			return nil, err
		}
	}
	bindings, _, err := optionalObjectField(data, "resolvedPlan.data", "bindings")
	if err != nil {
		return nil, err
	}
	if bindings == nil {
		bindings = map[string]any{}
	}
	defaultAuthority, err := stringField(data, "resolvedPlan.data", "defaultAuthority")
	if err != nil {
		return nil, err
	}
	for _, workloadID := range resolved.workloadIDs {
		workload := resolved.workloads[workloadID]
		bindingRef, err := c.workloadDataBindingRef(workload)
		if err != nil {
			return nil, err
		}
		if bindingRef == "" {
			continue
		}
		if existing, exists := bindings[bindingRef]; exists {
			if err := requireCloudSitesBoundByData(spec, workload, bindingRef, existing); err != nil {
				return nil, err
			}
			continue
		}
		if defaultAuthority == "per-workload" {
			return nil, fail(ErrInvalidInput, "spec.data.bindings."+bindingRef, "data-bearing workload %q requires an explicit binding", workloadID)
		}
		var authoritySites []string
		for _, site := range spec.sites {
			if site.kind == defaultAuthority && contains(workload.siteRefs, site.id) {
				authoritySites = append(authoritySites, site.id)
			}
		}
		if len(authoritySites) != 1 {
			return nil, fail(ErrInvalidInput, "spec.data.bindings."+bindingRef, "data-bearing workload %q needs one explicit primary site; default authority %q matched %d workload sites", workloadID, defaultAuthority, len(authoritySites))
		}
		classes, err := stringListField(workload.contract, "catalog.workloads."+workloadID, "dataClasses", true)
		if err != nil {
			return nil, err
		}
		binding := map[string]any{
			"classes": stringSliceAny(classes), "primarySiteRef": authoritySites[0],
			"replicaSiteRefs": []any{}, "cloudCopyAllowed": false,
		}
		if err := requireCloudSitesBoundByData(spec, workload, bindingRef, binding); err != nil {
			return nil, err
		}
		bindings[bindingRef] = binding
	}
	for _, workloadID := range resolved.workloadIDs {
		workload := resolved.workloads[workloadID]
		if err := requireNoSecretOnCloudMember(workloadID, workload.moduleID, workload.siteRefs, spec, c.catalog); err != nil {
			return nil, err
		}
	}
	data["bindings"] = bindings
	return data, nil
}

// requireCloudSitesBoundByData refuses a data-bearing workload whose resolved
// placement reaches a cloud site that its data binding does not name as the
// primary or a replica site. Only a named site is subject to the binding's
// cloud-copy policy (the person's consent), so an unnamed cloud site would hold
// the data without it, whoever wrote the placement.
func requireCloudSitesBoundByData(spec *specView, workload *resolvedWorkloadSelection, bindingRef string, rawBinding any) error {
	path := "spec.data.bindings." + bindingRef
	binding, err := asObject(rawBinding, path)
	if err != nil {
		return err
	}
	primary, err := stringField(binding, path, "primarySiteRef")
	if err != nil {
		return err
	}
	replicas, err := stringListField(binding, path, "replicaSiteRefs", false)
	if err != nil {
		return err
	}
	for _, site := range spec.sites {
		if site.kind != "cloud" || !contains(workload.siteRefs, site.id) || site.id == primary || contains(replicas, site.id) {
			continue
		}
		return fail(ErrProfileMismatch, path, "data-bearing workload %q is placed on cloud site %q, which its data binding does not name; a cloud placement requires the binding's cloud-copy consent", workload.id, site.id)
	}
	return nil
}

func (c *Compiler) workloadDataBindingRef(workload *resolvedWorkloadSelection) (string, error) {
	// External instances retain data under their authenticated runtime owner.
	// They must never acquire a local StackKits volume or proxy-origin binding.
	module := c.catalog.modules[workload.moduleID]
	runtime, err := objectField(module, "catalog.modules."+workload.moduleID, "runtime")
	if err != nil {
		return "", err
	}
	if runtime["kind"] == "external" {
		settings, err := objectField(runtime, "catalog.modules."+workload.moduleID+".runtime", "settings")
		if err != nil {
			return "", err
		}
		if settings["dataCustody"] != "external-instance-owner" {
			return "", fail(ErrContractConflict, "catalog.modules."+workload.moduleID, "external application requires explicit instance data custody")
		}
		return "", nil
	}
	dataClasses, err := stringListField(workload.contract, "catalog.workloads."+workload.id, "dataClasses", true)
	if err != nil {
		return "", err
	}
	if len(dataClasses) == 0 {
		return "", nil
	}
	infrastructure, exists, err := optionalObjectField(workload.alternative, "catalog.workloads."+workload.id+".alternative", "infrastructure")
	if err != nil {
		return "", err
	}
	if exists {
		dataBinding, err := objectField(infrastructure, "catalog.workloads."+workload.id+".alternative.infrastructure", "dataBinding")
		if err != nil {
			return "", err
		}
		return stringField(dataBinding, "catalog.workloads."+workload.id+".alternative.infrastructure.dataBinding", "bindingRef")
	}
	return c.legacyWorkloadDataBindingRef(workload)
}

func (c *Compiler) legacyWorkloadDataBindingRef(workload *resolvedWorkloadSelection) (string, error) {
	route, err := objectField(workload.alternative, "catalog.workloads."+workload.id+".alternative", "route")
	if err != nil {
		return "", err
	}
	serviceRef, err := stringField(route, "catalog.workloads."+workload.id+".alternative.route", "serviceRef")
	if err != nil {
		return "", err
	}
	healthRef, err := stringField(route, "catalog.workloads."+workload.id+".alternative.route", "healthRef")
	if err != nil {
		return "", err
	}
	module := c.catalog.modules[workload.moduleID]
	units, err := objectListField(module, "catalog.modules."+workload.moduleID, "renderUnits")
	if err != nil {
		return "", err
	}
	for _, unit := range units {
		endpoints, err := objectListOptional(unit, "serviceEndpoints")
		if err != nil {
			return "", err
		}
		for _, endpoint := range endpoints {
			candidateService, err := stringField(endpoint, "catalog.modules."+workload.moduleID+".serviceEndpoints", "serviceRef")
			if err != nil {
				return "", err
			}
			candidateHealth, err := stringField(endpoint, "catalog.modules."+workload.moduleID+".serviceEndpoints", "healthRef")
			if err != nil {
				return "", err
			}
			if candidateService != serviceRef || candidateHealth != healthRef {
				continue
			}
			endpointData, exists, err := optionalObjectField(endpoint, "catalog.modules."+workload.moduleID+".serviceEndpoints", "data")
			if err != nil || !exists {
				return "", err
			}
			return stringField(endpointData, "catalog.modules."+workload.moduleID+".serviceEndpoints.data", "bindingRef")
		}
	}
	return "", fail(ErrContractConflict, "catalog.workloads."+workload.id+".alternative.route", "selected route has no exact module service endpoint")
}

func cloneSites(sites []siteView) ([]any, error) {
	result := make([]any, 0, len(sites))
	for _, site := range sites {
		clone, err := cloneObject(site.object, true)
		if err != nil {
			return nil, err
		}
		result = append(result, clone)
	}
	return result, nil
}

func cloneNodes(nodes []nodeView) ([]any, error) {
	result := make([]any, 0, len(nodes))
	for _, node := range nodes {
		clone, err := cloneObject(node.object, true)
		if err != nil {
			return nil, err
		}
		clone["enabled"] = node.enabled
		if roles, ok := clone["roles"].([]any); ok {
			var strings []string
			for _, role := range roles {
				strings = append(strings, fmt.Sprint(role))
			}
			clone["roles"] = stringSliceAny(sortStringsUnique(strings))
		}
		result = append(result, clone)
	}
	return result, nil
}

func stringSliceAny(values []string) []any {
	result := make([]any, len(values))
	for i := range values {
		result[i] = values[i]
	}
	return result
}
