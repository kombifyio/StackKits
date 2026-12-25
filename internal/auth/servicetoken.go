// Package auth provides shared authentication primitives for the stackkit
// CLI and supporting libraries: the service-auth token vocabulary (header
// name, claim shape, default lifetime), the per-caller EdDSA signer and
// the EdDSA verifier for inbound service-to-service calls. A shared secret
// neither signs nor verifies here.
//
// Wire-format mirrors kombify-go-common/servicecall.IssueToken byte-for-byte
// so admin's tryServiceAuth verifier accepts our tokens. Kept inline (not
// pulled from go-common) because the public export carries only the go-common
// packages listed in scripts/public/go-common-v2-contract-projection.json, and
// servicecall is not one of them. Claim limits and the public key format follow
// go-common validateClaims and ParseCallerPublicKeys.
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
