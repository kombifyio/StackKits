package backuplifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
)

// AppGroupControl is v2 inside the EXISTING signed owning journal. Original
// remains the immutable G0 anchor; generations are appended, never substituted
// into the v1 exact-container field. A native acknowledgment is not a receipt.
type AppGroupControl struct {
	Version  int                `json:"version"`
	Binding  AppGroupBinding    `json:"binding"`
	Original AppGroupGeneration `json:"original"`
	Effects  []AppGroupEffect   `json:"effects,omitempty"`
	Closed   bool               `json:"closed,omitempty"`
}
type AppGroupBinding struct {
	ManagerID                string           `json:"managerId"`
	ManagerContainerID       string           `json:"managerContainerId"`
	ManagerImage             string           `json:"managerImage"`
	SourceDigest             string           `json:"sourceDigest"`
	InstallationDigest       string           `json:"installationDigest"`
	OwnerRef                 string           `json:"ownerRef"`
	SiteRef                  string           `json:"siteRef"`
	NodeRef                  string           `json:"nodeRef"`
	AppID                    int              `json:"appId"`
	AppURN                   string           `json:"appUrn"`
	LogicalProject           string           `json:"logicalProject"`
	PhysicalProject          string           `json:"physicalProject"`
	BindingDigest            string           `json:"bindingDigest"`
	JournalOperationID       string           `json:"journalOperationId"`
	NativeJournalOperationID string           `json:"nativeJournalOperationId"`
	PolicySourceDigest       string           `json:"policySourceDigest"`
	AuthorityLineage         AuthorityLineage `json:"authorityLineage"`
	QualificationDigest      string           `json:"qualificationDigest"`
	AppliedRequestDigest     string           `json:"appliedRequestDigest"`
	CustodyDigest            string           `json:"custodyDigest"`
	GroupID                  string           `json:"groupId"`
	RecipeDigest             string           `json:"recipeDigest"`
	EffectiveInputDigest     string           `json:"effectiveInputDigest"`
}
type AppGroupVolume struct {
	Name           string `json:"name"`
	Mountpoint     string `json:"mountpoint"`
	Driver         string `json:"driver"`
	IdentityDigest string `json:"identityDigest"`
}
type AppGroupGeneration struct {
	ConfigDigests map[string]string           `json:"configDigests"`
	Containers    []SnapshotQuiescedContainer `json:"containers"`
	Volumes       []AppGroupVolume            `json:"volumes"`
	Absent        bool                        `json:"absent"`
	Partial       bool                        `json:"partial,omitempty"`
}
type AppGroupEffect struct {
	Action     string              `json:"action"`
	State      string              `json:"state"`
	Handle     string              `json:"handle,omitempty"`
	Receipt    *AppGroupReceipt    `json:"receipt,omitempty"`
	Negative   *AppGroupNegative   `json:"negative,omitempty"`
	Generation *AppGroupGeneration `json:"generation,omitempty"`
}
type AppGroupReceipt struct {
	OperationID            string `json:"operationId"`
	PredecessorOperationID string `json:"predecessorOperationId,omitempty"`
	RequestDigest          string `json:"requestDigest"`
	WitnessDigest          string `json:"witnessDigest"`
	ComposeExit            int    `json:"composeExit"`
	PreviousCustodyDigest  string `json:"previousCustodyDigest"`
}

const ControlAdopted = "adopted"
const ControlNegativeAdopted = "negative-adopted"
const ControlFailed = "failed"

var ErrAppGroupFailed = errors.New("app-group original effect settled negatively")

// A negative witness never proves STOP or START success. Local undispatched
// proof is bound to the exact signed pre-dispatch journal; native proof is
// bound to the original operation and its authenticated durable witness.
type AppGroupNegative struct {
	DispatchPhase          string `json:"dispatchPhase,omitempty"`
	OperationID            string `json:"operationId,omitempty"`
	PredecessorOperationID string `json:"predecessorOperationId,omitempty"`
	RequestDigest          string `json:"requestDigest,omitempty"`
	WitnessDigest          string `json:"witnessDigest"`
	Kind                   string `json:"kind"`
	Phase                  string `json:"phase"`
	Reason                 string `json:"reason"`
	NoNativeActuation      bool   `json:"noNativeActuation"`
	ComposeExit            *int   `json:"composeExit,omitempty"`
	PreviousCustodyDigest  string `json:"previousCustodyDigest"`
}
type AppGroupNegativeDriver interface {
	RecoverUndispatched(context.Context, AppGroupControl, AppGroupEffect) (AppGroupNegative, AppGroupGeneration, error)
	ReadbackNegative(context.Context, AppGroupControl, string, string) (AppGroupNegative, AppGroupGeneration, error)
}

