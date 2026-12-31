package pocketid

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// CreateUserRequest is the payload for CreateUser. Email is optional but
// when set must be a valid address. FirstName is recommended (PocketID
// stores it as a non-nullable column). IsAdmin grants admin scope.
type CreateUserRequest struct {
	// Pocket ID v3.0.0 accepts a caller-chosen UUID. Projection custody
	// persists it before creation so an uncertain response can be read by ID.
	ID            string   `json:"id,omitempty"`
	Username      string   `json:"username"`
	Email         string   `json:"email,omitempty"`
	FirstName     string   `json:"firstName,omitempty"`
	LastName      string   `json:"lastName,omitempty"`
	DisplayName   string   `json:"displayName,omitempty"`
	IsAdmin       bool     `json:"isAdmin"`
	EmailVerified bool     `json:"emailVerified,omitempty"`
	Disabled      bool     `json:"disabled,omitempty"`
	UserGroupIDs  []string `json:"userGroupIds,omitempty"`
}

// User is the subset of the PocketID user DTO we care about.
type User struct {
	ID            string        `json:"id"`
	Username      string        `json:"username"`
	Email         string        `json:"email,omitempty"`
	FirstName     string        `json:"firstName,omitempty"`
	LastName      string        `json:"lastName,omitempty"`
	DisplayName   string        `json:"displayName,omitempty"`
	IsAdmin       bool          `json:"isAdmin"`
	EmailVerified bool          `json:"emailVerified"`
	Disabled      bool          `json:"disabled,omitempty"`
	UserGroups    []UserGroup   `json:"userGroups,omitempty"`
	CustomClaims  []CustomClaim `json:"customClaims,omitempty"`
}

// WebAuthnCredential is the secret-free registration metadata returned by the
// admin user credential endpoint.
type WebAuthnCredential struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// ListUserWebAuthnCredentials returns passkeys registered to one exact user.
func (c *Client) ListUserWebAuthnCredentials(ctx context.Context, userID string) ([]WebAuthnCredential, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" || strings.ContainsAny(userID, "/?#") {
		return nil, errors.New("list user WebAuthn credentials: subject is invalid")
	}
	var credentials []WebAuthnCredential
	if err := c.do(ctx, http.MethodGet, "/api/admin/users/"+userID+"/webauthn-credentials", nil, &credentials); err != nil {
		return nil, fmt.Errorf("list user WebAuthn credentials: %w", err)
	}
	return credentials, nil
}

// DeleteUserWebAuthnCredential removes one passkey of one exact user. A
// passkey that is already gone is not an error.
func (c *Client) DeleteUserWebAuthnCredential(ctx context.Context, userID, credentialID string) error {
	userID, credentialID = strings.TrimSpace(userID), strings.TrimSpace(credentialID)
	if userID == "" || credentialID == "" || strings.ContainsAny(userID+credentialID, "/?#.") {
		return errors.New("delete user WebAuthn credential: identifier is invalid")
	}
	err := c.do(ctx, http.MethodDelete, "/api/admin/users/"+userID+"/webauthn-credentials/"+credentialID, nil, nil)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("delete user WebAuthn credential: %w", err)
	}
	return nil
}

// RevokeUserSessions signs one exact user out of every PocketID session. Since
// Pocket ID v3.5.0 it also ends their unused one-time links, so issue a new
// link only after it.
func (c *Client) RevokeUserSessions(ctx context.Context, userID string) error {
	userID = strings.TrimSpace(userID)
	if userID == "" || strings.ContainsAny(userID, "/?#") {
		return errors.New("revoke user sessions: subject is invalid")
	}
	if err := c.do(ctx, http.MethodDelete, "/api/admin/users/"+userID+"/sessions", nil, nil); err != nil {
		return fmt.Errorf("revoke user sessions: %w", err)
	}
	return nil
}

