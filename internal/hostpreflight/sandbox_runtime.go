package hostpreflight

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/applyoutcome"
	"github.com/kombifyio/stackkits/internal/hostconformance"
)

// CheckSandboxRuntime refuses a host whose Docker daemon has not registered
// the sandbox runtime a selected component needs. CI runners and agents
// must never fall back to the default runtime.
const CheckSandboxRuntime = "sandbox-runtime"

const SandboxRuntimeUnverified = "sandbox_runtime_unverified"

const runscNetworkAdvice = "Review the existing runsc registration. Set " + hostconformance.GvisorRunscNetworkArg + " in runtimeArgs, preserve the path and other options, then restart Docker when safe."

// SandboxRuntimeRequirement is one component that must run under a registered
// runtime other than the daemon default, projected from the module's CUE
// runtime components.
type SandboxRuntimeRequirement struct {
	ModuleRef    string `json:"moduleRef"`
	ComponentRef string `json:"componentRef"`
	Runtime      string `json:"runtime"`
}

// SandboxRuntimeRequirementsFromModule projects the sandbox runtimes of one
// catalog module (a decoded foundation.#ModuleContractV2).
func SandboxRuntimeRequirementsFromModule(moduleRef string, module map[string]any) []SandboxRuntimeRequirement {
	runtime, _ := module["runtime"].(map[string]any)
	components, _ := runtime["components"].([]any)
	var result []SandboxRuntimeRequirement
	for _, raw := range components {
		component, _ := raw.(map[string]any)
		name, _ := component["sandboxRuntime"].(string)
		if name == "" {
			continue
		}
		id, _ := component["id"].(string)
		result = append(result, SandboxRuntimeRequirement{ModuleRef: moduleRef, ComponentRef: id, Runtime: name})
	}
	return result
}

// checkSandboxRuntime returns no check when nothing selected a sandbox
// runtime, so every other plan keeps its exact report.
func checkSandboxRuntime(facts Facts, requirements Requirements) []Check {
	if len(requirements.SandboxRuntimes) == 0 {
		return nil
	}
	if !facts.Docker.DaemonReachable {
		return []Check{{
			ID: CheckSandboxRuntime, Status: StatusUnknown,
			Summary: "The registered container runtimes could not be read while the Docker daemon is unreachable",
		}}
	}
	return []Check{CheckSandboxRuntimeRegistered(facts.Docker.DockerRuntimes, requirements.SandboxRuntimes)}
}

// Only an observed missing runsc registration can justify the Docker restart.
// Other sandbox runtimes need their own fixes.
func missingRunsc(report Report) bool {
	docker := report.Facts.Docker
	return docker.DaemonReachable && runscAbsent(docker.DockerRuntimes) &&
		slices.ContainsFunc(report.Checks, func(c Check) bool { return c.ID == CheckSandboxRuntime && c.Status == StatusBlocked }) &&
		slices.ContainsFunc(report.Requirements.SandboxRuntimes, func(r SandboxRuntimeRequirement) bool { return r.Runtime == "runsc" })
}

func runscAbsent(observed hostconformance.DockerRuntimes) bool {
	return observed.Runtimes != nil && !observed.RunscNeedsNetwork && !slices.Contains(observed.Runtimes, "runsc")
}

