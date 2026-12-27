package resolvedplan

import "fmt"

func resolveRouteTLS(routeID, protocol, exposure string, network map[string]any, catalog *indexedCatalog, capabilityProviders map[string]string, routeRequirements []routeCapabilityRealizationRequirement) (map[string]any, error) {
	tls, err := objectField(network, "spec.network", "tls")
	if err != nil {
		return nil, err
	}
	required := protocol == "https" || exposure == "public"
	if !required {
		return map[string]any{"required": false, "mode": "off"}, nil
	}
	requestedMinimum, err := stringField(tls, "spec.network.tls", "minVersion")
	if err != nil {
		return nil, err
	}
	if exposure == "public" {
		egressCapability := ""
		for _, requirement := range routeRequirements {
			if requirement.role != "egress" {
				continue
			}
			if egressCapability != "" {
				return nil, fail(ErrContractConflict, "spec.routes."+routeID+".tls", "public route has multiple egress TLS custody owners")
			}
			egressCapability = requirement.capabilityRef
		}
		if egressCapability != "" {
			if _, selected := capabilityProviders[egressCapability]; !selected {
				return nil, fail(ErrProfileMismatch, "spec.routes."+routeID+".tls", "external TLS custody requires resolved egress capability %q", egressCapability)
			}
			return map[string]any{
				"required": true, "mode": "external", "minVersion": requestedMinimum,
				"ownerCapabilityRef": egressCapability,
			}, nil
		}
	}
	defaultMode, err := stringField(tls, "spec.network.tls", "defaultMode")
	if err != nil {
		return nil, err
	}
	mode, requiredCapability, err := resolveRouteTLSMode(routeID, exposure, defaultMode, capabilityProviders)
	if err != nil {
		return nil, err
	}
	providerID, exists := capabilityProviders[requiredCapability]
	if !exists {
		return nil, fail(ErrProfileMismatch, "spec.routes."+routeID+".tls", "TLS mode %q requires resolved capability %q", defaultMode, requiredCapability)
	}
	capability := catalog.capabilities[requiredCapability]
	profile, err := objectField(capability, "catalog.capabilities."+requiredCapability, "tlsProfile")
	if err != nil {
		return nil, fail(ErrContractConflict, "catalog.capabilities."+requiredCapability+".tlsProfile", "TLS capability has no governed profile")
	}
	profileCapability, err := stringField(profile, "catalog.capabilities."+requiredCapability+".tlsProfile", "capabilityRef")
	if err != nil || profileCapability != requiredCapability {
		return nil, fail(ErrContractConflict, "catalog.capabilities."+requiredCapability+".tlsProfile.capabilityRef", "TLS profile does not bind its capability")
	}
	profileMode, err := stringField(profile, "catalog.capabilities."+requiredCapability+".tlsProfile", "mode")
	if err != nil || profileMode != mode {
		return nil, fail(ErrContractConflict, "catalog.capabilities."+requiredCapability+".tlsProfile.mode", "TLS profile mode does not match resolved route mode %q", mode)
	}
	profileMinimum, err := stringField(profile, "catalog.capabilities."+requiredCapability+".tlsProfile", "minimumVersion")
	if err != nil {
		return nil, err
	}
	if tlsVersionRank(requestedMinimum) < tlsVersionRank(profileMinimum) {
		return nil, fail(ErrProfileMismatch, "spec.network.tls.minVersion", "requested minimum %q is weaker than governed TLS profile minimum %q", requestedMinimum, profileMinimum)
	}
	allowedKinds, err := stringListField(profile, "catalog.capabilities."+requiredCapability+".tlsProfile", "allowedIssuerKinds", true)
	if err != nil {
		return nil, err
	}
	provider := catalog.providers[providerID]
	capabilitySiteKinds, err := stringListField(capability, "catalog.capabilities."+requiredCapability, "supportedSiteKinds", true)
	if err != nil {
		return nil, err
	}
	providerSiteKinds, err := stringListField(provider, "catalog.providers."+providerID, "supportedSiteKinds", true)
	if err != nil {
		return nil, err
	}
	issuerValues, err := objectListField(provider, "catalog.providers."+providerID, "certificateIssuers")
	if err != nil {
		return nil, err
	}
	var issuer map[string]any
	for index, candidate := range issuerValues {
		candidatePath := fmt.Sprintf("catalog.providers.%s.certificateIssuers[%d]", providerID, index)
		candidateCapability, candidateErr := stringField(candidate, candidatePath, "capabilityRef")
		if candidateErr != nil {
			return nil, candidateErr
		}
		candidateKind, candidateErr := stringField(candidate, candidatePath, "kind")
		if candidateErr != nil {
			return nil, candidateErr
		}
		if candidateCapability == requiredCapability && contains(allowedKinds, candidateKind) {
			candidateSiteKinds, candidateErr := stringListField(candidate, candidatePath, "supportedSiteKinds", true)
			if candidateErr != nil {
				return nil, candidateErr
			}
			if !containsAll(providerSiteKinds, candidateSiteKinds) {
				return nil, fail(ErrContractConflict, candidatePath+".supportedSiteKinds", "issuer site kinds must be contained by provider %q", providerID)
			}
			if !containsAll(candidateSiteKinds, capabilitySiteKinds) {
				return nil, fail(ErrContractConflict, candidatePath+".supportedSiteKinds", "issuer site kinds must cover capability %q", requiredCapability)
			}
			if issuer != nil {
				return nil, fail(ErrContractConflict, "catalog.providers."+providerID+".certificateIssuers", "TLS capability %q has multiple compatible issuers", requiredCapability)
			}
			issuer = candidate
		}
	}
	if issuer == nil {
		return nil, fail(ErrContractConflict, "catalog.providers."+providerID+".certificateIssuers", "TLS capability %q has no compatible issuer", requiredCapability)
	}
	profileID, err := stringField(profile, "catalog.capabilities."+requiredCapability+".tlsProfile", "id")
	if err != nil {
		return nil, err
	}
	issuerID, err := stringField(issuer, "catalog.providers."+providerID+".certificateIssuers", "id")
	if err != nil {
		return nil, err
	}
	return map[string]any{"required": true, "mode": mode, "minVersion": requestedMinimum, "profileRef": profileID, "issuerRef": issuerID}, nil
}

