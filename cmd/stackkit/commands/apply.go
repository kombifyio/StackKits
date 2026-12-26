package commands

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/applyoutcome"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/rollout"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
	"github.com/spf13/cobra"
)

var (
	applyAutoApprove        bool
	applyVerify             bool
	applyVerifyHTTP         bool
	applyVerifyStrict       bool
	applySkipPlatformApps   bool
	applyJSON               bool
	applyNoRecreate         bool
	applyDeferFollowUp      bool
	applyV2ExecutionOptions architectureV2ExecutionCLIOptions
)

var applyCmd = &cobra.Command{
	Use:         "apply [plan-file]",
	Short:       "Apply infrastructure changes",
	Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	Long: `Apply the planned changes to the infrastructure.

Product Apply executes the canonical ResolvedPlan through its Runtime Owners.
Standard Mode uses the persisted CUE-owned local Site/node/channel binding
automatically; Advanced Mode may provide an authenticated service/device
execution channel. Both paths use the same ResolvedPlan, evidence, and runtime
validation, and neither prompts: the plan is approved when it is generated.`,
	Example: `  # Apply the plan written by stackkit generate
  stackkit apply

  # Emit the versioned Apply result as JSON
  stackkit apply --json

  # Refuse to change anything unless the plan still has the hash stackkit plan printed
  stackkit apply --expected-plan-hash sha256:<plan-hash>

  # Also refuse on host preflight warnings and unknown facts before any change
  stackkit apply --preflight strict`,
	Args: cobra.MaximumNArgs(1),
	RunE: runApply,
}

func init() {
	applyCmd.Flags().BoolVar(&applyNoRecreate, "no-recreate", false, "Verify the existing deployment and converge adopted Compose projects without replacing containers")
	applyCmd.Flags().BoolVar(&applyDeferFollowUp, "defer-follow-up", false, "Leave the set-up steps after a converged Apply to the calling command")
	_ = applyCmd.Flags().MarkHidden("defer-follow-up")
	applyCmd.Flags().BoolVar(&applyAutoApprove, "auto-approve", false, "Accepted for compatibility; native Apply never prompts")
	applyCmd.Flags().BoolVar(&applyVerify, "verify", false, "No effect: run stackkit verify after Apply instead")
	applyCmd.Flags().BoolVar(&applyVerifyHTTP, "verify-http", false, "No effect: run stackkit verify --http after Apply instead")
	applyCmd.Flags().BoolVar(&applyVerifyStrict, "verify-strict", false, "No effect: run stackkit verify after Apply instead")
	applyCmd.Flags().BoolVar(&applySkipPlatformApps, "skip-platform-apps", false, "No effect: native Apply has no separate platform-app stage")
	applyCmd.Flags().BoolVar(&applyJSON, "json", false, "Emit the versioned Apply result and runtime observations as machine-readable JSON")
	applyCmd.Flags().StringVar(&applyV2ExecutionOptions.inventoryPath, "inventory", "", "Architecture v2 observed Inventory (otherwise one conventional inventory file is selected)")
	applyCmd.Flags().StringVar(&applyV2ExecutionOptions.planPath, "resolved-plan", "", "Architecture v2 canonical ResolvedPlan (default: <outputRoot>/.stackkit/resolved-plan.json)")
	applyCmd.Flags().StringVar(&applyV2ExecutionOptions.manifestPath, "artifact-manifest", "", "Architecture v2 generation manifest (default: <outputRoot>/.stackkit/generation-manifest.json)")
	applyCmd.Flags().StringVar(&applyV2ExecutionOptions.receiptPath, "generation-receipt", "", "Architecture v2 generation receipt (default: <outputRoot>/.stackkit/generation-receipt.json)")
	applyCmd.Flags().StringVar(&applyV2ExecutionOptions.expectedPlanHash, "expected-plan-hash", "", "Require the canonical ResolvedPlan to match this sha256 digest immediately before Apply")
	// Local execution binding. Apply never infers that a planned target is this
	// machine: the owner names the exact Site, node, and channel this process
	// owns, and anything else stays unadmitted.
	applyCmd.Flags().StringVar(&applyV2ExecutionOptions.preflightPolicy, "preflight", "", "Host admission policy before mutation: strict, warn (default), or skip")
	applyCmd.Flags().StringVar(&applyV2ExecutionOptions.localSiteRef, "local-site", "", "Architecture v2 Site explicitly owned by this local execution process")
	applyCmd.Flags().StringVar(&applyV2ExecutionOptions.localNodeRef, "local-node", "", "Architecture v2 node explicitly owned by this local execution process")
	applyCmd.Flags().StringVar(&applyV2ExecutionOptions.localChannelRef, "local-execution-channel", "", "Architecture v2 execution channel explicitly owned by this local process")
}

