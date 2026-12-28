package stackspecintent

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// BootstrapLevel is the application setup depth (ADR-0055 §2-§3). It is
// independent of install.mode, which stays the execution/lifecycle mode.
//
// Tier 1 (Core rollout + Required Safety Init) is mandatory at EVERY level and
// always fails closed. The level controls only Tier 2: identity runs declared
// Tier-2a setup actions with every existing trigger and approval prerequisite,
// tailored adds Tier-2b personalization.
type BootstrapLevel string

const (
	// BootstrapLevelClean runs mandatory Tier-1 safety init only and skips
	// every Tier-2 action (outcome skipped-clean-rollout), leaving each
	// application private behind Access Gate for its own first-run wizard.
	BootstrapLevelClean BootstrapLevel = "clean"
	// BootstrapLevelIdentity runs eligible Tier-2a declared setup actions
	// (owner/OIDC bootstrap). A Tier-2a failure degrades only that workload.
	BootstrapLevelIdentity BootstrapLevel = "identity"
	// BootstrapLevelTailored runs Tier-2a plus Tier-2b personalization.
	BootstrapLevelTailored BootstrapLevel = "tailored"

	// DefaultBootstrapLevel is what init and install materialize when the
	// operator chose nothing. CUE carries no default.
	DefaultBootstrapLevel = BootstrapLevelTailored
)

// BootstrapLevelSource is the provenance of a stack-wide or resolved level.
type BootstrapLevelSource string

const (
	BootstrapLevelSourceUnifierProposal       BootstrapLevelSource = "unifier_proposal"
	BootstrapLevelSourceSystemDefault         BootstrapLevelSource = "system_default"
	BootstrapLevelSourceExplicitStackOverride BootstrapLevelSource = "explicit_stack_override"
	BootstrapLevelSourceUpgradeMigrated       BootstrapLevelSource = "upgrade_migrated"
	// Resolved-only provenance values.
	BootstrapLevelSourceBareClamp        BootstrapLevelSource = "bare_clamp"
	BootstrapLevelSourceWorkloadOverride BootstrapLevelSource = "workload_override"
	// BootstrapLevelSourceGroupOverride is the explicit level of the primary
	// workload of the same use case.
	BootstrapLevelSourceGroupOverride BootstrapLevelSource = "group_override"
)

// SkippedCleanOutcome is the Tier-2 outcome recorded for a clean workload.
const SkippedCleanOutcome = "skipped-clean-rollout"

// ErrAppliedPlanPredatesBootstrapLevel marks an applied ResolvedPlan compiled
// before the bootstrap-level cutover. Setup never guesses a level for it.
var ErrAppliedPlanPredatesBootstrapLevel = errors.New("the applied ResolvedPlan predates install.bootstrapLevel; run `stackkit migrate --bootstrap-level`, then `stackkit generate` and `stackkit apply` before any application setup")

// ParseBootstrapLevel validates a level. An empty value is an error; callers
// that author a new stack materialize DefaultBootstrapLevel themselves.
func ParseBootstrapLevel(raw string) (BootstrapLevel, error) {
	switch level := BootstrapLevel(strings.ToLower(strings.TrimSpace(raw))); level {
	case BootstrapLevelClean, BootstrapLevelIdentity, BootstrapLevelTailored:
		return level, nil
	default:
		return "", fmt.Errorf("invalid bootstrap level %q: expected %q, %q or %q", raw, BootstrapLevelClean, BootstrapLevelIdentity, BootstrapLevelTailored)
	}
}

// ParseBootstrapLevelSource validates a spec-level provenance value.
func ParseBootstrapLevelSource(raw string) (BootstrapLevelSource, error) {
	switch source := BootstrapLevelSource(strings.TrimSpace(raw)); source {
	case BootstrapLevelSourceUnifierProposal, BootstrapLevelSourceSystemDefault, BootstrapLevelSourceExplicitStackOverride, BootstrapLevelSourceUpgradeMigrated:
		return source, nil
	default:
		return "", fmt.Errorf("invalid bootstrap level source %q", raw)
	}
}

// RunsTier2a reports whether declared Tier-2a setup actions run at the level.
func (level BootstrapLevel) RunsTier2a() bool {
	return level == BootstrapLevelIdentity || level == BootstrapLevelTailored
}

