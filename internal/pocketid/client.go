// Package pocketid is a thin HTTP client for the PocketID admin API.
//
// API surface notes (verified against pocket-id/pocket-id v3.0.0 and v3.5.0,
// the two versions the catalog pins, and the upgrade guide at
// https://pocket-id.org/docs/setup/upgrade-to-v3):
//
//   - Auth header is `X-API-Key` (case-insensitive). PocketID does NOT use
//     `Authorization: Bearer`. Browser sessions, personal API keys and the
//     static API key are accepted by the same endpoints; the static key holds
//     every admin scope and none that act on an account.
//   - Bootstrap is solved by the `STATIC_API_KEY` env variable on the
//     PocketID container (PR #1229, ships in v2+). When set, PocketID accepts
//     that env value as a valid `X-API-Key` indefinitely. There is no
//     `/api/setup` endpoint and no first-run wizard exposed via the JSON API
//     in the WebAuthn-only line; the UI flow instead requires registering a
//     passkey through the browser.
//   - Health endpoint is `/healthz` (returns 204), NOT `/api/health`.
//   - v3 moved every administration route under `/api/admin/`: users
//     (`/api/admin/users`), user groups (`/api/admin/user-groups`), clients
//     (`/api/admin/clients`, the former `/api/oidc/clients`), application
//     configuration (`/api/admin/application-configuration`), custom claims
//     (`/api/admin/custom-claims`) and application assets
//     (`/api/admin/application-assets`). The public reads the sign-in and
//     consent pages use are `/api/application-configuration`,
//     `/api/application-assets/*` and `/api/clients/:id/logo`. The sign-in
//     endpoints (`/api/oidc/token`, `/api/oidc/userinfo`) did not move.
//   - Group membership is keyed by group ID, not name:
//     `PUT /api/admin/users/:id/user-groups` with `{"userGroupIds":[...]}`.
//     v3 reads the same set at `GET /api/admin/users/:id/groups`.
//   - `CreateUser` requires `firstName` plus a valid email if email is set.
//   - Client registration accepts `callbackURLs` (camelCase) and refuses a
//     plain `http://` callback that is not loopback unless
//     `ALLOW_INSECURE_CALLBACK_URLS=true`. The client secret is created in a
//     separate call: `POST /api/admin/clients/:id/secrets`. StackKits supplies
//     the secret value so it can place the same one-time response into owner
//     custody without depending on server-side generation.
//   - Errors are `application/problem+json`; the status codes this client
//     branches on (404, 409) are unchanged.
//
// Given those findings, BootstrapInitialAdmin is implemented as a
// verification call against `GET /api/admin/users` using the configured
// admin token. If the token works, bootstrap is considered already
// complete and we return ErrAlreadyBootstrapped (the canonical
// "static-api-key path is already provisioned" signal). Callers
// (Tasks 6-9) are expected to render the static API key into the
// PocketID container env at deploy time, so the fact that the token
// works is the bootstrap success criterion.
package pocketid

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	apiKeyHeader    = "X-API-Key"
	maxResponseSize = 1 << 20 // 1 MiB cap on response bodies
	healthzPath     = "/healthz"
)

// ErrAlreadyBootstrapped is returned by BootstrapInitialAdmin when PocketID
// already accepts the configured admin token (typically because the
// STATIC_API_KEY env var is set and the static admin user has been
// materialized on a previous call).
var ErrAlreadyBootstrapped = errors.New("pocketid: instance already bootstrapped")

// ErrAlreadyExists is returned by create-style methods (e.g. CreateUserGroup)
// when the resource is already present at the API. Callers can use errors.Is
// to detect this and treat it as success (idempotent semantics).
var ErrAlreadyExists = errors.New("pocketid: resource already exists")

// ErrNotFound identifies an exact PocketID resource lookup miss.
var ErrNotFound = errors.New("pocketid: resource not found")

