// Package applyledger records what one Apply actually did, unit by unit.
//
// A rollout that half-succeeded used to reach the operator as a single error
// string, and a rollout that succeeded reached dashboards as a single green
// result. Neither said which module was running and which was not. The ledger
// is that missing per-unit truth: it names every runtime requirement the plan
// declared, what happened to it, why, whether retrying can help, and what to do
// next.
//
// It is a projection, not an authority: the sealed Apply result and the durable
// journal remain the evidence. The ledger exists so an operator, an installer,
// and a dashboard can read the same account of the run.
package applyledger

import (
	"sort"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeapply"
	"github.com/kombifyio/stackkits/internal/applyoutcome"
	"github.com/kombifyio/stackkits/internal/generationartifact"
)

// SchemaVersion identifies the machine-readable ledger.
const SchemaVersion = "stackkit.apply-outcome-ledger/v1"

// Outcome is the closed per-unit vocabulary.
type Outcome string

const (
	// OutcomeApplied means the unit was applied and its health targets passed.
	OutcomeApplied Outcome = "applied"
	// OutcomeDegraded means the runtime applied but at least one health target
	// did not pass.
	OutcomeDegraded Outcome = "degraded"
	// OutcomeFailed means the unit did not apply.
	OutcomeFailed Outcome = "failed"
	// OutcomeSkipped means the unit was never attempted, because an earlier
	// critical failure stopped execution or a gate excluded it.
	OutcomeSkipped Outcome = "skipped"
	// OutcomeUnverified means the unit applied but its health could not be
	// observed. It is never reported as applied.
	OutcomeUnverified Outcome = "unverified"
	// OutcomeOutOfScope means another host of the same StackInstance executes
	// the unit. It is neither a failure nor evidence that the unit applied.
	OutcomeOutOfScope Outcome = "out_of_scope"
)

// Overall is the closed aggregate vocabulary for a whole Apply.
type Overall string

const (
	// OverallApplied means every unit applied.
	OverallApplied Overall = "applied"
	// OverallPendingPostApply means runtime convergence is recorded and post-apply work is outstanding.
	OverallPendingPostApply Overall = "pending_post_apply"
	// OverallCompletedDegraded means the core came up but at least one unit did
	// not. The rollout is usable and incomplete, and says so.
	OverallCompletedDegraded Overall = "completed_degraded"
	// OverallFailed means a unit the stack depends on did not apply.
	OverallFailed Overall = "failed"
	// OverallBlocked means host admission refused before anything was mutated.
	OverallBlocked Overall = "blocked"
)

// Criticality decides whether one unit's failure fails the whole Apply. It is
// declared by the kit authority, never inferred here.
type Criticality string

const (
	// CriticalityCore is the runtime the stack cannot exist without.
	CriticalityCore Criticality = "core"
	// CriticalityPlatform is the delivery machinery workloads depend on.
	CriticalityPlatform Criticality = "platform"
	// CriticalityWorkload is one user-facing application.
	CriticalityWorkload Criticality = "workload"
	// CriticalityAddon is an optional capability.
	CriticalityAddon Criticality = "addon"
)

// Critical reports whether a failure of this tier must fail the whole Apply.
func (c Criticality) Critical() bool {
	return c == CriticalityCore || c == CriticalityPlatform || c == ""
}

// Subject identifies one unit using the same keys the verified Apply result
// already exposes, so a consumer can correlate a ledger row with applied
// workload identities without a second vocabulary.
type Subject struct {
	WorkloadRef         string `json:"workloadRef,omitempty"`
	RequirementID       string `json:"requirementId"`
	InstanceRef         string `json:"instanceRef,omitempty"`
	RuntimeOwnerRef     string `json:"runtimeOwnerRef,omitempty"`
	ModuleRef           string `json:"moduleRef,omitempty"`
	SiteRef             string `json:"siteRef,omitempty"`
	NodeRef             string `json:"nodeRef,omitempty"`
	ExecutionChannelRef string `json:"executionChannelRef,omitempty"`
}

// Failure states why a unit did not apply, in terms a caller can act on.
type Failure struct {
	Class       string   `json:"class"`
	Code        string   `json:"code,omitempty"`
	Retryable   bool     `json:"retryable"`
	Transient   bool     `json:"transient"`
	Message     string   `json:"message,omitempty"`
	Remediation []string `json:"remediation,omitempty"`
	// RetryAfter is the RFC 3339 UTC time an external authority named for the
	// next attempt. A retry before it cannot succeed.
	RetryAfter string `json:"retryAfter,omitempty"`
}

