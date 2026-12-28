package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/hostconformance"
	"github.com/kombifyio/stackkits/internal/hostpreflight"
	"github.com/kombifyio/stackkits/internal/productkits"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// ExitCodeHostBlocked is returned when host admission refused to mutate the
// target. It is distinct from a general failure so an installer or orchestrator
// can tell "this device cannot run the kit" from "the rollout broke".
const ExitCodeHostBlocked = 3

// exitCodeError carries a process exit code alongside the failure.
type exitCodeError struct {
	code int
	err  error
}

func (e *exitCodeError) Error() string { return e.err.Error() }

func (e *exitCodeError) Unwrap() error { return e.err }

// ExitCode reports the process exit code an Execute error should produce.
// An error without an explicit code is an ordinary failure.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var coded *exitCodeError
	if errors.As(err, &coded) {
		return coded.code
	}
	return 1
}

// resolveHostPreflightPolicy reads the requested admission policy, preferring an
// explicit flag over the environment.
func resolveHostPreflightPolicy(requested string) (hostpreflight.Policy, error) {
	value := strings.TrimSpace(requested)
	if value == "" {
		value = strings.TrimSpace(os.Getenv("STACKKIT_PREFLIGHT"))
	}
	if value == "" {
		return hostpreflight.PolicyWarn, nil
	}
	if !hostpreflight.ValidPolicy(value) {
		return "", fmt.Errorf("unsupported preflight policy %q (want strict, warn, or skip)", value)
	}
	return hostpreflight.Policy(value), nil
}

// evaluateHostPreflight measures this host against the floor the named kit
// declares in the embedded authority when that floor belongs to the compatible
// v2alpha1 surface. Native v2alpha2 module demand stays out of this general
// report; an unknown kit still yields the runtime checks.
func evaluateHostPreflight(ctx context.Context, workspace, kitSlug string, policy hostpreflight.Policy) hostpreflight.Report {
	return evaluateHostPreflightForRequest(ctx, workspace, kitSlug, policy, hostpreflight.ObserveRequest{WorkspacePath: workspace})
}

func evaluateHostPreflightForRequest(ctx context.Context, workspace, kitSlug string, policy hostpreflight.Policy, request hostpreflight.ObserveRequest) hostpreflight.Report {
	if policy == hostpreflight.PolicySkip {
		if request.RequiredListeners == nil {
			return hostpreflight.Evaluate(hostpreflight.Facts{}, hostpreflight.Requirements{}, kitSlug, policy)
		}
		return hostpreflight.EvaluateListenerAdmission(ctx, request, kitSlug)
	}
	requirements := hostpreflight.Requirements{}
	nativeModuleProfiles := hostPreflightUsesNativeModuleProfiles(workspace)
	if !nativeModuleProfiles && strings.TrimSpace(kitSlug) != "" {
		if definition, err := architecturev2.EmbeddedKitDefinition(kitSlug); err == nil {
			requirements = hostpreflight.RequirementsFromDefinitionForTier(definition, hostPreflightComputeTier(workspace))
		}
	}
	requirements.Accelerators = hostPreflightAcceleratorRequirements(workspace)
	requirements.SandboxRuntimes = hostPreflightSandboxRuntimeRequirements(workspace)
	requirements.HostKernelCapabilities = hostPreflightHostKernelCapabilityRequirements(workspace)
	request.ObserveAccelerators = len(requirements.Accelerators) > 0
	facts := hostpreflight.Observe(ctx, request)
	report := hostpreflight.Evaluate(facts, requirements, kitSlug, policy)
	for i := range report.Checks {
		check := &report.Checks[i]
		if check.ID == "kernel-namespaces" && check.Status == hostpreflight.StatusUnknown {
			detail, _ := actionableerror.Diagnostic("namespace_probe_unverified")
			check.FailureClass, check.Summary, check.Remediation = detail.ReasonCode, detail.Message, detail.UserGuidance
		}
	}
	return report
}

