// Visual workflow alternative for Automation (owner decisions 2026-09-26):
// Activepieces Community Edition (MIT core, AP_EDITION=ce) is the permissive
// alternative to n8n on owner hardware and the cloud/managed-compatible visual
// workflow engine. Independent of other Automation workloads; shares no
// workflow state with them.
package foundation

_architectureV2ActivepiecesImage: {ref: "ghcr.io/activepieces/activepieces:0.95.0", digest: "sha256:bd0e6e935689f8a644a912db9511c2d71b944d90a15e128b1eff7535eb1adf39"}

_architectureV2ActivepiecesComputeProfile: #ModuleComputeProfileV2 & {
	description: "Self-hosted Activepieces Community Edition (MIT core) visual workflow editor with PostgreSQL 18 and Valkey on one owner-selected node. Code steps run in Deno sandbox (SANDBOX_CODE_ONLY); telemetry and cloud auth stay disabled by default; the editor is private."
	maturity:    "experimental", executable: true, realization: "apply-ready"
	reservation: ramGB: 1.0
	components: ["activepieces", "activepieces-postgres", "activepieces-valkey"]
	provenance: reservation: _architectureV2PolicyReservationProvenance
}

_architectureV2ActivepiecesComputeProfiles: {
	standard: _architectureV2ActivepiecesComputeProfile & _architectureV2CoreHostFloor
	high:     _architectureV2ActivepiecesComputeProfile & _architectureV2CoreHostFloor
}

// Activepieces stores flows, connections (encrypted with AP_ENCRYPTION_KEY),
// execution logs and uploaded files (AP_FILE_STORAGE_LOCATION=DB) in PostgreSQL
// plus instance config under /root/.activepieces. Valkey holds ephemeral queue
// state only (backup: false). All secrets stay in StackKits owner custody.
_architectureV2ActivepiecesInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "automation-workflows", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "activepieces", volumeRef: "data", target: "/root/.activepieces", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "automation-workflows"},
		{componentRef: "activepieces-postgres", volumeRef: "database", target: "/var/lib/postgresql", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "automation-workflows"},
		{componentRef: "activepieces-valkey", volumeRef: "cache", target: "/data", class: "cache", backup: false, dataClasses: []},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2ActivepiecesTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "activepieces", _placement: {scope: "node-local", cardinality: "one-per-node"}}

_architectureV2ActivepiecesSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["database-password", "encryption-key", "jwt-secret"]}
	artifacts: {
		requiredRefs: ["activepieces-workload-bundle", _architectureV2ActivepiecesTerramateStack.contract.id]
		outputBindings: [{artifactRef: "activepieces-workload-bundle", unitRef: "activepieces", outputRef: "workloads/activepieces/bundle.json"}, _architectureV2ActivepiecesTerramateStack.binding]
		contracts: [{
			id: "activepieces-workload-bundle", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"], unitRef: "activepieces", outputRef: "workloads/activepieces/bundle.json"
		}, _architectureV2ActivepiecesTerramateStack.contract]
	}
	evidence: requiredRefs: ["activepieces-selected-paas-runtime-contract"]
}

_architectureV2ActivepiecesAlternative: {
	id:          "activepieces"
	providerRef: "stackkits-activepieces"
	moduleRef:   "stackkits-activepieces-runtime"
	route: {serviceRef: "automation-workflows", healthRef: "activepieces-http"}
	runtime: {
		allowedKinds: ["container"]
		allowedDeliveries: ["application-adapter"]
		allowedAdapterRefs: ["standalone-compose"]
		defaultAdapterRef: "standalone-compose"
		defaultFallbackAdapterRefs: []
		compatibility: [
			{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}},
		]
	}
	// Owner account creation happens in Activepieces' own private web UI on first
	// visit; database password, encryption key and JWT secret stay in owner custody.
	setup: {mode: "manual", owner: "operator", actionRefs: []}
	inputs: {
		settings: {allowedRefs: [], requiredRefs: []}
		secretInputs: {
			allowedRefs: ["database-password", "encryption-key", "jwt-secret"]
			requiredRefs: ["database-password", "encryption-key", "jwt-secret"]
		}
	}
	infrastructure: _architectureV2ActivepiecesInfrastructure
}

