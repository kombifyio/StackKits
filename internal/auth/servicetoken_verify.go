package auth

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// clockSkewTolerance is the accepted difference between the caller's and this
// server's clock when iat is checked, as in go-common servicecall.
const clockSkewTolerance = 30 * time.Second

// VerifyOptions configures service-auth JWT verification for inbound calls.
type VerifyOptions struct {
	Target         string
	AllowedCallers []string
	Now            func() time.Time
	// CallerPublicKeys verifies EdDSA tokens by kid; each key speaks only for
	// its bound caller service (SERVICE_AUTH_ED25519_PUBLIC_KEYS).
	CallerPublicKeys map[string]CallerPublicKey
}

// VerifyServiceToken verifies a service-auth JWT minted by
// SignServiceTokenEd25519 or kombify-go-common/servicecall.IssueToken: EdDSA
// against the caller-bound public keys, and nothing else.
func VerifyServiceToken(token string, opts VerifyOptions) (*Claims, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("auth: service-auth token is empty")
	}
	target := strings.TrimSpace(opts.Target)
	if target == "" {
		return nil, fmt.Errorf("auth: target audience is empty")
	}

	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("auth: malformed service-auth token")
	}

	kid, err := verifyJWTHeader(parts[0])
	if err != nil {
		return nil, err
	}
	keyService, err := verifyEd25519Signature(parts[0]+"."+parts[1], parts[2], kid, opts.CallerPublicKeys)
	if err != nil {
		return nil, err
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("auth: decode claims: %w", err)
	}
	var claims Claims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, fmt.Errorf("auth: decode claims: %w", err)
	}
	if err := rejectRoleAssertion(payload); err != nil {
		return nil, err
	}

	expectedAud := "kombify-" + target
	if claims.Aud != expectedAud {
		return nil, fmt.Errorf("auth: invalid audience %q, want %q", claims.Aud, expectedAud)
	}
	if claims.Svc == "" {
		return nil, fmt.Errorf("auth: caller service claim is empty")
	}
	// The key, not the claim, names the caller.
	if !strings.EqualFold(claims.Svc, keyService) {
		return nil, fmt.Errorf("auth: signing key belongs to %q, not %q", keyService, claims.Svc)
	}
	if claims.Iss != "kombify-"+claims.Svc {
		return nil, fmt.Errorf("auth: issuer %q does not match caller %q", claims.Iss, claims.Svc)
	}
	if !callerAllowed(claims.Svc, opts.AllowedCallers) {
		return nil, fmt.Errorf("auth: caller %q is not allowed", claims.Svc)
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if err := validateLifetime(claims, nowFn()); err != nil {
		return nil, err
	}

	return &claims, nil
}

// validateLifetime applies the limits of go-common validateClaims: exp and iat
// are required, exp is after iat and at most DefaultTokenTTL later, so a key
// holder cannot mint a token that stays valid.
func validateLifetime(claims Claims, now time.Time) error {
	if claims.Exp <= 0 || claims.Iat <= 0 {
		return fmt.Errorf("auth: service-auth token needs exp and iat")
	}
	if claims.Exp <= claims.Iat || claims.Exp-claims.Iat > int64(DefaultTokenTTL/time.Second) {
		return fmt.Errorf("auth: service-auth token lifetime must be positive and at most %s", DefaultTokenTTL)
	}
	if now.Unix() > claims.Exp {
		return fmt.Errorf("auth: service-auth token expired")
	}
	if claims.Iat > now.Add(clockSkewTolerance).Unix() {
		return fmt.Errorf("auth: service-auth token issued in the future")
	}
	return nil
}

func rejectRoleAssertion(payload []byte) error {
	var claim struct {
		OnBehalfOf *struct {
			Roles []string `json:"roles"`
		} `json:"on_behalf_of"`
	}
	if err := json.Unmarshal(payload, &claim); err != nil {
		return fmt.Errorf("auth: decode claims: %w", err)
	}
	if claim.OnBehalfOf == nil {
		return nil
	}
	for _, role := range claim.OnBehalfOf.Roles {
		if strings.TrimSpace(role) != "" {
			return fmt.Errorf("auth: on_behalf_of role assertion")
		}
	}
	return nil
}

func verifyJWTHeader(encoded string) (kid string, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("auth: decode header: %w", err)
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return "", fmt.Errorf("auth: decode header: %w", err)
	}
	if header.Alg != "EdDSA" || header.Typ != "JWT" {
		return "", fmt.Errorf("auth: unsupported JWT header")
	}
	return header.Kid, nil
}

// verifyEd25519Signature checks an EdDSA signature against the key named by
// kid and returns the caller service that key is bound to.
func verifyEd25519Signature(signingInput, encodedSig, kid string, keys map[string]CallerPublicKey) (string, error) {
	caller, known := keys[kid]
	if !known || len(caller.Key) != ed25519.PublicKeySize {
		return "", fmt.Errorf("auth: unknown service-auth signing key")
	}
	sig, err := base64.RawURLEncoding.DecodeString(encodedSig)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return "", fmt.Errorf("auth: decode signature")
	}
	if !ed25519.Verify(caller.Key, []byte(signingInput), sig) {
		return "", fmt.Errorf("auth: invalid service-auth signature")
	}
	return caller.Service, nil
}

func callerAllowed(caller string, allowed []string) bool {
	for _, candidate := range allowed {
		if strings.TrimSpace(candidate) == caller {
			return true
		}
	}
	return false
}
