package commands

import (
	"fmt"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
)

func withBootstrapExecutionLock(workspace string, run func() error) error {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer tx.Close()
	lock, err := tx.TryAcquireOutputLock(".stackkit/lifecycle/bootstrap-execution")
	if err != nil {
		return fmt.Errorf("acquire post-apply setup lock: %w", err)
	}
	defer lock.Release()
	return run()
}

func ledgerMatchesAppliedAuthority(ledger applyledger.Ledger, authority nativeV2AppliedAuthority) bool {
	return ledger.PlanHash == authority.Plan.Binding().PlanHash &&
		(ledger.ApplyResultHash == authority.Lineage.ApplyResultHash && ledger.ApplyResultHash != "" ||
			ledger.ApplyResultHash == "" && !authority.AppliedAt.IsZero() && ledger.ObservedAt.Equal(authority.AppliedAt))
}

func bootstrapRecordMatches(record applicationlifecycle.BootstrapRecord, ledger applyledger.Ledger) bool {
	return record.PlanHash != "" && record.RunID != "" && record.PlanHash == ledger.PlanHash && record.RunID == ledger.RunID
}

func publishBootstrapOutcomes(workspace string, expected applyledger.Ledger, authority *nativeV2AppliedAuthority, levels *stackspecintent.AppliedBootstrapLevels, outcomes []automaticOwnerSetupOutcome, retry bool, workload string) (applyledger.Ledger, *lifecycleTiersReport, []automaticOwnerSetupOutcome, error) {
	store := applicationlifecycle.Store{Workspace: workspace}
	var report *lifecycleTiersReport
	var merged []automaticOwnerSetupOutcome
	ledger, err := updateApplyLedger(workspace, expected, func(current applyledger.Ledger) (applyledger.Ledger, error) {
		merged = outcomes
		if retry {
			previous, found, err := store.LoadBootstrapRecord()
			if err != nil {
				updated := applyPostApplyOutcomesToLedger(current, []automaticOwnerSetupOutcome{globalPostApplyFailure("bootstrap-record", err)})
				return updated, err
			}
			recorded := found && bootstrapRecordMatches(previous, current)
			if recorded {
				merged = mergeBootstrapOutcomes(bootstrapRecordOutcomes(previous), outcomes, workload)
			}
			if workload != "" {
				merged = includeUnresolvedGlobalOutcomes(merged, current)
			}
			if workload != "" && (!recorded || current.Overall == applyledger.OverallPendingPostApply) {
				merged = append(merged, automaticOwnerSetupOutcome{
					Scope: "tier2.owner-setup", ActionRef: "bootstrap-pending", Category: applyledger.PostApplyCategoryOwnerSetup,
					Status: automaticSetupBootstrapDegraded, Detail: "Other application setup remains pending. Run stackkit retry-appsetup.",
				})
			}
			if workload != "" && current.Overall == applyledger.OverallPendingPostApply {
				for _, pendingHook := range pendingPostApplyGlobalHookOutcomes() {
					present := false
					for _, existing := range merged {
						if existing.Scope == pendingHook.Scope && existing.ActionRef == pendingHook.ActionRef {
							present = true
							break
						}
					}
					if !present {
						merged = append(merged, pendingHook)
					}
				}
			}
		}
		report = buildLifecycleTiersReportWithAuthority(workspace, merged, levels, authority)
		record := bootstrapRecordFromOutcomes(current, report, merged)
		if _, err := store.SaveBootstrapRecord(record); err != nil {
			failure := globalPostApplyFailure("bootstrap-record", err)
			merged = append(append([]automaticOwnerSetupOutcome(nil), merged...), failure)
			report = buildLifecycleTiersReportWithAuthority(workspace, merged, levels, authority)
			return applyPostApplyOutcomesToLedger(current, []automaticOwnerSetupOutcome{failure}), err
		}
		// The bootstrap record includes successful and pending targets. The
		// ledger applies the current results to its runtime account and retains
		// degraded phases outside the retry scope.
		updated := clearRecheckedGlobalOutcomes(current, merged, retry && workload == "")
		replacement := merged
		return applyledger.ReconcilePostApply(updated, mapPostApplyOutcomes(replacement), workload, !retry || workload == ""), nil
	})
	return ledger, report, merged, err
}

