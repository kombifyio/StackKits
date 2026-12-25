package mereach

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/installer"
)

const (
	defaultPollInterval   = 3 * time.Second
	defaultVerifyTimeout  = 10 * time.Minute
	enrollSigningPrefix   = "kombify-me-enroll-v1"
	challengePurposeEnrol = "enroll"
)

var (
	// ErrVerificationPending reports an enrollment whose verification link has
	// not been clicked yet.
	ErrVerificationPending = errors.New("mereach: email verification is still pending")
	// ErrVerificationExpired reports a pending enrollment whose verification
	// link expired before activation.
	ErrVerificationExpired = errors.New("mereach: pending email verification expired")
	// ErrVerificationTimeout reports that email verification did not arrive
	// before the wait deadline.
	ErrVerificationTimeout = errors.New("mereach: email verification did not complete before timeout")
	// ErrNonInteractiveRegistrationRequired reports a non-interactive run with
	// no staged Me registration in custody.
	ErrNonInteractiveRegistrationRequired = errors.New("mereach: non-interactive run has no verified kombify Me registration")
	// ErrInvalidSignature reports a rejected Ed25519 proof-of-possession signature.
	ErrInvalidSignature = errors.New("mereach: invalid Ed25519 proof-of-possession signature")
	// ErrInvalidNonce reports an unrecognized or malformed challenge nonce.
	ErrInvalidNonce = errors.New("mereach: invalid enrollment challenge nonce")
	// ErrNonceExpired reports a challenge nonce whose TTL elapsed before register.
	ErrNonceExpired = errors.New("mereach: enrollment challenge nonce expired")
	// ErrNonceReplayed reports a single-use challenge nonce that was already consumed.
	ErrNonceReplayed = errors.New("mereach: enrollment challenge nonce already used")
	// ErrEnrollmentCapReached reports that the account reached its homelab enrollment cap.
	ErrEnrollmentCapReached = errors.New("mereach: account homelab enrollment cap reached")
	// ErrEnrollmentKeyAlreadyRegistered reports that this Ed25519 key is already enrolled.
	ErrEnrollmentKeyAlreadyRegistered = errors.New("mereach: enrollment key is already registered")
	// ErrEnrollmentKeyRevoked reports that this homelab's enrollment key was revoked.
	ErrEnrollmentKeyRevoked = errors.New("mereach: enrollment key was revoked")
	// ErrEnrollmentBaseBound reports that this enrollment key is already bound to a base.
	ErrEnrollmentBaseBound = errors.New("mereach: enrollment key is already bound to a homelab base")
	// ErrBaseAddressTaken reports that the requested homelab base name is already taken by another user.
	ErrBaseAddressTaken = errors.New("mereach: homelab base name is already taken")
	// ErrAccountSuspended reports that the kombify Me account is suspended.
	ErrAccountSuspended = errors.New("mereach: kombify Me account is suspended")
	// ErrRegistrationIdentityUnavailable reports a registration identity conflict at Me.
	ErrRegistrationIdentityUnavailable = errors.New("mereach: registration identity unavailable")
	// ErrQuotaExceeded reports that the account reached its homelab base address limit at Me.
	ErrQuotaExceeded = errors.New("mereach: kombify Me address limit reached")
	// ErrRateLimited reports that Me rate-limited enrollment attempts.
	ErrRateLimited = errors.New("mereach: kombify Me rate-limited enrollment attempts")
	// ErrMeUnreachable reports a network or provider failure reaching kombify Me.
	ErrMeUnreachable = errors.New("mereach: kombify Me is unreachable")
)

// ChallengeResult is the single-use challenge returned by POST /auth/challenge.
type ChallengeResult struct {
	Nonce         string `json:"nonce"`
	Purpose       string `json:"purpose"`
	ExpiresAt     string `json:"expires_at,omitempty"`
	Algorithm     string `json:"algorithm,omitempty"`
	SigningFormat string `json:"signing_format,omitempty"`
}

// RegisterResult is the non-secret metadata plus one-time API key returned by
// POST /auth/register. Never log or print APIKey.
type RegisterResult struct {
	UserID           string `json:"user_id"`
	EnrollmentID     string `json:"enrollment_id,omitempty"`
	APIKey           string `json:"api_key,omitempty"`
	Status           string `json:"status"`
	AccountStatus    string `json:"account_status,omitempty"`
	EnrollmentStatus string `json:"enrollment_status,omitempty"`
	PublicKey        string `json:"public_key,omitempty"`
	KeyLabel         string `json:"key_label,omitempty"`
	DeliveryID       string `json:"delivery_id,omitempty"`
	Message          string `json:"message,omitempty"`
}

// EnrollmentInfo is the key-bound (or legacy) enrollment block returned by GET /auth/me.
type EnrollmentInfo struct {
	ID                string `json:"id"`
	Status            string `json:"status"` // "pending" | "active" | "revoked"
	PublicKey         string `json:"public_key,omitempty"`
	KeyLabel          string `json:"key_label,omitempty"`
	BaseSubdomainID   string `json:"base_subdomain_id,omitempty"`
	BaseSubdomainName string `json:"base_subdomain_name,omitempty"`
	IsLegacy          bool   `json:"is_legacy"`
	CreatedAt         string `json:"created_at,omitempty"`
	LastUsedAt        string `json:"last_used_at,omitempty"`
}

// AccountProfile is the response of GET /auth/me.
type AccountProfile struct {
	ID                string          `json:"id"`
	Email             string          `json:"email"`
	Status            string          `json:"status"` // "pending_verification" | "active" | "suspended"
	DeviceFingerprint string          `json:"device_fingerprint,omitempty"`
	MaxBaseSubdomains int             `json:"max_base_subdomains,omitempty"`
	MaxEnrollments    int             `json:"max_enrollments,omitempty"`
	TotalSubdomains   int             `json:"total_subdomains,omitempty"`
	Enrollment        *EnrollmentInfo `json:"enrollment,omitempty"`
}

// effectiveEnrollmentStatus resolves the enrollment activation state from GET /auth/me.
// Account suspension always wins; otherwise key-bound enrollments are governed by
// enrollment.status (even when account status is already "active" from an earlier homelab).
func (p AccountProfile) effectiveEnrollmentStatus() string {
	if strings.EqualFold(strings.TrimSpace(p.Status), "suspended") {
		return "suspended"
	}
	if p.Enrollment != nil && strings.TrimSpace(p.Enrollment.Status) != "" {
		return strings.ToLower(strings.TrimSpace(p.Enrollment.Status))
	}
	switch strings.ToLower(strings.TrimSpace(p.Status)) {
	case StatusActive:
		return "active"
	case StatusPendingVerification:
		return "pending"
	default:
		return strings.ToLower(strings.TrimSpace(p.Status))
	}
}

