package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/hostpreflight"
	"github.com/kombifyio/stackkits/internal/hostsecurity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/productkits"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/spf13/cobra"
)

// ExitCodeHostSecurityDrift and ExitCodeHostSecurityUnknown are returned by
// `host security verify --fail-on-drift`, so a script can tell a drifted host
// from one whose state could not be established. They are opt-in: by default a
// verification that produced evidence exits 0 and the evidence carries the
// verdict.
const (
	ExitCodeHostSecurityDrift   = 5
	ExitCodeHostSecurityUnknown = 6
)

// observeHostSecurity observes this node and judges it against the baseline.
// It is a variable so a test can supply a canned observation instead of the
// real node.
var observeHostSecurity = func(ctx context.Context, options hostsecurity.Options) hostsecurity.Evidence {
	return hostsecurity.Engine{Host: hostsecurity.LocalHost{}}.Verify(ctx, options)
}

type hostSecurityFlags struct {
	json              bool
	kit               string
	siteKind          string
	mode              string
	freshness         time.Duration
	exceptions        string
	resolvedPlan      string
	localNode         string
	declaredPorts     []string
	managementSources []string
	hostNames         []string
	noRecord          bool
	failOnDrift       bool
	driftScope        string
	apply             bool
	controls          []string
}

func newHostSecurityCommand() *cobra.Command {
	security := &cobra.Command{
		Use:   "security",
		Short: "Verify and repair the host security baseline with versioned evidence",
		Long: `Observe this node against the StackKits host security baseline, and restore what
drifted without cutting the management path.

'verify' changes nothing but this: it creates the empty runtime folder of sshd
(/run/sshd) if it is missing. It produces stackkit.host-security-evidence/v1
for the firewall, sshd, brute-force protection, automatic and pending security
updates, reboot state, kernel parameters, exposed listeners and certificate
expiry, and for the SSH CA trust and host certificate delivered to this node
('host ssh apply') once they are recorded. Every control is compliant, drifted, unknown or an owner-approved
exception, and the evidence expires: a stale observation is unknown, and an
unknown control never counts as compliant.

It works on its own (Standard Mode, no account) and through the pinned CLI when
Homelab manages the deployment (--mode advanced).`,
	}
	security.AddCommand(newHostSecurityVerifyCommand(), newHostSecurityStatusCommand(), newHostSecurityRepairCommand(), newHostSecurityNetworkCommand(), newHostSecurityConfirmAccessCommand())
	return security
}

func bindHostSecurityFlags(cmd *cobra.Command, flags *hostSecurityFlags) {
	cmd.Flags().BoolVar(&flags.json, "json", false, "Emit the result as machine-readable JSON")
	cmd.Flags().StringVar(&flags.kit, "kit", "", "Kit slug to record (default: the kit of the workspace StackSpec)")
	cmd.Flags().StringVar(&flags.siteKind, "site-kind", "", "Site kind of this host: home or cloud (default: inferred from the kit, and for modern-homelab from the node this workspace is bound to)")
	cmd.Flags().StringVar(&flags.mode, "mode", string(hostsecurity.ModeStandard), "Lifecycle mode to record: standard, or advanced when Homelab manages this deployment")
	cmd.Flags().DurationVar(&flags.freshness, "freshness", hostsecurity.DefaultFreshness, "How long the evidence may be relied on before it expires (1m to 24h)")
	cmd.Flags().StringVar(&flags.exceptions, "exceptions", hostsecurity.DefaultExceptionsPath, "Owner-controlled exceptions file (each exception needs an owner and an expiry)")
	cmd.Flags().StringVar(&flags.resolvedPlan, "resolved-plan", "", "Verified canonical ResolvedPlan whose declared listeners to judge exposure against")
	cmd.Flags().StringVar(&flags.localNode, "local-node", "", "Exact local Node in the supplied ResolvedPlan")
	cmd.Flags().StringArrayVar(&flags.declaredPorts, "declared-port", nil, "Declared service port as tcp/443 or udp/5353 (repeatable)")
	cmd.Flags().StringArrayVar(&flags.managementSources, "management-source", nil, "Network that must always reach ssh, as a CIDR (repeatable)")
	cmd.Flags().StringArrayVar(&flags.hostNames, "host-name", nil, "Name the delivered SSH host certificate must carry (repeatable; default: the system hostname)")
}

