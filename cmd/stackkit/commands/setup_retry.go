package commands

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/spf13/cobra"
)

type retryAppSetupOptions struct {
	all        bool
	outputJSON bool
}

type retryAppSetupResult struct {
	SchemaVersion  string                       `json:"schemaVersion"`
	Status         string                       `json:"status"`
	WorkloadFilter string                       `json:"workloadFilter,omitempty"`
	Outcomes       []automaticOwnerSetupOutcome `json:"outcomes"`
	SucceededCount int                          `json:"succeededCount"`
	DegradedCount  int                          `json:"degradedCount"`
}

func newRetryAppSetupCommand() *cobra.Command {
	opts := &retryAppSetupOptions{}
	cmd := &cobra.Command{
		Use:         "retry-appsetup [workload]",
		Short:       "Retry degraded Tier-2 automatic app personalizations",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		Long: `Retry Tier-2 application setup for workloads in bootstrap_degraded or
failed state without re-running Core/OpenTofu apply.

Every retry runs at the bootstrap level the applied ResolvedPlan resolved for
the workload; it never overrides clean. A workspace whose applied plan
predates install.bootstrapLevel fails closed: run ` + "`stackkit migrate --bootstrap-level`" + `,
then generate and apply first.

Without a workload argument, retries every workload currently recorded as
bootstrap_degraded (or failed) for the applied Plan. Pass a workload name to
retry one specific application, or pass --all to run Tier-2 setup for every
pending application up to its applied level. A clean workload is set up by
its owner with ` + "`stackkit setup <workload> --owner-approve`" + ` or by raising its level
in the StackSpec.`,
		Example: `  # Retry every application currently in bootstrap_degraded state
  stackkit retry-appsetup

  # Retry one specific application
  stackkit retry-appsetup photos

  # Run Tier-2 setup for every pending application up to its applied level
  stackkit retry-appsetup --all`,
		RunE: func(cmd *cobra.Command, args []string) error {
			workload := ""
			if len(args) == 1 {
				workload = strings.TrimSpace(args[0])
			}
			return runRetryAppSetup(cmd, workload, *opts)
		},
	}
	cmd.Flags().BoolVar(&opts.all, "all", false, "Run Tier-2 setup for every workload declaring a setup action, up to its applied bootstrap level (clean workloads stay skipped)")
	cmd.Flags().BoolVar(&opts.outputJSON, "json", false, "Emit machine-readable secret-free retry outcomes as JSON")
	return cmd
}

func init() { rootCmd.AddCommand(newRetryAppSetupCommand()) }

func runRetryAppSetup(cmd *cobra.Command, workload string, opts retryAppSetupOptions) error {
	ctx := commandContext(cmd)
	wd := getWorkDir()
	onlyDegraded := workload == "" && !opts.all
	if isModernCloudMember(wd) {
		if workload != "" {
			return machineAwareCommandError(cmd, errors.New("application owner setup runs on the Home member"))
		}
		ledger, _, err := followConvergedApplyWithAuthority(ctx, wd, nil, nil)
		if err != nil {
			return machineAwareCommandError(cmd, err)
		}
		return writeRetryAppSetupResult(cmd, opts.outputJSON, workload, onlyDegraded, includeUnresolvedGlobalOutcomes(nil, ledger))
	}
	var outcomes []automaticOwnerSetupOutcome
	err := withBootstrapExecutionLock(wd, func() error {
		current, _, err := applyledger.LoadLatest(wd)
		if err != nil {
			return err
		}
		setup, err := newAutomaticOwnerSetup(ctx, wd)
		if err != nil {
			if current != nil && current.Overall == applyledger.OverallPendingPostApply {
				outcomes := append([]automaticOwnerSetupOutcome{globalPostApplyFailure("upgrade-owner-setup", err)}, pendingPostApplyGlobalHookOutcomes()...)
				_, _, _, writeErr := publishBootstrapOutcomes(wd, *current, nil, nil, outcomes, true, workload)
				err = errors.Join(err, writeErr)
			}
			return fmt.Errorf("retry-appsetup could not inspect applied authority: %w", err)
		}
		if err := validateRetryWorkload(setup, workload); err != nil {
			return err
		}
		current, err = currentConvergedLedger(wd, setup.authority)
		if err != nil {
			return err
		}
		store := applicationlifecycle.Store{Workspace: wd}
		record, found, err := store.LoadBootstrapRecord()
		if err != nil {
			return err
		}
		pending, retryTargets := bootstrapRetryScope(*current, record, found)
		setup.recordedRetry = retryTargets
		outcomes = runAutomaticOwnerSetupInstance(ctx, setup, automaticOwnerSetupOptions{
			WorkloadFilter: workload, OnlyDegraded: onlyDegraded && !pending,
		})
		if workload == "" {
			outcomes = append(outcomes, retryConvergedGlobalHooks(ctx, wd, setup.authority, *current, record)...)
		}
		updated, _, merged, err := publishBootstrapOutcomes(wd, *current, &setup.authority, &setup.levels, outcomes, true, workload)
		outcomes = includeUnresolvedGlobalOutcomes(merged, updated)
		if err == nil && workload == "" && current.Overall == applyledger.OverallPendingPostApply &&
			current.Next != nil && current.Next.Resumable && current.Next.Command == retrySetupCommand {
			if cleanupErr := finishRetriedApply(ctx, setup.authority, updated); cleanupErr != nil {
				return fmt.Errorf("application setup completed, but its runtime checkpoint could not be retired: %w", cleanupErr)
			}
		}
		return err
	})
	if err != nil {
		return machineAwareCommandError(cmd, err)
	}
	return writeRetryAppSetupResult(cmd, opts.outputJSON, workload, onlyDegraded, outcomes)
}

