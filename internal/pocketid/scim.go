// Pocket ID v3.0.0 SCIM provisioning and OIDC Federated Client Credentials.
//
// Verified against pocket-id/pocket-id v3.0.0
// (commit f7e174fd528762cca9b3c0d0ff0014a170467d1d):
//
//   - backend/internal/scimsync/module.go RegisterRoutes mounts, under the
//     /api/admin prefix (backend/internal/bootstrap/router_bootstrap.go
//     groups every API module under /api):
//     GET    /api/admin/clients/:id/scim-service-provider  (by OIDC client)
//     POST   /api/admin/scim/service-provider              (201 on create)
//     PUT|PATCH /api/admin/scim/service-provider/:id
//     DELETE /api/admin/scim/service-provider/:id          (204)
//     POST   /api/admin/scim/service-provider/:id/sync     (200, empty body)
//     There is no list endpoint; ListSCIMServiceProviders composes the
//     paginated client list with the by-client read.
//   - backend/internal/scimsync/dto.go: ScimServiceProviderDTO exposes
//     hasToken instead of the token (the token never leaves the server on
//     readback); ScimServiceProviderCreateDTO is
//     {endpoint, token *string, clientId, skipCertVerify, disabled}.
//     The token pointer is the retention contract: omitted keeps the stored
//     token, "" removes it, a value replaces it (service.go
//     UpdateServiceProvider; a changed endpoint with an omitted token is
//     refused while a token is stored).
//   - backend/internal/dto/oidc_dto.go ClientCredentialsDto carries
//     credentials.federatedIdentities ([]ClientFederatedIdentityDto:
//     {issuer, subject?, audience?, jwks?, publicKeys?, replayProtection})
//     on the client create/update DTOs served at /api/admin/clients
//     (backend/internal/oidc/module.go); the stored shape is
//     model.ClientFederatedIdentity in backend/internal/model/client.go.
//     client_service.go refuses both JWKS and publicKeys together and an
//     empty publicKeys list without a JWKS URL.
//
// Federated operations call the Pocket ID v3 admin client routes
// (/api/admin/clients...) directly through doNoRedirect below; they must
// never delegate to the pre-cutover v2 helpers (GetOIDCClient /
// UpdateOIDCClient / RegisterOIDCClient), which on origin/main still hit
// /api/oidc/clients. This file intentionally depends only on Client
// fields and shared types that already exist on pristine origin/main
// (BaseURL, AdminToken, HTTP, apiKeyHeader, maxResponseSize, HTTPError,
// ErrNotFound, OIDCClient, OIDCClientCredentials, RegisterClientRequest),
// so it compiles and passes tests there ahead of the v3 cutover in
// client.go; all SCIM and federated routes here are v3-only.
//
// Errors returned here never carry a response body or a token value:
// HTTPError is reduced to its status code so a server problem document (or
// a misbehaving proxy) cannot echo a bearer token into an error string.
package pocketid

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"unicode"
)

// maxSCIMClientPages bounds ListSCIMServiceProviders pagination: a server
// claiming more pages than this, or a page sequence that stops making
// progress, fails closed instead of looping indefinitely.
const maxSCIMClientPages = 100

// SCIMServiceProvider is the readback DTO (ScimServiceProviderDTO). The
// stored token is never returned; HasToken reports whether one is set.
type SCIMServiceProvider struct {
	ID             string  `json:"id"`
	Endpoint       string  `json:"endpoint"`
	HasToken       bool    `json:"hasToken"`
	SkipCertVerify bool    `json:"skipCertVerify"`
	Disabled       bool    `json:"disabled"`
	LastSyncedAt   *string `json:"lastSyncedAt,omitempty"`
	CreatedAt      string  `json:"createdAt"`
}

// SCIMServiceProviderRequest is the create/update DTO
// (ScimServiceProviderCreateDTO). Token is a pointer on purpose: nil omits
// the field (create: no token; update: keep the stored token), a pointer to
// "" removes the stored token, any other value sets it.
type SCIMServiceProviderRequest struct {
	Endpoint       string  `json:"endpoint"`
	Token          *string `json:"token,omitempty"`
	ClientID       string  `json:"clientId"`
	SkipCertVerify bool    `json:"skipCertVerify"`
	Disabled       bool    `json:"disabled"`
}

