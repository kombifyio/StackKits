package productkits

import (
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/pkg/models"
)

// Audience values mirror schemas.#KitAudience. They classify a kit for the
// consumer/prosumer product line versus the dedicated business product line
// (D-2026-11-28-07).
const (
	AudienceConsumer = models.KitAudienceConsumer
	AudienceBusiness = models.KitAudienceBusiness
)

// AudienceAll is a listing selector, not a declared audience. It is the
// explicit request that returns every known kit, consumer and business.
const AudienceAll = "all"

// BusinessStudio is the preview business-track kit. It composes the existing
// foundation modules for multi-member studio and agency workloads.
const BusinessStudio = "business-studio-kit"

// business lists the kits that belong to the dedicated business track.
//
// These kits are deliberately not part of the consumer distribution: they are
// never returned by a consumer listing and are never installable through the
// consumer onboarding path. A caller reaches them only by asking for the
// business audience explicitly.
var business = []string{
	BusinessStudio,
}

// BusinessSlugs returns a copy of the business-track kit slugs.
func BusinessSlugs() []string {
	return append([]string(nil), business...)
}

// AudienceOf returns the audience a known kit slug belongs to, or an empty
// string when the slug is not a known kit.
//
// The taxonomy is the authority here: a kit that is not part of the consumer
// distribution and not part of the business track is in neither audience.
func AudienceOf(name string) string {
	name = strings.TrimSpace(name)
	if IsActive(name) {
		return AudienceConsumer
	}
	for _, slug := range business {
		if slug == name {
			return AudienceBusiness
		}
	}
	return ""
}

// IsBusiness reports whether name is a business-track kit.
func IsBusiness(name string) bool {
	return AudienceOf(name) == AudienceBusiness
}

// SlugsForAudience returns the known kit slugs of the requested audience.
// AudienceAll returns the consumer and business kits together.
func SlugsForAudience(audience string) []string {
	switch strings.TrimSpace(audience) {
	case AudienceConsumer:
		return Slugs()
	case AudienceBusiness:
		return BusinessSlugs()
	case AudienceAll:
		return append(Slugs(), BusinessSlugs()...)
	default:
		return nil
	}
}

// MatchesAudience reports whether a discovered kit belongs to the requested
// audience.
//
// The declared metadata audience and the product taxonomy must agree. A kit
// that contradicts the taxonomy is listed in no audience at all, so a wrong or
// missing declaration can never widen a listing: consumer listing stays
// consumer-only even when a business kit sits in the same directory.
func MatchesAudience(metadata models.KitMetadata, requested string) bool {
	return MatchesAudienceFor(metadata.Name, metadata.AudienceOrDefault(), requested)
}

// MatchesAudienceFor reports whether a kit with the given name and declared
// audience belongs to the requested audience.
func MatchesAudienceFor(name, declared, requested string) bool {
	taxonomy := AudienceOf(name)
	if taxonomy == "" || declared != taxonomy {
		return false
	}
	switch strings.TrimSpace(requested) {
	case AudienceAll:
		return true
	case AudienceConsumer, AudienceBusiness:
		return declared == requested
	default:
		return false
	}
}

// NormalizeAudience validates an audience selector and returns it. An empty
// selector is the consumer audience, because consumer listing is the default
// everywhere. An unknown selector is refused instead of falling back to a
// wider listing.
func NormalizeAudience(audience string) (string, error) {
	requested := strings.TrimSpace(audience)
	if requested == "" {
		return AudienceConsumer, nil
	}
	switch requested {
	case AudienceConsumer, AudienceBusiness, AudienceAll:
		return requested, nil
	default:
		return "", fmt.Errorf(
			"unsupported stackkit audience %q; expected %s, %s or %s",
			requested,
			AudienceConsumer,
			AudienceBusiness,
			AudienceAll,
		)
	}
}

// ValidateAudience admits a kit slug for the requested audience. An unknown
// audience is refused instead of falling back to a wider listing.
func ValidateAudience(name, audience string) error {
	requested, err := NormalizeAudience(audience)
	if err != nil {
		return err
	}
	if !MatchesAudienceFor(name, AudienceOf(name), requested) {
		return fmt.Errorf(
			"stackkit %q is not a %s stackkit; allowed stackkits are %s",
			name,
			requested,
			strings.Join(SlugsForAudience(requested), ", "),
		)
	}
	return nil
}
