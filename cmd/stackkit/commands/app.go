package commands

import (
	"encoding/json"
	"fmt"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/spf13/cobra"
)

var (
	appCompatibilityJSON bool
)

var appCmd = &cobra.Command{
	Use:   "app",
	Short: "Inspect application delivery and run a Homelab own application",
	Long: `Inspect the governed Architecture v2 application-delivery matrix for
Coolify and standalone Compose.

StackKit-owned applications come from the CUE catalog. Customer-workload desired state belongs to Homelab: app own consumes
its versioned document on an installed Direct Compose Home node or Cloud Kit server.`,
}

var appCompatibilityCmd = &cobra.Command{
	Use:   "compatibility",
	Short: "Show the governed application/adapter support matrix",
	Long: `Show the immutable CUE-owned support rows for StackKits applications.
This reports product capability, not the selected plan, live adapter
availability, or deployment evidence.`,
	Example: `  # Show which applications each runtime adapter supports
  stackkit app compatibility

  # The same matrix as JSON
  stackkit app compatibility --json`,
	RunE: runAppCompatibility,
}

func init() {
	appCompatibilityCmd.Flags().BoolVar(&appCompatibilityJSON, "json", false, "Print the compatibility matrix as JSON")
	appCmd.AddCommand(appCompatibilityCmd)
}

func runAppCompatibility(cmd *cobra.Command, _ []string) error {
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return fmt.Errorf("load embedded Architecture v2 application catalog: %w", err)
	}
	entries, err := service.ListApplicationDeliveryCompatibility()
	if err != nil {
		return err
	}
	writer := cmd.OutOrStdout()
	if appCompatibilityJSON {
		encoder := json.NewEncoder(writer)
		encoder.SetIndent("", "  ")
		return encoder.Encode(entries)
	}
	if _, err := fmt.Fprintln(writer, "Governed Architecture v2 application delivery compatibility"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(
		writer, "\n%-10s %-13s %-18s %-11s %-7s %-9s %-8s %-14s\n",
		"SERVICE", "APPLICATION", "ADAPTER", "MATURITY", "DEPLOY", "ROUTE/TLS", "STATUS", "BACKUP/RESTORE",
	); err != nil {
		return err
	}
	for _, entry := range entries {
		capability := entry.Capabilities
		if _, err := fmt.Fprintf(
			writer, "%-10s %-13s %-18s %-11s %-7s %-9s %-8s %-14s\n",
			entry.WorkloadRef, entry.AlternativeRef, entry.AdapterRef, entry.Maturity,
			applicationDeliverySupportWord(capability.Deployment),
			applicationDeliverySupportWord(capability.RouteTLS),
			applicationDeliverySupportWord(capability.StatusEvidence),
			applicationDeliverySupportWord(capability.BackupRestore),
		); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(writer)
	return err
}

func applicationDeliverySupportWord(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}
