package mereach

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"

	"github.com/kombifyio/stackkits/foundation"
)

// Key-bound sign-in name (platform-ko3uj5 slice 2, D-2026-12-16-07,
// D-2026-12-17-01). The homelab's sign-in site on kombifyid.com is derived
// from the Authority's Ed25519 Owner public key, encoded exactly like the
// kombify Me enrollment key (43-character unpadded base64url, see
// EncodeEnrollmentPublicKey). The site is one label directly under
// kombifyid.com and is itself the Pocket ID origin host (the passkey relying
// party): Cloudflare Universal SSL and the Me Worker route cover exactly one
// level under the zone. Claiming the host at kombify Me proves possession of
// that key with the payload kombify Me verifies byte for byte
// (services/me/worker/src/signin/origin.ts signInClaimMessage):
//
//	"kombify-me-signin-v1\n<enrollment_id lowercase>\n<base>\n<signin_host>\n<public_key>\n<nonce>"
//
// Binding the enrollment, the base and the host means a signature is never
// replayed for another base, enrollment or host. Derivation and signing are
// pure and offline. A local-only homelab derives and serves the same name at
// home and never sends a claim.
const signInClaimSigningPrefix = "kombify-me-signin-v1"

var (
	// ErrSignInClaimInvalid rejects a malformed or non-verifying claim.
	ErrSignInClaimInvalid = errors.New("mereach: sign-in name claim is invalid")

	enrollmentIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// SignInName is the key-bound sign-in site of one homelab Authority.
type SignInName struct {
	// PublicKey is the Owner public key in the Me wire format.
	PublicKey string `json:"publicKey"`
	// Site is h<24 hex>.kombifyid.com.
	Site string `json:"site"`
	// OriginHost is the Pocket ID host (passkey relying party). For the
	// key-bound site it is the site itself: one level under kombifyid.com.
	OriginHost string `json:"originHost"`
}

// SignInNameClaim is one claim of the key-bound sign-in host for a kombify Me
// base by a key-bound enrollment.
type SignInNameClaim struct {
	// EnrollmentID is the kombify Me enrollment (UUID); it is signed lowercase.
	EnrollmentID string
	// Base is the kombify Me base name the host is served for.
	Base string
	// Host is the key-bound sign-in host h<24 hex>.kombifyid.com.
	Host string
	// PublicKey is the enrollment key in the Me wire format.
	PublicKey string
	// Nonce is the single-use kombify Me challenge (64 lowercase hex).
	Nonce string
}

// DeriveSignInName derives the immutable sign-in site from the Owner key. It
// performs no network call.
func DeriveSignInName(pub ed25519.PublicKey) (SignInName, error) {
	encoded, err := EncodeEnrollmentPublicKey(pub)
	if err != nil {
		return SignInName{}, err
	}
	site, err := foundation.SignInSiteForOwnerKey(pub)
	if err != nil {
		return SignInName{}, err
	}
	origin, err := foundation.SignInOriginHostForOwnerKey(pub)
	if err != nil {
		return SignInName{}, err
	}
	return SignInName{PublicKey: encoded, Site: site, OriginHost: origin}, nil
}

func signInClaimPayload(claim SignInNameClaim) (string, error) {
	host := claim.Host
	if host != strings.ToLower(host) || !foundation.IsKeyBoundSignInSite(host) {
		return "", ErrSignInClaimInvalid
	}
	if !enrollmentIDPattern.MatchString(claim.EnrollmentID) || !baseLabel.MatchString(claim.Base) ||
		!publicKeyB64URL.MatchString(claim.PublicKey) || !challengeNonceHex.MatchString(claim.Nonce) {
		return "", ErrSignInClaimInvalid
	}
	derived, err := foundation.SignInSiteForEncodedOwnerKey(claim.PublicKey)
	if err != nil || derived != host {
		// A key can only ever claim the one host it derives.
		return "", ErrSignInClaimInvalid
	}
	return strings.Join([]string{
		signInClaimSigningPrefix, strings.ToLower(claim.EnrollmentID), claim.Base, host, claim.PublicKey, claim.Nonce,
	}, "\n"), nil
}

// SignSignInNameClaim signs the proof of possession for claim with the Owner
// private key. claim.PublicKey is taken from the private key. It returns the
// 86-character unpadded base64url signature.
func SignSignInNameClaim(claim SignInNameClaim, privateKey ed25519.PrivateKey) (string, error) {
	if len(privateKey) != ed25519.PrivateKeySize {
		return "", errors.New("mereach: invalid Ed25519 private key")
	}
	publicKey, err := EncodeEnrollmentPublicKey(privateKey.Public().(ed25519.PublicKey))
	if err != nil {
		return "", err
	}
	claim.PublicKey = publicKey
	payload, err := signInClaimPayload(claim)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(ed25519.Sign(privateKey, []byte(payload)))
	if !signatureB64URL.MatchString(encoded) {
		return "", errors.New("mereach: encoded Ed25519 signature has unexpected format")
	}
	return encoded, nil
}

// VerifySignInNameClaim verifies a claim exactly as kombify Me does: the host
// is the one the key derives and the signature covers the domain-separated
// payload binding enrollment, base, host, key and nonce.
func VerifySignInNameClaim(claim SignInNameClaim, signature string) error {
	payload, err := signInClaimPayload(claim)
	if err != nil {
		return err
	}
	if !signatureB64URL.MatchString(signature) {
		return ErrSignInClaimInvalid
	}
	// Strict decoding refuses non-zero trailing bits, so one signature has
	// exactly one accepted encoding.
	sig, err := base64.RawURLEncoding.Strict().DecodeString(signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrSignInClaimInvalid
	}
	pub, err := foundation.DecodeSignInOwnerKey(claim.PublicKey)
	if err != nil || !ed25519.Verify(pub, []byte(payload), sig) {
		return ErrSignInClaimInvalid
	}
	return nil
}