// FederatedIdentity is one credentials.federatedIdentities entry
// (ClientFederatedIdentityDto). Empty Subject defaults to the client ID
// and empty Audience to the server base URL at authentication time; empty
// JWKS with no PublicKeys derives <issuer>/.well-known/jwks.json.
type FederatedIdentity struct {
	Issuer           string            `json:"issuer"`
	Subject          string            `json:"subject,omitempty"`
	Audience         string            `json:"audience,omitempty"`
	JWKS             string            `json:"jwks,omitempty"`
	PublicKeys       []json.RawMessage `json:"publicKeys,omitempty"`
	ReplayProtection bool              `json:"replayProtection"`
}

// GetSCIMServiceProviderByClient reads the single provider bound to one
// OIDC client: GET /api/admin/clients/:id/scim-service-provider.
func (c *Client) GetSCIMServiceProviderByClient(ctx context.Context, clientID string) (*SCIMServiceProvider, error) {
	clientID, err := validSCIMClientID(clientID)
	if err != nil {
		return nil, err
	}
	var provider SCIMServiceProvider
	path := "/api/admin/clients/" + url.PathEscape(clientID) + "/scim-service-provider"
	if err := c.doNoRedirect(ctx, http.MethodGet, path, nil, &provider); err != nil {
		return nil, scimError("get SCIM service provider", err)
	}
	if provider.ID == "" {
		return nil, errors.New("get SCIM service provider: PocketID returned no provider id")
	}
	return &provider, nil
}

// ListSCIMServiceProviders returns every client's SCIM provider. Pocket ID
// v3.0.0 has no provider list route, so this composes the verified
// paginated client list (GET /api/admin/clients, dto.Paginated) with the
// by-client read, skipping clients without a provider. Pagination mirrors
// ListUsers: a changing collection fails closed.
func (c *Client) ListSCIMServiceProviders(ctx context.Context) ([]SCIMServiceProvider, error) {
	result := make([]SCIMServiceProvider, 0)
	seen := make(map[string]struct{})
	var expectedTotal int64 = -1
	for page := 1; ; page++ {
		if page > maxSCIMClientPages {
			return nil, fmt.Errorf("list SCIM service providers: pagination exceeds the maximum of %d pages", maxSCIMClientPages)
		}
		var response struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
			Pagination struct {
				CurrentPage int   `json:"currentPage"`
				TotalPages  int   `json:"totalPages"`
				TotalItems  int64 `json:"totalItems"`
			} `json:"pagination"`
		}
		path := fmt.Sprintf("/api/admin/clients?pagination%%5Blimit%%5D=100&pagination%%5Bpage%%5D=%d", page)
		if err := c.doNoRedirect(ctx, http.MethodGet, path, nil, &response); err != nil {
			return nil, scimError("list SCIM service providers", err)
		}
		pagination := response.Pagination
		if pagination.CurrentPage != page || pagination.TotalPages < page || pagination.TotalItems < 0 {
			return nil, errors.New("list SCIM service providers: invalid pagination response")
		}
		if pagination.TotalPages > maxSCIMClientPages {
			return nil, fmt.Errorf("list SCIM service providers: pagination claims %d pages, more than the maximum of %d", pagination.TotalPages, maxSCIMClientPages)
		}
		if expectedTotal == -1 {
			expectedTotal = pagination.TotalItems
		}
		if expectedTotal != pagination.TotalItems {
			return nil, errors.New("list SCIM service providers: client collection changed during pagination")
		}
		newUnique := 0
		for _, client := range response.Data {
			if client.ID == "" {
				return nil, errors.New("list SCIM service providers: client without id in paginated response")
			}
			if _, duplicate := seen[client.ID]; duplicate {
				continue
			}
			seen[client.ID] = struct{}{}
			newUnique++
			provider, err := c.GetSCIMServiceProviderByClient(ctx, client.ID)
			if err != nil {
				if errors.Is(err, ErrNotFound) {
					continue
				}
				return nil, err
			}
			result = append(result, *provider)
		}
		if page == pagination.TotalPages {
			// Final claimed page: an empty page here is a clean stop
			// only when totalItems agrees (e.g. a collection with no
			// clients at all). If totalItems claims more unique clients
			// than were observed, pagination stopped early (empty or
			// duplicate final page) and must fail closed.
			if expectedTotal > 0 && int64(len(seen)) < expectedTotal {
				return nil, fmt.Errorf("list SCIM service providers: incomplete client pagination: received %d unique clients, expected %d", len(seen), expectedTotal)
			}
			return result, nil
		}
		if len(response.Data) == 0 || newUnique == 0 {
			// The server claims further pages but this page contributed
			// nothing new: the collection is shifting or the server is
			// looping. Fail closed rather than loop forever or silently
			// drop the pages it claims exist.
			return nil, errors.New("list SCIM service providers: pagination returned no new clients before the final page")
		}
	}
}