// HealthOutcome is one health target's observed state.
type HealthOutcome struct {
	RequirementID string `json:"requirementId"`
	TargetRef     string `json:"targetRef,omitempty"`
	Status        string `json:"status"`
}

// Unit is one runtime requirement and everything known about its fate.
type Unit struct {
	Ref          string          `json:"ref"`
	Kind         string          `json:"kind"`
	Subject      Subject         `json:"subject"`
	Criticality  Criticality     `json:"criticality"`
	Outcome      Outcome         `json:"outcome"`
	Failure      *Failure        `json:"failure,omitempty"`
	Health       []HealthOutcome `json:"health,omitempty"`
	StepID       string          `json:"stepId,omitempty"`
	JournalState string          `json:"journalState,omitempty"`
}

// Summary counts units per outcome so a caller can render a headline without
// walking the list.
type Summary struct {
	Applied    int `json:"applied"`
	Degraded   int `json:"degraded"`
	Failed     int `json:"failed"`
	Skipped    int `json:"skipped"`
	Unverified int `json:"unverified"`
	OutOfScope int `json:"outOfScope,omitempty"`
}

// Next tells the caller how to continue after an incomplete Apply.
type Next struct {
	Resumable bool   `json:"resumable"`
	Command   string `json:"command,omitempty"`
}

// Post-apply outcome categories keep mandatory safety gates distinct from
// optional Tier-2 owner setup and personalization work.
const (
	PostApplyCategoryMandatoryGate   = "mandatory_gate"
	PostApplyCategoryOwnerSetup      = "owner_setup"
	PostApplyCategoryPersonalization = "personalization"
)

// GlobalOutcome records a post-apply or bootstrap result that has no single
// workload/unit ID (for example, a global setup start failure). Preserving it
// guarantees global failures never disappear and never yield OverallApplied.
type GlobalOutcome struct {
	Scope          string   `json:"scope"`
	ActionRef      string   `json:"actionRef,omitempty"`
	Category       string   `json:"category,omitempty"`
	Critical       bool     `json:"critical,omitempty"`
	Outcome        Outcome  `json:"outcome"`
	ManualRecovery bool     `json:"manualRecovery,omitempty"`
	Failure        *Failure `json:"failure,omitempty"`
}

// PostApplyOutcome carries one global or per-target post-apply result
// (mandatory gate, Tier-2a owner setup, or Tier-2b personalization) into the
// existing apply ledger.
type PostApplyOutcome struct {
	Scope          string
	WorkloadRef    string
	TargetRef      string
	ActionRef      string
	Category       string
	Critical       bool
	Status         string
	Detail         string
	Isolated       bool
	ManualRecovery bool
	RetryAction    string
}

// Ledger is the per-unit account of one Apply.
type Ledger struct {
	SchemaVersion   string          `json:"schemaVersion"`
	Phase           string          `json:"phase"`
	PlanHash        string          `json:"planHash,omitempty"`
	OperationID     string          `json:"operationId,omitempty"`
	RunID           string          `json:"runId,omitempty"`
	ApplyResultHash string          `json:"applyResultHash,omitempty"`
	ObservedAt      time.Time       `json:"observedAt"`
	Overall         Overall         `json:"overall"`
	Summary         Summary         `json:"summary"`
	GlobalOutcomes  []GlobalOutcome `json:"globalOutcomes,omitempty"`
	Units           []Unit          `json:"units"`
	Next            *Next           `json:"next,omitempty"`
}

// Blocked returns the ledger for an Apply that host admission refused. Nothing
// was mutated, so every declared unit is reported as never attempted.
func Blocked(requirements generationartifact.ApplyRequirements, planHash string, observedAt time.Time) Ledger {
	ledger := Ledger{
		SchemaVersion: SchemaVersion, Phase: "apply", PlanHash: planHash,
		ObservedAt: observedAt, Overall: OverallBlocked,
	}
	for _, requirement := range requirements.RuntimeInstances {
		ledger.Units = append(ledger.Units, Unit{
			Ref: unitRef(requirement.ID), Kind: "runtime",
			Subject: subjectFor(requirement), Criticality: criticalityFor(requirement),
			Outcome: OutcomeSkipped,
		})
	}
	finalize(&ledger)
	return ledger
}

