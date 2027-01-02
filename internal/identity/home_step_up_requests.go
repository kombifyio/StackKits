package identity

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
)

// Owner step-up requests carry a console action that changes identity custody
// (homelab identity target §9, §10, §12: rotating the recovery key, issuing a
// new recovery code) to the Owner's passkey. The console raises the request
// with the action digest and a fresh challenge; the Owner approves it in the
// Hub on an enrolled Owner device with a passkey sign-in whose nonce binds
// exactly that action and challenge. The Hub only delivers the ID token: the
// console itself verifies it (VerifyHomeStepUp, single use, at most 60 s old)
// before it acts, so a server that stored a token decides nothing.
const (
	HomeStepUpRequestsPath = "/api/v1/identity/home/step-up/requests"
	homeStepUpRequestsDir  = ".stackkit/custody/home-verifier/step-up-requests"
	homeStepUpRequestTTL   = 5 * time.Minute
	// HomeAgentLinkQuestionTTL is longer: no command waits for this answer, and the
	// Owner often has to connect their first device before they can give it. The
	// passkey sign-in that answers is at most 60 seconds old all the same.
	HomeAgentLinkQuestionTTL = 15 * time.Minute
	homeStepUpRequestsLimit  = 16
)

var (
	homeStepUpRequestID = regexp.MustCompile(`^[A-Za-z0-9_-]{24}$`)
	// ErrHomeStepUpRequestExpired ends a console wait without an approval.
	ErrHomeStepUpRequestExpired = errors.New("identity: the Owner did not approve the step-up in time")
	// ErrHomeStepUpRequestDeclined ends it because the Owner chose "Not now".
	ErrHomeStepUpRequestDeclined = errors.New("identity: the Owner chose \"Not now\" in the Hub")
)

// HomeOwnerStepUpRequest is one pending console action awaiting the Owner's
// passkey step-up. Summary is the text the Hub shows the Owner.
type HomeOwnerStepUpRequest struct {
	ID        string           `json:"id"`
	Summary   string           `json:"summary"`
	Action    HomeStepUpAction `json:"stepUp"`
	Challenge string           `json:"challenge"`
	CreatedAt time.Time        `json:"createdAt"`
	ExpiresAt time.Time        `json:"expiresAt"`
	IDToken   string           `json:"idToken,omitempty"`
	// Declined says that the Owner chose "Not now". It approves nothing and only
	// ends the question, so it needs no passkey.
	Declined bool `json:"declined,omitempty"`
}

// answered says that the Owner has nothing left to do with the request.
func (r HomeOwnerStepUpRequest) answered() bool { return r.IDToken != "" || r.Declined }