func clearRecheckedGlobalOutcomes(ledger applyledger.Ledger, outcomes []automaticOwnerSetupOutcome, fullRetry bool) applyledger.Ledger {
	var remaining []applyledger.GlobalOutcome
	for _, global := range ledger.GlobalOutcomes {
		if fullRetry && !global.ManualRecovery && (global.Scope == "post-apply.bootstrap-record" || global.Scope == "post-apply.upgrade-owner-setup") {
			continue
		}
		rechecked := false
		for _, outcome := range outcomes {
			if global.Scope == outcome.Scope && global.ActionRef == outcome.ActionRef && global.Category == outcome.Category {
				rechecked = true
				break
			}
		}
		if !rechecked {
			remaining = append(remaining, global)
		}
	}
	ledger.GlobalOutcomes = remaining
	return ledger
}

// mergeBootstrapOutcomes preserves the state of phases and targets outside the
// retry. An unrestricted pass resolves the owner-setup start failure and
// rechecks global personalization, while other post-apply hooks own their rows.
func mergeBootstrapOutcomes(previous, updated []automaticOwnerSetupOutcome, workload string) []automaticOwnerSetupOutcome {
	rechecked := make(map[string]bool)
	for _, outcome := range updated {
		if outcome.WorkloadRef != "" {
			rechecked[outcome.WorkloadRef] = true
		}
	}
	var merged []automaticOwnerSetupOutcome
	for _, outcome := range previous {
		if rechecked[outcome.WorkloadRef] {
			continue
		}
		replaced := false
		for _, replacement := range updated {
			if outcome.Scope == replacement.Scope && outcome.ActionRef == replacement.ActionRef &&
				outcome.Category == replacement.Category && outcome.WorkloadRef == replacement.WorkloadRef && outcome.TargetRef == replacement.TargetRef {
				replaced = true
				break
			}
		}
		if replaced {
			continue
		}
		if workload == "" && (outcome.Scope == "tier2.owner-setup" || outcome.Scope == "tier2.personalization" ||
			outcome.Scope == "post-apply.bootstrap-record" || outcome.Scope == "post-apply.upgrade-owner-setup" ||
			outcome.Category == applyledger.PostApplyCategoryPersonalization && outcome.WorkloadRef == "") && !outcome.ManualRecovery {
			continue
		}
		merged = append(merged, outcome)
	}
	return append(merged, updated...)
}

func bootstrapRecordFromOutcomes(ledger applyledger.Ledger, report *lifecycleTiersReport, outcomes []automaticOwnerSetupOutcome) applicationlifecycle.BootstrapRecord {
	record := applicationlifecycle.BootstrapRecord{
		RunID: ledger.RunID, PlanHash: ledger.PlanHash, BootstrapLevel: report.BootstrapLevel,
		BootstrapLevelSource: report.BootstrapLevelSource, Tier1Status: report.Tier1.Status,
		Tier2Status: report.Tier2.Status, UpdatedAt: time.Now().UTC(),
	}
	for _, global := range report.Tier2.Global {
		record.Global = append(record.Global, applicationlifecycle.BootstrapGlobalResult{
			Scope: global.Scope, ActionRef: global.ActionRef, Category: global.Category,
			Status: global.Status, ManualRecovery: global.ManualRecovery,
			Detail: global.Detail, RetryAction: global.RetryAction,
		})
	}
	for _, outcome := range outcomes {
		if outcome.WorkloadRef == "" && outcome.TargetRef == "" {
			continue
		}
		exposure := ""
		if outcome.WorkloadRef != "" {
			exposure = "access-gate"
		}
		if outcome.Isolated {
			exposure = "isolated"
		}
		record.Targets = append(record.Targets, applicationlifecycle.BootstrapTargetResult{
			WorkloadRef: outcome.WorkloadRef, TargetRef: outcome.TargetRef, ActionRef: outcome.ActionRef,
			Category: outcome.Category, BootstrapLevel: outcome.BootstrapLevel,
			Status: outcome.Status, Exposure: exposure, Isolated: outcome.Isolated,
			ManualRecovery: outcome.ManualRecovery, Detail: outcome.Detail, Settings: outcome.Settings,
		})
	}
	return record
}

