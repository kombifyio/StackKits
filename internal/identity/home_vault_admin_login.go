package identity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
)

// The vault's admin login in the Hub. Vaultwarden's admin page asks for a token
// that only the server's Owner custody holds. The Owner reads it in the Hub
// after a passkey sign-in for exactly this action. The browser makes a one-time
// key and the step-up's challenge is the digest of its public half, so whoever
// carries the request, the core server included, cannot name another key. The
// host-side identity signer verifies the step-up itself, reads the token and
// answers only with an envelope that key opens (recovery_sealed.go).
const (
	// HomeVaultAdminLoginPath takes {"key", "stepUp"}: the browser's one-time
	// P-256 public key and the ID token of the passkey sign-in that names it.
	HomeVaultAdminLoginPath = "/api/v1/identity/home/vault-admin-login"
	// HomeSignerVaultAdminLoginPath is the same request at the signer.
	HomeSignerVaultAdminLoginPath = "/v1/vault-admin-login"
	// VaultAdminLoginEnvelopeSchema is the envelope of the token.
	VaultAdminLoginEnvelopeSchema = "stackkit.vault-admin-login-envelope/v1"
	// HomeStepUpVaultAdminLogin approves showing the token to one browser key.
	HomeStepUpVaultAdminLogin HomeStepUpClass = "vault-admin-login"
	// RecoveryNoticeVaultAdminLoginShown tells the Owner's devices about it.
	RecoveryNoticeVaultAdminLoginShown = "vault-admin-login-shown"

	vaultAdminLoginContext  = "stackkit-vault-admin-login/v1"
	vaultAdminLoginWorkload = "vault"
	vaultAdminLoginModule   = "stackkits-vaultwarden-runtime"
	vaultAdminLoginSlot     = "admin-token"
	// The one custody reference the signer reads here. The plan file only says
	// whether the vault is Vaultwarden: `generate` rewrites it before an Apply.
	vaultAdminLoginRef   = "secret://workloads/" + vaultAdminLoginWorkload + "/" + vaultAdminLoginSlot // #nosec G101 -- A custody reference, not a credential.
	vaultAdminLoginLimit = 12                                                                          // per hour, whatever the outcome
)

// ErrHomeVaultAdminLoginMissing says that the applied homelab has no vault with
// an admin login.
var ErrHomeVaultAdminLoginMissing = errors.New("identity: this homelab has no vault with an admin login")

type vaultAdminLoginRequest struct {
	Key    string `json:"key"`
	StepUp string `json:"stepUp"`
}

// VaultAdminLoginAction is the one action the step-up approves. The Hub names
// it itself (hub/app.js) and never takes it from an answer.
func VaultAdminLoginAction() (HomeStepUpAction, error) {
	return NewHomeStepUpAction(HomeStepUpVaultAdminLogin, struct {
		Workload string `json:"workload"`
		Module   string `json:"module"`
		Slot     string `json:"slot"`
	}{vaultAdminLoginWorkload, vaultAdminLoginModule, vaultAdminLoginSlot})
}

