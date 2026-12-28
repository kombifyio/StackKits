package resolvedplan

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/kombifyio/stackkits/foundation"
)

var localOnlyChildZonePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.lab\.home$`)

// IsLocalOnlyChildZone reports a single-label child zone directly below
// lab.home reserved for a local-only joined server. Authority core hosts
// (id, base, auth, ca) are excluded so a child zone never collides with them.
func IsLocalOnlyChildZone(domain string) bool {
	lower := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if !localOnlyChildZonePattern.MatchString(lower) {
		return false
	}
	switch strings.TrimSuffix(lower, ".lab.home") {
	case "id", "base", "auth", "ca":
		return false
	default:
		return true
	}
}

// IsLocalOnlyZone reports lab.home or an isolated single-label child zone
// directly below lab.home.
func IsLocalOnlyZone(domain string) bool {
	lower := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	return lower == "lab.home" || IsLocalOnlyChildZone(lower)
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
	case lowerHost == "id.lab.home" || lowerHost == "lab.home" ||
		(strings.HasPrefix(lowerHost, "id.") && IsLocalOnlyChildZone(strings.TrimPrefix(lowerHost, "id."))):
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
