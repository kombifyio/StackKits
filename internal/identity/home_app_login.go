package identity

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// The passwords and keys the setup made for the Owner, in the Hub. Only the
// server's Owner custody holds them: the password of an application without the
// home sign-in, the key other programs use an application with, the vault's admin
// token. An application's own declaration says which of its secrets a person uses
// (AppModuleV3SecretPerson); no other secret is offered or read.
//
// The Owner reads one in the Hub after a passkey sign-in for exactly this one.
// The browser makes a one-time key and the step-up's challenge is the digest of
// its public half, so whoever carries the request, the core server included,
// cannot name another key. The host-side identity signer verifies the step-up
// itself, reads the secret and answers only with an envelope that key opens
// (recovery_sealed.go).
const (
	// HomeAppLoginPath takes {"key", "stepUp", "workload", "slot"}: the browser's
	// one-time P-256 public key, the ID token of the passkey sign-in that names it
	// and the login it was given for.
	HomeAppLoginPath = "/api/v1/identity/home/app-login"
	// HomeSignerAppLoginPath is the same request at the signer.
	HomeSignerAppLoginPath = "/v1/app-login"
	// HomeSignerAppLoginsPath lists what the signer can show, without any value.
	HomeSignerAppLoginsPath = "/v1/app-logins"
	// AppLoginEnvelopeSchema is the envelope of one login.
	AppLoginEnvelopeSchema = "stackkit.app-login-envelope/v1"
	// HomeStepUpAppLogin approves showing one login to one browser key.
	HomeStepUpAppLogin HomeStepUpClass = "app-login"
	// RecoveryNoticeAppLoginShown tells the Owner's devices about it.
	RecoveryNoticeAppLoginShown = "app-login-shown"
	// RecoveryNoticeFirstAccountLink tells them that the Hub gave out the link to
	// an application's first administrator account.
	RecoveryNoticeFirstAccountLink = "app-first-account"
	// recoveryNoticeVaultAdminLoginShown is the name of a shown login in the notices of homes from
	// before, when only the vault's administration login could be shown.
	recoveryNoticeVaultAdminLoginShown = "vault-admin-login-shown"

	appLoginContext = "stackkit-app-login/v1"
	// The custody references the signer reads here start with this, followed by
	// the workload and the slot. A reference of the plan that differs is one the
	// Owner named, and never read.
	appLoginRefPrefix = "secret://workloads/" // #nosec G101 -- A custody reference, not a credential.
	// appLoginSetupAccount stands for the account a setup action made and wrote
	// to its private file, in place of a slot.
	appLoginSetupAccount = "setup-account"
	// appLoginFirstAccount stands for the one-time link to the first account of
	// an application that says so (appsetup.FirstAccountHubLink). The application
	// makes it for this request; nothing stores it here.
	appLoginFirstAccount = "first-account"
	appLoginLimit        = 40 // per hour, whatever the outcome
	appLoginFileMaxBytes = 64 << 10
)

// ErrHomeAppLoginMissing says that the applied homelab has no such login.
var ErrHomeAppLoginMissing = errors.New("identity: this homelab has no such application login")

type appLoginRequest struct {
	Key      string `json:"key"`
	StepUp   string `json:"stepUp"`
	Workload string `json:"workload"`
	Slot     string `json:"slot"`
}

// homeAppLogin is one login the signer can show.
type homeAppLogin struct {
	Service  string `json:"service"`
	Workload string `json:"workload"`
	Slot     string `json:"slot"`
	// Use is AppModuleV3SecretPerson.Use.
	Use string `json:"use"`
	// Passkey says that the application also takes the home sign-in, so a person
	// needs this password only where the passkey does not reach.
	Passkey bool `json:"passkey,omitempty"`

	account, ref, file string
	first              *homeFirstAccount
}

// homeFirstAccount is an application whose first account the Owner creates.
type homeFirstAccount struct {
	module  engine.AppModuleV3
	nodeRef string
}