// Applied returns the ledger for an Apply where every declared unit came up.
// It is built from the plan the sealed result verified, so a fully successful
// run reports the same shape as a partial one.
func Applied(requirements generationartifact.ApplyRequirements, planHash string, observedAt time.Time) Ledger {
	ledger := Ledger{
		SchemaVersion: SchemaVersion, Phase: "apply", PlanHash: planHash,
		ObservedAt: observedAt, Overall: OverallApplied,
	}
	healthByRuntime := healthByRuntimeRequirement(requirements)
	for _, requirement := range requirements.RuntimeInstances {
		ledger.Units = append(ledger.Units, Unit{
			Ref: unitRef(requirement.ID), Kind: "runtime",
			Subject: subjectFor(requirement), Criticality: criticalityFor(requirement),
			Outcome: OutcomeApplied, Health: healthByRuntime[requirement.ID],
		})
	}
	finalize(&ledger)
	return ledger
}

// WithExecutionScope marks every unit this host does not execute as
// out_of_scope and recomputes the aggregate over the units it does execute.
// A host-scoped Apply thereby lists the whole plan without claiming, or
// failing on, another host's targets.
func WithExecutionScope(ledger Ledger, inScope func(Subject) bool) Ledger {
	if inScope == nil {
		return ledger
	}
	result := ledger
	result.Units = append([]Unit(nil), ledger.Units...)
	for index := range result.Units {
		unit := &result.Units[index]
		if inScope(unit.Subject) {
			continue
		}
		unit.Outcome, unit.Failure, unit.Health = OutcomeOutOfScope, nil, nil
		unit.StepID, unit.JournalState = "", ""
	}
	result.Summary = Summary{}
	if result.Overall != OverallBlocked {
		result.Overall = ""
	}
	finalize(&result)
	if result.Overall == OverallApplied {
		result.Next = nil
	}
	return result
}

// StepOutcome is one journaled child step, paired with its recorded state.
type StepOutcome struct {
	Step  runtimeapply.Step
	State runtimeapply.StepSnapshot
}

// FromJournal builds the ledger for an Apply that stopped part-way, using the
// durable journal as the account of what each step did. Steps the journal never
// reached are reported skipped rather than failed: they were not attempted, and
// saying otherwise would send an operator after the wrong problem.
func FromJournal(
	requirements generationartifact.ApplyRequirements,
	steps []StepOutcome,
	planHash, operationID, cause string,
	observedAt time.Time,
) Ledger {
	ledger := Ledger{
		SchemaVersion: SchemaVersion, Phase: "apply", PlanHash: planHash,
		OperationID: operationID, ObservedAt: observedAt,
	}
	// Nested dispatch journals one requirement twice: once in the
	// per-channel step that carries every runtime of the channel and once in
	// its own per-owner step. The narrowest step is the requirement's own
	// account; the channel step only aggregates its owners.
	stateByRequirement := map[string]StepOutcome{}
	for _, step := range steps {
		for _, runtime := range step.Step.Runtime {
			if current, exists := stateByRequirement[runtime.RequirementID]; exists && len(current.Step.Runtime) <= len(step.Step.Runtime) {
				continue
			}
			stateByRequirement[runtime.RequirementID] = step
		}
	}
	healthByRuntime := healthByRuntimeRequirement(requirements)

	for _, requirement := range requirements.RuntimeInstances {
		unit := Unit{
			Ref: unitRef(requirement.ID), Kind: "runtime",
			Subject: subjectFor(requirement), Criticality: criticalityFor(requirement),
			Outcome: OutcomeSkipped, Health: healthByRuntime[requirement.ID],
		}
		if step, journaled := stateByRequirement[requirement.ID]; journaled {
			unit.StepID = step.State.StepID
			unit.JournalState = string(step.State.State)
			unit.Outcome = outcomeForStepState(step.State.State)
			if unit.Outcome == OutcomeFailed {
				unit.Failure = failureFor(step.State.FailureCode, cause)
			}
			if unit.Outcome != OutcomeApplied {
				unit.Health = markHealthNotObserved(unit.Health)
			}
		} else {
			unit.Health = markHealthNotObserved(unit.Health)
		}
		ledger.Units = append(ledger.Units, unit)
	}
	finalize(&ledger)
	if ledger.Overall != OverallApplied {
		ledger.Next = &Next{Resumable: operationID != "", Command: "stackkit apply"}
	}
	return ledger
}