func bindFailOnDriftFlags(cmd *cobra.Command, flags *hostSecurityFlags) {
	cmd.Flags().BoolVar(&flags.failOnDrift, "fail-on-drift", false, "Exit 5 when the host is drifted and 6 when its state is unknown")
	cmd.Flags().StringVar(&flags.driftScope, "drift-scope", string(hostsecurity.ScopeAll),
		"Controls that decide --fail-on-drift: all, or enforced (only the controls the baseline itself enforces; patch lag, pending reboot, exposure and certificates are still observed and reported)")
}

func (flags hostSecurityFlags) failOnDriftScope() (hostsecurity.Scope, error) {
	scope, err := hostsecurity.ParseScope(flags.driftScope)
	if err != nil {
		return "", fmt.Errorf("--drift-scope: %w", err)
	}
	return scope, nil
}

func (flags hostSecurityFlags) options(workspace string, allowWorkspacePlanDiscovery bool) (hostsecurity.Options, error) {
	mode := hostsecurity.Mode(strings.ToLower(strings.TrimSpace(flags.mode)))
	if mode != hostsecurity.ModeStandard && mode != hostsecurity.ModeAdvanced {
		return hostsecurity.Options{}, fmt.Errorf("--mode must be standard or advanced, not %q", flags.mode)
	}
	kit := strings.TrimSpace(flags.kit)
	if kit == "" {
		kit = workspaceKitSlug(workspace)
	}
	site := hostsecurity.SiteUnknown
	switch strings.ToLower(strings.TrimSpace(flags.siteKind)) {
	case "":
		switch kit {
		case "basement-kit":
			site = hostsecurity.SiteHome
		case "cloud-kit":
			site = hostsecurity.SiteCloud
		case productkits.Modern:
			site = boundSiteKind(workspace, flags.localNode)
		}
	case "home":
		site = hostsecurity.SiteHome
	case "cloud":
		site = hostsecurity.SiteCloud
	default:
		return hostsecurity.Options{}, fmt.Errorf("--site-kind must be home or cloud, not %q", flags.siteKind)
	}
	options := hostsecurity.Options{
		Kit: kit, Mode: mode, SiteKind: site, Freshness: flags.freshness,
		ExceptionsPath: flags.exceptions, WorkspaceRoot: workspace,
		SSHAccess: sshAccessState(workspace, flags.hostNames),
	}
	for _, raw := range flags.managementSources {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(raw))
		if err != nil {
			return hostsecurity.Options{}, fmt.Errorf("--management-source %q is not a CIDR: %w", raw, err)
		}
		if prefix.Bits() == 0 {
			return hostsecurity.Options{}, fmt.Errorf("--management-source %q would admit every address", raw)
		}
		options.ManagementSources = append(options.ManagementSources, prefix.Masked())
	}
	if flags.resolvedPlan != "" {
		request, planKit, err := hostPreflightPlanRequest(workspace, flags.resolvedPlan, flags.localNode)
		if err != nil {
			return hostsecurity.Options{}, fmt.Errorf("read the declared listeners of the resolved plan: %w", err)
		}
		applyHostSecurityPlanListeners(&options, request, planKit)
	} else if allowWorkspacePlanDiscovery && len(flags.declaredPorts) == 0 && strings.TrimSpace(workspace) != "" {
		if request, planKit, ok := discoverWorkspaceHostSecurityPlan(workspace, flags.localNode); ok {
			applyHostSecurityPlanListeners(&options, request, planKit)
		}
	}
	for _, raw := range flags.declaredPorts {
		transport, port, err := parseDeclaredPort(raw)
		if err != nil {
			return hostsecurity.Options{}, err
		}
		if options.DeclaredListeners == nil {
			options.DeclaredListeners = []hostsecurity.Listener{}
			options.DeclaredAuthority = "--declared-port"
		}
		options.DeclaredListeners = append(options.DeclaredListeners, hostsecurity.Listener{Transport: transport, Port: port})
	}
	return options, nil
}

