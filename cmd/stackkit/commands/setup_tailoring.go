package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/advancedcatalog"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
)

// Reasons a tailoring did not happen, for an orchestrator.
const (
	tailoringUnavailable   = "tailoring_unavailable"
	tailoringLevelRequired = "tailoring_level_required"
	tailoringBusy          = "tailoring_busy"
	tailoringIncomplete    = "tailoring_incomplete"
)

// tailoringRefusal is a tailoring that did not happen. Its machine form is a
// stable reason in StackKits' own words. What the application or the host said
// is the cause, which only the person at this server reads.
type tailoringRefusal struct {
	reason   string
	message  string
	guidance string
	cause    error
}

func (e *tailoringRefusal) Error() string {
	if e.cause == nil {
		return e.message
	}
	return e.message + ": " + e.cause.Error()
}

func (e *tailoringRefusal) Unwrap() error { return e.cause }

func (e *tailoringRefusal) ActionableError() actionableerror.Contract {
	return actionableerror.New("stackkit_command_failed", e.reason, e.message, []string{e.guidance},
		e.reason == tailoringBusy || e.reason == tailoringIncomplete)
}

func (e *tailoringRefusal) ActionableStatus() string { return "failed" }

// refuseTailoring names why a run of the command ended without its receipt.
func refuseTailoring(workload string, dryRun bool, cause error) error {
	var known *tailoringRefusal
	if errors.As(cause, &known) {
		return known
	}
	if errors.Is(cause, confinedfs.ErrOutputLockBusy) {
		return &tailoringRefusal{reason: tailoringBusy, message: workload + " was not read, because a backup or another change runs on this server",
			guidance: "Run the same command again once it is done.", cause: cause}
	}
	message := workload + " was not set up for this household"
	if dryRun {
		message = workload + " could not be read"
	}
	return &tailoringRefusal{reason: tailoringIncomplete, message: message,
		guidance: "Check that the application runs and accepts its owner account, then run the same command again. It repeats nothing that is already set.", cause: cause}
}

// applicationTailoringRun is one tailoring of one applied workload. dryRun reads
// the application and writes nothing, neither there nor on the node.
type applicationTailoringRun struct {
	authority  nativeV2AppliedAuthority
	plan       resolvedplan.ResolvedPlan
	workload   string
	ownerAsked bool
	dryRun     bool
}

type applicationTailoringResult struct {
	engine.PersonalizationOutcome
	arranged bool
}

// tailorApplication executes the tailoring an application module declares, under
// the same locks and admission as its owner setup. A failure is an outcome and
// never fails the apply; the error is returned as well for a caller that waits
// for a busy node.
func tailorApplication(ctx context.Context, run applicationTailoringRun) (applicationTailoringResult, error) {
	result := applicationTailoringResult{PersonalizationOutcome: engine.PersonalizationOutcome{
		AdapterID: engine.PersonalizeApplicationSettings, Status: engine.PersonalizationFailed,
	}}
	workspace := run.authority.WorkspaceRoot
	err := withLifecycleMutation(workspace, "setup", func() error {
		return withArchitectureV2OutputLock(workspace, run.authority.OutputRoot, func(tx *confinedfs.Transaction, _ *confinedfs.OutputLock) error {
			if err := verifyNativeV2AppliedAuthorityUnchanged(ctx, tx, run.authority, nativeV2InspectionOptions{requireApply: true, ownerSetup: true}); err != nil {
				return err
			}
			request, deployment, err := applicationTailoringRequest(run)
			if err != nil {
				return err
			}
			return nativehost.WithApplicationReadOnlyHTTP(ctx, workspace, deployment, func(client *http.Client, baseURL string) error {
				request.Client, request.BaseURL = client, baseURL
				tailoring := appsetup.NewTailoring(request)
				defer func() { _ = tailoring.Close(ctx) }()
				if run.dryRun {
					err := tailoring.Plan(ctx)
					result.Settings, result.arranged = tailoring.Settings(), tailoring.Arranged()
					if err == nil {
						result.Status = engine.PersonalizationSkipped
					}
					return err
				}
				var runner engine.PersonalizationRunner
				outcomes, err := runner.Run(ctx, engine.PersonalizationBootstrapTailored, []engine.PersonalizationTarget{
					{AdapterID: engine.PersonalizeApplicationSettings, Executor: tailoring},
				})
				if err != nil {
					return err
				}
				result.PersonalizationOutcome, result.arranged = outcomes[0], tailoring.Arranged()
				return nil
			})
		})
	})
	if err != nil {
		result.Status, result.Error = engine.PersonalizationFailed, err.Error()
	}
	return result, err
}