// WithDegradedUnits reports the failed units an owner proved degraded
// (applyoutcome.DegradedUnitError) as degraded with their closed, retryable
// class, and recomputes the aggregate. A degraded unit never fails the Apply,
// whatever its criticality: its owner proved that only a prerequisite another
// authority delivers is missing. Every other unit keeps its outcome.
func WithDegradedUnits(ledger Ledger, degraded map[string]applyoutcome.DegradedUnit) Ledger {
	if len(degraded) == 0 {
		return ledger
	}
	result := ledger
	result.Units = append([]Unit(nil), ledger.Units...)
	changed := false
	for index := range result.Units {
		unit := &result.Units[index]
		account, isDegraded := degraded[unit.Subject.RequirementID]
		if !isDegraded || unit.Outcome != OutcomeFailed {
			continue
		}
		code := ""
		if unit.Failure != nil {
			code = unit.Failure.Code
		}
		unit.Outcome = OutcomeDegraded
		unit.Failure = &Failure{
			Class: string(account.Class), Code: code,
			Retryable: applyoutcome.Retryable(account.Class), Message: account.Message,
			Remediation: applyoutcome.Remediation(account.Class),
		}
		changed = true
	}
	if !changed {
		return ledger
	}
	result.Summary = Summary{}
	if result.Overall != OverallBlocked {
		result.Overall = ""
	}
	finalize(&result)
	return result
}

