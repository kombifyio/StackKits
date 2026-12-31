// Package marketplace defines the optional Layer-3 Marketplace & Custom-Apps
// use case (ADR-0049 amended by ADR-0054 / D-2026-11-27-20 and D-2026-12-16-02).
//
// Coolify 4.7.5+ is the sole native engine, installed directly on Basement or
// Cloud nodes by the native StackKits host runtime (compose and opentofu
// targets). Curated StackKits core apps stay on OpenTofu Stage 1 over Compose
// and are never dual-managed by Coolify. Current-pin runtime evidence stays separate.
package marketplace

import "github.com/kombifyio/stackkits/foundation"

Package: foundation.#UseCasePackage & {
	metadata: {
		name:        "marketplace"
		useCaseRef:  "marketplace"
		displayName: "Marketplace"
		version:     "0.3.0"
		layer:       "application"
		category:    "marketplace"
		lifecycle:   "experimental"
		description: "Optional Layer-3 app store and custom-apps extensibility on the owner's homelab: Coolify 4.7.5+ as the sole native engine (never managing curated StackKits core apps)."
	}

	selection: {
		role: "optional"
		defaultTool: {
			moduleSlug: "coolify"
			role:       "primary"
			required:   true
			rationale:  "Digest-pinned Coolify 4.7.5+ (AUTOUPDATE=false) with PostgreSQL 15 and Redis 7 provides the 359-template app store and custom Git/Compose deployment behind Kit-Traefik, Access Gate and Pocket ID OIDC for owners and admins."
			capabilities: ["self-hosted-app-store", "custom-apps", "git-deploy"]
		}
		alternatives: []
	}

	defaultRuntimeProfile: "self-hosted-marketplace"
	runtimeProfiles: "self-hosted-marketplace": {
		displayName: "Self-hosted Marketplace"
		description: "Optional host-delivered Layer-3 application on a Basement or Cloud node behind the existing Kit-Traefik router, Access Gate and TLS 1.3. Coolify installs natively on compose and opentofu targets; current-pin runtime acceptance remains separate evidence."
		realization: "oss"
		placementModes: ["local-only", "standard"]
		managedServerlessEligible: false
		requiresControlPlane:      false
		requiresLocalBridge:       false
		notes: [
			"Coolify 4.7.5+ (AUTOUPDATE=false) is solely the optional Layer-3 Marketplace and Custom-Apps extensibility module (ADR-0054, D-2026-11-27-20). Curated StackKits core apps stay exclusively on OpenTofu Stage 1 over Compose; one execution and routing owner controls each workload.",
			"Kit-Traefik owns host ports 80/443, TLS 1.3 and Access Gate / TinyAuth forward-auth; Coolify's internal proxy stays disabled (NONE) and user traffic routes through the zero-custody coolify-cookie-scrubber sidecar. Both trust modes require stackkit-server.",
			"Pocket ID OIDC admits only owners and admins (allow_registration=false, auto_join_root_team=false; root admin pre-linked to the signed Pocket ID subject). Household users are not admitted automatically.",
			"Two-tier host trust boundary (ADR-0054 §3): default single-node native installation runs in single-node-trusted-owner mode and is NOT host-isolated (Coolify establishes Docker-bridge-scoped root SSH and Docker access, making a Coolify admin host-root-equivalent). For dedicated Extension VMs (isolated-extension-vm), the native executor enforces zero Core-host SSH, private RFC1918/CGNAT/ULA mesh listener on a non-80/443 port via mandatory coolify-cookie-scrubber, executor postconditions, and fail-closed trust-transition guards; multi-host plan-compiler RenderUnit emission, cross-node Core OIDC/CA custody handoff, and multi-host KVM test-window acceptance remain pending.",
			"Layer-3 deploy synergy (engine-agnostic layer3-extension/v1 seam, Coolify 4.7.5+ only in 1.0, no Dokploy): apply automatically bootstraps the dedicated kombify-agent-apps project (team 0, production) and a separate {read, write, deploy} Sanctum token. Dev (Gitea/Forgejo Git repositories) and Sites Factory (Compose exports with owner custom domains or *.kombify.me behind Option-A Kit-Traefik + coolify-cookie-scrubber) can deploy into kombify-agent-apps via stackkit coolify facade --execute or governed StackKits MCP tools (stackkit_coolify_describe, stackkit_coolify_deploy). Unapproved new public exposure fails closed (D-2026-11-20-06).",
			"Backup boundary: Kopia backs up all 8 Coolify control/storage volumes as quiesced, crash-consistent filesystem snapshots (not application-consistent pg_dump). User-deployed third-party store apps are NOT backed up automatically unless explicitly enrolled per single-app service via backupPolicy.marketplaceServices.",
			"Users run third-party applications on their own homelab; kombify does not host them. Current-pin runtime evidence remains pending (RUNTIME_EVIDENCE_SOURCE_MISMATCH); source contract completion does not claim released runtime support.",
		]
	}

	computeTiers: {
		low: {included: false, reason: "Marketplace requires the standard node envelope (host floor 2 CPU, 4 GB RAM, 20 GB storage; 2.25 GB RAM reservation)."}
		standard: {
			included:   true
			moduleSlug: "coolify"
			functions: ["self-hosted-app-store", "custom-apps", "git-deploy"]
			load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}
			notes: ["Declared policy envelope for Coolify, PostgreSQL 15 and Redis 7 (not a measured capacity claim). Each user-deployed store app requires its own host CPU, RAM and disk budget. Current-pin runtime acceptance remains separate."]
		}
		high: {
			included:   true
			moduleSlug: "coolify"
			functions: ["self-hosted-app-store", "custom-apps", "git-deploy"]
			load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}
			notes: ["Same Coolify installation graph as standard; additional host resources remain available for user-deployed store apps. No measured capacity guarantee."]
		}
	}

	tools: {
		coolify: {
			moduleSlug: "coolify"
			role:       "primary"
			required:   true
			rationale:  "Digest-pinned Coolify 4.7.5+ with PostgreSQL 15, Redis 7, zero-custody cookie-scrubber sidecar, Pocket ID OIDC (owners/admins), loopback API custody and Docker-bridge-scoped own-host SSH."
			capabilities: ["self-hosted-app-store", "custom-apps", "git-deploy", "rest-api"]
		}
	}

	connectors: stackkit: {
		kind:      "stackkit"
		name:      "stackkit"
		owner:     "stackkit"
		endpoint:  "/mcp"
		transport: "streamable-http"
		auth:      "stackkit-mcp-token"
		capabilities: ["lifecycle", "setup", "evidence"]
	}

	productApis: coolify: {
		protocol: "rest"
		basePath: "/api/v1"
		auth:     "stackkit-marketplace-node-custody"
		purpose:  "Loopback-only Coolify API held in node-private custody (0600). Apply automatically bootstraps kombify-agent-apps and a separate {read, write, deploy} token (never read:sensitive or delete) executed live via stackkit coolify facade call --execute and governed StackKits MCP (stackkit_coolify_describe, stackkit_coolify_deploy) for Dev Git and Sites Factory Compose deployments."
	}

	lifecycle: foundation.#StandardUseCaseLifecycle & {
		stages: setup: {}
	}

	evidence: {
		healthChecks: ["marketplace-bootstrap-ready"]
		required: ["admin-bootstrap", "pocketid-login", "private-ui", "route-owner", "backup", "restore", "runtime-owner", "removal"]
	}

	setup: {
		defaultPolicy: "automatic"
		drops: [{
			name:        "marketplace-owner-bootstrap"
			policy:      "automatic"
			description: "Module-owned automatic Coolify bootstrap during apply: binds root admin to the signed Pocket ID owner subject, restricts Pocket ID OIDC to owners/admins, closes public registration, disables auto-update, sets internal proxy to NONE, issues the least-privilege loopback API token and establishes Docker-bridge-scoped own-host SSH."
		}]
	}

	agentSurface: {
		productAlternatives: ["coolify"]
		equipPolicy:  "on-generate"
		lifecycleMcp: {}
		productMcps: []
		apis: [{
			id:       "coolify"
			protocol: "rest"
			purpose:  "Loopback-only Coolify API held in node-private custody. The dedicated kombify-agent-apps facade and engine-agnostic layer3-extension/v1 executor allow read, write and deploy only (no read:sensitive, no delete; logs come from StackKits redacted host snapshots per ADR-0051) and execute live via stackkit coolify facade --execute or StackKits MCP (stackkit_coolify_describe, stackkit_coolify_deploy; new public exposure fails closed without D-2026-11-20-06 approval)."
			auth:     "stackkit-marketplace-node-custody"
		}]
		skills: [{
			id:       "marketplace-operations"
			audience: "stack-operator"
			source:   "stackkits"
			path:     "use-cases/marketplace/agent/operations/SKILL.md"
		}]
		cliHelpers: [{
			command: "stackkit agent mcp-config"
			purpose: "Configure the existing StackKits lifecycle MCP endpoint. Write actions retain native Owner authorization and sealed execution admission."
		}, {
			command: "stackkit status"
			purpose: "Read the applied Marketplace runtime and custody through the current resolved Plan."
		}, {
			command: "stackkit verify"
			purpose: "Verify the admitted Marketplace runtime using the exact compiler and resolved Plan binding."
		}, {
			command: "stackkit service"
			purpose: "Run native Coolify Marketplace start, stop, restart or bounded logs with the current Owner authorization."
		}, {
			command: "stackkit backup run"
			purpose: "Run Kopia snapshots for the 8 Coolify control volumes (use stackkit backup restore and stackkit backup restore activate <restore-result-id> --owner-approve for staged restore, or --marketplace-service for an explicitly enrolled single-app store service)."
		}, {
			command: "stackkit use-cases upgrade marketplace"
			purpose: "Run a checkpointed, forward-only Coolify 4.x upgrade that snapshots volumes and private runtime custody before applying the admitted release."
		}, {
			command: "stackkit coolify facade describe"
			purpose: "Inspect the Layer-3 kombify-agent-apps deploy contract, allowed tools, token scopes, trust posture and custody readiness (read-only, secret-free)."
		}, {
			command: "stackkit coolify facade call"
			purpose: "Evaluate authorization policy or run live governed kombify-agent-apps operations (--execute) for status, deploy (custom, dev-git, sites-factory), restart and application domain-bind behind Option-A Kit-Traefik + cookie-scrubber."
		}, {
			command: "stackkit remove"
			purpose: "Remove only the admitted own-host Marketplace resources. Data and custody remain by default; explicit deletion requires --delete-data under the canonical signed removal contract."
		}]
		nodeAccess: coolify: {
			auth: {kind: "header", headerName: "Authorization", prefix: "Bearer"}
			credential: "scoped-key"
			grants: [{allows: "hosting-read", permissions: ["read"]}]
			household: "closed"
		}
		configBaseline: {
			status: "omitted"
			reason: "The native executor renders the digest-pinned Marketplace artifacts and private custody from the resolved Plan. This package declares no competing product configuration file."
		}
	}
}
