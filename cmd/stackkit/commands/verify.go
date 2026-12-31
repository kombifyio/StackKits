package commands

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/ownernotify"
	"github.com/kombifyio/stackkits/internal/rollout"
	"github.com/spf13/cobra"
)

var (
	verifyJSON bool
	verifyHTTP bool

	verifyOffline bool
	verifyNotify  bool

	verifyV2ExecutionOptions architectureV2ExecutionCLIOptions
)

var verifyCmd = &cobra.Command{
	Use:   "verify",
	Short: "Run post-deployment verification checks",
	Long: `Run read-only post-deployment checks from the host where the StackKit is deployed.

The verifier checks the stack spec, deployment state, Docker daemon, StackKit
containers, Docker health status, and optionally HTTP routes from the generated
access summary.
`,
	Example: `  # Verify the applied deployment on this host
  stackkit verify

  # Also request the generated service URLs over HTTP
  stackkit verify --http

  # Emit the verification report as JSON
  stackkit verify --json

  # Check recorded Apply evidence and cached release receipts without live probes or network access
  stackkit verify --offline`,
	RunE: runVerify,
}

func init() {
	bindRILPrimitive(verifyCmd, "verify-stackkit-state")
	verifyCmd.Flags().BoolVar(&verifyJSON, "json", false, "Emit machine-readable JSON")
	verifyCmd.Flags().BoolVar(&verifyHTTP, "http", false, "Verify generated service URLs with HTTP requests")
	verifyCmd.Flags().BoolVar(&verifyOffline, "offline", false, "Verify cached release receipts and attestations without network access")
	verifyCmd.Flags().BoolVar(&verifyNotify, "notify", false, "Also send a delivery check to every declared owner notification channel and record its receipt")
	verifyCmd.Flags().StringVar(&verifyV2ExecutionOptions.expectedPlanHash, "expected-plan-hash", "", "Require the verified canonical and applied ResolvedPlan hash to match this digest")
	verifyCmd.Flags().StringVar(&verifyV2ExecutionOptions.inventoryPath, "inventory", "", "Architecture v2 observed Inventory (otherwise one conventional inventory file is selected)")
	verifyCmd.Flags().StringVar(&verifyV2ExecutionOptions.planPath, "resolved-plan", "", "Architecture v2 canonical ResolvedPlan (default: <outputRoot>/.stackkit/resolved-plan.json)")
	verifyCmd.Flags().StringVar(&verifyV2ExecutionOptions.manifestPath, "artifact-manifest", "", "Architecture v2 generation manifest (default: <outputRoot>/.stackkit/generation-manifest.json)")
	verifyCmd.Flags().StringVar(&verifyV2ExecutionOptions.receiptPath, "generation-receipt", "", "Architecture v2 generation receipt (default: <outputRoot>/.stackkit/generation-receipt.json)")
}

