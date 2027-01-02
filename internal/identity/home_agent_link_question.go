package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/pocketid"
)

// The question a new agent link asks the Owner. One command asks it and ends;
// the identity signer, which holds the Owner custody and runs all the time,
// waits for the answer, checks it and pins the link at once. Whoever asked reads
// the result later with the same request.
//
// Homelab numbers its requests and removals, rising per home. Only the newest
// number counts: a higher one takes over an open question that asks exactly the
// same and otherwise ends it together with an answer the Owner may already have
// given. A lower one that arrives late, or one without a number after a numbered
// one, does nothing. The number stays past a removal.
//
// The newest valid request stays here with its number until the link is removed,
// so the use of an app can open its question again long after its delivery.
//
// This custody lies outside home-verifier, which the server's container can
// write: the container delivers the Owner's sign-in and decides nothing.
const (
	homeAgentLinkDir       = ".stackkit/custody/agent-link"
	homeAgentLinkStatePath = homeAgentLinkDir + "/state.json"
	homeAgentLinkWaitPath  = homeAgentLinkDir + "/waiting"
	// homeAgentLinkLockAttempts waits up to five seconds: whoever holds the lock
	// may be asking Pocket ID for the accounts of the link.
	homeAgentLinkLockAttempts = 250
	homeAgentLinkPoll         = time.Second
	// The Owner is asked at most homeAgentLinkAskMost times within
	// homeAgentLinkAskWithin, whoever asks: Homelab, the console or an app.
	homeAgentLinkAskMost   = 10
	homeAgentLinkAskWithin = 24 * time.Hour
)

// How the newest request stands.
const (
	homeAgentLinkAsked   = "asked"
	homeAgentLinkLinked  = "linked"
	homeAgentLinkEnded   = "ended"
	homeAgentLinkRemoved = "removed"
)

var (
	// ErrHomeAgentLinkSuperseded refuses a request that is no longer the newest.
	ErrHomeAgentLinkSuperseded = errors.New("identity: a newer request or a removal ended this agent link request")
	// ErrHomeAgentLinkExpired ends a question the Owner did not answer in time or
	// that this server's restart ended. The same request never asks again.
	ErrHomeAgentLinkExpired = errors.New("identity: the Owner did not confirm the agent link in time")
	// ErrHomeAgentLinkDeclined ends a question the Owner answered with "Not now".
	// For whoever asked it is an unanswered question; only a new request of the
	// Owner asks again.
	ErrHomeAgentLinkDeclined = fmt.Errorf("%w: the Owner chose \"Not now\"", ErrHomeAgentLinkExpired)
	// ErrHomeAgentLinkAskedTooOften means the Owner was asked homeAgentLinkAskMost
	// times within homeAgentLinkAskWithin.
	ErrHomeAgentLinkAskedTooOften = errors.New("identity: the Owner was asked to confirm the agent link too often today")
	// ErrHomeAgentLinkNobodyWaits means the identity signer does not run.
	ErrHomeAgentLinkNobodyWaits = errors.New("identity: the identity signer that waits for the Owner's confirmation does not run")
)

// homeAgentLinkEndings are the reasons a question can end with. The record keeps
// the name, so every later reading gets the same answer.
var homeAgentLinkEndings = map[string]error{
	"expired":  ErrHomeAgentLinkExpired,
	"declined": ErrHomeAgentLinkDeclined,
	"rejected": ErrHomeStepUpDenied,
	"account":  ErrHomeAgentLinkAccount,
	"refused":  ErrHomeAgentLinkRefused,
	"limited":  ErrHomeAgentLinkAskedTooOften,
}