// refuseUnqualifiedAcceleratorHost refuses a local Apply before the plan is
// resolved when a selected accelerator profile has no qualifying GPU, driver
// or VRAM on this host. The compiler would block the same plan with a bare
// runtime-capacity-unsatisfied readiness code; this says what to do instead.
func refuseUnqualifiedAcceleratorHost(ctx context.Context, workspace string, rawSpec []byte, options architectureV2ExecutionCLIOptions) error {
	if strings.TrimSpace(options.inventoryPath) != "" || architectureV2WorkspaceIsMember(workspace) {
		return nil
	}
	policy, err := resolveHostPreflightPolicy(options.preflightPolicy)
	if err != nil || policy == hostpreflight.PolicySkip {
		return nil
	}
	requirements := acceleratorRequirementsFromSpec(rawSpec)
	if len(requirements) == 0 {
		return nil
	}
	check := hostpreflight.CheckAcceleratorDevices(hostconformance.ObserveAccelerators(ctx, nil), requirements)
	if check.Status != hostpreflight.StatusBlocked {
		return nil
	}
	return &exitCodeError{code: ExitCodeHostBlocked, err: fmt.Errorf(
		"%s: %s; nothing was applied. %s", check.ID, check.Summary, strings.Join(check.Remediation, " "),
	)}
}

// refuseUnpreparedSandboxHost refuses a local Apply before the plan is
// resolved when a selected component runs under a sandbox runtime (gVisor)
// that this host's Docker daemon has not registered. The compiler would block
// the same plan with a bare runtime-capacity-unsatisfied readiness code; this
// names the fix. An unobservable daemon is left to preflight and admission.
func refuseUnpreparedSandboxHost(ctx context.Context, workspace string, rawSpec []byte, options architectureV2ExecutionCLIOptions) error {
	if strings.TrimSpace(options.inventoryPath) != "" || architectureV2WorkspaceIsMember(workspace) {
		return nil
	}
	policy, err := resolveHostPreflightPolicy(options.preflightPolicy)
	if err != nil || policy == hostpreflight.PolicySkip {
		return nil
	}
	requirements := sandboxRuntimeRequirementsFromSpec(rawSpec)
	if len(requirements) == 0 {
		return nil
	}
	registered := hostconformance.ObserveContainerRuntimes(ctx, nil)
	if registered.Runtimes == nil {
		return nil
	}
	check := hostpreflight.CheckSandboxRuntimeRegistered(registered, requirements)
	if check.Status != hostpreflight.StatusBlocked {
		return nil
	}
	return &exitCodeError{code: ExitCodeHostBlocked, err: fmt.Errorf(
		"%s: %s; nothing was applied. %s", check.ID, check.Summary, strings.Join(check.Remediation, " "),
	)}
}

// refuseUnpreparedHostKernelCapabilities refuses a local Apply before plan
// resolution when a selected KVM-gated test emulator (Redroid, dockur/windows)
// requires Linux /dev/kvm or Android binder/ashmem that this host lacks.
func refuseUnpreparedHostKernelCapabilities(_ context.Context, workspace string, rawSpec []byte, options architectureV2ExecutionCLIOptions) error {
	if strings.TrimSpace(options.inventoryPath) != "" || architectureV2WorkspaceIsMember(workspace) {
		return nil
	}
	policy, err := resolveHostPreflightPolicy(options.preflightPolicy)
	if err != nil || policy == hostpreflight.PolicySkip {
		return nil
	}
	requirements := hostKernelCapabilityRequirementsFromSpec(rawSpec)
	if len(requirements) == 0 {
		return nil
	}
	release := ""
	if raw, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		release = strings.TrimSpace(string(raw))
	}
	checks := hostpreflight.CheckHostKernelCapabilitiesAvailable(runtime.GOOS, hostconformance.ObserveKVMHostFacts(release), requirements)
	for _, check := range checks {
		if check.Status == hostpreflight.StatusBlocked {
			return &exitCodeError{code: ExitCodeHostBlocked, err: fmt.Errorf(
				"%s: %s; nothing was applied. %s", check.ID, check.Summary, strings.Join(check.Remediation, " "),
			)}
		}
	}
	return nil
}

