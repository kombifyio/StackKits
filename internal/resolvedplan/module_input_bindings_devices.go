package resolvedplan

import (
	"fmt"
	"reflect"
	"strings"
)

func projectPublicHomeDeviceAuthority(value any, kit map[string]any, sites []any, stackID, path string, alreadyPublic bool) (map[string]any, error) {
	input, err := asObject(value, path)
	if err != nil {
		return nil, err
	}
	if alreadyPublic {
		return exactPublicHomeDeviceAuthority(input, kit, sites, stackID, path)
	}
	slug, err := stringField(kit, "resolvedPlan.kit", "slug")
	if err != nil {
		return nil, err
	}
	if slug != "basement-kit" && slug != "modern-homelab" {
		return nil, fail(ErrContractConflict, "resolvedPlan.kit.slug", "Home device authority is unavailable to kit %q", slug)
	}
	authorities, err := objectListField(input, path, "authorities")
	if err != nil {
		return nil, err
	}
	var authority map[string]any
	for index, candidate := range authorities {
		principal, err := stringField(candidate, fmt.Sprintf("%s.authorities[%d]", path, index), "principal")
		if err != nil {
			return nil, err
		}
		if principal == "device" {
			if authority != nil {
				return nil, fail(ErrContractConflict, path+".authorities", "Home authority projection requires exactly one device authority")
			}
			authority = candidate
		}
	}
	if authority == nil {
		return nil, fail(ErrContractConflict, path+".authorities", "Home authority projection requires exactly one device authority")
	}
	authorityID, err := stringField(authority, path+".authorities.device", "id")
	if err != nil || !identityTrustIDPattern.MatchString(authorityID) {
		return nil, fail(ErrContractConflict, path+".authorities.device.id", "requires a canonical device authority ID")
	}
	trustDomainRef, err := stringField(authority, path+".authorities.device", "trustDomainRef")
	if err != nil || !identityTrustIDPattern.MatchString(trustDomainRef) {
		return nil, fail(ErrContractConflict, path+".authorities.device.trustDomainRef", "requires a canonical trust-domain reference")
	}
	siteRef, err := requireHomeAuthorityPlacement(authority, sites, path+".authorities.device")
	if err != nil {
		return nil, err
	}
	if err := requireHomeAuthorityOwner(authority, path+".authorities.device"); err != nil {
		return nil, err
	}

	issuers, err := objectListField(input, path, "credentialIssuers")
	if err != nil {
		return nil, err
	}
	var issuer map[string]any
	for index, candidate := range issuers {
		principal, err := stringField(candidate, fmt.Sprintf("%s.credentialIssuers[%d]", path, index), "principal")
		if err != nil {
			return nil, err
		}
		if principal == "device" {
			if issuer != nil {
				return nil, fail(ErrContractConflict, path+".credentialIssuers", "Home authority projection requires exactly one device credential issuer")
			}
			issuer = candidate
		}
	}
	if issuer == nil {
		return nil, fail(ErrContractConflict, path+".credentialIssuers", "Home authority projection requires exactly one device credential issuer")
	}
	issuerSiteRef, err := requireHomeAuthorityPlacement(issuer, sites, path+".credentialIssuers.device")
	if err != nil {
		return nil, err
	}
	if issuerSiteRef != siteRef {
		return nil, fail(ErrContractConflict, path+".credentialIssuers.device.placement", "device authority and issuer must bind the same Home Site")
	}
	if err := requireHomeAuthorityOwner(issuer, path+".credentialIssuers.device"); err != nil {
		return nil, err
	}

	projected := map[string]any{
		"authority": map[string]any{"id": authorityID, "trustDomainRef": trustDomainRef, "siteRef": siteRef},
	}
	projectedIssuer, err := projectHomeDeviceIssuer(issuer, authorityID, stackID, path+".credentialIssuers.device")
	if err != nil {
		return nil, err
	}
	projected["issuer"] = projectedIssuer
	return exactPublicHomeDeviceAuthority(projected, kit, sites, stackID, path+".public")
}