// AllocatedBase is the response of POST /subdomains/auto-register.
type AllocatedBase struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	FQDN   string `json:"fqdn"`
	Status string `json:"status"`
}

// EnrollOptions configures the automatic self-hosted kombify Me enrollment,
// verification wait, resume and base-allocation chain.
type EnrollOptions struct {
	Email          string
	HomelabName    string
	API            string
	AcceptLanguage string
	NonInteractive bool
	Wait           bool
	PollInterval   time.Duration
	Timeout        time.Duration
	HTTP           *http.Client
	// OnPending is invoked once before waiting for email verification so the
	// caller can show a plain localized instruction sentence.
	OnPending func(email string)
}

// EnrollResult is the verified registration and install zone produced by Enroll.
type EnrollResult struct {
	Domain       string
	Registration Registration
	Reused       bool
}

// EncodeEnrollmentPublicKey encodes a raw 32-byte Ed25519 public key as the
// 43-character unpadded base64url string expected by kombify Me.
func EncodeEnrollmentPublicKey(pub ed25519.PublicKey) (string, error) {
	if len(pub) != ed25519.PublicKeySize {
		return "", errors.New("mereach: invalid Ed25519 public key length")
	}
	encoded := base64.RawURLEncoding.EncodeToString(pub)
	if !publicKeyB64URL.MatchString(encoded) {
		return "", errors.New("mereach: encoded Ed25519 public key has unexpected format")
	}
	return encoded, nil
}

// SignEnrollmentChallenge signs the exact UTF-8 proof-of-possession payload
// "kombify-me-enroll-v1\n<trimmed lowercase email>\n<public_key>\n<nonce>"
// and returns the 86-character unpadded base64url signature.
func SignEnrollmentChallenge(email, publicKey, nonce string, privateKey ed25519.PrivateKey) (string, error) {
	if len(privateKey) != ed25519.PrivateKeySize {
		return "", errors.New("mereach: invalid Ed25519 private key")
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || !strings.Contains(email, "@") {
		return "", errors.New("mereach: owner email is required to sign enrollment challenge")
	}
	if !publicKeyB64URL.MatchString(publicKey) {
		return "", errors.New("mereach: public key must be 43-character unpadded base64url")
	}
	if !challengeNonceHex.MatchString(nonce) {
		return "", errors.New("mereach: challenge nonce must be 64 lowercase hex characters")
	}
	payload := enrollSigningPrefix + "\n" + email + "\n" + publicKey + "\n" + nonce
	sig := ed25519.Sign(privateKey, []byte(payload))
	encoded := base64.RawURLEncoding.EncodeToString(sig)
	if !signatureB64URL.MatchString(encoded) {
		return "", errors.New("mereach: encoded Ed25519 signature has unexpected format")
	}
	return encoded, nil
}

// NormalizeHomelabName shapes a workspace or stack name into a valid Me
// homelab_name component (lowercase letters, digits and hyphens, max 32 chars).
func NormalizeHomelabName(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	var out strings.Builder
	pendingDash := false
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if pendingDash && out.Len() > 0 {
				out.WriteByte('-')
			}
			pendingDash = false
			out.WriteRune(r)
			continue
		}
		if out.Len() > 0 {
			pendingDash = true
		}
	}
	name := strings.Trim(out.String(), "-")
	if len(name) > 32 {
		name = strings.TrimRight(name[:32], "-")
	}
	if name == "" {
		return "homelab"
	}
	return name
}

func defaultHTTPClient(custom *http.Client) *http.Client {
	if custom != nil {
		return custom
	}
	return &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func doAPIJSON(ctx context.Context, client *http.Client, method, endpoint, key, acceptLanguage string, body any, out any) error {
	var payload []byte
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = raw
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	if key != "" {
		req.Header.Set("X-Kombify-API-Key", key)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if strings.TrimSpace(acceptLanguage) != "" {
		req.Header.Set("Accept-Language", strings.TrimSpace(acceptLanguage))
	}
	resp, err := defaultHTTPClient(client).Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrMeUnreachable, err)
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	_ = resp.Body.Close()
	if readErr != nil {
		return fmt.Errorf("%w: %w", ErrMeUnreachable, readErr)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("mereach: Me answered an unreadable body: %w", err)
		}
		return nil
	}
	return parseAPIError(resp.StatusCode, raw)
}

// RequestChallenge fetches a single-use Ed25519 proof-of-possession challenge
// nonce from POST /auth/challenge.
func RequestChallenge(ctx context.Context, apiRoot, purpose, acceptLanguage string, httpClient *http.Client) (ChallengeResult, error) {
	if err := validAPI(apiRoot); err != nil {
		return ChallengeResult{}, err
	}
	if strings.TrimSpace(purpose) == "" {
		purpose = challengePurposeEnrol
	}
	endpoint := strings.TrimRight(apiRoot, "/") + "/auth/challenge"
	var res ChallengeResult
	if err := doAPIJSON(ctx, httpClient, http.MethodPost, endpoint, "", acceptLanguage, map[string]string{
		"purpose": purpose,
	}, &res); err != nil {
		return ChallengeResult{}, err
	}
	res.Nonce = strings.ToLower(strings.TrimSpace(res.Nonce))
	if !challengeNonceHex.MatchString(res.Nonce) {
		return ChallengeResult{}, errors.New("mereach: kombify Me returned an invalid challenge nonce")
	}
	return res, nil
}