func applicationTailoringRequest(run applicationTailoringRun) (appsetup.TailoringRequest, nativehost.SelectedPaaSWorkloadDeployment, error) {
	unavailable := func(cause error, format string) error {
		return &tailoringRefusal{reason: tailoringUnavailable, message: fmt.Sprintf(format, run.workload),
			guidance: "Set the application up by hand in the application itself.", cause: cause}
	}
	deployment, err := nativeAppliedWorkloadDeployment(run.authority, run.workload)
	if err != nil {
		return appsetup.TailoringRequest{}, deployment, unavailable(err, "%s is not an application of the applied plan")
	}
	module, declared, err := engine.EmbeddedAppModuleV3(deployment.ModuleRef)
	if err != nil {
		return appsetup.TailoringRequest{}, deployment, err
	}
	if !declared || module.Lifecycle.Tailoring == nil {
		return appsetup.TailoringRequest{}, deployment, unavailable(nil, "%s has nothing to tailor in this release")
	}
	adapter, err := nativeApplicationSetupAdapter(deployment)
	if err != nil {
		return appsetup.TailoringRequest{}, deployment, err
	}
	action, supported := appsetup.DescribeNativeAction(module.Lifecycle.SetupActionRefs[0], adapter)
	if !supported || action.CredentialsFile == "" {
		return appsetup.TailoringRequest{}, deployment, unavailable(nil, "this server keeps no owner account for %s; its setup action does not run here")
	}
	document := map[string]any{}
	if err := readNativeSetupCredentialJSON(run.authority.WorkspaceRoot, action.CredentialsFile, &document); err != nil {
		return appsetup.TailoringRequest{}, deployment, fmt.Errorf("read the owner account of %s from %s: %w", run.workload, action.CredentialsFile, err)
	}
	account := map[string]string{}
	for _, field := range []string{"username", "email", "password"} {
		account[field], _ = document[field].(string)
	}
	facts, err := applicationTailoringFacts(run.plan)
	return appsetup.TailoringRequest{
		Declaration: *module.Lifecycle.Tailoring, Facts: facts, Account: account, AccountFile: action.CredentialsFile, OwnerAsked: run.ownerAsked,
		Records: appsetup.TailoringRecordFile{Workspace: run.authority.WorkspaceRoot, Workload: run.workload},
	}, deployment, err
}

// applicationTailoringFacts reads the household facts of the applied plan. A
// homelab without a display name is called what its owner named the stack.
func applicationTailoringFacts(plan resolvedplan.ResolvedPlan) (appsetup.TailoringFacts, error) {
	var facts appsetup.TailoringFacts
	brand, err := resolvedplan.ParseBrandProjection(plan)
	if err != nil {
		return facts, err
	}
	facts.HomeName, _ = plan["stackId"].(string)
	if brand != nil {
		facts.HomeName, facts.Identity = brand.DisplayName, brand
	}
	system, _ := plan["system"].(map[string]any)
	host, _ := system["host"].(map[string]any)
	facts.Locale, _ = host["locale"].(string)
	facts.TimeZone, _ = host["timezone"].(string)
	return facts, nil
}

const applicationTailoringArranged = "this application was already set up by hand, so nothing was changed; `stackkit setup tailor %s --owner-approve` fills in what still has its default"

func applicationTailoringOutcome(workload string, level stackspecintent.BootstrapLevel, result applicationTailoringResult, ownerAsked bool) automaticOwnerSetupOutcome {
	outcome := outcomesFromPersonalization(level, []engine.PersonalizationOutcome{result.PersonalizationOutcome})[0]
	outcome.WorkloadRef = workload
	if outcome.Status == automaticSetupSucceeded && result.arranged && !ownerAsked {
		outcome.Detail = fmt.Sprintf(applicationTailoringArranged, workload)
	}
	return outcome
}

