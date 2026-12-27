package mereach

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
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
