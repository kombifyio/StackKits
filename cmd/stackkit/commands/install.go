package commands

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/kombifyio/stackkits/internal/installer"
	"github.com/spf13/cobra"
)

func newInstallCommand() *cobra.Command {
	var opts installer.Options
	cmd := &cobra.Command{
		Use:    "install [basement-kit|cloud-kit|modern-homelab]",
		Short:  "Preview the 3-axis StackKit install plan",
		Hidden: true,
		Long: `Preview the Go install plan without installing a StackKit (ADR-0055).

Exposes the three user-facing onboarding axes:
  1. Workloads & Kit: basement-kit | cloud-kit | modern-homelab
  2. Address Zone:    custom-domain | kombify-me | local-only (lab.home)
  3. Bootstrap level: clean | identity | tailored (default tailored)`,
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if !opts.PlanOnly {
				return machineAwareCommandError(cmd, errors.New("stackkit install only supports --plan-only; to install, run: curl -sSL https://install.stackkit.cc | sh"))
			}
			if len(args) == 1 && strings.TrimSpace(opts.Kit) == "" {
				opts.Kit = strings.TrimSpace(args[0])
			}
			plan, err := installer.BuildPlan(opts)
			if err != nil {
				return machineAwareCommandError(cmd, err)
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(plan)
		},
	}

	cmd.Flags().StringVar(&opts.Kit, "kit", "", "Kit to install: basement-kit, cloud-kit, or modern-homelab")
	cmd.Flags().StringVar(&opts.AddressZone, "address-zone", "", "Address zone: custom-domain, kombify-me, or local-only")
	cmd.Flags().BoolVar(&opts.LocalOnly, "local-only", false, "Explicitly choose local-only mode (lab.home, LAN only, no remote access)")
	cmd.Flags().StringVar(&opts.Domain, "domain", "", "Zone domain (e.g. example.com, demo.kombify.me, or lab.home)")
	cmd.Flags().StringVar(&opts.BootstrapLevel, "bootstrap-level", "", "Application setup depth: clean, identity or tailored (default tailored, recorded as system_default)")
	cmd.Flags().StringVar(&opts.Timezone, "timezone", "", "Host timezone for system.timezone (IANA name; default UTC)")
	cmd.Flags().StringVar(&opts.Locale, "locale", "", "Host locale for system.locale (default en_US.UTF-8)")
	cmd.Flags().StringVar(&opts.WorkspaceDir, "workspace", "my-homelab", "Workspace directory to prepare")
	cmd.Flags().StringVar(&opts.OwnerEmail, "owner-email", "", "Local owner email address")
	cmd.Flags().StringVar(&opts.Language, "lang", "", "Installer language: en, de, es, fr, hi, ar, zh-Hans")
	cmd.Flags().BoolVar(&opts.CLIOnly, "cli-only", false, "Install/verify CLI only without initializing a kit workspace")
	cmd.Flags().BoolVar(&opts.PrepareHost, "prepare-host", false, "Prepare host prerequisites (Docker/Compose) using interactive sudo")
	cmd.Flags().BoolVar(&opts.InstallSystemd, "install-systemd", false, "Install ADR-0051 systemd watchdog and host-exec units")
	cmd.Flags().BoolVar(&opts.NonInteractive, "non-interactive", false, "Fail closed instead of prompting interactively")
	cmd.Flags().BoolVar(&opts.PlanOnly, "plan-only", false, "Validate inputs and emit the install plan without mutating the host")
	cmd.Flags().Bool("json", false, "Emit machine-readable install plan as JSON (default with --plan-only)")

	return cmd
}

func init() {
	rootCmd.AddCommand(newInstallCommand())
}
