package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/advancedcapability"
	"github.com/kombifyio/stackkits/internal/advanceddrift"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/ownapplication"
	"github.com/kombifyio/stackkits/internal/ownernotify"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
	"github.com/spf13/cobra"
)

const (
	driftReportSchemaVersion     = "stackkit.drift-report/v1"
	operationDenialSchemaVersion = "stackkit.operation-denial/v1"
)

var (
	driftDetectJSON            bool
	driftReconcileMode         string
	driftReconcileJSON         bool
	driftReconcileOwnerApprove bool
	driftAdvancedCapability    string
	driftAdvancedCandidate     string
	driftAdvancedChangeSet     string
	driftAdvancedChangeSetSHA  string
	observeArchitectureV2Drift = observeCurrentArchitectureV2Drift
)

type driftReport struct {
	SchemaVersion    string         `json:"schemaVersion"`
	Mode             string         `json:"mode"`
	GenerationTarget string         `json:"generationTarget"`
	HasDrift         bool           `json:"hasDrift"`
	PlanHash         string         `json:"planHash"`
	OwnerRef         string         `json:"ownerRef"`
	OwnerBindingHash string         `json:"ownerBindingHash"`
	Runtime          driftRuntime   `json:"runtime"`
	Subjects         []driftSubject `json:"subjects"`
	// OwnApplications are no part of the applied plan, and no reconcile repairs
	// them: HasDrift, Status and the drift of a reconcile leave them out.
	OwnApplications []ownapplication.Drift `json:"ownApplications,omitempty"`
	// The per-stack section exists only under the terramate generation
	// target; the fields above stay the native drift result unchanged.
	StackID    string                `json:"stackId,omitempty"`
	DetectedAt string                `json:"detectedAt,omitempty"`
	Status     string                `json:"status,omitempty"`
	Stacks     []advanceddrift.Stack `json:"stacks,omitempty"`
}

type driftRuntime struct {
	ProjectRef   string `json:"projectRef"`
	Status       string `json:"status"`
	ServiceCount int    `json:"serviceCount"`
	ProbeCount   int    `json:"probeCount"`
}

type driftSubject struct {
	Subject string `json:"subject"`
	Status  string `json:"status"`
	Code    string `json:"code,omitempty"`
}

type architectureV2DriftObservation struct {
	Verification architectureV2VerifyReport
	Differences  []architectureV2DriftDifference
	Plan         generationartifact.VerifiedPlan
	// GenerationTarget is the target the verified plan resolved from the
	// StackSpec; the report names the executor it observed.
	GenerationTarget string
}

type architectureV2DriftDifference struct {
	Subject    string
	Code       string
	ProjectRef string
}

type architectureV2DriftCarrier interface {
	error
	DriftSubject() string
	DriftCode() string
	DriftProjectRef() string
}

type architectureV2DriftDetectedError struct {
	Verification architectureV2VerifyReport
	Differences  []architectureV2DriftDifference
}

func (err *architectureV2DriftDetectedError) Error() string {
	return "verified Architecture v2 state differs from the desired state"
}

type driftOperationDenial struct {
	SchemaVersion string `json:"schemaVersion"`
	Operation     string `json:"operation"`
	Mode          string `json:"mode"`
	ReasonCode    string `json:"reasonCode"`
	Message       string `json:"message"`
}

type driftReconcileDeniedError struct {
	denial driftOperationDenial
}

func (err *driftReconcileDeniedError) Error() string {
	return err.denial.Message
}

type standardDriftReconcileResult struct {
	SchemaVersion string                    `json:"schemaVersion"`
	Mode          string                    `json:"mode"`
	Operation     string                    `json:"operation"`
	Changed       bool                      `json:"changed"`
	Before        driftReport               `json:"before"`
	Checkpoint    *publicUpgradeCheckpoint  `json:"checkpoint,omitempty"`
	Transaction   *publicUpgradeTransaction `json:"transaction,omitempty"`
	// Lifecycle is the account of the application setup after the reconcile.
	Lifecycle *lifecycleTiersReport `json:"lifecycle,omitempty"`
}

var driftCmd = &cobra.Command{
	Use:   "drift",
	Short: "Observe and reconcile local StackKit drift",
	Annotations: map[string]string{
		noDeployObservabilityAnnotation: "true",
	},
}

