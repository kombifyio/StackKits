package pocketid

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// RegisterClientRequest is the payload for RegisterOIDCClient.
type RegisterClientRequest struct {
	Description                         string                `json:"description,omitempty"`
	RequiresPushedAuthorizationRequests bool                  `json:"requiresPushedAuthorizationRequests,omitempty"`
	SkipConsent                         bool                  `json:"skipConsent,omitempty"`
	HasLogo                             bool                  `json:"hasLogo,omitempty"`
	HasDarkLogo                         bool                  `json:"hasDarkLogo,omitempty"`
	AccessTokenDurationMinutes          int64                 `json:"accessTokenDurationMinutes,omitempty"`
	RefreshTokenDurationMinutes         int64                 `json:"refreshTokenDurationMinutes,omitempty"`
	RequiresReauthentication            bool                  `json:"requiresReauthentication"`
	ID                                  string                `json:"id,omitempty"`
	Name                                string                `json:"name"`
	CallbackURLs                        []string              `json:"callbackURLs"`
	IsPublic                            bool                  `json:"isPublic"`
	PkceEnabled                         bool                  `json:"pkceEnabled,omitempty"`
	IsGroupRestricted                   bool                  `json:"isGroupRestricted"`
	LogoutCallbackURLs                  []string              `json:"logoutCallbackURLs"`
	LaunchURL                           *string               `json:"launchURL"`
	Credentials                         OIDCClientCredentials `json:"credentials"`
}

type OIDCClientCredentials struct {
	FederatedIdentities []json.RawMessage `json:"federatedIdentities"`
}

// OIDCClient describes a registered OIDC client. Secret is only populated
// after CreateClientSecret returns.
type OIDCClient struct {
	Description                         string                `json:"description,omitempty"`
	RequiresPushedAuthorizationRequests bool                  `json:"requiresPushedAuthorizationRequests,omitempty"`
	SkipConsent                         bool                  `json:"skipConsent,omitempty"`
	HasLogo                             bool                  `json:"hasLogo,omitempty"`
	HasDarkLogo                         bool                  `json:"hasDarkLogo,omitempty"`
	AccessTokenDurationMinutes          int64                 `json:"accessTokenDurationMinutes,omitempty"`
	RefreshTokenDurationMinutes         int64                 `json:"refreshTokenDurationMinutes,omitempty"`
	Credentials                         OIDCClientCredentials `json:"credentials"`
	RequiresReauthentication            bool                  `json:"requiresReauthentication"`
	PkceEnabled                         bool                  `json:"pkceEnabled"`
	ID                                  string                `json:"id"`
	Name                                string                `json:"name"`
	CallbackURLs                        []string              `json:"callbackURLs"`
	LogoutCallbackURLs                  []string              `json:"logoutCallbackURLs"`
	LaunchURL                           *string               `json:"launchURL"`
	IsPublic                            bool                  `json:"isPublic"`
	IsGroupRestricted                   bool                  `json:"isGroupRestricted"`
	AllowedUserGroups                   []UserGroup           `json:"allowedUserGroups,omitempty"`
	Secret                              string                `json:"-"`
}

// Settings preserves client policy replaced by a PocketID v3.0.0 PUT.
// Groups and client secrets have separate endpoints and are never recreated.
func (c OIDCClient) Settings() RegisterClientRequest {
	return RegisterClientRequest{
		Description: c.Description, RequiresPushedAuthorizationRequests: c.RequiresPushedAuthorizationRequests,
		SkipConsent: c.SkipConsent, HasLogo: c.HasLogo, HasDarkLogo: c.HasDarkLogo,
		AccessTokenDurationMinutes: c.AccessTokenDurationMinutes, RefreshTokenDurationMinutes: c.RefreshTokenDurationMinutes,
		ID: c.ID, Name: c.Name, CallbackURLs: append([]string(nil), c.CallbackURLs...),
		LogoutCallbackURLs: append([]string(nil), c.LogoutCallbackURLs...), LaunchURL: c.LaunchURL,
		RequiresReauthentication: c.RequiresReauthentication, IsPublic: c.IsPublic,
		PkceEnabled: c.PkceEnabled, IsGroupRestricted: c.IsGroupRestricted, Credentials: c.Credentials,
	}
}

// GetOIDCClient reads the exact client including its allowed group projection.
func (c *Client) GetOIDCClient(ctx context.Context, clientID string) (*OIDCClient, error) {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" || strings.ContainsAny(clientID, "/?#") {
		return nil, errors.New("get oidc client: id is invalid")
	}
	var client OIDCClient
	if err := c.do(ctx, http.MethodGet, "/api/admin/clients/"+clientID, nil, &client); err != nil {
		var httpErr *HTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get oidc client %q: %w", clientID, err)
	}
	return &client, nil
}

// ListOIDCClientIDs returns the id of every registered client. Like ListUsers it
// fails closed on a changing, repeated or incomplete collection.
func (c *Client) ListOIDCClientIDs(ctx context.Context) ([]string, error) {
	result := []string{}
	seen := map[string]bool{}
	expected := int64(-1)
	for page := 1; ; page++ {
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
		path := fmt.Sprintf("/api/admin/clients?pagination%%5Blimit%%5D=100&pagination%%5Bpage%%5D=%d&sort%%5Bcolumn%%5D=name&sort%%5Bdirection%%5D=asc", page)
		if err := c.do(ctx, http.MethodGet, path, nil, &response); err != nil {
			return nil, fmt.Errorf("list oidc clients: %w", err)
		}
		if expected == -1 {
			expected = response.Pagination.TotalItems
		}
		if response.Pagination.CurrentPage != page || response.Pagination.TotalItems != expected || expected < 0 {
			return nil, errors.New("list oidc clients: the collection changed or its pagination is invalid")
		}
		for _, client := range response.Data {
			if client.ID == "" || seen[client.ID] {
				return nil, errors.New("list oidc clients: invalid or repeated client in paginated response")
			}
			seen[client.ID] = true
			result = append(result, client.ID)
		}
		if page >= response.Pagination.TotalPages {
			if int64(len(result)) != expected {
				return nil, errors.New("list oidc clients: incomplete paginated response")
			}
			return result, nil
		}
	}
}

