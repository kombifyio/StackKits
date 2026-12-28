package architecturev2

import (
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
)

func materializeInitialStackSpec(
	profile stackspecmigration.KitProfile,
	definition resolvedplan.KitDefinition,
	overrides AuthoringOverrides,
	workloadSelections map[string]useCaseWorkloadSelection,
	validate stackSpecValidationFunc,
) (StackSpecValidation, error) {
	if !isCanonicalProductKitProfile(profile) {
		return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, fmt.Sprintf("kit profile %q is not a canonical product kit", profile), nil)
	}
	if validate == nil {
		return StackSpecValidation{}, resolveError(ErrResolveFailed, "StackSpec validator is not initialized", nil)
	}
	if err := validateDefinitionProfile(definition, profile); err != nil {
		return StackSpecValidation{}, err
	}

	authoring, ok := definition["authoring"].(map[string]any)
	if !ok || authoring == nil {
		return StackSpecValidation{}, resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition has no authoring object", profile), nil)
	}
	if _, err := validateInitialAuthoringContractVersion(authoring, profile); err != nil {
		return StackSpecValidation{}, err
	}
	status, ok := authoring["initialSpecStatus"].(string)
	if !ok || (status != "supported" && status != "preview") {
		return StackSpecValidation{}, resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition authoring.initialSpecStatus is %v", profile, authoring["initialSpecStatus"]), nil)
	}
	initial, ok := authoring["initialSpec"].(map[string]any)
	if !ok || initial == nil {
		return StackSpecValidation{}, resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition authoring.initialSpec is not an object", profile), nil)
	}
	required, err := decodeRequiredInitialOverrides(authoring, profile)
	if err != nil {
		return StackSpecValidation{}, err
	}
	if err := enforceRequiredInitialOverrides(required, overrides); err != nil {
		return StackSpecValidation{}, err
	}

	canonicalInitial, err := resolvedplan.CanonicalJSON(initial)
	if err != nil {
		return StackSpecValidation{}, resolveError(ErrAuthorityLoad, "canonicalize Definition authoring.initialSpec: "+err.Error(), err)
	}
	spec, err := resolvedplan.DecodeDocument[map[string]any](canonicalInitial)
	if err != nil {
		return StackSpecValidation{}, resolveError(ErrAuthorityLoad, "clone Definition authoring.initialSpec: "+err.Error(), err)
	}
	initialProfile, err := nestedString(spec, "kit", "slug")
	if err != nil || initialProfile != string(profile) {
		return StackSpecValidation{}, resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition authoring.initialSpec kit.slug is %q", profile, initialProfile), err)
	}
	dataProfile, err := runtimeprofile.Parse(string(overrides.DataProfile))
	if err != nil {
		return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, err.Error(), err)
	}
	if dataProfile.FullLocal() {
		spec["dataProfile"] = string(dataProfile)
		spec["edition"] = "selfhost-oss"
		spec["loc"] = "local"
		spec["placement"] = map[string]any{"mode": "local-only"}
		// The seed was normalized before this profile was selected. Discard
		// its inherited Standard DNS default so CUE owns the Full Local default.
		if network, ok := spec["network"].(map[string]any); ok {
			if dns, ok := network["dns"].(map[string]any); ok {
				delete(dns, "servers")
			}
		}
	}
	if overrides.OfflineBundle != nil {
		if !dataProfile.FullLocal() {
			return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, "offlineBundle requires dataProfile full-local", nil)
		}
		if err := overrides.OfflineBundle.Validate(); err != nil {
			return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, err.Error(), err)
		}
		spec["offlineBundle"] = map[string]any{"path": overrides.OfflineBundle.Path, "manifestSha256": overrides.OfflineBundle.ManifestSHA256}
	}

	nativeProfiles, err := nativeModuleProfileAuthoring(overrides)
	if err != nil {
		return StackSpecValidation{}, err
	}
	if nativeProfiles {
		if err := applyNativeModuleProfiles(spec, overrides, workloadSelections); err != nil {
			return StackSpecValidation{}, err
		}
	} else if err := applyInstallComputeTier(spec, definition, overrides.ComputeTier); err != nil {
		return StackSpecValidation{}, err
	}
	if err := applyHardwareProfile(spec, overrides.HardwareProfile); err != nil {
		return StackSpecValidation{}, err
	}
	applyOwnerNtfyNotifications(spec, overrides.NtfyTopic, overrides.NtfyServerURL)
	if err := applyInitialBootstrapLevel(spec, overrides.BootstrapLevel, overrides.BootstrapLevelSource); err != nil {
		return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, err.Error(), err)
	}
	applyHostBaseline(spec, overrides.Timezone, overrides.Locale)
	if strings.TrimSpace(overrides.Name) != "" {
		if err := setNestedString(spec, overrides.Name, "metadata", "name"); err != nil {
			return StackSpecValidation{}, resolveError(ErrAuthorityLoad, "apply metadata.name override: "+err.Error(), err)
		}
	}
	if signInOrigin := strings.TrimSpace(overrides.SignInOrigin); signInOrigin != "" {
		spec["identity"] = map[string]any{"signInOrigin": signInOrigin}
	}
	if strings.TrimSpace(overrides.DomainBase) != "" {
		if err := setNestedString(spec, overrides.DomainBase, "network", "domain", "base"); err != nil {
			return StackSpecValidation{}, resolveError(ErrAuthorityLoad, "apply network.domain.base override: "+err.Error(), err)
		}
		// lab.home (and its isolated local-only child zones) is the identity
		// origin only of a homelab declared local-only; a kombify.me name or an
		// own domain serves id.<name>, so the kit's lab.home placement does not
		// carry over to a named homelab and user-tier access defaults to
		// remote-private.
		if !resolvedplan.IsLocalOnlyZone(overrides.DomainBase) && !dataProfile.FullLocal() {
			delete(spec, "placement")
			if access, ok := spec["access"].(map[string]any); ok {
				if homePrivate, ok := access["home-private"].(map[string]any); ok &&
					homePrivate["privilege"] == "user" && homePrivate["exposure"] == "local-only" {
					homePrivate["exposure"] = "remote-private"
					homePrivate["authentication"] = "human+device"
					homePrivate["enrolledDeviceRequired"] = true
				}
			}
		}
		if profile == stackspecmigration.KitProfileCloud {
			if _, declared := spec["routes"]; declared {
				if err := projectCloudInitialPublicRouteHosts(spec, overrides.DomainBase); err != nil {
					return StackSpecValidation{}, resolveError(ErrAuthorityLoad, "project Cloud initial public route hosts: "+err.Error(), err)
				}
			}
		}
		if profile == stackspecmigration.KitProfileModern {
			if err := projectModernInitialPublicationHosts(spec, overrides.DomainBase); err != nil {
				return StackSpecValidation{}, resolveError(ErrAuthorityLoad, "project Modern initial publication hosts: "+err.Error(), err)
			}
		}
	}
	if len(overrides.EnableCapabilities) > 0 {
		if err := appendNestedStringList(spec, overrides.EnableCapabilities, "capabilities", "enable"); err != nil {
			return StackSpecValidation{}, resolveError(ErrAuthorityLoad, "apply capabilities.enable override: "+err.Error(), err)
		}
	}
	cloudPlacement, err := authorInitialCloudPlacement(spec, authoring, overrides, nativeProfiles, workloadSelections)
	if err != nil {
		return StackSpecValidation{}, err
	}
	if len(workloadSelections) > 0 {
		workloads, _ := spec["workloads"].(map[string]any)
		if workloads == nil {
			workloads = map[string]any{}
			spec["workloads"] = workloads
		}
		for _, id := range sortedSelectionKeys(workloadSelections) {
			if _, exists := workloads[id]; exists && !nativeProfiles {
				continue
			}
			selection := workloadSelections[id]
			siteRef, err := initialWorkloadSiteRef(spec, id, cloudPlacement.sites)
			if err != nil {
				return StackSpecValidation{}, resolveError(ErrAuthorityLoad, "derive initial workload placement: "+err.Error(), err)
			}
			// Initial authoring must be concrete enough for resolution, not only
			// CUE admission. This matters for multi-site kits: an empty site list
			// can let a home-owned application select a cloud edge whose runtime
			// provider cannot host it.
			entry := map[string]any{
				"alternative": selection.Alternative,
				"placement": map[string]any{
					"siteRefs":      []any{siteRef},
					"nodeRefs":      []any{},
					"requiresRoles": []any{},
				},
			}
			if existing, exists := workloads[id].(map[string]any); exists {
				entry = existing
				entry["alternative"] = selection.Alternative
				// An explicit site choice replaces the initial spec's placement;
				// the kit's seed never overrides it.
				if _, chosen := cloudPlacement.sites[id]; chosen {
					entry["placement"] = map[string]any{"siteRefs": []any{siteRef}, "nodeRefs": []any{}, "requiresRoles": []any{}}
				}
			}
			if strings.TrimSpace(selection.RuntimeAdapterRef) != "" {
				entry["runtimeAdapterRef"] = selection.RuntimeAdapterRef
			}
			if len(selection.RequiredSecretRefs) > 0 {
				secretRefs := map[string]any{}
				for _, ref := range selection.RequiredSecretRefs {
					secretRefs[ref] = workloadSecretReference(id, ref)
				}
				entry["secretRefs"] = secretRefs
			}
			workloads[id] = entry
		}
	}

	// The joined Cloud core of a Modern Homelab serves no route of its own, so
	// it has no initial core route to bind.
	if core, selected := workloadSelections["cloud-core"]; selected && core.ModuleRef != "" && core.ModuleRef != cloudJoinedCoreModuleRef {
		if err := projectCloudInitialCoreRoutes(spec, core); err != nil {
			return StackSpecValidation{}, resolveError(ErrAuthorityLoad, "bind selected Cloud core routes: "+err.Error(), err)
		}
	}
	if nativeProfiles {
		if err := projectInitialWorkloadAccess(spec, authoring, workloadSelections, cloudPlacement); err != nil {
			if failure, ok := err.(*ResolveError); ok && failure.Code == ErrInvalidStackSpec {
				return StackSpecValidation{}, failure
			}
			return StackSpecValidation{}, resolveError(ErrAuthorityLoad, "project selected workload access: "+err.Error(), err)
		}
	}
	if err := applyInitialDataCapacityIntent(spec, workloadSelections, overrides.DataCapacityDemands, nativeProfiles); err != nil {
		return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, "author data capacity: "+err.Error(), err)
	}
	if len(overrides.PlatformServices) > 0 {
		spec["platformServices"] = overrides.PlatformServices
	}
	candidate, err := resolvedplan.CanonicalJSON(spec)
	if err != nil {
		return StackSpecValidation{}, resolveError(ErrResolveFailed, "marshal initial StackSpec candidate: "+err.Error(), err)
	}
	validation, err := validate(candidate)
	if err != nil {
		return StackSpecValidation{}, err
	}
	if validation.KitProfile != profile {
		return StackSpecValidation{}, resolveError(ErrResolveFailed, fmt.Sprintf("StackSpec validator selected %q, want %q", validation.KitProfile, profile), nil)
	}
	if len(validation.CanonicalStackSpec) == 0 || strings.TrimSpace(validation.SpecHash) == "" {
		return StackSpecValidation{}, resolveError(ErrResolveFailed, "StackSpec validator returned incomplete canonical evidence", nil)
	}
	return validation, nil
}