type homeAgentLinkState struct {
	// Attempt is the highest number ever seen, Digest the request it came with.
	Attempt  int64                  `json:"attempt"`
	Digest   string                 `json:"digest,omitempty"`
	State    string                 `json:"state,omitempty"`
	Ended    string                 `json:"ended,omitempty"`
	Question *homeAgentLinkQuestion `json:"question,omitempty"`
	// Request is the newest valid request.
	Request *HomeAgentLinkRequest `json:"request,omitempty"`
	// Rights are what the Owner confirmed with the pinned link, nil for a link
	// from before the confirmation named them.
	Rights HomeAgentRights `json:"rights,omitempty"`
	// Declined are the rights the Owner answered with "Not now". Neither the use of
	// an app, a new device nor a new request by itself asks for them again.
	Declined HomeAgentRights `json:"declined,omitempty"`
	// AskedAt is when the Owner was asked, for the last homeAgentLinkAskWithin. A
	// removal keeps it.
	AskedAt []time.Time `json:"askedAt,omitempty"`
	// DeviceSeen is when the Owner device was connected that the question was
	// last asked again for, so each device asks it once.
	DeviceSeen time.Time `json:"deviceSeen,omitzero"`
}

// homeAgentLinkQuestion is exactly what the Owner's passkey approves.
type homeAgentLinkQuestion struct {
	Request   HomeAgentLinkRequest `json:"request"`
	Rights    HomeAgentRights      `json:"rights"`
	StepUpID  string               `json:"stepUpId"`
	Challenge string               `json:"challenge"`
	ExpiresAt time.Time            `json:"expiresAt"`
	// Kept says that the pinned link stays whatever becomes of this question.
	Kept bool `json:"kept,omitempty"`
}

func (q homeAgentLinkQuestion) action() (HomeStepUpAction, error) {
	return NewHomeStepUpAction(HomeStepUpAgentLink, struct {
		Request HomeAgentLinkRequest `json:"request"`
		Rights  HomeAgentRights      `json:"rights"`
	}{q.Request, q.Rights})
}

// declined reports that the Owner said "Not now" to at least these rights.
func (s homeAgentLinkState) declined(rights HomeAgentRights) bool {
	return s.Declined != nil && s.Declined.covers(rights)
}

func (s homeAgentLinkState) confirmedRights() HomeAgentRights {
	if s.Rights == nil {
		return homeAgentRightsBefore
	}
	return s.Rights
}

// HomeAgentLinkAnswer is how this home stands to one request.
type HomeAgentLinkAnswer struct {
	// Asked says that the Owner has not answered yet, New that this call asked.
	Asked, New bool
	StepUpID   string
	ExpiresAt  time.Time
	// Link is the pinned link, Changed whether this call changed it and
	// MoreRights whether this release offers rights the Owner has not confirmed.
	Link                HomeAgentLink
	Changed, MoreRights bool
}

func lockHomeAgentLink(root string) (func(), error) {
	return localevidence.AcquireCustodyLock(root, homeAgentLinkStatePath, homeAgentLinkLockAttempts)
}

func loadHomeAgentLinkState(root string) (homeAgentLinkState, error) {
	var state homeAgentLinkState
	raw, err := readHomePrivate(root, homeAgentLinkStatePath, 3*homeAgentLinkMaxBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return state, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &state)
	}
	return state, err
}

func saveHomeAgentLinkState(root string, state homeAgentLinkState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := writeHomePrivate(root, homeAgentLinkStatePath, raw, false); err != nil {
		return err
	}
	// The command that asks runs as root, the signer as the workspace owner.
	return localevidence.HandCoreCustodyToWorkspaceOwner(root, homeAgentLinkDir)
}

// dropHomeAgentLinkQuestion saves the state change leads to and only then takes
// the question and its answer out of the Hub, so that no moment loses the
// answer. A "Not now" the Owner already gave is noted first. The caller holds the
// agent link lock.
func dropHomeAgentLinkQuestion(root string, state *homeAgentLinkState, change func(*homeAgentLinkState)) error {
	unlock, err := lockHomeOwnerStepUpRequests(root)
	if err != nil {
		return err
	}
	defer unlock()
	if state.Question != nil {
		if stepUp, loadErr := loadHomeOwnerStepUpRequest(root, state.Question.StepUpID); loadErr == nil && stepUp.Declined {
			state.Declined = state.Question.Rights
		}
	}
	state.Question = nil
	change(state)
	if err := saveHomeAgentLinkState(root, *state); err != nil {
		return err
	}
	return deleteHomeAgentLinkStepUps(root)
}