func hostPreflightHostKernelCapabilityRequirements(workspace string) []hostpreflight.HostKernelCapabilityRequirement {
	loaded, err := config.NewLoader(workspace).ReadStackSpecDocument(specFile)
	if err != nil {
		return nil
	}
	return hostKernelCapabilityRequirementsFromSpec(loaded.Document.Raw)
}

func hostKernelCapabilityRequirementsFromSpec(rawSpec []byte) []hostpreflight.HostKernelCapabilityRequirement {
	var view struct {
		Modules map[string]struct {
			Enabled *bool `yaml:"enabled"`
		} `yaml:"modules"`
	}
	if err := yaml.Unmarshal(rawSpec, &view); err != nil {
		return nil
	}
	var result []hostpreflight.HostKernelCapabilityRequirement
	for moduleID, intent := range view.Modules {
		if intent.Enabled != nil && !*intent.Enabled {
			continue
		}
		module, err := architecturev2.EmbeddedCatalogModule(moduleID)
		if err != nil {
			continue
		}
		result = append(result, hostpreflight.HostKernelCapabilityRequirementsFromModule(moduleID, module)...)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].ModuleRef+result[i].ComponentRef+result[i].Capability <
			result[j].ModuleRef+result[j].ComponentRef+result[j].Capability
	})
	return result
}

// hostPreflightSandboxRuntimeRequirements projects the sandbox runtimes of the
// modules the workspace StackSpec enables through the embedded module catalog.
// A plan without such a component yields none, so its report is unchanged.
func hostPreflightSandboxRuntimeRequirements(workspace string) []hostpreflight.SandboxRuntimeRequirement {
	loaded, err := config.NewLoader(workspace).ReadStackSpecDocument(specFile)
	if err != nil {
		return nil
	}
	return sandboxRuntimeRequirementsFromSpec(loaded.Document.Raw)
}

func sandboxRuntimeRequirementsFromSpec(rawSpec []byte) []hostpreflight.SandboxRuntimeRequirement {
	var view struct {
		Modules map[string]struct {
			Enabled *bool `yaml:"enabled"`
		} `yaml:"modules"`
	}
	if err := yaml.Unmarshal(rawSpec, &view); err != nil {
		return nil
	}
	var result []hostpreflight.SandboxRuntimeRequirement
	for moduleID, intent := range view.Modules {
		if intent.Enabled != nil && !*intent.Enabled {
			continue
		}
		module, err := architecturev2.EmbeddedCatalogModule(moduleID)
		if err != nil {
			continue
		}
		result = append(result, hostpreflight.SandboxRuntimeRequirementsFromModule(moduleID, module)...)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].ModuleRef+result[i].ComponentRef < result[j].ModuleRef+result[j].ComponentRef
	})
	return result
}

// hostPreflightAcceleratorRequirements projects the accelerator profiles the
// workspace StackSpec selects (modules.<id>.acceleratorProfile) through the
// embedded module catalog. A CPU selection yields none, so its report is
// unchanged. An undeclared profile is left to the compiler, which refuses it.
func hostPreflightAcceleratorRequirements(workspace string) []hostpreflight.AcceleratorRequirement {
	loaded, err := config.NewLoader(workspace).ReadStackSpecDocument(specFile)
	if err != nil {
		return nil
	}
	return acceleratorRequirementsFromSpec(loaded.Document.Raw)
}

func acceleratorRequirementsFromSpec(rawSpec []byte) []hostpreflight.AcceleratorRequirement {
	var view struct {
		Modules map[string]struct {
			AcceleratorProfile string `yaml:"acceleratorProfile"`
		} `yaml:"modules"`
	}
	if err := yaml.Unmarshal(rawSpec, &view); err != nil {
		return nil
	}
	var result []hostpreflight.AcceleratorRequirement
	for moduleID, intent := range view.Modules {
		profile := strings.TrimSpace(intent.AcceleratorProfile)
		if profile == "" {
			continue
		}
		module, err := architecturev2.EmbeddedCatalogModule(moduleID)
		if err != nil {
			continue
		}
		if requirement, ok := hostpreflight.AcceleratorRequirementsFromModule(moduleID, module, profile); ok {
			result = append(result, requirement)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ModuleRef < result[j].ModuleRef })
	return result
}

