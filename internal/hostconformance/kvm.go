package hostconformance

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
)

// Closed vocabulary of Linux host kernel capabilities required by governed
// ephemeral test emulators (Redroid Android, dockur/windows).
const (
	HostKernelCapabilityKVM           = "kvm"
	HostKernelCapabilityAndroidBinder = "android-binder"
	HostKernelCapabilityTun           = "tun"
)

// KVMHostFacts records the observed Linux /dev/kvm, /dev/net/tun, and Android
// binder/memfd kernel interface state. Every field probes the exact device node
// or kernel syscall that container execution requires, so admission never
// passes on a host whose container would fail to start.
type KVMHostFacts struct {
	Observed         bool   `json:"observed"`
	DevicePresent    bool   `json:"devicePresent"`
	DeviceAccessible bool   `json:"deviceAccessible"`
	TunPresent       bool   `json:"tunPresent"`
	TunAccessible    bool   `json:"tunAccessible"`
	BinderPresent    bool   `json:"binderPresent"`
	AshmemOrMemfd    bool   `json:"ashmemOrMemfd"`
	KernelRelease    string `json:"kernelRelease,omitempty"`
}

// ObserveKVMHostFacts probes Linux /dev/kvm and Android binder/ashmem/memfd
// kernel interfaces on the local machine. On non-Linux hosts Observed is true
// with all device flags false so callers fail closed deterministically.
func ObserveKVMHostFacts(kernelRelease string) KVMHostFacts {
	facts := KVMHostFacts{Observed: true, KernelRelease: strings.TrimSpace(kernelRelease)}
	if runtime.GOOS != "linux" {
		return facts
	}
	if info, err := os.Stat("/dev/kvm"); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		facts.DevicePresent = true
		if f, openErr := os.OpenFile("/dev/kvm", os.O_RDWR, 0); openErr == nil {
			_ = f.Close()
			facts.DeviceAccessible = true
		}
	}
	if info, err := os.Stat("/dev/net/tun"); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		facts.TunPresent = true
		if f, openErr := os.OpenFile("/dev/net/tun", os.O_RDWR, 0); openErr == nil {
			_ = f.Close()
			facts.TunAccessible = true
		}
	}
	// Compose binds /dev/binder:/dev/binder directly; verify the actual usable
	// character device node rather than /proc/filesystems or a directory alone.
	facts.BinderPresent = linuxBinderCharDeviceUsable("/dev/binder")
	facts.AshmemOrMemfd = linuxAshmemOrMemfdUsable()
	return facts
}

// ObserveHostKernelCapabilities returns the sorted list of governed Linux
// kernel capabilities currently satisfied on this host (nil when not probing
// the local Linux host, empty slice when probed and none are available).
func ObserveHostKernelCapabilities(source LocalSource) []string {
	if _, local := source.(osLocalSource); !local {
		return nil
	}
	if runtime.GOOS != "linux" {
		return []string{}
	}
	release := ""
	if raw, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		release = strings.TrimSpace(string(raw))
	}
	facts := ObserveKVMHostFacts(release)
	caps := make([]string, 0, 3)
	if facts.DevicePresent && facts.DeviceAccessible {
		caps = append(caps, HostKernelCapabilityKVM)
	}
	if facts.TunPresent && facts.TunAccessible {
		caps = append(caps, HostKernelCapabilityTun)
	}
	if facts.BinderPresent && facts.AshmemOrMemfd {
		caps = append(caps, HostKernelCapabilityAndroidBinder)
	}
	sort.Strings(caps)
	return caps
}

func linuxBinderCharDeviceUsable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	f, openErr := os.OpenFile(path, os.O_RDWR, 0)
	if openErr != nil {
		return false
	}
	_ = f.Close()
	return true
}

func linuxAshmemOrMemfdUsable() bool {
	// Redroid runs with androidboot.use_memfd=true and Compose binds only
	// /dev/binder (never /dev/ashmem), so admission must prove memfd_create
	// directly rather than accepting legacy /dev/ashmem alone.
	return probeLinuxMemfdCreate()
}

func validateHostKernelCapabilityFacts(capabilities []string) error {
	seen := map[string]bool{}
	for _, capability := range capabilities {
		if capability != HostKernelCapabilityKVM && capability != HostKernelCapabilityAndroidBinder && capability != HostKernelCapabilityTun {
			return fmt.Errorf("host kernel capability %q is unsupported", capability)
		}
		if seen[capability] {
			return fmt.Errorf("host kernel capability %q is reported twice", capability)
		}
		seen[capability] = true
	}
	return nil
}

func hostKernelCapabilitiesDocument(capabilities []string) []any {
	result := make([]any, 0, len(capabilities))
	for _, capability := range capabilities {
		result = append(result, capability)
	}
	return result
}