// RegisterEnrollment starts (or refreshes) self-hosted kombify Me homelab
// enrollment with Ed25519 proof of possession. The returned APIKey is issued
// once on 201 and must be stored in Owner custody immediately.
func RegisterEnrollment(ctx context.Context, apiRoot, email, publicKey, nonce, signature, acceptLanguage string, httpClient *http.Client) (RegisterResult, error) {
	if err := validAPI(apiRoot); err != nil {
		return RegisterResult{}, err
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || !strings.Contains(email, "@") {
		return RegisterResult{}, errors.New("mereach: owner email is required for kombify Me registration")
	}
	if !publicKeyB64URL.MatchString(publicKey) {
		return RegisterResult{}, errors.New("mereach: public key must be 43-character unpadded base64url")
	}
	if !challengeNonceHex.MatchString(nonce) {
		return RegisterResult{}, errors.New("mereach: challenge nonce must be 64 lowercase hex characters")
	}
	if !signatureB64URL.MatchString(signature) {
		return RegisterResult{}, errors.New("mereach: signature must be 86-character unpadded base64url")
	}
	endpoint := strings.TrimRight(apiRoot, "/") + "/auth/register"
	var res RegisterResult
	err := doAPIJSON(ctx, httpClient, http.MethodPost, endpoint, "", acceptLanguage, map[string]string{
		"email":      email,
		"public_key": publicKey,
		"nonce":      nonce,
		"signature":  signature,
	}, &res)
	if err != nil {
		return RegisterResult{}, err
	}
	return res, nil
}

// AccountStatus reads the authenticated account and enrollment profile from
// GET /auth/me.
func (c Client) AccountStatus(ctx context.Context) (AccountProfile, error) {
	if err := validAPI(c.Registration.API); err != nil {
		return AccountProfile{}, err
	}
	if !apiKey.MatchString(c.Registration.APIKey) {
		return AccountProfile{}, errors.New("mereach: valid kbi_ key is required")
	}
	endpoint := strings.TrimRight(c.Registration.API, "/") + "/auth/me"
	var profile AccountProfile
	if err := doAPIJSON(ctx, c.HTTP, http.MethodGet, endpoint, c.Registration.APIKey, "", nil, &profile); err != nil {
		return AccountProfile{}, err
	}
	return profile, nil
}

// ConfirmsAddress reports whether Me activated this very enrollment key, which
// it does only after the link in its mail to email was opened. A suspended
// account, a key without its own confirmation and another address do not count.
func (p AccountProfile) ConfirmsAddress(email, publicKey string) bool {
	return p.Enrollment != nil && !p.Enrollment.IsLegacy && p.effectiveEnrollmentStatus() == "active" &&
		publicKey != "" && p.Enrollment.PublicKey == publicKey &&
		strings.TrimSpace(email) != "" && strings.EqualFold(strings.TrimSpace(p.Email), strings.TrimSpace(email))
}

// AutoRegisterBase idempotently allocates the self-hosted base
// sh-<homelab_name>-<key_label>.<Zone> for the authenticated enrollment key.
// Me derives the label from the enrolled Ed25519 key (or legacy binding);
// device_fingerprint is never sent.
func (c Client) AutoRegisterBase(ctx context.Context, homelabName string) (AllocatedBase, error) {
	if err := validAPI(c.Registration.API); err != nil {
		return AllocatedBase{}, err
	}
	if !apiKey.MatchString(c.Registration.APIKey) {
		return AllocatedBase{}, errors.New("mereach: valid kbi_ key is required")
	}
	payload := map[string]string{
		"homelab_name": NormalizeHomelabName(homelabName),
		"kind":         "self-hosted",
	}
	endpoint := strings.TrimRight(c.Registration.API, "/") + "/subdomains/auto-register"
	var base AllocatedBase
	if err := doAPIJSON(ctx, c.HTTP, http.MethodPost, endpoint, c.Registration.APIKey, "", payload, &base); err != nil {
		return AllocatedBase{}, err
	}
	base.Name = strings.ToLower(strings.TrimSpace(base.Name))
	if !baseLabel.MatchString(base.Name) {
		return AllocatedBase{}, errors.New("mereach: kombify Me returned an invalid base label")
	}
	expectedFQDN := base.Name + "." + Zone
	if base.FQDN != "" && !strings.EqualFold(base.FQDN, expectedFQDN) {
		return AllocatedBase{}, errors.New("mereach: kombify Me returned an unexpected install zone")
	}
	base.FQDN = expectedFQDN
	return base, nil
}

// RevokeEnrollmentResult is the response of DELETE /auth/enrollments/{id} or
// the local status when revoking and removing a stored registration.
// kombify Me returns base_deleted as a string (the deleted base name) or null.
type RevokeEnrollmentResult struct {
	EnrollmentID    string          `json:"enrollment_id,omitempty"`
	Status          string          `json:"status,omitempty"`
	BaseDeletedRaw  json.RawMessage `json:"base_deleted,omitempty"`
	BaseDeletedName string          `json:"-"`
	BaseDeleted     bool            `json:"-"`
	AlreadyAbsent   bool            `json:"-"`
	// AccountKeyKept reports the key of an account enrollment without a stored
	// registration: only its enrollment id can release that one.
	AccountKeyKept bool `json:"-"`
	Legacy         bool `json:"-"`
}

func (r *RevokeEnrollmentResult) resolveBaseDeleted() {
	raw := bytes.TrimSpace(r.BaseDeletedRaw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return
	}
	var name string
	if err := json.Unmarshal(raw, &name); err == nil {
		name = strings.TrimSpace(name)
		if name != "" {
			r.BaseDeletedName = name
			r.BaseDeleted = true
		}
		return
	}
	var flag bool
	if err := json.Unmarshal(raw, &flag); err == nil {
		r.BaseDeleted = flag
	}
}

// RevokeEnrollment self-revokes this key-bound enrollment at kombify Me via
// DELETE /auth/enrollments/{id}, freeing its enrollment cap slot and deleting
// its bound base in the same transaction. Legacy registrations without an
// enrollment ID return Legacy=true without failing.
func (c Client) RevokeEnrollment(ctx context.Context) (RevokeEnrollmentResult, error) {
	if err := validAPI(c.Registration.API); err != nil {
		return RevokeEnrollmentResult{}, err
	}
	if !apiKey.MatchString(c.Registration.APIKey) {
		return RevokeEnrollmentResult{}, errors.New("mereach: valid kbi_ key is required")
	}
	enrollmentID := strings.TrimSpace(c.Registration.EnrollmentID)
	if enrollmentID == "" {
		profile, err := c.AccountStatus(ctx)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) && (apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusGone) {
				return RevokeEnrollmentResult{AlreadyAbsent: true}, nil
			}
			return RevokeEnrollmentResult{}, err
		}
		if profile.Enrollment == nil || profile.Enrollment.IsLegacy || strings.TrimSpace(profile.Enrollment.ID) == "" {
			return RevokeEnrollmentResult{Legacy: true}, nil
		}
		enrollmentID = strings.TrimSpace(profile.Enrollment.ID)
	}
	endpoint := strings.TrimRight(c.Registration.API, "/") + "/auth/enrollments/" + url.PathEscape(enrollmentID)
	var result RevokeEnrollmentResult
	if err := doAPIJSON(ctx, c.HTTP, http.MethodDelete, endpoint, c.Registration.APIKey, "", nil, &result); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && (apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusGone) {
			return RevokeEnrollmentResult{EnrollmentID: enrollmentID, AlreadyAbsent: true}, nil
		}
		return RevokeEnrollmentResult{}, err
	}
	if result.EnrollmentID == "" {
		result.EnrollmentID = enrollmentID
	}
	result.resolveBaseDeleted()
	return result, nil
}