// evaluateNativeV2HostPreflight adds the bounded native-v2 limitation to the
// general read-only report. Apply keeps using evaluateHostPreflight so an
// already admitted canonical ResolvedPlan is not blocked by a prepare-only
// observation that cannot measure module-local demand.
func evaluateNativeV2HostPreflight(ctx context.Context, workspace, kitSlug string, policy hostpreflight.Policy) hostpreflight.Report {
	report := evaluateHostPreflight(ctx, workspace, kitSlug, policy)
	if hostPreflightUsesNativeModuleProfiles(workspace) {
		return markNativeModuleCapacityUnverified(report)
	}
	return report
}

// hostPreflightUsesNativeModuleProfiles keeps the v2alpha2 path out of the
// v2alpha1-only kit-wide compute-tier projection. Its selected module demand is
// owned by the canonical module admission/ResolvedPlan path, so this general
// host preflight reports that capacity as unverified rather than guessing a
// global low, standard, or high tier.
func hostPreflightUsesNativeModuleProfiles(workspace string) bool {
	loaded, err := config.NewLoader(workspace).ReadStackSpecDocument(specFile)
	if err != nil {
		return false
	}
	document, err := stackspecmigration.Read(loaded.Document.Raw)
	return err == nil && document.Version == stackspecmigration.SourceVersionV2Alpha2
}

func markNativeModuleCapacityUnverified(report hostpreflight.Report) hostpreflight.Report {
	if report.Policy == hostpreflight.PolicySkip {
		return report
	}
	report.Checks = append(report.Checks, hostpreflight.Check{
		ID:      "module-capacity",
		Status:  hostpreflight.StatusUnknown,
		Summary: "Native v2alpha2 module-local capacity is not measured by this host preflight",
		Remediation: []string{
			"Resolve and generate with an attested local Inventory before Apply; selected module profiles own their capacity demand.",
		},
	})
	sort.SliceStable(report.Checks, func(i, j int) bool { return report.Checks[i].ID < report.Checks[j].ID })
	if report.Status != hostpreflight.StatusBlocked {
		report.Status = hostpreflight.StatusUnknown
		report.Admitted = report.Policy != hostpreflight.PolicyStrict
	}
	return report
}

func hostPreflightComputeTier(workspace string) string {
	// This kit-wide floor is retained for the explicit v2alpha1 compatibility
	// adapter. Native v2alpha2 admission uses module-local profiles instead.
	loader := config.NewLoader(workspace)
	loaded, err := loader.ReadStackSpecDocument(specFile)
	if err != nil {
		return "standard"
	}
	var view struct {
		APIVersion string `yaml:"apiVersion"`
		Install    struct {
			ComputeTier string `yaml:"computeTier"`
		} `yaml:"install"`
	}
	if err := yaml.Unmarshal(loaded.Document.Raw, &view); err != nil {
		return "standard"
	}
	if view.APIVersion == stackspecmigration.APIVersionV2Alpha2 {
		return ""
	}
	tier := strings.TrimSpace(view.Install.ComputeTier)
	if tier == "" {
		return "standard"
	}
	return tier
}

// blockedHostReasons also supplies callers that see only the CLI error,
// without the preflight report printed on the human output stream.
func blockedHostReasons(blocked []hostpreflight.Check) string {
	reasons := make([]string, 0, len(blocked))
	for _, check := range blocked {
		reason := check.ID + ": " + strings.TrimSuffix(check.Summary, ".")
		for _, advice := range check.Remediation {
			advice = strings.TrimSuffix(advice, ".")
			if advice != "" && !strings.EqualFold(advice, strings.TrimSuffix(check.Summary, ".")) {
				reason += ". " + advice
			}
		}
		reasons = append(reasons, reason)
	}
	return strings.Join(reasons, "; ")
}

// Only label a refusal when a single cause is known.
func hostBlockedError(blocked []hostpreflight.Check, cause error) error {
	if len(blocked) == 1 && blocked[0].FailureClass == hostpreflight.SandboxRuntimeUnverified {
		cause = actionableerror.WithDiagnostic(blocked[0].FailureClass, cause)
	}
	return &exitCodeError{code: ExitCodeHostBlocked, err: cause}
}