// FindUsersByUsername searches PocketID and returns only exact username
// matches. PocketID's server-side search is deliberately fuzzy, so the local
// owner binder must never accept a near-match as identity evidence.
func (c *Client) FindUsersByUsername(ctx context.Context, username string) ([]User, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, errors.New("find users: username is required")
	}
	var response struct {
		Data []User `json:"data"`
	}
	path := "/api/admin/users?search=" + url.QueryEscape(username) + "&pagination%5Blimit%5D=100"
	if err := c.do(ctx, http.MethodGet, path, nil, &response); err != nil {
		return nil, fmt.Errorf("find user %q: %w", username, err)
	}
	result := make([]User, 0, 1)
	for _, user := range response.Data {
		if user.Username == username {
			result = append(result, user)
		}
	}
	return result, nil
}

// ListUsers returns every current user page. Pocket ID v3.0.0 clamps a request
// past the end back to the final page and caps the page size at 100, so
// pagination metadata determines when to stop. Duplicate subjects or a changing
// collection fail closed.
// https://github.com/pocket-id/pocket-id/blob/v3.0.0/backend/internal/utils/list_request_util.go
func (c *Client) ListUsers(ctx context.Context) ([]User, error) {
	result := make([]User, 0)
	seen := map[string]bool{}
	var expectedTotal int64 = -1
	for page := 1; ; page++ {
		var response struct {
			Data       []User `json:"data"`
			Pagination struct {
				CurrentPage int   `json:"currentPage"`
				TotalPages  int   `json:"totalPages"`
				TotalItems  int64 `json:"totalItems"`
			} `json:"pagination"`
		}
		path := fmt.Sprintf("/api/admin/users?pagination%%5Blimit%%5D=100&pagination%%5Bpage%%5D=%d&sort%%5Bcolumn%%5D=username&sort%%5Bdirection%%5D=asc", page)
		if err := c.do(ctx, http.MethodGet, path, nil, &response); err != nil {
			return nil, fmt.Errorf("list users: %w", err)
		}
		pagination := response.Pagination
		if pagination.CurrentPage != page || pagination.TotalPages < page || pagination.TotalItems < 0 {
			return nil, errors.New("list users: invalid pagination response")
		}
		if expectedTotal == -1 {
			expectedTotal = pagination.TotalItems
		}
		if expectedTotal != pagination.TotalItems {
			return nil, errors.New("list users: collection changed during pagination")
		}
		for _, user := range response.Data {
			if user.ID == "" || seen[user.ID] {
				return nil, errors.New("list users: invalid or repeated subject in paginated response")
			}
			seen[user.ID] = true
			result = append(result, user)
		}
		if page == pagination.TotalPages {
			if int64(len(result)) != expectedTotal {
				return nil, errors.New("list users: incomplete paginated response")
			}
			return result, nil
		}
	}
}

// DeleteUser removes one PocketID subject. Callers must refuse owner and
// break-glass identities before invoking this.
func (c *Client) DeleteUser(ctx context.Context, userID string) error {
	if err := c.RequireMembershipCAS(ctx); err == nil {
		snapshot, e := c.GetMembership(ctx, userID)
		if e != nil {
			return e
		}
		return c.DeleteMembership(ctx, *snapshot)
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	userID = strings.TrimSpace(userID)
	if userID == "" || strings.ContainsAny(userID, "/?#") {
		return errors.New("delete user: subject is invalid")
	}
	if err := c.do(ctx, http.MethodDelete, "/api/admin/users/"+userID, nil, nil); err != nil {
		return fmt.Errorf("delete user %q: %w", userID, err)
	}
	return nil
}

// GetUser reads the exact PocketID subject including its current groups.
func (c *Client) GetUser(ctx context.Context, userID string) (*User, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" || strings.ContainsAny(userID, "/?#") {
		return nil, errors.New("get user: subject is invalid")
	}
	var user User
	if err := c.do(ctx, http.MethodGet, "/api/admin/users/"+userID, nil, &user); err != nil {
		return nil, fmt.Errorf("get user %q: %w", userID, err)
	}
	return &user, nil
}

