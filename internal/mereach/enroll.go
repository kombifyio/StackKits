package mereach

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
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
