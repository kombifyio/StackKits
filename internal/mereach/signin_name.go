package mereach

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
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
	// PublicKey is the Owner key in the Me wire format.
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
// key. claim.PublicKey is taken from the signer. It returns the 86-character
// unpadded base64url signature.
func SignSignInNameClaim(claim SignInNameClaim, owner crypto.Signer) (string, error) {
	public, ok := owner.Public().(ed25519.PublicKey)
	if !ok {
		return "", errors.New("mereach: the Owner key is not an Ed25519 key")
	}
	publicKey, err := EncodeEnrollmentPublicKey(public)
	if err != nil {
		return "", err
	}
	claim.PublicKey = publicKey
	payload, err := signInClaimPayload(claim)
	if err != nil {
		return "", err
	}
	signature, err := owner.Sign(rand.Reader, []byte(payload), crypto.Hash(0))
	if err != nil {
		return "", fmt.Errorf("mereach: sign the sign-in name claim: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(signature)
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

// SignInOriginView is what kombify Me serves for the base on kombifyid.com.
type SignInOriginView struct {
	Base    string `json:"base"`
	Host    string `json:"signin_host"`
	Claimed bool   `json:"claimed"`
	Serving bool   `json:"serving"`
}

// SignInOrigin reads the base's claimed sign-in host back from kombify Me.
func (c Client) SignInOrigin(ctx context.Context) (SignInOriginView, error) {
	var view SignInOriginView
	if err := c.do(ctx, http.MethodGet, "/signin-origin", nil, &view); err != nil {
		return SignInOriginView{}, err
	}
	if view.Base != c.Registration.Base {
		return SignInOriginView{}, errors.New("mereach: kombify Me answered the sign-in host of another base")
	}
	return view, nil
}

// ErrNoKeyBoundEnrollment reports a registration from before key-bound
// enrollment: kombify Me lets only a key-bound one claim a sign-in name.
var ErrNoKeyBoundEnrollment = errors.New("mereach: this kombify Me registration has no key-bound enrollment; register the homelab again with 'stackkit reach registration enroll'")

// ClaimSignInName claims the homelab's key-bound sign-in host at kombify Me for
// this registration's base, so that the host resolves and leads through the
// base's tunnel to the remote listener. Tunnel mode must be on. The Owner key
// proves that the name is this homelab's; Me never receives it. A repeated
// claim of the same host repairs its records.
func (c Client) ClaimSignInName(ctx context.Context, owner crypto.Signer) (string, error) {
	public, ok := owner.Public().(ed25519.PublicKey)
	if !ok {
		return "", errors.New("mereach: the Owner key is not an Ed25519 key")
	}
	name, err := DeriveSignInName(public)
	if err != nil {
		return "", err
	}
	if c.Registration.EnrollmentID == "" {
		return "", ErrNoKeyBoundEnrollment
	}
	// The nonce is single-use. A claim whose answer was lost consumed it, so one
	// refused nonce is followed by one fresh challenge.
	for attempt := 0; ; attempt++ {
		err = c.claimSignInName(ctx, owner, name)
		var apiErr *APIError
		if attempt == 0 && errors.As(err, &apiErr) && apiErr.Code == "signin_nonce_invalid" {
			continue
		}
		if err != nil {
			return "", err
		}
		return name.OriginHost, nil
	}
}

func (c Client) claimSignInName(ctx context.Context, owner crypto.Signer, name SignInName) error {
	var challenge struct {
		Base  string `json:"base"`
		Host  string `json:"signin_host"`
		Nonce string `json:"nonce"`
	}
	if err := c.do(ctx, http.MethodPost, "/signin-origin/challenge", map[string]string{"public_key": name.PublicKey}, &challenge); err != nil {
		return err
	}
	if challenge.Base != c.Registration.Base || challenge.Host != name.OriginHost {
		return ErrSignInClaimInvalid
	}
	signature, err := SignSignInNameClaim(SignInNameClaim{
		EnrollmentID: c.Registration.EnrollmentID, Base: c.Registration.Base, Host: name.OriginHost, Nonce: challenge.Nonce,
	}, owner)
	if err != nil {
		return err
	}
	var claimed struct {
		Base string `json:"base"`
		Host string `json:"signin_host"`
	}
	if err := c.do(ctx, http.MethodPut, "/signin-origin", map[string]string{
		"public_key": name.PublicKey, "nonce": challenge.Nonce, "signature": signature,
	}, &claimed); err != nil {
		return err
	}
	if claimed.Base != c.Registration.Base || claimed.Host != name.OriginHost {
		return errors.New("mereach: kombify Me did not confirm the homelab's sign-in host")
	}
	return nil
}
