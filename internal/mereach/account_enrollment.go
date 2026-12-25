package mereach

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/kombifyio/stackkits/internal/installer"
)

// A homelab enrolls at kombify Me in one of two ways. Without a kombify
// account the homelab registers itself and the person clicks a mail
// (Enroll). With one, a signed-in person confirms the address: the homelab
// prints a proof (RequestAccountEnrollment), the person's client hands it to
// kombify Me with the account's session, and the homelab then fetches its own
// key with the private key that signed the proof (EnrollConfirmed). The key
// therefore never passes through the client or the service in between.

const (
	recoverSigningPrefix   = "kombify-me-rotate-v1"
	challengePurposeRotate = "rotate"
)

var enrollmentUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// ErrEnrollmentNotRequested reports a confirmed enrollment for which this
// homelab holds no enrollment key.
var ErrEnrollmentNotRequested = errors.New("mereach: this homelab holds no enrollment key; run 'stackkit reach registration request' first")

// AccountEnrollmentRequest is the public proof a signed-in person's client
// posts unchanged to /v1/subdomains/auth/register of the kombify API. It holds
// no secret and works once, for this address and this key only.
type AccountEnrollmentRequest struct {
	Email     string `json:"email"`
	PublicKey string `json:"public_key"`
	Nonce     string `json:"nonce"`
	Signature string `json:"signature"`
}