func groupEffectSettled(e AppGroupEffect) bool {
	return e.State == ControlObserved || e.State == ControlFailed
}
func groupActionAllowed(g AppGroupControl, action string) bool {
	if len(g.Effects) == 0 {
		return action == "stop"
	}
	if len(g.Effects) >= 16 {
		return false
	}
	e := g.Effects[len(g.Effects)-1]
	if !groupEffectSettled(e) {
		return false
	}
	if e.State == ControlFailed {
		return action == "rollback-stop" || action == "rollback-start" && AppGroupStopped(g)
	}
	switch e.Action {
	case "stop":
		return action == "start" || action == "rollback-start"
	case "start":
		return action == "rollback-stop"
	case "rollback-stop":
		return action == "rollback-start"
	}
	return false
}

// The driver must bind its dormant handle to an exact command/action/nonce and
// native operation. Complete proves terminal native success; Readback then
// independently checks absent writers or the full successor graph and volumes.
// Adopt must atomically CAS existing node custody from the preceding journaled
// generation to the already signed successor. It must be idempotent on replay.
type AppGroupControlDriver interface {
	RuntimeControlDriver
	Hold(context.Context, AppGroupControl) error
	VerifyCurrent(context.Context, AppGroupControl) error
	Readback(context.Context, AppGroupControl, string, string) (AppGroupReceipt, AppGroupGeneration, error)
	Adopt(context.Context, AppGroupControl) error
	Close(context.Context, AppGroupControl) error
}

var groupVolumeName = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,254}$`)
var groupProjectName = regexp.MustCompile(`^stackkit-[a-z0-9][a-z0-9-]{0,125}$`)
var groupPinnedImage = regexp.MustCompile(`^.+@sha256:[a-f0-9]{64}$`)
var groupSHA = regexp.MustCompile(`^[a-f0-9]{64}$`)
var groupID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[1-8][a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)

func CloneAppGroups(groups []AppGroupControl) []AppGroupControl {
	if groups == nil {
		return nil
	}
	raw, _ := json.Marshal(groups)
	var out []AppGroupControl
	_ = json.Unmarshal(raw, &out)
	return out
}
func AppGroupDigest(value any) string {
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func (g AppGroupControl) InitialRunning() bool {
	return len(g.Original.Containers) > 0 && g.Original.Containers[0].WasRunning
}
func (g AppGroupControl) Current() AppGroupGeneration {
	for i := len(g.Effects) - 1; i >= 0; i-- {
		if g.Effects[i].Generation != nil {
			return *g.Effects[i].Generation
		}
	}
	return g.Original
}

var groupSHA256Digest = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func AppGroupRestored(g AppGroupControl) bool {
	if !g.InitialRunning() {
		return len(g.Effects) == 0
	}
	if len(g.Effects) == 0 {
		return true
	}
	e := g.Effects[len(g.Effects)-1]
	if e.State == ControlFailed && e.Negative != nil && e.Negative.NoNativeActuation {
		g.Effects = g.Effects[:len(g.Effects)-1]
		return AppGroupRestored(g)
	}
	return controlStarts(e.Action) && e.State == ControlObserved
}
func AppGroupStopped(g AppGroupControl) bool {
	if !g.InitialRunning() {
		return len(g.Effects) == 0
	}
	if len(g.Effects) == 0 {
		return false
	}
	e := g.Effects[len(g.Effects)-1]
	if e.State == ControlFailed && e.Negative != nil && e.Negative.NoNativeActuation {
		g.Effects = g.Effects[:len(g.Effects)-1]
		return AppGroupStopped(g)
	}
	return !controlStarts(e.Action) && e.State == ControlObserved
}
