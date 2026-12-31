// Package hostpreflight observes a target host and admits or refuses a local
// Apply before it mutates anything.
//
// The package answers one question: can this device run what this kit declares
// it needs? It only reports what it measured — an unobservable fact is stated
// as unknown, never assumed to pass. Requirements come from the kit's CUE
// authority, never from constants here, so a kit cannot silently change what it
// demands of a device.
package hostpreflight

import (
	"time"

	"github.com/kombifyio/stackkits/internal/hostconformance"
)

// SchemaVersion identifies the machine-readable preflight report.
const SchemaVersion = "stackkit.host-preflight/v1"

// Status is the closed outcome vocabulary for a single check and for a report.
type Status string

const (
	// StatusPass means the check was performed and satisfied.
	StatusPass Status = "pass"
	// StatusWarning means the check was performed and the host is usable but
	// degraded. Apply proceeds.
	StatusWarning Status = "warning"
	// StatusBlocked means the check was performed and Apply must not mutate
	// this host.
	StatusBlocked Status = "blocked"
	// StatusUnknown means the fact could not be observed. It never silently
	// passes: strict policy treats it as blocking.
	StatusUnknown Status = "unknown"
	// StatusSkipped means the check does not apply to this host.
	StatusSkipped Status = "skipped"
)

// Policy decides how a report is turned into an admission decision.
type Policy string

const (
	// PolicyWarn admits the host unless a check is blocking. It is the default:
	// an unverifiable fact must not stop a rollout that would otherwise work.
	PolicyWarn Policy = "warn"
	// PolicyStrict additionally refuses on warnings and unknown facts.
	PolicyStrict Policy = "strict"
	// PolicySkip performs no observation and admits the host.
	PolicySkip Policy = "skip"
)

// ValidPolicy reports whether value names a supported policy.
func ValidPolicy(value string) bool {
	switch Policy(value) {
	case PolicyWarn, PolicyStrict, PolicySkip:
		return true
	default:
		return false
	}
}

// Requirements is the kit-declared host floor, projected from the CUE
// KitDefinition. Zero values mean the kit declared nothing and the matching
// check reports unknown rather than inventing a threshold.
type Requirements struct {
	MinCPUCores          int     `json:"minCpuCores"`
	MinRAMGB             int     `json:"minRamGB"`
	MinStorageGB         int     `json:"minStorageGB"`
	RecommendedCPUCores  int     `json:"recommendedCpuCores"`
	RecommendedRAMGB     int     `json:"recommendedRamGB"`
	RecommendedStorageGB int     `json:"recommendedStorageGB"`
	HeadroomFactor       float64 `json:"headroomFactor"`
	// Accelerators are the selected accelerator profiles; empty for a CPU
	// selection, which adds no GPU check.
	Accelerators []AcceleratorRequirement `json:"accelerators,omitempty"`
	// SandboxRuntimes are the components that run under a registered sandbox
	// runtime (gVisor); empty for every plan without the agent harness.
	SandboxRuntimes []SandboxRuntimeRequirement `json:"sandboxRuntimes,omitempty"`
	// HostKernelCapabilities are the Linux kernel device interfaces required by
	// selected ephemeral test emulators (kvm, android-binder).
	HostKernelCapabilities []HostKernelCapabilityRequirement `json:"hostKernelCapabilities,omitempty"`
}

// Declared reports whether the kit supplied a usable floor.
func (r Requirements) Declared() bool {
	return r.MinCPUCores > 0 || r.MinRAMGB > 0 || r.MinStorageGB > 0
}