// RunsTier2b reports whether Tier-2b personalization runs at the level.
func (level BootstrapLevel) RunsTier2b() bool { return level == BootstrapLevelTailored }

// Tier1SafetyRequirements enumerates the non-negotiable Tier-1 invariants that
// MUST hold at every bootstrap level (ADR-0055 §3).
type Tier1SafetyRequirements struct {
	DigestPinnedImages        bool `json:"digestPinnedImages"`
	PrivateNetworks           bool `json:"privateNetworks"`
	WalletSecretCustody       bool `json:"walletSecretCustody"`
	ZeroDefaultPasswords      bool `json:"zeroDefaultPasswords"`
	UnsafeRegistrationClosed  bool `json:"unsafeRegistrationClosed"`
	CorePocketIDAndAccessGate bool `json:"corePocketIdAndAccessGate"`
	PrivateByDefaultRouting   bool `json:"privateByDefaultRouting"`
	FailClosed                bool `json:"failClosed"`
}

// MandatoryTier1Safety returns the invariant Tier-1 safety baseline. clean
// never weakens or skips any field here.
func MandatoryTier1Safety() Tier1SafetyRequirements {
	return Tier1SafetyRequirements{
		DigestPinnedImages:        true,
		PrivateNetworks:           true,
		WalletSecretCustody:       true,
		ZeroDefaultPasswords:      true,
		UnsafeRegistrationClosed:  true,
		CorePocketIDAndAccessGate: true,
		PrivateByDefaultRouting:   true,
		FailClosed:                true,
	}
}

// RolloutTierPolicy describes how Tier 1 and Tier 2 execute for a level.
type RolloutTierPolicy struct {
	BootstrapLevel           BootstrapLevel          `json:"bootstrapLevel"`
	Tier1Mandatory           bool                    `json:"tier1Mandatory"`
	Tier1Safety              Tier1SafetyRequirements `json:"tier1Safety"`
	Tier2aSetupActions       bool                    `json:"tier2aSetupActions"`
	Tier2bPersonalization    bool                    `json:"tier2bPersonalization"`
	Tier2FailureDegradesOnly bool                    `json:"tier2FailureDegradesOnly"`
	Tier2CleanSkipOutcome    string                  `json:"tier2CleanSkipOutcome"`
}

// RolloutPolicyForBootstrapLevel returns the exact tier contract for level.
func RolloutPolicyForBootstrapLevel(level BootstrapLevel) (RolloutTierPolicy, error) {
	normalized, err := ParseBootstrapLevel(string(level))
	if err != nil {
		return RolloutTierPolicy{}, err
	}
	return RolloutTierPolicy{
		BootstrapLevel:           normalized,
		Tier1Mandatory:           true,
		Tier1Safety:              MandatoryTier1Safety(),
		Tier2aSetupActions:       normalized.RunsTier2a(),
		Tier2bPersonalization:    normalized.RunsTier2b(),
		Tier2FailureDegradesOnly: true,
		Tier2CleanSkipOutcome:    SkippedCleanOutcome,
	}, nil
}

// InitialBootstrapLevel is what init and install materialize into a new
// StackSpec: an explicit operator choice is explicit_stack_override, no
// choice is the system default tailored.
func InitialBootstrapLevel(raw string) (StackBootstrapLevel, error) {
	if strings.TrimSpace(raw) == "" {
		return StackBootstrapLevel{Level: DefaultBootstrapLevel, Source: BootstrapLevelSourceSystemDefault}, nil
	}
	level, err := ParseBootstrapLevel(raw)
	if err != nil {
		return StackBootstrapLevel{}, err
	}
	return StackBootstrapLevel{Level: level, Source: BootstrapLevelSourceExplicitStackOverride}, nil
}

// StackBootstrapLevel is the persisted stack-wide level of a StackSpec.
type StackBootstrapLevel struct {
	Level  BootstrapLevel       `json:"bootstrapLevel"`
	Source BootstrapLevelSource `json:"bootstrapLevelSource"`
}