// RevokeAndRemoveRegistration revokes the stored key-bound enrollment at
// kombify Me via DELETE /auth/enrollments/{id} before deleting the local
// registration and Ed25519 key from Owner custody so removed homelabs stop
// counting toward the account enrollment cap.
func RevokeAndRemoveRegistration(ctx context.Context, workspace string, httpClient *http.Client) (RevokeEnrollmentResult, error) {
	reg, err := LoadStoredRegistration(workspace)
	if errors.Is(err, ErrNoRegistration) {
		if rmErr := RemoveRegistration(workspace); rmErr != nil {
			return RevokeEnrollmentResult{}, rmErr
		}
		_, keyErr := os.Stat(accountEnrollmentKeyPath(workspace))
		return RevokeEnrollmentResult{AlreadyAbsent: true, AccountKeyKept: keyErr == nil}, nil
	}
	if err != nil {
		return RevokeEnrollmentResult{}, err
	}
	// Of an account enrollment the stored key may be dead: an interrupted run
	// replaced it at kombify Me. Its account key still releases it.
	accountEnrollment, err := isAccountEnrollment(workspace, reg)
	if err != nil {
		return RevokeEnrollmentResult{}, err
	}
	var res RevokeEnrollmentResult
	if accountEnrollment {
		res, err = ReleaseConfirmed(ctx, workspace, reg.API, reg.EnrollmentID, httpClient)
	} else {
		res, err = Client{Registration: reg, HTTP: httpClient}.RevokeEnrollment(ctx)
	}
	if err != nil {
		return RevokeEnrollmentResult{}, err
	}
	if rmErr := RemoveRegistration(workspace); rmErr != nil {
		return res, rmErr
	}
	return res, nil
}

// Decision4GuidanceLang formats the localized fail-closed stop message with
// the two ways forward required by owner decision D-2026-12-16-06 for states
// where no email verification is currently pending.
func Decision4GuidanceLang(lang string, cause error, summary string) error {
	resolved := installer.ResolveLanguage(lang)
	return fmt.Errorf("%s (%w).\n%s", summary, cause, installer.Msg(resolved, "me_two_ways_forward"))
}

// Decision4GuidancePendingLang formats the localized fail-closed stop message
// for states where an email verification link is genuinely pending in the
// person's inbox.
func Decision4GuidancePendingLang(lang string, cause error, summary string) error {
	resolved := installer.ResolveLanguage(lang)
	return fmt.Errorf("%s (%w).\n%s", summary, cause, installer.Msg(resolved, "me_two_ways_forward_pending"))
}

func withServerGuidance(summary string, apiErr *APIError) string {
	if apiErr == nil || apiErr.UserGuidance == nil {
		return summary
	}
	extra := strings.TrimSpace(apiErr.PlanEntitlementGuidance())
	if extra == "" {
		return summary
	}
	return summary + "\n" + extra
}

// mapMeAPIError maps every kombify Me / Gateway error code truthfully to its
// typed sentinel error, localized explanation, server user_guidance (when
// supplied) and actionable next steps.
func mapMeAPIError(lang string, apiErr *APIError) error {
	if apiErr.IsPlanEntitlementRefusal() {
		return fmt.Errorf("kombify Me refused enrollment (me_ingress_plan_required):\n%s", apiErr.PlanEntitlementGuidance())
	}
	code := strings.ToLower(strings.TrimSpace(apiErr.Code))
	msg := strings.ToLower(strings.TrimSpace(apiErr.Message))

	switch code {
	case "invalid_signature":
		return Decision4GuidanceLang(lang, ErrInvalidSignature, withServerGuidance(installer.Msg(lang, "me_invalid_signature"), apiErr))
	case "invalid_nonce":
		return Decision4GuidanceLang(lang, ErrInvalidNonce, withServerGuidance(installer.Msg(lang, "me_invalid_nonce"), apiErr))
	case "nonce_expired":
		return Decision4GuidanceLang(lang, ErrNonceExpired, withServerGuidance(installer.Msg(lang, "me_nonce_expired"), apiErr))
	case "nonce_replayed":
		return Decision4GuidanceLang(lang, ErrNonceReplayed, withServerGuidance(installer.Msg(lang, "me_nonce_replayed"), apiErr))
	case "enrollment_cap_reached":
		return Decision4GuidanceLang(lang, ErrEnrollmentCapReached, withServerGuidance(installer.Msg(lang, "me_enrollment_cap_reached"), apiErr))
	case "enrollment_key_already_registered":
		return Decision4GuidanceLang(lang, ErrEnrollmentKeyAlreadyRegistered, withServerGuidance(installer.Msg(lang, "me_enrollment_key_already_registered"), apiErr))
	case "enrollment_key_revoked":
		return Decision4GuidanceLang(lang, ErrEnrollmentKeyRevoked, withServerGuidance(installer.Msg(lang, "me_enrollment_key_revoked"), apiErr))
	case "enrollment_base_bound":
		return Decision4GuidanceLang(lang, ErrEnrollmentBaseBound, withServerGuidance(installer.Msg(lang, "me_enrollment_base_bound"), apiErr))
	case "account_suspended":
		return Decision4GuidanceLang(lang, ErrAccountSuspended, withServerGuidance(installer.Msg(lang, "me_account_suspended"), apiErr))
	case "rate_limited":
		return Decision4GuidanceLang(lang, ErrRateLimited, withServerGuidance(installer.Msg(lang, "me_rate_limited"), apiErr))
	case "enrollment_pending_verification", "account_not_verified":
		return Decision4GuidancePendingLang(lang, ErrVerificationPending, withServerGuidance(installer.Msg(lang, "me_verification_pending"), apiErr))
	case "enrollment_expired", "verification_expired", "token_expired":
		return Decision4GuidanceLang(lang, ErrVerificationExpired, withServerGuidance(installer.Msg(lang, "me_verification_expired"), apiErr))
	case "quota_exceeded":
		return Decision4GuidanceLang(lang, ErrQuotaExceeded, withServerGuidance(installer.Msg(lang, "me_quota_exceeded", strings.TrimSpace(apiErr.Message)), apiErr))
	case "registration_identity_denied", "registration_identity_mismatch":
		return Decision4GuidanceLang(lang, apiErr, withServerGuidance(installer.Msg(lang, "me_identity_denied"), apiErr))
	case "registration_identity_unavailable":
		return Decision4GuidanceLang(lang, ErrRegistrationIdentityUnavailable, withServerGuidance(installer.Msg(lang, "me_identity_unavailable"), apiErr))
	case "delivery_failed", "provider_offline":
		return Decision4GuidanceLang(lang, apiErr, withServerGuidance(installer.Msg(lang, "me_verification_unavailable"), apiErr))
	}

	switch apiErr.Status {
	case http.StatusGone:
		return Decision4GuidanceLang(lang, ErrVerificationExpired, withServerGuidance(installer.Msg(lang, "me_verification_expired"), apiErr))
	case http.StatusTooManyRequests:
		if apiErr.IsQuotaExceeded() {
			return Decision4GuidanceLang(lang, ErrQuotaExceeded, withServerGuidance(installer.Msg(lang, "me_quota_exceeded", strings.TrimSpace(apiErr.Message)), apiErr))
		}
		return Decision4GuidanceLang(lang, ErrRateLimited, withServerGuidance(installer.Msg(lang, "me_rate_limited"), apiErr))
	case http.StatusForbidden:
		if strings.Contains(msg, "suspended") {
			return Decision4GuidanceLang(lang, ErrAccountSuspended, withServerGuidance(installer.Msg(lang, "me_account_suspended"), apiErr))
		}
		if strings.Contains(msg, "pending") {
			return Decision4GuidancePendingLang(lang, ErrVerificationPending, withServerGuidance(installer.Msg(lang, "me_verification_pending"), apiErr))
		}
		return Decision4GuidanceLang(lang, apiErr, withServerGuidance(installer.Msg(lang, "me_refused"), apiErr))
	case http.StatusBadGateway, http.StatusServiceUnavailable:
		return Decision4GuidanceLang(lang, apiErr, withServerGuidance(installer.Msg(lang, "me_verification_unavailable"), apiErr))
	default:
		return Decision4GuidanceLang(lang, apiErr, withServerGuidance(installer.Msg(lang, "me_refused"), apiErr))
	}
}

