package foundation

import "list"

// #OwnApplicationAdoptedLifecycle is "Stack it": one observed single container
// StackKits did not install, rebuilt as an own application
// (homelab.own-application/v4). Unlike the Home Assistant in-place profile it
// recreates the container (new container ID, bounded downtime) and then owns
// the full own-application lifecycle. The original is stopped, kept with
// restart policy "no", restorable for retentionDays and never deleted
// automatically.
#OwnApplicationAdoptedLifecycle: {
	profileRef:    "own-application-adopted/v1"
	mode:          "rebuild_as_own_application"
	sourceRuntime: "docker"
	contract:      "homelab.own-application/v4"
	// The data source is copied, never moved, renamed or changed.
	ownedFields: ["image", "environment", "secrets", "data-volume", "published-ports", "power-state", "updates", "backup"]
	preservedFields: ["persistentData", "environmentValues", "publishedPortBindings", "outboundInternet"]
	refused: ["compose-project", "shared-user-network", "host-network", "privileged", "capabilities", "devices", "docker-socket", "root-mount", "bind-outside-data-roots", "multiple-data-mounts", "custom-command", "user-override", "local-only-image", "legacy-links", "host-user-namespace", "existing-application-volume"]
	phases: ["inspect", "plan", "adopt", "verify"]
	retentionDays:          7
	stabilityWindowSeconds: 120
	stages: {
		adopt: {
			name: "adopt"
			operations: ["stackkit.app.own.adopt", "stackkit.app.own.restore-original", "stackkit.app.own.release-original"]
			phases: ["inspect", "plan", "adopt", "verify"]
			surfaces: ["cli", "mcp", "state-console"]
			evidence: ["adoption-result"]
			mutation:      true
			destructive:   false
			ownerApproval: true
		}
		manage: {
			name: "manage"
			operations: ["stackkit.app.own"]
			phases: ["update", "rollback", "start", "stop", "restart", "remove", "status", "logs", "discard-checkpoint", "restore-data"]
			surfaces: ["cli", "mcp", "state-console"]
			evidence: ["own-application-result"]
			mutation:      true
			destructive:   true
			ownerApproval: true
		}
	}
}

// #StandardUseCaseLifecycle is the reusable standalone Application Kit
// lifecycle. Product packages may add setup and evidence requirements, but
// they must not redefine commands, approval semantics, or surface ownership.
// The standalone operation registry remains the sole implementation.
#StandardUseCaseLifecycle: {
	referenceVertical: bool | *false
	// Adoption owns only power control of the inspected immutable container.
	// Native application accounts, settings and persistent data remain native-owned.
	adoption?: {
		profileRef: "home-assistant-container-in-place/v1"
		mode: "adopt_in_place"
		sourceRuntime: "docker-compose"
		imageRef: string & =~"^ghcr.io/home-assistant/home-assistant:"
		imageDigest: #ContentHash
		version: string & =~"^.+$"
		ownedFields: ["container.power-state"]
		preservedFields: ["accounts", "configuration", "persistentData"]
		operations: ["verify", "start", "stop", "restart", "release"]
	}
	stages: {
		adopt?: {
			name: "adopt"
			operations: ["stackkit.application.adopt", "stackkit.application.release", "stackkit.application.control"]
			phases: ["inspect", "authorize", "verify", "bind"]
			surfaces: ["cli", "mcp", "state-console"]
			evidence: ["adoption-result"]
			mutation: true
			destructive: false
			ownerApproval: true
		}
		install: {
			name: "install"
			operations: ["stackkit.init", "stackkit.validate", "stackkit.resolve", "stackkit.generate", "stackkit.plan", "stackkit.apply", "stackkit.verify"]
			phases: ["resolve", "generate", "apply", "verify"]
			surfaces: ["installer", "cli", "mcp", "state-console"]
			evidence: *["resolved-plan", "generation-receipt", "apply-result", "owner-observation"] | ([...("resolved-plan" | "generation-receipt" | "apply-result" | "owner-observation")] & list.MinItems(4) & list.MaxItems(4))
			_evidenceUnique: list.UniqueItems(evidence) & true
			mutation:        true
			destructive:     false
			ownerApproval:   true
		}
		manage: {
			name: "manage"
			operations: ["stackkit.status", "stackkit.logs", "stackkit.verify"]
			phases: ["observe", "inspect", "verify"]
			surfaces: ["cli", "mcp", "state-console"]
			evidence: *["apply-result", "owner-observation"] | ([...("apply-result" | "owner-observation")] & list.MinItems(2) & list.MaxItems(2))
			_evidenceUnique: list.UniqueItems(evidence) & true
			mutation:        false
			destructive:     false
			ownerApproval:   false
		}
		backup: {
			name: "backup"
			operations: ["stackkit.backup"]
			phases: ["snapshot", "verify"]
			surfaces: ["cli", "mcp", "state-console"]
			evidence: ["snapshot-anchor"]
			mutation:      true
			destructive:   false
			ownerApproval: true
		}
		upgrade: {
			name: "upgrade"
			// Only registry operations. #554 also listed
			// stackkit.advanced.change-set.apply and
			// stackkit.drift.reconcile.advanced, which the standalone operation
			// registry has never declared — they are Advanced-mode commands
			// behind a capability gate, and this is the standalone lifecycle
			// whose sole implementation is that registry.
			operations: ["stackkit.upgrade"]
			phases: ["preflight", "snapshot", "update", "migrate", "verify", "rollback"]
			surfaces: ["cli", "mcp", "state-console"]
			evidence: *["snapshot-anchor", "upgrade-result", "owner-observation"] | ([...("snapshot-anchor" | "upgrade-result" | "owner-observation")] & list.MinItems(3) & list.MaxItems(3))
			_evidenceUnique: list.UniqueItems(evidence) & true
			mutation:        true
			destructive:     true
			ownerApproval:   true
		}
		restore: {
			name: "restore"
			operations: ["stackkit.restore", "stackkit.verify"]
			phases: ["stage", "safety-snapshot", "activate", "verify", "recover"]
			surfaces: ["cli", "mcp", "state-console"]
			evidence: *["snapshot-anchor", "restore-result", "owner-observation"] | ([...("snapshot-anchor" | "restore-result" | "owner-observation")] & list.MinItems(3) & list.MaxItems(3))
			_evidenceUnique: list.UniqueItems(evidence) & true
			mutation:        true
			destructive:     true
			ownerApproval:   true
		}
		drift: {
			name: "drift"
			operations: ["stackkit.drift"]
			phases: ["observe", "compare"]
			surfaces: ["cli", "mcp", "state-console"]
			evidence: ["drift-report"]
			mutation:      false
			destructive:   false
			ownerApproval: false
		}
		remove: {
			name: "remove"
			operations: ["stackkit.remove"]
			phases: ["authorize", "remove", "verify"]
			surfaces: ["cli", "mcp", "state-console"]
			evidence: ["removal-result"]
			mutation:      true
			destructive:   true
			ownerApproval: true
		}
		setup?: {
			name: "setup"
			operations: ["stackkit.setup"]
			phases: ["authorize", "configure", "verify"]
			surfaces: ["cli", "mcp", "state-console"]
			evidence: ["setup-result"]
			mutation:      true
			destructive:   false
			ownerApproval: true
		}
	}
}