// RequestAccountEnrollment signs a fresh enrollment proof with this homelab's
// enrollment key and creates that key when it does not exist yet. A repeat
// signs with the same key, so a lost answer never enrolls the homelab twice.
// It refuses when the homelab already holds a registration.
func RequestAccountEnrollment(ctx context.Context, workspace, apiRoot, email string, httpClient *http.Client) (AccountEnrollmentRequest, error) {
	apiRoot, err := enrollmentAPIRoot(apiRoot)
	if err != nil {
		return AccountEnrollmentRequest{}, err
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || !strings.Contains(email, "@") {
		return AccountEnrollmentRequest{}, errors.New("mereach: an owner email is required to register your homelab at kombify Me")
	}
	if _, err := LoadStoredRegistration(workspace); err == nil {
		return AccountEnrollmentRequest{}, errors.New("mereach: this homelab already holds a kombify Me registration; 'stackkit reach registration remove' gives it up")
	} else if !errors.Is(err, ErrNoRegistration) {
		return AccountEnrollmentRequest{}, err
	}
	privateKey, err := loadPrivateKeyFile(accountEnrollmentKeyPath(workspace))
	if errors.Is(err, os.ErrNotExist) {
		if _, privateKey, err = ed25519.GenerateKey(rand.Reader); err != nil {
			return AccountEnrollmentRequest{}, fmt.Errorf("mereach: generate Ed25519 enrollment key: %w", err)
		}
		// The name of the last enrollment belongs to the key before this one.
		if err = os.Remove(accountEnrollmentIDPath(workspace)); err == nil || errors.Is(err, os.ErrNotExist) {
			err = savePrivateKeyFile(accountEnrollmentKeyPath(workspace), privateKey)
		}
	}
	if err != nil {
		return AccountEnrollmentRequest{}, fmt.Errorf("mereach: keep the Ed25519 enrollment key in Owner custody: %w", err)
	}
	publicKey, err := EncodeEnrollmentPublicKey(privateKey.Public().(ed25519.PublicKey))
	if err != nil {
		return AccountEnrollmentRequest{}, err
	}
	challenge, err := RequestChallenge(ctx, apiRoot, challengePurposeEnrol, "", httpClient)
	if err != nil {
		return AccountEnrollmentRequest{}, enrollmentCallError("", err)
	}
	signature, err := SignEnrollmentChallenge(email, publicKey, challenge.Nonce, privateKey)
	if err != nil {
		return AccountEnrollmentRequest{}, err
	}
	return AccountEnrollmentRequest{Email: email, PublicKey: publicKey, Nonce: challenge.Nonce, Signature: signature}, nil
}

// EnrollConfirmed finishes an enrollment that a signed-in person confirmed at
// kombify Me: it fetches this homelab's registration key with a proof by the
// enrollment key, allocates the base and stores the registration. A repeat
// with a stored registration continues where the first run stopped.
func EnrollConfirmed(ctx context.Context, workspace, enrollmentID string, opts EnrollOptions) (EnrollResult, error) {
	lang := installer.ResolveLanguage(opts.AcceptLanguage)
	apiRoot, err := enrollmentAPIRoot(opts.API)
	if err != nil {
		return EnrollResult{}, err
	}
	enrollmentID = strings.ToLower(strings.TrimSpace(enrollmentID))
	if !enrollmentUUID.MatchString(enrollmentID) {
		return EnrollResult{}, errors.New("mereach: the enrollment id kombify Me answered is required")
	}
	homelabName := NormalizeHomelabName(opts.HomelabName)
	email := strings.ToLower(strings.TrimSpace(opts.Email))
	if !strings.Contains(email, "@") {
		return EnrollResult{}, errors.New("mereach: the owner email the enrollment was requested with is required")
	}

	stored, err := LoadStoredRegistration(workspace)
	switch {
	case err == nil && stored.EnrollmentID != enrollmentID:
		return EnrollResult{}, errors.New("mereach: this homelab already holds another kombify Me registration; 'stackkit reach registration remove' gives it up")
	case err == nil:
		if stored.HomelabName != "" {
			// The base is allocated once, under the name of the first run.
			homelabName = stored.HomelabName
		}
		result, err := finalizeAllocation(ctx, workspace, stored, homelabName, lang, opts.HTTP, true)
		var apiErr *APIError
		if !errors.Is(err, ErrEnrollmentKeyRevoked) && (!errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized) {
			return result, err
		}
		// An interrupted run replaced the stored key at kombify Me.
		if stored, err = renewStoredKey(ctx, workspace, apiRoot, stored, lang, opts.HTTP); err != nil {
			return EnrollResult{}, enrollmentCallError(lang, err)
		}
		return finalizeAllocation(ctx, workspace, stored, homelabName, lang, opts.HTTP, true)
	case !errors.Is(err, ErrNoRegistration):
		return EnrollResult{}, err
	}

	registration, err := recoverConfirmed(ctx, workspace, apiRoot, enrollmentID, lang, opts.HTTP)
	if err != nil {
		return EnrollResult{}, enrollmentCallError(lang, err)
	}
	registration.Email = email
	registration.HomelabName = homelabName
	// Kept before the base is allocated: a repeat then continues with this key.
	if err := SavePendingRegistration(workspace, registration); err != nil {
		return EnrollResult{}, fmt.Errorf("mereach: save the registration in Owner custody: %w", err)
	}
	return finalizeAllocation(ctx, workspace, registration, homelabName, lang, opts.HTTP, false)
}

// ReleaseConfirmed gives up a confirmed enrollment: kombify Me deletes its
// address and frees its place on the account. What this homelab stored of it
// goes with it, so that the next request starts with a new key. kombify Me
// denies the key of an enrollment it no longer holds, so exactly that denial
// means it is already released; every other refusal stays an error. It denies
// a wrong id the same way, so a denial takes only the key that once opened
// this enrollment (accountEnrollmentIDPath): the key of another one stays.
func ReleaseConfirmed(ctx context.Context, workspace, apiRoot, enrollmentID string, httpClient *http.Client) (RevokeEnrollmentResult, error) {
	apiRoot, err := enrollmentAPIRoot(apiRoot)
	if err != nil {
		return RevokeEnrollmentResult{}, err
	}
	enrollmentID = strings.ToLower(strings.TrimSpace(enrollmentID))
	if !enrollmentUUID.MatchString(enrollmentID) {
		return RevokeEnrollmentResult{}, errors.New("mereach: the enrollment id kombify Me answered is required")
	}
	stored, storedErr := LoadStoredRegistration(workspace)
	if storedErr != nil && !errors.Is(storedErr, ErrNoRegistration) {
		return RevokeEnrollmentResult{}, storedErr
	}
	holdsRegistration := storedErr == nil && stored.EnrollmentID == enrollmentID
	if holdsRegistration && stored.API != "" {
		// Another API root would deny a registration it never issued.
		apiRoot = stored.API
	}
	opened, err := openedEnrollment(workspace)
	if err != nil {
		return RevokeEnrollmentResult{}, err
	}
	ownKey := false
	if holdsRegistration {
		if ownKey, err = isAccountEnrollment(workspace, stored); err != nil {
			return RevokeEnrollmentResult{}, err
		}
	}
	var registration Registration
	switch {
	case holdsRegistration && ownKey:
		registration, err = renewStoredKey(ctx, workspace, apiRoot, stored, "", httpClient)
	case holdsRegistration:
		// Mailed or delivered: only its own registration key can release it.
		registration, err = stored, nil
	default:
		registration, err = recoverConfirmed(ctx, workspace, apiRoot, enrollmentID, "", httpClient)
	}
	result := RevokeEnrollmentResult{EnrollmentID: enrollmentID, AlreadyAbsent: true}
	switch {
	case err == nil:
		if result, err = (Client{Registration: registration, HTTP: httpClient}).RevokeEnrollment(ctx); err != nil {
			return RevokeEnrollmentResult{}, err
		}
	case errors.Is(err, errRecoveryDenied):
	case errors.Is(err, ErrEnrollmentNotRequested) && opened == enrollmentID:
		// Released before: the key went with its enrollment, the name stayed.
		return result, nil
	default:
		return RevokeEnrollmentResult{}, err
	}
	if holdsRegistration {
		if err := os.Remove(filepath.Join(custodyDir(workspace), registrationName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return result, err
		}
	}
	if opened, err = openedEnrollment(workspace); err != nil || opened != enrollmentID {
		return result, err
	}
	return result, removePrivateKeyFile(accountEnrollmentKeyPath(workspace))
}

// errRecoveryDenied reports that kombify Me holds no active enrollment under
// this id and this homelab's account key.
var errRecoveryDenied = errors.New("mereach: kombify Me holds no active enrollment with this id and key")

// renewStoredKey replaces the registration key of a stored account enrollment
// and keeps the new one before anything uses it: the earlier key is dead.
func renewStoredKey(ctx context.Context, workspace, apiRoot string, stored Registration, lang string, httpClient *http.Client) (Registration, error) {
	renewed, err := recoverConfirmed(ctx, workspace, apiRoot, stored.EnrollmentID, lang, httpClient)
	if err != nil {
		return Registration{}, err
	}
	stored.API, stored.APIKey, stored.PublicKey = renewed.API, renewed.APIKey, renewed.PublicKey
	if stored.Status == StatusActive {
		return stored, SaveRegistration(workspace, stored)
	}
	return stored, SavePendingRegistration(workspace, stored)
}

// accountEnrollmentIDPath names the enrollment the account key opened. It
// stays when that key is deleted and so tells a released enrollment from one
// this homelab never held the key of.
func accountEnrollmentIDPath(workspace string) string {
	return filepath.Join(custodyDir(workspace), "account-enrollment-id")
}

func openedEnrollment(workspace string) (string, error) {
	raw, err := os.ReadFile(accountEnrollmentIDPath(workspace))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(raw), err
}

// isAccountEnrollment reports whether the account enrollment key of this
// homelab belongs to registration.
func isAccountEnrollment(workspace string, registration Registration) (bool, error) {
	privateKey, err := loadPrivateKeyFile(accountEnrollmentKeyPath(workspace))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	publicKey, err := EncodeEnrollmentPublicKey(privateKey.Public().(ed25519.PublicKey))
	return err == nil && publicKey == registration.PublicKey, err
}

// ForgetUnusedAccountKey deletes the account enrollment key unless it opened
// an enrollment. That one still holds its address at kombify Me and only this
// key can release it, so the key stays and the enrollment id is returned.
func ForgetUnusedAccountKey(workspace string) (string, error) {
	opened, err := openedEnrollment(workspace)
	if err != nil {
		return "", err
	}
	if opened == "" {
		return "", removePrivateKeyFile(accountEnrollmentKeyPath(workspace))
	}
	if _, err := os.Stat(accountEnrollmentKeyPath(workspace)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		return "", err
	}
	return opened, nil
}

// recoverConfirmed fetches a fresh registration key of a confirmed enrollment
// with a proof by the enrollment key. Every earlier key stops working.
func recoverConfirmed(ctx context.Context, workspace, apiRoot, enrollmentID, lang string, httpClient *http.Client) (Registration, error) {
	privateKey, err := loadPrivateKeyFile(accountEnrollmentKeyPath(workspace))
	if errors.Is(err, os.ErrNotExist) {
		return Registration{}, ErrEnrollmentNotRequested
	}
	if err != nil {
		return Registration{}, err
	}
	publicKey, err := EncodeEnrollmentPublicKey(privateKey.Public().(ed25519.PublicKey))
	if err != nil {
		return Registration{}, err
	}
	challenge, err := RequestChallenge(ctx, apiRoot, challengePurposeRotate, lang, httpClient)
	if err != nil {
		return Registration{}, err
	}
	payload := recoverSigningPrefix + "\n" + enrollmentID + "\n" + publicKey + "\n" + challenge.Nonce
	var recovered RegisterResult
	if err := doAPIJSON(ctx, httpClient, http.MethodPost, apiRoot+"/auth/recover-key", "", lang, map[string]string{
		"enrollment_id": enrollmentID,
		"public_key":    publicKey,
		"nonce":         challenge.Nonce,
		"signature":     base64.RawURLEncoding.EncodeToString(ed25519.Sign(privateKey, []byte(payload))),
	}, &recovered); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			switch apiErr.Code {
			case "forbidden", "enrollment_pending_verification", "enrollment_key_revoked":
				// The second one also answers for a released enrollment: kombify Me
				// says it for every enrollment that is not active.
				return Registration{}, fmt.Errorf("%w: %w", errRecoveryDenied, err)
			}
		}
		return Registration{}, err
	}
	if !apiKey.MatchString(recovered.APIKey) || !strings.EqualFold(strings.TrimSpace(recovered.EnrollmentID), enrollmentID) {
		return Registration{}, errors.New("mereach: kombify Me did not return a valid registration key")
	}
	if err := os.WriteFile(accountEnrollmentIDPath(workspace), []byte(enrollmentID), 0o600); err != nil {
		return Registration{}, fmt.Errorf("mereach: keep the enrollment id in Owner custody: %w", err)
	}
	return Registration{
		API:          apiRoot,
		APIKey:       recovered.APIKey,
		UserID:       strings.TrimSpace(recovered.UserID),
		EnrollmentID: enrollmentID,
		PublicKey:    publicKey,
	}, nil
}