// Enroll executes the complete fail-closed kombify Me Ed25519 proof-of-possession
// enrollment, resume, verification wait and base allocation chain. It never
// falls back to lab.home and never leaves an orphan custody key after a failed call.
func Enroll(ctx context.Context, workspace string, opts EnrollOptions) (EnrollResult, error) {
	lang := installer.ResolveLanguage(opts.AcceptLanguage)
	apiRoot := strings.TrimRight(strings.TrimSpace(opts.API), "/")
	if apiRoot == "" {
		apiRoot = DefaultAPI
	}
	if err := validAPI(apiRoot); err != nil {
		return EnrollResult{}, err
	}
	pollInterval := opts.PollInterval
	if pollInterval <= 0 {
		pollInterval = defaultPollInterval
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultVerifyTimeout
	}
	homelabName := NormalizeHomelabName(opts.HomelabName)

	stored, loadErr := LoadStoredRegistration(workspace)
	switch {
	case loadErr == nil && stored.Status == StatusActive && stored.Base != "":
		return verifyExistingRegistration(ctx, workspace, apiRoot, stored, homelabName, opts, lang, pollInterval, timeout, false)
	case loadErr == nil:
		return resumePendingRegistration(ctx, workspace, apiRoot, stored, homelabName, opts, lang, pollInterval, timeout, false)
	case !errors.Is(loadErr, ErrNoRegistration):
		return EnrollResult{}, loadErr
	}

	// No registration in custody.
	if opts.NonInteractive {
		return EnrollResult{}, Decision4GuidanceLang(
			lang,
			ErrNonInteractiveRegistrationRequired,
			installer.Msg(lang, "me_non_interactive_required"),
		)
	}
	return startFreshEnrollment(ctx, workspace, apiRoot, opts.Email, homelabName, opts, lang, pollInterval, timeout, false)
}

func startFreshEnrollment(ctx context.Context, workspace, apiRoot, rawEmail, homelabName string, opts EnrollOptions, lang string, pollInterval, timeout time.Duration, freshAttempted bool) (EnrollResult, error) {
	email := strings.ToLower(strings.TrimSpace(rawEmail))
	if email == "" || !strings.Contains(email, "@") {
		return EnrollResult{}, errors.New("mereach: an owner email is required to register your homelab at kombify Me")
	}

	// Write the Ed25519 custody key 0600 before contacting Me so a crash right
	// after 201 cannot lose the key; clean it up immediately if challenge or
	// register fails so a failed call never leaves an orphan key on disk.
	pubKey, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return EnrollResult{}, fmt.Errorf("mereach: generate Ed25519 enrollment key: %w", err)
	}
	pubB64, err := EncodeEnrollmentPublicKey(pubKey)
	if err != nil {
		return EnrollResult{}, err
	}
	if err := saveEnrollmentPrivateKey(workspace, privKey); err != nil {
		return EnrollResult{}, fmt.Errorf("mereach: save Ed25519 enrollment key in Owner custody: %w", err)
	}

	challenge, err := RequestChallenge(ctx, apiRoot, challengePurposeEnrol, lang, opts.HTTP)
	if err != nil {
		_ = removeEnrollmentPrivateKey(workspace)
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			return EnrollResult{}, mapMeAPIError(lang, apiErr)
		}
		return EnrollResult{}, Decision4GuidanceLang(lang, err, installer.Msg(lang, "me_unreachable"))
	}
	sigB64, err := SignEnrollmentChallenge(email, pubB64, challenge.Nonce, privKey)
	if err != nil {
		_ = removeEnrollmentPrivateKey(workspace)
		return EnrollResult{}, err
	}
	regResp, err := RegisterEnrollment(ctx, apiRoot, email, pubB64, challenge.Nonce, sigB64, lang, opts.HTTP)
	if err != nil {
		_ = removeEnrollmentPrivateKey(workspace)
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			return EnrollResult{}, mapMeAPIError(lang, apiErr)
		}
		return EnrollResult{}, Decision4GuidanceLang(lang, err, installer.Msg(lang, "me_unreachable"))
	}
	if !apiKey.MatchString(regResp.APIKey) {
		_ = removeEnrollmentPrivateKey(workspace)
		return EnrollResult{}, errors.New("mereach: kombify Me did not return a valid registration key")
	}

	pending := Registration{
		API:          apiRoot,
		APIKey:       regResp.APIKey,
		UserID:       strings.TrimSpace(regResp.UserID),
		EnrollmentID: strings.TrimSpace(regResp.EnrollmentID),
		PublicKey:    pubB64,
		KeyLabel:     strings.TrimSpace(regResp.KeyLabel),
		Email:        email,
		HomelabName:  homelabName,
		Status:       StatusPendingVerification,
	}
	if err := SavePendingRegistration(workspace, pending); err != nil {
		// Neither failure direction may orphan: revoke the freshly created
		// enrollment at Me (best effort) and delete the local key.
		if pending.EnrollmentID != "" {
			revokeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_, _ = (Client{Registration: pending, HTTP: opts.HTTP}).RevokeEnrollment(revokeCtx)
			cancel()
		}
		_ = removeEnrollmentPrivateKey(workspace)
		return EnrollResult{}, fmt.Errorf("mereach: save pending registration in Owner custody: %w", err)
	}

	enrollmentActive := strings.EqualFold(strings.TrimSpace(regResp.EnrollmentStatus), StatusActive) ||
		(strings.TrimSpace(regResp.EnrollmentStatus) == "" && strings.EqualFold(strings.TrimSpace(regResp.Status), StatusActive))
	if enrollmentActive {
		return finalizeAllocation(ctx, workspace, pending, homelabName, lang, opts.HTTP, false)
	}
	return waitAndFinalize(ctx, workspace, apiRoot, pending, homelabName, opts, lang, pollInterval, timeout, freshAttempted)
}