// UpdateUserGroups replaces PocketID's group-ID set in one request and
// returns the server readback. Callers must pass the complete desired set.
func (c *Client) UpdateUserGroups(ctx context.Context, userID string, groupIDs []string) (*User, error) {
	if err := c.RequireMembershipCAS(ctx); err == nil {
		snapshot, e := c.GetMembership(ctx, userID)
		if e != nil {
			return nil, e
		}
		updated, e := c.UpdateMembership(ctx, *snapshot, groupIDs)
		if e != nil {
			return nil, e
		}
		return &updated.User, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	userID = strings.TrimSpace(userID)
	if userID == "" || strings.ContainsAny(userID, "/?#") || len(groupIDs) == 0 {
		return nil, errors.New("update user groups: subject and group IDs are required")
	}
	normalized := append([]string(nil), groupIDs...)
	slices.Sort(normalized)
	normalized = slices.Compact(normalized)
	for _, groupID := range normalized {
		if strings.TrimSpace(groupID) == "" {
			return nil, errors.New("update user groups: group ID is invalid")
		}
	}
	body := struct {
		UserGroupIDs []string `json:"userGroupIds"`
	}{UserGroupIDs: normalized}
	var user User
	if err := c.do(ctx, http.MethodPut, "/api/admin/users/"+userID+"/user-groups", body, &user); err != nil {
		return nil, fmt.Errorf("update user %q groups: %w", userID, err)
	}
	return &user, nil
}

// EnableUser lifts the suspension of one account and returns the server
// readback. Every other profile field keeps its value; groups are not part of
// this request. An administrator is refused.
func (c *Client) EnableUser(ctx context.Context, userID string) (*User, error) {
	user, err := c.GetUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user.IsAdmin {
		return nil, errors.New("enable user: an administrator is not enabled this way")
	}
	if !user.Disabled {
		return user, nil
	}
	body := map[string]any{
		"username": user.Username, "firstName": user.FirstName, "lastName": user.LastName, "displayName": user.DisplayName,
		"isAdmin": false, "emailVerified": user.EmailVerified, "disabled": false,
	}
	if user.Email != "" {
		body["email"] = user.Email
	}
	if err := c.do(ctx, http.MethodPut, "/api/admin/users/"+user.ID, body, nil); err != nil {
		return nil, fmt.Errorf("enable user %q: %w", user.ID, err)
	}
	return c.GetUser(ctx, user.ID)
}

// MarkEmailVerified records that email, the account's current address, is
// confirmed, and returns the server readback. Every other profile field keeps
// its value; groups are not part of this request. The confirmation is written
// together with that address, so it never covers one the person changed to in
// the meantime.
func (c *Client) MarkEmailVerified(ctx context.Context, userID, email string) (*User, error) {
	user, err := c.GetUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if email == "" || user.Email != email {
		return nil, errors.New("mark email verified: the account has another address")
	}
	if user.EmailVerified {
		return user, nil
	}
	var profile map[string]any
	if err := c.do(ctx, http.MethodGet, "/api/admin/users/"+user.ID, nil, &profile); err != nil {
		return nil, fmt.Errorf("mark email verified %q: %w", user.ID, err)
	}
	if profile["email"] != email {
		return nil, errors.New("mark email verified: the account has another address")
	}
	body := map[string]any{"emailVerified": true, "email": email}
	for _, field := range []string{"username", "firstName", "lastName", "displayName", "isAdmin", "locale", "disabled"} {
		if value, ok := profile[field]; ok {
			body[field] = value
		}
	}
	if err := c.do(ctx, http.MethodPut, "/api/admin/users/"+user.ID, body, nil); err != nil {
		return nil, fmt.Errorf("mark email verified %q: %w", user.ID, err)
	}
	return c.GetUser(ctx, user.ID)
}

// userCreateResp tolerates email being either string, null, or absent.
type userCreateResp struct {
	ID          string  `json:"id"`
	Username    string  `json:"username"`
	Email       *string `json:"email"`
	FirstName   string  `json:"firstName"`
	LastName    *string `json:"lastName"`
	DisplayName string  `json:"displayName"`
	IsAdmin     bool    `json:"isAdmin"`
}

// CreateUser registers a new PocketID account. Returns the created user
// (including server-assigned ID).
func (c *Client) CreateUser(ctx context.Context, req CreateUserRequest) (*User, error) {
	var resp userCreateResp
	if err := c.do(ctx, http.MethodPost, "/api/admin/users", req, &resp); err != nil {
		return nil, fmt.Errorf("create user %q: %w", req.Username, err)
	}
	user := &User{
		ID:          resp.ID,
		Username:    resp.Username,
		FirstName:   resp.FirstName,
		DisplayName: resp.DisplayName,
		IsAdmin:     resp.IsAdmin,
	}
	if resp.Email != nil {
		user.Email = *resp.Email
	}
	if resp.LastName != nil {
		user.LastName = *resp.LastName
	}
	return user, nil
}

// AddUserToGroup adds a user to a group identified by ID. PocketID's API
// uses group IDs (UUIDs), not names, so callers must resolve the name to
// an ID first via GetGroupIDByName.
func (c *Client) AddUserToGroup(ctx context.Context, userID, groupID string) error {
	body := struct {
		UserGroupIDs []string `json:"userGroupIds"`
	}{UserGroupIDs: []string{groupID}}
	path := fmt.Sprintf("/api/admin/users/%s/user-groups", userID)
	if err := c.do(ctx, http.MethodPut, path, body, nil); err != nil {
		return fmt.Errorf("add user %s to group %s: %w", userID, groupID, err)
	}
	return nil
}

// CreateUserGroupRequest is the body for POST /api/user-groups. PocketID
// expects both `name` (machine identifier, must be unique) and `friendlyName`
// (display label).
type CreateUserGroupRequest struct {
	Name         string `json:"name"`
	FriendlyName string `json:"friendlyName"`
}

// UserGroup is the subset of the PocketID user-group DTO we care about.
type UserGroup struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	FriendlyName string `json:"friendlyName"`
}