// CheckSandboxRuntimeRegistered evaluates the selected sandbox runtimes
// against the runtimes one observed daemon reports. Apply calls it before
// plan resolution so a host without gVisor is refused with the fix, not with
// a bare readiness blocker.
func CheckSandboxRuntimeRegistered(observed hostconformance.DockerRuntimes, requirements []SandboxRuntimeRequirement) Check {
	check := Check{ID: CheckSandboxRuntime, Status: StatusPass}
	if observed.Runtimes == nil && len(requirements) > 0 {
		// A reachable daemon must prove sandbox admission even under warn.
		check.Status = StatusBlocked
		check.FailureClass = SandboxRuntimeUnverified
		check.Summary = "Docker did not report its registered sandbox runtimes"
		check.Remediation = []string{"Check Docker access and run stackkit host preflight before changing any runtime."}
		return check
	}
	usable := observed.Usable()
	selected := slices.Clone(requirements)
	slices.SortFunc(selected, func(a, b SandboxRuntimeRequirement) int {
		return cmp.Or(strings.Compare(a.ModuleRef, b.ModuleRef), strings.Compare(a.ComponentRef, b.ComponentRef), strings.Compare(a.Runtime, b.Runtime))
	})
	var problems, remediation, missing []string
	for _, requirement := range slices.Compact(selected) {
		if slices.Contains(usable, requirement.Runtime) {
			continue
		}
		missing = append(missing, requirement.ModuleRef)
		if requirement.Runtime == "runsc" && observed.RunscNeedsNetwork {
			problems = append(problems, fmt.Sprintf("%s (%s) requires runsc with %s, but Docker reports a different configuration", requirement.ModuleRef, requirement.ComponentRef, hostconformance.GvisorRunscNetworkArg))
			remediation = append(remediation, runscNetworkAdvice)
			continue
		}
		problems = append(problems, fmt.Sprintf("%s (%s) requires %s, which Docker has not registered", requirement.ModuleRef, requirement.ComponentRef, requirement.Runtime))
		if requirement.Runtime == "runsc" {
			remediation = append(remediation,
				"On Debian or Ubuntu, run sudo stackkit host remediate --apply gvisor-runsc --yes before Apply. This restarts Docker.",
				fmt.Sprintf("On other distributions, install gVisor from https://gvisor.dev/docs/user_guide/install/ and register runsc with runtimeArgs [%q] in /etc/docker/daemon.json, then restart Docker.", hostconformance.GvisorRunscNetworkArg))
		}
	}
	if len(problems) == 0 {
		check.Summary = "Docker has registered the selected sandbox runtimes"
		return check
	}
	check.Status = StatusBlocked
	check.FailureClass = string(applyoutcome.ClassHostIncompatible)
	check.Summary = strings.Join(problems, ". ")
	// A module can come from an explicit add-on or a capability choice.
	// Only the selected modules are known here, not the author's input flags.
	alternative := "Remove the add-on or change the capability that selects "
	if len(remediation) > 0 {
		alternative = "Alternatively, remove the add-on or change the capability that selects "
	}
	remediation = append(remediation, alternative+strings.Join(slices.Compact(missing), ", ")+". Then run stackkit host preflight again.")
	check.Remediation = uniqueStrings(remediation)
	return check
}

var errRunscReady = errors.New("Docker already has a usable runsc registration")

// checkRunscInstall protects both explicit and unattended installation.
// Recheck the live registration and the pending on-disk configuration
// before touching even the package sources. The file edit checks again.
func checkRunscInstall(ctx context.Context, resolution Resolution) error {
	bounded, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	observed := hostconformance.ObserveContainerRuntimes(bounded, nil)
	switch {
	case observed.Runtimes == nil:
		if os.Geteuid() != 0 {
			return errors.New("Docker did not report its registered runtimes. Check access with sudo stackkit host remediate before installing runsc")
		}
		return errors.New("Docker did not report its registered runtimes. Check Docker access before installing runsc")
	case observed.RunscNeedsNetwork:
		return errors.New(runscNetworkAdvice)
	case !runscAbsent(observed):
		return errRunscReady
	}
	for _, change := range resolution.Files {
		if change.Merge == nil {
			continue
		}
		existing, err := os.ReadFile(change.Path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", change.Path, err)
		}
		if _, _, err := nextFileContent(change, existing, true); err != nil {
			return err
		}
	}
	return nil
}

// A package install can fail after daemon.json was staged. Only an exact
// registration permits a retry without overwriting the original backup.
func checkRuntimeMerge(change FileChange, document, runtimes map[string]any) (bool, error) {
	current, exists := document["runtimes"]
	if !exists {
		return false, nil
	}
	configured, valid := current.(map[string]any)
	if !valid {
		return false, fmt.Errorf("%s has an unreadable runtimes section", change.Path)
	}
	complete := len(change.Merge) == 1
	for name, declared := range runtimes {
		entry, present := configured[name]
		if !present {
			complete = false
		} else if !reflect.DeepEqual(entry, declared) {
			return false, fmt.Errorf("%s already configures %s. Review the existing registration before restarting Docker", change.Path, name)
		}
	}
	return complete, nil
}