func applyHostSecurityPlanListeners(options *hostsecurity.Options, request hostpreflight.ObserveRequest, planKit string) {
	options.NodeRef, options.PlanHash = request.NodeRef, request.PlanHash
	options.DeclaredAuthority = "resolved plan " + request.PlanHash
	options.DeclaredListeners = []hostsecurity.Listener{}
	for _, listener := range request.RequiredListeners {
		// A loopback listener declares nothing beyond loopback: another
		// process on the same port there is undeclared, and the firewall
		// has no port to open.
		if bind, err := netip.ParseAddr(listener.BindAddress); err == nil && bind.IsLoopback() {
			continue
		}
		options.DeclaredListeners = append(options.DeclaredListeners, hostsecurity.Listener{Transport: listener.Transport, Port: listener.Port})
	}
	if options.Kit == "" {
		options.Kit = planKit
	}
}

// discoverWorkspaceHostSecurityPlan locates and cryptographically verifies the
// workspace's applied canonical ResolvedPlan during `host security verify`
// when --resolved-plan and --declared-port were omitted, so the home's own
// router, LAN DNS and enrollment listeners (e.g. 443, 80, 53, 9443) are judged
// as declared rather than reported as undeclared listeners. Only plans bound
// to a verified signed Apply result are admitted; unapplied drafts are ignored.
func discoverWorkspaceHostSecurityPlan(workspace, localNode string) (hostpreflight.ObserveRequest, string, bool) {
	var candidates []string
	if outputRoot, err := historicalGenerationOutputRoot(workspace, specFile); err == nil && strings.TrimSpace(outputRoot) != "" {
		candidates = append(candidates, filepath.Join(outputRoot, ".stackkit", "resolved-plan.json"))
	}
	for _, fallback := range []string{
		filepath.Join("deploy", ".stackkit", "resolved-plan.json"),
		filepath.Join(".stackkit", "resolved-plan.json"),
	} {
		duplicate := false
		for _, existing := range candidates {
			if existing == fallback {
				duplicate = true
				break
			}
		}
		if !duplicate {
			candidates = append(candidates, fallback)
		}
	}
	planPath := ""
	for _, candidate := range candidates {
		resolved := resolvePathFromWorkDir(workspace, candidate)
		info, err := os.Stat(resolved)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if err := verifyAppliedWorkspaceHostSecurityPlan(workspace, resolved); err != nil {
			continue
		}
		planPath = resolved
		break
	}
	if planPath == "" {
		return hostpreflight.ObserveRequest{}, "", false
	}
	nodeRef := strings.TrimSpace(localNode)
	if nodeRef == "" {
		if owner, err := localevidence.LoadOwnerCustody(workspace); err == nil && strings.TrimSpace(owner.Binding.NodeRef) != "" {
			nodeRef = strings.TrimSpace(owner.Binding.NodeRef)
		} else if signer, err := localevidence.LoadLocalSigner(workspace); err == nil && strings.TrimSpace(signer.Binding.NodeRef) != "" {
			nodeRef = strings.TrimSpace(signer.Binding.NodeRef)
		}
	}
	if nodeRef == "" {
		if path, _, _, err := config.NewLoader(workspace).ResolveStackSpecPathForRead(specFile); err == nil {
			if raw, readErr := os.ReadFile(path); readErr == nil { // #nosec G304 -- This reads the local workspace StackSpec selected by the shared loader.
				if ref, _, invErr := localInventoryNode(workspace, raw, architectureV2ExecutionCLIOptions{}); invErr == nil {
					nodeRef = strings.TrimSpace(ref)
				}
			}
		}
	}
	if nodeRef == "" {
		nodeRef = singleEnabledPlanNodeRef(planPath)
	}
	if nodeRef == "" {
		return hostpreflight.ObserveRequest{}, "", false
	}
	request, planKit, err := hostPreflightPlanRequest(workspace, planPath, nodeRef)
	if err != nil {
		return hostpreflight.ObserveRequest{}, "", false
	}
	return request, planKit, true
}

