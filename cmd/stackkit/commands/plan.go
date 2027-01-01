package commands

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/spf13/cobra"
)

var (
	planJSON               bool
	planSourceGeneration   bool
	planV2ExecutionOptions architectureV2ExecutionCLIOptions
)

var planCmd = &cobra.Command{
	Use:   "plan",
	Short: "Inspect the generated plan",
	Long: `Inspect the governed Architecture v2 plan.

This command verifies and inspects the exact ResolvedPlan, generation
manifest, receipt, and generated artifact hashes without invoking an executor.`,
	Example: `  # Inspect the generated plan, its readiness, and artifact hashes
  stackkit plan

  # The same inspection as JSON
  stackkit plan --json`,
	RunE: runPlan,
}

func init() {
	planCmd.Flags().BoolVar(&planJSON, "json", false, "Emit the native Architecture v2 plan inspection as JSON")
	planCmd.Flags().BoolVar(&planSourceGeneration, "source-generation", false, "Inspect the retained generation through its already installed attested source release; never authorize current execution")
	planCmd.Flags().StringVar(&planV2ExecutionOptions.inventoryPath, "inventory", "", "Architecture v2 observed Inventory (otherwise one conventional inventory file is selected)")
	planCmd.Flags().StringVar(&planV2ExecutionOptions.planPath, "resolved-plan", "", "Architecture v2 canonical ResolvedPlan (default: <outputRoot>/.stackkit/resolved-plan.json)")
	planCmd.Flags().StringVar(&planV2ExecutionOptions.manifestPath, "artifact-manifest", "", "Architecture v2 generation manifest (default: <outputRoot>/.stackkit/generation-manifest.json)")
	planCmd.Flags().StringVar(&planV2ExecutionOptions.receiptPath, "generation-receipt", "", "Architecture v2 generation receipt (default: <outputRoot>/.stackkit/generation-receipt.json)")
}

func runPlan(cmd *cobra.Command, args []string) error {
	wd := getWorkDir()
	if planSourceGeneration {
		if !planJSON || planV2ExecutionOptions.inventoryPath != "" || planV2ExecutionOptions.planPath != "" || planV2ExecutionOptions.manifestPath != "" || planV2ExecutionOptions.receiptPath != "" {
			return errors.New("source generation inspection requires --json and canonical retained inputs")
		}
		if handled, err := runSourceGenerationPlan(cmd.Context(), wd, specFile, cmd.OutOrStdout()); handled || err != nil {
			return err
		}
	}
	options := planV2ExecutionOptions
	var verifiedPlan generationartifact.VerifiedPlan
	options.verifiedPlanSink = func(plan generationartifact.VerifiedPlan) error {
		verifiedPlan = plan
		return nil
	}
	options.inspectionSink = func(inspection generationartifact.PlanInspection) error {
		if planJSON {
			if err := attachPlanLocalOwner(wd, verifiedPlan, &inspection); err != nil {
				return err
			}
			inspection.MeasuredFactsNotApplied = planV2ExecutionOptions.inventoryPath == "" && measuredFactsNotApplied(cmd.Context(), wd, verifiedPlan)
		}
		if err := writeArchitectureV2PlanInspection(cmd.OutOrStdout(), inspection, planJSON); err != nil {
			return err
		}
		if _, err := localevidence.BasementLANRecord(wd); errors.Is(err, localevidence.ErrBasementLANRebindOpen) {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Apply will refuse: "+err.Error())
		}
		if planJSON {
			return nil
		}
		return writeArchitectureV2PlanCapacity(cmd.OutOrStdout(), verifiedPlan)
	}
	if handled, err := newArchitectureV2ExecutionGate().preflight(wd, specFile, architectureV2Plan, options); handled {
		// A refused --json inspection still answers with its typed reason, so
		// a caller can tell a stale plan from any other refusal.
		return machineAwareCommandError(cmd, err)
	}
	return unclassifiedStackSpecError(wd, specFile, architectureV2Plan)
}

func writeArchitectureV2PlanInspection(writer io.Writer, inspection generationartifact.PlanInspection, jsonOutput bool) error {
	if jsonOutput {
		canonical, err := inspection.MarshalCanonical()
		if err != nil {
			return err
		}
		_, err = writer.Write(append(canonical, '\n'))
		return err
	}
	binding := inspection.Binding
	if _, err := fmt.Fprintf(writer, "Architecture v2 plan inspection\n\nPlan:       %s\nSpec:       %s\nInventory:  %s\nDefinition: %s\nRenderer:   %s@%s\n", binding.PlanHash, binding.SpecHash, binding.InventoryHash, binding.DefinitionHash, binding.Renderer.ID, binding.Renderer.Version); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(writer, "Generation: %s\nApply:      %s\nDiff:       %s\nExecutor:   not invoked\n", inspection.Readiness.Generation.Status, inspection.Readiness.Apply.Status, inspection.InfrastructureDiff); err != nil {
		return err
	}
	for _, blocker := range inspection.Readiness.Apply.Blockers {
		if _, err := fmt.Fprintf(writer, "  apply blocker: %s", blocker.Code); err != nil {
			return err
		}
		if len(blocker.Refs) > 0 {
			if _, err := fmt.Fprintf(writer, " [%s]", strings.Join(blocker.Refs, ", ")); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(writer); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(writer, "\nManifest: %s\nArtifacts (%d):\n", inspection.Manifest.Hash, len(inspection.Manifest.Artifacts)); err != nil {
		return err
	}
	for _, artifact := range inspection.Manifest.Artifacts {
		if _, err := fmt.Fprintf(writer, "  %s  %s  %s\n", artifact.SHA256, artifact.ID, artifact.Path); err != nil {
			return err
		}
	}
	return nil
}