// describeTailoring names the settings in one state, for a person.
func describeTailoring(settings []engine.PersonalizedSetting, state string) string {
	var titles []string
	for _, setting := range settings {
		if setting.State == state && !slices.Contains(titles, setting.Title) {
			titles = append(titles, setting.Title)
		}
	}
	return strings.Join(titles, ", ")
}

type setupTailoringResult struct {
	SchemaVersion  string `json:"schemaVersion"`
	WorkloadRef    string `json:"workloadRef"`
	BootstrapLevel string `json:"bootstrapLevel"`
	DryRun         bool   `json:"dryRun"`
	// Arranged says that a person set the application up before StackKits
	// first looked, so only this command changes it, never an apply.
	Arranged bool                         `json:"arranged"`
	Settings []engine.PersonalizedSetting `json:"settings"`
}

func newSetupTailorCommand() *cobra.Command {
	var dryRun, ownerApproved, outputJSON bool
	command := &cobra.Command{
		Use: "tailor <workload>", Short: "Set an applied application up for this household",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		Long: `Set what an application needs to fit this household, from what the applied
plan already says: the name of the homelab, its colour, logo and background, its
language and country, and the folders that exist. Every apply does this by itself for an application at the
bootstrap level tailored; run it here to see it first, or to fill in an
application somebody already set up by hand.

Only a setting that still has the application's own default, or the value set
here before, is changed. What a person changed in the application stays, and a
library they removed is not added again. The result names the settings and what
became of them, never their values.`,
		Example: `  # Show what would be set in Media; changes nothing
  stackkit setup tailor media --dry-run

  # Set it
  stackkit setup tailor media --owner-approve`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if dryRun == ownerApproved {
				return errors.New("choose --dry-run to see what would be set, or --owner-approve to set it")
			}
			return machineAwareCommandError(cmd, runSetupTailor(cmd, strings.TrimSpace(args[0]), dryRun, outputJSON))
		},
	}
	command.Flags().BoolVar(&dryRun, "dry-run", false, "Show what would be set and change nothing")
	command.Flags().BoolVar(&ownerApproved, "owner-approve", false, "Approve setting it in the application")
	command.Flags().BoolVar(&outputJSON, "json", false, "Emit the receipt as JSON; it names settings, never values")
	return command
}

func runSetupTailor(cmd *cobra.Command, workload string, dryRun, outputJSON bool) error {
	ctx, cancel := context.WithTimeout(commandContext(cmd), automaticOwnerSetupTimeout)
	defer cancel()
	workspace := getWorkDir()
	authority, err := inspectNativeV2OwnerSetupAuthority(ctx, workspace, specFile)
	if err != nil {
		return err
	}
	plan, err := resolvedplan.DecodeCanonicalPlan(authority.Plan.Canonical())
	if err != nil {
		return err
	}
	levels, err := stackspecintent.BootstrapLevelsFromResolvedPlan(plan)
	if err != nil {
		return err
	}
	level := levels.ForWorkload(workload).Level
	if !dryRun && level != stackspecintent.BootstrapLevelTailored {
		return &tailoringRefusal{reason: tailoringLevelRequired, message: fmt.Sprintf("%s is applied at bootstrap level %s", workload, level),
			guidance: "Set its bootstrapLevel to tailored in the StackSpec, then generate and apply."}
	}
	run := applicationTailoringRun{authority: authority, plan: plan, workload: workload, ownerAsked: true, dryRun: dryRun}
	var result applicationTailoringResult
	var cause error
	if dryRun {
		result, cause = tailorApplication(ctx, run)
	} else if err := withBootstrapExecutionLock(workspace, func() error {
		result, cause = tailorApplication(ctx, run)
		return recordSetupTailoring(workspace, authority, levels, applicationTailoringOutcome(workload, level, result, true))
	}); errors.Is(err, confinedfs.ErrOutputLockBusy) {
		return refuseTailoring(workload, dryRun, err)
	} else if err != nil {
		return err
	}
	if cause == nil && result.Error != "" {
		cause = errors.New(result.Error)
	}
	if cause != nil {
		return refuseTailoring(workload, dryRun, cause)
	}
	if outputJSON {
		return writeCommandResult(cmd, cmd.CommandPath(), setupTailoringResult{
			SchemaVersion: advancedcatalog.SetupTailoringSchemaVersion, WorkloadRef: workload, BootstrapLevel: string(level),
			DryRun: dryRun, Arranged: result.arranged, Settings: append([]engine.PersonalizedSetting{}, result.Settings...),
		})
	}
	return printSetupTailoring(cmd, workload, level, result)
}

