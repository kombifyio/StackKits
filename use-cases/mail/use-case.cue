// Package mail defines the consolidated Private Mail use case package
// (D-2026-12-16-02).
//
// Mail stays client-first (Roundcube Webmail, SnappyMail or kombify Paperwork)
// for a mailbox the owner already has at an external provider. An optional own mail
// server (Stalwart on a dedicated Cloud node, workload `mail-server`) is
// selectable as a supporting add-on under this single Mail package.
package mail

import "github.com/kombifyio/stackkits/foundation"

Package: foundation.#UseCasePackage & {
	metadata: {
		name:        "mail"
		useCaseRef:  "mail"
		displayName: "Private Mail"
		version:     "0.4.0"
		layer:       "application"
		category:    "mail"
		lifecycle:   "experimental"
		description: "Client-first private webmail through Roundcube or SnappyMail (or kombify Paperwork) with an optional own mail server add-on through Stalwart on a dedicated Cloud node."
	}

	selection: {
		role: "optional"
		defaultTool: {
			moduleSlug: "roundcube"
			role:       "primary"
			required:   true
			rationale:  "Roundcube is a mature, self-contained webmail client: it gives the owner a private web interface to an existing mailbox without taking on mail delivery, reputation or DNS."
			capabilities: ["webmail-client", "mailbox-access", "address-book"]
		}
		alternatives: [tools.snappymail]
	}

	defaultRuntimeProfile: "self-hosted-webmail"
	runtimeProfiles: "kombify-managed-paperwork": {
		displayName: "kombify Paperwork (managed with kombify Cloud)"
		description: "kombify Paperwork as a managed SaaS mail client that comes with kombify Cloud. kombify operates it; this profile deploys nothing on the owner's nodes."
		realization: "control-plane"
		placementModes: ["managed-serverless"]
		managedServerlessEligible: true
		requiresControlPlane:      true
		requiresLocalBridge:       false
		notes: [
			"Declared handoff only (D-2026-11-13-20): Paperwork's self-hostable edition is being built for distribution as published images with private source (platform-bo9qn1); hosted Paperwork is its managed counterpart. Until its image is published, the alternative binds the owner's hosted instance. It is not the default and not an entitlement; access follows the kombify Cloud offering.",
			"The Roundcube default stays account-free in Standard Mode and never requires this profile.",
		]
	}
	runtimeProfiles: "cloud-mail-server": {
		displayName: "Own mail server on a dedicated Cloud node"
		description: "Optional Stalwart mail server add-on (`mail-server` workload) with embedded RocksDB on one dedicated public Cloud node with a fixed public IPv4 (SMTP 25, 465, 587, IMAPS 993, ManageSieve 4190)."
		realization: "oss"
		placementModes: ["standard"]
		managedServerlessEligible: false
		requiresControlPlane:      false
		requiresLocalBridge:       false
		notes: [
			"On a separate Cloud Kit with a fixed public IPv4, choose --use-case mail --use-case-capability mail.node-role=stalwart. This authors only the exclusive mail-server workload. Keep Roundcube on a different node.",
			"StackKits never creates DNS records. `stackkit setup mail-server` prints MX, SPF, DKIM, DMARC and client autoconfiguration records for the owner to publish.",
		]
	}
	runtimeProfiles: "self-hosted-webmail": {
		displayName: "Self-hosted Webmail"
		description: "Roundcube with a local SQLite database runs on one owner-selected node through Standalone Compose and connects out to the owner's existing IMAP and SMTP servers."
		realization: "oss"
		placementModes: ["local-only", "standard"]
		managedServerlessEligible: false
		requiresControlPlane:      false
		requiresLocalBridge:       false
		notes: [
			"`stackkit setup mail` stores the owner's IMAP and SMTP servers (host, port, ssl or starttls; never the password). Until then Roundcube refuses logins; the login form never asks for a server.",
			"Device setup: the mail route serves Mozilla autoconfig, Outlook autodiscover and an unsigned Apple configuration profile generated from the stored servers.",
			"Mail stays with the owner's provider. StackKits backs up Roundcube's own database: preferences, identities and the address book.",
		]
	}

	computeTiers: {
		low: {included: true, moduleSlug: "roundcube", functions: ["webmail-client", "mailbox-access", "address-book"], load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}, notes: ["Roundcube with SQLite reserves 128 MiB and is idle between requests; it fits the low graph like Vaultwarden."]}
		standard: {included: true, moduleSlug: "roundcube", functions: ["webmail-client", "mailbox-access", "address-book"], load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}, notes: ["Same application and reservation as low."]}
		high: {included: true, moduleSlug: "roundcube", functions: ["webmail-client", "mailbox-access", "address-book"], load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}, notes: ["Same application and reservation as standard; high adds no mail server."]}
	}

	tools: {
		roundcube: {
			moduleSlug: "roundcube"
			role:       "primary"
			required:   true
			rationale:  "Digest-pinned Roundcube Webmail with native login, login rate limiting, IP-bound sessions and a key derived from owner custody."
			capabilities: ["webmail-client", "mailbox-access", "address-book"]
		}
		snappymail: {
			moduleSlug: "snappymail"
			role:       "primary"
			required:   false
			rationale:  "Digest-pinned SnappyMail with built-in PGP and a mobile-friendly interface on a private route. It connects only to the IMAP and SMTP servers the owner-approved setup stores for the mailbox domain."
			capabilities: ["webmail-client", "mailbox-access", "address-book"]
		}
		stalwart: {
			moduleSlug: "stalwart"
			role:       "supporting"
			required:   false
			rationale:  "Optional Cloud-only own mail server add-on (`mail-server` workload) with built-in DKIM, SPF, DMARC, spam filtering and JMAP management API."
			capabilities: ["mail-server", "mailbox-hosting", "smtp-delivery", "imap-access"]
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

	setup: {
		defaultPolicy: "on_demand"
		drops: [{
			name:        "mailbox-login"
			policy:      "on_demand"
			description: "After owner approval, store the owner's IMAP and SMTP servers for Roundcube and device setup, then verify that the existing mailbox signs in through Roundcube's own login form and sign out. A failed check restores the previous servers. The password is used once and never stored."
		}, {
			name:        "snappymail-mailbox-login"
			policy:      "on_demand"
			description: "After owner approval, store the owner's IMAP and SMTP servers as SnappyMail's TLS-verified domain for the mailbox address, then verify that the existing mailbox signs in through SnappyMail's own login API and sign out. A failed check restores the previous domain. The password is used once and never stored."
		}, {
			name:        "mail-domain"
			policy:      "on_demand"
			description: "When the optional Stalwart mail-server add-on is installed on Cloud Kit, create the owner's mail domain and first mailbox after owner approval, print DNS records and verify IMAP and submission."
		}]
	}

	evidence: {
		healthChecks: ["roundcube-http"]
		required: ["route", "backup", "owner-bootstrap", "runtime-owner", "removal"]
	}

	lifecycle: foundation.#StandardUseCaseLifecycle & {
		stages: setup: {}
	}

	agentSurface: {
		equipPolicy:  "on-generate"
		lifecycleMcp: {}
		productMcps: []
		apis: [{
			id:       "stalwart-jmap"
			alternatives: ["stalwart"]
			protocol: "rest"
			purpose:  "Stalwart JMAP management API for domains, accounts, DKIM keys and settings when the optional mail-server add-on is installed."
			auth:     "stalwart-administrator"
		}]
		skills: [{
			id:       "mail-client"
			alternatives: ["roundcube"]
			audience: "product-user"
			source:   "stackkits"
			path:     "use-cases/mail/agent/mail-client/SKILL.md"
		}, {
			id:       "snappymail-webmail"
			alternatives: ["snappymail"]
			audience: "product-user"
			source:   "stackkits"
			path:     "use-cases/mail/agent/snappymail-webmail/SKILL.md"
		}, {
			id:       "mail-server"
			alternatives: ["stalwart"]
			audience: "stack-operator"
			source:   "stackkits"
			path:     "use-cases/mail/agent/mail-server/SKILL.md"
		}]
		cliHelpers: [{
			command: "stackkit setup mail"
			alternatives: ["roundcube"]
			purpose: "Verify a real mailbox login through Roundcube after owner approval."
		}, {
			command: "stackkit setup mail --credentials-file .stackkit/setup/snappymail-mailbox.json --owner-approve --json"
			alternatives: ["snappymail"]
			purpose: "Store the owner's IMAP and SMTP servers for SnappyMail and verify a real mailbox login after owner approval."
		}, {
			command: "stackkit setup mail-server"
			alternatives: ["stalwart"]
			purpose: "Create the mail domain and first mailbox on the optional Stalwart Cloud node after owner approval."
		}, {
			command: "stackkit agent mcp-config"
			alternatives: ["roundcube", "snappymail", "stalwart"]
			purpose: "Print the stackkit lifecycle MCP client connection."
		}]
		configBaseline: {
			status: "omitted"
			reason: "Roundcube reads a governed StackKits startup file and SnappyMail its own data volume; the owner's mailbox servers are stored by the setup action on the persistent volume, so there is no separate owner configuration file."
		}
	}
}