func bootstrapRecordOutcomes(record applicationlifecycle.BootstrapRecord) []automaticOwnerSetupOutcome {
	outcomes := make([]automaticOwnerSetupOutcome, 0, len(record.Global)+len(record.Targets))
	for _, global := range record.Global {
		outcomes = append(outcomes, automaticOwnerSetupOutcome{
			Scope: global.Scope, ActionRef: global.ActionRef, Category: global.Category,
			Status: global.Status, Detail: global.Detail, ManualRecovery: global.ManualRecovery,
		})
	}
	for _, target := range record.Targets {
		status := target.Status
		switch status {
		case "passed":
			status = automaticSetupSucceeded
		case "setup-pending":
			status = automaticSetupOwnerRequired
		case "skipped":
			status = automaticSetupSkippedCleanRollout
		}
		outcomes = append(outcomes, automaticOwnerSetupOutcome{
			Scope: "target", WorkloadRef: target.WorkloadRef, TargetRef: target.TargetRef, ActionRef: target.ActionRef,
			Category: target.Category, BootstrapLevel: target.BootstrapLevel, Status: status,
			Detail: target.Detail, Isolated: target.Isolated, ManualRecovery: target.ManualRecovery, Settings: target.Settings,
		})
	}
	return outcomes
}

// recordedLifecycleReport is the account of an application setup another release
// ran for the current Apply. A record this release cannot read has none.
func recordedLifecycleReport(workspace string) *lifecycleTiersReport {
	ledger := latestApplyLedger(workspace)
	record, found, err := (applicationlifecycle.Store{Workspace: workspace}).LoadBootstrapRecord()
	if ledger == nil || !found || err != nil || !bootstrapRecordMatches(record, *ledger) {
		return nil
	}
	report := buildLifecycleTiersReportWithAuthority(workspace, bootstrapRecordOutcomes(record), nil, nil)
	report.BootstrapLevel, report.BootstrapLevelSource = record.BootstrapLevel, record.BootstrapLevelSource
	return report.withoutDetails()
}

func bootstrapRetryScope(ledger applyledger.Ledger, record applicationlifecycle.BootstrapRecord, found bool) (bool, map[string]bool) {
	if ledger.Overall == applyledger.OverallPendingPostApply || !found || !bootstrapRecordMatches(record, ledger) {
		return true, nil
	}
	for _, entry := range ledger.GlobalOutcomes {
		if !entry.ManualRecovery && (strings.HasPrefix(entry.Scope, "tier2.") || entry.Scope == "post-apply.bootstrap-record" || entry.Scope == "post-apply.upgrade-owner-setup") {
			return true, nil
		}
	}
	for _, entry := range record.Global {
		if !entry.ManualRecovery && (strings.HasPrefix(entry.Scope, "tier2.") || entry.Scope == "post-apply.upgrade-owner-setup") &&
			entry.Status != "passed" {
			return true, nil
		}
	}
	retry := make(map[string]bool)
	for _, entry := range record.Targets {
		if bootstrapOutcomeDegraded(entry.Status) && !entry.ManualRecovery {
			retry[entry.WorkloadRef] = true
		}
	}
	return (record.Tier2Status == "" || record.Tier2Status == "failed" ||
		record.Tier2Status == automaticSetupBootstrapDegraded && len(record.Targets) == 0 && len(record.Global) == 0), retry
}

func bootstrapOutcomeDegraded(status string) bool {
	switch status {
	case automaticSetupBootstrapDegraded, automaticSetupFailed, automaticSetupGateIsolated,
		automaticSetupGateUnverified, automaticSetupPersonalizationDegraded, automaticSetupRecoveryRequired:
		return true
	}
	return false
}