// deleteHomeAgentLinkStepUps removes every agent link request from the Hub. The
// caller holds both locks.
func deleteHomeAgentLinkStepUps(root string) error {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(homeStepUpRequestsDir)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		id, _ := cutSuffix(entry.Name(), ".json")
		if request, loadErr := loadHomeOwnerStepUpRequest(root, id); loadErr == nil && request.Action.Class == HomeStepUpAgentLink {
			deleteHomeOwnerStepUpRequest(root, id)
		}
	}
	return nil
}

func homeAgentLinkContentDigest(request HomeAgentLinkRequest) (string, error) {
	request.Ask, request.Look = false, false
	raw, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	return HomeAgentLinkRequestDigest(raw), nil
}

// answered returns how the newest request stands. known is false when the
// request is new here or has to be checked again.
func (s homeAgentLinkState) answered(root string, request HomeAgentLinkRequest, digest string, rights HomeAgentRights) (answer HomeAgentLinkAnswer, known bool, err error) {
	switch {
	case request.Attempt < s.Attempt:
		return answer, true, ErrHomeAgentLinkSuperseded
	case request.Attempt > s.Attempt || s.Digest == "" && request.Attempt == 0:
		return answer, false, nil
	case s.Digest != digest:
		if request.Attempt == 0 {
			return answer, false, nil
		}
		return answer, true, ErrHomeAgentLinkSuperseded
	}
	switch s.State {
	case homeAgentLinkAsked:
		return HomeAgentLinkAnswer{Asked: true, StepUpID: s.Question.StepUpID, ExpiresAt: s.Question.ExpiresAt}, true, nil
	case homeAgentLinkEnded:
		ending := homeAgentLinkEndings[s.Ended]
		if ending == nil {
			ending = ErrHomeAgentLinkExpired
		}
		return answer, true, ending
	case homeAgentLinkLinked:
		if answer.Link, err = LoadHomeAgentLink(root); err != nil {
			return HomeAgentLinkAnswer{}, false, nil
		}
		answer.MoreRights = !s.confirmedRights().covers(rights)
		return answer, true, nil
	}
	return answer, false, nil
}

// ReadHomeAgentLink returns how this home stands to a request it already knows.
func ReadHomeAgentLink(root string, request HomeAgentLinkRequest, rights HomeAgentRights) (HomeAgentLinkAnswer, error) {
	digest, err := homeAgentLinkContentDigest(request)
	if err != nil {
		return HomeAgentLinkAnswer{}, err
	}
	state, err := loadHomeAgentLinkState(root)
	if err != nil {
		return HomeAgentLinkAnswer{}, err
	}
	answer, known, err := state.answered(root, request, digest, rights)
	if !known {
		return answer, ErrHomeAgentLinkSuperseded
	}
	return answer, err
}

// asksTheSame reports an open question for this content and these rights, under
// whatever number it was asked.
func (s homeAgentLinkState) asksTheSame(request HomeAgentLinkRequest, rights HomeAgentRights, now time.Time) bool {
	if s.State != homeAgentLinkAsked || s.Question == nil || !now.Before(s.Question.ExpiresAt) {
		return false
	}
	asked := s.Question.Request
	asked.Attempt, request.Attempt = 0, 0
	was, wasErr := homeAgentLinkContentDigest(asked)
	is, isErr := homeAgentLinkContentDigest(request)
	return wasErr == nil && isErr == nil && was == is && s.Question.Rights.covers(rights) && rights.covers(s.Question.Rights)
}