func isExpiredOrRevokedAPIError(apiErr *APIError) (expired bool, revoked bool) {
	if apiErr == nil {
		return false, false
	}
	code := strings.ToLower(strings.TrimSpace(apiErr.Code))
	if code == "enrollment_key_revoked" {
		return false, true
	}
	if code == "enrollment_expired" || code == "verification_expired" || code == "token_expired" {
		return true, false
	}
	if apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusGone {
		return true, false
	}
	return false, false
}

func resetAndRestartOrFail(ctx context.Context, workspace, apiRoot, fallbackEmail, homelabName string, opts EnrollOptions, lang string, pollInterval, timeout time.Duration, freshAttempted bool, sentinel error, msgKey string, apiErr *APIError) (EnrollResult, error) {
	_ = RemoveRegistration(workspace)
	if !opts.NonInteractive && !freshAttempted {
		email := strings.TrimSpace(opts.Email)
		if email == "" {
			email = strings.TrimSpace(fallbackEmail)
		}
		if email != "" && strings.Contains(email, "@") {
			return startFreshEnrollment(ctx, workspace, apiRoot, email, homelabName, opts, lang, pollInterval, timeout, true)
		}
	}
	return EnrollResult{}, Decision4GuidanceLang(lang, sentinel, withServerGuidance(installer.Msg(lang, msgKey), apiErr))
}

func verifyExistingRegistration(ctx context.Context, workspace, apiRoot string, reg Registration, homelabName string, opts EnrollOptions, lang string, pollInterval, timeout time.Duration, freshAttempted bool) (EnrollResult, error) {
	if reg.HomelabName != "" {
		homelabName = reg.HomelabName
	}
	client := Client{Registration: reg, HTTP: opts.HTTP}
	view, err := client.Tunnel(ctx)
	if err == nil {
		if view.Base != reg.Base {
			return EnrollResult{}, errors.New("mereach: kombify Me returned a different base than the saved registration")
		}
		return EnrollResult{Domain: reg.Base + "." + Zone, Registration: reg, Reused: true}, nil
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		code := strings.ToLower(strings.TrimSpace(apiErr.Code))
		if apiErr.Status == http.StatusForbidden && (code == "enrollment_pending_verification" || code == "account_not_verified") {
			pending := reg
			pending.Status = StatusPendingVerification
			if opts.NonInteractive || !opts.Wait {
				return EnrollResult{}, Decision4GuidancePendingLang(lang, ErrVerificationPending, installer.Msg(lang, "me_verification_pending"))
			}
			return refreshAndWaitPending(ctx, workspace, apiRoot, pending, homelabName, opts, lang, pollInterval, timeout, freshAttempted)
		}
		if apiErr.IsPlanEntitlementRefusal() {
			return EnrollResult{}, fmt.Errorf("kombify Me refused tunnel access (me_ingress_plan_required):\n%s", apiErr.PlanEntitlementGuidance())
		}
		if expired, revoked := isExpiredOrRevokedAPIError(apiErr); expired || revoked {
			// For an already-active registration, a bare 401 means the enrollment key
			// was revoked or rejected (not an expired verification link). Do not delete
			// local custody on an unattended non-interactive 401.
			isActiveKey401 := apiErr.Status == http.StatusUnauthorized && strings.TrimSpace(apiErr.Code) == ""
			if revoked || isActiveKey401 {
				if opts.NonInteractive {
					return EnrollResult{}, Decision4GuidanceLang(lang, ErrEnrollmentKeyRevoked, withServerGuidance(installer.Msg(lang, "me_enrollment_key_revoked"), apiErr))
				}
				return resetAndRestartOrFail(ctx, workspace, apiRoot, reg.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrEnrollmentKeyRevoked, "me_enrollment_key_revoked", apiErr)
			}
			return resetAndRestartOrFail(ctx, workspace, apiRoot, reg.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrVerificationExpired, "me_verification_expired", apiErr)
		}
		if code == "account_suspended" {
			return EnrollResult{}, mapMeAPIError(lang, apiErr)
		}
		return EnrollResult{}, Decision4GuidanceLang(lang, apiErr, installer.Msg(lang, "me_verify_saved_failed"))
	}
	return EnrollResult{}, Decision4GuidanceLang(lang, ErrMeUnreachable, installer.Msg(lang, "me_verify_saved_unreachable"))
}

func resumePendingRegistration(ctx context.Context, workspace, apiRoot string, pending Registration, homelabName string, opts EnrollOptions, lang string, pollInterval, timeout time.Duration, freshAttempted bool) (EnrollResult, error) {
	if pending.HomelabName != "" {
		homelabName = pending.HomelabName
	}
	if strings.TrimSpace(pending.API) != "" {
		apiRoot = strings.TrimRight(strings.TrimSpace(pending.API), "/")
	}
	client := Client{Registration: pending, HTTP: opts.HTTP}
	profile, err := client.AccountStatus(ctx)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			if expired, revoked := isExpiredOrRevokedAPIError(apiErr); expired || revoked {
				if revoked {
					return resetAndRestartOrFail(ctx, workspace, apiRoot, pending.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrEnrollmentKeyRevoked, "me_enrollment_key_revoked", apiErr)
				}
				return resetAndRestartOrFail(ctx, workspace, apiRoot, pending.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrVerificationExpired, "me_verification_expired", apiErr)
			}
			return EnrollResult{}, mapMeAPIError(lang, apiErr)
		}
		return EnrollResult{}, Decision4GuidanceLang(lang, err, installer.Msg(lang, "me_check_status_failed"))
	}
	return handleProfileState(ctx, workspace, apiRoot, pending, homelabName, profile, opts, lang, pollInterval, timeout, true, freshAttempted)
}

