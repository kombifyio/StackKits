package architecturev2

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
)

const (
	// V2Alpha2MigrationStatusMigrated reports that a stackkit/v2alpha1
	// StackSpec was converted to canonical stackkit/v2alpha2 and verified
	// against the embedded Authority for validation and plan equivalence.
	V2Alpha2MigrationStatusMigrated = "migrated"
	// V2Alpha2MigrationStatusAlreadyCurrent reports that the input StackSpec
	// is already a valid stackkit/v2alpha2 document and needs no conversion.
	V2Alpha2MigrationStatusAlreadyCurrent = "already-current"

	sharedWorkloadRuntimeContractProvider = "stackkits-workload-runtime-contract"
)

var sha256RefSuffixPattern = regexp.MustCompile(`:sha256:[a-f0-9]{64}$`)

// MigrateToV2Alpha2Input is the explicit input for one v2alpha1 -> v2alpha2
// StackSpec conversion. Inventory is optional: when omitted, a deterministic
// documentation-range inventory is synthesized from the spec's declared nodes
// solely for plan-equivalence verification.
type MigrateToV2Alpha2Input struct {
	StackSpec []byte
	Inventory []byte
}

// V2Alpha2MigrationResult is the fail-closed, verified output of migrating a
// stored stackkit/v2alpha1 StackSpec to canonical stackkit/v2alpha2.
type V2Alpha2MigrationResult struct {
	Status                     string
	KitProfile                 stackspecmigration.KitProfile
	SourceAPIVersion           string
	TargetAPIVersion           string
	PreviousComputeTier        string
	PlatformManagementChanged  bool
	PreviousPlatformManagement string
	PlatformManagement         string
	MaterializedWorkloads      []string
	SubstitutedWorkloads       map[string]string
	MaterializedModuleProfiles map[string]string
	CanonicalStackSpec         []byte
	CanonicalStackSpecSHA256   string
	SourcePlanHash             string
	MigratedPlanHash           string
	// ReissuedInventory holds the canonical JSON Inventory with successor
	// Home backup target and federation link bindings when the supplied
	// Inventory carried issued bindings bound to the v2alpha1 specHash.
	ReissuedInventory        []byte
	ReissuedExternalBindings []resolvedplan.ReissuedExternalBinding
}