var driftDetectCmd = &cobra.Command{
	Use:   "detect",
	Short: "Read the authoritative local state and report drift",
	Long: `Read and verify the canonical ResolvedPlan, generated artifacts,
owner-signed Apply evidence, local Owner binding, and live Basement Compose
runtime without refreshing runtime state. Under the terramate generation
target it also runs a read-only detailed-exitcode OpenTofu plan through
Terramate in every stack of the local host project and adds one stacks entry
per stack; it never applies. It also compares every own application of this
node with its signed record and names each one that differs. The
content-addressed report is retained as local Owner evidence for every selected
Application Kit.`,
	Example: `  # Compare the live deployment with the applied plan
  stackkit drift detect

  # The same drift report as JSON
  stackkit drift detect --json`,
	Args: cobra.NoArgs,
	RunE: runDriftDetect,
}

var driftReconcileCmd = &cobra.Command{
	Use:   "reconcile",
	Short: "Reconcile drift through the governed local lifecycle",
	Long: `Standard mode requires explicit local Owner approval, verifies the
current local authority, creates a mandatory Kopia and executor-state rollback
checkpoint, then runs generate, apply, and verify through the exclusive
lifecycle journal. A failed target phase automatically restores, reapplies, and
verifies the captured prior executor state. Advanced mode remains fail-closed
until an offline-verified capability is supplied. It runs through an exact
Owner-signed change set, which is empty for runtime drift: it observes the
per-stack drift, forces every drifted Terramate stack to re-converge by
replacing its wrapper up trigger, applies through the governed transaction,
then observes the drift report again, including every Terramate stack plan,
and fails unless the post-reconcile report is clean.`,
	Example: `  # Reconcile drift in standard mode: checkpoint, then generate, apply, and verify
  stackkit drift reconcile --owner-approve

  # The same reconciliation with a JSON result
  stackkit drift reconcile --owner-approve --json`,
	Args: cobra.NoArgs,
	RunE: runDriftReconcile,
}

func init() {
	driftDetectCmd.Flags().BoolVar(&driftDetectJSON, "json", false, "Emit stackkit.command-result/v1 JSON")
	driftReconcileCmd.Flags().StringVar(&driftReconcileMode, "mode", "standard", "Reconcile mode: standard or advanced")
	driftReconcileCmd.Flags().BoolVar(&driftReconcileOwnerApprove, "owner-approve", false, "Record explicit local Owner approval for standard reconciliation")
	driftReconcileCmd.Flags().BoolVar(&driftReconcileJSON, "json", false, "Emit stackkit.command-result/v1 JSON")
	driftReconcileCmd.Flags().StringVar(&driftAdvancedCapability, "capability", "", "Advanced: canonical offline capability file")
	driftReconcileCmd.Flags().StringVar(&driftAdvancedCandidate, "candidate-spec", "", "Advanced: exact Terramate candidate StackSpec")
	driftReconcileCmd.Flags().StringVar(&driftAdvancedChangeSet, "change-set", "", "Advanced: exact Owner-signed change-set ID")
	driftReconcileCmd.Flags().StringVar(&driftAdvancedChangeSetSHA, "expect-sha256", "", "Advanced: exact stored change-set byte digest")
	driftCmd.AddCommand(driftDetectCmd)
	driftCmd.AddCommand(driftReconcileCmd)
	rootCmd.AddCommand(driftCmd)
}