// DeliverHomeAgentLink takes one request. A request that is known gets its state
// back, and one that asks what an open question asks takes that question over.
// Any other new one ends the open question, is checked, and either pins the link
// (only the linked members changed) or asks the Owner: for a new key or owner,
// and when the Owner asked for rights that are not confirmed yet. rights are what
// this release declares; the question and its approval cover exactly them.
func DeliverHomeAgentLink(root string, request HomeAgentLinkRequest, accounts HomeAgentAccounts, rights HomeAgentRights, summary string, now time.Time) (HomeAgentLinkAnswer, error) {
	digest, err := homeAgentLinkContentDigest(request)
	if err != nil {
		return HomeAgentLinkAnswer{}, err
	}
	release, err := lockHomeAgentLink(root)
	if err != nil {
		return HomeAgentLinkAnswer{}, err
	}
	defer release()
	state, err := loadHomeAgentLinkState(root)
	if err != nil {
		return HomeAgentLinkAnswer{}, err
	}
	answer, known, err := state.answered(root, request, digest, rights)
	// Without a number a request that ended is asked again.
	if known && (err == nil || request.Attempt != 0 || errors.Is(err, ErrHomeAgentLinkSuperseded)) {
		return answer, err
	}
	pinned := HomeAgentLinkPinned(root, request, accounts)
	if request.Look && !pinned {
		// The link Homelab knows was removed here.
		return HomeAgentLinkAnswer{}, ErrHomeAgentLinkSuperseded
	}
	if state.asksTheSame(request, rights, now) {
		state.Attempt, state.Digest, state.Request = request.Attempt, digest, &request
		return HomeAgentLinkAnswer{Asked: true, StepUpID: state.Question.StepUpID, ExpiresAt: state.Question.ExpiresAt}, saveHomeAgentLinkState(root, state)
	}
	// Whatever this request leads to, the one before it no longer counts.
	if err := dropHomeAgentLinkQuestion(root, &state, func(state *homeAgentLinkState) {
		state.Attempt, state.Digest, state.State, state.Ended, state.Request = request.Attempt, digest, "", "", nil
	}); err != nil {
		return HomeAgentLinkAnswer{}, err
	}
	if !pinned {
		// A request that could never be pinned (another server, an unknown or
		// escalating member, a lower generation, a retired key) asks nothing.
		if err := CheckHomeAgentLink(root, request, accounts); err != nil {
			return HomeAgentLinkAnswer{}, err
		}
	}
	state.Request = &request
	more := !state.confirmedRights().covers(rights)
	if !HomeAgentLinkNeedsOwner(root, request) && !(request.Ask && !request.Look && more) {
		if pinned {
			answer.Link, err = LoadHomeAgentLink(root)
		} else {
			answer.Link, err = InstallHomeAgentLink(root, request, accounts, now)
		}
		if err != nil {
			return HomeAgentLinkAnswer{}, err
		}
		answer.Changed, answer.MoreRights = !pinned, more
		state.State = homeAgentLinkLinked
		return answer, saveHomeAgentLinkState(root, state)
	}
	// Homelab numbers its requests and marks the ones the Owner asked for. A
	// request without a number is the Owner at the console.
	if state.declined(rights) && request.Attempt != 0 && !request.Ask {
		state.State, state.Ended = homeAgentLinkEnded, "declined"
		return HomeAgentLinkAnswer{}, errors.Join(ErrHomeAgentLinkDeclined, saveHomeAgentLinkState(root, state))
	}
	answer, err = askHomeAgentLinkOwner(root, state, homeAgentLinkQuestion{Request: request, Rights: rights}, summary, now)
	if errors.Is(err, ErrHomeAgentLinkAskedTooOften) {
		// It ends here and never asks by itself. A pinned link stays as it is.
		state.State, state.Ended = homeAgentLinkEnded, "limited"
		if pinned {
			state.State, state.Ended = homeAgentLinkLinked, ""
		}
		err = errors.Join(err, saveHomeAgentLinkState(root, state))
	}
	return answer, err
}

