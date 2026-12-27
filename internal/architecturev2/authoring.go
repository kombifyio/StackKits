package architecturev2

import (
	"fmt"
	"maps"
	"strings"

	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
)

const (
	initialAuthoringContractVersion  = "1.0.0"
	initialOverrideMetadataName      = "metadata.name"
	initialOverrideNetworkDomainBase = "network.domain.base"
	installComputeTierStandard       = "standard"
	installComputeTierLow            = "low"
	installComputeTierHigh           = "high"
)

// AuthoringOverrides is the deliberately narrow authoring surface for
// a kit's governed initial StackSpec. Adding another field here requires a
// matching Definition.authoring.requiredOverrides contract and an explicit
// materializer implementation; arbitrary paths are never accepted.
type AuthoringOverrides struct {
	// DataProfile is persisted into canonical intent, independently of kit identity.
	DataProfile runtimeprofile.DataProfile
	// OfflineBundle is supplied only after the caller verifies the source bundle.
	OfflineBundle *runtimeprofile.OfflineBundleRef
	// CatalogDefaults explicitly accepts CUE-owned defaults during initial
	// authoring. Persisted intent remains fully explicit.
	CatalogDefaults bool
	// APIVersion selects native module-local intent or the explicit legacy
	// adapter. Empty is retained for existing in-process v2alpha1 callers.
	APIVersion string
	Name       string
	DomainBase string
	// SignInOrigin is an optional explicit sign-in origin host separate from
	// network.domain.base; omitted derives from the single sign-in origin rule.
	SignInOrigin string
	// Platform selects the workload runtime adapter (coolify or
	// standalone-compose) for every workload chosen via UseCases. It is
	// validated against each selected alternative's runtime.allowedAdapterRefs
	// and requires at least one use case.
	Platform string
	// PlatformServices is independent of the application runtime adapter.
	PlatformServices map[string]string
	// EnableCapabilities is appended to capabilities.enable (optional
	// capability IDs declared by the kit, e.g. lan-dns). The resolver
	// rejects capabilities the kit does not declare.
	EnableCapabilities []string
	// UseCases selects optional kit workloads by ID (e.g. photos, files,
	// vault). Each ID must be declared by the kit's workload policy; the
	// native UseCaseAlternatives selects the implementation. Only the explicit
	// v2alpha1 adapter reads the catalog computeTiers fit.
	UseCases []string
	// ComputeTier is v2alpha1 compatibility only. In that adapter, an empty
	// value retains the legacy CUE default. Native v2alpha2 rejects this field.
	ComputeTier string
	// ModuleProfiles and UseCaseAlternatives belong only to v2alpha2. They are
	// validated against the selected modules and alternatives in the CUE catalog.
	ModuleProfiles      map[string]ModuleProfileOverride
	UseCaseAlternatives map[string]string
	// UseCaseCapabilities selects capability modules (use case ID ->
	// capability ID -> option ID or CapabilityOff) against the embedded
	// UseCaseCatalog projection. It is v2alpha2 only and resolves into
	// UseCases and UseCaseAlternatives before materialization.
	UseCaseCapabilities map[string]map[string]string
	// DataCapacityDemands is explicit new-data intent per selected binding.
	// CUE owns validation and the projected/reserved formula; omission stays unknown.
	DataCapacityDemands map[string]DataCapacityIntent
	// HardwareProfile writes nodes[0].hardware.profile (standard|pi|gpu|storage).
	// pi is a constrained homelab device class, not Raspberry-only. Empty leaves
	// the CUE default. This is never auto-detected from inventory.
	HardwareProfile string
	// NtfyTopic declares one ntfy owner notification channel in
	// spec.notifications. NtfyServerURL empty keeps the CUE default server.
	// Credentials never travel here; CUE validates the resulting intent.
	NtfyTopic     string
	NtfyServerURL string
	// BootstrapLevel is the application setup depth (clean, identity or
	// tailored) persisted as install.bootstrapLevel. Empty materializes the
	// system default tailored. BootstrapLevelSource names its provenance;
	// empty is explicit_stack_override for an explicit level.
	BootstrapLevel       string
	BootstrapLevelSource string
	// Timezone and Locale write the #SystemIntentV2 host baseline; empty keeps
	// the CUE defaults.
	Timezone string
	Locale   string
	// WorkloadSites places a selected workload on a site of the initial spec
	// (workload ID -> site ref). CloudDataConsent names the workloads whose
	// data the person consents to keep on a cloud site. Both are v2alpha2 only
	// and accepted only by a kit whose authoring contract declares
	// selectedWorkloadAccess.cloudSite; that projection then writes the Cloud
	// route shape and, only with consent, the cloud-copy data policy.
	WorkloadSites    map[string]string
	CloudDataConsent []string
}

