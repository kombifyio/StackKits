package hostpreflight

import (
	"fmt"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/applyoutcome"
	"github.com/kombifyio/stackkits/internal/hostconformance"
)

// CheckHostKVM refuses a host that does not expose an accessible Linux /dev/kvm
// character device when a KVM-gated test emulator (Redroid, dockur/windows) is
// selected. It fails closed so an emulator never silently starts broken or
// falls back to unaccelerated emulation.
const CheckHostKVM = "host-kvm"

// CheckHostAndroidBinder refuses a Linux host lacking Android binder
// or memfd_create support when Redroid is selected.
const CheckHostAndroidBinder = "host-android-binder"

// CheckHostTun refuses a host lacking an accessible Linux /dev/net/tun
// character device when dockur/windows requires TUN networking.
const CheckHostTun = "host-tun"

// HostKernelCapabilityRequirement is one component that requires a Linux host
// kernel device interface ("kvm" or "android-binder"), projected from the
// module's CUE runtime components.
type HostKernelCapabilityRequirement struct {
	ModuleRef    string `json:"moduleRef"`
	ComponentRef string `json:"componentRef"`
	Capability   string `json:"capability"`
}

// HostKernelCapabilityRequirementsFromModule projects the host kernel
// capabilities declared by one catalog module (foundation.#ModuleContractV2).
func HostKernelCapabilityRequirementsFromModule(moduleRef string, module map[string]any) []HostKernelCapabilityRequirement {
	runtime, _ := module["runtime"].(map[string]any)
	components, _ := runtime["components"].([]any)
	var result []HostKernelCapabilityRequirement
	for _, raw := range components {
		component, _ := raw.(map[string]any)
		caps, _ := component["hostKernelCapabilities"].([]any)
		if len(caps) == 0 {
			continue
		}
		id, _ := component["id"].(string)
		for _, rawCap := range caps {
			name, _ := rawCap.(string)
			if name == "" {
				continue
			}
			result = append(result, HostKernelCapabilityRequirement{
				ModuleRef: moduleRef, ComponentRef: id, Capability: name,
			})
		}
	}
	return result
}

// checkHostKernelCapabilities returns no check when nothing selected a host
// kernel capability, so every other plan keeps its exact report.
func checkHostKernelCapabilities(facts Facts, requirements Requirements) []Check {
	if len(requirements.HostKernelCapabilities) == 0 {
		return nil
	}
	return CheckHostKernelCapabilitiesAvailable(facts.OS, facts.KVM, requirements.HostKernelCapabilities)
}

// CheckHostKernelCapabilitiesAvailable evaluates selected Linux KVM and Android
// binder requirements against the observed host facts. Missing or inaccessible
// interfaces fail closed with StatusBlocked and actionable remediation.
func CheckHostKernelCapabilitiesAvailable(osName string, kvm hostconformance.KVMHostFacts, requirements []HostKernelCapabilityRequirement) []Check {
	if len(requirements) == 0 {
		return nil
	}
	sorted := append([]HostKernelCapabilityRequirement(nil), requirements...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].ModuleRef+sorted[i].ComponentRef+sorted[i].Capability <
			sorted[j].ModuleRef+sorted[j].ComponentRef+sorted[j].Capability
	})
	var kvmReqs, binderReqs, tunReqs []HostKernelCapabilityRequirement
	for _, req := range sorted {
		switch req.Capability {
		case hostconformance.HostKernelCapabilityKVM:
			kvmReqs = append(kvmReqs, req)
		case hostconformance.HostKernelCapabilityAndroidBinder:
			binderReqs = append(binderReqs, req)
		case hostconformance.HostKernelCapabilityTun:
			tunReqs = append(tunReqs, req)
		}
	}
	var checks []Check
	if len(kvmReqs) > 0 {
		checks = append(checks, evaluateHostKVMCheck(osName, kvm, kvmReqs))
	}
	if len(binderReqs) > 0 {
		checks = append(checks, evaluateHostAndroidBinderCheck(osName, kvm, binderReqs))
	}
	if len(tunReqs) > 0 {
		checks = append(checks, evaluateHostTunCheck(osName, kvm, tunReqs))
	}
	return checks
}

func evaluateHostTunCheck(osName string, kvm hostconformance.KVMHostFacts, reqs []HostKernelCapabilityRequirement) Check {
	check := Check{ID: CheckHostTun, Status: StatusPass}
	names := formatKernelReqNames(reqs)
	if osName != "linux" {
		check.Status = StatusBlocked
		check.FailureClass = string(applyoutcome.ClassHostIncompatible)
		check.Summary = fmt.Sprintf("%s requires Linux /dev/net/tun networking, which is unavailable on %s", names, osName)
		check.Remediation = []string{
			"Run KVM Windows test emulators on a Linux host with /dev/net/tun available.",
			"Or disable test emulators: re-author with --use-case-capability dev.test-devices=off.",
		}
		return check
	}
	if !kvm.Observed {
		check.Status = StatusUnknown
		check.Summary = fmt.Sprintf("Linux /dev/net/tun availability for %s could not be observed", names)
		return check
	}
	if !kvm.TunPresent {
		check.Status = StatusBlocked
		check.FailureClass = string(applyoutcome.ClassHostIncompatible)
		check.Summary = fmt.Sprintf("%s requires /dev/net/tun, which is absent on this Linux host", names)
		check.Remediation = []string{
			"Load the Linux tun kernel module (sudo modprobe tun) so /dev/net/tun is present.",
			"Or disable Windows test emulators with --use-case-capability dev.test-devices=off.",
		}
		return check
	}
	if !kvm.TunAccessible {
		check.Status = StatusBlocked
		check.FailureClass = string(applyoutcome.ClassHostIncompatible)
		check.Summary = fmt.Sprintf("%s requires read/write access to /dev/net/tun, which is denied on this host", names)
		check.Remediation = []string{
			"Ensure /dev/net/tun has read/write permissions (0666) for container device passthrough.",
		}
		return check
	}
	check.Summary = fmt.Sprintf("Linux /dev/net/tun is present and accessible for %s", names)
	return check
}