func runApply(cmd *cobra.Command, args []string) (retErr error) {
	machineResultWritten := false
	var finishCheckpoint func() error
	var convergedAuthority *nativeV2AppliedAuthority
	applyOptions := applyV2ExecutionOptions
	applyOptions.requestedSpecPath = specFile
	applyOptions.afterApply = func(finish func() error) { finishCheckpoint = finish }
	applyOptions.appliedAuthoritySink = func(authority nativeV2AppliedAuthority) {
		snapshot := authority
		convergedAuthority = &snapshot
	}
	var pendingResult *architectureV2ApplyCommandResult
	applyOptions.applySink = nil
	if applyJSON {
		applyOptions.applySink = func(result architectureV2ApplyCommandResult) error {
			// Runtime convergence is not command completion: the synchronous
			// post-hooks still have to finish before the terminal result.
			pendingResult = &result
			return nil
		}
	}
	applyOptions.legacyPlanFile = ""
	if len(args) > 0 {
		applyOptions.legacyPlanFile = args[0]
	}
	defer func() {
		if retErr != nil {
			if applyJSON && !machineResultWritten {
				retErr = writeMachineCommandFailure(cmd, retErr, applyFailureGuidance()...)
			} else if diag, ok := actionableerror.FromError(retErr); !ok || diag.ReasonCode != string(applyoutcome.ClassRootRequired) {
				printApplyFailureEnvelope()
			}
			rolloutFailure("apply", retErr)
			emitOwnerLifecycleEvent(cmd.Context(), getWorkDir(), applyFailedEventInput())
			closeRolloutRecorder(rollout.Summary{
				Status:  "failed",
				Message: retErr.Error(),
			})
			return
		}
		rolloutEvent("apply", "succeeded", "apply succeeded", nil)
		closeRolloutRecorder(rollout.Summary{Status: "success"})
	}()
	// Say this before admission: whether a flag is inert does not depend on the
	// workspace being valid, and an operator who passed one deserves to know
	// even when Apply stops earlier for another reason.
	noteInertApplyFlags(cmd)
	stopHeartbeat := startLifecycleHeartbeat(
		"Applying the StackKit. Resolving the plan, pulling images, and waiting for health checks can take several minutes.",
		"Still applying",
	)
	defer stopHeartbeat()
	wd := getWorkDir()
	if err := localowner.RequireNoOpenDomainChange(wd); err != nil {
		return err
	}
	if applyNoRecreate {
		options := applyOptions
		options.context = cmd.Context()
		var report architectureV2VerifyReport
		options.verifySink = func(result architectureV2VerifyReport) error { report = result; return nil }
		handled, err := newArchitectureV2ExecutionGate().preflight(wd, specFile, architectureV2Verify, options)
		if err != nil {
			return err
		}
		if !handled || report.Runtime == nil || !report.Runtime.Live {
			return fmt.Errorf("--no-recreate requires a verified live installation; refusing normal Apply")
		}
		return withLifecycleMutation(wd, "apply", func() error {
			return withCLINodeLease(wd, func() error {
				adopted, err := (opentofu.Runtime{WorkspaceRoot: wd}).ConvergeAdoptions(cmd.Context())
				if err != nil {
					return err
				}
				err = writeCommandResult(cmd, "apply", map[string]any{"noRecreate": true, "planHash": report.PlanHash, "adopted": adopted})
				machineResultWritten = err == nil
				return err
			})
		})
	}
	if err := admitApplyBeforeDeployObservability(wd, specFile); err != nil {
		return err
	}
	if !noLog {
		initDeployLogger()
	}
	rolloutEvent("apply", "started", "apply started", map[string]string{
		"auto_approve": strconv.FormatBool(applyAutoApprove),
	})
	if handled, err := newArchitectureV2ExecutionGate().preflight(wd, specFile, architectureV2Apply, applyOptions); handled {
		if err == nil && !applyDeferFollowUp {
			ownerOutcomes, levels := followConvergedApplyWithAuthority(cmd.Context(), wd, convergedAuthority)
			if pendingResult != nil {
				pendingResult.Lifecycle = buildLifecycleTiersReportWithAuthority(wd, ownerOutcomes, levels, convergedAuthority)
			}
		}
		if err == nil && finishCheckpoint != nil {
			if err := finishCheckpoint(); err != nil {
				return err
			}
		}
		if pendingResult != nil {
			writeErr := writeCommandResult(cmd, cmd.CommandPath(), *pendingResult)
			machineResultWritten = writeErr == nil
			if err == nil {
				return writeErr
			}
		}
		return err
	}
	return unclassifiedStackSpecError(wd, specFile, architectureV2Apply)
}

