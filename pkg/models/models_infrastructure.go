package models

// TLSSpec defines TLS/HTTPS certificate configuration
type TLSSpec struct {
	Provider  string `yaml:"provider,omitempty" json:"provider,omitempty"`   // DNS provider for DNS-01 challenge (e.g. "cloudflare")
	Challenge string `yaml:"challenge,omitempty" json:"challenge,omitempty"` // "tls" (default) or "dns"
}

// StorageSpec defines external storage configuration
type StorageSpec struct {
	ExternalDevice string `yaml:"externalDevice,omitempty" json:"externalDevice,omitempty"`
	MountPoint     string `yaml:"mountPoint,omitempty" json:"mountPoint,omitempty"`
	// DataDir is the root directory for service data (default "/opt/data").
	DataDir string `yaml:"dataDir,omitempty" json:"dataDir,omitempty"`
	// BackupDir is the directory for local backups (default "/opt/backups").
	BackupDir string `yaml:"backupDir,omitempty" json:"backupDir,omitempty"`
	// MediaPath is the path for media storage (Jellyfin, Immich, etc.).
	MediaPath string `yaml:"mediaPath,omitempty" json:"mediaPath,omitempty"`
}

// NetworkSpec defines network configuration
type NetworkSpec struct {
	Mode    string `yaml:"mode" json:"mode"` // "local", "public", "hybrid"
	Subnet  string `yaml:"subnet,omitempty" json:"subnet,omitempty"`
	Gateway string `yaml:"gateway,omitempty" json:"gateway,omitempty"`
	// MTU for the Docker network (default 1500).
	MTU int `yaml:"mtu,omitempty" json:"mtu,omitempty"`
	// IPv6 enables IPv6 on the Docker network.
	IPv6 bool `yaml:"ipv6,omitempty" json:"ipv6,omitempty"`
}

// ComputeSpec defines compute tier configuration
type ComputeSpec struct {
	Tier string `yaml:"tier" json:"tier"` // "low", "standard", "high"
}

// SSHSpec defines SSH configuration
type SSHSpec struct {
	KeyPath string `yaml:"keyPath,omitempty" json:"keyPath,omitempty"`
	User    string `yaml:"user,omitempty" json:"user,omitempty"`
	Port    int    `yaml:"port,omitempty" json:"port,omitempty"`
	// PermitRootLogin controls sshd PermitRootLogin ("no", "prohibit-password", etc.).
	PermitRootLogin string `yaml:"permitRootLogin,omitempty" json:"permitRootLogin,omitempty"`
	// PasswordAuth enables/disables password authentication in sshd.
	PasswordAuth *bool `yaml:"passwordAuth,omitempty" json:"passwordAuth,omitempty"`
	// MaxAuthTries limits authentication attempts per connection.
	MaxAuthTries int `yaml:"maxAuthTries,omitempty" json:"maxAuthTries,omitempty"`
}

const (
	// NodeRoleMain is the canonical role for the homelab control node. The
	// main node owns identity, StackKits control state, and the PaaS UI.
	NodeRoleMain = "main"
	// NodeRoleControlPlane is a compatibility alias for NodeRoleMain.
	NodeRoleControlPlane = "control-plane"
	// NodeRoleStandalone is a compatibility alias for a single-node main.
	NodeRoleStandalone = "standalone"
	NodeRoleWorker     = "worker"
	NodeRoleStorage    = "storage"
)

// CanonicalNodeRole maps compatible legacy role names to the BaseKit v1 role
// vocabulary used for validation and placement decisions.
func CanonicalNodeRole(role string) string {
	switch role {
	case "", NodeRoleMain, NodeRoleControlPlane, NodeRoleStandalone:
		return NodeRoleMain
	case NodeRoleWorker:
		return NodeRoleWorker
	case NodeRoleStorage:
		return NodeRoleStorage
	default:
		return role
	}
}

// IsMainNodeRole reports whether role identifies the homelab main node.
func IsMainNodeRole(role string) bool {
	return CanonicalNodeRole(role) == NodeRoleMain
}

// IsKnownNodeRole reports whether role is part of the supported BaseKit node
// vocabulary or one of its compatibility aliases.
func IsKnownNodeRole(role string) bool {
	switch role {
	case "", NodeRoleMain, NodeRoleControlPlane, NodeRoleStandalone, NodeRoleWorker, NodeRoleStorage:
		return true
	default:
		return false
	}
}

// IsMultiNode reports whether the spec describes one homelab spread across
// multiple registered nodes.
func (s *StackSpec) IsMultiNode() bool {
	return s != nil && len(s.Nodes) > 1
}