// WithPostApplyOutcomes merges global and per-target post-apply results
// (mandatory safety gates, Tier-2a owner setup, Tier-2b personalization) into
// the existing apply ledger and recomputes Overall and Summary.
//
// Invariants:
//   - A global failure without a workload ID is preserved in GlobalOutcomes and
//     NEVER yields OverallApplied.
//   - A failed service-level mandatory gate isolates only the affected service
//     unit while keeping Core and unrelated workloads Applied.
//   - An optional personalization or owner-setup failure leaves healthy Core
//     units Applied and reports OverallCompletedDegraded (never OverallFailed
//     or false OverallApplied).
//   - Any manual-recovery requirement sets Next.Resumable=false.
func WithPostApplyOutcomes(ledger Ledger, outcomes []PostApplyOutcome) Ledger {
	result := ledger
	result.Units = append([]Unit(nil), ledger.Units...)
	result.GlobalOutcomes = append([]GlobalOutcome(nil), ledger.GlobalOutcomes...)
	changed := false
	manualRecovery := false
	retryCommand := ""

	for _, item := range outcomes {
		mapped, failure, isBlocking := postApplyOutcomeMapping(item)
		if !isBlocking {
			continue
		}
		changed = true
		if item.ManualRecovery || strings.EqualFold(strings.TrimSpace(item.Status), "recovery-required") {
			manualRecovery = true
		}
		if retryCommand == "" && strings.TrimSpace(item.RetryAction) != "" {
			retryCommand = strings.TrimSpace(item.RetryAction)
		}

		workload := strings.TrimSpace(item.WorkloadRef)
		target := strings.TrimSpace(item.TargetRef)
		isGlobal := strings.EqualFold(strings.TrimSpace(item.Scope), "global") || (workload == "" && target == "")
		if isGlobal {
			scope := strings.TrimSpace(item.Scope)
			if scope == "" || strings.EqualFold(scope, "global") {
				scope = "tier2.owner-setup"
				if item.Category == PostApplyCategoryPersonalization {
					scope = "tier2.personalization"
				} else if item.Category == PostApplyCategoryMandatoryGate {
					scope = "tier1.mandatory-gate"
				}
			}
			result.GlobalOutcomes = append(result.GlobalOutcomes, GlobalOutcome{
				Scope:          scope,
				ActionRef:      strings.TrimSpace(item.ActionRef),
				Category:       strings.TrimSpace(item.Category),
				Critical:       item.Critical && item.Category == PostApplyCategoryMandatoryGate,
				Outcome:        mapped,
				ManualRecovery: item.ManualRecovery || strings.EqualFold(strings.TrimSpace(item.Status), "recovery-required"),
				Failure:        failure,
			})
			continue
		}

		if item.Category == PostApplyCategoryPersonalization {
			id := target
			if id == "" {
				id = workload
			}
			upsertPostApplyUnit(&result.Units, Unit{
				Ref:         "personalization:" + id,
				Kind:        "personalization",
				Subject:     Subject{WorkloadRef: workload, RequirementID: id, ModuleRef: target},
				Criticality: CriticalityAddon,
				Outcome:     mapped,
				Failure:     failure,
			})
			continue
		}

		matched := false
		if workload != "" {
			for index := range result.Units {
				unit := &result.Units[index]
				if unit.Subject.WorkloadRef != workload || unit.Outcome != OutcomeApplied {
					continue
				}
				// Service post-apply results never reclassify shared Core units.
				if unit.Criticality.Critical() {
					continue
				}
				unit.Outcome = mapped
				unit.Failure = failure
				matched = true
			}
		}
		if !matched {
			id := workload
			if id == "" {
				id = target
			}
			criticality := CriticalityAddon
			if item.Category == PostApplyCategoryMandatoryGate && item.Critical {
				criticality = CriticalityCore
			} else if item.Category == PostApplyCategoryMandatoryGate {
				criticality = CriticalityWorkload
			}
			upsertPostApplyUnit(&result.Units, Unit{
				Ref:         "post-apply:" + id,
				Kind:        "post-apply",
				Subject:     Subject{WorkloadRef: workload, RequirementID: id, ModuleRef: target},
				Criticality: criticality,
				Outcome:     mapped,
				Failure:     failure,
			})
		}
	}

	for _, global := range result.GlobalOutcomes {
		manualRecovery = manualRecovery || global.ManualRecovery
	}
	for _, unit := range result.Units {
		manualRecovery = manualRecovery || unit.Failure != nil && unit.Failure.Class == "manual_recovery_required"
	}
	if !changed && !manualRecovery && result.Overall != OverallCompletedDegraded {
		return ledger
	}
	result.Summary = Summary{}
	if result.Overall != OverallBlocked {
		result.Overall = ""
	}
	finalize(&result)
	switch {
	case manualRecovery:
		cmd := retryCommand
		if cmd == "" {
			cmd = "inspect manual recovery state before retrying setup"
		}
		result.Next = &Next{Resumable: false, Command: cmd}
	case result.Overall == OverallCompletedDegraded:
		cmd := retryCommand
		if cmd == "" {
			cmd = "stackkit retry-appsetup"
		}
		result.Next = &Next{Resumable: true, Command: cmd}
	case result.Overall == OverallFailed:
		result.Next = &Next{Resumable: false, Command: retryCommand}
	case result.Overall == OverallApplied:
		result.Next = nil
	}
	return result
}

// ReconcilePostApply replaces outcomes for the selected retry scope, keeping
// runtime failures, sibling workloads, and unrelated global phases intact.
func ReconcilePostApply(ledger Ledger, outcomes []PostApplyOutcome, workload string, full bool) Ledger {
	result := ledger
	result.GlobalOutcomes = nil
	for _, global := range ledger.GlobalOutcomes {
		if full && !global.ManualRecovery && (global.Scope == "tier2.owner-setup" || global.Scope == "tier2.personalization" || global.Scope == "tier1.mandatory-gate") {
			continue
		}
		result.GlobalOutcomes = append(result.GlobalOutcomes, global)
	}
	result.Units = nil
	for _, unit := range ledger.Units {
		replace := workload != "" && unit.Subject.WorkloadRef == workload
		if !replace {
			for _, outcome := range outcomes {
				if outcome.WorkloadRef != "" && outcome.WorkloadRef == unit.Subject.WorkloadRef ||
					outcome.TargetRef != "" && unit.Ref == "personalization:"+outcome.TargetRef {
					replace = true
					break
				}
			}
		}
		if replace {
			switch unit.Kind {
			case "personalization", "post-apply":
				continue
			}
			if unit.Failure != nil {
				switch unit.Failure.Class {
				case "bootstrap_degraded", "personalization_degraded", "mandatory_gate_isolated", "mandatory_gate_unverified", "manual_recovery_required":
					unit.Outcome, unit.Failure = OutcomeApplied, nil
				}
			}
		}
		result.Units = append(result.Units, unit)
	}
	result.Summary, result.Next = Summary{}, nil
	finalize(&result)
	return WithPostApplyOutcomes(result, outcomes)
}

