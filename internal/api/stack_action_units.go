package api

import (
	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/kombifyio/stackkits/internal/stackaction"
)

// stackActionUnitOutcomes projects the per-unit account onto the StackAction
// wire contract.
//
// The response used to carry one aggregate status, so a rollout that installed
// nine of ten workloads and a rollout that installed all ten were indis-
// tinguishable to every caller downstream. Projecting the ledger is what lets a
// dashboard say which unit is missing and what to do about it, instead of
// showing a checkmark that means nothing.
func stackActionUnitOutcomes(ledger *applyledger.Ledger) ([]stackaction.UnitOutcome, stackaction.OverallOutcome) {
	if ledger == nil {
		return nil, ""
	}
	units := make([]stackaction.UnitOutcome, 0, len(ledger.Units)+len(ledger.GlobalOutcomes))
	for _, unit := range ledger.Units {
		projected := stackaction.UnitOutcome{
			Ref: unit.Ref, Kind: unit.Kind,
			Outcome:     stackActionUnitOutcomeStatus(unit.Outcome),
			Criticality: stackActionUnitCriticality(unit.Criticality),
			WorkloadRef: unit.Subject.WorkloadRef, RequirementID: unit.Subject.RequirementID,
			InstanceRef: unit.Subject.InstanceRef, RuntimeOwnerRef: unit.Subject.RuntimeOwnerRef,
			ModuleRef: unit.Subject.ModuleRef, SiteRef: unit.Subject.SiteRef, NodeRef: unit.Subject.NodeRef,
		}
		copyStackActionFailure(&projected, unit.Failure)
		units = append(units, projected)
	}
	for _, global := range ledger.GlobalOutcomes {
		projected := stackaction.UnitOutcome{
			Ref: "global:" + global.Scope, Kind: "global",
			Outcome: stackActionUnitOutcomeStatus(global.Outcome), Criticality: stackaction.UnitCriticalityAddon,
		}
		if global.ActionRef != "" {
			projected.Ref += ":" + global.ActionRef
		}
		if global.Critical {
			projected.Criticality = stackaction.UnitCriticalityCore
		}
		copyStackActionFailure(&projected, global.Failure)
		if global.ManualRecovery {
			projected.Retryable = false
		}
		units = append(units, projected)
	}
	return units, stackActionOverallOutcome(ledger.Overall)
}

func copyStackActionFailure(unit *stackaction.UnitOutcome, failure *applyledger.Failure) {
	if failure == nil {
		return
	}
	unit.FailureClass = failure.Class
	unit.FailureCode = failure.Code
	unit.Retryable = failure.Retryable
	unit.Transient = failure.Transient
	unit.Message = failure.Message
	unit.Remediation = append([]string(nil), failure.Remediation...)
}

// The three mappings below are exhaustive on purpose. An unmapped value must
// not silently become the empty string, which a reader would render as "no
// problem"; it becomes the closest honest pessimistic value instead.

func stackActionUnitOutcomeStatus(outcome applyledger.Outcome) stackaction.UnitOutcomeStatus {
	switch outcome {
	case applyledger.OutcomeApplied:
		return stackaction.UnitOutcomeApplied
	case applyledger.OutcomeDegraded:
		return stackaction.UnitOutcomeDegraded
	case applyledger.OutcomeSkipped:
		return stackaction.UnitOutcomeSkipped
	case applyledger.OutcomeUnverified:
		return stackaction.UnitOutcomeUnverified
	default:
		return stackaction.UnitOutcomeFailed
	}
}

func stackActionUnitCriticality(criticality applyledger.Criticality) stackaction.UnitCriticality {
	switch criticality {
	case applyledger.CriticalityPlatform:
		return stackaction.UnitCriticalityPlatform
	case applyledger.CriticalityWorkload:
		return stackaction.UnitCriticalityWorkload
	case applyledger.CriticalityAddon:
		return stackaction.UnitCriticalityAddon
	default:
		return stackaction.UnitCriticalityCore
	}
}

func stackActionOverallOutcome(overall applyledger.Overall) stackaction.OverallOutcome {
	switch overall {
	case applyledger.OverallApplied:
		return stackaction.OverallOutcomeApplied
	case applyledger.OverallPendingPostApply, applyledger.OverallCompletedDegraded:
		// Runtime converged while post-apply work is outstanding; the closed
		// StackAction wire enum represents converged-but-incomplete runs as
		// completed_degraded rather than failed.
		return stackaction.OverallOutcomeCompletedDegraded
	case applyledger.OverallBlocked:
		return stackaction.OverallOutcomeBlocked
	default:
		return stackaction.OverallOutcomeFailed
	}
}