// MigrateToV2Alpha2 deterministically converts any valid stackkit/v2alpha1
// StackSpec to canonical stackkit/v2alpha2, preserving every workload,
// capability, route, site, node, access policy, data profile, bridge,
// availability policy, custom domain, own provider, and custom setting.
//
// Fail-closed guarantees:
//   - Refuses v1, unknown apiVersion, corrupt shapes, unknown fields, and
//     plaintext secrets.
//   - Already-current stackkit/v2alpha2 specs are validated and returned
//     idempotently without mutation.
//   - Rewrites install.platform.management to standalone only when the source
//     used selected-provider (or omitted management) with an absent or
//     stackkits-workload-runtime-contract providerRef; refuses management:
//     native or an explicit own platform providerRef that conflicts with a
//     standalone-only core module.
//   - When the Inventory carries issued Home backup target or federation link
//     bindings, re-issues them for the migrated v2alpha2 specHash through
//     resolvedplan.ReissueInventoryExternalBindings and verifies the migrated
//     spec resolves cleanly against the re-issued Inventory.
//   - Before returning a migrated spec, verifies it passes CUE validation
//     under stackkit/v2alpha2 AND resolves to the exact equivalent normalized
//     workloads, capabilities, providers, modules, routes, sites, nodes,
//     access policies, data bindings, bridge/availability contracts, and
//     executionReadiness.
func (s *Service) MigrateToV2Alpha2(input MigrateToV2Alpha2Input) (V2Alpha2MigrationResult, error) {
	if s == nil || s.authority == nil || s.compiler == nil || s.validator == nil {
		return V2Alpha2MigrationResult{}, resolveError(ErrResolveFailed, "service is not initialized", nil)
	}
	document, err := stackspecmigration.Read(input.StackSpec)
	if err != nil {
		return V2Alpha2MigrationResult{}, resolveError(ErrInvalidStackSpec, err.Error(), err)
	}
	if document.Version == stackspecmigration.SourceVersionV1 {
		return V2Alpha2MigrationResult{}, resolveError(
			ErrMigrationRequired,
			"--to-v2alpha2 migrates a stackkit/v2alpha1 StackSpec only; migrate a v1 StackSpec with `stackkit migrate --complete-with` first",
			nil,
		)
	}
	if !document.Version.IsV2() || document.V2 == nil {
		return V2Alpha2MigrationResult{}, resolveError(ErrInvalidStackSpec, "StackSpec reader returned no canonical v2 identity", nil)
	}

	// Already stackkit/v2alpha2: validate cleanly and return idempotently.
	if document.Version == stackspecmigration.SourceVersionV2Alpha2 {
		validation, err := s.ValidateStackSpec(input.StackSpec)
		if err != nil {
			return V2Alpha2MigrationResult{}, err
		}
		var canonical map[string]any
		if err := json.Unmarshal(validation.CanonicalStackSpec, &canonical); err != nil {
			return V2Alpha2MigrationResult{}, resolveError(ErrResolveFailed, "decode canonical StackSpec: "+err.Error(), err)
		}
		management := ""
		if install, ok := canonical["install"].(map[string]any); ok {
			if platform, ok := install["platform"].(map[string]any); ok {
				management, _ = platform["management"].(string)
			}
		}
		return V2Alpha2MigrationResult{
			Status:                     V2Alpha2MigrationStatusAlreadyCurrent,
			KitProfile:                 validation.KitProfile,
			SourceAPIVersion:           stackspecmigration.APIVersionV2Alpha2,
			TargetAPIVersion:           stackspecmigration.APIVersionV2Alpha2,
			PlatformManagement:         management,
			MaterializedWorkloads:      []string{},
			SubstitutedWorkloads:       map[string]string{},
			MaterializedModuleProfiles: map[string]string{},
			CanonicalStackSpec:         validation.CanonicalStackSpec,
			CanonicalStackSpecSHA256:   validation.SpecHash,
		}, nil
	}

	// Validate the v2alpha1 source first so unknown fields, missing required
	// fields (such as install.bootstrapLevel), or plaintext secrets fail
	// closed with a direct authority diagnostic.
	if _, err := s.ValidateStackSpec(input.StackSpec); err != nil {
		return V2Alpha2MigrationResult{}, err
	}

	rawSpec, err := decodeYAMLObject(document.Raw, "StackSpec")
	if err != nil {
		return V2Alpha2MigrationResult{}, resolveError(ErrInvalidStackSpec, err.Error(), err)
	}

	verifyInventory, err := buildMigrationVerificationInventory(rawSpec, input.Inventory)
	if err != nil {
		return V2Alpha2MigrationResult{}, err
	}

	sourceResolved, err := s.Resolve(ResolveInput{
		StackSpec: input.StackSpec,
		Inventory: verifyInventory,
	})
	if err != nil {
		return V2Alpha2MigrationResult{}, fmt.Errorf("resolve source stackkit/v2alpha1 StackSpec: %w", err)
	}

	candidate, summary, err := convertV2Alpha1SpecFromPlan(rawSpec, sourceResolved.Plan)
	if err != nil {
		return V2Alpha2MigrationResult{}, resolveError(ErrInvalidStackSpec, err.Error(), err)
	}

	candidateBytes, err := json.Marshal(candidate)
	if err != nil {
		return V2Alpha2MigrationResult{}, resolveError(ErrResolveFailed, "encode migrated StackSpec: "+err.Error(), err)
	}

	validation, err := s.ValidateStackSpec(candidateBytes)
	if err != nil {
		return V2Alpha2MigrationResult{}, fmt.Errorf("migrated stackkit/v2alpha2 StackSpec failed CUE validation: %w", err)
	}

	migratedInventory := verifyInventory
	var reissuedInventory []byte
	var reissuedBindings []resolvedplan.ReissuedExternalBinding
	if hasExternalInventoryBindings, invDoc, checkErr := inspectInventoryExternalBindings(verifyInventory); checkErr != nil {
		return V2Alpha2MigrationResult{}, resolveError(ErrInvalidInventory, checkErr.Error(), checkErr)
	} else if hasExternalInventoryBindings {
		reissuedInventory, reissuedBindings, err = s.reissueMigrationInventoryExternalBindings(validation.CanonicalStackSpec, invDoc)
		if err != nil {
			return V2Alpha2MigrationResult{}, resolveError(ErrResolveFailed, "re-issue Inventory external bindings for migrated stackkit/v2alpha2 spec: "+err.Error(), err)
		}
		if len(reissuedBindings) > 0 {
			migratedInventory = reissuedInventory
			summary.reissuedExternalBindings = true
		} else {
			reissuedInventory = nil
		}
	}

	migratedResolved, err := s.Resolve(ResolveInput{
		StackSpec: validation.CanonicalStackSpec,
		Inventory: migratedInventory,
	})
	if err != nil {
		return V2Alpha2MigrationResult{}, fmt.Errorf("migrated stackkit/v2alpha2 StackSpec failed resolution: %w", err)
	}

	if err := verifyMigratedPlanEquivalence(sourceResolved.CanonicalPlan, migratedResolved.CanonicalPlan, summary); err != nil {
		return V2Alpha2MigrationResult{}, resolveError(ErrResolveFailed, err.Error(), err)
	}

	return V2Alpha2MigrationResult{
		Status:                     V2Alpha2MigrationStatusMigrated,
		KitProfile:                 validation.KitProfile,
		SourceAPIVersion:           stackspecmigration.APIVersionV2Alpha1,
		TargetAPIVersion:           stackspecmigration.APIVersionV2Alpha2,
		PreviousComputeTier:        summary.previousComputeTier,
		PlatformManagementChanged:  summary.platformManagementChanged,
		PreviousPlatformManagement: summary.previousPlatformManagement,
		PlatformManagement:         summary.platformManagement,
		MaterializedWorkloads:      summary.materializedWorkloads,
		SubstitutedWorkloads:       summary.substitutedWorkloads,
		MaterializedModuleProfiles: summary.materializedModuleProfiles,
		CanonicalStackSpec:         validation.CanonicalStackSpec,
		CanonicalStackSpecSHA256:   validation.SpecHash,
		SourcePlanHash:             sourceResolved.PlanHash,
		MigratedPlanHash:           migratedResolved.PlanHash,
		ReissuedInventory:          reissuedInventory,
		ReissuedExternalBindings:   reissuedBindings,
	}, nil
}

