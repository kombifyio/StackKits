package identity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/foundation"
)

// Owner-approved enablement for signing in to user-tier homelab services with a
// kombify account (D-2026-12-16-08, platform-4693ag Slice 3).
//
// Enablement is stored independently of agent-link.json and defaults to OFF:
// an existing agent link never becomes a human sign-in trust without an
// explicit Owner passkey step-up (HomeStepUpKombifySignIn) bound to the exact
// pinned node key, owner subject, and sign-in origin. Disabling kombify human
// sign-in leaves agent-link.json untouched so agent envelopes keep working.
// Re-keying, changing the owner subject, or removing agent-link.json
// immediately invalidates human sign-in until the Owner re-approves.
const (
	HomeKombifySignInPolicySchema = "stackkit.home-kombify-signin-policy/v1"

	homeKombifySignInPolicyPath     = ".stackkit/custody/home-verifier/kombify-signin-policy.json"
	homeKombifySignInPolicyMaxBytes = 8 << 10
	homeKombifySignInMaxOriginLen   = 255
)

var (
	// ErrHomeKombifySignInPolicyRefused rejects a malformed policy, invalid
	// sign-in origin, or an enablement attempt without a pinned agent link.
	ErrHomeKombifySignInPolicyRefused = errors.New("identity: kombify-account sign-in policy is invalid or has no pinned node link")

	kombifySignInHostPattern = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z](?:[a-z0-9-]{0,61}[a-z0-9])$`)
	kombifySignInReserved    = []string{
		"localhost", "local", "localdomain", "lan", "home", "internal",
		"test", "invalid", "example", "onion", "alt", "arpa", "home.arpa",
		"kombify.io", "kombify.dev", "kombify.space",
	}
	kombifySignInBadSuffixes = []string{
		".localhost", ".local", ".localdomain", ".lan", ".home", ".home.arpa",
		".internal", ".test", ".invalid", ".example", ".onion", ".alt", ".arpa",
		".kombify.io", ".kombify.dev", ".kombify.space",
	}
)

// HomeKombifySignInPolicy is the persisted Owner decision for kombify-account
// sign-in on this homelab node.
type HomeKombifySignInPolicy struct {
	Schema       string    `json:"schema"`
	Enabled      bool      `json:"enabled"`
	LinkKeyRef   string    `json:"linkKeyRef,omitempty"`
	SignInOrigin string    `json:"signinOrigin,omitempty"`
	ApprovedBy   string    `json:"approvedBy,omitempty"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// HomeKombifySignInActiveLink is the verified projection consumed by the Hub
// and Authority verification seam when both the Owner policy and pinned node
// link are active and match.
type HomeKombifySignInActiveLink struct {
	Policy HomeKombifySignInPolicy
	Link   HomeAgentLink
}

// HomeKombifySignInEnableRequest is the canonical action bound into the Owner
// passkey step-up when enabling kombify-account sign-in.
type HomeKombifySignInEnableRequest struct {
	Action       string `json:"action"`
	LinkKeyRef   string `json:"linkKeyRef"`
	SignInOrigin string `json:"signinOrigin"`
}

// HomeKombifySignInDisableRequest is the canonical action bound into the Owner
// passkey step-up when disabling kombify-account sign-in.
type HomeKombifySignInDisableRequest struct {
	Action string `json:"action"`
}

// ParseHomeKombifySignInOrigin validates a canonical https://<host> sign-in
// origin, matching Gateway's parseHomelabSignInOrigin rules.
func ParseHomeKombifySignInOrigin(raw string) (string, bool) {
	if raw == "" || len(raw) > homeKombifySignInMaxOriginLen || strings.TrimSpace(raw) != raw {
		return "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Host == "" ||
		parsed.Port() != "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery {
		return "", false
	}
	host := parsed.Hostname()
	if "https://"+host != raw || len(host) > 253 || !kombifySignInHostPattern.MatchString(host) {
		return "", false
	}
	// A sign-in host on kombifyid.com is only ever the single-level key-bound
	// site h<hash>.kombifyid.com (platform-ko3uj5); a two-level name such as
	// id.<x>.kombifyid.com is outside its edge certificate and never served.
	if foundation.IsManagedSignInName(host) && !foundation.IsKeyBoundSignInSite(host) {
		return "", false
	}
	// kombify.me is the shared address domain: its names are per-host Access
	// Gate sessions, never a sign-in origin.
	if foundation.IsManagedAddressName(host) {
		return "", false
	}
	for _, reserved := range kombifySignInReserved {
		if host == reserved {
			return "", false
		}
	}
	for _, suffix := range kombifySignInBadSuffixes {
		if strings.HasSuffix(host, suffix) {
			return "", false
		}
	}
	return raw, true
}