func upsertPostApplyUnit(units *[]Unit, candidate Unit) {
	for index := range *units {
		if (*units)[index].Ref == candidate.Ref {
			(*units)[index] = candidate
			return
		}
	}
	*units = append(*units, candidate)
}

func postApplyOutcomeMapping(item PostApplyOutcome) (Outcome, *Failure, bool) {
	status := strings.ToLower(strings.TrimSpace(item.Status))
	detail := strings.TrimSpace(item.Detail)
	switch status {
	case "", "passed", "succeeded", "applied", "already-set-up", "skipped", "skipped-clean-rollout", "skipped-owner-stopped", "setup-pending", "owner-input-required", "cleaned_up":
		if !item.ManualRecovery && !item.Isolated {
			return OutcomeApplied, nil, false
		}
	}

	var remediation []string
	if action := strings.TrimSpace(item.RetryAction); action != "" {
		remediation = []string{action}
	}

	if item.ManualRecovery || status == "recovery-required" {
		if len(remediation) == 0 {
			remediation = []string{"Ambiguous setup effect requires manual inspection and recovery before retrying."}
		}
		return OutcomeUnverified, &Failure{
			Class:       "manual_recovery_required",
			Retryable:   false,
			Transient:   false,
			Message:     detail,
			Remediation: remediation,
		}, true
	}

	if item.Category == PostApplyCategoryMandatoryGate && !item.Isolated && status != "gate-isolated" {
		return OutcomeUnverified, &Failure{
			Class: "mandatory_gate_unverified", Message: detail,
			Remediation: []string{"Check the service safety gate and verify the service is isolated before retrying setup."},
		}, true
	}

	if item.Isolated || status == "gate-isolated" {
		if len(remediation) == 0 {
			remediation = []string{"Resolve the failed mandatory safety gate for the isolated service before exposing or retrying personalization."}
		}
		return OutcomeFailed, &Failure{
			Class:       "mandatory_gate_isolated",
			Retryable:   false,
			Transient:   false,
			Message:     detail,
			Remediation: remediation,
		}, true
	}

	class := "bootstrap_degraded"
	if item.Category == PostApplyCategoryPersonalization || status == "personalization_degraded" || status == "readback_mismatch" || status == "readback_failed" {
		class = "personalization_degraded"
	}
	if len(remediation) == 0 {
		remediation = []string{"Run `stackkit retry-appsetup` after resolving the reported cause."}
	}
	return OutcomeDegraded, &Failure{
		Class:       class,
		Retryable:   true,
		Transient:   false,
		Message:     detail,
		Remediation: remediation,
	}, true
}

func outcomeForStepState(state runtimeapply.StepState) Outcome {
	switch state {
	case runtimeapply.StepSucceeded:
		return OutcomeApplied
	case runtimeapply.StepFailed:
		return OutcomeFailed
	case runtimeapply.StepRunning:
		// The process died while this step was in flight, so what it changed on
		// the host is genuinely unknown.
		return OutcomeUnverified
	default:
		return OutcomeSkipped
	}
}

func failureFor(code runtimeapply.FailureCode, cause string) *Failure {
	classification := applyoutcome.Classify(cause)
	failure := &Failure{
		Class:       string(classification.Class),
		Code:        string(code),
		Retryable:   classification.Retryable,
		Transient:   classification.Transient,
		Message:     cause,
		Remediation: classification.Remediation,
	}
	if !classification.RetryAfter.IsZero() {
		failure.RetryAfter = classification.RetryAfter.UTC().Format(time.RFC3339)
	}
	if classification.Class == applyoutcome.ClassUnknown && code == runtimeapply.FailureCancelled {
		failure.Class = string(applyoutcome.ClassCancelled)
		failure.Retryable = applyoutcome.Retryable(applyoutcome.ClassCancelled)
		failure.Remediation = applyoutcome.Remediation(applyoutcome.ClassCancelled)
	}
	return failure
}

func markHealthNotObserved(health []HealthOutcome) []HealthOutcome {
	for index := range health {
		health[index].Status = "unverified"
	}
	return health
}