// CreateUserGroup creates a new user group in PocketID and returns the
// created object. A 409 Conflict (group already exists) maps to
// ErrAlreadyExists so callers can treat re-runs as idempotent â€” chain it with
// errors.Is(err, pocketid.ErrAlreadyExists) at the call site.
//
// Wire format empirically verified against PocketID v2.6.x by Task 14's
// integration test:
//
//	POST /api/user-groups
//	body: {"name":"...","friendlyName":"..."}
//	201 Created -> {"id":"...","name":"...","friendlyName":"...",...}
//	409 Conflict -> already exists (idempotent for callers)
func (c *Client) CreateUserGroup(ctx context.Context, req CreateUserGroupRequest) (*UserGroup, error) {
	var resp UserGroup
	if err := c.do(ctx, http.MethodPost, "/api/admin/user-groups", req, &resp); err != nil {
		var httpErr *HTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusConflict {
			return nil, ErrAlreadyExists
		}
		return nil, fmt.Errorf("create user-group %q: %w", req.Name, err)
	}
	return &resp, nil
}

// GetGroupIDByName resolves a user-group name to its server-side ID.
// Returns "" with a nil error if no group matches.
func (c *Client) GetGroupIDByName(ctx context.Context, name string) (string, error) {
	type groupItem struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	type page struct {
		Data []groupItem `json:"data"`
	}
	var resp page
	path := "/api/admin/user-groups?search=" + url.QueryEscape(name)
	if err := c.do(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return "", fmt.Errorf("list user-groups: %w", err)
	}
	for _, g := range resp.Data {
		if g.Name == name {
			return g.ID, nil
		}
	}
	return "", nil
}