func runVerify(cmd *cobra.Command, args []string) (retErr error) {
	machineResultWritten := false
	if cmd.Flags().Changed("expected-plan-hash") && strings.TrimSpace(verifyV2ExecutionOptions.expectedPlanHash) == "" {
		return errors.New("verify: expected-plan-hash cannot be empty")
	}
	ctx := context.Background()
	wd := getWorkDir()
	v2Gate := newArchitectureV2ExecutionGate()
	rolloutEvent("verify", "started", "verify started", nil)
	defer func() {
		if retErr != nil {
			if verifyJSON && !machineResultWritten {
				retErr = writeMachineCommandFailure(cmd, retErr,
					"Correct the reported Plan, Apply evidence, inventory, or owner-custody condition, then retry `stackkit verify --json`.",
					"Inspect `stackkit logs latest --json` only when a lifecycle run exists.",
				)
			}
			rolloutFailure("verify", retErr)
			closeRolloutRecorder(rollout.Summary{
				Status:  "failed",
				Message: retErr.Error(),
			})
			return
		}
		rolloutEvent("verify", "succeeded", "verify succeeded", nil)
	}()
	v2Options := verifyV2ExecutionOptions
	v2Options.context = cmd.Context()
	v2Options.verifyOffline = verifyOffline
	v2Options.httpProbe = verifyHTTP
	var v2Report architectureV2VerifyReport
	v2Options.verifySink = func(report architectureV2VerifyReport) error {
		v2Report = report
		return nil
	}
	if handled, err := v2Gate.preflight(wd, specFile, architectureV2Verify, v2Options); handled {
		// An incomplete Modern Homelab node still has a complete report.
		var incomplete *architectureV2VerifyIncompleteError
		if err != nil && !errors.As(err, &incomplete) {
			return err
		}
		// Release receipts are provenance for a downloaded archive, not a
		// statement about the running stack. A workspace built from a local
		// build has none, and that must not discard the runtime report.
		if receipts, receiptErr := verifyWorkspaceReleaseReceipts(cmd, wd); receiptErr == nil {
			v2Report.Releases = receipts
		}
		if !verifyOffline {
			settlePhotoImport(ctx, wd, false, 8*time.Second)
		}
		v2Report.PhotoImport = photoImportLeftover(ctx, wd)
		httpProbeFailed := architectureV2HTTPProbeFailed(v2Report.Observations)
		notifyFailed := false
		if verifyNotify {
			v2Report.OwnerNotifications, notifyFailed = verifyOwnerNotifications(ctx, wd, v2Options.planPath)
		}
		if verifyJSON {
			status := "success"
			if httpProbeFailed || notifyFailed || incomplete != nil {
				status = "failed"
				v2Report.BlueprintConfiguration = nil
			}
			retErr = writeCommandResultStatus(cmd, cmd.CommandPath(), status, v2Report)
			machineResultWritten = retErr == nil
			if retErr == nil && incomplete != nil {
				retErr = incomplete
			}
			if retErr == nil && httpProbeFailed {
				retErr = errors.New("verify failed: one or more explicitly requested HTTP routes were unreachable")
			}
			if retErr == nil && notifyFailed {
				retErr = errors.New("verify failed: an owner notification channel did not receive the delivery check")
			}
			return retErr
		}
		retErr = printArchitectureV2VerifyReport(cmd.OutOrStdout(), v2Report)
		if retErr == nil && incomplete != nil {
			retErr = incomplete
		}
		if retErr == nil && notifyFailed {
			retErr = errors.New("verify failed: an owner notification channel did not receive the delivery check")
		}
		if retErr == nil && httpProbeFailed {
			retErr = errors.New("verify failed: one or more explicitly requested HTTP routes were unreachable")
		}
		return retErr
	}
	if strings.TrimSpace(v2Options.expectedPlanHash) != "" {
		return errors.New("verify: expected-plan-hash requires a verified Architecture v2 applied plan")
	}
	if verifyOffline {
		retErr = runOfflineReleaseVerification(cmd, wd, verifyJSON)
		machineResultWritten = retErr == nil && verifyJSON
		return retErr
	}

	return unclassifiedStackSpecError(wd, specFile, architectureV2Verify)
}

// verifyOwnerNotifications sends the delivery check of `verify --notify`. An
// undeclared owner channel is reported, not failed: silence stays visible.
func verifyOwnerNotifications(ctx context.Context, wd, planPath string) (*architectureV2OwnerNotificationCheck, bool) {
	receipts, err := deliverOwnerNotification(ctx, wd, planPath, "", ownernotify.Message{
		Event: ownernotify.EventVerify,
		Title: "StackKit delivery check",
		Body:  "Verify succeeded and your StackKit can reach you on this channel. No action is needed.",
		Tags:  []string{"white_check_mark"},
	})
	switch {
	case errors.Is(err, ownernotify.ErrNotConfigured):
		return &architectureV2OwnerNotificationCheck{Status: "not-configured"}, false
	case err != nil:
		return &architectureV2OwnerNotificationCheck{Status: "failed", Receipts: receipts}, true
	}
	return &architectureV2OwnerNotificationCheck{Status: "delivered", Receipts: receipts}, false
}