// DockerFacts is what one `docker info` and one `docker compose version`
// observation proves about the container runtime.
type DockerFacts struct {
	BinaryPresent    bool   `json:"binaryPresent"`
	DaemonReachable  bool   `json:"daemonReachable"`
	PermissionDenied bool   `json:"permissionDenied"`
	ServerVersion    string `json:"serverVersion,omitempty"`
	// OperatingSystem is the daemon's own report; "Docker Desktop" names an
	// engine outside this WSL distribution.
	OperatingSystem      string `json:"operatingSystem,omitempty"`
	ComposePluginVersion string `json:"composePluginVersion,omitempty"`
	StorageDriver        string `json:"storageDriver,omitempty"`
	CgroupDriver         string `json:"cgroupDriver,omitempty"`
	CgroupVersion        string `json:"cgroupVersion,omitempty"`
	MemoryLimitSupported bool   `json:"memoryLimitSupported"`
	SwapLimitSupported   bool   `json:"swapLimitSupported"`
	Rootless             bool   `json:"rootless"`
	RootDir              string `json:"rootDir,omitempty"`
	Diagnostic           string `json:"diagnostic,omitempty"`
	// CDIEnabled is true when the daemon reports CDI spec directories
	// (Docker Engine 25+ with CDI on; the default from 28.2).
	CDIEnabled bool `json:"cdiEnabled,omitempty"`
	hostconformance.DockerRuntimes
}

// MemoryFacts reports host memory in gibibytes. Available and Swap are read
// separately from Total because a host with enough installed memory can still
// be unable to start a workload.
type MemoryFacts struct {
	TotalGB     float64 `json:"totalGb"`
	AvailableGB float64 `json:"availableGb"`
	SwapGB      float64 `json:"swapGb"`
	Observed    bool    `json:"observed"`
}

// DiskFact is free space at one path that Apply will write to.
type DiskFact struct {
	Path     string  `json:"path"`
	FreeGB   float64 `json:"freeGb"`
	Observed bool    `json:"observed"`
}

// PortRefusalReason describes a missing proof without disclosing host details.
type PortRefusalReason string

const (
	bindUnknown               PortRefusalReason = "bind_unverified"
	containerInventoryMissing PortRefusalReason = "container_inventory_unavailable"
	socketInventoryMissing    PortRefusalReason = "socket_inventory_unavailable"
	processBound              PortRefusalReason = "socket_in_use"
	multipleContainers        PortRefusalReason = "multiple_container_bindings"
	systemSocket              PortRefusalReason = "system_socket"
	invalidListener           PortRefusalReason = "invalid_listener"
	runtimeMissing            PortRefusalReason = "runtime_unavailable"
	stoppedWithSocket         PortRefusalReason = "stopped_container_with_socket"
	composeLabelsInvalid      PortRefusalReason = "compose_labels_invalid"
	runtimeDiffers            PortRefusalReason = "runtime_path_mismatch"
	composeHashInvalid        PortRefusalReason = "compose_hash_invalid"
	composeUnavailable        PortRefusalReason = "compose_unavailable"
	composeDiffers            PortRefusalReason = "compose_hash_mismatch"
	priorComposeUnavailable   PortRefusalReason = "prior_compose_unavailable"
	priorComposeDiffers       PortRefusalReason = "prior_compose_hash_mismatch"
	earlierChangeBrokenOff    PortRefusalReason = "earlier_change_unfinished"
	publicationDiffers        PortRefusalReason = "publication_mismatch"
)

var portExplanations = map[PortRefusalReason]string{
	bindUnknown:               "could not be checked on the host",
	containerInventoryMissing: "lacks a complete container inventory",
	socketInventoryMissing:    "lacks a complete system socket inventory",
	processBound:              "is already bound by another process",
	multipleContainers:        "has overlapping bindings from multiple containers",
	systemSocket:              "is reserved by a system socket",
	invalidListener:           "has an invalid listener or workspace",
	runtimeMissing:            "has no readable core Compose file in this workspace",
	stoppedWithSocket:         "has both a live socket and a stopped container's reservation",
	composeLabelsInvalid:      "has a container without valid Compose project and service labels",
	runtimeDiffers:            "has a container whose Compose paths do not match this workspace",
	composeHashInvalid:        "has a container without a valid Compose configuration hash",
	composeUnavailable:        "has a container whose current Compose definition could not be verified",
	composeDiffers:            "has a container that differs from the current Compose definition",
	priorComposeUnavailable:   "could not be verified against the current or saved Compose definition",
	priorComposeDiffers:       "failed current verification and differs from the saved Compose definition",
	earlierChangeBrokenOff:    "belongs to a core container that names this homelab and matches neither its last completed Apply nor its current definition. An earlier change of this homelab was broken off",
	publicationDiffers:        "has no unique publication for the requested address and protocol",
}