// followConvergedApply runs the set-up steps of a converged runtime: the local
// backup is set up, or follows the re-signed Apply (an upgraded CLI re-signs it
// even for an unchanged spec), and the owner is set up in every application, as
// on every other execution path. No step fails the Apply it follows.
func followConvergedApply(ctx context.Context, wd string) (ownerOutcomes []automaticOwnerSetupOutcome, levels *stackspecintent.AppliedBootstrapLevels) {
	return followConvergedApplyWithAuthority(ctx, wd, nil)
}

func followConvergedApplyWithAuthority(ctx context.Context, wd string, preVerified *nativeV2AppliedAuthority) (ownerOutcomes []automaticOwnerSetupOutcome, levels *stackspecintent.AppliedBootstrapLevels) {
	// Reuse the authority already verified by Apply when supplied, or inspect
	// once across backup-baseline and owner-setup (each hook still re-verifies
	// exact file/custody digests under its own output lock instead of
	// recompiling CUE). Skip inspection when running inside a joined lifecycle
	// operation because both hooks return immediately on lifecycleJoinOperation != "".
	if preVerified == nil && strings.TrimSpace(lifecycleJoinOperation) == "" {
		if authority, err := inspectNativeV2PostApplyAuthority(ctx, wd, specFile); err == nil {
			preVerified = &authority
		}
	}
	runApplyPostHook("backup-baseline", "Setting up the local backup", func() {
		runAutomaticBackupBaselineWithAuthority(ctx, wd, preVerified)
	})
	runApplyPostHook("owner-setup", "Setting up application owners", func() {
		ownerOutcomes, levels = runAutomaticOwnerSetupWithAuthority(ctx, wd, automaticOwnerSetupOptions{}, preVerified)
	})
	convergeConnector(ctx)
	// A server carried to another network recovers by itself.
	runApplyPostHook("network-watch", "Configuring network recovery", func() {
		runAutomaticNetworkWatch(ctx, wd)
	})
	return ownerOutcomes, levels
}

// Completion means the hook returned, not that its best-effort work succeeded.
// Each hook retains its own warning, failure event and retry guidance.
func runApplyPostHook(phase, message string, run func()) {
	phase = "apply." + phase
	rolloutEvent(phase, "started", message, nil)
	printInfo("%s", message)
	run()
	rolloutEvent(phase, "succeeded", message+" finished (hook returned; see hook outcomes)", map[string]string{
		"completionScope": "hook-return",
	})
	printInfo("%s finished", message)
}

// noteInertApplyFlags reports the flags the native Architecture v2 lifecycle
// does not act on.
//
// They are still accepted because released installers pass them: removing them
// would break an older `base.stackkit.cc` script against a newer CLI. Silently
// ignoring them is worse than saying so, because the two-phase installer shape
// they imply — core services first, applications second — does not exist. The
// canonical ResolvedPlan and its Runtime Owners decide execution order, so a
// second Apply repeats the first rather than adding a stage.
func noteInertApplyFlags(cmd *cobra.Command) {
	if cmd == nil {
		return
	}
	for flag, note := range map[string]string{
		"skip-platform-apps": "native Apply has no separate platform-app stage; the ResolvedPlan owns execution order",
		"verify":             "run `stackkit verify` after Apply instead",
		"verify-http":        "run `stackkit verify --http` after Apply instead",
		"verify-strict":      "run `stackkit verify` after Apply instead",
	} {
		if cmd.Flags().Changed(flag) {
			printWarning("--%s has no effect on the native Apply lifecycle: %s", flag, note)
		}
	}
}