func handleProfileState(ctx context.Context, workspace, apiRoot string, pending Registration, homelabName string, profile AccountProfile, opts EnrollOptions, lang string, pollInterval, timeout time.Duration, reused, freshAttempted bool) (EnrollResult, error) {
	if pending.Email == "" && strings.TrimSpace(profile.Email) != "" {
		pending.Email = strings.ToLower(strings.TrimSpace(profile.Email))
	}
	if profile.Enrollment != nil {
		if pending.EnrollmentID == "" && strings.TrimSpace(profile.Enrollment.ID) != "" {
			pending.EnrollmentID = strings.TrimSpace(profile.Enrollment.ID)
		}
		if pending.KeyLabel == "" && strings.TrimSpace(profile.Enrollment.KeyLabel) != "" {
			pending.KeyLabel = strings.TrimSpace(profile.Enrollment.KeyLabel)
		}
		if pending.Base == "" && baseLabel.MatchString(strings.ToLower(strings.TrimSpace(profile.Enrollment.BaseSubdomainName))) {
			pending.Base = strings.ToLower(strings.TrimSpace(profile.Enrollment.BaseSubdomainName))
		}
	}
	switch profile.effectiveEnrollmentStatus() {
	case "active":
		return finalizeAllocation(ctx, workspace, pending, homelabName, lang, opts.HTTP, reused)
	case "pending":
		if opts.NonInteractive || !opts.Wait {
			return EnrollResult{}, Decision4GuidancePendingLang(lang, ErrVerificationPending, installer.Msg(lang, "me_verification_pending"))
		}
		return refreshAndWaitPending(ctx, workspace, apiRoot, pending, homelabName, opts, lang, pollInterval, timeout, freshAttempted)
	case "suspended":
		return EnrollResult{}, Decision4GuidanceLang(lang, ErrAccountSuspended, installer.Msg(lang, "me_account_suspended"))
	case "revoked":
		return resetAndRestartOrFail(ctx, workspace, apiRoot, pending.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrEnrollmentKeyRevoked, "me_enrollment_key_revoked", nil)
	case "expired":
		return resetAndRestartOrFail(ctx, workspace, apiRoot, pending.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrVerificationExpired, "me_verification_expired", nil)
	default:
		return EnrollResult{}, Decision4GuidanceLang(lang, fmt.Errorf("enrollment status %q", profile.effectiveEnrollmentStatus()), installer.Msg(lang, "me_not_active"))
	}
}

// refreshAndWaitPending re-signs a fresh challenge with the stored Ed25519 key
// and repeats POST /auth/register on resume so a lost or missed verification
// mail is refreshed without requiring any manual command.
func refreshAndWaitPending(ctx context.Context, workspace, apiRoot string, pending Registration, homelabName string, opts EnrollOptions, lang string, pollInterval, timeout time.Duration, freshAttempted bool) (EnrollResult, error) {
	if strings.TrimSpace(pending.API) != "" {
		apiRoot = strings.TrimRight(strings.TrimSpace(pending.API), "/")
	}
	storedEmail := strings.ToLower(strings.TrimSpace(pending.Email))
	requestedEmail := strings.ToLower(strings.TrimSpace(opts.Email))
	if !opts.NonInteractive && !freshAttempted && requestedEmail != "" && strings.Contains(requestedEmail, "@") && storedEmail != "" && requestedEmail != storedEmail {
		// The person supplied a corrected email on re-run: self-revoke the old
		// pending enrollment best-effort at kombify Me, clear local custody, and
		// start a fresh enrollment to the corrected address.
		revokeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, _ = (Client{Registration: pending, HTTP: opts.HTTP}).RevokeEnrollment(revokeCtx)
		cancel()
		_ = RemoveRegistration(workspace)
		return startFreshEnrollment(ctx, workspace, apiRoot, requestedEmail, homelabName, opts, lang, pollInterval, timeout, true)
	}
	email := storedEmail
	if email == "" {
		email = requestedEmail
	}
	if pending.PublicKey != "" {
		privKey, keyErr := loadEnrollmentPrivateKey(workspace)
		if keyErr != nil || email == "" || !strings.Contains(email, "@") {
			// Custody key missing/unreadable for a pending key-bound enrollment:
			// remove stale registration and start fresh in the same interactive run.
			return resetAndRestartOrFail(ctx, workspace, apiRoot, email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrVerificationExpired, "me_verification_expired", nil)
		}
		challenge, err := RequestChallenge(ctx, apiRoot, challengePurposeEnrol, lang, opts.HTTP)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				if apiErr.Status == http.StatusTooManyRequests {
					// A valid verification mail was already sent recently; continue
					// waiting for confirmation instead of failing the run.
					return waitAndFinalize(ctx, workspace, apiRoot, pending, homelabName, opts, lang, pollInterval, timeout, freshAttempted)
				}
				return EnrollResult{}, mapMeAPIError(lang, apiErr)
			}
			return EnrollResult{}, Decision4GuidanceLang(lang, err, installer.Msg(lang, "me_unreachable"))
		}
		sigB64, err := SignEnrollmentChallenge(email, pending.PublicKey, challenge.Nonce, privKey)
		if err != nil {
			return EnrollResult{}, err
		}
		regResp, err := RegisterEnrollment(ctx, apiRoot, email, pending.PublicKey, challenge.Nonce, sigB64, lang, opts.HTTP)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				if expired, revoked := isExpiredOrRevokedAPIError(apiErr); expired || revoked {
					if revoked {
						return resetAndRestartOrFail(ctx, workspace, apiRoot, email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrEnrollmentKeyRevoked, "me_enrollment_key_revoked", apiErr)
					}
					return resetAndRestartOrFail(ctx, workspace, apiRoot, email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrVerificationExpired, "me_verification_expired", apiErr)
				}
				code := strings.ToLower(strings.TrimSpace(apiErr.Code))
				if code == "enrollment_key_already_registered" {
					// The person may have clicked the link between AccountStatus and RegisterEnrollment.
					profile, statusErr := (Client{Registration: pending, HTTP: opts.HTTP}).AccountStatus(ctx)
					if statusErr == nil && profile.effectiveEnrollmentStatus() == "active" {
						return finalizeAllocation(ctx, workspace, pending, homelabName, lang, opts.HTTP, true)
					}
				}
				if apiErr.Status == http.StatusTooManyRequests {
					// A valid verification mail was already sent recently; continue
					// waiting for confirmation instead of failing the run.
					return waitAndFinalize(ctx, workspace, apiRoot, pending, homelabName, opts, lang, pollInterval, timeout, freshAttempted)
				}
				return EnrollResult{}, mapMeAPIError(lang, apiErr)
			}
			return EnrollResult{}, Decision4GuidanceLang(lang, err, installer.Msg(lang, "me_unreachable"))
		}
		// If Me returned 201 with a fresh key (for instance if the old pending row
		// expired between AccountStatus and RegisterEnrollment), persist it.
		if apiKey.MatchString(regResp.APIKey) {
			pending.APIKey = regResp.APIKey
			if strings.TrimSpace(regResp.UserID) != "" {
				pending.UserID = strings.TrimSpace(regResp.UserID)
			}
			if strings.TrimSpace(regResp.EnrollmentID) != "" {
				pending.EnrollmentID = strings.TrimSpace(regResp.EnrollmentID)
			}
			if strings.TrimSpace(regResp.KeyLabel) != "" {
				pending.KeyLabel = strings.TrimSpace(regResp.KeyLabel)
			}
			if err := SavePendingRegistration(workspace, pending); err != nil {
				return EnrollResult{}, fmt.Errorf("mereach: update pending registration in Owner custody: %w", err)
			}
		}
		enrollmentActive := strings.EqualFold(strings.TrimSpace(regResp.EnrollmentStatus), StatusActive) ||
			(strings.TrimSpace(regResp.EnrollmentStatus) == "" && strings.EqualFold(strings.TrimSpace(regResp.Status), StatusActive))
		if enrollmentActive {
			return finalizeAllocation(ctx, workspace, pending, homelabName, lang, opts.HTTP, false)
		}
	}
	return waitAndFinalize(ctx, workspace, apiRoot, pending, homelabName, opts, lang, pollInterval, timeout, freshAttempted)
}

