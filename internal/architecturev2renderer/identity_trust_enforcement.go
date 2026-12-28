package architecturev2renderer

import (
	"fmt"
	"strings"
)

// BasementIdentityTrustEnforcementPolicy is the finite secret-free verifier
// projection consumed by the Basement trust enforcer. It carries references
// and policy only; key bytes, credentials, endpoints, enrollment, issuance,
// provider lifecycle, and signing authority are intentionally absent.
type BasementIdentityTrustEnforcementPolicy struct {
	StackID   string                          `json:"stackId"`
	KitSlug   string                          `json:"kitSlug"`
	SiteRef   string                          `json:"siteRef"`
	Verifiers []BasementIdentityTrustVerifier `json:"verifiers"`
}

type BasementIdentityTrustVerifier struct {
	ID                            string   `json:"id"`
	Principal                     string   `json:"principal"`
	CredentialIssuerRef           string   `json:"issuerRef"`
	Issuer                        string   `json:"issuer"`
	Audiences                     []string `json:"audiences"`
	VerificationKeySetRef         string   `json:"verificationKeySetRef"`
	ProofOfPossessionRequired     bool     `json:"proofOfPossessionRequired"`
	RevocationMaxStalenessSeconds int      `json:"revocationMaxStalenessSeconds"`
	CredentialTTLSeconds          int      `json:"lifetimeSeconds"`
	SessionTTLSeconds             int      `json:"sessionTTLSeconds"`
}

// CloudIdentityTrustEnforcementPolicy is the closed secret-free policy for the
// Cloud trust enforcer. Issuers contains only StackKit-owned human/workload
// issuers; the external device issuer remains a verifier reference and can
// never become Cloud issuance or enrollment authority.
type CloudIdentityTrustEnforcementPolicy struct {
	StackID   string                       `json:"stackId"`
	KitSlug   string                       `json:"kitSlug"`
	SiteRef   string                       `json:"siteRef"`
	Issuers   []CloudIdentityTrustIssuer   `json:"issuers"`
	Verifiers []CloudIdentityTrustVerifier `json:"verifiers"`
}

type CloudIdentityTrustIssuer struct {
	ID                            string   `json:"id"`
	AuthorityRef                  string   `json:"authorityRef"`
	Principal                     string   `json:"principal"`
	Issuer                        string   `json:"issuer"`
	Audiences                     []string `json:"audiences"`
	VerificationKeySetRef         string   `json:"verificationKeySetRef"`
	ProofOfPossessionRequired     bool     `json:"proofOfPossessionRequired"`
	RevocationMaxStalenessSeconds int      `json:"revocationMaxStalenessSeconds"`
	CredentialTTLSeconds          int      `json:"lifetimeSeconds"`
	SessionTTLSeconds             int      `json:"sessionTTLSeconds"`
}

type CloudIdentityTrustVerifier struct {
	ID                            string   `json:"id"`
	Principal                     string   `json:"principal"`
	CredentialIssuerRef           string   `json:"issuerRef"`
	Issuer                        string   `json:"issuer"`
	Audiences                     []string `json:"audiences"`
	VerificationKeySetRef         string   `json:"verificationKeySetRef"`
	ProofOfPossessionRequired     bool     `json:"proofOfPossessionRequired"`
	RevocationMaxStalenessSeconds int      `json:"revocationMaxStalenessSeconds"`
}

func requireLogicalIdentityRef(value, path string) error {
	trimmed := strings.TrimSpace(value)
	lower := strings.ToLower(trimmed)
	if trimmed == "" || trimmed != value || len(value) > 512 || strings.ContainsAny(value, "\t\r\n/\\") || strings.Contains(lower, "://") || validSecretReference(lower) {
		return fail(ErrInvalidPlan, path, "must be a logical identity reference, never a URL, path, network location, or secret reference")
	}
	return nil
}

func requireStackInstanceURN(value, stackID, urnType, path string) error {
	prefix := "urn:stackkit:" + stackID + ":" + urnType + ":"
	if !strings.HasPrefix(value, prefix) || len(value) == len(prefix) {
		return fail(ErrInvalidPlan, path, "must be a resolved StackInstance-bound %s URN with prefix %q", urnType, prefix)
	}
	return requireLogicalIdentityRef(value, path)
}

func requireSortedStackInstanceURNs(values []string, stackID, urnType, path string) error {
	if len(values) == 0 {
		return fail(ErrInvalidPlan, path, "must be a present, sorted, non-empty resolved URN list")
	}
	previous := ""
	for index, value := range values {
		valuePath := fmt.Sprintf("%s[%d]", path, index)
		if err := requireStackInstanceURN(value, stackID, urnType, valuePath); err != nil {
			return err
		}
		if previous != "" && value <= previous {
			return fail(ErrInvalidPlan, valuePath, "URNs must be unique and sorted")
		}
		previous = value
	}
	return nil
}
