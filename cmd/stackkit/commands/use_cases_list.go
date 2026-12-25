package commands

import (
	"fmt"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/spf13/cobra"
)

func initialRouteLabel(route *architecturev2.InitialRouteSupport, external bool) string {
	if route == nil || external {
		return ""
	}
	switch route.Status {
	case architecturev2.InitialRouteAutomatic:
		if route.Exposure != "" {
			return "automatic " + route.Exposure + " route"
		}
		return "automatic route"
	case architecturev2.InitialRouteNone:
		return "no automatic route"
	case architecturev2.InitialRouteUnsupported:
		if route.Exposure != "" && len(route.AllowedExposures) > 0 && !slices.Contains(route.AllowedExposures, route.Exposure) {
			return fmt.Sprintf("unsupported automatic %s route, allows %s", route.Exposure, strings.Join(route.AllowedExposures, "/"))
		}
		if route.Protocol != "" && len(route.AllowedProtocols) > 0 && !slices.Contains(route.AllowedProtocols, route.Protocol) {
			return fmt.Sprintf("unsupported automatic %s route, allows %s", route.Protocol, strings.Join(route.AllowedProtocols, "/"))
		}
		if route.RequiredPrivilege != "" {
			return fmt.Sprintf("unsupported automatic route, missing %s access policy", route.RequiredPrivilege)
		}
		return "unsupported automatic route"
	default:
		return ""
	}
}

func newUseCasesListCommand() *cobra.Command {
	var kit string
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "Compare recommended applications, alternatives and optional add-ons",
		Long: `Read the bundled catalog without inspecting a host or changing a StackSpec.
Recommendations follow each workload's default. For a use case without one,
name an application with --alternative <app> or choose one of its add-ons.
Kit policy filters workloads.
Resolve and verify a particular selection separately to check its prerequisites.`,
		Example: `  stackkit use-cases list --kit basement-kit
  stackkit use-cases list --json`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			rows, err := architecturev2.EmbeddedUseCaseChoices(kit)
			if err != nil {
				return err
			}
			if jsonOutput {
				return writeCommandResult(cmd, cmd.CommandPath(), struct {
					Kit      string                         `json:"kit,omitempty"`
					UseCases []architecturev2.UseCaseChoice `json:"useCases"`
				}{kit, rows})
			}
			out := cmd.OutOrStdout()
			fmt.Fprintln(out, "Catalog choices   * recommended   ·   Check placement and host requirements before rollout.")
			show := func(row architecturev2.WorkloadChoice) string {
				var choices []string
				for _, a := range row.Alternatives {
					label := a.Name
					if label != a.ID {
						label += " [" + a.ID + "]"
					}
					if a.ID == row.Recommended {
						label += "*"
					}
					if a.External {
						label += " (externally managed)"
					} else if a.SetupMode == "manual" {
						label += " (manual setup)"
					}
					if len(a.RequiredSettings) > 0 {
						label += " (requires " + strings.Join(a.RequiredSettings, ", ") + ")"
					}
					if tag := initialRouteLabel(a.InitialRoute, a.External); tag != "" {
						label += " (" + tag + ")"
					}
					choices = append(choices, label)
				}
				if row.Recommended == "" {
					note := "no default application, choose one with --alternative <app>"
					if len(row.Alternatives) == 0 {
						note = "no default application, choose an add-on below"
					}
					choices = append(choices, note)
				}
				summary := strings.Join(choices, ", ")
				if len(row.SupportedSiteKinds) == 1 {
					summary += " · " + row.SupportedSiteKinds[0] + " only"
				}
				if row.ExclusiveNode {
					summary += " · dedicated node"
				}
				return summary
			}
			for _, row := range rows {
				fmt.Fprintf(out, "\n%s [%s]   %s\n  %s\n", row.Title, row.ID, show(row.WorkloadChoice), row.Description)
				for _, addon := range row.AddOns {
					fmt.Fprintf(out, "  + %s   %s\n", addon.WorkloadRef, show(addon))
				}
				for _, capability := range row.Capabilities {
					var options []string
					for _, option := range capability.Options() {
						label := option.ID
						if option.ID == capability.Default.ID {
							label += "*"
						}
						if tag := initialRouteLabel(option.InitialRoute, false); tag != "" {
							label += " (" + tag + ")"
						}
						options = append(options, label)
					}
					var conditions []string
					if capability.Required {
						conditions = append(conditions, "required")
					} else if !capability.EnabledByDefault {
						conditions = append(conditions, "optional")
					}
					for _, dependency := range capability.Requires {
						conditions = append(conditions, "requires "+row.ID+"."+dependency)
					}
					fmt.Fprintf(out, "  %s.%s   %s", row.ID, capability.ID, strings.Join(options, ", "))
					if len(conditions) != 0 {
						fmt.Fprintf(out, " (%s)", strings.Join(conditions, ", "))
					}
					fmt.Fprintln(out)
					for _, option := range capability.Options() {
						if option.Note != "" {
							fmt.Fprintf(out, "    %s  %s\n", option.ID, option.Note)
						}
					}
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&kit, "kit", "", "Filter by basement-kit, cloud-kit or modern-homelab")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print the use-case catalog choices as JSON")
	return cmd
}