// CreateSCIMServiceProvider creates a provider:
// POST /api/admin/scim/service-provider.
func (c *Client) CreateSCIMServiceProvider(ctx context.Context, req SCIMServiceProviderRequest) (*SCIMServiceProvider, error) {
	req, err := validateSCIMRequest(req)
	if err != nil {
		return nil, err
	}
	var provider SCIMServiceProvider
	if err := c.doNoRedirect(ctx, http.MethodPost, "/api/admin/scim/service-provider", req, &provider); err != nil {
		return nil, scimError("create SCIM service provider", err)
	}
	if provider.ID == "" {
		return nil, errors.New("create SCIM service provider: PocketID returned no provider id")
	}
	return &provider, nil
}

// UpdateSCIMServiceProvider replaces a provider:
// PUT /api/admin/scim/service-provider/:id with the full DTO. An omitted
// Token keeps the stored token; Pocket ID refuses an endpoint change with
// an omitted token while one is stored.
func (c *Client) UpdateSCIMServiceProvider(ctx context.Context, id string, req SCIMServiceProviderRequest) (*SCIMServiceProvider, error) {
	id, err := validSCIMID(id, "update SCIM service provider: id is invalid")
	if err != nil {
		return nil, err
	}
	req, err = validateSCIMRequest(req)
	if err != nil {
		return nil, err
	}
	var provider SCIMServiceProvider
	path := "/api/admin/scim/service-provider/" + url.PathEscape(id)
	if err := c.doNoRedirect(ctx, http.MethodPut, path, req, &provider); err != nil {
		return nil, scimError("update SCIM service provider", err)
	}
	if provider.ID == "" {
		return nil, errors.New("update SCIM service provider: PocketID returned no provider id")
	}
	return &provider, nil
}

// DeleteSCIMServiceProvider removes a provider:
// DELETE /api/admin/scim/service-provider/:id.
func (c *Client) DeleteSCIMServiceProvider(ctx context.Context, id string) error {
	id, err := validSCIMID(id, "delete SCIM service provider: id is invalid")
	if err != nil {
		return err
	}
	path := "/api/admin/scim/service-provider/" + url.PathEscape(id)
	if err := c.doNoRedirect(ctx, http.MethodDelete, path, nil, nil); err != nil {
		return scimError("delete SCIM service provider", err)
	}
	return nil
}

// SyncSCIMServiceProvider triggers a sync:
// POST /api/admin/scim/service-provider/:id/sync (200, empty body). A
// disabled provider is refused by Pocket ID.
func (c *Client) SyncSCIMServiceProvider(ctx context.Context, id string) error {
	id, err := validSCIMID(id, "sync SCIM service provider: id is invalid")
	if err != nil {
		return err
	}
	path := "/api/admin/scim/service-provider/" + url.PathEscape(id) + "/sync"
	if err := c.doNoRedirect(ctx, http.MethodPost, path, nil, nil); err != nil {
		return scimError("sync SCIM service provider", err)
	}
	return nil
}