// lockHomeOwnerStepUpRequests makes reading an answer and writing one a single
// step, for the core server, the signer and the commands alike. Whoever also
// needs the agent link lock takes that one first.
func lockHomeOwnerStepUpRequests(root string) (func(), error) {
	release, err := localevidence.AcquireCustodyLock(root, homeStepUpRequestsDir, 101)
	if err != nil {
		return nil, err
	}
	// Through sudo the lock file is root's on its first use. The server that
	// answers runs as the owner of the workspace and has to open it while the
	// command still waits.
	if err := localevidence.HandCoreCustodyToWorkspaceOwner(root, path.Dir(homeStepUpRequestsDir)+"/.stackkits-control"); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// RequestHomeOwnerStepUp records a console action for the Owner's approval.
func RequestHomeOwnerStepUp(root string, action HomeStepUpAction, summary string, now time.Time) (HomeOwnerStepUpRequest, error) {
	// An application's login is asked for in the Hub alone: its challenge names a
	// browser key, which no request may choose for the Owner.
	if !validHomeStepUpClass(action.Class) || action.Class == HomeStepUpAppLogin || !validHomeDigest(action.Digest) || summary == "" || len(summary) > homeStepUpTextMax {
		return HomeOwnerStepUpRequest{}, ErrHomeStepUpDenied
	}
	if _, err := loadCurrentHomeTrust(root, now); err != nil {
		return HomeOwnerStepUpRequest{}, errors.New("identity: no current Home trust; run 'stackkit device trust' on the Authority first")
	}
	id, err := homeRandomID()
	if err != nil {
		return HomeOwnerStepUpRequest{}, err
	}
	challenge, err := homeRandomID()
	if err != nil {
		return HomeOwnerStepUpRequest{}, err
	}
	challenge += id // 48 characters, inside the 32 to 128 challenge bounds
	lifetime := homeStepUpRequestTTL
	if action.Class == HomeStepUpAgentLink {
		lifetime = HomeAgentLinkQuestionTTL
	}
	request := HomeOwnerStepUpRequest{ID: id, Summary: summary, Action: action, Challenge: challenge, CreatedAt: now.UTC(), ExpiresAt: now.UTC().Add(lifetime)}
	if open, err := listHomeOwnerStepUpRequests(root, now); err == nil && len(open) >= homeStepUpRequestsLimit {
		return HomeOwnerStepUpRequest{}, ErrHomeEnrollmentRateLimited
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return HomeOwnerStepUpRequest{}, err
	}
	if err := writeHomePrivate(root, homeStepUpRequestsDir+"/"+id+".json", raw, true); err != nil {
		return HomeOwnerStepUpRequest{}, err
	}
	// Through sudo the request, and the folder on its first use, are root's. The
	// server that shows and answers it runs as the owner of the workspace, and the
	// command hands its files over only when it ends, after the answer.
	return request, localevidence.HandCoreCustodyToWorkspaceOwner(root, homeStepUpRequestsDir)
}

// AwaitHomeOwnerStepUp waits until the Owner delivered a step-up for request
// and verifies it here: the pinned Owner's passkey through the device sign-in
// client, for exactly this action and challenge, at most 60 seconds old and
// never used before. The request is removed whatever the outcome.
func AwaitHomeOwnerStepUp(ctx context.Context, root string, request HomeOwnerStepUpRequest, poll time.Duration) (string, error) {
	defer removeHomeOwnerStepUpRequest(root, request.ID)
	for {
		current, err := loadHomeOwnerStepUpRequest(root, request.ID)
		if err != nil {
			return "", err
		}
		if current.Declined {
			return "", ErrHomeStepUpRequestDeclined
		}
		if current.IDToken != "" {
			trust, trustErr := loadCurrentHomeTrust(root, time.Now())
			if trustErr != nil {
				return "", ErrHomeStepUpDenied
			}
			return VerifyHomeStepUp(root, request.Action, HomeStepUpApprover{Account: trust.PocketID.Subject}, request.Challenge, current.IDToken, time.Now())
		}
		if !time.Now().Before(request.ExpiresAt) {
			return "", ErrHomeStepUpRequestExpired
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(poll):
		}
	}
}

// OpenHomeOwnerStepUpRequest returns the open request for exactly this
// action, so a repeated dispatch waits on the request the Owner sees instead
// of raising another one.
func OpenHomeOwnerStepUpRequest(root string, action HomeStepUpAction, now time.Time) (HomeOwnerStepUpRequest, bool) {
	requests, err := listHomeOwnerStepUpRequests(root, now)
	if err != nil {
		return HomeOwnerStepUpRequest{}, false
	}
	for _, request := range requests {
		if request.Action == action {
			return request, true
		}
	}
	return HomeOwnerStepUpRequest{}, false
}

// registerHomeStepUpRequestRoutes mounts the Owner device's approval routes:
//
//	GET  HomeStepUpRequestsPath        open requests (without any token)
//	POST HomeStepUpRequestsPath/{id}   {"stepUp": "<ID token>"} for one request,
//	                                   or {"decline": true} for "Not now";
//	                                   the first answer stands
//
// Both need an active device of the Owner's account and its proof, at home and
// away alike. A device that came back by passkey alone waits out its undo
// window first (approvableFrom).
func registerHomeStepUpRequestRoutes(mux *http.ServeMux, root string) {
	mux.Handle("GET "+HomeStepUpRequestsPath, homeDeviceAuthenticated(root, func(w http.ResponseWriter, _ *http.Request, _ *HomeVerifier, _ HomeAuthentication, actor HomeActor) {
		if !actor.Owner {
			writeHomeIdentityJSON(w, http.StatusOK, map[string]any{"requests": []HomeOwnerStepUpRequest{}})
			return
		}
		requests, err := listHomeOwnerStepUpRequests(root, time.Now())
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
			return
		}
		// An answered request only waits for its console to act.
		requests = slices.DeleteFunc(requests, func(request HomeOwnerStepUpRequest) bool { return request.answered() })
		// Only a device of the Owner has to look again for new ones.
		answer := map[string]any{"requests": requests, "owner": true}
		from, err := homeApprovableFrom(root, actor, time.Now())
		if errors.Is(err, ErrHomeAccessDenied) {
			denyHomeIdentity(w, http.StatusUnauthorized, "current_device_proof_unavailable", false)
			return
		}
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
			return
		}
		if !from.IsZero() {
			answer["approvableFrom"] = from
		}
		writeHomeIdentityJSON(w, http.StatusOK, answer)
	}))
	mux.Handle("POST "+HomeStepUpRequestsPath+"/{id}", homeDeviceAuthenticated(root, func(w http.ResponseWriter, r *http.Request, _ *HomeVerifier, _ HomeAuthentication, actor HomeActor) {
		var body struct {
			StepUp  string `json:"stepUp"`
			Decline bool   `json:"decline"`
		}
		id := r.PathValue("id")
		if !actor.Owner || !homeStepUpRequestID.MatchString(id) {
			denyHomeIdentity(w, http.StatusNotFound, "not_found", false)
			return
		}
		if !decodeHomeJSON(r.Body, homeIdentityMaxBodyBytes, &body, false) || (body.StepUp == "") != body.Decline || len(body.StepUp) > homeVerifierMaxProofBytes {
			denyHomeIdentity(w, http.StatusBadRequest, "invalid_request", false)
			return
		}
		// The first answer stands: two devices that answer at once do it in turn.
		unlock, err := lockHomeOwnerStepUpRequests(root)
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
			return
		}
		defer unlock()
		request, err := loadHomeOwnerStepUpRequest(root, id)
		if err != nil || !request.answered() && !time.Now().Before(request.ExpiresAt) {
			denyHomeIdentity(w, http.StatusNotFound, "not_found", false)
			return
		}
		if request.answered() {
			denyHomeIdentity(w, http.StatusConflict, "already_answered", false)
			return
		}
		from, err := homeApprovableFrom(root, actor, time.Now())
		if errors.Is(err, ErrHomeAccessDenied) {
			denyHomeIdentity(w, http.StatusUnauthorized, "current_device_proof_unavailable", false)
			return
		}
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
			return
		}
		if !from.IsZero() {
			denyHomeIdentity(w, http.StatusForbidden, "acting_device_in_undo_window", false)
			return
		}
		// Only a sign-in the console will accept answers the request. Anything
		// else leaves it open, so nothing can use up the Owner's approval.
		if !body.Decline {
			if _, err := checkHomeStepUp(root, request.Action, HomeStepUpApprover{Account: actor.Account}, request.Challenge, body.StepUp, time.Now().UTC()); err != nil || request.Action.Class == HomeStepUpAppLogin {
				denyHomeIdentity(w, http.StatusForbidden, "step_up_required", false)
				return
			}
		}
		request.IDToken, request.Declined = body.StepUp, body.Decline
		raw, err := json.Marshal(request)
		if err == nil {
			err = writeHomePrivate(root, homeStepUpRequestsDir+"/"+id+".json", raw, false)
		}
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "registry_unavailable", true)
			return
		}
		writeHomeIdentityJSON(w, http.StatusAccepted, map[string]any{"delivered": true})
	}))
}

