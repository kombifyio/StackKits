package commands

import (
	"bytes"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/kombifyio/stackkits/internal/hostperipheral"
	"github.com/spf13/cobra"
)

type peripheralOptions struct {
	claimsFile                           string
	confirmEmpty, approved, lanReachable bool
}

func newPeripheralCommand() *cobra.Command {
	group := &cobra.Command{
		Use: "peripheral", Short: "Discover local USB devices and manage Zigbee passthrough",
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	}
	group.PersistentFlags().Bool("json", false, "Emit stackkit.command-result/v1 JSON")

	var discovery, checkOptions, releaseOptions peripheralOptions
	list := &cobra.Command{
		Use: "list", Short: "List USB devices, Thread availability and Matter over Wi-Fi eligibility",
		Args: machineAwareNoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return machineAwareCommandError(cmd, discovery.list(cmd))
		},
	}
	list.Flags().BoolVar(&discovery.lanReachable, "lan-reachable", false, "Confirm LAN reachability for Matter over Wi-Fi")
	discovery.addClaimsFlags(list, false)

	zigbee := &cobra.Command{Use: "zigbee", Short: "Manage this workspace's Zigbee coordinator reservations"}
	check := &cobra.Command{
		Use: "health", Short: "Check saved coordinators without changing their reservations",
		Args: machineAwareNoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return machineAwareCommandError(cmd, checkOptions.health(cmd))
		},
	}
	checkOptions.addClaimsFlags(check, true)
	forget := &cobra.Command{
		Use: "release <by-id-path>", Short: "Release a reservation even if the coordinator is disconnected",
		Args: peripheralPathArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			return machineAwareCommandError(cmd, releaseOptions.release(cmd, args[0]))
		},
	}
	forget.Flags().BoolVar(&releaseOptions.approved, "owner-approve", false, "Approve releasing this reservation")
	zigbee.AddCommand(
		newZigbeeBindCommand("assign", "Reserve a coordinator and show its passthrough mapping", hostperipheral.AssignZigbee),
		check,
		newZigbeeBindCommand("rebind", "Approve a changed port for the same coordinator", hostperipheral.RebindZigbee),
		forget,
	)
	group.AddCommand(list, zigbee)
	return group
}

func peripheralPathArg(cmd *cobra.Command, args []string) error {
	return machineAwareCommandError(cmd, cobra.ExactArgs(1)(cmd, args))
}

type zigbeeBind func(context.Context, string, hostperipheral.ZigbeeRequest) (hostperipheral.Assignment, error)

func newZigbeeBindCommand(name, short string, bind zigbeeBind) *cobra.Command {
	var options peripheralOptions
	cmd := &cobra.Command{
		Use: name + " <by-id-path>", Short: short, Args: peripheralPathArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			return machineAwareCommandError(cmd, options.bind(cmd, args[0], bind))
		},
	}
	cmd.Flags().BoolVar(&options.approved, "owner-approve", false, "Approve the coordinator at its current USB port")
	options.addClaimsFlags(cmd, true)
	return cmd
}

func (o *peripheralOptions) addClaimsFlags(cmd *cobra.Command, allowConfirm bool) {
	cmd.Flags().StringVar(&o.claimsFile, "claims-file", "", `Verified integration JSON, e.g. {"claims":[{"owner":"ZHA","serial":"ABC"}],"threadBorderRouter":true} or a claims array`)
	if allowConfirm {
		cmd.Flags().BoolVar(&o.confirmEmpty, "confirm-no-existing-claims", false, "Confirm you checked that no integrations reserve any devices")
		cmd.MarkFlagsMutuallyExclusive("claims-file", "confirm-no-existing-claims")
	}
}

// Re-read the file during the locked assignment check. Keep unknown claims
// nil unless the operator supplied an empty array or explicitly confirmed it.
func (o peripheralOptions) readIntegrations(context.Context) (hostperipheral.Integrations, error) {
	var known hostperipheral.Integrations
	if o.confirmEmpty {
		known.Claims = []hostperipheral.Claim{}
		return known, nil
	}
	if o.claimsFile == "" {
		return known, nil
	}
	raw, err := readPublicationInput(o.claimsFile, 1<<20)
	if err != nil {
		return known, fmt.Errorf("read --claims-file: %w", err)
	}
	var dst any = &known
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) {
		dst = &known.Claims
	}
	if err := jsonv2.Unmarshal(raw, dst, jsonv2.RejectUnknownMembers(true), jsonv2.MatchCaseInsensitiveNames(true)); err != nil {
		return known, fmt.Errorf("invalid --claims-file: %w", err)
	}
	if known.Claims == nil {
		return known, errors.New("--claims-file must include a non-null claims array")
	}
	return known, nil
}

type listedPeripheral struct {
	hostperipheral.Identity
	Product    string                    `json:"product"`
	ObservedAt time.Time                 `json:"observedAt"`
	Capability hostperipheral.Capability `json:"capability"`
	Stage      hostperipheral.Stage      `json:"stage"`
	Duplicate  bool                      `json:"duplicate"`
	Busy       bool                      `json:"busy"`
	Owner      string                    `json:"owner"`
}

func peripheralDevice(d hostperipheral.Device) listedPeripheral {
	return listedPeripheral{
		Identity: d.Identity, Product: d.Product, ObservedAt: d.ObservedAt,
		Capability: d.Capability, Stage: d.Stage, Duplicate: d.Duplicate, Busy: d.Busy, Owner: d.Owner,
	}
}