func verifyAppliedWorkspaceHostSecurityPlan(workspace, planPath string) error {
	gate := newArchitectureV2ExecutionGate()
	authority, err := gate.newAuthority()
	if err != nil {
		return err
	}
	if closer, ok := authority.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}
	plan, err := authority.ReadCanonicalPlan(planPath)
	if err != nil {
		return err
	}
	_, manifestPath, receiptPath := plan.MetadataPaths(workspace)
	manifest, err := generationartifact.ReadManifest(manifestPath)
	if err != nil {
		return err
	}
	receipt, err := generationartifact.ReadReceipt(receiptPath)
	if err != nil {
		return err
	}
	verifyRaw, err := newArchitectureV2ProductVerifyAuthority(workspace, architectureV2ExecutionCLIOptions{})
	if err != nil {
		return err
	}
	if closer, ok := verifyRaw.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}
	verifyAuthority, ok := verifyRaw.(architectureV2ProductVerifyAuthority)
	if !ok {
		return errors.New("Architecture v2 Apply verifier is unavailable")
	}
	_, err = readCurrentArchitectureV2ApplyResult(workspace, plan.Binding(), func(data []byte) (architecturev2.VerifiedApplyResult, error) {
		return verifyAuthority.VerifyProductApplyResult(architecturev2.ProductApplyResultVerificationInput{
			Plan: plan, Manifest: manifest, Receipt: receipt, Versions: gate.versions, Result: data,
		})
	})
	return err
}

func singleEnabledPlanNodeRef(planPath string) string {
	file, err := os.Open(planPath) // #nosec G304 -- Verified local workspace resolved-plan.json candidate.
	if err != nil {
		return ""
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, (32<<20)+1))
	if err != nil || len(raw) > 32<<20 {
		return ""
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return ""
	}
	verified, err := service.VerifyCanonicalPlan(raw)
	if err != nil {
		return ""
	}
	plan, err := resolvedplan.DecodeCanonicalPlan(verified.Canonical())
	if err != nil {
		return ""
	}
	nodesRaw, err := json.Marshal(plan["nodes"])
	if err != nil {
		return ""
	}
	var nodes []struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.Unmarshal(nodesRaw, &nodes); err != nil {
		return ""
	}
	enabledID := ""
	for _, node := range nodes {
		if !node.Enabled || strings.TrimSpace(node.ID) == "" {
			continue
		}
		if enabledID != "" {
			return ""
		}
		enabledID = node.ID
	}
	return enabledID
}

// boundSiteKind names the site of the node this workspace is bound to. The two
// servers of a Modern Homelab share one kit and one StackSpec, so only the
// binding in local custody tells them apart. Without it every site-specific
// control is unknown and the host stack fails each drift check.
func boundSiteKind(workspace, localNode string) hostsecurity.SiteKind {
	path, _, _, err := config.NewLoader(workspace).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return hostsecurity.SiteUnknown
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- This reads the local workspace StackSpec selected by the shared loader.
	if err != nil {
		return hostsecurity.SiteUnknown
	}
	_, kind, err := localInventoryNode(workspace, raw, architectureV2ExecutionCLIOptions{localNodeRef: localNode})
	if err != nil {
		return hostsecurity.SiteUnknown
	}
	switch site := hostsecurity.SiteKind(kind); site {
	case hostsecurity.SiteHome, hostsecurity.SiteCloud:
		return site
	}
	return hostsecurity.SiteUnknown
}

func parseDeclaredPort(raw string) (string, int, error) {
	transport, port, found := strings.Cut(strings.ToLower(strings.TrimSpace(raw)), "/")
	number, err := strconv.Atoi(port)
	if !found || (transport != "tcp" && transport != "udp") || err != nil || number < 1 || number > 65535 {
		return "", 0, fmt.Errorf("--declared-port %q must look like tcp/443 or udp/5353", raw)
	}
	return transport, number, nil
}