// custodyFrom is when a device may first act on who belongs to the homelab,
// zero for now. A device that came back by passkey alone waits while the
// Owner's other devices can still undo it.
func (d HomeDevice) custodyFrom(now time.Time) time.Time {
	if until := d.EnrolledAt.Add(HomeEnrollmentUndoWindow); d.Approval.Mode == HomeApprovalOwnerReturn && now.Before(until) {
		return until.UTC()
	}
	return time.Time{}
}

// CustodyFrom is when an enrolled device may first open identity
// administration, zero for now. A joined server serves none, and its state of
// the Authority names no enrollment.
func (v *HomeVerifier) CustodyFrom(id string) time.Time {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.snapshot == nil || v.snapshot.joined {
		return time.Time{}
	}
	return v.snapshot.devices[id].custodyFrom(v.now().UTC())
}

// userVerifiedAt is when the person last confirmed with a passkey on this
// device, as far as this server knows; zero on a joined one.
func (v *HomeVerifier) userVerifiedAt(id string) time.Time {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.snapshot == nil || v.snapshot.joined {
		return time.Time{}
	}
	return v.snapshot.devices[id].LastUserVerifiedAt.UTC()
}

// homeApprovableFrom returns when the acting device may approve, zero for now.
func homeApprovableFrom(root string, actor HomeActor, now time.Time) (time.Time, error) {
	registry, err := loadHomeDeviceRegistry(root)
	if err != nil {
		return time.Time{}, err
	}
	device, ok := findHomeDevice(registry.Devices, actor.Device)
	if !ok || !device.Active(now) || device.AccountSubject != actor.Account {
		return time.Time{}, ErrHomeAccessDenied
	}
	return device.custodyFrom(now), nil
}

