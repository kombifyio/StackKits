// Package auth provides shared authentication primitives for the stackkit
// CLI and supporting libraries: the service-auth token vocabulary (header
// name, claim shape, default lifetime), the per-caller EdDSA signer and the
// HS256/EdDSA verifier for inbound service-to-service calls.
//
// The HS256 signer was removed with the dead SignServiceToken path: no
// production caller minted a token with it, and every caller now signs with
// its own Ed25519 key (SignServiceTokenEd25519) or through
// kombify-go-common/servicecall. The verifier still accepts HS256 tokens, so
// a deployment that keeps SERVICE_AUTH_SECRET keeps working.
//
// Wire-format mirrors kombify-go-common/servicecall.IssueToken byte-for-byte
// so admin's tryServiceAuth verifier accepts our tokens. Kept inline (not
// pulled from go-common) because servicekit cannot import go-common as a
// module without changing the repo's external-dependency posture.
package auth

import "time"

// HeaderServiceAuth is the HTTP header that carries the signed token.
// Must equal kombify-Administration's HEADER_SERVICE_AUTH constant.
const HeaderServiceAuth = "X-Kombify-Service-Auth"

// DefaultTokenTTL is the default expiry duration for a minted token.
// Short by design: replays are bounded to 5 minutes.
const DefaultTokenTTL = 5 * time.Minute

// Claims is the JSON shape inside the JWT payload. Kept minimal — admin
// only inspects iss/aud/iat/exp/svc.
type Claims struct {
	Iss       string `json:"iss"`
	Aud       string `json:"aud"`
	Iat       int64  `json:"iat"`
	Exp       int64  `json:"exp"`
	Svc       string `json:"svc"`
	RequestID string `json:"reqId,omitempty"`
}
