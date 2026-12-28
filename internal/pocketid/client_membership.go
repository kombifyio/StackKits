package pocketid

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// MembershipContract is an effect-level capability, not a version-string guess.
const MembershipContract = "pocketid-membership-cas-v1"

var ErrMembershipConflict = errors.New("pocketid: membership precondition changed")

type MembershipSnapshot struct {
	User                User
	ETag                string
	ConditionalRequired bool
}

func (c *Client) RequireMembershipCAS(ctx context.Context) error {
	var result struct {
		Contract string `json:"contract"`
	}
	transport := *c.HTTP
	transport.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	bounded := &Client{
		BaseURL:       c.BaseURL,
		AdminToken:    c.AdminToken,
		HTTP:          &transport,
		AuthorityLock: c.AuthorityLock,
		writeGate:     c.writeGate,
	}
	if err := bounded.do(ctx, http.MethodGet, "/api/membership-capabilities", nil, &result); err != nil {
		return err
	}
	if result.Contract != MembershipContract {
		return errors.New("pocketid: conditional membership contract unavailable")
	}
	return nil
}
func validMembershipSubject(id string) bool {
	return id != "" && strings.TrimSpace(id) == id && !strings.ContainsAny(id, "/?#\r\n")
}
func membershipTag(id, tag string) bool {
	prefix := "\"pid-membership-v1:user:" + id + ":"
	if !strings.HasPrefix(tag, prefix) || !strings.HasSuffix(tag, "\"") {
		return false
	}
	n := strings.TrimSuffix(strings.TrimPrefix(tag, prefix), "\"")
	v, e := strconv.ParseUint(n, 10, 63)
	return e == nil && strconv.FormatUint(v, 10) == n
}

// membershipRequest never follows redirects or logs provider response bodies.
func (c *Client) membershipRequest(ctx context.Context, method, id, tag string, groups []string) (*MembershipSnapshot, error) {
	if !validMembershipSubject(id) || (method != http.MethodGet && !membershipTag(id, tag)) {
		return nil, errors.New("pocketid: invalid membership binding")
	}
	path := "/api/admin/users/" + id + "/membership"
	var reader io.Reader
	if method == http.MethodPut {
		path = "/api/admin/users/" + id + "/user-groups"
		ids := slices.Clone(groups)
		slices.Sort(ids)
		ids = slices.Compact(ids)
		for _, v := range ids {
			if !validMembershipSubject(v) {
				return nil, errors.New("pocketid: invalid group ID")
			}
		}
		body, e := json.Marshal(struct {
			Groups []string `json:"userGroupIds"`
		}{ids})
		if e != nil {
			return nil, e
		}
		reader = bytes.NewReader(body)
	}
	if method == http.MethodDelete {
		path = "/api/admin/users/" + id
	}
	req, e := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if e != nil {
		return nil, e
	}
	req.Header.Set(apiKeyHeader, c.AdminToken)
	req.Header.Set("Accept", "application/json")
	if method == http.MethodPut {
		req.Header.Set("X-PocketID-Membership-Mode", "required")
	}
	if tag != "" {
		req.Header.Set("If-Match", tag)
	}
	if reader != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	transport := *c.HTTP
	transport.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, e := transport.Do(req)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if resp.StatusCode == 412 || resp.StatusCode == 428 {
		return nil, ErrMembershipConflict
	}
	if resp.StatusCode == 404 {
		return nil, ErrNotFound
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("pocketid: membership operation refused (%d)", resp.StatusCode)
	}
	if method == http.MethodDelete {
		return nil, nil
	}
	if resp.Header.Get("X-PocketID-Membership-Contract") != MembershipContract || len(resp.Header.Values("ETag")) != 1 {
		return nil, errors.New("pocketid: missing membership proof")
	}
	required := resp.Header.Get("X-PocketID-Membership-Required")
	if method == http.MethodGet && required != "true" && required != "false" {
		return nil, errors.New("pocketid: missing managed membership state")
	}
	next := resp.Header.Get("ETag")
	if !membershipTag(id, next) || (method == http.MethodPut && next == tag) {
		return nil, errors.New("pocketid: invalid membership version")
	}
	body, e := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if e != nil || len(body) > maxResponseSize {
		return nil, errors.New("pocketid: membership response unavailable")
	}
	result := &MembershipSnapshot{ETag: next, ConditionalRequired: method == http.MethodPut || resp.Header.Get("X-PocketID-Membership-Required") == "true"}
	if e = json.Unmarshal(body, &result.User); e != nil || result.User.ID != id {
		return nil, errors.New("pocketid: membership subject mismatch")
	}
	if method == http.MethodPut {
		got := make([]string, 0, len(result.User.UserGroups))
		for _, g := range result.User.UserGroups {
			got = append(got, g.ID)
		}
		expected := slices.Clone(groups)
		slices.Sort(expected)
		expected = slices.Compact(expected)
		slices.Sort(got)
		if !slices.Equal(got, expected) {
			return nil, errors.New("pocketid: membership effect mismatch")
		}
	}
	return result, nil
}
func (c *Client) GetMembership(ctx context.Context, id string) (*MembershipSnapshot, error) {
	return c.membershipRequest(ctx, http.MethodGet, id, "", nil)
}
func (c *Client) UpdateMembership(ctx context.Context, snapshot MembershipSnapshot, groups []string) (*MembershipSnapshot, error) {
	return c.membershipRequest(ctx, http.MethodPut, snapshot.User.ID, snapshot.ETag, groups)
}
func (c *Client) DeleteMembership(ctx context.Context, snapshot MembershipSnapshot) error {
	_, e := c.membershipRequest(ctx, http.MethodDelete, snapshot.User.ID, snapshot.ETag, nil)
	return e
}
