package models

import "time"

// DeploymentState represents the current deployment state
type DeploymentState struct {
	StackKit           string             `yaml:"stackkit" json:"stackkit"`
	Mode               string             `yaml:"mode" json:"mode"`
	Status             DeploymentStatus   `yaml:"status" json:"status"`
	LastApplied        time.Time          `yaml:"lastApplied" json:"lastApplied"`
	TofuState          string             `yaml:"tofuState,omitempty" json:"tofuState,omitempty"`
	Services           []ServiceState     `yaml:"services" json:"services"`
	PlatformSystemApps []PlatformAppState `yaml:"platformSystemApps,omitempty" json:"platformSystemApps,omitempty"`
	PlatformApps       []PlatformAppState `yaml:"platformApps,omitempty" json:"platformApps,omitempty"`
	SetupRuns          []SetupRunState    `yaml:"setupRuns,omitempty" json:"setupRuns,omitempty"`

	// KitVersionID, KitSemver, KitChannel are populated by `stackkit apply`
	// and `stackkit kit upgrade` (kit-update-phase-1, ADR-0018). State files
	// written by older CLI versions leave these empty; the upgrade command
	// fails with a clear "re-apply to populate version metadata" message
	// rather than guessing.
	KitVersionID string `yaml:"kitVersionId,omitempty" json:"kitVersionId,omitempty"`
	KitSemver    string `yaml:"kitSemver,omitempty" json:"kitSemver,omitempty"`
	KitChannel   string `yaml:"kitChannel,omitempty" json:"kitChannel,omitempty"`

	// LastSnapshotDir points at .stackkit/snapshots/<ts>-<old-kit>/ — used
	// by `stackkit kit upgrade rollback` as the default --to-snapshot when
	// the operator does not pass one explicitly.
	LastSnapshotDir string `yaml:"lastSnapshotDir,omitempty" json:"lastSnapshotDir,omitempty"`
}

// DeploymentStatus represents deployment status
type DeploymentStatus string

const (
	StatusPending  DeploymentStatus = "pending"
	StatusPlanning DeploymentStatus = "planning"
	StatusApplying DeploymentStatus = "applying"
	StatusRunning  DeploymentStatus = "running"
	StatusDegraded DeploymentStatus = "degraded"
	StatusError    DeploymentStatus = "error"
	StatusRemoved  DeploymentStatus = "removed"
)

// ServiceState represents the state of a service
type ServiceState struct {
	Name      string        `yaml:"name" json:"name"`
	Status    ServiceStatus `yaml:"status" json:"status"`
	Container string        `yaml:"container,omitempty" json:"container,omitempty"`
	URL       string        `yaml:"url,omitempty" json:"url,omitempty"`
	Health    HealthStatus  `yaml:"health" json:"health"`
}

// PlatformAppState records the external platform identity for a StackKit L3 app.
type PlatformAppState struct {
	Name           string          `yaml:"name" json:"name"`
	Role           string          `yaml:"role,omitempty" json:"role,omitempty"`
	Platform       string          `yaml:"platform" json:"platform"`
	Management     string          `yaml:"management,omitempty" json:"management,omitempty"`
	ExternalID     string          `yaml:"externalId" json:"externalId"`
	DeploymentID   string          `yaml:"deploymentId,omitempty" json:"deploymentId,omitempty"`
	ObservedStatus string          `yaml:"observedStatus,omitempty" json:"observedStatus,omitempty"`
	ObservedAt     time.Time       `yaml:"observedAt,omitempty" json:"observedAt,omitempty"`
	ComposePath    string          `yaml:"composePath,omitempty" json:"composePath,omitempty"`
	SetupPolicy    string          `yaml:"setupPolicy,omitempty" json:"setupPolicy,omitempty"`
	SetupDrops     []SetupDropSpec `yaml:"setupDrops,omitempty" json:"setupDrops,omitempty"`
	LastDeployed   time.Time       `yaml:"lastDeployed,omitempty" json:"lastDeployed,omitempty"`
	FailureStage   string          `yaml:"failureStage,omitempty" json:"failureStage,omitempty"`
	FailureMessage string          `yaml:"failureMessage,omitempty" json:"failureMessage,omitempty"`
	Retryable      bool            `yaml:"retryable,omitempty" json:"retryable,omitempty"`
}

// SetupRunState records an explicit setup-drop execution. Manual setup drops
// remain absent from this list until a user requests a run.
type SetupRunState struct {
	RunID         string             `yaml:"runId,omitempty" json:"runId,omitempty"`
	ServiceKey    string             `yaml:"serviceKey,omitempty" json:"serviceKey,omitempty"`
	AppName       string             `yaml:"appName" json:"appName"`
	DropName      string             `yaml:"dropName" json:"dropName"`
	Policy        string             `yaml:"policy,omitempty" json:"policy,omitempty"`
	Status        string             `yaml:"status" json:"status"`
	Phase         string             `yaml:"phase,omitempty" json:"phase,omitempty"`
	Attempts      int                `yaml:"attempts,omitempty" json:"attempts,omitempty"`
	Message       string             `yaml:"message,omitempty" json:"message,omitempty"`
	Error         string             `yaml:"error,omitempty" json:"error,omitempty"`
	FailureClass  string             `yaml:"failureClass,omitempty" json:"failureClass,omitempty"`
	Evidence      map[string]string  `yaml:"evidence,omitempty" json:"evidence,omitempty"`
	Logs          []SetupRunLogEntry `yaml:"logs,omitempty" json:"logs,omitempty"`
	RollbackNotes []string           `yaml:"rollbackNotes,omitempty" json:"rollbackNotes,omitempty"`
	LastRequested time.Time          `yaml:"lastRequested,omitempty" json:"lastRequested,omitempty"`
	LastStarted   time.Time          `yaml:"lastStarted,omitempty" json:"lastStarted,omitempty"`
	LastFinished  time.Time          `yaml:"lastFinished,omitempty" json:"lastFinished,omitempty"`
}

