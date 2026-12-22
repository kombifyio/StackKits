package identity

import (
	"bytes"
	"context"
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
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/foundation"
	"github.com/kombifyio/stackkits/internal/localevidence"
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
	HomeKombifySignInPolicySchema     = "stackkit.home-kombify-signin-policy/v1"
	HomeKombifySignInProjectionSchema = "stackkit.home-kombify-signin-projection/v1"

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

// HomeKombifySignInKey is the projected per-node Ed25519 verification key for
// kombify-account human sign-in assertions (typ: kombify-homelab-signin+jwt),
// derived from the pinned agent-link key without introducing a second trust
// store.
type HomeKombifySignInKey struct {
	Alg               string       `json:"alg"`
	Typ               string       `json:"typ"`
	Iss               string       `json:"iss"`
	Aud               string       `json:"aud"`
	Kid               string       `json:"kid"`
	JWK               HomeAgentJWK `json:"jwk"`
	JKT               string       `json:"jkt"`
	BindingGeneration int64        `json:"binding_generation"`
}

// HomeKombifySignInProjection is the secret-free local custody projection of
// kombify-account sign-in state: Owner enablement policy (default OFF),
// projected per-node Ed25519 sign-in key (typ: kombify-homelab-signin+jwt),
// validated sign-in origin, and D10 household member mapping. On an unlinked
// or offline homelab, Linked, Enabled and Active are all false with nil error.
type HomeKombifySignInProjection struct {
	Schema             string                `json:"schema"`
	Linked             bool                  `json:"linked"`
	Enabled            bool                  `json:"enabled"`
	Active             bool                  `json:"active"`
	FeatureFlagEnabled bool                  `json:"featureFlagEnabled"`
	SignInOrigin       string                `json:"signinOrigin,omitempty"`
	LinkKeyRef         string                `json:"linkKeyRef,omitempty"`
	ApprovedBy         string                `json:"approvedBy,omitempty"`
	UpdatedAt          *time.Time            `json:"updatedAt,omitempty"`
	ServerID           string                `json:"serverId,omitempty"`
	TenantID           string                `json:"tenantId,omitempty"`
	OwnerSubject       string                `json:"ownerSubject,omitempty"`
	SignInKey          *HomeKombifySignInKey `json:"signinKey,omitempty"`
	Subjects           []HomeAgentSubject    `json:"subjects,omitempty"`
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
	if err := writeHomeKombifySignInPolicy(root, policy); err != nil {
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
	if err := writeHomeKombifySignInPolicy(root, policy); err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	return policy, nil
}

// AwaitEnableHomeKombifySignIn waits for the Owner to approve request in the
// Hub with a fresh, single-use passkey step-up bound to the exact current
// pinned node link and sign-in origin, re-verifies that the link did not
// change while waiting, and persists enablement in kombify-signin-policy.json.
func AwaitEnableHomeKombifySignIn(ctx context.Context, root, signinOrigin string, request HomeOwnerStepUpRequest, poll time.Duration) (HomeKombifySignInPolicy, error) {
	action, req, err := HomeKombifySignInEnableStepUpAction(root, signinOrigin)
	if err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	if request.Action != action {
		return HomeKombifySignInPolicy{}, ErrHomeStepUpDenied
	}
	approver, err := AwaitHomeOwnerStepUp(ctx, root, request, poll)
	if err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	// Re-check that the pinned agent link did not rotate, change owner, or
	// get removed while awaiting the Owner's approval.
	_, currentReq, err := HomeKombifySignInEnableStepUpAction(root, signinOrigin)
	if err != nil || currentReq != req {
		return HomeKombifySignInPolicy{}, ErrHomeKombifySignInPolicyRefused
	}
	policy := HomeKombifySignInPolicy{
		Schema:       HomeKombifySignInPolicySchema,
		Enabled:      true,
		LinkKeyRef:   req.LinkKeyRef,
		SignInOrigin: req.SignInOrigin,
		ApprovedBy:   approver,
		UpdatedAt:    time.Now().UTC().Truncate(time.Second),
	}
	if err := writeHomeKombifySignInPolicy(root, policy); err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	return policy, nil
}

// AwaitDisableHomeKombifySignIn waits for the Owner to approve request in the
// Hub with a fresh, single-use passkey step-up bound to the disable action,
// then disables kombify-account sign-in without modifying agent-link.json.
func AwaitDisableHomeKombifySignIn(ctx context.Context, root string, request HomeOwnerStepUpRequest, poll time.Duration) (HomeKombifySignInPolicy, error) {
	action, err := HomeKombifySignInDisableStepUpAction()
	if err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	if request.Action != action {
		return HomeKombifySignInPolicy{}, ErrHomeStepUpDenied
	}
	approver, err := AwaitHomeOwnerStepUp(ctx, root, request, poll)
	if err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	policy := HomeKombifySignInPolicy{
		Schema:     HomeKombifySignInPolicySchema,
		Enabled:    false,
		ApprovedBy: approver,
		UpdatedAt:  time.Now().UTC().Truncate(time.Second),
	}
	if err := writeHomeKombifySignInPolicy(root, policy); err != nil {
		return HomeKombifySignInPolicy{}, err
	}
	return policy, nil
}

func writeHomeKombifySignInPolicy(root string, policy HomeKombifySignInPolicy) error {
	raw, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	return writeHomePrivate(root, homeKombifySignInPolicyPath, raw, false)
}

// DefaultHomeKombifySignInOrigin resolves the canonical HTTPS sign-in origin
// from this node's local identity runtime custody, preferring the Hub origin
// (https://base.<domain> on an own domain) and falling back to the Pocket ID
// sign-in origin (including the key-bound https://h<hash>.kombifyid.com site).
// Local-only and kombify.me origins fail closed with
// ErrHomeKombifySignInPolicyRefused.
func DefaultHomeKombifySignInOrigin(root string) (string, error) {
	if hub, ok := homeHubOrigin(root); ok {
		if canonical, valid := ParseHomeKombifySignInOrigin(hub); valid {
			return canonical, nil
		}
	}
	if address, err := localevidence.LocalIdentityRuntimeAddress(root); err == nil {
		if canonical, valid := ParseHomeKombifySignInOrigin("https://" + address.ServiceHost("base")); valid {
			return canonical, nil
		}
		if canonical, valid := ParseHomeKombifySignInOrigin(address.PocketIDOrigin()); valid {
			return canonical, nil
		}
	}
	if address, err := homeIdentityAddress(root); err == nil {
		if canonical, valid := ParseHomeKombifySignInOrigin(address.PocketIDOrigin()); valid {
			return canonical, nil
		}
	}
	return "", ErrHomeKombifySignInPolicyRefused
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

// LoadHomeKombifySignInProjection returns the secret-free local custody
// projection combining the Owner policy (default OFF), the per-node Ed25519
// sign-in key (typ: kombify-homelab-signin+jwt), the validated sign-in origin,
// and the D10 household member mapping. Unlinked or offline homelabs return
// Linked=false, Enabled=false, Active=false with nil error; corrupt custody
// files fail closed.
func LoadHomeKombifySignInProjection(root string) (HomeKombifySignInProjection, error) {
	policy, err := LoadHomeKombifySignInPolicy(root)
	if err != nil {
		return HomeKombifySignInProjection{}, err
	}
	link, linkErr := LoadHomeAgentLink(root)
	if linkErr != nil && !errors.Is(linkErr, ErrHomeAgentLinkAbsent) {
		return HomeKombifySignInProjection{}, linkErr
	}
	linked := linkErr == nil
	projection := HomeKombifySignInProjection{
		Schema:             HomeKombifySignInProjectionSchema,
		Linked:             linked,
		Enabled:            policy.Enabled,
		FeatureFlagEnabled: HomeKombifySignInFeatureEnabled(),
		ApprovedBy:         policy.ApprovedBy,
	}
	if !policy.UpdatedAt.IsZero() {
		updatedAt := policy.UpdatedAt.UTC()
		projection.UpdatedAt = &updatedAt
	}
	if policy.Enabled {
		projection.SignInOrigin = policy.SignInOrigin
		projection.LinkKeyRef = policy.LinkKeyRef
	}
	if linked {
		projection.ServerID = link.ServerID
		projection.TenantID = link.TenantID
		projection.OwnerSubject = link.OwnerSubject
		projection.SignInKey = &HomeKombifySignInKey{
			Alg:               link.Key.Alg,
			Typ:               HomeKombifySignInAssertionType,
			Iss:               HomeKombifySignInIssuer,
			Aud:               link.Key.Aud,
			Kid:               link.Key.Kid,
			JWK:               link.Key.JWK,
			JKT:               link.Key.JKT,
			BindingGeneration: link.Key.BindingGeneration,
		}
		projection.Subjects = slices.Clone(link.Subjects)
		projection.Active = policy.Enabled && policy.LinkKeyRef == homeAgentLinkKeyRef(link)
	}
	return projection, nil
}
