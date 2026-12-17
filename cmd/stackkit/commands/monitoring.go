package commands

import (
	"context"
	"time"

	"github.com/kombifyio/stackkits/internal/monitoringregistration"
	"github.com/spf13/cobra"
)

func newMonitoringCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:         "monitoring",
		Short:       "Register stacked own applications with the node's active monitoring",
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	}
	cmd.AddCommand(newMonitoringReconcileCommand())
	return cmd
}

// newMonitoringReconcileCommand converges the node's Uptime Kuma to the signed
// own-application custody: one HTTP monitor per stacked own application whose
// owner chose the monitoring integration, none for any other. It takes no
// target, URL or name: all of them are derived on the node.
func newMonitoringReconcileCommand() *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "reconcile",
		Short: "Add, update or remove the Uptime Kuma monitors of stacked own applications that chose monitoring",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(commandContext(cmd), 2*time.Minute)
			defer cancel()
			result, err := monitoringregistration.Reconcile(ctx, getWorkDir())
			if err != nil {
				return machineAwareCommandError(cmd, err)
			}
			if jsonOutput {
				return writeCommandResult(cmd, cmd.CommandPath(), result)
			}
			printSuccess("Monitoring %s (%s): %d added, %d updated, %d removed", result.Status, result.Monitoring, len(result.Added), len(result.Updated), len(result.Removed))
			for _, app := range result.Applications {
				if app.Registered {
					printInfo("  %s: registered", app.Name)
				} else {
					printInfo("  %s: not registered (%s)", app.Name, app.ReasonCode)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Emit the versioned JSON result")
	return cmd
}

func init() {
	rootCmd.AddCommand(newMonitoringCommand())
}
