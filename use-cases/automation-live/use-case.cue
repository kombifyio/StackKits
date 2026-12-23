// Package automation defines the public Automation use case package.
//
// The public export carries the visual workflow editors (owner-operated n8n
// default and MIT-core Activepieces Community Edition alternative on workload
// automation-workflows) and the explicit ntfy live relay (workload
// automation-notifications).
package automation

import "github.com/kombifyio/stackkits/foundation"

Package: foundation.#UseCasePackage & {
	metadata: {
		name:        "automation"
		useCaseRef:  "automation"
		displayName: "Automation"
		version:     "0.1.0"
		layer:       "application"
		category:    "automation"
		lifecycle:   "experimental"
		description: "Self-hosted visual workflows with n8n (owner-operated default on home hardware or owner's own VPS, Sustainable Use License; never kombify-managed) or Activepieces Community Edition (MIT core, home and cloud) plus optional live notifications through a private ntfy relay. Runs without a kombify plan."
	}

	selection: {
		role: "optional"
		defaultTool: {
			moduleSlug: "n8n"
			role:       "primary"
			required:   true
			rationale:  "Self-hosted n8n visual workflow editor with its PostgreSQL 18 database, custody encryption key (owner-only .env in Stage 1 Compose, _FILE reader in native Docker OpenTofu), private route and telemetry disabled (Sustainable Use License: owner-operated hardware or self-managed VPS only; never kombify-managed)."
			capabilities: ["visual-workflows", "workflow-editor", "scheduled-automation", "webhook-automation"]
		}
		alternatives: [{
			moduleSlug: "activepieces"
			role:       "primary"
			required:   false
			rationale:  "MIT-core visual workflow alternative (Activepieces 0.95.0 CE + PostgreSQL 18 + Valkey, Deno code sandbox) available on home and cloud kits."
			capabilities: ["visual-workflows", "workflow-editor", "scheduled-automation", "webhook-automation"]
		}]
	}

	defaultRuntimeProfile: "self-hosted-n8n"
	runtimeProfiles: {
		"self-hosted-n8n": {
			displayName: "Self-hosted n8n visual workflows (owner hardware)"
			description: "n8n and its PostgreSQL 18 run as one workload (automation-workflows) on one owner-selected home node through Standalone Compose or the OpenTofu wrapper."
			realization: "oss"
			placementModes: ["local-only", "standard"]
			managedServerlessEligible: false
			requiresControlPlane:      false
			requiresLocalBridge:       false
			notes: [
				"n8n Sustainable Use License permits owner-operated personal, non-commercial and internal business use; never offered as a kombify-managed hosted service.",
				"The editor route is private (local or remote-private HTTPS only), never exposed publicly by default. Telemetry and version checks are off.",
				"Backup covers PostgreSQL and /home/node/.n8n while N8N_ENCRYPTION_KEY stays in local owner custody. Single-instance n8n does not auto-pause active triggers after a restore.",
			]
		}
		"self-hosted-activepieces": {
			displayName: "Self-hosted Activepieces visual workflows (MIT core)"
			description: "Activepieces Community Edition (AP_EDITION=ce), PostgreSQL 18 and Valkey run as an alternative of workload automation-workflows on home or cloud kits through Standalone Compose or the OpenTofu wrapper."
			realization: "oss"
			placementModes: ["local-only", "standard"]
			managedServerlessEligible: false
			requiresControlPlane:      false
			requiresLocalBridge:       false
			notes: [
				"Activepieces Community Edition is MIT-licensed and runs on both owner home hardware and cloud kits.",
				"Runs with AP_EXECUTION_MODE=SANDBOX_CODE_ONLY, private route only (local or remote-private), and telemetry/cloud auth disabled.",
				"Backup covers PostgreSQL and /root/.activepieces while the custodied encryption-key derives the 32-hex AP_ENCRYPTION_KEY deterministically. Active triggers do not auto-pause after a restore.",
			]
		}
		"self-hosted-ntfy-live": {
			displayName: "Self-hosted live notification relay"
			description: "The ntfy live relay runs as one optional add-on workload (automation-notifications) on one owner-selected node through Standalone Compose or the OpenTofu wrapper."
			realization: "oss"
			placementModes: ["local-only", "standard"]
			managedServerlessEligible: false
			requiresControlPlane:      false
			requiresLocalBridge:       false
			notes: [
				"The relay forwards only to currently connected clients; offline notifications are lost.",
				"The route is administrator-only and private, never a public or edge route.",
			]
		}
	}

	computeTiers: {
		low: {included: false, reason: "n8n and its PostgreSQL database require the standard 4 GiB host floor."}
		standard: {included: true, moduleSlug: "n8n", functions: ["visual-workflows", "workflow-editor", "scheduled-automation", "webhook-automation"], load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}, notes: ["Self-hosted n8n and PostgreSQL 18; resource reservations are configured policy."]}
		high: {included: true, moduleSlug: "n8n", functions: ["visual-workflows", "workflow-editor", "scheduled-automation", "webhook-automation"], load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}, notes: ["Same application and reservation as standard."]}
	}

	tools: {
		n8n: {
			moduleSlug: "n8n"
			role:       "primary"
			required:   true
			rationale:  "Digest-pinned n8n 3.7.5 visual workflow editor with PostgreSQL 18 in one bundle, custody encryption key (owner-only .env in Stage 1 Compose, _FILE reader in native Docker OpenTofu) and private route."
			capabilities: ["visual-workflows", "workflow-editor", "scheduled-automation", "webhook-automation"]
		}
		activepieces: {
			moduleSlug: "activepieces"
			role:       "supporting"
			required:   false
			rationale:  "Digest-pinned Activepieces 0.95.0 Community Edition (MIT core) with PostgreSQL 18, Valkey, Deno code sandbox and deterministic 32-hex custody encryption key."
			capabilities: ["visual-workflows", "workflow-editor", "scheduled-automation", "webhook-automation"]
		}
		"ntfy-live": {
			moduleSlug: "ntfy-live"
			role:       "supporting"
			required:   false
			rationale:  "Explicit live-only ntfy relay for connected clients, with no queue, native accounts, attachments or Web Push; never a durable push substitute."
			capabilities: ["live-notifications"]
		}
	}

	connectors: stackkit: {
		kind:      "stackkit"
		name:      "stackkit"
		owner:     "stackkit"
		endpoint:  "/mcp"
		transport: "streamable-http"
		auth:      "stackkit-mcp-token"
		capabilities: ["lifecycle", "evidence"]
	}

	setup: {
		defaultPolicy: "manual"
		drops: [{
			name:        "n8n-owner-ui-setup"
			policy:      "manual"
			description: "Open https://automation-workflows.<domain> from an enrolled home device to create the first n8n owner account in n8n's own setup screen. StackKits manages the PostgreSQL password and N8N_ENCRYPTION_KEY in local custody."
		}, {
			name:        "activepieces-owner-ui-setup"
			policy:      "manual"
			description: "Open https://automation-workflows.<domain> from an enrolled private device to create the first Activepieces owner account. StackKits manages PostgreSQL password, JWT secret and deterministic 32-hex AP_ENCRYPTION_KEY in local custody."
		}, {
			name:        "ntfy-live-delivery-check"
			policy:      "on_demand"
			description: "Verify a connected live subscriber receives the private node delivery check and no cached replay remains; no upstream administrator login is claimed."
		}]
	}

	evidence: {
		healthChecks: ["n8n-http", "activepieces-http", "ntfy-live-http"]
		required: ["route", "backup", "runtime-owner", "removal"]
	}

	lifecycle: foundation.#StandardUseCaseLifecycle

	agentSurface: {
		equipPolicy: "on-generate"
		lifecycleMcp: {}
		productMcps: []
		apis: [{
			id:           "ntfy-live-api"
			alternatives: ["ntfy-live"]
			protocol:     "rest"
			purpose:      "POST /topic and GET /topic/json for connected live delivery through the owner-only private route; no queued replay."
			auth:         "owner-private-route"
		}]
		skills: [{
			id:           "n8n"
			audience:     "stack-operator"
			source:       "stackkits"
			path:         "use-cases/automation-live/agent/n8n/SKILL.md"
			alternatives: ["n8n"]
		}, {
			id:           "activepieces"
			audience:     "stack-operator"
			source:       "stackkits"
			path:         "use-cases/automation-live/agent/activepieces/SKILL.md"
			alternatives: ["activepieces"]
		}, {
			id:           "ntfy-live"
			audience:     "stack-operator"
			source:       "stackkits"
			path:         "use-cases/automation-live/agent/ntfy-live/SKILL.md"
			alternatives: ["ntfy-live"]
		}]
		cliHelpers: [{
			command:      "stackkit setup automation-notifications --owner-approve"
			alternatives: ["ntfy-live"]
			purpose:      "Run the live-only ntfy delivery and no-replay check through the admitted node transport."
		}, {
			command:      "stackkit notify backup-digest --dry-run"
			alternatives: ["ntfy-live"]
			purpose:      "Preview the secret-free owner backup digest without sending it."
		}, {
			command:      "stackkit agent mcp-config"
			alternatives: ["n8n", "activepieces", "ntfy-live"]
			purpose:      "Print the stackkit lifecycle MCP client connection."
		}]
		configBaseline: {
			status: "omitted"
			reason: "Visual workflow editors keep flows and encrypted credentials in their own PostgreSQL and data volume (n8n under /home/node/.n8n, Activepieces under /root/.activepieces); the ntfy live relay keeps no message data."
		}
	}
}