func runDriftDetect(cmd *cobra.Command, _ []string) (retErr error) {
	machineResultWritten := false
	defer func() {
		if retErr != nil && driftDetectJSON && !machineResultWritten {
			retErr = writeMachineCommandFailure(cmd, retErr,
				"Correct the reported Plan, Apply evidence, or runtime condition, then retry `stackkit drift detect --json`.",
				"Run `stackkit verify --json` to check the applied deployment first.",
			)
		}
	}()
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, releaseAdmission, err := admitCurrentDrift(ctx, getWorkDir(), specFile)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, releaseAdmission()) }()
	observation, err := observeArchitectureV2Drift(ctx, getWorkDir(), specFile)
	if err != nil {
		return fmt.Errorf("detect Architecture v2 drift: %w", err)
	}
	report, err := newDriftReport(observation)
	if err != nil {
		return err
	}
	workspace := getWorkDir()
	if len(observation.Plan.Canonical()) != 0 {
		if err := withLifecycleMutation(workspace, "drift-detect", func() error {
			// Per-stack plans read OpenTofu state, so they run under the
			// same exclusive lifecycle lock as every mutation.
			if attachErr := attachAdvancedStackDrift(ctx, workspace, observation, &report); attachErr != nil {
				return attachErr
			}
			if attachErr := attachOwnApplicationDrift(ctx, workspace, &report); attachErr != nil {
				return attachErr
			}
			startedAt := time.Now().UTC()
			scoped, scopeErr := architectureV2LocalPlan(workspace, observation.Plan)
			if scopeErr != nil {
				return scopeErr
			}
			runs, beginErr := beginArchitectureV2HostApplicationLifecycles(
				workspace, observation.Plan, scoped, "drift", "stackkit.drift", startedAt, false,
			)
			if beginErr != nil {
				return beginErr
			}
			ref, digest, persistErr := persistArchitectureV2DriftReport(workspace, report)
			if persistErr != nil {
				return failArchitectureV2ApplicationLifecycles(
					workspace, runs, "drift report evidence could not be persisted",
					time.Now().UTC(), persistErr,
				)
			}
			return succeedArchitectureV2ApplicationLifecycles(
				workspace,
				runs,
				[]applicationlifecycle.Evidence{{
					Kind: "drift-report", Ref: ref, Digest: digest,
				}},
				time.Now().UTC(),
			)
		}); err != nil {
			return err
		}
	} else if err := attachAdvancedStackDrift(ctx, workspace, observation, &report); err != nil {
		return err
	}
	if report.HasDrift || len(report.driftedOwnApplications()) != 0 {
		emitOwnerLifecycleEvent(ctx, workspace, driftDetectedEventInput(report))
	}
	if driftDetectJSON {
		machineResultWritten = true
		return writeCommandResult(cmd, cmd.CommandPath(), report)
	}
	return printDriftReport(cmd.OutOrStdout(), report)
}

// attachOwnApplicationDrift lists the own applications of this node. It runs
// under the lifecycle lock, so no backup or owner stop is read as drift.
func attachOwnApplicationDrift(ctx context.Context, workspace string, report *driftReport) error {
	observed, err := ownapplication.ObserveDrift(ctx, workspace)
	if err != nil {
		return fmt.Errorf("compare own applications with their signed record: %w", err)
	}
	report.OwnApplications = observed
	return nil
}

func (report driftReport) driftedOwnApplications() []ownapplication.Drift {
	var drifted []ownapplication.Drift
	for _, application := range report.OwnApplications {
		if application.Status == ownapplication.DriftDrifted {
			drifted = append(drifted, application)
		}
	}
	return drifted
}

func observeCurrentArchitectureV2Drift(
	ctx context.Context,
	workspaceRoot string,
	specPath string,
) (_ architectureV2DriftObservation, returnErr error) {
	ctx, releaseAdmission, err := admitCurrentDrift(ctx, workspaceRoot, specPath)
	if err != nil {
		return architectureV2DriftObservation{}, err
	}
	defer func() { returnErr = errors.Join(returnErr, releaseAdmission()) }()
	options := architectureV2ExecutionCLIOptions{context: ctx, driftObservation: true}
	var report architectureV2VerifyReport
	var plan generationartifact.VerifiedPlan
	options.verifySink = func(observation architectureV2VerifyReport) error {
		report = observation
		return nil
	}
	options.verifiedPlanSink = func(verified generationartifact.VerifiedPlan) error {
		plan = verified
		return nil
	}
	handled, err := newArchitectureV2ExecutionGate().preflight(
		workspaceRoot,
		specPath,
		architectureV2Verify,
		options,
	)
	if err != nil {
		var detected *architectureV2DriftDetectedError
		if errors.As(err, &detected) {
			if len(plan.Canonical()) == 0 {
				return architectureV2DriftObservation{}, errors.New("drift detection did not retain the verified canonical ResolvedPlan")
			}
			target, err := upgradelifecycle.GenerationTargetForPlan(plan)
			if err != nil {
				return architectureV2DriftObservation{}, err
			}
			return architectureV2DriftObservation{
				Verification: detected.Verification,
				Differences:  append([]architectureV2DriftDifference(nil), detected.Differences...),
				Plan:         plan, GenerationTarget: target,
			}, nil
		}
		return architectureV2DriftObservation{}, err
	}
	if !handled {
		return architectureV2DriftObservation{}, errors.New("drift detection requires a canonical Architecture v2 StackSpec")
	}
	if len(plan.Canonical()) == 0 {
		return architectureV2DriftObservation{}, errors.New("drift detection did not retain the verified canonical ResolvedPlan")
	}
	target, err := upgradelifecycle.GenerationTargetForPlan(plan)
	if err != nil {
		return architectureV2DriftObservation{}, err
	}
	return architectureV2DriftObservation{Verification: report, Plan: plan, GenerationTarget: target}, nil
}