// EnsureSCIMServiceProvider is the idempotent upsert keyed by the OIDC
// client (desired.ClientID) plus endpoint: it creates the provider when
// the client has none, updates it only when a visible field differs, and
// otherwise returns the existing provider untouched.
//
// Token handling follows the upstream pointer contract. Because readback
// only reports hasToken, a supplied non-empty token cannot be compared
// with the stored one and is therefore always (re)applied; pass Token nil
// to preserve the stored token (no token field is sent and an unchanged
// provider is not written), or a pointer to "" to remove it. Changing the
// endpoint while omitting the token is refused locally (mirroring Pocket
// ID) instead of sending a write it would reject.
func (c *Client) EnsureSCIMServiceProvider(ctx context.Context, desired SCIMServiceProviderRequest) (*SCIMServiceProvider, error) {
	desired, err := validateSCIMRequest(desired)
	if err != nil {
		return nil, err
	}
	existing, err := c.GetSCIMServiceProviderByClient(ctx, desired.ClientID)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		return c.CreateSCIMServiceProvider(ctx, desired)
	}
	tokenChange := false
	if desired.Token != nil {
		tokenChange = *desired.Token != "" || existing.HasToken
	}
	changed := desired.Endpoint != existing.Endpoint ||
		desired.SkipCertVerify != existing.SkipCertVerify ||
		desired.Disabled != existing.Disabled ||
		tokenChange
	if !changed {
		return existing, nil
	}
	if desired.Token == nil && existing.HasToken && desired.Endpoint != existing.Endpoint {
		return nil, errors.New("ensure SCIM service provider: token is required when the endpoint changes")
	}
	return c.UpdateSCIMServiceProvider(ctx, existing.ID, desired)
}

// readOnlyClientKeys are response-only fields of the Pocket ID v3 client
// DTOs (dto.ClientDto / ClientWithAllowedUserGroupsDto / ClientCreatedDto
// at f7e174fd528762cca9b3c0d0ff0014a170467d1d) that are not part of the
// ClientUpdateDto accepted by PUT /api/admin/clients/:id. Upstream binds
// JSON with encoding/json semantics, which ignore unknown fields, but we
// strip these anyway so the update payload carries only writable fields.
var readOnlyClientKeys = []string{
	"id", "clientType", "pkceSupported", "allowedUserGroups", "createdSecret", "createdAt", "updatedAt",
}

// ConfigureOIDCClientFederatedCredentials replaces the client's
// credentials.federatedIdentities through the Pocket ID v3 admin routes
// directly: GET /api/admin/clients/:id into a raw map, rewrite only the
// credentials, then PUT /api/admin/clients/:id. The raw map preserves
// every other v3 field exactly as returned (notes, backchannelLogoutURL,
// tokenSigningAlg, claimMappingPolicyId, disabled, callbackURLs, isPublic
// and any field this client does not model yet) instead of round-tripping
// through a typed settings struct that would silently drop them. Only the
// read-only response keys above (and credentials.secrets, which v3 manages
// through its own endpoints) are removed. Client secrets live on their own
// endpoint and are untouched. A nil list clears all federated identities.
// The effective identities in the PUT response are compared field by field
// against the requested set; any mismatch on issuer, subject, audience,
// jwks, publicKeys or replayProtection fails closed.
func (c *Client) ConfigureOIDCClientFederatedCredentials(ctx context.Context, clientID string, identities []FederatedIdentity) (*OIDCClient, error) {
	normalized, err := normalizedFederatedIdentities(identities)
	if err != nil {
		return nil, err
	}
	clientID, err = validSCIMClientID(clientID)
	if err != nil {
		return nil, err
	}
	path := "/api/admin/clients/" + url.PathEscape(clientID)
	var raw map[string]json.RawMessage
	if err := c.doNoRedirect(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return nil, scimError("configure federated credentials: read oidc client", err)
	}
	if raw == nil {
		return nil, errors.New("pocketid: get oidc client returned empty object")
	}
	credentials := make(map[string]json.RawMessage)
	if credRaw, ok := raw["credentials"]; ok && !bytes.Equal(bytes.TrimSpace(credRaw), []byte("null")) {
		var existing map[string]json.RawMessage
		if err := json.Unmarshal(credRaw, &existing); err != nil {
			return nil, errors.New("configure federated credentials: existing credentials cannot be decoded")
		}
		for key, value := range existing {
			if key != "secrets" {
				credentials[key] = value
			}
		}
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return nil, errors.New("configure federated credentials: identity cannot be encoded")
	}
	credentials["federatedIdentities"] = json.RawMessage(encoded)
	encodedCredentials, err := json.Marshal(credentials)
	if err != nil {
		return nil, errors.New("configure federated credentials: existing credentials cannot be encoded")
	}
	raw["credentials"] = json.RawMessage(encodedCredentials)
	for _, key := range readOnlyClientKeys {
		delete(raw, key)
	}
	var updated OIDCClient
	if err := c.doNoRedirect(ctx, http.MethodPut, path, raw, &updated); err != nil {
		return nil, scimError("configure federated credentials: update oidc client", err)
	}
	readback, err := FederatedIdentitiesFromCredentials(updated.Credentials)
	if err != nil || !federatedIdentitiesEqual(normalized, readback) {
		return nil, errors.New("configure federated credentials: PocketID readback differs from the configured identities")
	}
	return &updated, nil
}