// homeAgentLinkKeyRef binds human sign-in approval to the pinned node key,
// binding generation, node/server/tenant identity, and owner subject. Adding
// or removing D10 household members under the same pinned key preserves the
// Owner's sign-in approval while any re-key or owner change invalidates it.
func homeAgentLinkKeyRef(link HomeAgentLink) string {
	payload, _ := json.Marshal([]any{
		link.ServerID, link.TenantID, link.Key.Aud, link.Key.Kid,
		link.Key.JKT, link.Key.BindingGeneration, link.OwnerSubject,
	})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// HomeKombifySignInEnableStepUpAction builds the Owner passkey step-up action
// for enabling kombify-account sign-in under the currently pinned agent link.
func HomeKombifySignInEnableStepUpAction(root, signinOrigin string) (HomeStepUpAction, HomeKombifySignInEnableRequest, error) {
	origin, ok := ParseHomeKombifySignInOrigin(signinOrigin)
	if !ok {
		return HomeStepUpAction{}, HomeKombifySignInEnableRequest{}, ErrHomeKombifySignInPolicyRefused
	}
	link, err := LoadHomeAgentLink(root)
	if err != nil {
		return HomeStepUpAction{}, HomeKombifySignInEnableRequest{}, ErrHomeKombifySignInPolicyRefused
	}
	req := HomeKombifySignInEnableRequest{
		Action:       "enable",
		LinkKeyRef:   homeAgentLinkKeyRef(link),
		SignInOrigin: origin,
	}
	action, err := NewHomeStepUpAction(HomeStepUpKombifySignIn, req)
	if err != nil {
		return HomeStepUpAction{}, HomeKombifySignInEnableRequest{}, err
	}
	return action, req, nil
}

// HomeKombifySignInDisableStepUpAction builds the Owner passkey step-up action
// for disabling kombify-account sign-in.
func HomeKombifySignInDisableStepUpAction() (HomeStepUpAction, error) {
	return NewHomeStepUpAction(HomeStepUpKombifySignIn, HomeKombifySignInDisableRequest{Action: "disable"})
}

// EnableHomeKombifySignIn verifies a fresh, single-use Owner passkey step-up
// bound to the current pinned agent link and sign-in origin, then persists
// enablement in its own custody file.
func EnableHomeKombifySignIn(root, signinOrigin, challenge, idToken string, now time.Time) (HomeKombifySignInPolicy, error) {
	action, req, err := HomeKombifySignInEnableStepUpAction(root, signinOrigin)
	if err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	approver, err := VerifyHomeStepUp(root, action, HomeStepUpApprover{Owner: true}, challenge, idToken, now)
	if err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	policy := HomeKombifySignInPolicy{
		Schema:       HomeKombifySignInPolicySchema,
		Enabled:      true,
		LinkKeyRef:   req.LinkKeyRef,
		SignInOrigin: req.SignInOrigin,
		ApprovedBy:   approver,
		UpdatedAt:    now.UTC().Truncate(time.Second),
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	if err := writeHomePrivate(root, homeKombifySignInPolicyPath, raw, false); err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	return policy, nil
}

// DisableHomeKombifySignIn verifies a fresh, single-use Owner passkey step-up
// and disables kombify-account sign-in without modifying agent-link.json.
func DisableHomeKombifySignIn(root, challenge, idToken string, now time.Time) (HomeKombifySignInPolicy, error) {
	action, err := HomeKombifySignInDisableStepUpAction()
	if err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	approver, err := VerifyHomeStepUp(root, action, HomeStepUpApprover{Owner: true}, challenge, idToken, now)
	if err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	policy := HomeKombifySignInPolicy{
		Schema:     HomeKombifySignInPolicySchema,
		Enabled:    false,
		ApprovedBy: approver,
		UpdatedAt:  now.UTC().Truncate(time.Second),
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	if err := writeHomePrivate(root, homeKombifySignInPolicyPath, raw, false); err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	return policy, nil
}

func clearHomeKombifySignInPolicy(root string) error {
	err := os.Remove(filepath.Join(root, filepath.FromSlash(homeKombifySignInPolicyPath)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// LoadHomeKombifySignInPolicy reads the Owner policy from custody. When absent
// it returns a disabled policy (default OFF); any corrupt or invalid policy
// fails closed with ErrHomeKombifySignInPolicyRefused.
func LoadHomeKombifySignInPolicy(root string) (HomeKombifySignInPolicy, error) {
	raw, err := readHomePrivate(root, homeKombifySignInPolicyPath, homeKombifySignInPolicyMaxBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return HomeKombifySignInPolicy{Schema: HomeKombifySignInPolicySchema, Enabled: false}, nil
	}
	if err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	var policy HomeKombifySignInPolicy
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&policy) != nil || decoder.Decode(new(any)) != io.EOF || policy.Schema != HomeKombifySignInPolicySchema {
		return HomeKombifySignInPolicy{}, ErrHomeKombifySignInPolicyRefused
	}
	if policy.Enabled {
		if !validHomeDigest(policy.LinkKeyRef) {
			return HomeKombifySignInPolicy{}, ErrHomeKombifySignInPolicyRefused
		}
		if _, ok := ParseHomeKombifySignInOrigin(policy.SignInOrigin); !ok {
			return HomeKombifySignInPolicy{}, ErrHomeKombifySignInPolicyRefused
		}
		if strings.TrimSpace(policy.ApprovedBy) == "" {
			return HomeKombifySignInPolicy{}, ErrHomeKombifySignInPolicyRefused
		}
	}
	return policy, nil
}

// HomeKombifySignInActive returns the active policy and matching pinned node
// link ONLY when the Owner explicitly enabled kombify-account sign-in AND the
// current agent-link.json still matches the exact approved LinkKeyRef.
func HomeKombifySignInActive(root string) (HomeKombifySignInActiveLink, bool) {
	policy, err := LoadHomeKombifySignInPolicy(root)
	if err != nil || !policy.Enabled {
		return HomeKombifySignInActiveLink{}, false
	}
	link, err := LoadHomeAgentLink(root)
	if err != nil {
		return HomeKombifySignInActiveLink{}, false
	}
	if policy.LinkKeyRef != homeAgentLinkKeyRef(link) {
		return HomeKombifySignInActiveLink{}, false
	}
	return HomeKombifySignInActiveLink{Policy: policy, Link: link}, true
}