// hostPreflightRefusal turns a refused report into the operator-facing error,
// naming every blocking condition and what to do about it.
func hostPreflightRefusal(report hostpreflight.Report) error {
	blocked := report.BlockedChecks()
	if len(blocked) == 0 {
		for _, check := range report.Checks {
			if check.FailureClass == "namespace_probe_unverified" {
				return &exitCodeError{code: ExitCodeHostBlocked, err: actionableerror.WithDiagnostic(check.FailureClass, errors.New(check.Summary))}
			}
		}
		// Strict policy refused on warnings or unverified facts.
		return &exitCodeError{code: ExitCodeHostBlocked, err: fmt.Errorf(
			"host preflight refused this host under the strict policy: %s", report.Status,
		)}
	}
	return hostBlockedError(blocked, fmt.Errorf(
		"host preflight refused to mutate this host (%s); nothing was applied", blockedHostReasons(blocked),
	))
}

func printHostPreflightReport(report hostpreflight.Report) {
	if humanOutputSuppressed() {
		return
	}
	for _, check := range report.Checks {
		switch check.Status {
		case hostpreflight.StatusBlocked:
			// The caller returns all blocked findings and guidance together.
			continue
		case hostpreflight.StatusWarning:
			printWarning("%s: %s", check.ID, check.Summary)
		case hostpreflight.StatusUnknown:
			if detail, known := actionableerror.Diagnostic(check.FailureClass); known {
				printWarning("[%s] %s Next: %s", detail.ReasonCode, detail.Message, detail.UserGuidance[0])
				continue
			}
			if check.ID == "module-capacity" {
				printWarning("%s: %s", check.ID, check.Summary)
			} else {
				printVerbose("%s: %s", check.ID, check.Summary)
			}
		case hostpreflight.StatusSkipped:
			printVerbose("%s: %s", check.ID, check.Summary)
		default:
			printVerbose("%s: %s", check.ID, check.Summary)
		}
		if check.Status == hostpreflight.StatusWarning || check.ID == "module-capacity" {
			for _, guidance := range check.Remediation {
				if strings.EqualFold(strings.TrimRight(guidance, "."), strings.TrimRight(check.Summary, ".")) {
					continue
				}
				printInfo("  %s", guidance)
			}
		}
	}
}

var hostPreflightJSON bool
var hostPreflightPolicyFlag string
var hostPreflightPlanPath string
var hostPreflightNodeRef string

func newHostPreflightCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "preflight",
		Short: "Check whether this host can run the selected StackKit",
		Long: `Measure this host and compare it against the floor the kit declares.

Preflight performs read-only probes only: it never installs, starts, or
configures anything. Apply runs the same admission before it mutates the host.`,
		Example: `  # Check this host against the kit selected in the current deployment directory
  stackkit host preflight

  # Also refuse on warnings and unknown facts, and print the report as JSON
  stackkit host preflight --policy strict --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			policy, err := resolveHostPreflightPolicy(hostPreflightPolicyFlag)
			if err != nil {
				return err
			}
			workspace := getWorkDir()
			report := hostpreflight.Report{}
			if hostPreflightPlanPath == "" {
				report = evaluateNativeV2HostPreflight(cmd.Context(), workspace, workspaceKitSlug(workspace), policy)
			} else {
				request, kitSlug, err := hostPreflightPlanRequest(workspace, hostPreflightPlanPath, hostPreflightNodeRef)
				if err != nil {
					return err
				}
				report = evaluateHostPreflightForRequest(cmd.Context(), workspace, kitSlug, policy, request)
			}
			if hostPreflightJSON {
				status := "success"
				if !report.Admitted {
					status = "failed"
				}
				if err := writeCommandResultStatus(cmd, cmd.CommandPath(), status, report); err != nil {
					return err
				}
				if !report.Admitted {
					return hostPreflightRefusal(report)
				}
				return nil
			}
			printHostPreflightReport(report)
			if !report.Admitted {
				return hostPreflightRefusal(report)
			}
			switch report.Status {
			case hostpreflight.StatusSkipped:
				printWarning("Host admission skipped; nothing about this host was verified")
			case hostpreflight.StatusWarning, hostpreflight.StatusUnknown:
				printSuccess("Host admitted with findings")
			default:
				printSuccess("Host admitted")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&hostPreflightPlanPath, "resolved-plan", "", "Verified canonical ResolvedPlan whose host listeners to check")
	cmd.Flags().StringVar(&hostPreflightNodeRef, "local-node", "", "Exact local Node in the supplied ResolvedPlan")
	cmd.Flags().BoolVar(&hostPreflightJSON, "json", false, "Emit the versioned preflight report as machine-readable JSON")
	cmd.Flags().StringVar(&hostPreflightPolicyFlag, "policy", "", "Admission policy: strict, warn (default), or skip")
	return cmd
}

// workspaceKitSlug reports which kit this workspace selected: the kit of the
// StackSpec, else the kit the last completed apply recorded. Homelab keeps the
// StackSpec of a managed home under another name, and a command that knows only
// the folder (the host pre-step, Guard) does not name it. Without either the
// slug is empty: the runtime checks still run, only what the kit declares
// (resource floors, the site a host stands in) is unavailable.
func workspaceKitSlug(workspace string) string {
	if kit := selectedKitSlug(workspace); kit != "" {
		return kit
	}
	raw, err := os.ReadFile(filepath.Join(workspace, ".stackkit", "access.json")) // #nosec G304 -- This reads the fixed .stackkit/access.json file in the local CLI workspace.
	if err != nil {
		return ""
	}
	var applied accessSummary
	if err := json.Unmarshal(raw, &applied); err != nil || !productkits.IsActive(applied.StackKit) {
		return ""
	}
	return applied.StackKit
}

func selectedKitSlug(workspace string) string {
	path, _, _, err := config.NewLoader(workspace).ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- This reads the local workspace StackSpec selected by the shared loader for preflight.
	if err != nil {
		return ""
	}
	document, err := stackspecmigration.Read(raw)
	if err != nil || document.V2 == nil {
		return ""
	}
	return string(document.V2.KitProfile)
}

func hostPreflightPlanRequest(workspace, path, nodeRef string) (hostpreflight.ObserveRequest, string, error) {
	request := hostpreflight.ObserveRequest{WorkspacePath: workspace, NodeRef: nodeRef}
	file, err := os.Open(resolvePathFromWorkDir(workspace, path))
	if err != nil {
		return request, "", err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, (32<<20)+1))
	if err != nil || len(raw) > 32<<20 {
		return request, "", fmt.Errorf("canonical plan is unreadable or exceeds the evidence limit")
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return request, "", err
	}
	verified, err := service.VerifyCanonicalPlan(raw)
	if err != nil {
		return request, "", err
	}
	plan, err := resolvedplan.DecodeCanonicalPlan(verified.Canonical())
	if err != nil {
		return request, "", err
	}
	request.RequiredListeners, err = hostpreflight.ListenersFromPlan(plan, nodeRef)
	request.PlanHash = verified.Binding().PlanHash
	return request, canonicalPlanKitSlug(plan), err
}

func recordHostPreflight(report hostpreflight.Report) error {
	if rolloutRecorder == nil || rolloutRecorder.Root() == "" {
		return nil
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	path := filepath.Join(rolloutRecorder.Root(), "host-preflight.json")
	if err := os.WriteFile(path, append(raw, '\n'), 0600); err != nil {
		return fmt.Errorf("retain host baseline before mutation: %w", err)
	}
	if report.Facts.Baseline != nil {
		rolloutEvent("preflight", "observed", "Host baseline retained before mutation", map[string]string{
			"schema_version": report.Facts.Baseline.SchemaVersion, "revision": report.Facts.Baseline.Revision,
			"node_ref": report.Facts.Baseline.NodeRef, "resolved_plan_hash": report.Facts.Baseline.PlanHash,
			"evidence_path": path,
		})
	}
	return nil
}
