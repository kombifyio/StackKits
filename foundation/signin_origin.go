package foundation

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
)

// Key-bound sign-in names (D-2026-12-16-06/-07, platform-6zhha5 decisions 1-3,
// D-2026-12-17-01). Every homelab signs in at one site on the dedicated
// sign-in parent domain (#ManagedSignInParentDomainV1, kombifyid.com). The site
// label is a pure function of the Authority's Ed25519 Owner public key, so the
// name is fixed for life at init and never follows an address change: services
// may move across custom domains, kombify.me names and *.lab.home without the
// passkey relying party (the Pocket ID host) changing.
//
// The derivation is shared verbatim by Go (this file), CUE
// (#KeyBoundSignInV1 in architecture_v2.cue) and kombify Me (slice 1 claim
// verification). It works offline: a local-only homelab derives and serves the
// same name at home without any call to kombify.
const (
	// SignInNameDerivationContext domain-separates the name hash from every
	// other use of the Owner key.
	SignInNameDerivationContext = "kombifyid-signin-name-v1"
	// SignInSiteLabelPrefix keeps the label starting with a letter.
	SignInSiteLabelPrefix = "h"
	// signInSiteDigestBytes is the truncated SHA-256 length (96 bits).
	signInSiteDigestBytes = 12
	// SignInOriginHostPrefix names the Pocket ID host of an expert-override
	// sign-in domain (the owner's own domain): id.<domain>, matching
	// #IdentityOriginV1. The key-bound kombifyid.com site carries no prefix:
	// it is itself the origin host, one level under kombifyid.com, where
	// Cloudflare Universal SSL (*.kombifyid.com) and the Me Worker route serve.
	SignInOriginHostPrefix = "id."
)

var (
	// ErrSignInOwnerKeyInvalid rejects a key that is not a raw 32-byte Ed25519
	// public key in the kombify Me wire format (43-char unpadded base64url).
	ErrSignInOwnerKeyInvalid = errors.New("foundation: sign-in owner key must be a 43-character unpadded base64url Ed25519 public key")

	signInOwnerKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	signInSiteLabel       = regexp.MustCompile(`^` + SignInSiteLabelPrefix + `[0-9a-f]{24}$`)
)

// EncodeSignInOwnerKey encodes a raw Ed25519 public key exactly like kombify Me
// enrollment (mereach.EncodeEnrollmentPublicKey): unpadded base64url.
func EncodeSignInOwnerKey(pub ed25519.PublicKey) (string, error) {
	if len(pub) != ed25519.PublicKeySize {
		return "", ErrSignInOwnerKeyInvalid
	}
	return base64.RawURLEncoding.EncodeToString(pub), nil
}

// DecodeSignInOwnerKey parses the 43-character unpadded base64url Owner key.
func DecodeSignInOwnerKey(encoded string) (ed25519.PublicKey, error) {
	if !signInOwnerKeyPattern.MatchString(encoded) {
		return nil, ErrSignInOwnerKeyInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, ErrSignInOwnerKeyInvalid
	}
	// Reject non-canonical encodings (trailing bits) so one key has one name.
	if base64.RawURLEncoding.EncodeToString(raw) != encoded {
		return nil, ErrSignInOwnerKeyInvalid
	}
	return ed25519.PublicKey(raw), nil
}

// SignInSiteForOwnerKey derives the homelab's sign-in site
// h<24 lowercase hex>.<ManagedSignInParentDomain> from the raw Owner key:
// hex(SHA-256(context || 0x00 || key)[:12]).
func SignInSiteForOwnerKey(pub ed25519.PublicKey) (string, error) {
	if len(pub) != ed25519.PublicKeySize {
		return "", ErrSignInOwnerKeyInvalid
	}
	h := sha256.New()
	h.Write([]byte(SignInNameDerivationContext))
	h.Write([]byte{0})
	h.Write(pub)
	sum := h.Sum(nil)
	return SignInSiteLabelPrefix + hex.EncodeToString(sum[:signInSiteDigestBytes]) + "." + ManagedSignInParentDomain, nil
}

// SignInOriginHostForOwnerKey is the Pocket ID host (passkey relying party) of
// the key-bound sign-in site: the site itself, h<24 hex>.kombifyid.com. A
// second level (id.h<24 hex>.kombifyid.com) would fall outside the zone's
// *.kombifyid.com edge certificate and its public suffix entry.
func SignInOriginHostForOwnerKey(pub ed25519.PublicKey) (string, error) {
	return SignInSiteForOwnerKey(pub)
}

// SignInSiteForEncodedOwnerKey derives the site from the Me wire-format key.
func SignInSiteForEncodedOwnerKey(encoded string) (string, error) {
	pub, err := DecodeSignInOwnerKey(encoded)
	if err != nil {
		return "", err
	}
	return SignInSiteForOwnerKey(pub)
}

// IsKeyBoundSignInSite reports whether host has the exact key-bound sign-in
// site shape (one h<24 hex> label directly under the sign-in parent domain).
func IsKeyBoundSignInSite(host string) bool {
	label, ok := strings.CutSuffix(strings.ToLower(host), "."+ManagedSignInParentDomain)
	return ok && signInSiteLabel.MatchString(label)
}

// IsManagedSignInName reports whether host is the sign-in parent domain or any
// name under it. Such names belong to the sign-in control path only: they never
// carry services, TinyAuth instances or service addresses.
func IsManagedSignInName(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	return host == ManagedSignInParentDomain || strings.HasSuffix(host, "."+ManagedSignInParentDomain)
}

// IsManagedAddressName reports whether host is the managed address parent
// domain (kombify.me) or a name under it.
func IsManagedAddressName(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	return host == ManagedAddressParentDomain || strings.HasSuffix(host, "."+ManagedAddressParentDomain)
}

// LANSignInGateSession is the route marker (#ResolvedServiceRouteV2.lanSignIn)
// of a forward-auth host that the primary zone's TinyAuth cannot serve: on the
// LAN listener the Access Gate alone decides it with its own per-host session
// (platform-ko3uj5 slice 3, D-2026-12-16-09).
const LANSignInGateSession = "gate-session"

// LANSignInGateReason classifies one LAN forward-auth host against the
// homelab's primary zone (network.domain.base, with the optional flat
// kombify.me subdomain prefix). It returns "" when the primary zone's TinyAuth
// serves the host (the host is under a private primary zone TinyAuth may
// carry), otherwise the reason the host takes the Access Gate session:
//
//   - "managed-address-flat-name": the zone is kombify.me itself (a flat
//     <prefix>-<service>.kombify.me layout); no TinyAuth ever sits there.
//   - "apex-or-single-host": the host is the primary zone itself.
//   - "single-label-zone": the primary zone has no private parent.
//   - "foreign-parent": the host is outside the primary zone, or the zone is
//     on the sign-in parent domain.
//
// TinyAuth keeps its session in a cookie on the parent domain of its own host,
// so binding a host outside that parent loops between sign-in domains (#1507).
func LANSignInGateReason(primaryZone, host string) string {
	primary := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(primaryZone)), ".")
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	switch {
	case primary == ManagedAddressParentDomain:
		return "managed-address-flat-name"
	case IsManagedSignInName(primary) || IsManagedSignInName(host):
		return "foreign-parent"
	case !strings.Contains(primary, "."):
		return "single-label-zone"
	case host == primary:
		return "apex-or-single-host"
	case strings.HasSuffix(host, "."+primary):
		return ""
	}
	return "foreign-parent"
}
