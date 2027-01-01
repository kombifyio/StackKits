package commands

import (
	"errors"
	"fmt"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/rollout"
	"github.com/spf13/cobra"
)

var (
	genOutputDir               string
	generateV2ExecutionOptions architectureV2ExecutionCLIOptions
	generateMeasuredFacts      bool
)

var generateCmd = &cobra.Command{
	Use:     "generate",
	Aliases: []string{"gen"},
	Short:   "Generate governed deployment artifacts from a stack specification",
	Long: `Resolve canonical StackSpec v2 intent through the embedded CUE authority,
persist the exact ResolvedPlan atomically, and render its governed artifacts
transactionally beneath the plan-owned outputRoot.

StackSpec v1 generation is retired. Migrate the intent to StackSpec v2 before
generating.`,
	Example: `  # Resolve the plan and render deployment artifacts into deploy/
  stackkit generate

  # Render into an explicit output root
  stackkit generate --output ./deploy

  # Name the Site and node this process owns
  stackkit generate --local-node main --local-site home`,
	RunE: runGenerate,
}

func init() {
	generateCmd.Flags().StringVarP(&genOutputDir, "output", "o", "deploy", "Override the plan-owned output root")
	generateCmd.Flags().StringVar(&generateV2ExecutionOptions.inventoryPath, "inventory", "", "Architecture v2 observed Inventory (otherwise one conventional inventory file is selected)")
	generateCmd.Flags().StringVar(&generateV2ExecutionOptions.planPath, "resolved-plan", "", "Architecture v2 canonical ResolvedPlan (default: <outputRoot>/.stackkit/resolved-plan.json)")
	generateCmd.Flags().StringVar(&generateV2ExecutionOptions.localSiteRef, "local-site", "", "Architecture v2 Site explicitly owned by this local generate process")
	generateCmd.Flags().StringVar(&generateV2ExecutionOptions.localNodeRef, "local-node", "", "Architecture v2 node explicitly owned by this local generate process")
	generateCmd.Flags().BoolVar(&generateMeasuredFacts, "measured-facts", false, "Plan again only for the hardware and address this server measures now; refuses when anything else changed since the last Apply. Requires --expected-plan-hash and prints one JSON result")
	generateCmd.Flags().StringVar(&generateV2ExecutionOptions.expectedPlanHash, "expected-plan-hash", "", "With --measured-facts: the sha256 digest of the saved plan to replace")
}

func runGenerate(cmd *cobra.Command, args []string) (retErr error) {
	if generateMeasuredFacts {
		for _, flag := range []string{"output", "inventory", "resolved-plan", "local-site", "local-node"} {
			if cmd.Flags().Changed(flag) {
				return writeMachineCommandFailure(cmd, fmt.Errorf("--measured-facts and --%s exclude each other", flag))
			}
		}
		return runGenerateMeasuredFacts(cmd, generateV2ExecutionOptions.expectedPlanHash)
	}
	if generateV2ExecutionOptions.expectedPlanHash != "" {
		return errors.New("--expected-plan-hash requires --measured-facts")
	}
	stopHeartbeat := startLifecycleHeartbeat(
		"Generating deployment artifacts. This can take a minute with no other output.",
		"Still generating",
	)
	defer stopHeartbeat()
	wd := getWorkDir()
	rolloutEvent("generate", "started", "generate started", nil)
	defer func() {
		if retErr != nil {
			rolloutFailure("generate", retErr)
			closeRolloutRecorder(rollout.Summary{
				Status:  "failed",
				Message: retErr.Error(),
			})
			return
		}
		rolloutEvent("generate", "succeeded", "generate succeeded", nil)
	}()

	options := generateV2ExecutionOptions
	if flag := cmd.Flags().Lookup("output"); flag != nil && flag.Changed {
		options.outputRoot = genOutputDir
	}
	options.context = cmd.Context()
	// A plan that Apply refuses is refused here already. An upgrade renders
	// the target release in a copy of the workspace first, so it stops before
	// it changes the homelab.
	options.requireAppliedTarget = true

	gate := newArchitectureV2ExecutionGate()
	if handled, err := gate.preflight(wd, specFile, architectureV2Generate, options); handled {
		return err
	}
	return &architecturev2.ResolveError{
		Code:    architecturev2.ErrOperationalUnavailable,
		Message: "generate requires a classifiable canonical StackSpec v2; legacy fallback generation is retired",
	}
}