func persistArchitectureV2DriftReport(
	workspace string,
	report driftReport,
) (string, string, error) {
	canonical, err := resolvedplan.CanonicalJSON(report)
	if err != nil {
		return "", "", fmt.Errorf("canonicalize Architecture v2 drift report: %w", err)
	}
	digest := architectureV2ApplicationLifecycleDigest(canonical)
	path := filepath.ToSlash(filepath.Join(
		".stackkit", "evidence", "drift", "reports",
		strings.TrimPrefix(digest, "sha256:")+".json",
	))
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return "", "", fmt.Errorf("open drift evidence workspace: %w", err)
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return "", "", fmt.Errorf("begin drift evidence transaction: %w", err)
	}
	defer func() { _ = transaction.Close() }()
	if err := transaction.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", "", fmt.Errorf("create drift evidence directory: %w", err)
	}
	if err := transaction.WriteFileExclusive(path, canonical, 0o600); err != nil {
		existing, info, readErr := transaction.ReadStable(path)
		if readErr != nil || !info.Mode().IsRegular() || !bytes.Equal(existing, canonical) {
			return "", "", fmt.Errorf("persist content-addressed drift evidence: %w", err)
		}
	}
	absoluteRoot := filepath.Join(root.Name(), ".stackkit", "evidence", "drift")
	if err := backupcustody.ProtectPrivatePath(absoluteRoot, true); err != nil {
		return "", "", fmt.Errorf("protect drift evidence root: %w", err)
	}
	if err := backupcustody.ProtectPrivatePath(
		filepath.Join(root.Name(), filepath.FromSlash(path)), false,
	); err != nil {
		return "", "", fmt.Errorf("protect drift evidence: %w", err)
	}
	return path, digest, nil
}

func newDriftReport(observed architectureV2DriftObservation) (driftReport, error) {
	observation := observed.Verification
	if strings.TrimSpace(observation.PlanHash) == "" ||
		strings.TrimSpace(observation.Apply.ResultHash) == "" ||
		strings.TrimSpace(observation.Apply.EvidenceBundleHash) == "" {
		return driftReport{}, errors.New("drift observation lacks verified Plan or Apply evidence")
	}
	if strings.TrimSpace(observation.Owner.OwnerRef) == "" ||
		strings.TrimSpace(observation.Owner.OwnerBindingDigest) == "" {
		return driftReport{}, errors.New("drift observation lacks the verified local Owner binding")
	}
	if len(observed.Differences) == 0 && (observation.Runtime == nil ||
		observation.Runtime.Status != "ready" ||
		strings.TrimSpace(observation.Runtime.ProjectRef) == "" ||
		observation.Runtime.ServiceCount <= 0 ||
		observation.Runtime.ProbeCount <= 0) {
		return driftReport{}, errors.New("drift observation does not prove a ready local runtime")
	}
	if strings.TrimSpace(observed.GenerationTarget) == "" {
		return driftReport{}, errors.New("drift observation lacks the verified generation target")
	}
	report := driftReport{
		SchemaVersion:    driftReportSchemaVersion,
		Mode:             "standard",
		GenerationTarget: observed.GenerationTarget,
		HasDrift:         len(observed.Differences) > 0,
		PlanHash:         observation.PlanHash,
		OwnerRef:         observation.Owner.OwnerRef,
		OwnerBindingHash: observation.Owner.OwnerBindingDigest,
		Subjects: []driftSubject{
			{Subject: "resolved-plan", Status: "in-sync"},
			{Subject: "generated-artifacts", Status: "in-sync"},
			{Subject: "apply-evidence", Status: "in-sync"},
			{Subject: "owner-binding", Status: "in-sync"},
			{Subject: "runtime-configuration", Status: "in-sync"},
		},
	}
	if observation.Runtime != nil {
		report.Runtime = driftRuntime{
			ProjectRef: observation.Runtime.ProjectRef, Status: observation.Runtime.Status,
			ServiceCount: observation.Runtime.ServiceCount, ProbeCount: observation.Runtime.ProbeCount,
		}
	}
	bySubject := make(map[string]int, len(report.Subjects))
	for index, subject := range report.Subjects {
		bySubject[subject.Subject] = index
	}
	for _, difference := range observed.Differences {
		index, exists := bySubject[difference.Subject]
		if !exists || strings.TrimSpace(difference.Code) == "" {
			return driftReport{}, errors.New("drift observation contains an unknown or untyped difference")
		}
		report.Subjects[index].Status = "drifted"
		report.Subjects[index].Code = difference.Code
		if report.Runtime.ProjectRef == "" && difference.ProjectRef != "" {
			report.Runtime.ProjectRef = difference.ProjectRef
		}
	}
	if report.HasDrift && report.Runtime.Status == "" {
		report.Runtime.Status = "drifted"
	}
	return report, nil
}

