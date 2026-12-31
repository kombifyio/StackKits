package identity

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/passkeylink"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

// LocalRecoveryPasskeyIssuer mints the Owner's one-time Pocket ID link through
// the Authority's local Pocket ID admin API, for the public identity origin.
func LocalRecoveryPasskeyIssuer(root string) RecoveryPasskeyIssuer {
	return func(ctx context.Context, subject string) (RecoveryPasskeyLink, error) {
		key, err := localevidence.ReadBasementRuntimePocketIDAdminKey(root)
		if err != nil {
			return RecoveryPasskeyLink{}, err
		}
		address, err := localevidence.LocalIdentityRuntimeAddress(root)
		if err != nil {
			return RecoveryPasskeyLink{}, err
		}
		// Without this the link of a restored home could end right away. A
		// failure must not keep the Owner out, and the caller holds the recovery
		// state, so it may not take long either.
		short, cancel := context.WithTimeout(ctx, 3*time.Second)
		err = EndLostHomeSignIns(short, root)
		cancel()
		if err != nil {
			slog.Warn("the sign-ins of removed devices were not ended before the recovery link; it may end early", "error", err)
		}
		token, err := passkeylink.Issue(ctx, root, pocketid.NewClient(localowner.PocketIDLocalAPI(), key), subject, RecoveryPasskeyLinkLifetime)
		if err != nil || strings.TrimSpace(token) == "" {
			return RecoveryPasskeyLink{}, errors.New("identity: Pocket ID refused the Owner passkey registration link")
		}
		return RecoveryPasskeyLink{
			URL:       pocketid.ActivationURL(address.PocketIDOrigin(), token),
			ExpiresAt: time.Now().UTC().Add(RecoveryPasskeyLinkLifetime).Truncate(time.Second),
		}, nil
	}
}

// RecoveryDeviceHandler serves the device recovery routes. The DPoP proof in
// the "DPoP" header is the authentication (no node API key); the body is
// {"code": "..."} for request, the same with "linkKey" for complete (the answer
// is the link in a RecoveryEnvelope), {"idToken": "..."} for the Owner device
// pin, empty for cancel, and the notices route is a GET.
func RecoveryDeviceHandler(root string, issue RecoveryPasskeyIssuer) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proofs := r.Header.Values("DPoP")
		var body struct {
			Code    string `json:"code"`
			IDToken string `json:"idToken"`
			LinkKey string `json:"linkKey"`
		}
		method := http.MethodPost
		if r.URL.Path == RecoveryDeviceNoticesPath {
			method = http.MethodGet
		}
		optional := r.URL.Path == RecoveryCancelPath || r.URL.Path == RecoveryDeviceNoticesPath
		if r.Method != method || len(proofs) != 1 || !decodeHomeJSON(r.Body, recoveryMaxBodyBytes, &body, optional) {
			denyHomeIdentity(w, http.StatusBadRequest, "invalid_recovery_request", false)
			return
		}
		request := RecoveryDeviceRequest{Method: r.Method, Proof: proofs[0], Code: body.Code, IDToken: body.IDToken, LinkKey: body.LinkKey}
		now := time.Now()
		var result any
		var err error
		switch r.URL.Path {
		case RecoveryDeviceNoticesPath:
			var notices []RecoveryNotice
			notices, err = DeviceRecoveryNotices(root, request, now)
			result = map[string]any{"notices": notices}
		case RecoveryOwnerDevicePath:
			var pin ownerDevicePin
			pin, err = PinOwnerDevice(root, request, now)
			result = map[string]any{"pinned": err == nil, "device": pin.ID, "verifiedAt": pin.VerifiedAt}
		case RecoveryRequestPath:
			result, err = RequestDeviceRecovery(root, request, now)
		case RecoveryCompletePath:
			result, err = CompleteDeviceRecovery(r.Context(), root, request, issue, now)
		case RecoveryCancelPath:
			var cancelled bool
			cancelled, err = CancelDeviceRecovery(root, request, now)
			result = map[string]bool{"cancelled": cancelled}
		default:
			http.NotFound(w, r)
			return
		}
		switch {
		case errors.Is(err, ErrRecoveryNotYet):
			denyHomeIdentity(w, http.StatusConflict, "recovery_not_yet_eligible", true)
			return
		case errors.Is(err, ErrRecoveryPending):
			denyHomeIdentity(w, http.StatusConflict, "recovery_pending", true)
			return
		case errors.Is(err, ErrRecoveryCancelUsed):
			denyHomeIdentity(w, http.StatusConflict, "recovery_cancel_used", false)
			return
		case errors.Is(err, ErrRecoveryDenied), errors.Is(err, ErrHomeAccessDenied), errors.Is(err, ErrRecoveryNotConfigured):
			denyHomeIdentity(w, http.StatusUnauthorized, "recovery_denied", false)
			return
		case err != nil:
			denyHomeIdentity(w, http.StatusServiceUnavailable, "recovery_unavailable", true)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})
}

// RecoveryNoticesHandler lists the recovery notices behind the node API key,
// for the State Console and the notice delivery of igti.6.
func RecoveryNoticesHandler(root string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != RecoveryNoticesPath {
			http.NotFound(w, r)
			return
		}
		notices, err := ListRecoveryNotices(root)
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "workspace_unavailable", false)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"notices": notices})
	})
}