// AppLoginAction is the one action a step-up approves. The Hub names it itself
// (hub/app.js) and never takes its digest from an answer.
func AppLoginAction(workload, slot string) (HomeStepUpAction, error) {
	return NewHomeStepUpAction(HomeStepUpAppLogin, struct {
		Workload string `json:"workload"`
		Slot     string `json:"slot"`
	}{workload, slot})
}

// AppLoginChallenge is the step-up challenge for one browser key.
func AppLoginChallenge(key string) string {
	digest := sha256.Sum256([]byte(appLoginContext + "\x00" + key))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

// appliedHomeAppLogins lists the logins of the applied plan. What the plan says
// selects an application; which of its secrets count is this release's own
// declaration, so neither a request nor a plan can name another secret.
func appliedHomeAppLogins(root string) ([]homeAppLogin, error) {
	logins := []homeAppLogin{}
	raw, err := readHomePrivate(root, homeResolvedPlanPath, homeResolvedPlanMaxBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return logins, nil
	}
	if err != nil {
		return nil, err
	}
	var plan struct {
		Workloads []struct {
			ID          string `json:"id"`
			Alternative struct {
				ModuleRef string `json:"moduleRef"`
			} `json:"alternative"`
			SecretRefs map[string]string `json:"secretRefs"`
			NodeRefs   []string          `json:"nodeRefs"`
		} `json:"workloads"`
	}
	if json.Unmarshal(raw, &plan) != nil {
		return nil, errors.New("identity: unreadable applied plan")
	}
	for _, workload := range plan.Workloads {
		module, ok, err := engine.EmbeddedAppModuleV3(workload.Alternative.ModuleRef)
		if err != nil {
			return nil, err
		}
		if !ok || module.Route == nil || module.WorkloadRef != workload.ID {
			continue
		}
		passkey := slices.ContainsFunc(module.Components, func(component engine.AppModuleV3Component) bool {
			return component.Traits.PocketIDClient != nil
		})
		login := homeAppLogin{Service: module.Route.ServiceRef, Workload: workload.ID, Passkey: passkey}
		for slot, secret := range module.Secrets {
			ref := appLoginRefPrefix + workload.ID + "/" + slot
			if secret.Person == nil || workload.SecretRefs[slot] != ref {
				continue
			}
			login := login
			login.Slot, login.Use, login.account, login.ref = slot, secret.Person.Use, secret.Person.Account, ref
			logins = append(logins, login)
		}
		if file := appSetupAccountFile(root, module); file != "" && !passkey {
			login.Slot, login.Use, login.file = appLoginSetupAccount, "sign-in", file
			logins = append(logins, login)
		}
		if module.OwnAccount == appsetup.FirstAccountHubLink && len(workload.NodeRefs) == 1 {
			login := homeAppLogin{Service: module.Route.ServiceRef, Workload: workload.ID, Slot: appLoginFirstAccount, Use: appLoginFirstAccount}
			login.first = &homeFirstAccount{module: module, nodeRef: workload.NodeRefs[0]}
			logins = append(logins, login)
		}
	}
	slices.SortFunc(logins, func(a, b homeAppLogin) int {
		return cmp.Or(cmp.Compare(a.Workload, b.Workload), cmp.Compare(a.Slot, b.Slot))
	})
	return logins, nil
}

// appSetupAccountFile is the private file with the Owner's own account in the
// application, or "". Only a setup action that says so (OwnerAccount) counts.
func appSetupAccountFile(root string, module engine.AppModuleV3) string {
	for _, action := range module.Lifecycle.SetupActionRefs {
		setup, ok := appsetup.NativeActionMetadata(action)
		if !ok || !setup.OwnerAccount || setup.CredentialsFile == "" {
			continue
		}
		if info, err := os.Lstat(filepath.Join(root, setup.CredentialsFile)); err == nil && info.Mode().IsRegular() {
			return setup.CredentialsFile
		}
	}
	return ""
}

// read returns the account name, or "", and the secret.
func (l homeAppLogin) read(ctx context.Context, root string) (account string, secret []byte, err error) {
	if l.first != nil {
		owner, err := firstAccountOwner(root)
		if err != nil {
			return "", nil, err
		}
		secret, err = appsetup.FirstAccountLink(ctx, l.first.module, l.first.nodeRef, owner)
		return "", secret, err
	}
	if l.file != "" {
		raw, err := readHomePrivate(root, l.file, appLoginFileMaxBytes)
		if err != nil {
			return "", nil, err
		}
		defer clear(raw)
		var saved struct {
			Username string `json:"username"`
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		if json.Unmarshal(raw, &saved) != nil || saved.Password == "" {
			return "", nil, ErrHomeAppLoginMissing
		}
		return cmp.Or(saved.Username, saved.Email), []byte(saved.Password), nil
	}
	account = l.account
	if account == "owner-email" {
		owner, err := localevidence.LoadOwnerCustody(root)
		if err != nil {
			return "", nil, err
		}
		account = owner.PocketID.Email
	}
	secret, err = localevidence.ResolveLocalSecretMaterial(root, l.ref)
	return account, secret, err
}

func firstAccountOwner(root string) (appsetup.FirstAccountOwner, error) {
	owner, err := localevidence.LoadOwnerCustody(root)
	return appsetup.FirstAccountOwner{Email: owner.PocketID.Email, DisplayName: owner.PocketID.DisplayName}, err
}

// revealAppLogin runs only in the host-side signer.
func revealAppLogin(ctx context.Context, root string, request appLoginRequest, now time.Time) (RecoveryEnvelope, error) {
	key, err := ParseRecoveryEnvelopeKey(request.Key)
	if err != nil {
		return RecoveryEnvelope{}, ErrHomeStepUpDenied
	}
	action, err := AppLoginAction(request.Workload, request.Slot)
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	owner, err := recoveryOwnerSubject(root)
	if err != nil {
		return RecoveryEnvelope{}, ErrHomeStepUpDenied
	}
	if _, err := VerifyHomeStepUp(root, action, HomeStepUpApprover{Account: owner}, AppLoginChallenge(request.Key), request.StepUp, now); err != nil {
		return RecoveryEnvelope{}, ErrHomeStepUpDenied
	}
	logins, err := appliedHomeAppLogins(root)
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	index := slices.IndexFunc(logins, func(login homeAppLogin) bool {
		return login.Workload == request.Workload && login.Slot == request.Slot
	})
	if index < 0 {
		return RecoveryEnvelope{}, ErrHomeAppLoginMissing
	}
	account, secret, err := logins[index].read(ctx, root)
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	defer clear(secret)
	envelope, err := sealRecoveryEnvelope(key, AppLoginEnvelopeSchema, "", struct {
		Account string `json:"account,omitempty"`
		Secret  string `json:"secret"`
	}{account, string(secret)})
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	kind := RecoveryNoticeAppLoginShown
	if logins[index].first != nil {
		kind = RecoveryNoticeFirstAccountLink
	}
	// The notice comes first: a reading nobody is told about does not happen.
	return envelope, noteAppLoginShown(root, kind, owner, now)
}

// noteAppLoginShown records the reading in the recovery notices, which the Hub
// pushes to the Owner's devices. An Authority without recovery set up has no
// such notices; it only logs the reading.
func noteAppLoginShown(root, kind, owner string, now time.Time) error {
	registry, err := loadHomeDeviceRegistry(root)
	if err != nil {
		return err
	}
	err = updateRecoveryState(root, false, func(state *recoveryState, _ bool) error {
		addRecoveryNotice(root, state, kind, "hub", nil, now.UTC())
		notice := &state.Notices[len(state.Notices)-1]
		for _, device := range registry.Devices {
			if device.AccountSubject == owner && device.Active(now) && !slices.Contains(notice.Devices, device.ID) {
				notice.Devices = append(notice.Devices, device.ID)
			}
		}
		return nil
	})
	if errors.Is(err, ErrRecoveryNotConfigured) {
		slog.Warn("an application's login was shown to the Owner; no notice, because recovery is not set up on this Authority")
		return nil
	}
	return err
}

// homeSignerAppLoginHandler answers the core's forwarded request.
func homeSignerAppLoginHandler(root string) http.HandlerFunc {
	limiter := &homeSignerLimiter{}
	return func(w http.ResponseWriter, r *http.Request) {
		var request appLoginRequest
		if !decodeHomeJSON(r.Body, homeIdentityMaxBodyBytes, &request, false) {
			denyHomeIdentity(w, http.StatusBadRequest, "invalid_request", false)
			return
		}
		now := time.Now()
		if !limiter.allow(now, appLoginLimit) {
			writeAppLogin(w, RecoveryEnvelope{}, ErrHomeEnrollmentRateLimited)
			return
		}
		envelope, err := revealAppLogin(r.Context(), root, request, now)
		if err != nil {
			slog.Warn("an application's login was not shown", "error", err)
		}
		writeAppLogin(w, envelope, err)
	}
}

// homeSignerAppLoginsHandler lists the logins by name; it reads no secret.
func homeSignerAppLoginsHandler(root string) http.HandlerFunc {
	firstAccounts := &homeFirstAccounts{}
	return func(w http.ResponseWriter, _ *http.Request) {
		logins, err := appliedHomeAppLogins(root)
		if err != nil {
			slog.Warn("the application logins are not listed", "error", err)
			denyHomeIdentity(w, http.StatusServiceUnavailable, "workspace_unavailable", true)
			return
		}
		logins = slices.DeleteFunc(logins, func(login homeAppLogin) bool {
			return login.first != nil && !firstAccounts.open(root, *login.first)
		})
		writeHomeIdentityJSON(w, http.StatusOK, map[string]any{"logins": logins})
	}
}

// homeFirstAccounts remembers which applications still have no first account.
// Asking one takes a second, and the Hub asks for its list often.
type homeFirstAccounts struct {
	mu   sync.Mutex
	seen map[string]*homeFirstAccountLook
}

type homeFirstAccountLook struct {
	open bool
	// again is when the next look is due, zero before the first one ended.
	again time.Time
	// running closes when the look under way ends.
	running chan struct{}
}

const (
	homeFirstAccountOpenFor   = time.Minute
	homeFirstAccountExistsFor = 10 * time.Minute
	homeFirstAccountWait      = 4 * time.Second
)

// open reports whether the first account is still to be made. Only the first
// look is waited for, and shortly; an application that does not answer is not.
func (f *homeFirstAccounts) open(root string, account homeFirstAccount) bool {
	f.mu.Lock()
	if f.seen == nil {
		f.seen = map[string]*homeFirstAccountLook{}
	}
	look := f.seen[account.module.ModuleRef]
	if look == nil {
		look = &homeFirstAccountLook{}
		f.seen[account.module.ModuleRef] = look
	}
	if look.running == nil && !time.Now().Before(look.again) {
		running := make(chan struct{})
		look.running = running
		go func() {
			defer close(running)
			owner, err := firstAccountOwner(root)
			exists := false
			if err == nil {
				exists, err = appsetup.FirstAccountExists(context.Background(), account.module, account.nodeRef, owner)
			}
			if appsetup.FirstAccountWithheld(err) {
				slog.Warn("the Hub offers no link for a first account", "application", account.module.AlternativeRef, "error", err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			look.open, look.running = err == nil && !exists, nil
			look.again = time.Now().Add(homeFirstAccountOpenFor)
			if exists {
				look.again = time.Now().Add(homeFirstAccountExistsFor)
			}
		}()
	}
	running, first := look.running, look.again.IsZero()
	f.mu.Unlock()
	if first && running != nil {
		select {
		case <-running:
		case <-time.After(homeFirstAccountWait):
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return look.open
}

func writeAppLogin(w http.ResponseWriter, envelope RecoveryEnvelope, err error) {
	switch {
	case errors.Is(err, ErrHomeStepUpDenied):
		denyHomeIdentity(w, http.StatusForbidden, "step_up_required", false)
	case errors.Is(err, ErrHomeAppLoginMissing):
		denyHomeIdentity(w, http.StatusNotFound, "not_found", false)
	case errors.Is(err, appsetup.ErrFirstAccountExists):
		denyHomeIdentity(w, http.StatusConflict, "account_exists", false)
	case errors.Is(err, ErrHomeEnrollmentRateLimited):
		denyHomeIdentity(w, http.StatusTooManyRequests, "rate_limited", true)
	case err != nil:
		denyHomeIdentity(w, http.StatusServiceUnavailable, "workspace_unavailable", true)
	default:
		writeHomeIdentityJSON(w, http.StatusOK, envelope)
	}
}

// AppLogins asks the signer what it can show.
func (c *homeSignerClient) AppLogins(ctx context.Context) ([]homeAppLogin, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://identity-signer"+HomeSignerAppLoginsPath, http.NoBody)
	if err != nil {
		return nil, err
	}
	response, err := c.client.Do(request)
	if err != nil {
		return nil, errors.New("identity: the host-side identity signer is unreachable")
	}
	defer func() { _ = response.Body.Close() }()
	var answer struct {
		Logins []homeAppLogin `json:"logins"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&answer) != nil {
		return nil, errors.New("identity: the host-side identity signer lists no application logins")
	}
	return answer.Logins, nil
}

// RevealAppLogin forwards the request to the signer. The core holds only the
// envelope.
func (c *homeSignerClient) RevealAppLogin(ctx context.Context, login appLoginRequest) (RecoveryEnvelope, error) {
	body, err := json.Marshal(login)
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://identity-signer"+HomeSignerAppLoginPath, bytes.NewReader(body))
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
	case response.StatusCode == http.StatusOK && answer.Schema == AppLoginEnvelopeSchema:
		return answer.RecoveryEnvelope, nil
	case answer.Reason == "step_up_required":
		return RecoveryEnvelope{}, ErrHomeStepUpDenied
	case answer.Reason == "not_found":
		return RecoveryEnvelope{}, ErrHomeAppLoginMissing
	case answer.Reason == "account_exists":
		return RecoveryEnvelope{}, appsetup.ErrFirstAccountExists
	case answer.Reason == "rate_limited":
		return RecoveryEnvelope{}, ErrHomeEnrollmentRateLimited
	}
	return RecoveryEnvelope{}, errors.New("identity: the host-side identity signer refused the application's login")
}

// homeActorWaitsForAppLogin reports whether the acting device is too new to read
// a login. This Authority's first device is not: no earlier one could object, and
// right after the installation is when the Owner needs the passwords. Any trace
// of an earlier device ends that, a revoked or forgotten one included.
func homeActorWaitsForAppLogin(registry homeDeviceRegistry, actor HomeActor, now time.Time) bool {
	if !homeActorInUndoWindow(registry.Devices, actor, now) {
		return false
	}
	acting, ok := findHomeDevice(registry.Devices, actor.Device)
	return !ok || registry.ForgotDevice || len(registry.RevokedKeys) > 0 || len(registry.RemovedAccounts) > 0 ||
		slices.ContainsFunc(registry.Devices, func(device HomeDevice) bool {
			return device.ID != acting.ID && !device.EnrolledAt.After(acting.EnrolledAt)
		})
}

// registerHomeAppLoginRoute mounts the Hub's route: an active device of the
// Owner that may act, at home and away alike.
func registerHomeAppLoginRoute(mux *http.ServeMux, root string, signer HomeAuthoritySigner) {
	mux.Handle("POST "+HomeAppLoginPath, homeDeviceAuthenticated(root, func(w http.ResponseWriter, r *http.Request, _ *HomeVerifier, _ HomeAuthentication, actor HomeActor) {
		if !actor.Owner {
			denyHomeIdentity(w, http.StatusNotFound, "not_found", false)
			return
		}
		var request appLoginRequest
		if !decodeHomeJSON(r.Body, homeIdentityMaxBodyBytes, &request, false) {
			denyHomeIdentity(w, http.StatusBadRequest, "invalid_request", false)
			return
		}
		registry, err := loadHomeDeviceRegistry(root)
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
			return
		}
		if homeActorWaitsForAppLogin(registry, actor, time.Now()) {
			denyHomeIdentity(w, http.StatusForbidden, "acting_device_in_undo_window", false)
			return
		}
		if signer == nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "workspace_unavailable", true)
			return
		}
		envelope, err := signer.RevealAppLogin(r.Context(), request)
		writeAppLogin(w, envelope, err)
	}))
}