// PortFact records whether a port Apply must publish is already bound.
type PortFact struct {
	ListenerID            string            `json:"listenerId,omitempty"`
	Transport             string            `json:"transport,omitempty"`
	BindAddress           string            `json:"bindAddress,omitempty"`
	Namespace             string            `json:"namespace,omitempty"`
	Observed              bool              `json:"observed"`
	Port                  int               `json:"port"`
	InUse                 bool              `json:"inUse"`
	OwnedByCurrentRuntime bool              `json:"ownedByCurrentRuntime,omitempty"`
	RefusalReason         PortRefusalReason `json:"refusalReason,omitempty"`
	Detail                string            `json:"detail,omitempty"`
}

// Facts is everything the probe measured about the host.
type Facts struct {
	ObservedAt     time.Time                       `json:"observedAt"`
	OS             string                          `json:"os"`
	Distribution   string                          `json:"distribution,omitempty"`
	OSVersion      string                          `json:"osVersion,omitempty"`
	Architecture   string                          `json:"architecture"`
	KernelRelease  string                          `json:"kernelRelease,omitempty"`
	Virtualization string                          `json:"virtualization,omitempty"`
	CPUCores       int                             `json:"cpuCores"`
	CPUBaseline    *bool                           `json:"cpuBaselineX8664V2,omitempty"`
	InitSystem     hostconformance.InitSystemFacts `json:"initSystem"`
	Memory         MemoryFacts                     `json:"memory"`
	CgroupVersion  string                          `json:"cgroupVersion,omitempty"`
	MemoryCgroup   *bool                           `json:"memoryCgroupController,omitempty"`
	NamespacesOK   *bool                           `json:"namespacesAvailable,omitempty"`
	ClockSynced    *bool                           `json:"clockSynchronized,omitempty"`
	Docker         DockerFacts                     `json:"docker"`
	Disks          []DiskFact                      `json:"disks,omitempty"`
	Ports          []PortFact                      `json:"ports,omitempty"`
	Baseline       *Baseline                       `json:"baseline,omitempty"`
	// Accelerators are observed only when a selected profile needs a GPU.
	Accelerators []hostconformance.AcceleratorFacts `json:"accelerators,omitempty"`
	// KVM records observed Linux /dev/kvm and Android binder/ashmem state when
	// a KVM-gated test emulator is evaluated.
	KVM hostconformance.KVMHostFacts `json:"kvm,omitempty"`
}

// Check is one performed admission check.
type Check struct {
	ID           string   `json:"id"`
	Status       Status   `json:"status"`
	Summary      string   `json:"summary"`
	FailureClass string   `json:"failureClass,omitempty"`
	Remediation  []string `json:"remediation,omitempty"`
}

// Report is the machine-readable preflight result.
type Report struct {
	SchemaVersion string `json:"schemaVersion"`
	Policy        Policy `json:"policy"`
	// Status is the worst measured check; Admitted is the policy decision made
	// from it. They stay separate so a strict refusal still shows what it
	// refused on, and a warn-policy pass still shows what was degraded.
	Status       Status       `json:"status"`
	Admitted     bool         `json:"admitted"`
	KitSlug      string       `json:"kitSlug,omitempty"`
	Requirements Requirements `json:"requirements"`
	Facts        Facts        `json:"facts"`
	Checks       []Check      `json:"checks"`
}

// Blocking reports whether this report refuses the host under its policy.
func (r Report) Blocking() bool { return !r.Admitted }

// BlockedChecks returns the checks that caused a refusal, in report order.
func (r Report) BlockedChecks() []Check {
	blocked := make([]Check, 0, len(r.Checks))
	for _, check := range r.Checks {
		if check.Status == StatusBlocked {
			blocked = append(blocked, check)
		}
	}
	return blocked
}