// SaveDeliveredRegistration stores the active registration a control plane
// allocated for this home and delivered sealed. It never replaces the
// registration of another base: that one may still carry a running tunnel.
func SaveDeliveredRegistration(workspace string, raw []byte) (Registration, error) {
	var registration Registration
	if json.Unmarshal(raw, &registration) != nil || registration.APIVersion != registrationAPIVersion || registration.Status != StatusActive {
		return Registration{}, errors.New("mereach: the delivered kombify Me registration is invalid")
	}
	stored, err := LoadStoredRegistration(workspace)
	if err == nil && stored.Base != registration.Base {
		return Registration{}, errors.New("mereach: this homelab already holds another kombify Me registration; 'stackkit reach registration remove' gives it up")
	}
	if err != nil && !errors.Is(err, ErrNoRegistration) {
		return Registration{}, err
	}
	return registration, SaveRegistration(workspace, registration)
}

func enrollmentAPIRoot(raw string) (string, error) {
	root := strings.TrimRight(strings.TrimSpace(raw), "/")
	if root == "" {
		root = DefaultAPI
	}
	return root, validAPI(root)
}

func enrollmentCallError(lang string, err error) error {
	if errors.Is(err, ErrEnrollmentNotRequested) {
		return err
	}
	lang = installer.ResolveLanguage(lang)
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return mapMeAPIError(lang, apiErr)
	}
	return Decision4GuidanceLang(lang, err, installer.Msg(lang, "me_unreachable"))
}