// CreateFederatedOIDCClient registers a client with the given federated
// identities preset on credentials before creation, calling the Pocket ID
// v3 route POST /api/admin/clients directly (never the pre-cutover v2
// RegisterOIDCClient, which on origin/main hits /api/oidc/clients).
// Errors are status-only via scimError. Secret creation for confidential
// clients is intentionally not delegated here; callers that need a secret
// use the dedicated v3 secret endpoint through the client helper.
func (c *Client) CreateFederatedOIDCClient(ctx context.Context, req RegisterClientRequest, identities []FederatedIdentity) (*OIDCClient, error) {
	credentials, err := federatedCredentials(identities)
	if err != nil {
		return nil, err
	}
	req.Credentials = credentials
	var client OIDCClient
	if err := c.doNoRedirect(ctx, http.MethodPost, "/api/admin/clients", req, &client); err != nil {
		return nil, scimError("create federated oidc client", err)
	}
	return &client, nil
}

// FederatedIdentitiesFromCredentials decodes the typed identities stored
// on an OIDCClientCredentials value.
func FederatedIdentitiesFromCredentials(credentials OIDCClientCredentials) ([]FederatedIdentity, error) {
	identities := make([]FederatedIdentity, 0, len(credentials.FederatedIdentities))
	for _, raw := range credentials.FederatedIdentities {
		var identity FederatedIdentity
		if err := json.Unmarshal(raw, &identity); err != nil {
			return nil, errors.New("decode federated identity: malformed entry")
		}
		identities = append(identities, identity)
	}
	return identities, nil
}

func federatedCredentials(identities []FederatedIdentity) (OIDCClientCredentials, error) {
	normalized, err := normalizedFederatedIdentities(identities)
	if err != nil {
		return OIDCClientCredentials{}, err
	}
	raw := make([]json.RawMessage, 0, len(normalized))
	for _, identity := range normalized {
		encoded, err := json.Marshal(identity)
		if err != nil {
			return OIDCClientCredentials{}, errors.New("federated credentials: identity cannot be encoded")
		}
		raw = append(raw, encoded)
	}
	return OIDCClientCredentials{FederatedIdentities: raw}, nil
}

// normalizedFederatedIdentities validates every identity and returns the
// normalized set that is actually sent to Pocket ID.
func normalizedFederatedIdentities(identities []FederatedIdentity) ([]FederatedIdentity, error) {
	normalized := make([]FederatedIdentity, 0, len(identities))
	seenIssuers := map[string]bool{}
	for _, identity := range identities {
		validated, err := validateFederatedIdentity(identity)
		if err != nil {
			return nil, err
		}
		if seenIssuers[validated.Issuer] {
			return nil, errors.New("federated credentials: issuer is repeated")
		}
		seenIssuers[validated.Issuer] = true
		normalized = append(normalized, validated)
	}
	return normalized, nil
}

// federatedIdentitiesEqual compares the requested set with the effective
// set returned by Pocket ID, matching entries as a set and comparing every
// field (issuer, subject, audience, jwks, publicKeys semantically, and
// replayProtection) after trimming whitespace.
func federatedIdentitiesEqual(want, got []FederatedIdentity) bool {
	if len(want) != len(got) {
		return false
	}
	used := make([]bool, len(got))
outer:
	for _, wanted := range want {
		for i, candidate := range got {
			if !used[i] && federatedIdentityEqual(wanted, candidate) {
				used[i] = true
				continue outer
			}
		}
		return false
	}
	return true
}