// NodeSpec defines a deployment node
type NodeSpec struct {
	Name     string   `yaml:"name" json:"name"`
	Role     string   `yaml:"role" json:"role"` // "main", "worker", "storage"; aliases: "control-plane", "standalone"
	IP       string   `yaml:"ip" json:"ip"`
	Host     string   `yaml:"host,omitempty" json:"host,omitempty"` // hostname or FQDN
	Services []string `yaml:"services,omitempty" json:"services,omitempty"`
	// Per-node compute resources (from CUE #ComputeResources).
	CPUCores  int `yaml:"cpuCores,omitempty" json:"cpuCores,omitempty"`
	RAMGB     int `yaml:"ramGB,omitempty" json:"ramGB,omitempty"`
	StorageGB int `yaml:"storageGB,omitempty" json:"storageGB,omitempty"`
	// OS configuration for the node.
	OS *NodeOSSpec `yaml:"os,omitempty" json:"os,omitempty"`
}

// ---------------------------------------------------------------------------
// Extended spec types — derived from basement-kit CUE schemas.
// These capture the full Zielbild that StackKits need to generate all configs.
// ---------------------------------------------------------------------------

// SystemSpec maps to CUE #SystemConfig — host-level system settings.
type SystemSpec struct {
	// Timezone in IANA format (e.g. "Europe/Berlin"). Default: "UTC".
	Timezone string `yaml:"timezone,omitempty" json:"timezone,omitempty"`
	// Locale for the system (e.g. "en_US.UTF-8").
	Locale string `yaml:"locale,omitempty" json:"locale,omitempty"`
	// Swap policy: "disabled", "auto", "manual".
	Swap string `yaml:"swap,omitempty" json:"swap,omitempty"`
	// SwapSizeMB when Swap is "manual".
	SwapSizeMB int `yaml:"swapSizeMB,omitempty" json:"swapSizeMB,omitempty"`
	// UnattendedUpgrades: "disabled", "security" (default), "all".
	UnattendedUpgrades string `yaml:"unattendedUpgrades,omitempty" json:"unattendedUpgrades,omitempty"`
}

// DNSSpec maps to CUE #DNSConfig — DNS resolver settings.
type DNSSpec struct {
	// Servers lists upstream DNS resolvers (default: ["1.1.1.1", "8.8.8.8"]).
	Servers []string `yaml:"servers,omitempty" json:"servers,omitempty"`
	// LocalResolver enables a local DNS resolver (AdGuard Home, Unbound).
	LocalResolver bool `yaml:"localResolver,omitempty" json:"localResolver,omitempty"`
	// LocalResolverTool selects the local resolver tool ("adguard-home", "unbound").
	LocalResolverTool string `yaml:"localResolverTool,omitempty" json:"localResolverTool,omitempty"`
	// DoH enables DNS-over-HTTPS.
	DoH bool `yaml:"doh,omitempty" json:"doh,omitempty"`
	// DoHUpstream is the DoH upstream URL.
	DoHUpstream string `yaml:"dohUpstream,omitempty" json:"dohUpstream,omitempty"`
}

// VPNSpec maps to CUE #VPNConfig — VPN/overlay network settings.
type VPNSpec struct {
	// Enabled activates the VPN overlay.
	Enabled bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	// Type selects the VPN provider: "headscale", "tailscale", "wireguard", "netbird", "none".
	Type string `yaml:"type,omitempty" json:"type,omitempty"`
	// Subnet for the VPN network.
	Subnet string `yaml:"subnet,omitempty" json:"subnet,omitempty"`
	// Port for the VPN service.
	Port int `yaml:"port,omitempty" json:"port,omitempty"`
	// Headscale-specific configuration.
	Headscale *HeadscaleConfig `yaml:"headscale,omitempty" json:"headscale,omitempty"`
}

// HeadscaleConfig holds Headscale-specific VPN settings.
type HeadscaleConfig struct {
	ServerURL       string   `yaml:"serverUrl,omitempty" json:"serverUrl,omitempty"`
	Namespace       string   `yaml:"namespace,omitempty" json:"namespace,omitempty"`
	ExitNode        bool     `yaml:"exitNode,omitempty" json:"exitNode,omitempty"`
	AdvertiseRoutes []string `yaml:"advertiseRoutes,omitempty" json:"advertiseRoutes,omitempty"`
}

// FirewallSpec maps to CUE #FirewallPolicy — host firewall settings.
type FirewallSpec struct {
	// Enabled activates the firewall (default true).
	Enabled *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	// Backend: "ufw", "firewalld", "nftables".
	Backend string `yaml:"backend,omitempty" json:"backend,omitempty"`
	// DefaultInbound policy: "allow" or "deny" (default "deny").
	DefaultInbound string `yaml:"defaultInbound,omitempty" json:"defaultInbound,omitempty"`
	// Rules defines additional firewall rules.
	Rules []FirewallRuleSpec `yaml:"rules,omitempty" json:"rules,omitempty"`
	// RateLimit configures brute-force protection (fail2ban-style).
	RateLimit *RateLimitSpec `yaml:"rateLimit,omitempty" json:"rateLimit,omitempty"`
}