func printSetupTailoring(cmd *cobra.Command, workload string, level stackspecintent.BootstrapLevel, result applicationTailoringResult) error {
	labels := map[string]string{
		engine.PersonalizedSet:      "set",
		engine.PersonalizedPlanned:  "would be set to",
		engine.PersonalizedCurrent:  "already fits",
		engine.PersonalizedKept:     "stays as somebody chose it",
		engine.PersonalizedNoSource: "nothing known to set it from",
	}
	for _, setting := range result.Settings {
		label := labels[setting.State]
		if setting.State == engine.PersonalizedPlanned {
			label += " " + setting.Value
		}
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", setting.Title, label); err != nil {
			return err
		}
	}
	var notes []string
	if result.Status == engine.PersonalizationSkipped {
		notes = append(notes, "Nothing was changed.")
		if result.arranged {
			notes = append(notes, "Somebody already set "+workload+" up by hand: apply leaves it as it is, and only --owner-approve sets the values above.")
		}
		if level != stackspecintent.BootstrapLevelTailored {
			notes = append(notes, fmt.Sprintf("%s is applied at bootstrap level %s; this happens at the level tailored.", workload, level))
		}
	}
	if len(notes) == 0 {
		return nil
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), strings.Join(notes, " "))
	return err
}

// recordSetupTailoring replaces the recorded result of this one step, so that
// status shows the newest receipt next to the unchanged owner setup.
func recordSetupTailoring(workspace string, authority nativeV2AppliedAuthority, levels stackspecintent.AppliedBootstrapLevels, outcome automaticOwnerSetupOutcome) error {
	current, err := currentConvergedLedger(workspace, authority)
	if err != nil {
		return err
	}
	record, found, err := (applicationlifecycle.Store{Workspace: workspace}).LoadBootstrapRecord()
	if err != nil {
		return err
	}
	outcomes := []automaticOwnerSetupOutcome{outcome}
	if found && bootstrapRecordMatches(record, *current) {
		for _, previous := range bootstrapRecordOutcomes(record) {
			if previous.WorkloadRef == outcome.WorkloadRef && previous.TargetRef != outcome.TargetRef {
				outcomes = append(outcomes, previous)
			}
		}
	}
	_, _, _, err = publishBootstrapOutcomes(workspace, *current, &authority, &levels, outcomes, true, outcome.WorkloadRef)
	return err
}

// tailorAfterOwnerSetup sets up for the household what this pass found ready:
// applications at the tailored level whose owner setup is complete.
func (s *automaticOwnerSetup) tailorAfterOwnerSetup(ctx context.Context, outcomes []automaticOwnerSetupOutcome, nodes map[string]resolvedplan.SetupWorkload) []automaticOwnerSetupOutcome {
	if s.tailor == nil {
		return nil
	}
	var tailored []automaticOwnerSetupOutcome
	for _, outcome := range outcomes {
		ready := outcome.Category == applyledger.PostApplyCategoryOwnerSetup &&
			(outcome.Status == automaticSetupSucceeded || outcome.Status == automaticSetupAlreadyDone)
		level := s.levels.ForWorkload(outcome.WorkloadRef).Level
		if !ready || level != stackspecintent.BootstrapLevelTailored ||
			!slices.Contains(nodes[outcome.WorkloadRef].PersonalizationRefs, engine.PersonalizeApplicationSettings) {
			continue
		}
		tailored = append(tailored, applicationTailoringOutcome(outcome.WorkloadRef, level, s.tailor(ctx, outcome.WorkloadRef), false))
	}
	return tailored
}