// DeleteOIDCClient removes one client with its secrets; no one signs in through
// it afterwards. A client that is already gone is a success.
func (c *Client) DeleteOIDCClient(ctx context.Context, clientID string) error {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" || strings.ContainsAny(clientID, "/?#") {
		return errors.New("delete oidc client: id is invalid")
	}
	if err := c.do(ctx, http.MethodDelete, "/api/admin/clients/"+clientID, nil, nil); err != nil {
		var httpErr *HTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
			return nil
		}
		return fmt.Errorf("delete oidc client %q: %w", clientID, err)
	}
	if _, err := c.GetOIDCClient(ctx, clientID); !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("delete oidc client %q: Pocket ID still answers for it", clientID)
	}
	return nil
}

// CreateOIDCClientSecret adds a secret to the confidential client. The raw
// value is chosen locally, returned once, and must remain in local private
// custody. Callers invoke this only when no custodied secret is available.
func (c *Client) CreateOIDCClientSecret(ctx context.Context, clientID string) (string, error) {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" || strings.ContainsAny(clientID, "/?#") {
		return "", errors.New("create oidc client secret: id is invalid")
	}
	material := make([]byte, 32)
	if _, err := rand.Read(material); err != nil {
		return "", fmt.Errorf("create oidc client secret: generate material: %w", err)
	}
	secret := base64.RawURLEncoding.EncodeToString(material)
	clear(material)
	request := struct {
		Secret string `json:"secret"`
	}{Secret: secret}
	var response struct {
		Secret string `json:"secret"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/admin/clients/"+clientID+"/secrets", request, &response); err != nil {
		return "", fmt.Errorf("create secret for oidc client %s: %w", clientID, err)
	}
	if response.Secret != secret {
		return "", errors.New("create oidc client secret: PocketID did not return the chosen secret")
	}
	return response.Secret, nil
}

// UpdateOIDCClientAllowedUserGroups binds the client to the complete desired
// PocketID group-ID set.
func (c *Client) UpdateOIDCClientAllowedUserGroups(
	ctx context.Context,
	clientID string,
	groupIDs []string,
) (*OIDCClient, error) {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" || strings.ContainsAny(clientID, "/?#") || len(groupIDs) == 0 {
		return nil, errors.New("update oidc client groups: input is invalid")
	}
	body := struct {
		UserGroupIDs []string `json:"userGroupIds"`
	}{UserGroupIDs: append([]string(nil), groupIDs...)}
	var client OIDCClient
	if err := c.do(ctx, http.MethodPut, "/api/admin/clients/"+clientID+"/allowed-user-groups", body, &client); err != nil {
		return nil, fmt.Errorf("update oidc client %s groups: %w", clientID, err)
	}
	return &client, nil
}

// RegisterOIDCClient creates an OIDC client (e.g. TinyAuth) and immediately
// generates a secret only for a confidential client. Public PKCE clients never
// create or expose a shared secret. The returned OIDCClient.Secret is the
// raw value â€” record it; PocketID will not return it again.
func (c *Client) RegisterOIDCClient(ctx context.Context, req RegisterClientRequest) (*OIDCClient, error) {
	var client OIDCClient
	if err := c.do(ctx, http.MethodPost, "/api/admin/clients", req, &client); err != nil {
		return nil, fmt.Errorf("register oidc client %q: %w", req.Name, err)
	}
	if req.ID != "" && client.ID != req.ID {
		return nil, errors.New("register oidc client: PocketID did not preserve the chosen client ID")
	}
	if req.IsPublic {
		if !client.IsPublic || !client.PkceEnabled {
			return nil, errors.New("register oidc client: public PKCE policy was not preserved")
		}
		return &client, nil
	}
	secret, err := c.CreateOIDCClientSecret(ctx, client.ID)
	if err != nil {
		return nil, err
	}
	client.Secret = secret
	return &client, nil
}

// UpdateOIDCClient replaces the mutable settings of an existing client (name,
// callbacks, public/PKCE and group restriction). The secret is unchanged.
func (c *Client) UpdateOIDCClient(ctx context.Context, clientID string, req RegisterClientRequest) (*OIDCClient, error) {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" || strings.ContainsAny(clientID, "/?#") {
		return nil, errors.New("update oidc client: id is invalid")
	}
	req.ID = ""
	var client OIDCClient
	if err := c.do(ctx, http.MethodPut, "/api/admin/clients/"+clientID, req, &client); err != nil {
		return nil, fmt.Errorf("update oidc client %s: %w", clientID, err)
	}
	return &client, nil
}

// OIDCIssuer reads the running server's discovery identity, rather than local
// desired configuration. Domain migration uses it before passkey reenrollment.
func (c *Client) OIDCIssuer(ctx context.Context) (string, error) {
	var discovery struct {
		Issuer string `json:"issuer"`
	}
	if err := c.do(ctx, http.MethodGet, "/.well-known/openid-configuration", nil, &discovery); err != nil {
		return "", err
	}
	if discovery.Issuer == "" {
		return "", errors.New("pocketid: discovery issuer is absent")
	}
	return discovery.Issuer, nil
}