func printDriftReport(output io.Writer, report driftReport) error {
	drift := "none"
	switch {
	case report.HasDrift:
		drift = "detected"
	case len(report.driftedOwnApplications()) != 0:
		drift = "detected in own applications"
	}
	_, err := fmt.Fprintf(
		output,
		"Drift: %s\nPlan: %s\nRuntime: %s (%d services, %d probes)\n",
		drift,
		report.PlanHash,
		report.Runtime.ProjectRef,
		report.Runtime.ServiceCount,
		report.Runtime.ProbeCount,
	)
	if err != nil {
		return err
	}
	if len(report.Stacks) != 0 {
		if _, err = fmt.Fprintf(output, "Stacks: %s\n", report.Status); err != nil {
			return err
		}
	}
	for _, stack := range report.Stacks {
		if _, err = fmt.Fprintf(output, "  %s %s (%s): %s\n", stack.StackID, stack.ModuleRef, stack.Role, stack.Status); err != nil {
			return err
		}
	}
	return printOwnApplicationDrift(output, report.OwnApplications)
}

func printOwnApplicationDrift(output io.Writer, applications []ownapplication.Drift) error {
	if len(applications) == 0 {
		return nil
	}
	lines := "Own applications:\n"
	for _, application := range applications {
		lines += "  " + application.Name + ": " + application.Status
		if application.Code != "" {
			lines += " (" + application.Code + "): " + application.Detail
		}
		lines += "\n"
	}
	_, err := io.WriteString(output, lines)
	return err
}