// BootstrapLevelFromCanonicalStackSpec reads the persisted stack-wide level.
// A spec without install.bootstrapLevel fails closed; one without a source
// resolves as explicit_stack_override.
func BootstrapLevelFromCanonicalStackSpec(canonical []byte) (StackBootstrapLevel, error) {
	var spec struct {
		Install struct {
			BootstrapLevel       string `json:"bootstrapLevel"`
			BootstrapLevelSource string `json:"bootstrapLevelSource"`
		} `json:"install"`
	}
	if err := json.Unmarshal(canonical, &spec); err != nil {
		return StackBootstrapLevel{}, fmt.Errorf("decode StackSpec install: %w", err)
	}
	if strings.TrimSpace(spec.Install.BootstrapLevel) == "" {
		return StackBootstrapLevel{}, errors.New("StackSpec has no install.bootstrapLevel; run `stackkit migrate --bootstrap-level`")
	}
	level, err := ParseBootstrapLevel(spec.Install.BootstrapLevel)
	if err != nil {
		return StackBootstrapLevel{}, err
	}
	source := BootstrapLevelSourceExplicitStackOverride
	if strings.TrimSpace(spec.Install.BootstrapLevelSource) != "" {
		if source, err = ParseBootstrapLevelSource(spec.Install.BootstrapLevelSource); err != nil {
			return StackBootstrapLevel{}, err
		}
	}
	return StackBootstrapLevel{Level: level, Source: source}, nil
}

// ResolvedBootstrapLevel is one level as the applied plan resolved it.
type ResolvedBootstrapLevel struct {
	Level  BootstrapLevel       `json:"bootstrapLevel"`
	Source BootstrapLevelSource `json:"bootstrapLevelSource"`
}

// AppliedBootstrapLevels is the setup depth the applied ResolvedPlan binds:
// the stack-wide level and every workload's resolved level.
type AppliedBootstrapLevels struct {
	Install   ResolvedBootstrapLevel            `json:"install"`
	Workloads map[string]ResolvedBootstrapLevel `json:"workloads"`
}

// ForWorkload returns the applied level of workloadID. A workload the plan
// does not list falls back to the stack-wide level (bare already clamped).
func (levels AppliedBootstrapLevels) ForWorkload(workloadID string) ResolvedBootstrapLevel {
	if level, ok := levels.Workloads[strings.TrimSpace(workloadID)]; ok {
		return level
	}
	return levels.Install
}

// BootstrapLevelsFromResolvedPlan reads the applied levels from a decoded
// canonical ResolvedPlan. It fails closed with
// ErrAppliedPlanPredatesBootstrapLevel when any level is missing.
func BootstrapLevelsFromResolvedPlan(plan map[string]any) (AppliedBootstrapLevels, error) {
	install, _ := plan["install"].(map[string]any)
	if install == nil {
		return AppliedBootstrapLevels{}, ErrAppliedPlanPredatesBootstrapLevel
	}
	stack, err := resolvedLevel(install)
	if err != nil {
		return AppliedBootstrapLevels{}, err
	}
	if mode, _ := install["mode"].(string); strings.EqualFold(strings.TrimSpace(mode), "bare") && stack.Level != BootstrapLevelClean {
		return AppliedBootstrapLevels{}, fmt.Errorf("applied ResolvedPlan installs bare at bootstrap level %q; bare is always clean", stack.Level)
	}
	result := AppliedBootstrapLevels{Install: stack, Workloads: map[string]ResolvedBootstrapLevel{}}
	workloads, _ := plan["workloads"].([]any)
	for _, raw := range workloads {
		workload, _ := raw.(map[string]any)
		id, _ := workload["id"].(string)
		if strings.TrimSpace(id) == "" {
			continue
		}
		level, err := resolvedLevel(workload)
		if err != nil {
			return AppliedBootstrapLevels{}, fmt.Errorf("workload %q: %w", id, err)
		}
		result.Workloads[id] = level
	}
	return result, nil
}

func resolvedLevel(object map[string]any) (ResolvedBootstrapLevel, error) {
	rawLevel, _ := object["bootstrapLevel"].(string)
	if strings.TrimSpace(rawLevel) == "" {
		return ResolvedBootstrapLevel{}, ErrAppliedPlanPredatesBootstrapLevel
	}
	level, err := ParseBootstrapLevel(rawLevel)
	if err != nil {
		return ResolvedBootstrapLevel{}, err
	}
	source, _ := object["bootstrapLevelSource"].(string)
	if strings.TrimSpace(source) == "" {
		return ResolvedBootstrapLevel{}, ErrAppliedPlanPredatesBootstrapLevel
	}
	return ResolvedBootstrapLevel{Level: level, Source: BootstrapLevelSource(source)}, nil
}