_architectureV2ActivepiecesProviders: [
	{
		metadata: {id: "stackkits-activepieces", version: "1.0.0"}
		provides: []
		workloadRefs: ["automation-workflows"]
		requires: [
			{id: "runtime-paas"},
			{id: "service-catalog"},
			{id: "storage-data-policy"},
			{id: "backup-core"},
		]
		supportedSiteKinds: ["home", "cloud"]
		realization: {
			kind: "modules"
			moduleRefs: {required: [], optional: ["stackkits-activepieces-runtime"]}
		}
		evidence: ["activepieces-selected-paas-runtime-contract"]
	},
]

_architectureV2ActivepiecesModules: [
	{
		metadata: {
			id:          "stackkits-activepieces-runtime"
			version:     "1.0.0"
			description: "Digest-pinned Activepieces 0.95.0 Community Edition (MIT core) with PostgreSQL 18 and Valkey on one owner-selected node; Deno code sandbox, private route only, deterministic 32-hex custody encryption key, telemetry and cloud auth disabled."
		}
		role:        "workload"
		providerRef: "stackkits-activepieces"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
		computeProfiles:       _architectureV2ActivepiecesComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:              "container", delivery: "application-adapter", engine: "docker"
			image:             _architectureV2ActivepiecesImage
			entryComponentRef: "activepieces"
			components: [
				{
					id:    "activepieces", role: "application", lifecycle: "daemon"
					image: _architectureV2ActivepiecesImage
					dependsOn: ["activepieces-postgres", "activepieces-valkey"]
					networkRefs: ["activepieces-internal"]
					egress: true
					entrypoint: ["/bin/sh", "-ec"]
					command: [
						"pw=\"$(cat \"$STACKKIT_DB_PASSWORD_FILE\")\"; jwt=\"$(cat \"$STACKKIT_JWT_SECRET_FILE\")\"; hash=\"$(sha256sum \"$STACKKIT_ENCRYPTION_KEY_FILE\")\"; key=\"$(printf '%s' \"$hash\" | cut -c1-32)\"; [ -n \"$pw\" ] && [ -n \"$jwt\" ] && [ \"${#key}\" -eq 32 ]; export AP_POSTGRES_PASSWORD=\"$pw\" AP_JWT_SECRET=\"$jwt\" AP_ENCRYPTION_KEY=\"$key\"; exec tini -- ./docker-entrypoint.sh",
					]
					environment: {
						AP_CONTAINER_TYPE:        "WORKER_AND_APP"
						AP_PORT:                  "80"
						AP_EDITION:               "ce"
						AP_EXECUTION_MODE:        "SANDBOX_CODE_ONLY"
						AP_TELEMETRY_ENABLED:     "false"
						AP_CLOUD_AUTH_ENABLED:    "false"
						AP_DB_TYPE:               "POSTGRES"
						AP_POSTGRES_HOST:         "activepieces-postgres"
						AP_POSTGRES_PORT:         "5432"
						AP_POSTGRES_DATABASE:     "activepieces"
						AP_POSTGRES_USERNAME:     "activepieces"
						AP_REDIS_TYPE:            "STANDALONE"
						AP_REDIS_HOST:            "activepieces-valkey"
						AP_REDIS_PORT:            "6379"
						AP_FILE_STORAGE_LOCATION: "DB"
						AP_CONFIG_PATH:           "/root/.activepieces"
					}
					secretFiles: [
						{slot: "database-password", target: "/run/secrets/database-password", pathEnvironment: "STACKKIT_DB_PASSWORD_FILE", uid: 0, gid: 0},
						{slot: "encryption-key", target: "/run/secrets/encryption-key", pathEnvironment: "STACKKIT_ENCRYPTION_KEY_FILE", uid: 0, gid: 0},
						{slot: "jwt-secret", target: "/run/secrets/jwt-secret", pathEnvironment: "STACKKIT_JWT_SECRET_FILE", uid: 0, gid: 0},
					]
					volumes: [for allocation in _architectureV2ActivepiecesInfrastructure.storageAllocation.allocations if allocation.componentRef == "activepieces" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "http", path: "/api/v1/health", port: 80}
					resources: {memoryLimit: "1g", memoryReservation: "256m"}
				},
				{
					id:    "activepieces-postgres", role: "database", lifecycle: "daemon"
					image: _architectureV2PaperlessPostgresImage
					dependsOn: [], networkRefs: ["activepieces-internal"]
					environment: {POSTGRES_DB: "activepieces", POSTGRES_USER: "activepieces"}
					secretFiles: [
						{slot: "database-password", target: "/run/secrets/database-password", pathEnvironment: "POSTGRES_PASSWORD_FILE", uid: 0, gid: 0},
					]
					volumes: [for allocation in _architectureV2ActivepiecesInfrastructure.storageAllocation.allocations if allocation.componentRef == "activepieces-postgres" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["pg_isready", "-U", "activepieces", "-d", "activepieces"]}
					resources: {memoryLimit: "512m", memoryReservation: "128m"}
				},
				{
					id:    "activepieces-valkey", role: "cache", lifecycle: "daemon"
					image: _architectureV2PaperlessValkeyImage
					dependsOn: [], networkRefs: ["activepieces-internal"]
					command: ["valkey-server"]
					volumes: [for allocation in _architectureV2ActivepiecesInfrastructure.storageAllocation.allocations if allocation.componentRef == "activepieces-valkey" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["valkey-cli", "ping"]}
					resources: {memoryLimit: "256m", memoryReservation: "64m"}
				},
			]
		}
		renderUnits: [{
			id: "activepieces", kind: "native-config", rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/activepieces/bundle/v1.json", version: "1.0.0"
			contractHash: "sha256:88587caf9eb536852cfa485435cc9923861a1e32425dcf5d099f784f775547ea"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
			secretInputRefs: ["database-password", "encryption-key", "jwt-secret"]
			outputs: ["workloads/activepieces/bundle.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			// Editor is private by default: local or remote-private HTTPS only,
			// never a public editor exposure. Activepieces authenticates users natively.
			serviceEndpoints: [{
				serviceRef:        "automation-workflows", upstreamProtocol: "http", targetPort: 80
				requiredPrivilege: "user", ingressAuth:            "native", allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private"]
				originSelector: "control-authority-site", healthRef: "activepieces-http"
				data: {bindingRef: _architectureV2ActivepiecesInfrastructure.dataBinding.bindingRef, requiredClasses: _architectureV2ActivepiecesInfrastructure.dataBinding.classes, locality: _architectureV2ActivepiecesInfrastructure.dataBinding.locality}
			}]
		}, _architectureV2ActivepiecesTerramateStack.unit]
		renderVariants: [
			{id: "compose", target: "compose", rendererRef: "stackkit", contractHash: "sha256:2d57e3aa7fb43e49641711bc255d38c2539baf0b4446e59836792c528b7a2fd5", unitRefs: ["activepieces"], artifactRefs: ["activepieces-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "encryption-key", "jwt-secret"], planInputRefs: []},
			{id: "opentofu", target: "opentofu", rendererRef: "stackkit", contractHash: "sha256:74b2d2a12fa38fd4c6762e8227c323f201fc49e4c3e6fecfaf5853f167570c6a", unitRefs: ["activepieces"], artifactRefs: ["activepieces-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "encryption-key", "jwt-secret"], planInputRefs: []},
			{id: "terramate", target: "terramate", rendererRef: "stackkit", contractHash: _architectureV2TerramateStackHashes.workload, unitRefs: ["activepieces", "terramate-stack"], artifactRefs: ["activepieces-workload-bundle", _architectureV2ActivepiecesTerramateStack.contract.id], publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "encryption-key", "jwt-secret"], planInputRefs: []},
		]
		realizationSupport: _architectureV2ActivepiecesSupport
		health: [{id: "activepieces-http", phase: "continuous", kind: "http", path: "/api/v1/health", port: 80, timeoutSeconds: 10, expectedStatuses: [200]}]
		evidence: ["activepieces-selected-paas-runtime-contract"]
	},
]