func federatedIdentityEqual(a, b FederatedIdentity) bool {
	if strings.TrimSpace(a.Issuer) != strings.TrimSpace(b.Issuer) ||
		strings.TrimSpace(a.Subject) != strings.TrimSpace(b.Subject) ||
		strings.TrimSpace(a.Audience) != strings.TrimSpace(b.Audience) ||
		strings.TrimSpace(a.JWKS) != strings.TrimSpace(b.JWKS) ||
		a.ReplayProtection != b.ReplayProtection ||
		len(a.PublicKeys) != len(b.PublicKeys) {
		return false
	}
	for i := range a.PublicKeys {
		if !rawJSONEqual(a.PublicKeys[i], b.PublicKeys[i]) {
			return false
		}
	}
	return true
}

// rawJSONEqual compares two JSON values semantically (object key order and
// whitespace do not matter).
func rawJSONEqual(a, b json.RawMessage) bool {
	var aValue, bValue any
	if err := json.Unmarshal(a, &aValue); err != nil {
		return false
	}
	if err := json.Unmarshal(b, &bValue); err != nil {
		return false
	}
	aEncoded, err := json.Marshal(aValue)
	if err != nil {
		return false
	}
	bEncoded, err := json.Marshal(bValue)
	if err != nil {
		return false
	}
	return bytes.Equal(aEncoded, bEncoded)
}

func validateFederatedIdentity(identity FederatedIdentity) (FederatedIdentity, error) {
	identity.Issuer = strings.TrimSpace(identity.Issuer)
	identity.Subject = strings.TrimSpace(identity.Subject)
	identity.Audience = strings.TrimSpace(identity.Audience)
	identity.JWKS = strings.TrimSpace(identity.JWKS)
	if identity.Issuer == "" {
		return identity, errors.New("federated credentials: issuer is required")
	}
	if _, err := validSCIMEndpoint(identity.Issuer); err != nil {
		return identity, errors.New("federated credentials: issuer must be an https URL (http only on loopback)")
	}
	for _, field := range []string{identity.Subject, identity.Audience} {
		if strings.ContainsFunc(field, unicode.IsSpace) || strings.ContainsFunc(field, unicode.IsControl) {
			return identity, errors.New("federated credentials: subject and audience must not contain whitespace")
		}
	}
	if identity.JWKS != "" {
		if _, err := validSCIMEndpoint(identity.JWKS); err != nil {
			return identity, errors.New("federated credentials: jwks must be an https URL (http only on loopback)")
		}
	}
	if len(identity.PublicKeys) > 0 && identity.JWKS != "" {
		return identity, errors.New("federated credentials: publicKeys and jwks are mutually exclusive")
	}
	if identity.PublicKeys != nil && len(identity.PublicKeys) == 0 && identity.JWKS == "" {
		return identity, errors.New("federated credentials: at least one public key is required without a jwks URL")
	}
	for _, key := range identity.PublicKeys {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(key, &object); err != nil || len(object) == 0 {
			return identity, errors.New("federated credentials: public key is not a JSON object")
		}
	}
	return identity, nil
}

func validateSCIMRequest(req SCIMServiceProviderRequest) (SCIMServiceProviderRequest, error) {
	req.Endpoint = strings.TrimSpace(req.Endpoint)
	req.ClientID = strings.TrimSpace(req.ClientID)
	if req.ClientID == "" || strings.ContainsAny(req.ClientID, "/?#") || strings.ContainsFunc(req.ClientID, unicode.IsSpace) {
		return req, errors.New("scim service provider: clientId is invalid")
	}
	endpoint, err := validSCIMEndpoint(req.Endpoint)
	if err != nil {
		return req, err
	}
	req.Endpoint = endpoint
	if req.Token != nil && strings.ContainsFunc(*req.Token, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return req, errors.New("scim service provider: token must not contain whitespace or control characters")
	}
	return req, nil
}