func writeRetryAppSetupResult(cmd *cobra.Command, outputJSON bool, workload string, onlyDegraded bool, outcomes []automaticOwnerSetupOutcome) error {
	result := retryAppSetupResult{
		SchemaVersion:  "stackkit.retry-appsetup/v1",
		WorkloadFilter: workload,
		Outcomes:       outcomes,
	}
	if result.Outcomes == nil {
		result.Outcomes = []automaticOwnerSetupOutcome{}
	}
	for _, outcome := range outcomes {
		switch {
		case outcome.Status == automaticSetupSucceeded || outcome.Status == automaticSetupAlreadyDone:
			result.SucceededCount++
		case outcome.ManualRecovery || outcome.Isolated || bootstrapOutcomeDegraded(outcome.Status):
			result.DegradedCount++
		}
	}

	result.Status = "passed"
	if result.DegradedCount > 0 {
		result.Status = automaticSetupBootstrapDegraded
		for _, outcome := range outcomes {
			if outcome.ManualRecovery || outcome.Status == automaticSetupRecoveryRequired {
				result.Status = automaticSetupRecoveryRequired
				break
			}
		}
	}

	cause := degradedAppSetup(outcomes, result.DegradedCount)
	if outputJSON {
		return errors.Join(cause, writeCommandResultStatus(cmd, cmd.CommandPath(), commandStatus(cause), result))
	}
	if len(outcomes) == 0 {
		if onlyDegraded {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "No applications are currently in bootstrap_degraded state.")
		} else {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "No applications declare a Tier-2 automatic setup action.")
		}
	} else {
		for _, outcome := range outcomes {
			label := strings.TrimSpace(outcome.WorkloadRef)
			if label == "" {
				label = strings.TrimSpace(outcome.TargetRef)
			}
			if label == "" {
				label = "global"
			}
			if outcome.WorkloadRef != "" && outcome.Category == applyledger.PostApplyCategoryPersonalization {
				label += " for this household"
			}
			if outcome.Detail != "" {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s (%s)\n", label, outcome.Status, outcome.Detail)
			} else {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", label, outcome.Status)
			}
		}
	}

	return cause
}

// degradedAppSetup is the failure of a retry that left something undone.
func degradedAppSetup(outcomes []automaticOwnerSetupOutcome, degraded int) error {
	if degraded == 0 {
		return nil
	}
	if !slices.ContainsFunc(outcomes, func(outcome automaticOwnerSetupOutcome) bool {
		return outcome.Category != applyledger.PostApplyCategoryPersonalization && (outcome.ManualRecovery || outcome.Isolated || bootstrapOutcomeDegraded(outcome.Status))
	}) {
		return fmt.Errorf("%d application(s) could not be set up for this household; they keep working as they are", degraded)
	}
	return fmt.Errorf("%d application Tier-2 setup(s) remain in %s state; apps stay private behind Access Gate until resolved", degraded, automaticSetupBootstrapDegraded)
}

