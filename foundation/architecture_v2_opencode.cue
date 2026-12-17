// Sandboxed OpenCode Server (D-2026-12-16-02): model-agnostic open-source
// coding agent server (`opencode serve`) alternative to T3 Code / Workbench
// host inside the `dev-workbench` workload. Runs under gVisor (`runsc`) with
// no host Docker socket, persistent state/workspace volumes under owner
// custody, and a private HTTPS route behind forward-auth only.
package foundation

_architectureV2OpenCodeImage: {ref: "ghcr.io/anomalyco/opencode:2.5.1", digest: "sha256:74533198ef795e10c1c9ba5379cf3df6c4ca7368574560c5cddfb0d926803f7e"}
_architectureV2OpenCodeStack: _architectureV2WorkloadTerramateStack & {_slug: "opencode", _placement: {scope: "node-local", cardinality: "one-per-node"}}

_architectureV2OpenCodeInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "dev-workbench", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "opencode", volumeRef: "state", target: "/var/lib/opencode", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "dev-workbench"},
		{componentRef: "opencode", volumeRef: "workspace", target: "/workspace", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "dev-workbench"},
		{componentRef: "opencode", volumeRef: "cache", target: "/var/cache/opencode", class: "cache", backup: false, dataClasses: []},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses, backupDataClass: _architectureV2VolumeBackupClasses["\(a.componentRef)/\(a.volumeRef)"]}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2OpenCodeAlternative: {
	id:          "opencode"
	providerRef: "stackkits-opencode"
	moduleRef:   "stackkits-opencode-runtime"
	route: {serviceRef: "dev-workbench", healthRef: "opencode-http"}
	runtime: {
		allowedKinds: ["container"]
		allowedDeliveries: ["application-adapter"]
		allowedAdapterRefs: ["standalone-compose"]
		defaultAdapterRef: "standalone-compose"
		defaultFallbackAdapterRefs: []
		compatibility: [{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}}]
	}
	setup: {mode: "manual", owner: "operator", actionRefs: []}
	infrastructure: _architectureV2OpenCodeInfrastructure
	inputs: {settings: {allowedRefs: [], requiredRefs: []}, secretInputs: {allowedRefs: [], requiredRefs: []}}
}

_architectureV2OpenCodeProviders: [{
	metadata: {id: "stackkits-opencode", version: "1.0.0"}
	provides: []
	workloadRefs: ["dev-workbench"]
	requires: [{id: "runtime-paas"}, {id: "service-catalog"}, {id: "storage-data-policy"}, {id: "backup-core"}]
	supportedSiteKinds: ["home", "cloud"]
	realization: {kind: "modules", moduleRefs: {required: [], optional: ["stackkits-opencode-runtime"]}}
	evidence: ["opencode-selected-paas-runtime-contract"]
}]

_architectureV2OpenCodeSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0"
	scope:           "concrete"
	level:           "apply-ready"
	compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["opencode-workload-bundle", _architectureV2OpenCodeStack.contract.id]
		outputBindings: [{artifactRef: "opencode-workload-bundle", unitRef: "opencode", outputRef: "workloads/opencode/bundle.json"}, _architectureV2OpenCodeStack.binding]
		contracts: [{
			id: "opencode-workload-bundle", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"], unitRef: "opencode", outputRef: "workloads/opencode/bundle.json"
		}, _architectureV2OpenCodeStack.contract]
	}
	evidence: requiredRefs: ["opencode-selected-paas-runtime-contract"]
}

_architectureV2OpenCodeComputeProfile: #ModuleComputeProfileV2 & {
	description: "Sandboxed OpenCode Server (`opencode serve`) running under gVisor (runsc) with persistent state/workspace volumes and no host Docker socket."
	maturity:    "experimental", executable: true, realization: "apply-ready"
	reservation: ramGB: 0.5
	components: ["opencode"]
	provenance: reservation: _architectureV2PolicyReservationProvenance
}