func runDriftReconcile(cmd *cobra.Command, _ []string) error {
	// An interrupted reconcile is settled by its own repetition, once the
	// request itself is admitted.
	if advanced := strings.EqualFold(strings.TrimSpace(driftReconcileMode), "advanced"); advanced && strings.TrimSpace(driftAdvancedCapability) != "" ||
		!advanced && driftReconcileOwnerApprove {
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		ctx, cancelCommand, err := withAdvancedMutationCommandDeadline(ctx, time.Now())
		if err != nil {
			return err
		}
		defer cancelCommand()
		if err := settleInterruptedAdvancedMutation(ctx, getWorkDir()); err != nil {
			return err
		}
	}
	if err := admitLifecycleMutationBeforeObservability(
		getWorkDir(), "drift-reconcile", true,
	); err != nil {
		return err
	}
	mode := strings.ToLower(strings.TrimSpace(driftReconcileMode))
	if mode == "standard" {
		return runStandardDriftReconcile(cmd)
	}
	if mode == "advanced" {
		capabilityPath := strings.TrimSpace(driftAdvancedCapability)
		if capabilityPath == "" {
			denial := driftOperationDenial{
				SchemaVersion: operationDenialSchemaVersion,
				Operation:     "drift-reconcile",
				Mode:          "advanced",
				ReasonCode:    string(advancedcapability.ReasonCapabilityUnavailable),
				Message:       "advanced drift reconciliation requires an offline-verifiable capability",
			}
			if driftReconcileJSON {
				if err := writeCommandResultStatus(cmd, cmd.CommandPath(), "denied", denial); err != nil {
					return err
				}
			} else {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Denied: %s\n", denial.Message)
			}
			return &driftReconcileDeniedError{denial: denial}
		}
		mutation, err := runAdvancedMutation(cmd, advancedMutationRequest{
			CapabilityPath: capabilityPath,
			CandidatePath:  strings.TrimSpace(driftAdvancedCandidate),
			ChangeSetID:    strings.TrimSpace(driftAdvancedChangeSet),
			ChangeSetSHA:   strings.TrimSpace(driftAdvancedChangeSetSHA),
			Operation:      advancedcapability.OperationDriftReconcileAdvanced,
			ObserveDrift:   observeAdvancedReconcileDrift,
		})
		result := advancedDriftReconcileResult{advancedMutationResult: mutation}
		if err == nil {
			// Reconcile re-applies every workload; one without its owner
			// gets it, as after a Standard install, and the local backup
			// follows the re-signed Apply.
			wd := getWorkDir()
			result.Lifecycle, err = followConvergedApply(cmd.Context(), wd)
			// Post-reconcile proof: the same drift report, including the
			// per-stack detailed-exitcode plans, observed after the mutation.
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			report, reportErr := detectCurrentDriftReport(ctx, getWorkDir())
			if reportErr != nil {
				err = errors.Join(err, fmt.Errorf("post-reconcile drift report: %w", reportErr))
			} else {
				result.DriftReport = &report
				if report.Status != "" && report.Status != advanceddrift.StatusClean {
					err = errors.Join(err, fmt.Errorf("advanced drift reconcile did not converge: post-reconcile drift status is %s", report.Status))
				}
			}
		}
		if driftReconcileJSON {
			status := "success"
			var data any = result
			if err != nil {
				status = "failed"
				if reason, ok := advancedcapability.Reason(err); ok {
					status = "denied"
					data = driftOperationDenial{
						SchemaVersion: operationDenialSchemaVersion,
						Operation:     "drift-reconcile",
						Mode:          "advanced",
						ReasonCode:    string(reason),
						Message:       err.Error(),
					}
				}
			}
			if writeErr := writeCommandResultStatus(cmd, cmd.CommandPath(), status, data); writeErr != nil {
				return errors.Join(err, writeErr)
			}
		}
		return err
	}
	denial := driftOperationDenial{
		SchemaVersion: operationDenialSchemaVersion,
		Operation:     "drift-reconcile",
		Mode:          mode,
	}
	denial.ReasonCode = "invalid_reconcile_mode"
	denial.Message = "drift reconcile mode must be standard or advanced"
	if driftReconcileJSON {
		if err := writeCommandResultStatus(cmd, cmd.CommandPath(), "denied", denial); err != nil {
			return err
		}
	} else {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Denied: %s\n", denial.Message)
	}
	return &driftReconcileDeniedError{denial: denial}
}

