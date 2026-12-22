package commands

import (
	"log/slog"
	"os"
	"strings"

	"github.com/kombifyio/stackkits/pkg/models"
	"github.com/spf13/cobra"
)

var (
	prepareHost string

	prepareJSON bool
)

var prepareCmd = &cobra.Command{
	Use:     "prepare",
	Aliases: []string{"prep"},
	Short:   "Prepare a system for StackKit deployment",
	Long: `Check this host against the selected StackSpec before deployment.

The command performs read-only local host validation (Docker, Compose, kernel,
resources, storage, and required ports). It never installs or configures host
packages and never uses a hosted account.`,
	Example: `  # Check this host's prerequisites for the StackSpec in the current directory
  stackkit prepare

  # Check the prerequisites for the deployment in another directory
  stackkit prepare -C my-homelab

  # Emit the host preflight report as JSON
  stackkit prepare --json`,
	RunE: runPrepare,
}

func init() {
	prepareCmd.Flags().BoolVar(&prepareJSON, "json", false, "Emit the native-v2 host preflight report as stackkit.command-result/v1 JSON")
}

func runPrepare(cmd *cobra.Command, args []string) error {
	ctx := commandContext(cmd)
	wd := getWorkDir()
	if err := requireNativeV2StackSpec(wd, specFile, architectureV2Prepare); err != nil {
		return err
	}
	_, sourceVersion, handled, err := classifyArchitectureV2ExecutionSpec(wd, specFile)
	if err != nil {
		return err
	}
	if !handled || !sourceVersion.IsV2() {
		return unclassifiedStackSpecError(wd, specFile, architectureV2Prepare)
	}
	return runNativeV2Prepare(cmd, ctx, wd)
}

// classifyCompatibilityTier classifies the system's Docker compatibility based on
// detected capabilities. This provides an early signal before Docker is installed.
func classifyCompatibilityTier(virtType string, unshareOK, bridgeOK, overlayOK bool) models.CompatibilityTier {
	// If unshare is blocked, nothing works — incompatible
	if !unshareOK {
		result := models.TierIncompatible
		deployLog.Event("prepare.compat_classification",
			slog.String("virt_type", virtType),
			slog.Bool("unshare_ok", unshareOK),
			slog.Bool("bridge_ok", bridgeOK),
			slog.Bool("overlay_ok", overlayOK),
			slog.String("result", string(result)),
		)
		return result
	}

	// Known incompatible virtualization types
	switch virtType {
	case models.VirtOpenVZ:
		// OpenVZ almost always blocks unshare, but if we got here unshare passed
		// Still likely degraded due to other restrictions
		if !bridgeOK || !overlayOK {
			deployLog.Event("prepare.compat_classification",
				slog.String("virt_type", virtType),
				slog.Bool("unshare_ok", unshareOK),
				slog.Bool("bridge_ok", bridgeOK),
				slog.Bool("overlay_ok", overlayOK),
				slog.String("result", string(models.TierDegraded)),
			)
			return models.TierDegraded
		}
	case models.VirtLXC:
		// LXC with nesting can work, but usually lacks overlay/bridge
		if !bridgeOK || !overlayOK {
			deployLog.Event("prepare.compat_classification",
				slog.String("virt_type", virtType),
				slog.Bool("unshare_ok", unshareOK),
				slog.Bool("bridge_ok", bridgeOK),
				slog.Bool("overlay_ok", overlayOK),
				slog.String("result", string(models.TierDegraded)),
			)
			return models.TierDegraded
		}
	}

	// If everything works, it's full compatibility
	var result models.CompatibilityTier
	if bridgeOK && overlayOK {
		result = models.TierFull
	} else {
		// Some features missing but unshare works — degraded
		result = models.TierDegraded
	}

	deployLog.Event("prepare.compat_classification",
		slog.String("virt_type", virtType),
		slog.Bool("unshare_ok", unshareOK),
		slog.Bool("bridge_ok", bridgeOK),
		slog.Bool("overlay_ok", overlayOK),
		slog.String("result", string(result)),
	)
	return result
}

type homelabHandoff struct {
	ServerURL        string
	ServerID         string
	RuntimeAgentID   string
	AgentToken       string
	TenantID         string
	OwnerID          string
	StackID          string
	LeaseID          string
	HeartbeatURL     string
	InventoryURL     string
	ChannelBootstrap string
}

func homelabHandoffFromEnv() homelabHandoff {
	return homelabHandoff{
		ServerURL:        strings.TrimRight(strings.TrimSpace(os.Getenv("HOMELAB_SERVER_URL")), "/"),
		ServerID:         strings.TrimSpace(os.Getenv("HOMELAB_SERVER_ID")),
		RuntimeAgentID:   strings.TrimSpace(os.Getenv("HOMELAB_RUNTIME_AGENT_ID")),
		AgentToken:       strings.TrimSpace(os.Getenv("HOMELAB_AGENT_TOKEN")),
		TenantID:         strings.TrimSpace(os.Getenv("HOMELAB_TENANT_ID")),
		OwnerID:          strings.TrimSpace(os.Getenv("HOMELAB_OWNER_ID")),
		StackID:          strings.TrimSpace(os.Getenv("HOMELAB_KIT_DEPLOYMENT_ID")),
		LeaseID:          strings.TrimSpace(os.Getenv("HOMELAB_LEASE_ID")),
		HeartbeatURL:     strings.TrimSpace(os.Getenv("HOMELAB_HEARTBEAT_URL")),
		InventoryURL:     strings.TrimSpace(os.Getenv("HOMELAB_INVENTORY_URL")),
		ChannelBootstrap: strings.TrimSpace(os.Getenv("HOMELAB_CHANNEL_BOOTSTRAP")),
	}
}

func (h homelabHandoff) requested() bool {
	if truthyEnv("HOMELAB_MANAGED") {
		return true
	}
	return h.ServerURL != "" || h.ServerID != "" || h.RuntimeAgentID != "" || h.AgentToken != "" || h.LeaseID != "" || h.HeartbeatURL != "" || h.InventoryURL != ""
}

func truthyEnv(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