// FirewallRuleSpec defines a single firewall rule.
type FirewallRuleSpec struct {
	Port     int    `yaml:"port" json:"port"`
	Protocol string `yaml:"protocol,omitempty" json:"protocol,omitempty"` // "tcp", "udp", "both"
	Source   string `yaml:"source,omitempty" json:"source,omitempty"`     // IP/CIDR or "any"
	Action   string `yaml:"action,omitempty" json:"action,omitempty"`     // "allow", "deny"
	Comment  string `yaml:"comment,omitempty" json:"comment,omitempty"`
}

// RateLimitSpec configures brute-force / rate limiting on the firewall.
type RateLimitSpec struct {
	Enabled    bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	MaxRetries int  `yaml:"maxRetries,omitempty" json:"maxRetries,omitempty"`
	FindTime   int  `yaml:"findTime,omitempty" json:"findTime,omitempty"` // seconds
	BanTime    int  `yaml:"banTime,omitempty" json:"banTime,omitempty"`   // seconds
}

// ContainerRuntimeSpec maps to CUE #ContainerRuntime.
type ContainerRuntimeSpec struct {
	// Engine: "docker" (default) or "podman".
	Engine string `yaml:"engine,omitempty" json:"engine,omitempty"`
	// Rootless enables rootless container mode.
	Rootless bool `yaml:"rootless,omitempty" json:"rootless,omitempty"`
	// StorageDriver: "overlay2", "btrfs", "zfs", "vfs".
	StorageDriver string `yaml:"storageDriver,omitempty" json:"storageDriver,omitempty"`
	// DataRoot directory for container data (default "/var/lib/docker").
	DataRoot string `yaml:"dataRoot,omitempty" json:"dataRoot,omitempty"`
	// RegistryMirrors lists Docker registry mirrors.
	RegistryMirrors []string `yaml:"registryMirrors,omitempty" json:"registryMirrors,omitempty"`
	// LogDriver default for containers: "json-file", "journald", etc.
	LogDriver string `yaml:"logDriver,omitempty" json:"logDriver,omitempty"`
}

// BrandingSpec configures dashboard branding.
type BrandingSpec struct {
	// Color is the primary brand color (hex, e.g. "#4F46E5").
	Color string `yaml:"color,omitempty" json:"color,omitempty"`
	// DashboardTitle is the title shown on the dashboard.
	DashboardTitle string `yaml:"dashboardTitle,omitempty" json:"dashboardTitle,omitempty"`
}

// TunnelSpec maps to CUE tunnel addon — CGNAT/DS-Lite bypass configuration.
type TunnelSpec struct {
	// Enabled activates the tunnel.
	Enabled bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	// Provider: "cloudflare" or "pangolin".
	Provider string `yaml:"provider,omitempty" json:"provider,omitempty"`
	// Cloudflare-specific configuration.
	Cloudflare *CloudflareTunnelConfig `yaml:"cloudflare,omitempty" json:"cloudflare,omitempty"`
	// Pangolin-specific configuration.
	Pangolin *PangolinTunnelConfig `yaml:"pangolin,omitempty" json:"pangolin,omitempty"`
}

// CloudflareTunnelConfig holds Cloudflare Tunnel settings.
type CloudflareTunnelConfig struct {
	// TunnelName is the Cloudflare tunnel name.
	TunnelName string `yaml:"tunnelName,omitempty" json:"tunnelName,omitempty"`
	// ZeroTrust enables Cloudflare Zero Trust access policies.
	ZeroTrust bool `yaml:"zeroTrust,omitempty" json:"zeroTrust,omitempty"`
}

// PangolinTunnelConfig holds Pangolin settings.
type PangolinTunnelConfig struct {
	// ServerDomain is the Pangolin server domain.
	ServerDomain string `yaml:"serverDomain,omitempty" json:"serverDomain,omitempty"`
}

// DriftDetectionSpec configures Day-2 drift detection (advanced mode).
type DriftDetectionSpec struct {
	// Enabled activates drift detection.
	Enabled bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	// Schedule in cron format (default "0 */6 * * *").
	Schedule string `yaml:"schedule,omitempty" json:"schedule,omitempty"`
}

// NodeOSSpec defines the OS configuration for a node.
type NodeOSSpec struct {
	// Family: "debian" or "rhel".
	Family string `yaml:"family,omitempty" json:"family,omitempty"`
	// Distro: "ubuntu", "debian", "rocky", "alma".
	Distro string `yaml:"distro,omitempty" json:"distro,omitempty"`
	// Version of the distro (e.g. "24.04").
	Version string `yaml:"version,omitempty" json:"version,omitempty"`
}
