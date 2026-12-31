// Package dev defines the realigned Agent-First Developer Platform use case
// package (D-2026-12-16-02).
//
// Focuses on self-hosted Git (Gitea/Forgejo), coding agent orchestrators and
// sandboxed harnesses (T3 Code / Workbench host, OpenCode, OpenHands),
// self-hosted CI/CD workflows and Linux KVM-gated test emulators — without
// browser IDEs or standalone Guacamole remote desktop.
package dev

import "github.com/kombifyio/stackkits/foundation"

Package: foundation.#UseCasePackage & {
	metadata: {
		name:        "dev"
		useCaseRef:  "dev"
		displayName: "Developer Platform"
		version:     "0.2.0"
		layer:       "application"
		category:    "dev"
		lifecycle:   "experimental"
		description: "Agent-first developer platform: private Git hosting (Gitea or Forgejo), coding agent orchestrators and sandboxed harnesses (T3 Code / Workbench host, OpenCode, OpenHands), host-Docker-socket-free CI/CD (Woodpecker CI, Forgejo Actions Runner), Linux KVM-gated test emulators (Redroid, dockur/windows), and headless Chromium/Playwright testing (Browserless)."
	}

	selection: {
		role: "optional"
		defaultTool: {
			moduleSlug: "gitea"
			role:       "primary"
			required:   true
			rationale:  "Gitea provides private source control with local account custody."
			capabilities: ["source-control", "git-hosting", "developer-collaboration"]
		}
		alternatives: [{
			moduleSlug: "forgejo"
			role:       "primary"
			required:   false
			rationale:  "Forgejo is the community-governed Git forge alternative on the same dev route and custody contract."
			capabilities: ["source-control", "git-hosting", "developer-collaboration"]
		}]
	}

	defaultRuntimeProfile: "self-hosted-dev"
	runtimeProfiles: "self-hosted-dev": {
		displayName: "Self-hosted Git Hosting"
		description: "Gitea runs on one owner-selected node through Standalone Compose. SQLite, repositories, LFS data and configuration persist."
		realization: "oss"
		placementModes: ["local-only", "standard"]
		managedServerlessEligible: false
		requiresControlPlane:      false
		requiresLocalBridge:       false
		notes: [
			"Use the local owner account over the declared HTTPS route. Native Git authentication does not use a browser login gate. SSH and CI runners are separate future selections.",
			"Optional Layer-3 deployment synergy: when Marketplace (Coolify 4.7.5+) is also installed on the homelab, Gitea/Forgejo repositories can deploy into Coolify's dedicated kombify-agent-apps project via the engine-agnostic layer3-extension/v1 seam (stackkit coolify facade call --tool deploy --project kombify-agent-apps --origin dev-git --execute or StackKits MCP stackkit_coolify_deploy) behind Kit-Traefik and coolify-cookie-scrubber. Marketplace stays strictly optional and Dev installs no CI runner.",
		]
	}

	computeTiers: {
		low: {included: false, reason: "The first Git hosting path uses the standard profile."}
		standard: {included: true, moduleSlug: "gitea", functions: ["source-control", "git-hosting", "developer-collaboration"], load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}, notes: ["Repository growth requires a separate disk budget. No CI runner is included."]}
		high: {included: true, moduleSlug: "gitea", functions: ["source-control", "git-hosting", "developer-collaboration"], load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}, notes: ["Same Git hosting runtime as standard."]}
	}

	tools: {
		gitea: {
			moduleSlug: "gitea"
			role:       "primary"
			required:   true
			rationale:  "Pinned rootless Gitea with native authentication and private repositories."
			capabilities: ["source-control", "git-hosting", "developer-collaboration"]
		}
		forgejo: {
			moduleSlug: "forgejo"
			role:       "primary"
			required:   false
			rationale:  "Pinned rootless Forgejo alternative with native authentication and private repositories."
			capabilities: ["source-control", "git-hosting", "developer-collaboration"]
		}
		"workbench-host": {
			moduleSlug: "workbench-host"
			role:       "supporting"
			required:   false
			rationale:  "Optional headless T3 Code / Workbench orchestrator host (`kombify serve`) from the exact published Workbench Cloud Linux archive."
			capabilities: ["user-host-agent-execution"]
		}
		opencode: {
			moduleSlug: "opencode"
			role:       "supporting"
			required:   false
			rationale:  "Optional sandboxed OpenCode Server (`opencode serve`) running under gVisor (`runsc`) with persistent state/workspace and no host Docker socket."
			capabilities: ["user-host-agent-execution"]
		}
		openhands: {
			moduleSlug: "openhands"
			role:       "supporting"
			required:   false
			rationale:  "Optional sandboxed coding agent harness (moved from Private AI per D-2026-12-16-02): runs inside one gVisor-isolated container with its own workspace volume and no host Docker socket."
			capabilities: ["agent-harness"]
		}
		woodpecker: {
			moduleSlug: "woodpecker"
			role:       "supporting"
			required:   false
			rationale:  "Optional host-Docker-socket-free Woodpecker CI v3 control plane paired with a gVisor (`runsc`) local-backend agent."
			capabilities: ["ci-cd", "build-pipelines"]
		}
		"forgejo-runner": {
			moduleSlug: "forgejo-runner"
			role:       "supporting"
			required:   false
			rationale:  "Optional Forgejo Actions Runner executing inside gVisor (`runsc`) in host mode (`docker_host: \"-\"`) without host Docker socket or DinD exposure."
			capabilities: ["ci-cd", "workflow-runner"]
		}
		redroid: {
			moduleSlug: "redroid"
			role:       "supporting"
			required:   false
			rationale:  "Optional ephemeral Android 16 container over private ADB; requires verified Linux /dev/kvm and Android binder/ashmem kernel support and uses a non-backed-up disk."
			capabilities: ["android-emulator", "ephemeral-test-devices"]
		}
		"dockur-windows": {
			moduleSlug: "dockur-windows"
			role:       "supporting"
			required:   false
			rationale:  "Optional ephemeral KVM Windows test VM with built-in Web-VNC behind private forward-auth; requires verified Linux /dev/kvm and uses a non-backed-up disk."
			capabilities: ["windows-test-vm", "ephemeral-test-devices"]
		}
		browserless: {
			moduleSlug: "browserless"
			role:       "supporting"
			required:   false
			rationale:  "Optional stateless headless Chromium/Playwright browser grid (standard container, no /dev/kvm required) authenticated by custody TOKEN."
			capabilities: ["headless-browser-grid", "playwright-testing"]
		}
	}

	lifecycle: foundation.#StandardUseCaseLifecycle
	evidence: {healthChecks: ["gitea-http", "forgejo-http"], required: ["route", "backup", "runtime-owner", "removal"]}
	setup: {
		defaultPolicy: "on_demand"
		drops: [
			{name: "gitea-owner-login", policy: "on_demand", description: "Verify the existing custodied administrator through the exact applied workload and record the plan-bound setup result."},
			{name: "forgejo-owner-login", policy: "on_demand", description: "Verify the existing custodied administrator through the exact applied workload and record the plan-bound setup result."},
		]
	}
	agentSurface: {
		equipPolicy: "on-generate"
		lifecycleMcp: {}
		productMcps: []
		apis: [{id: "workbench-host-jobs", protocol: "rest", purpose: "Optional host execution through Connect's existing workbench_host_task/workbench_host_result tools; explicit plain-profile assignment is required.", auth: "Gateway-signed run-bound capability lease"}, {
			id:       "git-hosting"
			protocol: "rest"
			purpose:  "Observe the existing administrator through the selected upstream application's admitted API; application features remain upstream-owned."
			auth:     "custodied-owner-login"
		}]
		skills: [{
			id:       "owner-setup"
			audience: "stack-operator"
			source:   "stackkits"
			path:     "use-cases/dev/agent/owner-setup/SKILL.md"
		}, {
			id:       "agent-harness"
			audience: "stack-operator"
			source:   "stackkits"
			path:     "use-cases/dev/agent/agent-harness/SKILL.md"
		}, {
			id:       "opencode"
			audience: "stack-operator"
			source:   "stackkits"
			path:     "use-cases/dev/agent/opencode/SKILL.md"
		}, {
			id:       "ci-workflows"
			audience: "stack-operator"
			source:   "stackkits"
			path:     "use-cases/dev/agent/ci-workflows/SKILL.md"
		}, {
			id:       "test-emulators"
			audience: "stack-operator"
			source:   "stackkits"
			path:     "use-cases/dev/agent/test-emulators/SKILL.md"
		}]
		cliHelpers: [{
			command: "stackkit setup dev --owner-approve --json"
			purpose: "Verify the existing local administrator after apply using the plan-bound setup flow and existing secret custody."
		}, {
			command: "stackkit coolify facade call --tool deploy --project kombify-agent-apps --origin dev-git --name <app> --git-repo <repo-url> --execute --json"
			purpose: "Optional Layer-3 deployment synergy when Marketplace (Coolify 4.7.5+) is installed: deploy a Gitea/Forgejo repository into kombify-agent-apps behind Kit-Traefik + cookie-scrubber without installing a CI runner."
		}, {
			command: "stackkit agent mcp-config"
			purpose: "Connect to the existing StackKits lifecycle MCP."
		}]
		nodeAccess: {
			for forge in ["gitea", "forgejo"] {
				(forge): {
					auth: {kind: "header", headerName: "Authorization", prefix: "Token"}
					credential: "scoped-key"
					grants: [{allows: "code-read", permissions: ["read:issue", "read:notification", "read:organization", "read:repository", "read:user"]}]
					limit:     "The token belongs to the owner account, so it reads every repository that account may read."
					household: "closed"
				}
			}
		}
		configBaseline: {
			status: "omitted"
			reason: "The selected upstream bundle owns its configuration; setup observes the custodied administrator and creates no separate initializer or credential store."
		}
	}

}