// validSCIMEndpoint enforces the same transport rule Pocket ID applies to
// client callbacks (client.go header notes): https anywhere, plain http
// only on loopback. Userinfo, query and fragment are refused so an
// endpoint can never smuggle credentials or parameters into logs, errors
// or the downstream sync request. Cloud metadata (169.254.0.0/16),
// link-local (fe80::/10) and unspecified (0.0.0.0, ::) IP literals are
// refused under every scheme.
//
// Scope: this is client-side URL hygiene only. Hostnames are not resolved
// here (a name can still resolve to a private or link-local address, and
// DNS can rebind between check and use); Pocket ID's own runtime enforces
// outbound network / SSRF policy for syncs on the homelab host. It returns
// the trimmed endpoint.
func validSCIMEndpoint(raw string) (string, error) {
	if raw == "" || strings.ContainsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return "", errors.New("scim service provider: endpoint is invalid")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.RawFragment != "" {
		return "", errors.New("scim service provider: endpoint is invalid")
	}
	if isLinkLocalOrUnspecifiedHost(parsed.Hostname()) {
		return "", errors.New("scim service provider: endpoint must not be a link-local, cloud-metadata or unspecified address")
	}
	switch parsed.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost(parsed.Hostname()) {
			return "", errors.New("scim service provider: endpoint must use https (http only on loopback)")
		}
	default:
		return "", errors.New("scim service provider: endpoint must use https (http only on loopback)")
	}
	return raw, nil
}

// isLinkLocalOrUnspecifiedHost reports whether host is an IP literal in
// 169.254.0.0/16 (IPv4 link-local, which includes cloud metadata
// endpoints such as 169.254.169.254), fe80::/10 (IPv6 link-local), or an
// unspecified address (0.0.0.0 / ::). IsLinkLocalUnicast covers the first
// two and IsUnspecified the last; the explicit CIDR checks keep the
// intent readable.
func isLinkLocalOrUnspecifiedHost(host string) bool {
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	for _, cidr := range []string{"169.254.0.0/16", "fe80::/10"} {
		if _, network, err := net.ParseCIDR(cidr); err == nil && network.Contains(ip) {
			return true
		}
	}
	return false
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validSCIMClientID(clientID string) (string, error) {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" || strings.ContainsAny(clientID, "/?#") || strings.ContainsFunc(clientID, unicode.IsSpace) {
		return "", errors.New("scim service provider: clientId is invalid")
	}
	return clientID, nil
}

func validSCIMID(id, message string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, "/?#") || strings.ContainsFunc(id, unicode.IsSpace) {
		return "", errors.New(message)
	}
	return id, nil
}

// doNoRedirect executes a JSON request like the shared client helper but
// refuses every redirect: the cloned HTTP client returns
// http.ErrUseLastResponse, so a 3xx answer surfaces immediately as an
// *HTTPError carrying that status instead of being followed (a followed
// redirect could forward X-API-KEY, or the SCIM token in a request body,
// to a different origin). Headers, the 1 MiB response cap and the
// status-only error reduction through scimError match c.do. Every caller
// in this file must pass the returned error through scimError so a
// response body echoed by the server never reaches an error string.
func (c *Client) doNoRedirect(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return errors.New("marshal request")
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return errors.New("build request")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.AdminToken != "" {
		req.Header.Set(apiKeyHeader, c.AdminToken)
	}
	req.Header.Set("Accept", "application/json")

	httpClient := http.DefaultClient
	if c.HTTP != nil {
		httpClient = c.HTTP
	}
	clone := *httpClient
	clone.Jar = nil
	clone.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := clone.Do(req)
	if err != nil {
		return errors.New("http request failed")
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))

	if resp.StatusCode/100 != 2 {
		return &HTTPError{
			StatusCode: resp.StatusCode,
			Method:     method,
			Path:       path,
			Body:       string(respBody),
		}
	}

	if out == nil || len(respBody) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return errors.New("decode response")
	}
	return nil
}

// scimError reduces failures from doNoRedirect to a secret-free error: HTTPError
// (whose Body is the raw server document) becomes a status-only message,
// a 404 keeps matching ErrNotFound, and any other failure drops the
// underlying error text entirely.
func scimError(operation string, err error) error {
	var httpErr *HTTPError
	if errors.As(err, &httpErr) {
		if httpErr.StatusCode == http.StatusNotFound {
			return fmt.Errorf("%s: %w", operation, ErrNotFound)
		}
		return fmt.Errorf("%s: PocketID answered HTTP %d", operation, httpErr.StatusCode)
	}
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("%s: %w", operation, ErrNotFound)
	}
	return fmt.Errorf("%s: PocketID request failed", operation)
}