func resolveRouteTLSMode(routeID, exposure, defaultMode string, capabilityProviders map[string]string) (string, string, error) {
	if exposure == "public" {
		switch defaultMode {
		case "internal":
			return "", "", fail(ErrProfileMismatch, "spec.routes."+routeID+".tls", "public route requires catalog-owned public TLS termination")
		case "public":
			return "terminate-at-edge", "public-tls", nil
		default:
			return "", "", fail(ErrProfileMismatch, "spec.routes."+routeID, "TLS-required route cannot use network TLS mode %q", defaultMode)
		}
	}
	if _, hasInternal := capabilityProviders["internal-pki"]; hasInternal {
		return "internal", "internal-pki", nil
	}
	switch defaultMode {
	case "internal":
		return "internal", "internal-pki", nil
	case "public":
		return "", "", fail(ErrProfileMismatch, "spec.routes."+routeID+".tls", "local HTTPS route requires resolved internal PKI when network TLS default is public")
	default:
		return "", "", fail(ErrProfileMismatch, "spec.routes."+routeID, "TLS-required route cannot use network TLS mode %q", defaultMode)
	}
}

func tlsVersionRank(version string) int {
	switch version {
	case "TLS1.3":
		return 13
	case "TLS1.2":
		return 12
	default:
		return 0
	}
}

func containsAll(values, required []string) bool {
	for _, value := range required {
		if !contains(values, value) {
			return false
		}
	}
	return true
}