func validateRetryWorkload(setup *automaticOwnerSetup, workload string) error {
	if workload == "" {
		return nil
	}
	for _, contract := range setup.contracts {
		if contract.WorkloadRef != workload {
			continue
		}
		action, _, found := setup.action(contract)
		if !found {
			break
		}
		if level := setup.levels.ForWorkload(workload); !automaticSetupRuns(level.Level, action) {
			return fmt.Errorf("workload %q is applied at bootstrap level %s (%s); retry-appsetup never overrides it. Run `stackkit setup %s --owner-approve`, or raise its bootstrapLevel in the StackSpec and generate and apply", workload, level.Level, level.Source, workload)
		}
		return nil
	}
	return fmt.Errorf("workload %q has no declared executable Tier-2 app setup action in the current Plan", workload)
}

func includeUnresolvedGlobalOutcomes(outcomes []automaticOwnerSetupOutcome, ledger applyledger.Ledger) []automaticOwnerSetupOutcome {
	for _, global := range ledger.GlobalOutcomes {
		if global.Outcome == applyledger.OutcomeApplied {
			continue
		}
		outcome := automaticOwnerSetupOutcome{
			Scope: global.Scope, ActionRef: global.ActionRef, Category: global.Category,
			Status: automaticSetupBootstrapDegraded, ManualRecovery: global.ManualRecovery,
		}
		if outcome.ManualRecovery {
			outcome.Status = automaticSetupRecoveryRequired
		}
		if global.Failure != nil {
			outcome.Detail = global.Failure.Message
		}
		present := false
		for _, existing := range outcomes {
			if existing.Scope == outcome.Scope && existing.ActionRef == outcome.ActionRef && existing.Category == outcome.Category {
				present = true
				break
			}
		}
		if !present {
			outcomes = append(outcomes, outcome)
		}
	}
	return outcomes
}

type convergedGlobalHook struct {
	phase string
	run   func() error
}

func retryConvergedGlobalHooks(ctx context.Context, workspace string, authority nativeV2AppliedAuthority, ledger applyledger.Ledger, record applicationlifecycle.BootstrapRecord) []automaticOwnerSetupOutcome {
	return retryConvergedGlobalHooksWithRunners(ledger, record, []convergedGlobalHook{
		{phase: "own-applications", run: func() error { return bringBackOwnApplications(ctx, workspace, authority) }},
		{phase: "backup-baseline", run: func() error { return runAutomaticBackupBaselineWithAuthority(ctx, workspace, &authority) }},
		{phase: "connector", run: func() error { return convergeConnector(ctx) }},
		{phase: "network-watch", run: func() error { return runAutomaticNetworkWatch(ctx, workspace) }},
	})
}

func retryConvergedGlobalHooksWithRunners(ledger applyledger.Ledger, record applicationlifecycle.BootstrapRecord, hooks []convergedGlobalHook) []automaticOwnerSetupOutcome {
	pending := make(map[string]bool)
	completed := make(map[string]bool)
	for _, global := range ledger.GlobalOutcomes {
		if !global.ManualRecovery && global.Outcome != applyledger.OutcomeApplied {
			pending[global.Scope] = true
		}
	}
	if bootstrapRecordMatches(record, ledger) {
		for _, global := range record.Global {
			if global.Status == "passed" {
				completed[global.Scope] = true
			} else if !global.ManualRecovery && bootstrapOutcomeDegraded(global.Status) {
				pending[global.Scope] = true
			}
		}
	}
	unrunAfterEarlyFailure := ledger.Overall == applyledger.OverallPendingPostApply ||
		pending["tier2.owner-setup"] ||
		pending["post-apply.upgrade-owner-setup"] ||
		pending["post-apply.bootstrap-record"]
	var outcomes []automaticOwnerSetupOutcome
	for _, hook := range hooks {
		scope := "post-apply." + hook.phase
		if !pending[scope] && !(unrunAfterEarlyFailure && !completed[scope]) {
			continue
		}
		outcome := globalPostApplySucceeded(hook.phase)
		if err := hook.run(); err != nil {
			outcome = globalPostApplyFailure(hook.phase, err)
		}
		outcomes = append(outcomes, outcome)
	}
	return outcomes
}