func requireHomeAuthorityPlacement(value map[string]any, sites []any, path string) (string, error) {
	placement, err := objectField(value, path, "placement")
	if err != nil {
		return "", err
	}
	if len(placement) != 2 {
		return "", fail(ErrContractConflict, path+".placement", "Home authority placement must contain exactly kind and siteRefs")
	}
	kind, err := stringField(placement, path+".placement", "kind")
	if err != nil || kind != "sites" {
		return "", fail(ErrContractConflict, path+".placement.kind", "Home authority placement must be Site-owned")
	}
	refs, err := stringListField(placement, path+".placement", "siteRefs", true)
	if err != nil || len(refs) != 1 {
		return "", fail(ErrContractConflict, path+".placement.siteRefs", "Home authority placement requires exactly one Site")
	}
	matches := 0
	for index, rawSite := range sites {
		site, err := asObject(rawSite, fmt.Sprintf("resolvedPlan.sites[%d]", index))
		if err != nil {
			return "", err
		}
		id, err := stringField(site, fmt.Sprintf("resolvedPlan.sites[%d]", index), "id")
		if err != nil {
			return "", err
		}
		if id != refs[0] {
			continue
		}
		siteKind, err := stringField(site, fmt.Sprintf("resolvedPlan.sites[%d]", index), "kind")
		if err != nil {
			return "", err
		}
		if siteKind != "home" {
			return "", fail(ErrContractConflict, path+".placement.siteRefs", "Home authority Site %q has kind %q", id, siteKind)
		}
		matches++
	}
	if matches != 1 {
		return "", fail(ErrContractConflict, path+".placement.siteRefs", "Home authority Site %q must exist exactly once", refs[0])
	}
	return refs[0], nil
}

func requireHomeAuthorityOwner(value map[string]any, path string) error {
	owner, err := objectField(value, path, "owner")
	if err != nil {
		return err
	}
	if len(owner) != 3 {
		return fail(ErrContractConflict, path+".owner", "Home authority owner must contain exactly kind, providerRef, and moduleRef")
	}
	for field, expected := range map[string]string{
		"kind": "catalog", "providerRef": "stackkits-home-device-authority", "moduleRef": "stackkits-home-device-authority-policy-manifest",
	} {
		actual, err := stringField(owner, path+".owner", field)
		if err != nil || actual != expected {
			return fail(ErrContractConflict, path+".owner."+field, "Home authority owner requires %q", expected)
		}
	}
	return nil
}

func projectHomeDeviceIssuer(issuer map[string]any, authorityID, stackID, path string) (map[string]any, error) {
	result := map[string]any{}
	for _, field := range []string{"id", "authorityRef", "issuer", "verificationKeySetRef"} {
		value, err := stringField(issuer, path, field)
		if err != nil {
			return nil, err
		}
		result[field] = value
	}
	if result["authorityRef"] != authorityID {
		return nil, fail(ErrContractConflict, path+".authorityRef", "device issuer must bind the projected authority")
	}
	if !identityTrustIDPattern.MatchString(result["id"].(string)) {
		return nil, fail(ErrContractConflict, path+".id", "requires a canonical issuer ID")
	}
	if err := requireResolvedIdentityURN(result["issuer"].(string), stackID, "issuer", path+".issuer"); err != nil {
		return nil, err
	}
	if err := requireResolvedIdentityURN(result["verificationKeySetRef"].(string), stackID, "keyset", path+".verificationKeySetRef"); err != nil {
		return nil, err
	}
	audiences, err := stringListField(issuer, path, "audiences", true)
	if err != nil || len(audiences) == 0 || !reflect.DeepEqual(audiences, sortStringsUnique(audiences)) {
		return nil, fail(ErrContractConflict, path+".audiences", "device issuer audiences must be non-empty, sorted, and unique")
	}
	for index, audience := range audiences {
		if err := requireResolvedIdentityURN(audience, stackID, "audience", fmt.Sprintf("%s.audiences[%d]", path, index)); err != nil {
			return nil, err
		}
	}
	result["audiences"] = stringSliceAny(audiences)
	for _, field := range []string{"credentialTTLSeconds", "sessionTTLSeconds", "revocationMaxStalenessSeconds"} {
		value, err := intField(issuer, path, field)
		if err != nil {
			return nil, err
		}
		targetField := field
		if field == "credentialTTLSeconds" {
			targetField = "lifetimeSeconds"
		}
		result[targetField] = value
	}
	credentialTTL := result["lifetimeSeconds"].(int)
	sessionTTL := result["sessionTTLSeconds"].(int)
	staleness := result["revocationMaxStalenessSeconds"].(int)
	if credentialTTL < 300 || credentialTTL > 86400 || sessionTTL < 60 || sessionTTL > 86400 || staleness < 0 || staleness > credentialTTL {
		return nil, fail(ErrContractConflict, path, "device issuer TTL and revocation policy are outside the closed bounds")
	}
	for _, field := range []string{"proofOfPossessionRequired", "revocationSupported", "issuanceWithinStackKit"} {
		value, exists := issuer[field]
		boolean, ok := value.(bool)
		if !exists || !ok || !boolean {
			return nil, fail(ErrContractConflict, path+"."+field, "Home device issuer requires true")
		}
		if field != "issuanceWithinStackKit" {
			result[field] = boolean
		}
	}
	enrollment, err := objectField(issuer, path, "enrollment")
	if err != nil || len(enrollment) != 2 {
		return nil, fail(ErrContractConflict, path+".enrollment", "Home device enrollment must contain exactly mode and exposure")
	}
	mode, err := stringField(enrollment, path+".enrollment", "mode")
	if err != nil || mode != "local-only" {
		return nil, fail(ErrContractConflict, path+".enrollment.mode", "Home device enrollment must be local-only")
	}
	exposure, err := stringField(enrollment, path+".enrollment", "exposure")
	if err != nil || exposure != "lan" {
		return nil, fail(ErrContractConflict, path+".enrollment.exposure", "Home device enrollment must remain LAN-only")
	}
	result["enrollment"] = map[string]any{"mode": mode, "exposure": exposure}
	return result, nil
}