func newHostSecurityVerifyCommand() *cobra.Command {
	flags := &hostSecurityFlags{}
	cmd := &cobra.Command{
		Use:   "verify",
		Short: "Observe the host security baseline and write versioned evidence",
		Long: `Observe every baseline control on this node and produce
stackkit.host-security-evidence/v1. Nothing on the host is changed, except that
the empty runtime folder of sshd (/run/sshd) is created if it is missing.

Most controls need root to be observed; one that cannot be observed is reported
unknown with the reason, not as a failure. The evidence is written to
.stackkit/host-security-evidence.json in the workspace unless --no-record is
given, and it expires after --freshness.`,
		Example: `  # Verify this host and record the evidence
  sudo stackkit host security verify

  # Machine-readable, advanced mode, exit non-zero on any drifted control
  sudo stackkit host security verify --mode advanced --json --fail-on-drift

  # What the Homelab host pre-step runs: only the controls the baseline
  # enforces decide the exit code; patch lag, pending reboot, exposure and
  # certificates are still observed and reported
  sudo stackkit host security verify --mode advanced --json --fail-on-drift --drift-scope enforced

  # Judge exposure against the ports the verified plan declares
  sudo stackkit host security verify --resolved-plan plan.json --local-node node-1`,
		Args: machineAwareNoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			workspace := getWorkDir()
			options, err := flags.options(workspace, true)
			if err != nil {
				return machineAwareCommandError(cmd, err)
			}
			if _, err := flags.failOnDriftScope(); err != nil {
				return machineAwareCommandError(cmd, err)
			}
			engine := hostsecurity.Engine{Host: hostsecurity.LocalHost{}}
			evidence := observeHostSecurity(cmd.Context(), options)
			if !flags.noRecord {
				if path, saveErr := engine.SaveEvidence(workspace, evidence); saveErr != nil {
					evidence.Notices = append(evidence.Notices, "evidence was not recorded locally: "+saveErr.Error())
				} else {
					printVerbose("evidence written to %s", path)
				}
			}
			return finishHostSecurityEvidence(cmd, flags, evidence)
		},
	}
	bindHostSecurityFlags(cmd, flags)
	cmd.Flags().BoolVar(&flags.noRecord, "no-record", false, "Do not write the evidence under .stackkit/")
	bindFailOnDriftFlags(cmd, flags)
	return cmd
}

func newHostSecurityStatusCommand() *cobra.Command {
	flags := &hostSecurityFlags{}
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Read the stored evidence as it stands now, without observing the host",
		Long: `Read the evidence 'verify' last recorded in this workspace and judge it at the
current time. Evidence past its freshness budget is unknown: an old observation
proves nothing about the host now.`,
		Args: machineAwareNoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := flags.failOnDriftScope(); err != nil {
				return machineAwareCommandError(cmd, err)
			}
			engine := hostsecurity.Engine{Host: hostsecurity.LocalHost{}}
			stored, err := engine.LoadEvidence(getWorkDir())
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					err = errors.New("no host security evidence is recorded in this workspace; run 'stackkit host security verify'")
				}
				return machineAwareCommandError(cmd, err)
			}
			return finishHostSecurityEvidence(cmd, flags, stored.AtTime(engine.Host.Now()))
		},
	}
	cmd.Flags().BoolVar(&flags.json, "json", false, "Emit the evidence as machine-readable JSON")
	bindFailOnDriftFlags(cmd, flags)
	return cmd
}

func finishHostSecurityEvidence(cmd *cobra.Command, flags *hostSecurityFlags, evidence hostsecurity.Evidence) error {
	if flags.json {
		if err := writeCommandResultStatus(cmd, cmd.CommandPath(), "success", evidence); err != nil {
			return err
		}
	} else if !humanOutputSuppressed() {
		printHostSecurityEvidence(evidence)
	}
	if !flags.failOnDrift {
		return nil
	}
	scope, err := flags.failOnDriftScope()
	if err != nil {
		return machineAwareCommandError(cmd, err)
	}
	drifted, unknown := "host security baseline is drifted", "host security baseline state is unknown"
	if scope == hostsecurity.ScopeEnforced {
		drifted, unknown = "an enforced host security control is drifted", "the state of an enforced host security control is unknown"
	}
	switch evidence.OverallFor(scope) {
	case hostsecurity.StateDrifted:
		return &exitCodeError{code: ExitCodeHostSecurityDrift, err: errors.New(drifted)}
	case hostsecurity.StateUnknown:
		return &exitCodeError{code: ExitCodeHostSecurityUnknown, err: errors.New(unknown)}
	}
	return nil
}