type v2Alpha2ConversionSummary struct {
	previousComputeTier        string
	platformManagementChanged  bool
	previousPlatformManagement string
	platformManagement         string
	droppedSharedRuntimeRef    bool
	reissuedExternalBindings   bool
	materializedWorkloads      []string
	substitutedWorkloads       map[string]string
	materializedModuleProfiles map[string]string
}

func inspectInventoryExternalBindings(rawInventory []byte) (bool, map[string]any, error) {
	invDoc, err := decodeYAMLObject(rawInventory, "Inventory")
	if err != nil {
		return false, nil, err
	}
	if homeBindings, ok := invDoc["externalHomeBackupTargetBindings"].(map[string]any); ok && len(homeBindings) > 0 {
		return true, invDoc, nil
	}
	if fedBindings, ok := invDoc["externalFederationLinkBindings"].(map[string]any); ok && len(fedBindings) > 0 {
		return true, invDoc, nil
	}
	return false, invDoc, nil
}

func (s *Service) reissueMigrationInventoryExternalBindings(migratedSpec []byte, invDoc map[string]any) ([]byte, []resolvedplan.ReissuedExternalBinding, error) {
	unboundDoc := cloneMigrationValue(invDoc).(map[string]any)
	delete(unboundDoc, "externalHomeBackupTargetBindings")
	delete(unboundDoc, "externalFederationLinkBindings")
	unboundBytes, err := resolvedplan.CanonicalJSON(unboundDoc)
	if err != nil {
		return nil, nil, fmt.Errorf("encode unbound verification Inventory: %w", err)
	}
	unboundResolved, err := s.Resolve(ResolveInput{
		StackSpec: migratedSpec,
		Inventory: unboundBytes,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("resolve migrated spec requirements for external binding re-issue: %w", err)
	}
	var reqs struct {
		Home       map[string]any `json:"homeBackupTargetRequirements"`
		Federation map[string]any `json:"federationLinkRequirements"`
	}
	if err := json.Unmarshal(unboundResolved.CanonicalPlan, &reqs); err != nil {
		return nil, nil, fmt.Errorf("decode migrated plan external binding requirements: %w", err)
	}
	updated, reissued, err := resolvedplan.ReissueInventoryExternalBindings(resolvedplan.InventoryFacts(invDoc), reqs.Home, reqs.Federation)
	if err != nil {
		return nil, nil, err
	}
	encoded, err := resolvedplan.CanonicalJSON(updated)
	if err != nil {
		return nil, nil, fmt.Errorf("encode re-issued Inventory: %w", err)
	}
	return encoded, reissued, nil
}

func convertV2Alpha1SpecFromPlan(rawSpec map[string]any, sourcePlan resolvedplan.ResolvedPlan) (map[string]any, v2Alpha2ConversionSummary, error) {
	spec := cloneMigrationValue(rawSpec).(map[string]any)
	install, ok := spec["install"].(map[string]any)
	if !ok || install == nil {
		return nil, v2Alpha2ConversionSummary{}, fmt.Errorf("StackSpec has no install section")
	}

	previousTier := "standard"
	if rawTier, exists := install["computeTier"]; exists {
		tierStr, ok := rawTier.(string)
		if !ok || strings.TrimSpace(tierStr) == "" {
			return nil, v2Alpha2ConversionSummary{}, fmt.Errorf("install.computeTier must be a non-empty string")
		}
		previousTier = strings.TrimSpace(tierStr)
	}

	summary := v2Alpha2ConversionSummary{
		previousComputeTier:        previousTier,
		materializedWorkloads:      []string{},
		substitutedWorkloads:       map[string]string{},
		materializedModuleProfiles: map[string]string{},
	}

	spec["apiVersion"] = stackspecmigration.APIVersionV2Alpha2
	delete(install, "computeTier")

	// Materialize explicit workload alternatives while preserving every existing
	// workload's placement (sites, nodes, requiresRoles), settings, secretRefs,
	// runtime adapter selection, and bootstrapLevel verbatim.
	workloads, err := ensureMigrationObject(spec, "workloads")
	if err != nil {
		return nil, v2Alpha2ConversionSummary{}, err
	}
	rawPlanWorkloads, _ := sourcePlan["workloads"].([]any)
	type resolvedWorkloadEntry struct {
		id            string
		alternativeID string
		siteRefs      []string
		nodeRefs      []string
	}
	planWorkloads := make([]resolvedWorkloadEntry, 0, len(rawPlanWorkloads))
	for _, raw := range rawPlanWorkloads {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := entry["id"].(string)
		altObj, _ := entry["alternative"].(map[string]any)
		altID, _ := altObj["id"].(string)
		if id == "" || altID == "" {
			return nil, v2Alpha2ConversionSummary{}, fmt.Errorf("resolved plan names no alternative for workload %q", id)
		}
		planWorkloads = append(planWorkloads, resolvedWorkloadEntry{
			id:            id,
			alternativeID: altID,
			siteRefs:      extractStringSlice(entry["siteRefs"]),
			nodeRefs:      extractStringSlice(entry["nodeRefs"]),
		})
	}
	sort.Slice(planWorkloads, func(i, j int) bool { return planWorkloads[i].id < planWorkloads[j].id })

	for _, resolvedWorkload := range planWorkloads {
		existingRaw, exists := workloads[resolvedWorkload.id]
		if exists {
			existing, ok := existingRaw.(map[string]any)
			if !ok {
				return nil, v2Alpha2ConversionSummary{}, fmt.Errorf("spec.workloads.%s must be an object", resolvedWorkload.id)
			}
			prevAlt, _ := existing["alternative"].(string)
			if prevAlt != "" && prevAlt != resolvedWorkload.alternativeID {
				summary.substitutedWorkloads[resolvedWorkload.id] = resolvedWorkload.alternativeID
			}
			existing["alternative"] = resolvedWorkload.alternativeID
			continue
		}
		// Kit-mandated workload (e.g., basement-core or cloud-core) was
		// implicit in v2alpha1; materialize it explicitly with its resolved
		// site scope and empty nodeRefs so future nodes on the same site
		// remain eligible, matching canonical v2alpha2 authoring.
		siteRefsAny := make([]any, len(resolvedWorkload.siteRefs))
		for i, site := range resolvedWorkload.siteRefs {
			siteRefsAny[i] = site
		}
		workloads[resolvedWorkload.id] = map[string]any{
			"alternative": resolvedWorkload.alternativeID,
			"placement": map[string]any{
				"siteRefs":      siteRefsAny,
				"nodeRefs":      []any{},
				"requiresRoles": []any{},
			},
		}
		summary.materializedWorkloads = append(summary.materializedWorkloads, resolvedWorkload.id)
	}

	// Materialize explicit per-module computeProfile (and any storageProfile /
	// acceleratorProfile) from the resolved plan, preserving all existing
	// module intent fields (enabled, settings, secretRefs, runtimeProfile).
	modules, err := ensureMigrationObject(spec, "modules")
	if err != nil {
		return nil, v2Alpha2ConversionSummary{}, err
	}
	rawPlanModules, _ := sourcePlan["modules"].([]any)
	type resolvedModuleEntry struct {
		id                 string
		computeProfile     string
		storageProfile     string
		acceleratorProfile string
		platformManagement string
	}
	planModules := make([]resolvedModuleEntry, 0, len(rawPlanModules))
	for _, raw := range rawPlanModules {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := entry["id"].(string)
		if id == "" {
			continue
		}
		cp, _ := entry["computeProfile"].(string)
		sp, _ := entry["storageProfile"].(string)
		ap, _ := entry["acceleratorProfile"].(string)
		pm := ""
		if binding, ok := entry["computeProfileBinding"].(map[string]any); ok {
			pm, _ = binding["platformManagement"].(string)
		}
		planModules = append(planModules, resolvedModuleEntry{
			id:                 id,
			computeProfile:     cp,
			storageProfile:     sp,
			acceleratorProfile: ap,
			platformManagement: pm,
		})
	}
	sort.Slice(planModules, func(i, j int) bool { return planModules[i].id < planModules[j].id })

	requiredManagement := ""
	requiredManagementBy := ""
	for _, resolvedModule := range planModules {
		if resolvedModule.computeProfile != "" {
			moduleIntent, err := ensureMigrationObject(modules, resolvedModule.id)
			if err != nil {
				return nil, v2Alpha2ConversionSummary{}, fmt.Errorf("spec.modules.%s: %w", resolvedModule.id, err)
			}
			if existingCP, ok := moduleIntent["computeProfile"].(string); ok && existingCP != "" && existingCP != resolvedModule.computeProfile {
				return nil, v2Alpha2ConversionSummary{}, fmt.Errorf(
					"spec.modules.%s.computeProfile %q conflicts with resolved profile %q",
					resolvedModule.id, existingCP, resolvedModule.computeProfile,
				)
			}
			moduleIntent["computeProfile"] = resolvedModule.computeProfile
			summary.materializedModuleProfiles[resolvedModule.id] = resolvedModule.computeProfile
		}
		if resolvedModule.storageProfile != "" {
			moduleIntent, err := ensureMigrationObject(modules, resolvedModule.id)
			if err != nil {
				return nil, v2Alpha2ConversionSummary{}, fmt.Errorf("spec.modules.%s: %w", resolvedModule.id, err)
			}
			if existingSP, ok := moduleIntent["storageProfile"].(string); ok && existingSP != "" && existingSP != resolvedModule.storageProfile {
				return nil, v2Alpha2ConversionSummary{}, fmt.Errorf(
					"spec.modules.%s.storageProfile %q conflicts with resolved profile %q",
					resolvedModule.id, existingSP, resolvedModule.storageProfile,
				)
			}
			moduleIntent["storageProfile"] = resolvedModule.storageProfile
		}
		if resolvedModule.acceleratorProfile != "" {
			moduleIntent, err := ensureMigrationObject(modules, resolvedModule.id)
			if err != nil {
				return nil, v2Alpha2ConversionSummary{}, fmt.Errorf("spec.modules.%s: %w", resolvedModule.id, err)
			}
			if existingAP, ok := moduleIntent["acceleratorProfile"].(string); ok && existingAP != "" && existingAP != resolvedModule.acceleratorProfile {
				return nil, v2Alpha2ConversionSummary{}, fmt.Errorf(
					"spec.modules.%s.acceleratorProfile %q conflicts with resolved profile %q",
					resolvedModule.id, existingAP, resolvedModule.acceleratorProfile,
				)
			}
			moduleIntent["acceleratorProfile"] = resolvedModule.acceleratorProfile
		}
		if resolvedModule.platformManagement != "" {
			if requiredManagement != "" && requiredManagement != resolvedModule.platformManagement {
				return nil, v2Alpha2ConversionSummary{}, fmt.Errorf(
					"selected modules require conflicting platform management: %q (%s) vs %q (%s)",
					requiredManagement, requiredManagementBy, resolvedModule.platformManagement, resolvedModule.id,
				)
			}
			requiredManagement = resolvedModule.platformManagement
			requiredManagementBy = resolvedModule.id
		}
	}

	// Reconcile install.platform.management strictly fail-closed:
	// Under v2alpha1, management defaulted to "selected-provider" with an
	// absent or "stackkits-workload-runtime-contract" providerRef, while core
	// modules (basement-core-lite, cloud-core-standalone, marketplace-coolify)
	// always ran standalone. Rewriting to "standalone" is admitted ONLY for
	// that exact legacy default transition; "native" or an explicit non-default
	// platform providerRef under "selected-provider" fails closed.
	platform, err := ensureMigrationObject(install, "platform")
	if err != nil {
		return nil, v2Alpha2ConversionSummary{}, fmt.Errorf("spec.install.platform: %w", err)
	}
	prevManagement := strings.TrimSpace(stringFromAnyMap(platform["management"]))
	if prevManagement == "" {
		prevManagement = "selected-provider"
	}
	summary.previousPlatformManagement = prevManagement
	summary.platformManagement = prevManagement
	if requiredManagement != "" && prevManagement != requiredManagement {
		providerRef := strings.TrimSpace(stringFromAnyMap(platform["providerRef"]))
		if requiredManagement != "standalone" || prevManagement != "selected-provider" {
			return nil, v2Alpha2ConversionSummary{}, fmt.Errorf(
				"selected module %q requires install.platform.management %q, which conflicts with stored management %q",
				requiredManagementBy, requiredManagement, prevManagement,
			)
		}
		if providerRef != "" && providerRef != sharedWorkloadRuntimeContractProvider {
			return nil, v2Alpha2ConversionSummary{}, fmt.Errorf(
				"install.platform.management %q with explicit providerRef %q conflicts with module %q requiring standalone management",
				prevManagement, providerRef, requiredManagementBy,
			)
		}
		platform["management"] = "standalone"
		delete(platform, "providerRef")
		summary.platformManagementChanged = true
		summary.platformManagement = "standalone"
		summary.droppedSharedRuntimeRef = true
	}

	return spec, summary, nil
}

// buildMigrationVerificationInventory returns the operator-supplied inventory
// when present, or synthesizes a deterministic documentation-range inventory
// for every declared node so standalone migration can verify plan equivalence
// without requiring a live host probe.
func buildMigrationVerificationInventory(rawSpec map[string]any, supplied []byte) ([]byte, error) {
	if len(bytes.TrimSpace(supplied)) > 0 {
		return supplied, nil
	}
	siteKinds := map[string]string{}
	if rawSites, ok := rawSpec["sites"].([]any); ok {
		for _, raw := range rawSites {
			site, _ := raw.(map[string]any)
			id, _ := site["id"].(string)
			kind, _ := site["kind"].(string)
			if id != "" {
				siteKinds[id] = kind
			}
		}
	}
	rawNodes, _ := rawSpec["nodes"].([]any)
	nodes := map[string]any{}
	homeIdx := 0
	cloudIdx := 0
	for _, raw := range rawNodes {
		node, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := node["id"].(string)
		if id == "" {
			continue
		}
		siteRef, _ := node["siteRef"].(string)
		siteKind := siteKinds[siteRef]
		var siteAddress string
		if siteKind == "cloud" {
			siteAddress = fmt.Sprintf("198.51.100.%d", 10+cloudIdx%200)
			cloudIdx++
		} else {
			siteAddress = fmt.Sprintf("192.0.2.%d", 10+homeIdx%200)
			homeIdx++
		}
		facts := map[string]any{
			"siteAddress": siteAddress,
		}
		if siteKind != "" {
			facts["observedSiteKind"] = siteKind
		}
		if hw, ok := node["hardware"].(map[string]any); ok {
			if arch, ok := hw["arch"].(string); ok && strings.TrimSpace(arch) != "" {
				facts["arch"] = strings.TrimSpace(arch)
			}
		}
		nodes[id] = facts
	}
	inventory := map[string]any{
		"schemaVersion": "stackkit.inventory/v1",
		"nodes":         nodes,
	}
	encoded, err := json.Marshal(inventory)
	if err != nil {
		return nil, resolveError(ErrResolveFailed, "encode verification inventory: "+err.Error(), err)
	}
	return encoded, nil
}

// verifyMigratedPlanEquivalence compares the canonical resolved plans of the
// source v2alpha1 spec and the migrated v2alpha2 spec. Only the exact
// documented contract-upgrade lineage fields may differ; every operational
// contract (workloads, capabilities, providers, modules, routes, sites, nodes,
// access, data, bridge, availability, system, storage, network, generation,
// and executionReadiness) must be losslessly identical.
func verifyMigratedPlanEquivalence(sourceCanonicalPlan, migratedCanonicalPlan []byte, summary v2Alpha2ConversionSummary) error {
	var sourcePlan, migratedPlan map[string]any
	if err := json.Unmarshal(sourceCanonicalPlan, &sourcePlan); err != nil {
		return fmt.Errorf("decode source canonical resolved plan: %w", err)
	}
	if err := json.Unmarshal(migratedCanonicalPlan, &migratedPlan); err != nil {
		return fmt.Errorf("decode migrated canonical resolved plan: %w", err)
	}
	if err := checkNoNewlyBlockedModuleAdmission(sourcePlan, migratedPlan); err != nil {
		return err
	}
	before := normalizePlanForMigrationEquivalence(sourcePlan, true, summary)
	after := normalizePlanForMigrationEquivalence(migratedPlan, false, summary)

	allSections := map[string]struct{}{}
	for section := range before {
		allSections[section] = struct{}{}
	}
	for section := range after {
		allSections[section] = struct{}{}
	}
	sections := make([]string, 0, len(allSections))
	for section := range allSections {
		sections = append(sections, section)
	}
	sort.Strings(sections)

	for _, section := range sections {
		left, inBefore := before[section]
		right, inAfter := after[section]
		if !inBefore || !inAfter {
			return fmt.Errorf("migrated stackkit/v2alpha2 plan changed presence of section %q (before=%t, after=%t); refusing lossy migration", section, inBefore, inAfter)
		}
		if !reflect.DeepEqual(left, right) {
			detail := firstMigrationPlanDiff(section, left, right)
			return fmt.Errorf("migrated stackkit/v2alpha2 plan differs in section %q (%s); refusing lossy migration", section, detail)
		}
	}
	return nil
}

func firstMigrationPlanDiff(path string, left, right any) string {
	switch l := left.(type) {
	case map[string]any:
		r, ok := right.(map[string]any)
		if !ok {
			return fmt.Sprintf("%s: type %T != %T", path, left, right)
		}
		keys := map[string]struct{}{}
		for k := range l {
			keys[k] = struct{}{}
		}
		for k := range r {
			keys[k] = struct{}{}
		}
		sorted := make([]string, 0, len(keys))
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		for _, k := range sorted {
			lv, lok := l[k]
			rv, rok := r[k]
			if !lok || !rok {
				return fmt.Sprintf("%s.%s: before=%t after=%t", path, k, lok, rok)
			}
			if !reflect.DeepEqual(lv, rv) {
				return firstMigrationPlanDiff(path+"."+k, lv, rv)
			}
		}
	case []any:
		r, ok := right.([]any)
		if !ok {
			return fmt.Sprintf("%s: type %T != %T", path, left, right)
		}
		if len(l) != len(r) {
			return fmt.Sprintf("%s: len %d != %d", path, len(l), len(r))
		}
		for i := range l {
			if !reflect.DeepEqual(l[i], r[i]) {
				return firstMigrationPlanDiff(fmt.Sprintf("%s[%d]", path, i), l[i], r[i])
			}
		}
	}
	return fmt.Sprintf("%s: before=%v after=%v", path, left, right)
}

// checkNoNewlyBlockedModuleAdmission ensures v2alpha2's aggregate module
// resource admission never silently introduces a blocked module that was not
// blocked under v2alpha1.
func checkNoNewlyBlockedModuleAdmission(sourcePlan, migratedPlan resolvedplan.ResolvedPlan) error {
	sourceStatus := moduleAdmissionStatuses(sourcePlan)
	migratedStatus := moduleAdmissionStatuses(migratedPlan)
	ids := make([]string, 0, len(migratedStatus))
	for id := range migratedStatus {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if migratedStatus[id] == "blocked" && sourceStatus[id] != "blocked" {
			return fmt.Errorf("migrated stackkit/v2alpha2 module %q became blocked under resource admission (was %q)", id, sourceStatus[id])
		}
	}
	return nil
}

func moduleAdmissionStatuses(plan resolvedplan.ResolvedPlan) map[string]string {
	statuses := map[string]string{}
	rawModules, _ := plan["modules"].([]any)
	for _, raw := range rawModules {
		module, _ := raw.(map[string]any)
		id, _ := module["id"].(string)
		if id == "" {
			continue
		}
		if admission, ok := module["runtimeAdmission"].(map[string]any); ok {
			if status, ok := admission["status"].(string); ok {
				statuses[id] = status
			}
		}
	}
	return statuses
}

func normalizePlanForMigrationEquivalence(plan resolvedplan.ResolvedPlan, isSource bool, summary v2Alpha2ConversionSummary) map[string]any {
	facts := cloneMigrationValue(map[string]any(plan)).(map[string]any)

	// Drop contract/document lineage fields that record which apiVersion
	// document produced the plan rather than what is installed. Keep
	// executionReadiness compared (normalizing only hash-bearing refs inside
	// it) so any new generation or apply blocker fails closed.
	for _, key := range []string{"compatibility", "planHash", "source", "sourceIntentHash"} {
		delete(facts, key)
	}
	if readiness, ok := facts["executionReadiness"].(map[string]any); ok {
		normalizeExecutionReadinessHashes(readiness)
	}

	if install, ok := facts["install"].(map[string]any); ok {
		delete(install, "computeTier")
		if platform, ok := install["platform"].(map[string]any); ok &&
			isSource &&
			summary.platformManagementChanged &&
			summary.previousPlatformManagement == "selected-provider" &&
			summary.platformManagement == "standalone" &&
			summary.droppedSharedRuntimeRef &&
			platform["management"] == "selected-provider" &&
			platform["providerRef"] == sharedWorkloadRuntimeContractProvider {
			platform["management"] = "standalone"
			delete(platform, "providerRef")
		}
	}

	// v2alpha2 runs aggregate applyModuleResourceAdmission on modules, whereas
	// v2alpha1 skipped it; newly-blocked modules are checked separately above.
	if modules, ok := facts["modules"].([]any); ok {
		for _, raw := range modules {
			if module, ok := raw.(map[string]any); ok {
				delete(module, "runtimeAdmission")
			}
		}
	}

	stripMigrationLineageFields(facts, summary.reissuedExternalBindings)
	return facts
}

func normalizeExecutionReadinessHashes(readiness map[string]any) {
	for _, phase := range []string{"apply", "generation"} {
		section, ok := readiness[phase].(map[string]any)
		if !ok {
			continue
		}
		blockers, ok := section["blockers"].([]any)
		if !ok {
			continue
		}
		for _, rawBlocker := range blockers {
			blocker, ok := rawBlocker.(map[string]any)
			if !ok {
				continue
			}
			refs, ok := blocker["refs"].([]any)
			if !ok {
				continue
			}
			for i, rawRef := range refs {
				if ref, ok := rawRef.(string); ok && sha256RefSuffixPattern.MatchString(ref) {
					refs[i] = sha256RefSuffixPattern.ReplaceAllString(ref, ":sha256:<normalized>")
				}
			}
		}
	}
}

func stripMigrationLineageFields(value any, reissuedExternalBindings bool) {
	switch typed := value.(type) {
	case map[string]any:
		for _, key := range []string{"computeProfileSource", "requirementsHash", "specHash"} {
			delete(typed, key)
		}
		if reissuedExternalBindings {
			// Re-issued external Home backup target and federation link
			// bindings derive fresh bindingRef and bindingHash from the
			// migrated specHash/requirementsHash (and update inventoryHash in
			// fleetLifecycle) while preserving every target, fabric, custody
			// attestation, release, and validity field.
			delete(typed, "inventoryHash")
			if kind, _ := typed["kind"].(string); kind == "ExternalFederationLinkBinding" || kind == "ExternalHomeBackupTargetBinding" {
				delete(typed, "bindingRef")
				delete(typed, "bindingHash")
			}
		}
		for _, inner := range typed {
			stripMigrationLineageFields(inner, reissuedExternalBindings)
		}
	case []any:
		for _, inner := range typed {
			stripMigrationLineageFields(inner, reissuedExternalBindings)
		}
	}
}

func ensureMigrationObject(parent map[string]any, key string) (map[string]any, error) {
	raw, exists := parent[key]
	if !exists || raw == nil {
		created := map[string]any{}
		parent[key] = created
		return created, nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("field %q must be an object", key)
	}
	return obj, nil
}

func stringFromAnyMap(raw any) string {
	text, _ := raw.(string)
	return text
}

func extractStringSlice(raw any) []string {
	items, _ := raw.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok && text != "" {
			out = append(out, text)
		}
	}
	return out
}

func cloneMigrationValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		cloned := make(map[string]any, len(typed))
		for k, v := range typed {
			cloned[k] = cloneMigrationValue(v)
		}
		return cloned
	case []any:
		cloned := make([]any, len(typed))
		for i, v := range typed {
			cloned[i] = cloneMigrationValue(v)
		}
		return cloned
	default:
		return typed
	}
}