func exactPublicHomeDeviceAuthority(input map[string]any, kit map[string]any, sites []any, stackID, path string) (map[string]any, error) {
	if len(input) != 2 {
		return nil, fail(ErrContractConflict, path, "Home device authority projection must contain exactly authority and issuer")
	}
	authority, err := objectField(input, path, "authority")
	if err != nil || len(authority) != 3 {
		return nil, fail(ErrContractConflict, path+".authority", "Home device authority must contain exactly id, trustDomainRef, and siteRef")
	}
	issuer, err := objectField(input, path, "issuer")
	if err != nil || len(issuer) != 11 {
		return nil, fail(ErrContractConflict, path+".issuer", "Home device issuer contains authority outside the closed projection")
	}
	authorityID, err := stringField(authority, path+".authority", "id")
	if err != nil || !identityTrustIDPattern.MatchString(authorityID) {
		return nil, fail(ErrContractConflict, path+".authority.id", "requires a canonical authority ID")
	}
	trustDomainRef, err := stringField(authority, path+".authority", "trustDomainRef")
	if err != nil || !identityTrustIDPattern.MatchString(trustDomainRef) {
		return nil, fail(ErrContractConflict, path+".authority.trustDomainRef", "requires a canonical trust-domain reference")
	}
	siteRef, err := stringField(authority, path+".authority", "siteRef")
	if err != nil || !identityTrustIDPattern.MatchString(siteRef) {
		return nil, fail(ErrContractConflict, path+".authority.siteRef", "requires a canonical Site reference")
	}
	if kit != nil && sites != nil {
		synthetic := map[string]any{"placement": map[string]any{"kind": "sites", "siteRefs": []any{siteRef}}}
		if _, err := requireHomeAuthorityPlacement(synthetic, sites, path+".authority"); err != nil {
			return nil, err
		}
		slug, err := stringField(kit, "resolvedPlan.kit", "slug")
		if err != nil || slug != "basement-kit" && slug != "modern-homelab" {
			return nil, fail(ErrContractConflict, "resolvedPlan.kit.slug", "Home device authority is unavailable to this kit")
		}
	}
	projectedIssuer, err := projectHomeDeviceIssuerPublic(issuer, authorityID, stackID, path+".issuer")
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"authority": map[string]any{"id": authorityID, "trustDomainRef": trustDomainRef, "siteRef": siteRef},
		"issuer":    projectedIssuer,
	}, nil
}

func projectHomeDeviceIssuerPublic(issuer map[string]any, authorityID, stackID, path string) (map[string]any, error) {
	source := make(map[string]any, len(issuer)+1)
	for key, value := range issuer {
		source[key] = value
	}
	lifetime, exists := source["lifetimeSeconds"]
	if !exists {
		return nil, fail(ErrInvalidInput, path+".lifetimeSeconds", "required integer is missing")
	}
	source["credentialTTLSeconds"] = lifetime
	delete(source, "lifetimeSeconds")
	source["issuanceWithinStackKit"] = true
	return projectHomeDeviceIssuer(source, authorityID, stackID, path)
}

func requireResolvedIdentityURN(value, stackID, kind, path string) error {
	prefix := "urn:stackkit:"
	if stackID != "" {
		prefix += stackID + ":" + kind + ":"
	} else {
		parts := strings.Split(value, ":")
		if len(parts) != 5 || parts[0] != "urn" || parts[1] != "stackkit" || parts[3] != kind || !identityTrustIDPattern.MatchString(parts[2]) {
			return fail(ErrContractConflict, path, "requires a canonical StackInstance %s URN", kind)
		}
		prefix = strings.Join(parts[:4], ":") + ":"
	}
	if !strings.HasPrefix(value, prefix) || !identityTrustIDPattern.MatchString(strings.TrimPrefix(value, prefix)) {
		return fail(ErrContractConflict, path, "requires a canonical StackInstance %s URN", kind)
	}
	return nil
}