// AskHomeAgentLinkAgain opens the question of the newest request again, for an
// app somebody on the paired server wants to use and the Owner has not confirmed:
// the last question ran out or was not accepted, or this release offers rights
// the Owner has not seen. It is the same request with the same number, so whoever
// sent it reads the result as before. It reports whether a question is open now.
func AskHomeAgentLinkAgain(root, serverID string, accounts HomeAgentAccounts, rights HomeAgentRights, summary func(HomeAgentLinkRequest) string, now time.Time) (bool, error) {
	release, err := lockHomeAgentLink(root)
	if err != nil {
		return false, err
	}
	defer release()
	state, err := loadHomeAgentLinkState(root)
	if err != nil {
		return false, err
	}
	if state.Request == nil {
		return false, nil
	}
	request := *state.Request
	if serverID == "" || request.ServerID != serverID {
		return false, ErrHomeAgentLinkServer
	}
	kept := state.State == homeAgentLinkLinked
	switch {
	case state.State == homeAgentLinkAsked:
		return true, nil
	case state.declined(rights):
		return false, nil
	case kept && !state.confirmedRights().covers(rights):
	case state.State == homeAgentLinkEnded && slices.Contains([]string{"expired", "rejected", "limited"}, state.Ended):
		if err := CheckHomeAgentLink(root, request, accounts); err != nil {
			return false, err
		}
	default:
		return false, nil
	}
	answer, err := askHomeAgentLinkOwner(root, state, homeAgentLinkQuestion{Request: request, Rights: rights, Kept: kept}, summary(request), now)
	if errors.Is(err, ErrHomeAgentLinkAskedTooOften) {
		return false, nil
	}
	return answer.Asked, err
}

// askHomeAgentLinkOwner raises the question in the Hub. The caller holds the lock.
func askHomeAgentLinkOwner(root string, state homeAgentLinkState, question homeAgentLinkQuestion, summary string, now time.Time) (HomeAgentLinkAnswer, error) {
	if free, err := localevidence.AcquireCustodyLock(root, homeAgentLinkWaitPath, 1); err == nil {
		free()
		return HomeAgentLinkAnswer{}, ErrHomeAgentLinkNobodyWaits
	} else if busy := new(confinedfs.OutputLockBusyError); !errors.As(err, &busy) {
		return HomeAgentLinkAnswer{}, err
	}
	state.AskedAt = slices.DeleteFunc(slices.Clone(state.AskedAt), func(at time.Time) bool { return now.Sub(at) >= homeAgentLinkAskWithin })
	if len(state.AskedAt) >= homeAgentLinkAskMost {
		return HomeAgentLinkAnswer{}, ErrHomeAgentLinkAskedTooOften
	}
	state.AskedAt = append(state.AskedAt, now.UTC())
	action, err := question.action()
	if err != nil {
		return HomeAgentLinkAnswer{}, err
	}
	stepUp, err := RequestHomeOwnerStepUp(root, action, summary, now)
	if err != nil {
		return HomeAgentLinkAnswer{}, err
	}
	question.StepUpID, question.Challenge, question.ExpiresAt = stepUp.ID, stepUp.Challenge, stepUp.ExpiresAt
	state.State, state.Ended, state.Question = homeAgentLinkAsked, "", &question
	if err := saveHomeAgentLinkState(root, state); err != nil {
		removeHomeOwnerStepUpRequest(root, stepUp.ID)
		return HomeAgentLinkAnswer{}, err
	}
	return HomeAgentLinkAnswer{Asked: true, New: true, StepUpID: stepUp.ID, ExpiresAt: stepUp.ExpiresAt}, nil
}