func evaluateHostKVMCheck(osName string, kvm hostconformance.KVMHostFacts, reqs []HostKernelCapabilityRequirement) Check {
	check := Check{ID: CheckHostKVM, Status: StatusPass}
	names := formatKernelReqNames(reqs)
	if osName != "linux" {
		check.Status = StatusBlocked
		check.FailureClass = string(applyoutcome.ClassHostIncompatible)
		check.Summary = fmt.Sprintf("%s requires Linux /dev/kvm hardware virtualization, which is unavailable on %s", names, osName)
		check.Remediation = []string{
			"Run KVM-gated Dev test emulators on a Linux host with /dev/kvm (Intel VT-x / AMD-V or nested virtualization enabled).",
			"Or disable test emulators: re-author with --use-case-capability dev.test-devices=off (Browserless/Playwright needs no /dev/kvm).",
		}
		return check
	}
	if !kvm.Observed {
		check.Status = StatusUnknown
		check.Summary = fmt.Sprintf("Linux /dev/kvm availability for %s could not be observed", names)
		return check
	}
	if !kvm.DevicePresent {
		check.Status = StatusBlocked
		check.FailureClass = string(applyoutcome.ClassHostIncompatible)
		check.Summary = fmt.Sprintf("%s requires /dev/kvm, which is absent on this Linux host", names)
		check.Remediation = []string{
			"Enable Intel VT-x / AMD-V in firmware (or nested virtualization on the hypervisor) and load kvm_intel or kvm_amd so /dev/kvm is present.",
			"Or disable test emulators: re-author with --use-case-capability dev.test-devices=off (Browserless/Playwright needs no /dev/kvm).",
		}
		return check
	}
	if !kvm.DeviceAccessible {
		check.Status = StatusBlocked
		check.FailureClass = string(applyoutcome.ClassHostIncompatible)
		check.Summary = fmt.Sprintf("%s requires read/write access to /dev/kvm, which is denied on this host", names)
		check.Remediation = []string{
			"Grant read/write access to /dev/kvm (for example, add the runtime service user to the kvm group and verify permissions on /dev/kvm).",
			"Or disable test emulators: re-author with --use-case-capability dev.test-devices=off.",
		}
		return check
	}
	check.Summary = "Linux /dev/kvm hardware virtualization is present and accessible"
	return check
}

func evaluateHostAndroidBinderCheck(osName string, kvm hostconformance.KVMHostFacts, reqs []HostKernelCapabilityRequirement) Check {
	check := Check{ID: CheckHostAndroidBinder, Status: StatusPass}
	names := formatKernelReqNames(reqs)
	if osName != "linux" {
		check.Status = StatusBlocked
		check.FailureClass = string(applyoutcome.ClassHostIncompatible)
		check.Summary = fmt.Sprintf("%s requires Linux Android binder and memfd_create kernel support, which is unavailable on %s", names, osName)
		check.Remediation = []string{
			"Run Redroid on a Linux host with binder_linux/binderfs and memfd_create kernel support.",
			"Or disable Redroid: re-author with --use-case-capability dev.test-devices=off.",
		}
		return check
	}
	if !kvm.Observed {
		check.Status = StatusUnknown
		check.Summary = fmt.Sprintf("Linux Android binder and memfd_create support for %s could not be observed", names)
		return check
	}
	var missing []string
	if !kvm.BinderPresent {
		missing = append(missing, "usable /dev/binder character device")
	}
	if !kvm.AshmemOrMemfd {
		missing = append(missing, "memfd_create kernel support")
	}
	if len(missing) > 0 {
		check.Status = StatusBlocked
		check.FailureClass = string(applyoutcome.ClassHostIncompatible)
		check.Summary = fmt.Sprintf("%s requires Linux Android kernel interfaces that are missing: %s", names, strings.Join(missing, " and "))
		check.Remediation = []string{
			"Install linux-modules-extra-$(uname -r) on Debian/Ubuntu and load binder_linux (modprobe binder_linux devices=\"binder,hwbinder,vndbinder\") so /dev/binder exists and is read/write accessible.",
			"Or switch to Windows Test VM (--use-case-capability dev.test-devices=dockur-windows) or turn test emulators off (--use-case-capability dev.test-devices=off).",
		}
		return check
	}
	check.Summary = "Linux Android binder and memfd_create kernel interfaces are available"
	return check
}

func formatKernelReqNames(reqs []HostKernelCapabilityRequirement) string {
	parts := make([]string, 0, len(reqs))
	for _, req := range reqs {
		parts = append(parts, fmt.Sprintf("%s (%s)", req.ModuleRef, req.ComponentRef))
	}
	return strings.Join(parts, ", ")
}
