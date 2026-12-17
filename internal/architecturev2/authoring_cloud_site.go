package architecturev2

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// initialCloudPlacement carries the caller's per-workload site choices and the
// person's cloud data consent into initial authoring. The zero value places
// nothing explicitly and consents to nothing.
type initialCloudPlacement struct {
	sites   map[string]string
	consent map[string]bool
}

func (p initialCloudPlacement) empty() bool { return len(p.sites) == 0 && len(p.consent) == 0 }

// authorInitialCloudPlacement admits WorkloadSites and CloudDataConsent only
// for native authoring by a kit that declares selectedWorkloadAccess.cloudSite,
// and only for selected workloads and sites of the initial spec. Every refusal
// is the caller's input error.
func authorInitialCloudPlacement(spec, authoring map[string]any, overrides AuthoringOverrides, nativeProfiles bool, selections map[string]useCaseWorkloadSelection) (initialCloudPlacement, error) {
	if len(overrides.WorkloadSites) == 0 && len(overrides.CloudDataConsent) == 0 {
		return initialCloudPlacement{}, nil
	}
	if !nativeProfiles {
		return initialCloudPlacement{}, resolveError(ErrInvalidStackSpec, "per-workload sites and cloud data consent require native stackkit/v2alpha2 authoring", nil)
	}
	contract, _ := authoring["selectedWorkloadAccess"].(map[string]any)
	if _, declared := contract["cloudSite"].(map[string]any); !declared {
		return initialCloudPlacement{}, resolveError(ErrInvalidStackSpec, "this kit declares no Cloud site for workloads; per-workload sites and cloud data consent are not accepted", nil)
	}
	placement := initialCloudPlacement{sites: map[string]string{}, consent: map[string]bool{}}
	for _, rawID := range slices.Sorted(maps.Keys(overrides.WorkloadSites)) {
		id, siteRef := strings.TrimSpace(rawID), strings.TrimSpace(overrides.WorkloadSites[rawID])
		if id == "" || siteRef == "" {
			return initialCloudPlacement{}, resolveError(ErrInvalidStackSpec, "a workload site choice requires a workload ID and a site", nil)
		}
		if _, duplicate := placement.sites[id]; duplicate {
			return initialCloudPlacement{}, resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q has more than one site choice", id), nil)
		}
		if _, selected := selections[id]; !selected {
			return initialCloudPlacement{}, resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q has a site choice but is not selected", id), nil)
		}
		if initialSiteKind(spec, siteRef) == "" {
			return initialCloudPlacement{}, resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q names unknown site %q", id, siteRef), nil)
		}
		placement.sites[id] = siteRef
	}
	for _, rawID := range overrides.CloudDataConsent {
		id := strings.TrimSpace(rawID)
		if id == "" {
			return initialCloudPlacement{}, resolveError(ErrInvalidStackSpec, "cloud data consent requires a workload ID", nil)
		}
		if placement.consent[id] {
			return initialCloudPlacement{}, resolveError(ErrInvalidStackSpec, fmt.Sprintf("cloud data consent repeats workload %q", id), nil)
		}
		if _, selected := selections[id]; !selected {
			return initialCloudPlacement{}, resolveError(ErrInvalidStackSpec, fmt.Sprintf("cloud data consent names workload %q, which is not selected", id), nil)
		}
		placement.consent[id] = true
	}
	return placement, nil
}

// initialSiteKind returns the kind of a site of the initial spec, or "" when
// the spec has no such site.
func initialSiteKind(spec map[string]any, siteRef string) string {
	sites, _ := spec["sites"].([]any)
	for _, raw := range sites {
		site, _ := raw.(map[string]any)
		if id, _ := site["id"].(string); id == siteRef {
			kind, _ := site["kind"].(string)
			if kind == "" {
				return "unknown"
			}
			return kind
		}
	}
	return ""
}

// cloudSiteAccessContract is the selectedWorkloadAccess view for a workload
// placed on a cloud site: the kit's cloudSite route, access policies and
// capabilities replace the home values; the workload list is unchanged.
func cloudSiteAccessContract(contract, cloudSite map[string]any) map[string]any {
	effective := maps.Clone(contract)
	effective["route"] = cloudSite["route"]
	effective["accessPolicies"] = cloudSite["accessPolicies"]
	effective["enableCapabilities"] = cloudSite["enableCapabilities"]
	delete(effective, "cloudSite")
	return effective
}

// cloudDataBinding is the binding of a consented workload's data on a cloud
// site: the endpoint's declared classes, the site as primary, no replica and
// a cloud-copy policy that authorizes exactly that primary placement.
func cloudDataBinding(id, site string, classes []any) map[string]any {
	return map[string]any{
		"classes":          classes,
		"primarySiteRef":   site,
		"replicaSiteRefs":  []any{},
		"cloudCopyAllowed": true,
		"cloudCopyPolicy": map[string]any{
			"policyRef":      "owner-consent-" + id,
			"allowedClasses": classes,
			"allowPrimary":   true,
			"allowReplicas":  false,
		},
	}
}

// refuseUnplacedCloudChoices refuses a cloud site choice that the projection
// did not turn into a Cloud route (a workload outside workloadRefs or without
// an initial route) and a consent that no cloud data binding used.
func refuseUnplacedCloudChoices(spec map[string]any, placement initialCloudPlacement, cloudRouted, consumed map[string]bool) error {
	for _, id := range slices.Sorted(maps.Keys(placement.sites)) {
		if initialSiteKind(spec, placement.sites[id]) == "cloud" && !cloudRouted[id] {
			return resolveError(ErrInvalidStackSpec, fmt.Sprintf("workload %q cannot be placed on a cloud site: this kit gives it no initial route", id), nil)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(placement.consent)) {
		if !consumed[id] {
			return resolveError(ErrInvalidStackSpec, fmt.Sprintf("cloud data consent for workload %q has no data placed on a cloud site", id), nil)
		}
	}
	return nil
}
