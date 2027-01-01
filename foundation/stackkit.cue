// Package foundation - shared StackKit composition schema
package foundation

// #ServiceDefinition defines a deployable service
#ServiceDefinition: {
	// Service identifier (DNS-compatible)
	name: =~"^[a-z][a-z0-9-]+$"

	// Display name
	displayName?: string

	// Service category (for grouping/filtering)
	category?: string

	// Whether this service is required
	required?: bool

	// Service implementation status
	status?: "implemented" | "planned" | "beta" | "deprecated"

	// Placement constraints
	placement?: {
		nodeType?: string
		strategy?: string
		...
	}

	// Service type
	type: #ServiceType

	// Container image
	image: string

	// Image tag. Deliberately has no default: every service must pin its
	// tag explicitly. A silent *"latest" default contradicts deterministic
	// Day-1 deployments (Golden Rules §7.1) and caused real pre-pull
	// failures in release gates.
	tag: string

	// Upstream watch coordinates (ADR-0028). Authoring SSOT for the Admin
	// tool_release_watch job; synced to sk_tool_watch by `stackkit module
	// release`. Watch metadata only — deliberately NOT part of the module
	// contract hash, so watch-config changes never force a version bump.
	upstream?: {
		// GitHub source for releases and GHSA advisories, e.g. "traefik/traefik".
		github?: {
			repo: =~"^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$"
		}

		// Container registry to watch for tags/digests. Defaults to the
		// service image when omitted.
		registry?: {
			image: string
		}

		// Auto-bump aggressiveness for update candidates.
		track: "patch" | *"minor" | "major"

		// Variant line to stay within for non-plain-semver tags
		// (e.g. "16-alpine", "apache"). Required whenever the pinned tag
		// carries a variant suffix.
		pinLine?: string

		// OSV.dev coordinates (secondary advisory source).
		osv?: {
			ecosystem: string
			name:      string
		}
	}

	// Service description
	description?: string

	// Service dependencies (other service names)
	needs: [...string] | *[]

	// Target node (optional, defaults to "main")
	node?: string

	// Network configuration
	network: #ServiceNetworkConfig

	// Health check (overrides default)
	healthCheck?: #HealthCheck

	// Resource limits
	resources?: #ResourceLimits

	// Security context (overrides default)
	securityContext?: #ContainerSecurityContext

	// Access policy. Required for every Traefik-routed service: no
	// exposure without an explicit policy (Golden Rules §4.1/§4.8).
	accessPolicy?: #AccessPolicy
	if network.traefik != _|_ {
		if network.traefik.enabled {
			accessPolicy: #AccessPolicy
		}
	}

	// Environment variables
	environment?: [string]: string

	// Environment from secrets
	environmentSecrets?: [string]: =~"^secret://"

	// Volume mounts
	volumes?: [...#VolumeMount]

	// Service-specific configuration (varies by service)
	config?: [string]: _

	// Restart policy
	restartPolicy: "always" | "unless-stopped" | "on-failure" | "no" | *"unless-stopped"

	// Logging override
	logging?: #LoggingConfig

	// Labels for service discovery
	labels?: [string]: string

	// Whether service is enabled
	enabled: bool | *true

	// Output URLs and access information
	// url is optional — internal services (databases, caches) may omit it
	output?: {
		url?:        string
		description: string
		credentials?: {
			defaultUser?: string
			note:         string
		}
	}

	// Subdomain routing configuration for domain computation.
	// key = Terraform local.domains map key.
	// nested = subdomain for own-domain mode ({nested}.{domain}).
	// flat = subdomain suffix for kombify.me mode ({prefix}-{flat}.{domain}).
	subdomain?: {
		key:    =~"^[a-z][a-z0-9_]*$"
		nested: =~"^[a-z][a-z0-9-]*$"
		flat:   =~"^[a-z][a-z0-9-]*$"
	}

	// Dashboard card configuration for the generated homelab dashboard.
	dashboard?: {
		// HTML entity for the card icon (e.g., "&#128100;")
		icon: string
		// Display order within section (lower = first)
		order: int & >=0
		// Dashboard section grouping
		section: "Platform" | "Applications"
		// Layer badge label (e.g., "L1 · IdP")
		badge: string
		// Terraform enable variable name. Omit for always-shown services.
		enableVar?: =~"^enable_[a-z_]+$"
	}

	// Allow additional custom fields for service-specific extensions
	...
}

// #ServiceClient is one official client of an application: a store entry or
// a direct installer download for one platform.
#ServiceClient: {
	platform: "android" | "ios" | "windows" | "macos" | "linux"
	kind:     "store" | "download"
	url:      =~"^https://.+"
}