// InitialStackSpecAuthoring exposes only the workflow metadata a CLI or UI
// needs before materialization. The initial spec itself stays encapsulated and
// can only leave this service after CUE revalidation.
type InitialStackSpecAuthoring struct {
	ContractVersion   string
	Status            string
	RequiredOverrides []string
	StandaloneOwner   *StandaloneOwnerAuthoring
}

// StandaloneOwnerAuthoring is the CUE-owned local owner/bootstrap projection
// for a kit that supports account-free standalone initialization.
type StandaloneOwnerAuthoring struct {
	Source               string
	SiteRef              string
	NodeRef              string
	ExecutionChannelRef  string
	IdentityProvider     string
	CertificateAuthority string
	HumanAuthorityRef    string
	HumanIssuerRef       string
	TrustDomainRef       string
}

type stackSpecValidationFunc func([]byte) (StackSpecValidation, error)

// MaterializeInitialStackSpec selects one canonical product Definition,
// clones its authoring.initialSpec, applies only the approved init overrides,
// and revalidates the result through this service's CUE-bound authority.
func (s *Service) MaterializeInitialStackSpec(profile stackspecmigration.KitProfile, overrides AuthoringOverrides) (StackSpecValidation, error) {
	if s == nil || s.authority == nil {
		return StackSpecValidation{}, resolveError(ErrResolveFailed, "service is not initialized", nil)
	}
	if !isCanonicalProductKitProfile(profile) {
		return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, fmt.Sprintf("kit profile %q is not a canonical product kit", profile), nil)
	}
	definition, exists := s.authority.definitions[profile]
	if !exists {
		return StackSpecValidation{}, resolveError(ErrAuthorityLoad, fmt.Sprintf("no governed Definition exists for %q", profile), nil)
	}
	nativeProfiles, err := nativeModuleProfileAuthoring(overrides)
	if err != nil {
		return StackSpecValidation{}, err
	}
	if len(overrides.PlatformServices) != 0 {
		if !nativeProfiles {
			return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, "--platform-service requires stackkit/v2alpha2", nil)
		}
		if err := s.authority.resolvePlatformServices(string(profile), &overrides); err != nil {
			return StackSpecValidation{}, resolveError(ErrInvalidStackSpec, err.Error(), err)
		}
	}
	overrides, err = resolveUseCaseCapabilities(s.authority.useCaseCapabilities, s.authority.catalog, overrides)
	if err != nil {
		return StackSpecValidation{}, err
	}
	var workloadSelections map[string]useCaseWorkloadSelection
	if nativeProfiles {
		overrides.ModuleProfiles = maps.Clone(overrides.ModuleProfiles)
		if overrides.ModuleProfiles == nil {
			overrides.ModuleProfiles = map[string]ModuleProfileOverride{}
		}
		workloadSelections, err = resolveNativeWorkloadSelections(profile, definition, s.authority.catalog, overrides)
	} else {
		workloadSelections, err = resolveUseCaseWorkloadSelections(profile, definition, s.authority.catalog, overrides.UseCases, overrides.Platform, overrides.ComputeTier)
	}
	if err != nil {
		return StackSpecValidation{}, err
	}
	if err := refuseSharedExclusiveNodeUseCases(s.authority.catalog, workloadSelections); err != nil {
		return StackSpecValidation{}, err
	}
	return materializeInitialStackSpec(profile, definition, overrides, workloadSelections, s.ValidateStackSpec)
}