func printHostSecurityEvidence(evidence hostsecurity.Evidence) {
	for _, control := range evidence.Controls {
		line := fmt.Sprintf("%s: %s", control.ID, control.Observed)
		switch control.State {
		case hostsecurity.StateCompliant:
			printVerbose("%s", line)
		case hostsecurity.StateException:
			printWarning("%s (exception by %s until %s)", line, control.Exception.Owner, control.Exception.ExpiresAt.Format(time.RFC3339))
		case hostsecurity.StateDrifted:
			printError("%s: %s", line, control.Reason)
			if control.Remediation.Action != "" {
				printInfo("  %s", control.Remediation.Action)
			}
		default:
			printWarning("%s: unknown: %s", control.ID, control.Reason)
		}
	}
	for _, notice := range evidence.Notices {
		printInfo("%s", notice)
	}
	summary := fmt.Sprintf("Host security baseline %s is %s (observed %s, expires %s)",
		evidence.BaselineVersion, evidence.Overall, evidence.ObservedAt.Format(time.RFC3339), evidence.ExpiresAt.Format(time.RFC3339))
	switch evidence.Overall {
	case hostsecurity.StateCompliant:
		printSuccess("%s", summary)
	case hostsecurity.StateDrifted:
		printError("%s", summary)
	default:
		printWarning("%s", summary)
	}
}

func newHostSecurityRepairCommand() *cobra.Command {
	flags := &hostSecurityFlags{}
	cmd := &cobra.Command{
		Use:   "repair",
		Short: "Restore drifted baseline controls without cutting the management path",
		Long: `Plan, or with --apply carry out, the restoration of drifted controls.

Without --apply nothing is changed, except that the empty runtime folder of sshd
(/run/sshd) is created if it is missing: the command measures the host and prints
what each repair would do. With --apply only the named (--control) or drifted
controls are touched, and every change is checked first:

  - the firewall always keeps admitting the ssh sessions in use and every
    --management-source on every sshd port, and a policy that would not is
    refused before it is loaded;
  - password logins, root's included, are disabled only after the account in
    use signed in to this server with its own SSH key in the last two hours and
    that key still works; until then they stay on, the step is refused with
    reason no_authorized_key and the rest of the baseline is still repaired. The previous sshd and
    firewall configuration is restored if the new one does not validate or does
    not take effect;
  - fail2ban never bans the management path.

A control that cannot be observed, or that the owner approved an exception for,
is not touched. A Cloud site's firewall and root login are restored by 'stackkit
apply'; there, switching passwords off also ends root's sign-in, or leaves it to
the key when that is the login in use. Each step records the control before and
after, and a repeated repair of a compliant control changes nothing.`,
		Example: `  # See what would be repaired
  sudo stackkit host security repair --site-kind home

  # Restore only the firewall, keeping a jump host reachable
  sudo stackkit host security repair --apply --control firewall.default_inbound --management-source 198.51.100.0/24`,
		Args: machineAwareNoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			workspace := getWorkDir()
			options, err := flags.options(workspace, false)
			if err != nil {
				return machineAwareCommandError(cmd, err)
			}
			engine := hostsecurity.Engine{Host: hostsecurity.LocalHost{}}
			report := engine.Repair(cmd.Context(), hostsecurity.RepairOptions{Options: options, Controls: flags.controls, Apply: flags.apply})
			if flags.apply && report.After != nil {
				if err := settleSSHAccessCleanup(workspace, report); err != nil {
					report.After.Notices = append(report.After.Notices, "the completed SSH access cleanup was not recorded: "+err.Error())
				}
			}
			if flags.apply && report.After != nil && !flags.noRecord {
				if _, saveErr := engine.SaveEvidence(workspace, *report.After); saveErr != nil {
					report.After.Notices = append(report.After.Notices, "evidence was not recorded locally: "+saveErr.Error())
				}
			}
			return finishHostSecurityRepair(cmd, flags, report)
		},
	}
	bindHostSecurityFlags(cmd, flags)
	cmd.Flags().BoolVar(&flags.apply, "apply", false, "Carry out the repair; without it the command only plans")
	cmd.Flags().StringArrayVar(&flags.controls, "control", nil, "Restrict the repair to this control ID (repeatable)")
	cmd.Flags().BoolVar(&flags.noRecord, "no-record", false, "Do not write the post-repair evidence under .stackkit/")
	return cmd
}