// Client is a thin HTTP client for the PocketID admin API.
type Client struct {
	BaseURL    string
	AdminToken string
	HTTP       *http.Client
	// AuthorityLock serializes full-document application configuration writes
	// across distinct Client instances and processes. Without AuthorityLock,
	// writes are serialized only within a single Client instance; callers that
	// construct per-operation clients must supply AuthorityLock (or share one
	// Client) to prevent lost updates on PUT /api/application-configuration.
	AuthorityLock func(context.Context) (func(), error)
	writeGate     *configWriteGate
}

// NewClient creates a PocketID admin client. baseURL must NOT end in a slash;
// it is the public origin (e.g. "https://id.stack.local"). adminToken is the
// value rendered into the PocketID container as STATIC_API_KEY.
func NewClient(baseURL, adminToken string) *Client {
	return &Client{
		BaseURL:    baseURL,
		AdminToken: adminToken,
		HTTP:       &http.Client{Timeout: 30 * time.Second},
		writeGate:  newConfigWriteGate(),
	}
}

// WaitHealthy polls the PocketID `/healthz` endpoint until it returns 2xx
// or the context/timeout fires.
func (c *Client) WaitHealthy(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		if err := c.healthzOnce(ctx); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for pocketid healthy: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func (c *Client) healthzOnce(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+healthzPath, nil)
	if err != nil {
		return err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("pocketid healthz: status %d", resp.StatusCode)
	}
	return nil
}

// BootstrapInitialAdmin verifies that the configured AdminToken is accepted
// by PocketID. PocketID v2 has no /api/setup JSON endpoint; admin bootstrap
// is performed by setting STATIC_API_KEY on the container, after which the
// first authenticated request materializes a built-in "Static API User"
// admin. This method exercises that path and reports success or failure.
//
// The email/username/password parameters are accepted for API symmetry with
// the original Phase-1 plan but are ignored â€” they have no equivalent in the
// PocketID v2 setup flow. Callers should instead invoke CreateUser to
// provision the human owner account after this returns.
//
// Returns:
//   - ErrAlreadyBootstrapped when the token is already accepted (the normal
//     case once STATIC_API_KEY has been provisioned).
//   - A wrapped HTTP/network error otherwise.
//
// The plan-spec signature returned (adminToken string, err error). The
// returned token is always c.AdminToken on success â€” callers that need to
// persist a token should use the value they passed into NewClient.
func (c *Client) BootstrapInitialAdmin(ctx context.Context, _, _, _ string) (string, error) {
	if c.AdminToken == "" {
		return "", errors.New("pocketid: bootstrap requires AdminToken to be set " +
			"(provision STATIC_API_KEY on the PocketID container)")
	}
	// A trivial authenticated request: list users with limit=1.
	if err := c.do(ctx, http.MethodGet, "/api/admin/users?pagination[limit]=1", nil, nil); err != nil {
		return "", fmt.Errorf("verify admin token: %w", err)
	}
	return c.AdminToken, ErrAlreadyBootstrapped
}

// do executes a JSON request and decodes the response into out (if non-nil).
// Body may be nil for requests without a payload. Non-2xx responses are
// returned as errors that include the status code so callers can match them
// when needed.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.AdminToken != "" {
		req.Header.Set(apiKeyHeader, c.AdminToken)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("http: %w", err)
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
		return fmt.Errorf("decode response (%s %s): %w", method, path, err)
	}
	return nil
}

// HTTPError represents a non-2xx response from PocketID.
type HTTPError struct {
	StatusCode int
	Method     string
	Path       string
	Body       string
}

// Error implements error.
func (e *HTTPError) Error() string {
	return fmt.Sprintf("pocketid: %s %s -> %d: %s", e.Method, e.Path, e.StatusCode, e.Body)
}

// Unwrap exposes a lookup miss as ErrNotFound so callers can distinguish "this
// resource is gone" from "this resource answered something unexpected" on every
// endpoint, not only the ones that map the status explicitly.
func (e *HTTPError) Unwrap() error {
	if e.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	return nil
}