func healthByRuntimeRequirement(requirements generationartifact.ApplyRequirements) map[string][]HealthOutcome {
	result := map[string][]HealthOutcome{}
	for _, health := range requirements.HealthRequirements {
		result[health.RuntimeRequirementID] = append(result[health.RuntimeRequirementID], HealthOutcome{
			RequirementID: health.ID, TargetRef: health.TargetRef, Status: "healthy",
		})
	}
	return result
}

func subjectFor(requirement generationartifact.ApplyRuntimeRequirement) Subject {
	subject := Subject{
		RequirementID: requirement.ID, InstanceRef: requirement.InstanceRef,
		RuntimeOwnerRef: requirement.OwnerRef, ModuleRef: requirement.ModuleRef,
		WorkloadRef: requirement.WorkloadRef,
	}
	if len(requirement.SiteRefs) == 1 {
		subject.SiteRef = requirement.SiteRefs[0]
	}
	if len(requirement.NodeRefs) == 1 {
		subject.NodeRef = requirement.NodeRefs[0]
	}
	return subject
}

// criticalityFor reports the declared tier of one requirement. Core runtime
// modules (Cloud core and Basement core) are always CriticalityCore even when
// bound to their core workload ref; any other requirement bound to a workload
// is a workload, and everything else is core until the module catalog declares
// otherwise, because refusing to guess is safer than treating an undeclared
// runtime as optional.
func criticalityFor(requirement generationartifact.ApplyRuntimeRequirement) Criticality {
	switch requirement.ModuleRef {
	case "stackkits-cloud-core-standalone-runtime",
		"stackkits-cloud-core-joined-runtime",
		"stackkits-basement-core-lite-runtime":
		return CriticalityCore
	}
	if requirement.WorkloadRef != "" && requirement.WorkloadRef != "cloud-core" && requirement.WorkloadRef != "basement-core" {
		return CriticalityWorkload
	}
	return CriticalityCore
}

func unitRef(requirementID string) string { return "runtime:" + requirementID }

// finalize counts the units and derives the aggregate. The rule is worst-of
// weighted by criticality: a failing core unit fails the Apply, while a failing
// workload leaves a usable, explicitly incomplete stack.
func finalize(ledger *Ledger) {
	sort.SliceStable(ledger.Units, func(i, j int) bool { return ledger.Units[i].Ref < ledger.Units[j].Ref })
	sort.SliceStable(ledger.GlobalOutcomes, func(i, j int) bool {
		if ledger.GlobalOutcomes[i].Scope != ledger.GlobalOutcomes[j].Scope {
			return ledger.GlobalOutcomes[i].Scope < ledger.GlobalOutcomes[j].Scope
		}
		if ledger.GlobalOutcomes[i].ActionRef != ledger.GlobalOutcomes[j].ActionRef {
			return ledger.GlobalOutcomes[i].ActionRef < ledger.GlobalOutcomes[j].ActionRef
		}
		return ledger.GlobalOutcomes[i].Category < ledger.GlobalOutcomes[j].Category
	})
	criticalFailure := false
	incomplete := false
	for _, unit := range ledger.Units {
		switch unit.Outcome {
		case OutcomeApplied:
			ledger.Summary.Applied++
		case OutcomeDegraded:
			ledger.Summary.Degraded++
			incomplete = true
		case OutcomeFailed:
			ledger.Summary.Failed++
			incomplete = true
			if unit.Criticality.Critical() {
				criticalFailure = true
			}
		case OutcomeSkipped:
			ledger.Summary.Skipped++
			incomplete = true
		case OutcomeUnverified:
			ledger.Summary.Unverified++
			incomplete = true
		case OutcomeOutOfScope:
			ledger.Summary.OutOfScope++
		}
	}
	for _, global := range ledger.GlobalOutcomes {
		switch global.Outcome {
		case OutcomeApplied, OutcomeOutOfScope:
		case OutcomeFailed:
			incomplete = true
			if global.Critical {
				criticalFailure = true
			}
		default:
			incomplete = true
		}
	}
	if ledger.Overall == OverallBlocked {
		return
	}
	switch {
	case criticalFailure:
		ledger.Overall = OverallFailed
	case incomplete:
		ledger.Overall = OverallCompletedDegraded
	default:
		ledger.Overall = OverallApplied
	}
}