func newHostSecurityConfirmAccessCommand() *cobra.Command {
	var approval string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "confirm-access",
		Short: "Confirm that you can sign in to this server without kombify",
		Long: `Confirm, before the first home setup of a server that already runs your own
applications, that you can still sign in without kombify.

Run it with sudo in an ssh session you opened with your own SSH key. It checks
that sshd accepted this login in the last two hours and would accept it again,
and records it on this server for the one approval kombify shows. It changes no
account, key, sshd setting or firewall, and prints none of them. Until the first
firewall is installed, StackKits installs none that would cut this login.`,
		Example: `  sudo stackkit host security confirm-access --approval sha256:<digest shown by kombify>`,
		Args:    machineAwareNoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := (hostsecurity.Engine{Host: hostsecurity.LocalHost{}}).ConfirmOwnAccess(cmd.Context(), strings.TrimSpace(approval)); err != nil {
				return machineAwareCommandError(cmd, err)
			}
			if asJSON {
				return writeCommandResultStatus(cmd, cmd.CommandPath(), "success", map[string]string{"approval": strings.TrimSpace(approval)})
			}
			if !humanOutputSuppressed() {
				printSuccess("Your own login is confirmed for this setup. Go back to kombify to continue.")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&approval, "approval", "", "Digest of the approval kombify shows for this setup")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit the result as machine-readable JSON")
	return cmd
}

func finishHostSecurityRepair(cmd *cobra.Command, flags *hostSecurityFlags, report hostsecurity.RepairReport) error {
	status := "success"
	var runErr error
	switch report.Outcome {
	case hostsecurity.OutcomeBlocked:
		status = "denied"
		runErr = &exitCodeError{code: ExitCodeHostBlocked, err: errors.New("host security repair was refused for at least one control; the refused change was not made")}
	case hostsecurity.OutcomeFailed:
		status = "failed"
		runErr = errors.New("host security repair failed for at least one control")
	}
	if flags.json {
		if err := writeCommandResultStatus(cmd, cmd.CommandPath(), status, report); err != nil {
			return errors.Join(runErr, err)
		}
		return runErr
	}
	if !humanOutputSuppressed() {
		printHostSecurityRepair(report)
	}
	return runErr
}

func printHostSecurityRepair(report hostsecurity.RepairReport) {
	if len(report.Management.SessionPeers) > 0 || len(report.Management.ManagementSources) > 0 {
		printInfo("Management path kept open: ssh ports %v, sessions %v, sources %v",
			report.Management.SSHPorts, report.Management.SessionPeers, report.Management.ManagementSources)
	}
	for _, notice := range report.Notices {
		printInfo("%s", notice)
	}
	for _, step := range report.Steps {
		switch step.Status {
		case hostsecurity.StepApplied:
			printSuccess("%s repaired", step.Control)
		case hostsecurity.StepPlanned:
			printInfo("%s would be repaired:", step.Control)
			for _, change := range step.Changes {
				printInfo("    %s", change)
			}
		case hostsecurity.StepNoop:
			printInfo("%s: %s", step.Control, step.Summary)
		case hostsecurity.StepManual:
			printWarning("%s needs a manual step: %s", step.Control, step.Summary)
		case hostsecurity.StepBlocked:
			printError("%s refused: %s", step.Control, step.Reason)
		case hostsecurity.StepFailed:
			printError("%s failed: %s", step.Control, step.Reason)
		}
	}
	switch report.Outcome {
	case hostsecurity.OutcomeNothingToDo:
		printSuccess("Nothing to repair")
	case hostsecurity.OutcomePlanned:
		printInfo("Nothing was changed. Carry this out with: stackkit host security repair --apply")
	}
}