func loadHomeOwnerStepUpRequest(root, id string) (HomeOwnerStepUpRequest, error) {
	if !homeStepUpRequestID.MatchString(id) {
		return HomeOwnerStepUpRequest{}, fs.ErrNotExist
	}
	raw, err := readHomePrivate(root, homeStepUpRequestsDir+"/"+id+".json", 64<<10)
	if err != nil {
		return HomeOwnerStepUpRequest{}, err
	}
	var request HomeOwnerStepUpRequest
	if json.Unmarshal(raw, &request) != nil || request.ID != id || !validHomeStepUpChallenge(request.Challenge) || !validHomeDigest(request.Action.Digest) {
		return HomeOwnerStepUpRequest{}, errors.New("identity: unreadable step-up request")
	}
	return request, nil
}

func listHomeOwnerStepUpRequests(root string, now time.Time) ([]HomeOwnerStepUpRequest, error) {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(homeStepUpRequestsDir)))
	if errors.Is(err, fs.ErrNotExist) {
		return []HomeOwnerStepUpRequest{}, nil
	}
	if err != nil {
		return nil, err
	}
	requests := []HomeOwnerStepUpRequest{}
	for _, entry := range entries {
		id, ok := cutSuffix(entry.Name(), ".json")
		if !ok || !homeStepUpRequestID.MatchString(id) {
			continue
		}
		request, loadErr := loadHomeOwnerStepUpRequest(root, id)
		if loadErr != nil {
			continue
		}
		if !now.Before(request.ExpiresAt) {
			pruneHomeOwnerStepUpRequest(root, id, now)
			continue
		}
		requests = append(requests, request)
	}
	sort.Slice(requests, func(i, j int) bool { return requests[i].CreatedAt.Before(requests[j].CreatedAt) })
	return requests, nil
}

// pruneHomeOwnerStepUpRequest removes an expired request. "Not now" to the agent
// link stays until the signer has noted it, however late that is.
func pruneHomeOwnerStepUpRequest(root, id string, now time.Time) {
	unlock, err := lockHomeOwnerStepUpRequests(root)
	if err != nil {
		return
	}
	defer unlock()
	request, err := loadHomeOwnerStepUpRequest(root, id)
	if err != nil || now.Before(request.ExpiresAt) || request.Declined && request.Action.Class == HomeStepUpAgentLink {
		return
	}
	deleteHomeOwnerStepUpRequest(root, id)
}

// removeHomeOwnerStepUpRequest ends a request. An answer on its way finds it
// gone instead of writing it again.
func removeHomeOwnerStepUpRequest(root, id string) {
	if unlock, err := lockHomeOwnerStepUpRequests(root); err == nil {
		defer unlock()
	}
	deleteHomeOwnerStepUpRequest(root, id)
}

// deleteHomeOwnerStepUpRequest takes the file away. The caller holds the lock.
func deleteHomeOwnerStepUpRequest(root, id string) {
	if homeStepUpRequestID.MatchString(id) {
		_ = os.Remove(filepath.Join(root, filepath.FromSlash(homeStepUpRequestsDir), id+".json"))
	}
}

func cutSuffix(value, suffix string) (string, bool) {
	if len(value) <= len(suffix) || value[len(value)-len(suffix):] != suffix {
		return "", false
	}
	return value[:len(value)-len(suffix)], true
}
