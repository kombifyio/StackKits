package stackspecintent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"gopkg.in/yaml.v3"
)

// ErrSettlementOnly refuses a replacement of a stored intent that the current
// contract refuses for a privileged access policy without the owner's opt-in,
// when the candidate is anything other than the settlement of exactly those
// policies.
const ErrSettlementOnly ErrorCode = "privileged-route-settlement-only"

// SettlementChoice is the owner's decision for one refused privileged policy.
type SettlementChoice string

const (
	// SettlementLocalOnly narrows the policy to local-only: the routes it
	// guards stop answering from outside the server's own network.
	SettlementLocalOnly SettlementChoice = "local-only"

	// SettlementKeepRemote keeps the stored exposure with the owner's explicit
	// opt-in and the proofs the contract requires for it: enrolled-device
	// authentication and owner step-up.
	SettlementKeepRemote SettlementChoice = "keep-remote"
)

// Settlement is the admitted settlement of one stored intent.
type Settlement struct {
	// Policies maps each settled access policy to the owner's choice.
	Policies map[string]SettlementChoice
}

// Revision is the hash of the exact stored intent bytes. A stored intent the
// current contract refuses has no CUE-normalized hash, so its settlement is
// bound to these bytes (the same digest the decision receipt names revision).
func Revision(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// SettlePolicy applies one settlement choice to one access policy object. It
// changes only the members the choice names and never infers the choice from
// the stored value.
func SettlePolicy(policy map[string]any, choice SettlementChoice) (map[string]any, error) {
	if policy == nil {
		return nil, errors.New("access policy is missing")
	}
	settled := maps.Clone(policy)
	switch choice {
	case SettlementLocalOnly:
		settled["exposure"] = "local-only"
		delete(settled, "ownerRemoteOptIn")
	case SettlementKeepRemote:
		settled["ownerRemoteOptIn"] = true
		settled["authentication"] = "human+device"
		settled["enrolledDeviceRequired"] = true
		settled["ownerStepUpRequired"] = true
	default:
		return nil, fmt.Errorf("unknown settlement choice %q", choice)
	}
	return settled, nil
}

// settlementChoiceOf reads the choice a candidate policy expresses for a
// refused stored policy, or reports that it expresses none.
func settlementChoiceOf(stored, candidate map[string]any) (SettlementChoice, bool) {
	if candidate == nil {
		return "", false
	}
	optIn, hasOptIn := candidate["ownerRemoteOptIn"].(bool)
	if candidate["exposure"] == "local-only" && (!hasOptIn || !optIn) {
		return SettlementLocalOnly, true
	}
	// The Cloud Kit's sign-in routes changed their privilege from identity to
	// sign-in. Which policies may follow is decided by the settled intent the
	// candidate is compared with, not here.
	if hasOptIn && optIn && candidate["exposure"] == stored["exposure"] &&
		stored["privilege"] == "identity" && candidate["privilege"] == "sign-in" {
		return SettlementKeepRemote, true
	}
	if hasOptIn && optIn && candidate["exposure"] == stored["exposure"] &&
		candidate["authentication"] == "human+device" &&
		candidate["enrolledDeviceRequired"] == true && candidate["ownerStepUpRequired"] == true {
		return SettlementKeepRemote, true
	}
	return "", false
}

// admitPrivilegedRouteSettlement admits a candidate in place of a stored
// intent that the current contract refuses solely because privileged access
// policies are not local-only and carry no owner opt-in. The candidate must
// settle every refused policy, each to local-only or to remote reach with the
// opt-in and its proofs, and must equal the stored intent with exactly those
// settlements applied: the stored intent, settled by this function, must
// normalize to the candidate's own spec hash. The settled intent also has the
// settings replaced that a later release retired (stackspecmigration
// WithoutRetiredSettings) and the Cloud Kit's kept sign-in policies moved to
// privilege sign-in, because no release plans it otherwise. Each of these has
// exactly one admitted result. Any other difference is refused, so no other
// change passes before the route is settled.
func admitPrivilegedRouteSettlement(
	authority *architecturev2.Service,
	currentRaw []byte,
	candidate architecturev2.StackSpecValidation,
	refs []string,
) (Settlement, error) {
	if len(refs) == 0 {
		return Settlement{}, errors.New("the refusal names no access policy to settle")
	}
	var stored map[string]any
	if err := yaml.Unmarshal(currentRaw, &stored); err != nil || stored == nil {
		return Settlement{}, errors.New("the stored intent is not one StackSpec object")
	}
	stored, _, err := stackspecmigration.WithoutRetiredSettings(stored)
	if err != nil {
		return Settlement{}, fmt.Errorf("replace the retired settings of the stored intent: %w", err)
	}
	var proposed map[string]any
	if err := json.Unmarshal(candidate.CanonicalStackSpec, &proposed); err != nil {
		return Settlement{}, fmt.Errorf("decode the candidate StackSpec: %w", err)
	}
	storedAccess, _ := stored["access"].(map[string]any)
	proposedAccess, _ := proposed["access"].(map[string]any)
	settledAccess := maps.Clone(storedAccess)
	settlement := Settlement{Policies: make(map[string]SettlementChoice, len(refs))}
	for _, ref := range refs {
		storedPolicy, _ := storedAccess[ref].(map[string]any)
		proposedPolicy, _ := proposedAccess[ref].(map[string]any)
		if storedPolicy == nil {
			return Settlement{}, fmt.Errorf("the stored intent has no access policy %q", ref)
		}
		choice, ok := settlementChoiceOf(storedPolicy, proposedPolicy)
		if !ok {
			return Settlement{}, fmt.Errorf("access policy %q is neither local-only nor remote with the owner opt-in, enrolled-device authentication and owner step-up", ref)
		}
		settledPolicy, err := SettlePolicy(storedPolicy, choice)
		if err != nil {
			return Settlement{}, err
		}
		settledAccess[ref] = settledPolicy
		settlement.Policies[ref] = choice
	}
	settled := maps.Clone(stored)
	settled["access"] = settledAccess
	signInPolicies := stackspecmigration.MigrateSignInPolicies(settled)
	settledRaw, err := json.Marshal(settled)
	if err != nil {
		return Settlement{}, fmt.Errorf("encode the settled intent: %w", err)
	}
	normalized, err := authority.ValidateStackSpec(settledRaw)
	if err != nil {
		return Settlement{}, fmt.Errorf("the stored intent with only the settlement applied is not CUE-valid: %w", err)
	}
	if normalized.SpecHash != candidate.SpecHash {
		for _, ref := range signInPolicies {
			if policy, _ := proposedAccess[ref].(map[string]any); policy["privilege"] != "sign-in" {
				return Settlement{}, fmt.Errorf("access policy %q guards only sign-in routes and must move from privilege identity to sign-in, with human authentication and no owner step-up", ref)
			}
		}
		return Settlement{}, errors.New("the candidate changes more than the refused access policies")
	}
	return settlement, nil
}

// settlementRefusal is the store error of a refused settlement.
func settlementRefusal(revision, candidateHash string, refs []string, cause error) *Error {
	return &Error{
		Code: ErrSettlementOnly, CurrentSpecHash: revision, CandidateSpecHash: candidateHash,
		Cause: fmt.Errorf("the stored intent needs the owner's decision for access policies %s first; only their settlement is accepted until then: %w",
			strings.Join(slices.Clone(refs), ", "), cause),
	}
}

// admitStoredIntentSettlement decides the replacement of a stored intent that
// the current contract refuses for privileged access policies without the
// owner opt-in. The settlement itself binds the candidate to the exact stored
// content, so an expected hash is optional; when given it must be the
// Revision of the stored bytes.
func admitStoredIntentSettlement(
	authority *architecturev2.Service,
	currentRaw []byte,
	candidate architecturev2.StackSpecValidation,
	refs []string,
	expected string,
	requireAlreadyApplied bool,
) (Settlement, error) {
	revision := Revision(currentRaw)
	if requireAlreadyApplied {
		return Settlement{}, &Error{Code: ErrResumeRequired, CurrentSpecHash: revision, CandidateSpecHash: candidate.SpecHash,
			Cause: errors.New("resume cannot settle a stored intent that needs the owner's privileged route decision")}
	}
	if expected != "" && expected != revision {
		return Settlement{}, &Error{Code: ErrCASConflict, CurrentSpecHash: revision, CandidateSpecHash: candidate.SpecHash,
			Cause: errors.New("expected_spec_hash does not match the revision of the stored intent that needs the owner's privileged route decision")}
	}
	settlement, err := admitPrivilegedRouteSettlement(authority, currentRaw, candidate, refs)
	if err != nil {
		return Settlement{}, settlementRefusal(revision, candidate.SpecHash, refs, err)
	}
	return settlement, nil
}