// waitHomeAgentLinkOwner is the signer's duty: it answers for every question of
// this home while it runs. A question from before its start has ended.
// askAgain is what "Ask again" runs for the paired server.
func waitHomeAgentLinkOwner(ctx context.Context, root string, askAgain func(serverID string) (bool, error)) {
	release := func() {}
	defer func() { release() }()
	for waiting := false; ; {
		var err error
		if !waiting {
			release, waiting, err = beginHomeAgentLinkWait(root)
		} else {
			err = settleHomeAgentLinkQuestion(root, func() (HomeAgentAccounts, error) { return AuthorityHomeAgentAccounts(ctx, root) }, time.Now())
			if err == nil {
				err = askHomeAgentLinkForDevice(root, askAgain, time.Now())
			}
		}
		if err != nil {
			slog.Warn("the agent link question was not settled", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(homeAgentLinkPoll):
		}
	}
}

// askHomeAgentLinkForDevice asks once more after the Owner connected a device
// later than the question that ran out unanswered was asked: during the setup of
// a home nobody can answer it yet. A question that was refused, that a check
// ended or that was asked too often stays ended, and so does one of a linked home.
func askHomeAgentLinkForDevice(root string, askAgain func(serverID string) (bool, error), now time.Time) error {
	waits := func(state homeAgentLinkState) bool {
		return state.State == homeAgentLinkEnded && state.Ended == "expired" && state.Request != nil && len(state.AskedAt) > 0
	}
	state, err := loadHomeAgentLinkState(root)
	if err != nil || !waits(state) {
		return err
	}
	connected := newestHomeOwnerDevice(root, now)
	later := func(state homeAgentLinkState) bool {
		return connected.After(state.AskedAt[len(state.AskedAt)-1]) && connected.After(state.DeviceSeen)
	}
	if !later(state) {
		return nil
	}
	release, err := lockHomeAgentLink(root)
	if err != nil {
		return err
	}
	if state, err = loadHomeAgentLinkState(root); err != nil || !waits(state) || !later(state) {
		release()
		return err
	}
	// Noted first: if asking fails now, the Owner can still ask, as always.
	state.DeviceSeen = connected
	err = saveHomeAgentLinkState(root, state)
	release()
	if err != nil {
		return err
	}
	_, err = askAgain(state.Request.ServerID)
	return err
}

// newestHomeOwnerDevice returns when the Owner last connected a device that is
// still in use. Without a readable register or a current trust nobody could
// answer: then it is the zero time, and the next look decides.
func newestHomeOwnerDevice(root string, now time.Time) (newest time.Time) {
	registry, err := loadHomeDeviceRegistry(root)
	if err != nil || len(registry.Devices) == 0 {
		return newest
	}
	trust, err := loadCurrentHomeTrust(root, now)
	if err != nil {
		return newest
	}
	for _, device := range registry.Devices {
		if device.AccountSubject != trust.PocketID.Subject || !device.Active(now) {
			continue
		}
		connected := device.EnrolledAt
		if at := device.Approval.At; at != nil && at.After(connected) {
			connected = *at
		}
		if connected.After(newest) {
			newest = connected
		}
	}
	return newest
}

// beginHomeAgentLinkWait shows every command that somebody waits and ends the
// question an earlier signer left behind, both before a command can ask. One the
// Owner has answered stays for settleHomeAgentLinkQuestion: the device was told
// that the answer counts.
func beginHomeAgentLinkWait(root string) (func(), bool, error) {
	none := func() {}
	unlock, err := lockHomeAgentLink(root)
	if err != nil {
		return none, false, err
	}
	defer unlock()
	release, err := localevidence.AcquireCustodyLock(root, homeAgentLinkWaitPath, 1)
	if err != nil {
		return none, false, err
	}
	state, err := loadHomeAgentLinkState(root)
	if err == nil && state.State == homeAgentLinkAsked && !homeAgentLinkQuestionAnswered(root, state) {
		err = endHomeAgentLinkQuestion(root, state, "expired")
	}
	if err != nil {
		release()
		return none, false, err
	}
	return release, true, nil
}

func homeAgentLinkQuestionAnswered(root string, state homeAgentLinkState) bool {
	if state.Question == nil {
		return false
	}
	stepUp, err := loadHomeOwnerStepUpRequest(root, state.Question.StepUpID)
	return err == nil && stepUp.answered()
}

func endHomeAgentLinkQuestion(root string, state homeAgentLinkState, ended string) error {
	kept := state.Question != nil && state.Question.Kept
	return dropHomeAgentLinkQuestion(root, &state, func(state *homeAgentLinkState) {
		state.State, state.Ended = homeAgentLinkEnded, ended
		if kept {
			state.State, state.Ended = homeAgentLinkLinked, ""
		}
	})
}

// settleHomeAgentLinkQuestion pins the link as soon as the Owner approved it.
// Reading the answer, the check that the question is still the newest and the
// pin are one step under the lock.
func settleHomeAgentLinkQuestion(root string, authority func() (HomeAgentAccounts, error), now time.Time) error {
	// Without a question there is nothing to lock for.
	if state, err := loadHomeAgentLinkState(root); err != nil || state.State != homeAgentLinkAsked {
		return err
	}
	release, err := lockHomeAgentLink(root)
	if err != nil {
		return err
	}
	defer release()
	state, err := loadHomeAgentLinkState(root)
	if err != nil || state.State != homeAgentLinkAsked || state.Question == nil {
		return err
	}
	question := *state.Question
	stepUp, err := loadHomeOwnerStepUpRequest(root, question.StepUpID)
	switch {
	case err != nil, !stepUp.answered() && !now.Before(question.ExpiresAt):
		return endHomeAgentLinkQuestion(root, state, "expired")
	case stepUp.Declined:
		return endHomeAgentLinkQuestion(root, state, "declined")
	case stepUp.IDToken == "":
		return nil
	}
	action, err := question.action()
	if err != nil {
		return err
	}
	trust, err := loadCurrentHomeTrust(root, now)
	if err == nil {
		_, err = VerifyHomeStepUp(root, action, HomeStepUpApprover{Account: trust.PocketID.Subject}, question.Challenge, stepUp.IDToken, now)
	}
	if err != nil {
		return endHomeAgentLinkQuestion(root, state, "rejected")
	}
	accounts, err := authority()
	if err == nil {
		// The command checked the request against this server's own Guard
		// enrollment before it asked; only that command can read it.
		_, err = pinHomeAgentLink(root, question.Request, accounts, now)
	}
	switch {
	case errors.Is(err, ErrHomeAgentLinkRefused):
		return endHomeAgentLinkQuestion(root, state, "refused")
	case err != nil:
		return errors.Join(err, endHomeAgentLinkQuestion(root, state, "account"))
	}
	return dropHomeAgentLinkQuestion(root, &state, func(state *homeAgentLinkState) {
		state.State, state.Rights, state.Declined = homeAgentLinkLinked, question.Rights, nil
	})
}

// AuthorityHomeAgentAccounts resolves the accounts of a link at this Authority's
// Pocket ID. The owner's kombify subject maps to the Owner whose custody this
// host holds, never to a username a request names.
func AuthorityHomeAgentAccounts(ctx context.Context, root string) (HomeAgentAccounts, error) {
	custody, err := localevidence.LoadOwnerCustody(root)
	if err != nil {
		return HomeAgentAccounts{}, errors.New("identity: the agent link needs the host that holds this node's Owner custody")
	}
	key, err := localevidence.ReadBasementRuntimePocketIDAdminKey(root)
	if err != nil {
		return HomeAgentAccounts{}, errors.New("identity: the agent link needs this Authority's Pocket ID to resolve the linked members")
	}
	client := pocketid.NewClient(localowner.PocketIDLocalAPI(), key)
	return HomeAgentAccounts{
		OwnerUsername: custody.PocketID.Username,
		Resolve: func(username string) (string, error) {
			users, findErr := client.FindUsersByUsername(ctx, username)
			if findErr != nil {
				return "", findErr
			}
			if len(users) != 1 || users[0].Disabled || users[0].ID == "" {
				return "", errors.New("no single enabled Pocket ID user has this username")
			}
			return users[0].ID, nil
		},
	}, nil
}