// SetupRunLogEntry records a bounded, user-facing setup phase event.
type SetupRunLogEntry struct {
	Timestamp time.Time `yaml:"timestamp,omitempty" json:"timestamp,omitempty"`
	Phase     string    `yaml:"phase,omitempty" json:"phase,omitempty"`
	Level     string    `yaml:"level,omitempty" json:"level,omitempty"`
	Message   string    `yaml:"message,omitempty" json:"message,omitempty"`
}

// ServiceStatus represents service status
type ServiceStatus string

const (
	ServiceStatusRunning  ServiceStatus = "running"
	ServiceStatusStopped  ServiceStatus = "stopped"
	ServiceStatusStarting ServiceStatus = "starting"
	ServiceStatusError    ServiceStatus = "error"
	ServiceStatusUnknown  ServiceStatus = "unknown"
)

// HealthStatus represents health check status
type HealthStatus string

const (
	HealthStatusHealthy   HealthStatus = "healthy"
	HealthStatusUnhealthy HealthStatus = "unhealthy"
	HealthStatusStarting  HealthStatus = "starting"
	HealthStatusNone      HealthStatus = "none"
	HealthStatusUnknown   HealthStatus = "unknown"
)

// ValidationResult represents the result of a validation
type ValidationResult struct {
	Valid    bool              `json:"valid"`
	Errors   []ValidationError `json:"errors,omitempty"`
	Warnings []ValidationError `json:"warnings,omitempty"`
}

// ValidationError represents a validation error or warning
type ValidationError struct {
	Path    string `json:"path"`
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

// CompatibilityTier classifies a VPS by how well it supports Docker/StackKits.
type CompatibilityTier string

const (
	// TierFull means Docker works perfectly with all features.
	TierFull CompatibilityTier = "full"
	// TierDegraded means Docker works with auto-workarounds (vfs, host network, DNS fix).
	TierDegraded CompatibilityTier = "degraded"
	// TierIncompatible means the kernel blocks unshare — Docker cannot run at all.
	TierIncompatible CompatibilityTier = "incompatible"
)

// NodeContext classifies the deployment environment.
// Matches CUE #NodeContext: "local" | "cloud" | "pi".
// Legacy v1/v0.6 observation and migration input; native v2 authoring does not
// accept a --context flag.
type NodeContext string

const (
	// ContextLocal means a local/private target (behind NAT, no public IP).
	ContextLocal NodeContext = "local"
	// ContextCloud means a VPS, dedicated server, or kombify Cloud instance (public IP).
	ContextCloud NodeContext = "cloud"
	// ContextPi means a low-resource ARM64 device (Raspberry Pi, etc.).
	ContextPi NodeContext = "pi"
)

// NetworkEnvironment classifies where the server is running.
// This is a lower-level detection detail used internally by context resolution.
type NetworkEnvironment string

const (
	// NetEnvHome means the target is on a private/local network behind NAT.
	NetEnvHome NetworkEnvironment = "home"
	// NetEnvVPS means the server is a VPS/dedicated server with a public IP.
	NetEnvVPS NetworkEnvironment = "vps"
	// NetEnvCloud means the server was provisioned via kombify Cloud (SaaS).
	NetEnvCloud NetworkEnvironment = "cloud"
	// NetEnvUnknown means the environment could not be determined.
	NetEnvUnknown NetworkEnvironment = "unknown"
)

// InstanceRegistration is the payload sent to kombify when a stackkit-server
// registers itself for Direct Connect (Cloudflare Edge proxies directly to it).
type InstanceRegistration struct {
	InstanceID  string        `json:"instance_id"`        // Unique instance identifier (device fingerprint + stackkit name)
	EndpointURL string        `json:"endpoint_url"`       // Public URL where stackkit-server is reachable (e.g. https://api.mylab.kombify.me)
	StackKit    string        `json:"stackkit"`           // StackKit name (e.g. "basement-kit")
	Version     string        `json:"version,omitempty"`  // StackKit version
	Services    []ServiceInfo `json:"services"`           // Running services
	Status      string        `json:"status"`             // "running", "degraded", "stopped"
	APIPort     int           `json:"api_port,omitempty"` // Port stackkit-server listens on
	LastSeen    time.Time     `json:"last_seen"`          // Last heartbeat timestamp
}

// ServiceInfo is a lightweight service descriptor for registry registration.
type ServiceInfo struct {
	Name   string `json:"name"`
	URL    string `json:"url,omitempty"`
	Status string `json:"status"` // "running", "stopped", "error"
}