func waitAndFinalize(ctx context.Context, workspace, apiRoot string, pending Registration, homelabName string, opts EnrollOptions, lang string, pollInterval, timeout time.Duration, freshAttempted bool) (EnrollResult, error) {
	if opts.NonInteractive || !opts.Wait {
		return EnrollResult{}, Decision4GuidancePendingLang(lang, ErrVerificationPending, installer.Msg(lang, "me_verification_pending"))
	}
	if opts.OnPending != nil {
		email := pending.Email
		if email == "" {
			email = opts.Email
		}
		opts.OnPending(email)
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	client := Client{Registration: pending, HTTP: opts.HTTP}
	for {
		select {
		case <-ctx.Done():
			return EnrollResult{}, Decision4GuidancePendingLang(lang, ErrVerificationTimeout, installer.Msg(lang, "me_verification_interrupted"))
		case <-deadline.C:
			return EnrollResult{}, Decision4GuidancePendingLang(lang, ErrVerificationTimeout, installer.Msg(lang, "me_verification_timeout"))
		case <-ticker.C:
			profile, err := client.AccountStatus(ctx)
			if err != nil {
				var apiErr *APIError
				if errors.As(err, &apiErr) {
					if expired, revoked := isExpiredOrRevokedAPIError(apiErr); expired || revoked {
						if revoked {
							return resetAndRestartOrFail(ctx, workspace, apiRoot, pending.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrEnrollmentKeyRevoked, "me_enrollment_key_revoked", apiErr)
						}
						return resetAndRestartOrFail(ctx, workspace, apiRoot, pending.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrVerificationExpired, "me_verification_expired", apiErr)
					}
					if apiErr.Status == http.StatusForbidden {
						return EnrollResult{}, mapMeAPIError(lang, apiErr)
					}
				}
				continue
			}
			switch profile.effectiveEnrollmentStatus() {
			case "active":
				if profile.Enrollment != nil && pending.Base == "" && baseLabel.MatchString(strings.ToLower(strings.TrimSpace(profile.Enrollment.BaseSubdomainName))) {
					pending.Base = strings.ToLower(strings.TrimSpace(profile.Enrollment.BaseSubdomainName))
				}
				return finalizeAllocation(ctx, workspace, pending, homelabName, lang, opts.HTTP, false)
			case "pending":
				continue
			case "suspended":
				return EnrollResult{}, Decision4GuidanceLang(lang, ErrAccountSuspended, installer.Msg(lang, "me_account_suspended"))
			case "revoked":
				return resetAndRestartOrFail(ctx, workspace, apiRoot, pending.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrEnrollmentKeyRevoked, "me_enrollment_key_revoked", nil)
			case "expired":
				return resetAndRestartOrFail(ctx, workspace, apiRoot, pending.Email, homelabName, opts, lang, pollInterval, timeout, freshAttempted, ErrVerificationExpired, "me_verification_expired", nil)
			default:
				return EnrollResult{}, Decision4GuidanceLang(lang, fmt.Errorf("enrollment status %q", profile.effectiveEnrollmentStatus()), installer.Msg(lang, "me_not_active"))
			}
		}
	}
}

func finalizeAllocation(ctx context.Context, workspace string, reg Registration, homelabName, lang string, httpClient *http.Client, reused bool) (EnrollResult, error) {
	client := Client{Registration: reg, HTTP: httpClient}
	if reg.Base == "" {
		base, err := client.AutoRegisterBase(ctx, homelabName)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				if apiErr.IsPlanEntitlementRefusal() {
					return EnrollResult{}, fmt.Errorf("kombify Me refused base allocation (me_ingress_plan_required):\n%s", apiErr.PlanEntitlementGuidance())
				}
				code := strings.ToLower(strings.TrimSpace(apiErr.Code))
				if code == "enrollment_pending_verification" || code == "enrollment_base_bound" || code == "account_suspended" || code == "enrollment_key_revoked" || code == "rate_limited" || apiErr.Status == http.StatusTooManyRequests || apiErr.IsQuotaExceeded() {
					return EnrollResult{}, mapMeAPIError(lang, apiErr)
				}
				if apiErr.Status == http.StatusConflict {
					return EnrollResult{}, Decision4GuidanceLang(lang, ErrBaseAddressTaken, withServerGuidance(installer.Msg(lang, "me_base_address_taken"), apiErr))
				}
			}
			return EnrollResult{}, Decision4GuidanceLang(lang, err, installer.Msg(lang, "me_allocation_failed"))
		}
		reg.Base = base.Name
	} else {
		view, err := client.Tunnel(ctx)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) && apiErr.IsPlanEntitlementRefusal() {
				return EnrollResult{}, fmt.Errorf("kombify Me refused tunnel access (me_ingress_plan_required):\n%s", apiErr.PlanEntitlementGuidance())
			}
			return EnrollResult{}, Decision4GuidanceLang(lang, err, installer.Msg(lang, "me_confirm_base_failed"))
		}
		if view.Base != reg.Base {
			return EnrollResult{}, errors.New("mereach: kombify Me returned a different base than the saved registration")
		}
	}
	reg.Status = StatusActive
	if err := SaveRegistration(workspace, reg); err != nil {
		return EnrollResult{}, fmt.Errorf("mereach: save active registration in Owner custody: %w", err)
	}
	return EnrollResult{
		Domain:       reg.Base + "." + Zone,
		Registration: reg,
		Reused:       reused,
	}, nil
}
