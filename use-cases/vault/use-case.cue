// Package vault defines the Password Vault use case package.
//
// Vault is a default Basement and Cloud Kit use case. StackKits realizes it
// through the existing Vaultwarden module and Architecture v2 application
// lifecycle; provider and account lifecycle remain outside Standard Mode.
package vault

import "github.com/kombifyio/stackkits/foundation"

Package: foundation.#UseCasePackage & {
	metadata: {
		name:        "vault"
		useCaseRef:  "vault"
		displayName: "Password Vault"
		version:     "0.14.0"
		layer:       "application"
		category:    "vault"
		lifecycle:   "beta"
		description: "Private password and secure-note vault with owner-controlled bootstrap, backup, recovery, upgrade, drift, and removal through Vaultwarden."
	}

	selection: {
		role: "default"
		defaultTool: {
			moduleSlug: "vaultwarden"
			role:       "primary"
			required:   true
			rationale:  "Vaultwarden is the lightweight Bitwarden-compatible default already owned by the native Application Kit runtime."
			capabilities: ["password-manager", "secure-notes", "totp"]
		}
		// Architecture v2 ships Passbolt CE as the second native alternative
		// of the vault workload. It is a team vault whose first administrator
		// completes registration in the browser extension, so its workload
		// setup is manual and StackKits holds no Passbolt credential. The
		// default stays Vaultwarden; an existing installation keeps its
		// selection.
		alternatives: [{
			moduleSlug: "passbolt"
			role:       "primary"
			required:   false
			rationale:  "Passbolt CE is the team-oriented OpenPGP vault for households that share secrets. Its native workload runs on standalone-compose with MariaDB, and the first administrator registers through the Passbolt browser extension."
			capabilities: ["password-manager", "secure-notes", "team-sharing"]
		}]
	}

	defaultRuntimeProfile: "self-hosted-vault"
	runtimeProfiles: {
		"self-hosted-vault": {
			displayName: "Self-hosted Password Vault"
			description: "StackKits deploys the digest-pinned selected vault (Vaultwarden by default, Passbolt CE as the alternative) through the selected application adapter on the Owner-selected node."
			realization: "oss"
			placementModes: ["local-only", "standard"]
			managedServerlessEligible: false
			requiresControlPlane:      false
			requiresLocalBridge:       false
			notes: [
				"Vaultwarden: StackKits prepares the owner invitation with the vault-owner-invite action; the owner then completes the encrypted personal account in the Web Vault. Official Bitwarden clients are the supported clients.",
				"Passbolt CE has no StackKits setup action, and StackKits holds no Passbolt credential. The pinned non-root image runs as www-data on port 8080 with self-registration disabled through PASSBOLT_PLUGINS_SELF_REGISTRATION_ENABLED=false and APP_FULL_BASE_URL bound from the validated HTTPS route. After apply, the operator runs Passbolt's own register_user command inside the container in Bash after sourcing /etc/environment without su. This works without SMTP because register_user enqueues email and prints a one-time HTTPS link, and the operator finishes registration in the Passbolt browser extension behind the active Homelab Hub and Pocket ID route session. The extension creates the user's OpenPGP key and Recovery Kit locally. MariaDB and the server GPG and JWT volumes are backed up and must be restored together from the same quiesced snapshot. Repeat and new-device recovery without SMTP uses recover_user -c with the user's Recovery Kit and passphrase. Passbolt CE has no SSO (SSO is a Passbolt Pro feature), so Pocket ID guards the route only.",
			]
		}
	}

	committed: [
		{kit: "basement-kit", alternative: "vaultwarden", adapter: "standalone-compose", tier: "standard"},
		{kit: "cloud-kit", alternative: "vaultwarden", adapter: "standalone-compose", tier: "standard"},
	]
	journey: {
		outcome: "Enroll an official Bitwarden client, sync an item with an attachment and recover it with the user's own master password."
		invariantData: ["vault items and attachments", "user-held encryption keys"]
	}
	recovery: sequence: ["vaultwarden/data"]
	scenarios: [{id: "SK-S1", role: "optional"}]
	computeTiers: {
		low: {
			included:   true
			moduleSlug: "vaultwarden"
			functions: ["password-manager", "secure-notes", "totp"]
			load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}
			notes: ["Always resident for unlock/sync; almost no idle CPU. Fits the low graph."]
		}
		standard: {
			included:   true
			moduleSlug: "vaultwarden"
			functions: ["password-manager", "secure-notes", "totp"]
			load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}
		}
		high: {
			included:   true
			moduleSlug: "vaultwarden"
			functions: ["password-manager", "secure-notes", "totp"]
			load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}
			notes: ["No extra vault functions on high until a graph substitution exists."]
		}
	}

	tools: vaultwarden: {
		moduleSlug: "vaultwarden"
		role:       "primary"
		required:   true
		rationale:  "The existing Vaultwarden module owns the container, route, persistent data, health, and secret-reference contract."
		capabilities: ["password-manager", "secure-notes", "totp", "rest-api"]
	}
	tools: passbolt: {
		moduleSlug: "passbolt"
		role:       "primary"
		required:   false
		rationale:  "Pinned Passbolt CE with its own MariaDB, backed-up server GPG and JWT volumes, and self-registration disabled. Serves as the private team native vault workload alternative."
		capabilities: ["password-manager", "secure-notes", "team-sharing"]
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

	// Vaultwarden only. Passbolt exposes no StackKits-operated API: its
	// workload declares no setup action and StackKits holds no credential.
	productApis: vaultwarden: {
		protocol: "rest"
		basePath: "/api"
		auth:     "vaultwarden-owner-auth"
		purpose:  "Owner invitation preparation plus manual encrypted account setup and bounded health/readback for the Bitwarden-compatible Vaultwarden service, only when the vault workload runs the vaultwarden alternative."
	}

	setup: {
		defaultPolicy: "on_demand"
		drops: [{
			name:        "vault-owner-invite"
			policy:      "on_demand"
			description: "Prepare or verify the Vaultwarden owner invitation using owner-custodied administration; the official client completes the encrypted personal account."
		}, {
			// The passbolt alternative declares setup mode manual with no
			// action, so this is a guided owner step, never an executable
			// StackKits action and never a claimed administrator readback.
			name:        "passbolt-first-admin"
			policy:      "manual"
			description: "With Passbolt CE selected, the operator creates the first administrator directly inside the pinned non-root Passbolt container (already running as www-data, never with su) by sourcing /etc/environment in Bash and running /usr/share/php/passbolt/bin/cake passbolt register_user with -r admin. This works on a fresh installation with no SMTP configured and prints a one-time HTTPS activation link. After signing in to the Vault route through the Homelab Hub (Pocket ID forward-auth), the operator opens that link in a browser with the official Passbolt extension, creates the local OpenPGP key and passphrase, and saves the Recovery Kit offline. StackKits runs no part of this, never handles the link, passphrase, or private key, and stores no Passbolt credential."
		}]
	}

	evidence: {
		healthChecks: ["vault-route", "vault-api", "vault-owner", "vault-backup"]
		required: ["route", "auth", "backup", "owner-bootstrap", "runtime-owner", "removal"]
	}

	lifecycle: foundation.#StandardUseCaseLifecycle & {
		stages: setup: {}
	}

	agentSurface: {
		equipPolicy: "on-generate"
		lifecycleMcp: {}
		productMcps: []
		// The Vaultwarden entry applies only while the vault workload runs
		// the vaultwarden alternative. Passbolt has no entry: StackKits
		// performs no Passbolt API call, and its onboarding is the owner's
		// own browser-extension registration.
		apis: [{
			id:       "vaultwarden", alternatives: ["vaultwarden"]
			protocol: "rest"
			purpose:  "Owner invitation preparation and bounded health/readback for the vaultwarden alternative only. The official client completes the encrypted personal account; Vaultwarden has no native product MCP."
			auth:     "vaultwarden-owner-auth"
		}]
		skills: [{
			id:       "owner-setup"
			audience: "product-user"
			source:   "stackkits"
			path:     "use-cases/vault/agent/owner-setup/SKILL.md"
		}]
		cliHelpers: [{
			command: "stackkit secrets materialize"
			purpose: "Establish or reuse owner-bound custody for declared local secret references; never print or export the Vaultwarden admin token. With Passbolt selected it covers only the MariaDB database passwords, and no Passbolt owner credential enters custody."
		}, {
			command: "stackkit agent mcp-config"
			purpose: "Print the stackkit lifecycle MCP client connection."
		}]
		configBaseline: {
			status: "omitted"
			reason: "Vault runtime is the digest-pinned selected-PaaS bundle. StackKits does not author a separate Vaultwarden configuration file."
		}
	}
}