// #ApplicationPresentation is the catalog presentation of one application:
// our guide for it, its official clients (store entries and installer
// downloads) and the upstream vendor. It lives on the module (keyed by the
// catalog application id, metadata.name), separate from the Node Hub
// dashboard card. Vendor-published URLs only; never a mirror or a guess.
#ApplicationPresentation: {
	// Public kombify guide for the application (the Mintlify use-case or app guide).
	guideUrl?: =~"^https://docs[.]kombify[.]io/.+"
	// Official end-user clients: store entries and installer downloads.
	clients?: [...#ServiceClient]
	// The upstream project behind the application: who makes it, where its
	// own documentation and website live, its license, and where users can
	// support its developers.
	vendor?: #ServiceVendor
	// Whether kombify dashboards may show the application inside a window
	// (a cross-site frame on kombify.io). Absent means "blocked". "allowed"
	// only for an application that works framed: no frame-busting, and a
	// sign-in that completes inside a cross-site frame. Its route then
	// answers `Content-Security-Policy: frame-ancestors 'self'
	// https://kombify.io` without `X-Frame-Options`. Behind the Homelab sign-in
	// the frame asks once for a sign-in confirmed in its own window.
	embed?: "allowed" | "blocked"
}

// #ServiceVendor describes the upstream project of an application.
#ServiceVendor: {
	name:     string
	website?: =~"^https://.+"
	// The vendor's own product documentation (ours is guideUrl).
	docs?: =~"^https://.+"
	// SPDX license identifier, e.g. "AGPL-3.0".
	license?: string
	// Where users can support the developers: donate, sponsor or buy.
	support?: [...{
		kind: "donate" | "sponsor" | "purchase"
		url:  =~"^https://.+"
	}]
}

// #ServiceType categorizes services (comprehensive homelab taxonomy)
#ServiceType:
	// Infrastructure
	"reverse-proxy" | "load-balancer" | "ingress" | "vpn" | "vpn-client" | "dns" | "infrastructure" |
	// Platform
	"paas" | "container-manager" | "compose-manager" | "cluster" |
	// Identity & Security
	"auth" | "directory" | "pki" | "security" |
	// Data
	"database" | "cache" | "storage" | "block-storage" | "distributed-storage" |
	// Application Tiers
	"backend" | "frontend" | "application" | "api" |
	// Observability
	"monitoring" | "metrics" | "metrics-aggregation" | "dashboards" | "dashboard" |
	"logging" | "logs" | "log-shipper" | "uptime" | "observability" | "alerting" |
	// DevOps
	"ci-cd" | "gitops" | "registry" | "backup" | "disaster-recovery" | "automation" |
	// Management
	"management" |
	// Specialized
	"media" | "photos" | "vault" | "object-storage" | "test" | "custom"

// #ServiceNetworkConfig defines service networking
#ServiceNetworkConfig: {
	// Port mappings
	ports?: [...#PortMapping]

	// Traefik integration
	traefik?: {
		enabled: bool | *false
		rule?:   string
		tls?:    bool | *true
		port?:   int // Target port for Traefik
		middlewares?: [...string]
	}

	// Network mode
	mode: "bridge" | "host" | "none" | *"bridge"

	// Networks to join
	networks?: [...string]
}

// #PortMapping defines a port mapping
#PortMapping: {
	host?:        uint16 & >0 & <=65535
	container:    uint16 & >0 & <=65535
	protocol:     "tcp" | "udp" | *"tcp"
	description?: string // Optional description for documentation
}

// #ResourceLimits defines container resource constraints
#ResourceLimits: {
	// Memory limit (e.g., "512m", "2g")
	memory?: string

	// Memory maximum (alias)
	memoryMax?: string

	// Memory reservation
	memoryReservation?: string

	// CPU limit (e.g., 0.5, 2.0)
	cpus?: number

	// CPU shares
	cpuShares?: int

	// Storage limit
	storage?: string
}

// #VolumeMount defines a volume mount
#VolumeMount: {
	// Source (host path or volume name)
	source: string

	// Container path
	target: string

	// Volume type
	type: "bind" | "volume" | "tmpfs" | *"volume"

	// Description for documentation
	description?: string

	// Read-only mount
	readOnly: bool | *false

	// Backup this volume
	backup: bool | *true

	// Volume driver options
	driverOpts?: [string]: string
}

// #SupportedOS lists supported operating systems
#SupportedOS: *"ubuntu-26" | "ubuntu-24" | "ubuntu-22" | "debian-12" | "debian-11" |
	"rocky-9" | "alma-9" | "raspbian-12"