// InitialStackSpecAuthoringContract returns the CUE-owned authoring status and
// required override paths for one canonical product kit.
func (s *Service) InitialStackSpecAuthoringContract(profile stackspecmigration.KitProfile) (InitialStackSpecAuthoring, error) {
	if s == nil || s.authority == nil {
		return InitialStackSpecAuthoring{}, resolveError(ErrResolveFailed, "service is not initialized", nil)
	}
	if !isCanonicalProductKitProfile(profile) {
		return InitialStackSpecAuthoring{}, resolveError(ErrInvalidStackSpec, fmt.Sprintf("kit profile %q is not a canonical product kit", profile), nil)
	}
	definition, exists := s.authority.definitions[profile]
	if !exists {
		return InitialStackSpecAuthoring{}, resolveError(ErrAuthorityLoad, fmt.Sprintf("no governed Definition exists for %q", profile), nil)
	}
	if err := validateDefinitionProfile(definition, profile); err != nil {
		return InitialStackSpecAuthoring{}, err
	}
	authoring, ok := definition["authoring"].(map[string]any)
	if !ok || authoring == nil {
		return InitialStackSpecAuthoring{}, resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition has no authoring object", profile), nil)
	}
	contractVersion, err := validateInitialAuthoringContractVersion(authoring, profile)
	if err != nil {
		return InitialStackSpecAuthoring{}, err
	}
	status, ok := authoring["initialSpecStatus"].(string)
	if !ok || (status != "supported" && status != "preview") {
		return InitialStackSpecAuthoring{}, resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition authoring.initialSpecStatus is %v", profile, authoring["initialSpecStatus"]), nil)
	}
	if initial, ok := authoring["initialSpec"].(map[string]any); !ok || initial == nil {
		return InitialStackSpecAuthoring{}, resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition authoring.initialSpec is not an object", profile), nil)
	}
	required, err := decodeRequiredInitialOverrides(authoring, profile)
	if err != nil {
		return InitialStackSpecAuthoring{}, err
	}
	standaloneOwner, err := decodeStandaloneOwnerAuthoring(authoring, profile)
	if err != nil {
		return InitialStackSpecAuthoring{}, err
	}
	return InitialStackSpecAuthoring{
		ContractVersion: contractVersion, Status: status,
		RequiredOverrides: append([]string(nil), required...),
		StandaloneOwner:   standaloneOwner,
	}, nil
}

func decodeStandaloneOwnerAuthoring(authoring map[string]any, profile stackspecmigration.KitProfile) (*StandaloneOwnerAuthoring, error) {
	raw, exists := authoring["standaloneOwner"]
	if !exists {
		return nil, nil
	}
	document, ok := raw.(map[string]any)
	if !ok || document == nil {
		return nil, resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition authoring.standaloneOwner is not an object", profile), nil)
	}
	field := func(name string) (string, error) {
		value, ok := document[name].(string)
		if !ok || strings.TrimSpace(value) == "" {
			return "", resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition authoring.standaloneOwner.%s is not a non-empty string", profile, name), nil)
		}
		return value, nil
	}
	values := make([]string, 9)
	names := []string{
		"source", "siteRef", "nodeRef", "executionChannelRef", "identityProvider",
		"certificateAuthority", "humanAuthorityRef", "humanIssuerRef", "trustDomainRef",
	}
	for index, name := range names {
		value, err := field(name)
		if err != nil {
			return nil, err
		}
		values[index] = value
	}
	if values[0] != "local" || values[4] != "pocketid" || values[5] != "step-ca" {
		return nil, resolveError(ErrAuthorityLoad, fmt.Sprintf("%s Definition has an unsupported standalone owner implementation", profile), nil)
	}
	return &StandaloneOwnerAuthoring{
		Source: values[0], SiteRef: values[1], NodeRef: values[2], ExecutionChannelRef: values[3],
		IdentityProvider: values[4], CertificateAuthority: values[5],
		HumanAuthorityRef: values[6], HumanIssuerRef: values[7], TrustDomainRef: values[8],
	}, nil
}