func (o peripheralOptions) list(cmd *cobra.Command) error {
	inv, err := hostperipheral.Discover(cmd.Context(), hostperipheral.LinuxReader{ReadIntegrations: o.readIntegrations})
	if err != nil {
		return err
	}
	matter := inv.MatterOverWiFiEligible(o.lanReachable)
	if commandRequestsMachineOutput(cmd) {
		devices := make([]listedPeripheral, 0, len(inv.Devices))
		for _, d := range inv.Devices {
			devices = append(devices, peripheralDevice(d))
		}
		return writeCommandResult(cmd, cmd.CommandPath(), map[string]any{
			"devices": devices, "claimsVerified": inv.Claims != nil,
			"threadBorderRouter":     matter.ThreadBorderRouter,
			"matterOverWiFiEligible": matter.Eligible, "requiredUSBAdapters": matter.RequiredUSBAdapters,
		})
	}
	out := cmd.OutOrStdout()
	if inv.Claims == nil {
		fmt.Fprintln(out, "Integration reservations are unknown. Supply --claims-file to check idle owners.")
	}
	if len(inv.Devices) == 0 {
		fmt.Fprintln(out, "No USB peripherals found.")
	}
	for _, d := range inv.Devices {
		fmt.Fprintf(out, "%s:%s %q  %s (%s)\n  by-id=%q serial=%q port=%q node=%q duplicate=%t busy=%t owner=%q\n",
			d.VendorID, d.ProductID, d.Product, d.Capability, d.Stage, d.ByIDPath, d.Serial, d.USBPortPath, d.DeviceNode, d.Duplicate, d.Busy, d.Owner)
	}
	_, err = fmt.Fprintf(out, "Thread border router available: %t\nMatter over Wi-Fi eligible: %t (required USB adapters: %d)\n",
		matter.ThreadBorderRouter, matter.Eligible, matter.RequiredUSBAdapters)
	return err
}

func (o peripheralOptions) bind(cmd *cobra.Command, path string, bind zigbeeBind) error {
	if !o.approved {
		return fmt.Errorf("%w: pass --owner-approve", hostperipheral.ErrConsent)
	}
	if o.claimsFile == "" && !o.confirmEmpty {
		return fmt.Errorf("%w: supply --claims-file or --confirm-no-existing-claims", hostperipheral.ErrUnverifiedOwner)
	}
	reader := hostperipheral.LinuxReader{ReadIntegrations: o.readIntegrations}
	inv, err := hostperipheral.Discover(cmd.Context(), reader)
	if err != nil {
		return err
	}
	for _, d := range inv.Devices {
		if d.ByIDPath != path {
			continue
		}
		assignment, err := bind(cmd.Context(), getWorkDir(), hostperipheral.ZigbeeRequest{
			Identity: d.Identity, OwnerApproved: o.approved, Reader: reader,
		})
		if err != nil {
			return err
		}
		spec := assignment.Passthrough
		if commandRequestsMachineOutput(cmd) {
			return writeCommandResult(cmd, cmd.CommandPath(), map[string]any{
				"id": assignment.ID, "identity": assignment.Identity,
				"passthrough": map[string]string{"hostPath": spec.HostPath, "target": spec.Target},
			})
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s -> %s\n", spec.HostPath, spec.Target)
		return err
	}
	return fmt.Errorf("no USB device found at %q: check stackkit peripheral list", path)
}

func (o peripheralOptions) health(cmd *cobra.Command) error {
	reports, err := hostperipheral.CheckHealth(cmd.Context(), getWorkDir(), hostperipheral.LinuxReader{ReadIntegrations: o.readIntegrations})
	if errors.Is(err, hostperipheral.ErrUnverifiedOwner) {
		return fmt.Errorf("%w: supply --claims-file or --confirm-no-existing-claims", err)
	}
	if err != nil {
		return err
	}
	if commandRequestsMachineOutput(cmd) {
		type report struct {
			ID       string                `json:"id"`
			Status   hostperipheral.Status `json:"status"`
			Observed *listedPeripheral     `json:"observed,omitempty"`
		}
		results := make([]report, len(reports))
		for i, h := range reports {
			results[i] = report{ID: h.ID, Status: h.Status}
			if h.Observed != nil {
				d := peripheralDevice(*h.Observed)
				results[i].Observed = &d
			}
		}
		return writeCommandResult(cmd, cmd.CommandPath(), results)
	}
	out := cmd.OutOrStdout()
	if len(reports) == 0 {
		fmt.Fprintln(out, "No Zigbee coordinators assigned.")
	}
	for _, h := range reports {
		fmt.Fprintf(out, "%s  %s\n", h.ID, h.Status)
		if h.Status == hostperipheral.PortChanged {
			fmt.Fprintln(out, "  Reservation unchanged. Check the new port before approving a rebind.")
		}
	}
	return nil
}

func (o peripheralOptions) release(cmd *cobra.Command, path string) error {
	if !o.approved {
		return fmt.Errorf("%w: pass --owner-approve", hostperipheral.ErrConsent)
	}
	if err := hostperipheral.ReleaseAssignment(cmd.Context(), getWorkDir(), path, o.approved); err != nil {
		return err
	}
	const note = "Other integrations and Home Assistant configuration are unchanged."
	if commandRequestsMachineOutput(cmd) {
		return writeCommandResult(cmd, cmd.CommandPath(), map[string]string{"released": path, "message": note})
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "Released %s. %s\n", path, note)
	return err
}
