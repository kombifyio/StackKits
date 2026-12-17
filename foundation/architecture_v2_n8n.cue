// Visual workflow engine for Automation (owner decisions 2026-09-26):
// n8n is the owner-operated default on home hardware (Sustainable Use License:
// personal, non-commercial and internal business use by the owner; never a
// kombify-managed hosted offering without a vendor agreement). Independent of
// other Automation workloads; shares no workflow state with them.
package foundation

_architectureV2N8nImage: {ref: "ghcr.io/n8n-io/n8n:3.6.4", digest: "sha256:c2539249dee5873adad75a8e4ffb9fbe58e1de9a1ddb92991e50e7fd405c47a0"}

_architectureV2N8nComputeProfile: #ModuleComputeProfileV2 & {
	description: "Self-hosted n8n visual workflow editor with its PostgreSQL 18 database on one owner-operated node (home hardware or owner's own VPS; never kombify-managed). Telemetry and version checks stay off by default; the editor is private."
	maturity:    "experimental", executable: true, realization: "apply-ready"
	reservation: ramGB: 0.75
	components: ["n8n", "n8n-postgres"]
	provenance: reservation: _architectureV2PolicyReservationProvenance
}

_architectureV2N8nComputeProfiles: {
	standard: _architectureV2N8nComputeProfile & _architectureV2CoreHostFloor
	high:     _architectureV2N8nComputeProfile & _architectureV2CoreHostFloor
}

// n8n stores workflows, credentials (encrypted with N8N_ENCRYPTION_KEY) and
// execution history in PostgreSQL plus instance config/binary data under
// /home/node/.n8n. Both persistent volumes are backed up under owner custody;
// the encryption key stays in StackKits owner custody, never inside the database.
_architectureV2N8nInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "automation-workflows", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "n8n", volumeRef: "data", target: "/home/node/.n8n", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "automation-workflows"},
		{componentRef: "n8n-postgres", volumeRef: "database", target: "/var/lib/postgresql", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "automation-workflows"},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2N8nTerramateStack: _architectureV2WorkloadTerramateStack & {_slug: "n8n", _placement: {scope: "node-local", cardinality: "one-per-node"}}

_architectureV2N8nSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["database-password", "encryption-key"]}
	artifacts: {
		requiredRefs: ["n8n-workload-bundle", _architectureV2N8nTerramateStack.contract.id]
		outputBindings: [{artifactRef: "n8n-workload-bundle", unitRef: "n8n", outputRef: "workloads/n8n/bundle.json"}, _architectureV2N8nTerramateStack.binding]
		contracts: [{
			id: "n8n-workload-bundle", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"], unitRef: "n8n", outputRef: "workloads/n8n/bundle.json"
		}, _architectureV2N8nTerramateStack.contract]
	}
	evidence: requiredRefs: ["n8n-selected-paas-runtime-contract"]
}

_architectureV2N8nWorkloads: [
	#WorkloadContractV2 & {
		metadata: {
			id:          "automation-workflows"
			version:     "1.0.0"
			description: "Self-hosted visual workflow editor: n8n default on owner-operated hardware (Sustainable Use License: owner's home server or self-managed VPS, never kombify-managed) or Activepieces Community Edition (MIT core, home and cloud) with PostgreSQL 18, private editor route, custody encryption key and telemetry disabled."
		}
		kind:       "application"
		useCaseRef: "automation"
		functionalCapabilities: ["visual-workflows", "workflow-editor", "scheduled-automation", "webhook-automation"]
		supportedSiteKinds: ["home", "cloud"]
		dataClasses: ["personal"]
		defaultAlternative: "n8n"
		computeTiers: {
			low: {included: false, reason: "Visual workflow engines and their PostgreSQL database require the standard 4 GiB host floor."}
			standard: {included: true, alternativeID: "n8n"}
			high: {included: true, alternativeID: "n8n"}
		}
		alternatives: [{
			id:          "n8n"
			providerRef: "stackkits-n8n"
			moduleRef:   "stackkits-n8n-runtime"
			route: {serviceRef: "automation-workflows", healthRef: "n8n-http"}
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
			// Owner account creation happens in n8n's own private web UI on first visit;
			// the credential encryption key and database password stay in StackKits custody.
			setup: {mode: "manual", owner: "operator", actionRefs: []}
			inputs: {
				settings: {allowedRefs: [], requiredRefs: []}
				secretInputs: {
					allowedRefs: ["database-password", "encryption-key"]
					requiredRefs: ["database-password", "encryption-key"]
				}
			}
			infrastructure: _architectureV2N8nInfrastructure
		}, _architectureV2ActivepiecesAlternative]
	},
]

_architectureV2N8nLifecycles: [
	#ApplicationLifecycleContractV1 & {
		metadata: {id: "automation-workflows", version: "1.0.0", description: "Owner-operated n8n visual workflow lifecycle on home hardware; backup covers PostgreSQL and /home/node/.n8n while N8N_ENCRYPTION_KEY stays in owner custody."}
		workloadRef: "automation-workflows", useCaseRef: "automation", packageRef: "automation", lifecycle: #StandardUseCaseLifecycle
	},
]

_architectureV2N8nProviders: [
	{
		metadata: {id: "stackkits-n8n", version: "1.0.0"}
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
			moduleRefs: {required: [], optional: ["stackkits-n8n-runtime"]}
		}
		evidence: ["n8n-selected-paas-runtime-contract"]
	},
]