_architectureV2OpenCodeModules: [{
	metadata: {id: "stackkits-opencode-runtime", version: "1.0.0", description: "Sandboxed OpenCode Server (`opencode serve`) running under gVisor (`runsc`) with persistent state and workspace volumes, private HTTPS route behind forward-auth, and no host Docker socket."}
	role:        "workload"
	providerRef: "stackkits-opencode"
	provides: []
	supportedSiteKinds: ["home", "cloud"]
	nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
	computeProfiles: {
		standard: _architectureV2OpenCodeComputeProfile & _architectureV2CoreHostFloor
		high:     _architectureV2OpenCodeComputeProfile & _architectureV2CoreHostFloor
	}
	defaultComputeProfile: "standard"
	runtime: {
		kind:              "container"
		delivery:          "application-adapter"
		engine:            "docker"
		image:             _architectureV2OpenCodeImage
		entryComponentRef: "opencode"
		components: [{
			id:             "opencode"
			role:           "application"
			lifecycle:      "daemon"
			image:          _architectureV2OpenCodeImage
			dependsOn: []
			networkRefs: ["opencode-internal"]
			egress:         true
			init:           true
			sandboxRuntime: "runsc"
			command: ["serve", "--hostname", "0.0.0.0", "--port", "4096"]
			environment: {
				XDG_DATA_HOME:   "/var/lib/opencode/data"
				XDG_CONFIG_HOME: "/var/lib/opencode/config"
				XDG_STATE_HOME:  "/var/lib/opencode/state"
				XDG_CACHE_HOME:  "/var/cache/opencode"
			}
			volumes: [
				{id: "state", target: "/var/lib/opencode", class: "persistent", backup: true},
				{id: "workspace", target: "/workspace", class: "persistent", backup: true},
				{id: "cache", target: "/var/cache/opencode", class: "cache", backup: false},
			]
			health: {kind: "http", path: "/global/health", port: 4096}
			resources: {memoryLimit: "4g", memoryReservation: "512m", cpus: 2}
		}]
	}
	renderUnits: [{
		id: "opencode", kind: "native-config", rendererRef: "stackkit", compatibleTargets: ["compose", "opentofu"]
		templateRef: "builtin://workloads/opencode/bundle/v2.json", version: "2.0.0"
		contractHash: "sha256:6d729ae11f75041e5d16e51da1a5c2ab6dc3d56cd2f9b8826b26313b0674e70a"
		publicInputRefs: ["delivery-route"]
		inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
		secretInputRefs: []
		outputs: ["workloads/opencode/bundle.json"]
		placement: {scope: "node-local", cardinality: "one-per-node"}
		serviceEndpoints: [{
			serviceRef: "dev-workbench", upstreamProtocol: "http", targetPort: 4096
			requiredPrivilege: "admin", ingressAuth: "forward-auth"
			allowedIngressProtocols: ["https"]
			allowedExposures: ["local", "remote-private"]
			originSelector: "control-authority-site"
			healthRef:      "opencode-http"
			data: {bindingRef: "dev-workbench", requiredClasses: ["personal"], locality: "primary-site"}
		}]
	}, _architectureV2OpenCodeStack.unit]
	renderVariants: [
		{id: "compose", target: "compose", rendererRef: "stackkit", contractHash: "sha256:66aa1152e7d87b3292a2eefbcca398746546e6499c60b70000a0a7cb34704f02", unitRefs: ["opencode"], artifactRefs: ["opencode-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []},
		{id: "opentofu", target: "opentofu", rendererRef: "stackkit", contractHash: "sha256:52e50871398d3f1fc5bca11be237abce135bdb39157fa33bc23b6b3d18bd0e41", unitRefs: ["opencode"], artifactRefs: ["opencode-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []},
		{id: "terramate", target: "terramate", rendererRef: "stackkit", contractHash: _architectureV2TerramateStackHashes.workload, unitRefs: ["opencode", "terramate-stack"], artifactRefs: ["opencode-workload-bundle", _architectureV2OpenCodeStack.contract.id], publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []},
	]
	realizationSupport: _architectureV2OpenCodeSupport
	health: [{id: "opencode-http", phase: "continuous", kind: "http", path: "/global/health", port: 4096, timeoutSeconds: 10, expectedStatuses: [200]}]
	evidence: ["opencode-selected-paas-runtime-contract"]
}]