func runStandardDriftReconcile(cmd *cobra.Command) error {
	result := standardDriftReconcileResult{
		SchemaVersion: "stackkit.standard-drift-reconcile/v1",
		Mode:          "standard",
		Operation:     "drift-reconcile",
	}
	if !driftReconcileOwnerApprove {
		return denyStandardDriftReconcile(
			cmd,
			"owner_approval_required",
			"standard drift reconcile requires explicit --owner-approve",
		)
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	workspace := getWorkDir()
	observation, err := observeArchitectureV2Drift(ctx, workspace, specFile)
	if err != nil {
		return failStandardDriftReconcile(cmd, result, fmt.Errorf("verify current drift authority: %w", err))
	}
	result.Before, err = newDriftReport(observation)
	if err != nil {
		return failStandardDriftReconcile(cmd, result, err)
	}
	if !result.Before.HasDrift {
		if driftReconcileJSON {
			return writeCommandResult(cmd, cmd.CommandPath(), result)
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "No drift detected; no lifecycle mutation was required.")
		return err
	}

	kit, err := loadWorkspaceKit(workspace)
	if err != nil {
		return failStandardDriftReconcile(cmd, result, fmt.Errorf("load StackKit identity: %w", err))
	}
	receipts, err := verifyWorkspaceReleaseReceipts(cmd, workspace)
	if err != nil {
		return failStandardDriftReconcile(cmd, result, err)
	}
	receipt, err := currentDriftReconcileReceipt(receipts, kit)
	if err != nil {
		return failStandardDriftReconcile(cmd, result, err)
	}
	current, err := newCurrentUpgradeInspection(ctx, workspace, specFile)
	if err != nil {
		return failStandardDriftReconcile(cmd, result, fmt.Errorf("inspect current generation: %w", err))
	}
	inspection := upgradelifecycle.Inspection{
		SchemaVersion: upgradelifecycle.InspectionSchemaVersion,
		Target: upgradelifecycle.Target{
			Kit: receipt.Kit, Version: receipt.Version, Channel: receipt.Channel,
			Platform: receipt.Platform, ArchiveSHA256: receipt.ArchiveSHA256,
		},
		Plan: upgradelifecycle.PlanDiff{
			Changed:         false,
			CurrentPlanHash: current.Binding.PlanHash, TargetPlanHash: current.Binding.PlanHash,
			CurrentManifestHash: current.Manifest.Hash, TargetManifestHash: current.Manifest.Hash,
		},
		Execution: upgradelifecycle.InspectionExecution{
			Mode: "standard-reconcile", GenerateInvoked: false,
			ApplyInvoked: false, SnapshotCreated: false,
		},
	}
	resolution := releaseindex.Resolution{Asset: releaseindex.Asset{
		Kit: receipt.Kit, Version: receipt.Version, Channel: receipt.Channel,
		Platform: receipt.Platform,
		Archive:  releaseindex.Blob{SHA256: receipt.ArchiveSHA256},
	}}

	var checkpoint publicUpgradeCheckpoint
	mutation, err := beginPublicUpgradeMutation(
		workspace,
		func() (lifecyclemutation.BeginRequest, error) {
			prepared, prepareErr := preparePublicUpgradeCheckpoint(ctx, workspace, kit, resolution)
			if prepareErr != nil {
				return lifecyclemutation.BeginRequest{}, fmt.Errorf(
					"create mandatory drift-reconcile rollback checkpoint: %w", prepareErr,
				)
			}
			if prepareErr := prepared.validate(); prepareErr != nil {
				return lifecyclemutation.BeginRequest{}, prepareErr
			}
			snapshot, loadErr := loadPublicUpgradeRecoveryCheckpoint(
				workspace, prepared.ExecutorStateSnapshotID,
			)
			if loadErr != nil {
				return lifecyclemutation.BeginRequest{}, loadErr
			}
			var executableDigest string
			if executableErr := withPublicUpgradeInstalledExecutable(
				ctx, receipt, func(path string) error {
					var digestErr error
					executableDigest, digestErr = executableFileSHA256(path)
					return digestErr
				},
			); executableErr != nil {
				return lifecyclemutation.BeginRequest{}, executableErr
			}
			checkpoint = prepared
			return lifecyclemutation.BeginRequest{
				OperationID: prepared.OperationID,
				OwnerRef:    snapshot.OwnerRef,
				Checkpoint: lifecyclemutation.CheckpointAuthority{
					ExecutorStateSnapshotID: prepared.ExecutorStateSnapshotID,
					KopiaAnchorID:           prepared.KopiaAnchorID,
				},
				Target: lifecyclemutation.ReleaseAuthority{
					Version:          architectureV2ComponentVersion(receipt.Version),
					ArchiveSHA256:    "sha256:" + receipt.ArchiveSHA256,
					ExecutableSHA256: executableDigest,
				},
				Prior: priorReleaseAuthority(snapshot),
			}, nil
		},
	)
	if err != nil {
		return failStandardDriftReconcile(cmd, result, fmt.Errorf("begin standard reconcile lifecycle: %w", err))
	}
	defer mutation.Close()
	result.Checkpoint = &checkpoint
	transaction, transactionErr := executePublicUpgradeTransaction(
		ctx, workspace, specFile, receipt, inspection, checkpoint, mutation,
	)
	result.Transaction = &transaction
	result.Changed = transaction.Target.ApplyInvoked
	if transactionErr != nil {
		return failStandardDriftReconcile(cmd, result, transactionErr)
	}
	if err := mutation.Close(); err != nil {
		return failStandardDriftReconcile(cmd, result, err)
	}
	result.Lifecycle, err = followConvergedApply(ctx, workspace)
	if err != nil {
		return failStandardDriftReconcile(cmd, result, err)
	}
	if driftReconcileJSON {
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	_, err = fmt.Fprintf(
		cmd.OutOrStdout(),
		"Standard drift reconcile completed and verified.\nRollback checkpoint: %s (Kopia %s)\n",
		checkpoint.ExecutorStateSnapshotID, checkpoint.KopiaAnchorID,
	)
	return err
}

func currentDriftReconcileReceipt(
	receipts []releaseindex.Receipt,
	kit string,
) (releaseindex.Receipt, error) {
	exactVersion, err := releaseindex.ExactTagForBuildVersion(version)
	if err != nil {
		return releaseindex.Receipt{}, fmt.Errorf("bind standard reconcile to exact current release: %w", err)
	}
	platform := currentReleasePlatform()
	var matches []releaseindex.Receipt
	for _, receipt := range receipts {
		if receipt.Kit == kit && receipt.Version == exactVersion && receipt.Platform == platform {
			matches = append(matches, receipt)
		}
	}
	if len(matches) != 1 || strings.TrimSpace(matches[0].InstallDir) == "" {
		return releaseindex.Receipt{}, errors.New(
			"standard reconcile requires exactly one verified installed receipt for the running StackKit release",
		)
	}
	return matches[0], nil
}

func denyStandardDriftReconcile(cmd *cobra.Command, code, message string) error {
	denial := driftOperationDenial{
		SchemaVersion: operationDenialSchemaVersion,
		Operation:     "drift-reconcile", Mode: "standard",
		ReasonCode: code, Message: message,
	}
	if driftReconcileJSON {
		if err := writeCommandResultStatus(cmd, cmd.CommandPath(), "denied", denial); err != nil {
			return err
		}
	} else {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Denied: %s\n", message)
	}
	return &driftReconcileDeniedError{denial: denial}
}

func failStandardDriftReconcile(
	cmd *cobra.Command,
	result standardDriftReconcileResult,
	cause error,
) error {
	if driftReconcileJSON {
		if err := writeCommandResultStatus(cmd, cmd.CommandPath(), "failed", result); err != nil {
			return errors.Join(cause, err)
		}
	}
	return cause
}

// commandStatus is the status of a result that is printed although the command
// may end with err: the document says what the exit code says.
func commandStatus(err error) string {
	if err != nil {
		return "failed"
	}
	return "success"
}

func writeCommandResultStatus(
	cmd *cobra.Command,
	commandName string,
	status string,
	data any,
) error {
	encoder := json.NewEncoder(cmd.OutOrStdout())
	encoder.SetIndent("", "  ")
	return encoder.Encode(commandResult{
		SchemaVersion: commandResultSchemaVersion,
		Command:       commandName,
		Status:        status,
		Data:          data,
	})
}

// driftDetectedEventInput summarizes a drift report for the owner as counts and
// subject names; the report itself stays local.
func driftDetectedEventInput(report driftReport) ownernotify.LifecycleInput {
	input := ownernotify.LifecycleInput{Event: ownernotify.EventDriftDetected, Remedy: "stackkit drift reconcile"}
	for _, subject := range report.Subjects {
		if subject.Status != "" && subject.Status != "ok" && subject.Status != "in-sync" {
			input.Facts = append(input.Facts, subject.Subject+": "+subject.Status)
		}
	}
	drifted := report.driftedOwnApplications()
	if len(input.Facts) == 0 && (report.HasDrift || len(drifted) == 0) {
		input.Facts = []string{"The runtime differs from the applied plan."}
	}
	for _, application := range drifted {
		input.Facts = append(input.Facts, "own application "+application.Name+": "+application.Detail)
	}
	if !report.HasDrift && len(drifted) != 0 {
		// A reconcile leaves own applications alone.
		input.Remedy = "stackkit app own --action status --name " + drifted[0].Name
	}
	return input
}