// VaultAdminLoginChallenge is the step-up challenge for one browser key.
func VaultAdminLoginChallenge(key string) string {
	digest := sha256.Sum256([]byte(vaultAdminLoginContext + "\x00" + key))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

// revealVaultAdminLogin runs only in the host-side signer.
func revealVaultAdminLogin(root string, request vaultAdminLoginRequest, now time.Time) (RecoveryEnvelope, error) {
	key, err := ParseRecoveryEnvelopeKey(request.Key)
	if err != nil {
		return RecoveryEnvelope{}, ErrHomeStepUpDenied
	}
	action, err := VaultAdminLoginAction()
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	owner, err := recoveryOwnerSubject(root)
	if err != nil {
		return RecoveryEnvelope{}, ErrHomeStepUpDenied
	}
	if _, err := VerifyHomeStepUp(root, action, HomeStepUpApprover{Account: owner}, VaultAdminLoginChallenge(request.Key), request.StepUp, now); err != nil {
		return RecoveryEnvelope{}, ErrHomeStepUpDenied
	}
	ref, err := appliedVaultAdminTokenRef(root)
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	token, err := localevidence.ResolveLocalSecretMaterial(root, ref)
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	defer clear(token)
	envelope, err := sealRecoveryEnvelope(key, VaultAdminLoginEnvelopeSchema, "", struct {
		AdminToken string `json:"adminToken"`
	}{string(token)})
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	// The notice comes first: a reading nobody is told about does not happen.
	return envelope, noteVaultAdminLoginShown(root, owner, now)
}

// appliedVaultAdminTokenRef returns the token's reference when the plan selects
// Vaultwarden with it. Neither the request nor the plan can name another secret.
func appliedVaultAdminTokenRef(root string) (string, error) {
	raw, err := readHomePrivate(root, homeResolvedPlanPath, homeResolvedPlanMaxBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return "", ErrHomeVaultAdminLoginMissing
	}
	if err != nil {
		return "", err
	}
	var plan struct {
		Workloads []struct {
			ID          string `json:"id"`
			Alternative struct {
				ModuleRef string `json:"moduleRef"`
			} `json:"alternative"`
			SecretRefs map[string]string `json:"secretRefs"`
		} `json:"workloads"`
	}
	if json.Unmarshal(raw, &plan) != nil {
		return "", errors.New("identity: unreadable applied plan")
	}
	for _, workload := range plan.Workloads {
		if workload.ID != vaultAdminLoginWorkload || workload.Alternative.ModuleRef != vaultAdminLoginModule {
			continue
		}
		if workload.SecretRefs[vaultAdminLoginSlot] == vaultAdminLoginRef {
			return vaultAdminLoginRef, nil
		}
	}
	return "", ErrHomeVaultAdminLoginMissing
}

// noteVaultAdminLoginShown records the reading in the recovery notices, which
// the Hub pushes to the Owner's devices. An Authority without recovery set up
// has no such notices; it only logs the reading.
func noteVaultAdminLoginShown(root, owner string, now time.Time) error {
	registry, err := loadHomeDeviceRegistry(root)
	if err != nil {
		return err
	}
	err = updateRecoveryState(root, false, func(state *recoveryState, _ bool) error {
		addRecoveryNotice(root, state, RecoveryNoticeVaultAdminLoginShown, "hub", nil, now.UTC())
		notice := &state.Notices[len(state.Notices)-1]
		for _, device := range registry.Devices {
			if device.AccountSubject == owner && device.Active(now) && !slices.Contains(notice.Devices, device.ID) {
				notice.Devices = append(notice.Devices, device.ID)
			}
		}
		return nil
	})
	if errors.Is(err, ErrRecoveryNotConfigured) {
		slog.Warn("the vault's admin login was shown to the Owner; no notice, because recovery is not set up on this Authority")
		return nil
	}
	return err
}

// homeSignerVaultAdminLoginHandler answers the core's forwarded request.
func homeSignerVaultAdminLoginHandler(root string) http.HandlerFunc {
	limiter := &homeSignerLimiter{}
	return func(w http.ResponseWriter, r *http.Request) {
		var request vaultAdminLoginRequest
		if !decodeHomeJSON(r.Body, homeIdentityMaxBodyBytes, &request, false) {
			denyHomeIdentity(w, http.StatusBadRequest, "invalid_request", false)
			return
		}
		now := time.Now()
		if !limiter.allow(now, vaultAdminLoginLimit) {
			writeVaultAdminLogin(w, RecoveryEnvelope{}, ErrHomeEnrollmentRateLimited)
			return
		}
		envelope, err := revealVaultAdminLogin(root, request, now)
		if err != nil {
			slog.Warn("the vault's admin login was not shown", "error", err)
		}
		writeVaultAdminLogin(w, envelope, err)
	}
}

func writeVaultAdminLogin(w http.ResponseWriter, envelope RecoveryEnvelope, err error) {
	switch {
	case errors.Is(err, ErrHomeStepUpDenied):
		denyHomeIdentity(w, http.StatusForbidden, "step_up_required", false)
	case errors.Is(err, ErrHomeVaultAdminLoginMissing):
		denyHomeIdentity(w, http.StatusNotFound, "not_found", false)
	case errors.Is(err, ErrHomeEnrollmentRateLimited):
		denyHomeIdentity(w, http.StatusTooManyRequests, "rate_limited", true)
	case err != nil:
		denyHomeIdentity(w, http.StatusServiceUnavailable, "workspace_unavailable", true)
	default:
		writeHomeIdentityJSON(w, http.StatusOK, envelope)
	}
}

// RevealVaultAdminLogin forwards the request to the signer. The core holds only
// the envelope.
func (c *homeSignerClient) RevealVaultAdminLogin(ctx context.Context, key, stepUp string) (RecoveryEnvelope, error) {
	body, err := json.Marshal(vaultAdminLoginRequest{Key: key, StepUp: stepUp})
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://identity-signer"+HomeSignerVaultAdminLoginPath, bytes.NewReader(body))
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := c.client.Do(request)
	if err != nil {
		return RecoveryEnvelope{}, errors.New("identity: the host-side identity signer is unreachable")
	}
	defer func() { _ = response.Body.Close() }()
	var answer struct {
		RecoveryEnvelope
		Reason string `json:"reason_code"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&answer) != nil {
		return RecoveryEnvelope{}, errors.New("identity: unreadable answer of the host-side identity signer")
	}
	switch {
	case response.StatusCode == http.StatusOK && answer.Schema == VaultAdminLoginEnvelopeSchema:
		return answer.RecoveryEnvelope, nil
	case answer.Reason == "step_up_required":
		return RecoveryEnvelope{}, ErrHomeStepUpDenied
	case answer.Reason == "not_found":
		return RecoveryEnvelope{}, ErrHomeVaultAdminLoginMissing
	case answer.Reason == "rate_limited":
		return RecoveryEnvelope{}, ErrHomeEnrollmentRateLimited
	}
	return RecoveryEnvelope{}, errors.New("identity: the host-side identity signer refused the vault's admin login")
}

// registerHomeVaultAdminLoginRoute mounts the Hub's route: an active device of
// the Owner that may act, at home and away alike.
func registerHomeVaultAdminLoginRoute(mux *http.ServeMux, root string, signer HomeAuthoritySigner) {
	mux.Handle("POST "+HomeVaultAdminLoginPath, homeDeviceAuthenticated(root, func(w http.ResponseWriter, r *http.Request, _ *HomeVerifier, _ HomeAuthentication, actor HomeActor) {
		if !actor.Owner {
			denyHomeIdentity(w, http.StatusNotFound, "not_found", false)
			return
		}
		var request vaultAdminLoginRequest
		if !decodeHomeJSON(r.Body, homeIdentityMaxBodyBytes, &request, false) {
			denyHomeIdentity(w, http.StatusBadRequest, "invalid_request", false)
			return
		}
		registry, err := loadHomeDeviceRegistry(root)
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
			return
		}
		if homeActorInUndoWindow(registry.Devices, actor, time.Now()) {
			denyHomeIdentity(w, http.StatusForbidden, "acting_device_in_undo_window", false)
			return
		}
		if signer == nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "workspace_unavailable", true)
			return
		}
		envelope, err := signer.RevealVaultAdminLogin(r.Context(), request.Key, request.StepUp)
		writeVaultAdminLogin(w, envelope, err)
	}))
}