_architectureV2N8nModules: [
	{
		metadata: {
			id:          "stackkits-n8n-runtime"
			version:     "1.0.0"
			description: "Digest-pinned n8n 3.6.4 visual workflow editor with PostgreSQL 18 on one owner-operated node (home hardware or owner's own VPS; never kombify-managed); private route only, custody encryption key via _FILE secret and telemetry disabled by default."
		}
		role:        "workload"
		providerRef: "stackkits-n8n"
		provides: []
		supportedSiteKinds: ["home", "cloud"]
		nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
		computeProfiles:       _architectureV2N8nComputeProfiles
		defaultComputeProfile: "standard"
		runtime: {
			kind:              "container", delivery: "application-adapter", engine: "docker"
			image:             _architectureV2N8nImage
			entryComponentRef: "n8n"
			components: [
				{
					id:    "n8n", role: "application", lifecycle: "daemon"
					image: _architectureV2N8nImage
					dependsOn: ["n8n-postgres"]
					networkRefs: ["n8n-internal"]
					egress: true
					environment: {
						DB_TYPE:                             "postgresdb"
						DB_POSTGRESDB_HOST:                  "n8n-postgres"
						DB_POSTGRESDB_PORT:                  "5432"
						DB_POSTGRESDB_DATABASE:              "n8n"
						DB_POSTGRESDB_USER:                  "n8n"
						N8N_PORT:                            "5678"
						N8N_PROTOCOL:                        "https"
						N8N_PROXY_HOPS:                      "1"
						N8N_SECURE_COOKIE:                   "true"
						N8N_ENFORCE_SETTINGS_FILE_PERMISSIONS: "true"
						N8N_DIAGNOSTICS_ENABLED:             "false"
						N8N_VERSION_NOTIFICATIONS_ENABLED:   "false"
						N8N_PERSONALIZATION_ENABLED:         "false"
						N8N_HIRING_BANNER_ENABLED:           "false"
					}
					secretEnvironment: {
						DB_POSTGRESDB_PASSWORD: "database-password"
						N8N_ENCRYPTION_KEY:     "encryption-key"
					}
					volumes: [for allocation in _architectureV2N8nInfrastructure.storageAllocation.allocations if allocation.componentRef == "n8n" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "http", path: "/healthz/readiness", port: 5678}
					resources: {memoryLimit: "1g", memoryReservation: "256m"}
				},
				{
					id:    "n8n-postgres", role: "database", lifecycle: "daemon"
					image: _architectureV2PaperlessPostgresImage
					dependsOn: [], networkRefs: ["n8n-internal"]
					environment: {POSTGRES_DB: "n8n", POSTGRES_USER: "n8n"}
					secretEnvironment: POSTGRES_PASSWORD: "database-password"
					volumes: [for allocation in _architectureV2N8nInfrastructure.storageAllocation.allocations if allocation.componentRef == "n8n-postgres" {
						id: allocation.volumeRef, target: allocation.target, class: allocation.class, backup: allocation.backup
					}]
					health: {kind: "command", command: ["pg_isready", "-U", "n8n", "-d", "n8n"]}
					resources: {memoryLimit: "512m", memoryReservation: "128m"}
				},
			]
		}
		renderUnits: [{
			id: "n8n", kind: "native-config", rendererRef: "stackkit"
			compatibleTargets: ["compose", "opentofu"]
			templateRef:  "builtin://workloads/n8n/bundle/v1.json", version: "1.0.0"
			contractHash: "sha256:f2139e8e6778a7c0c6ca8525e91d1baf1acb689a56b0c8a62fab0050e23d4c24"
			publicInputRefs: ["delivery-route"]
			inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
			secretInputRefs: ["database-password", "encryption-key"]
			outputs: ["workloads/n8n/bundle.json"]
			placement: {scope: "node-local", cardinality: "one-per-node"}
			// Editor is private by default: local or remote-private HTTPS only,
			// never a public editor exposure. n8n authenticates users natively.
			serviceEndpoints: [{
				serviceRef:        "automation-workflows", upstreamProtocol: "http", targetPort: 5678
				requiredPrivilege: "user", ingressAuth:            "native", allowedIngressProtocols: ["https"]
				allowedExposures: ["local", "remote-private"]
				originSelector: "control-authority-site", healthRef: "n8n-http"
				data: {bindingRef: _architectureV2N8nInfrastructure.dataBinding.bindingRef, requiredClasses: _architectureV2N8nInfrastructure.dataBinding.classes, locality: _architectureV2N8nInfrastructure.dataBinding.locality}
			}]
		}, _architectureV2N8nTerramateStack.unit]
		renderVariants: [
			{id: "compose", target: "compose", rendererRef: "stackkit", contractHash: "sha256:2d57e3aa7fb43e49641711bc255d38c2539baf0b4446e59836792c528b7a2fd5", unitRefs: ["n8n"], artifactRefs: ["n8n-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "encryption-key"], planInputRefs: []},
			{id: "opentofu", target: "opentofu", rendererRef: "stackkit", contractHash: "sha256:74b2d2a12fa38fd4c6762e8227c323f201fc49e4c3e6fecfaf5853f167570c6a", unitRefs: ["n8n"], artifactRefs: ["n8n-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "encryption-key"], planInputRefs: []},
			{id: "terramate", target: "terramate", rendererRef: "stackkit", contractHash: _architectureV2TerramateStackHashes.workload, unitRefs: ["n8n", "terramate-stack"], artifactRefs: ["n8n-workload-bundle", _architectureV2N8nTerramateStack.contract.id], publicInputRefs: ["delivery-route"], secretInputRefs: ["database-password", "encryption-key"], planInputRefs: []},
		]
		realizationSupport: _architectureV2N8nSupport
		health: [{id: "n8n-http", phase: "continuous", kind: "http", path: "/healthz/readiness", port: 5678, timeoutSeconds: 10, expectedStatuses: [200]}]
		evidence: ["n8n-selected-paas-runtime-contract"]
	},
]