// CreateOneTimeAccessToken issues a one-time-access token for the given user
// that the holder redeems through ActivationURL (`/lc/<token>`) to enroll a
// WebAuthn credential. PocketID v2 is passkey-only, so this is the only way
// to bootstrap a freshly-provisioned owner account into a usable state.
//
// PocketID v2.7 accepts the TTL as a Go-duration string in the `ttl` field.
// The returned string is the raw token (not a full URL); callers compose the
// setup URL themselves.
//
// Endpoint: `POST /api/users/:id/one-time-access-token`.
func (c *Client) CreateOneTimeAccessToken(ctx context.Context, userID string, ttl time.Duration) (string, error) {
	if userID == "" {
		return "", fmt.Errorf("create one-time-access-token: userID is required")
	}
	if ttl <= 0 {
		return "", fmt.Errorf("create one-time-access-token: ttl must be positive, got %s", ttl)
	}
	body := struct {
		TTL string `json:"ttl"`
	}{
		TTL: ttl.String(),
	}
	var resp struct {
		Token string `json:"token"`
	}
	path := fmt.Sprintf("/api/admin/users/%s/one-time-access-token", userID)
	if err := c.do(ctx, http.MethodPost, path, body, &resp); err != nil {
		return "", fmt.Errorf("create one-time-access-token for %s: %w", userID, err)
	}
	if resp.Token == "" {
		return "", fmt.Errorf("create one-time-access-token for %s: empty token in response", userID)
	}
	return resp.Token, nil
}

// RetireOneTimeAccessToken makes a previously issued one-time-access token
// unusable. Pocket ID has no revocation endpoint and keeps a token redeemable
// until it is exchanged or its TTL ends, so the only way to retire a superseded
// link is to redeem it here: the exchange atomically deletes the token, and the
// session it returns is discarded unread. Pocket ID records the exchange as a
// one-time-access sign-in in its audit log.
//
// A 401 means the token was already consumed or has expired, which is the
// wanted end state. The token is a secret: it never appears in an error.
//
// Endpoint: `POST /api/one-time-access-token` with `{"token":"<code>"}`
// (unauthenticated). v3 moved the code out of the path and now stores only its
// hash, so the body carries the code in clear exactly once.
func (c *Client) RetireOneTimeAccessToken(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" {
		return nil
	}
	body, err := json.Marshal(struct {
		Token string `json:"token"`
	}{Token: token})
	if err != nil {
		return errors.New("retire one-time-access-token: build request failed")
	}
	// Pocket ID records the exchange in its audit log and answers 500 when its
	// database stays busy for a few seconds, which happens on a loaded server.
	// Asking again is safe: a token Pocket ID did consume answers 401.
	for attempt := 1; ; attempt++ {
		retry, err := c.retireOneTimeAccessToken(ctx, body)
		if err == nil || !retry || attempt == retireAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(retirePause):
		}
	}
}

const (
	retireAttempts = 4
	retirePause    = 3 * time.Second
)

// retireOneTimeAccessToken asks once; retry reports whether asking again may
// help.
func (c *Client) retireOneTimeAccessToken(ctx context.Context, body []byte) (retry bool, _ error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.BaseURL+"/api/one-time-access-token", bytes.NewReader(body))
	if err != nil {
		return false, errors.New("retire one-time-access-token: build request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	httpClient := *c.HTTP
	httpClient.Jar = nil
	resp, err := httpClient.Do(req)
	if err != nil {
		return true, errors.New("retire one-time-access-token: PocketID is unreachable")
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseSize))
	_ = resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusUnauthorized:
		return false, nil
	default:
		return resp.StatusCode >= http.StatusInternalServerError, fmt.Errorf("retire one-time-access-token: PocketID answered HTTP %d", resp.StatusCode)
	}
}
