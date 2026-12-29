// Self-hosted CI/CD workflows for Dev (D-2026-12-16-02):
//   - Woodpecker CI (default): server control plane + gVisor-isolated local-backend
//     agent with zero host Docker socket exposure.
//   - Forgejo Actions Runner (alternative): GitHub Actions-compatible runner
//     executing in gVisor (`runsc`) host mode (`docker_host: "-"`) with zero
//     host Docker socket or privileged DinD exposure.
package foundation

_architectureV2WoodpeckerServerImage: {ref: "docker.io/woodpeckerci/woodpecker-server:v3.21.0", digest: "sha256:54000bd06b022dcac0b8fd987072c43766ed10b7643cf25ad9ff70af51196f08"}
_architectureV2WoodpeckerAgentImage:  {ref: "docker.io/woodpeckerci/woodpecker-agent:v3.21.0-alpine", digest: "sha256:9beb35360f55122b4a4042f9e2c00894165237d827447f4ad44f1b7c95434aec"}
_architectureV2ForgejoRunnerImage:    {ref: "data.forgejo.org/forgejo/runner:12.13.3", digest: "sha256:89b58bbed7d829a0a9f50044440c6d7139df656fdb0e47767c1d7b46e48da3ac"}

_architectureV2WoodpeckerStack:    _architectureV2WorkloadTerramateStack & {_slug: "woodpecker", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2ForgejoRunnerStack: _architectureV2WorkloadTerramateStack & {_slug: "forgejo-runner", _placement: {scope: "node-local", cardinality: "one-per-node"}}

// Woodpecker Server persists its SQLite state under /var/lib/woodpecker (backed
// up under owner custody). The gVisor agent's /tmp/woodpecker workspace is
// ephemeral cache (backup: false).
_architectureV2WoodpeckerInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "dev-ci", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "woodpecker-server", volumeRef: "data", target: "/var/lib/woodpecker", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "dev-ci"},
		{componentRef: "woodpecker-agent", volumeRef: "workspace", target: "/tmp/woodpecker", class: "cache", backup: false, dataClasses: []},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses, backupDataClass: _architectureV2VolumeBackupClasses["\(a.componentRef)/\(a.volumeRef)"]}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

// Forgejo Runner persists its registration state and config under /data (backed
// up) while its Actions build cache under /data/cache is ephemeral (backup: false).
_architectureV2ForgejoRunnerInfrastructure: #WorkloadInfrastructureV1 & {
	dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: "dev-ci", classes: ["personal"], locality: "primary-site"}
	storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [
		{componentRef: "forgejo-runner", volumeRef: "data", target: "/data", class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: "dev-ci"},
		{componentRef: "forgejo-runner", volumeRef: "cache", target: "/data/cache", class: "cache", backup: false, dataClasses: []},
	]}
	backupSource: {moduleRef: "stackkits-backup-source", allocations: [for a in storageAllocation.allocations if a.backup {componentRef: a.componentRef, volumeRef: a.volumeRef, dataClasses: a.dataClasses, backupDataClass: _architectureV2VolumeBackupClasses["\(a.componentRef)/\(a.volumeRef)"]}]}
	snapshot: moduleRef: "stackkits-snapshot"
	restore: moduleRef:  "stackkits-restore"
	recovery: moduleRef: "stackkits-recovery"
}

_architectureV2DevCIProviders: [{
	metadata: {id: "stackkits-woodpecker", version: "1.0.0"}
	provides: []
	workloadRefs: ["dev-ci"]
	requires: [{id: "runtime-paas"}, {id: "service-catalog"}, {id: "storage-data-policy"}, {id: "backup-core"}]
	supportedSiteKinds: ["home"]
	realization: {kind: "modules", moduleRefs: {required: [], optional: ["stackkits-woodpecker-runtime"]}}
	evidence: ["woodpecker-selected-paas-runtime-contract"]
}, {
	metadata: {id: "stackkits-forgejo-runner", version: "1.0.0"}
	provides: []
	workloadRefs: ["dev-ci"]
	requires: [{id: "runtime-paas"}, {id: "service-catalog"}, {id: "storage-data-policy"}, {id: "backup-core"}]
	supportedSiteKinds: ["home"]
	realization: {kind: "modules", moduleRefs: {required: [], optional: ["stackkits-forgejo-runner-runtime"]}}
	evidence: ["forgejo-runner-selected-paas-runtime-contract"]
}]

_architectureV2DevCIWorkloads: [#WorkloadContractV2 & {
	metadata: {
		id:          "dev-ci"
		version:     "1.0.0"
		description: "Host-Docker-socket-free self-hosted CI/CD for Dev: Woodpecker CI (default, server + gVisor-isolated local-backend agent) or Forgejo Actions Runner (alternative, gVisor-isolated host-mode runner)."
	}
	kind:       "application"
	useCaseRef: "dev"
	functionalCapabilities: ["ci-cd", "build-pipelines", "workflow-runner"]
	supportedSiteKinds: ["home"]
	dataClasses: ["personal"]
	defaultAlternative: "woodpecker"
	computeTiers: {
		low: {included: false, reason: "Isolated CI/CD pipelines require the standard 4 GiB host floor."}
		standard: {included: true, alternativeID: "woodpecker"}
		high: {included: true, alternativeID: "woodpecker"}
	}
	alternatives: [{
		id:          "woodpecker"
		providerRef: "stackkits-woodpecker"
		moduleRef:   "stackkits-woodpecker-runtime"
		route: {serviceRef: "dev-ci", healthRef: "woodpecker-http"}
		runtime: {
			allowedKinds: ["container"]
			allowedDeliveries: ["application-adapter"]
			allowedAdapterRefs: ["standalone-compose"]
			defaultAdapterRef: "standalone-compose"
			defaultFallbackAdapterRefs: []
			compatibility: [{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}}]
		}
		setup: {mode: "manual", owner: "operator", actionRefs: []}
		infrastructure: _architectureV2WoodpeckerInfrastructure
		inputs: {
			settings: WoodpeckerAppSettings.inputs
			secretInputs: {
				allowedRefs: ["agent-secret", "forge-client", "forge-secret"]
				requiredRefs: ["agent-secret", "forge-client", "forge-secret"]
			}
		}
	}, {
		id:          "forgejo-runner"
		providerRef: "stackkits-forgejo-runner"
		moduleRef:   "stackkits-forgejo-runner-runtime"
		route: {serviceRef: "dev-ci", healthRef: "forgejo-runner-http"}
		runtime: {
			allowedKinds: ["container"]
			allowedDeliveries: ["application-adapter"]
			allowedAdapterRefs: ["standalone-compose"]
			defaultAdapterRef: "standalone-compose"
			defaultFallbackAdapterRefs: []
			compatibility: [{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}}]
		}
		setup: {mode: "manual", owner: "operator", actionRefs: []}
		infrastructure: _architectureV2ForgejoRunnerInfrastructure
		inputs: {
			settings: ForgejoRunnerAppSettings.inputs
			secretInputs: {
				allowedRefs: ["registration-token"]
				requiredRefs: ["registration-token"]
			}
		}
	}]
}]

_architectureV2DevCILifecycles: [#ApplicationLifecycleContractV1 & {
	metadata: {id: "dev-ci", version: "1.0.0", description: "Self-hosted CI/CD pipelines (Woodpecker CI or Forgejo Actions Runner) without host Docker socket exposure."}
	workloadRef: "dev-ci", useCaseRef: "dev", packageRef: "dev", lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}
}]

_architectureV2WoodpeckerSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0", scope: "concrete", level: "apply-ready", compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["agent-secret", "forge-client", "forge-secret"]}
	artifacts: {
		requiredRefs: ["woodpecker-workload-bundle", _architectureV2WoodpeckerStack.contract.id]
		outputBindings: [{artifactRef: "woodpecker-workload-bundle", unitRef: "woodpecker", outputRef: "workloads/woodpecker/bundle.json"}, _architectureV2WoodpeckerStack.binding]
		contracts: [{
			id: "woodpecker-workload-bundle", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"], unitRef: "woodpecker", outputRef: "workloads/woodpecker/bundle.json"
		}, _architectureV2WoodpeckerStack.contract]
	}
	evidence: requiredRefs: ["woodpecker-selected-paas-runtime-contract"]
}

_architectureV2ForgejoRunnerSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0", scope: "concrete", level: "apply-ready", compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["registration-token"]}
	artifacts: {
		requiredRefs: ["forgejo-runner-workload-bundle", _architectureV2ForgejoRunnerStack.contract.id]
		outputBindings: [{artifactRef: "forgejo-runner-workload-bundle", unitRef: "forgejo-runner", outputRef: "workloads/forgejo-runner/bundle.json"}, _architectureV2ForgejoRunnerStack.binding]
		contracts: [{
			id: "forgejo-runner-workload-bundle", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"], unitRef: "forgejo-runner", outputRef: "workloads/forgejo-runner/bundle.json"
		}, _architectureV2ForgejoRunnerStack.contract]
	}
	evidence: requiredRefs: ["forgejo-runner-selected-paas-runtime-contract"]
}

_architectureV2WoodpeckerComputeProfile: #ModuleComputeProfileV2 & {
	description: "Woodpecker CI server + gVisor-sandboxed local-backend agent (no host Docker socket). Server persists SQLite state; agent workspace is ephemeral."
	maturity:    "experimental", executable: true, realization: "apply-ready"
	reservation: ramGB: 0.75
	components: ["woodpecker-server", "woodpecker-agent"]
	provenance: reservation: _architectureV2PolicyReservationProvenance
}

_architectureV2ForgejoRunnerComputeProfile: #ModuleComputeProfileV2 & {
	description: "Forgejo Actions Runner executing inside gVisor (runsc) in host mode (docker_host disabled; no host Docker socket or privileged DinD)."
	maturity:    "experimental", executable: true, realization: "apply-ready"
	reservation: ramGB: 0.5
	components: ["forgejo-runner"]
	provenance: reservation: _architectureV2PolicyReservationProvenance
}

_architectureV2ForgejoRunnerStart: "mkdir -p /data /data/cache && chown -R 1000:1000 /data /data/cache && (grep -q '^[^:]*:[^:]*:1000:' /etc/group || addgroup -g 1000 runner) && grp=$(awk -F: '$3==1000{print $1;exit}' /etc/group) && (grep -q '^[^:]*:[^:]*:1000:' /etc/passwd || adduser -D -u 1000 -G \"$grp\" -h /data runner) && usr=$(awk -F: '$3==1000{print $1;exit}' /etc/passwd) && printf 'log:\\n  level: %s\\nrunner:\\n  file: /data/.runner\\n  capacity: %s\\n  timeout: %s\\n  labels:\\n    - \"linux-host:host\"\\ncache:\\n  enabled: true\\n  dir: /data/cache\\n  host: 0.0.0.0\\n  port: 8088\\ncontainer:\\n  docker_host: \"-\"\\n' \"${STACKKIT_RUNNER_LOG_LEVEL:-info}\" \"${STACKKIT_RUNNER_CAPACITY:-2}\" \"${STACKKIT_RUNNER_TIMEOUT:-1h}\" > /data/config.yaml && chown 1000:1000 /data/config.yaml && exec su -s /bin/sh \"$usr\" -c 'export HOME=/data; if [ ! -f /data/.runner ]; then /bin/forgejo-runner register --no-interactive --instance http://forgejo:3000 --token \"$FORGEJO_RUNNER_REGISTRATION_TOKEN\" --name stackkit-runner --labels \"linux-host:host\" --config /data/config.yaml; fi; exec /bin/forgejo-runner daemon --config /data/config.yaml'"

_architectureV2DevCIModules: [{
	metadata: {id: "stackkits-woodpecker-runtime", version: "1.0.0", description: "Woodpecker CI v3 control plane paired with a gVisor (`runsc`) local-backend agent; exposes no host Docker socket and serves only a private HTTPS UI."}
	role:        "workload"
	providerRef: "stackkits-woodpecker"
	provides: []
	supportedSiteKinds: ["home"]
	nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
	computeProfiles: {
		standard: _architectureV2WoodpeckerComputeProfile & _architectureV2CoreHostFloor
		high:     _architectureV2WoodpeckerComputeProfile & _architectureV2CoreHostFloor
	}
	defaultComputeProfile: "standard"
	runtime: {
		kind:              "container"
		delivery:          "application-adapter"
		engine:            "docker"
		image:             _architectureV2WoodpeckerServerImage
		entryComponentRef: "woodpecker-server"
		components: [{
			id:        "woodpecker-server"
			role:      "application"
			lifecycle: "daemon"
			image:     _architectureV2WoodpeckerServerImage
			dependsOn: []
			networkRefs: ["woodpecker-internal"]
			egress: true
			environment: {
				WOODPECKER_OPEN:          "false"
				WOODPECKER_ADMIN:         "owner"
				WOODPECKER_DB_DRIVER:     "sqlite3"
				WOODPECKER_DB_DATASOURCE: "/var/lib/woodpecker/woodpecker.sqlite"
			}
			secretEnvironment: {
				WOODPECKER_AGENT_SECRET: "agent-secret"
			}
			volumes: [{id: "data", target: "/var/lib/woodpecker", class: "persistent", backup: true}]
			health: {kind: "http", path: "/healthz", port: 8000}
			resources: {memoryLimit: "512m", memoryReservation: "128m"}
		}, {
			id:             "woodpecker-agent"
			role:           "application"
			lifecycle:      "daemon"
			image:          _architectureV2WoodpeckerAgentImage
			dependsOn: ["woodpecker-server"]
			networkRefs: ["woodpecker-internal"]
			egress:         true
			sandboxRuntime: "runsc"
			entrypoint: ["/bin/sh", "-ec", "command -v git >/dev/null 2>&1 || apk add --no-cache git >/dev/null; exec /bin/woodpecker-agent"]
			environment: {
				WOODPECKER_SERVER:        "woodpecker-server:9000"
				WOODPECKER_BACKEND:       "local"
				WOODPECKER_HEALTHCHECK:   "true"
				WOODPECKER_MAX_WORKFLOWS: "2"
			}
			secretEnvironment: {
				WOODPECKER_AGENT_SECRET: "agent-secret"
			}
			volumes: [{id: "workspace", target: "/tmp/woodpecker", class: "cache", backup: false}]
			health: {kind: "http", path: "/healthz", port: 3000}
			resources: {memoryLimit: "4g", memoryReservation: "512m", cpus: 2}
		}]
	}
	renderUnits: [{
		id: "woodpecker", kind: "native-config", rendererRef: "stackkit", compatibleTargets: ["compose", "opentofu"]
		templateRef: "builtin://workloads/woodpecker/bundle/v2.json", version: "2.0.0"
		contractHash: "sha256:aec6b5e5e82e0e3975a7de3111f5fb37c585001d37208846c993880e6e70ab79"
		publicInputRefs: ["delivery-route", "forge-type", "forge-url"]
		inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
		secretInputRefs: ["agent-secret", "forge-client", "forge-secret"]
		outputs: ["workloads/woodpecker/bundle.json"]
		placement: {scope: "node-local", cardinality: "one-per-node"}
		serviceEndpoints: [{
			serviceRef: "dev-ci", upstreamProtocol: "http", targetPort: 8000
			requiredPrivilege: "user", ingressAuth: "forward-auth"
			allowedIngressProtocols: ["https"]
			allowedExposures: ["local", "remote-private"]
			originSelector: "control-authority-site"
			healthRef:      "woodpecker-http"
			data: {bindingRef: "dev-ci", requiredClasses: ["personal"], locality: "primary-site"}
		}]
	}, _architectureV2WoodpeckerStack.unit]
	renderVariants: [
		{id: "compose", target: "compose", rendererRef: "stackkit", contractHash: "sha256:66aa1152e7d87b3292a2eefbcca398746546e6499c60b70000a0a7cb34704f02", unitRefs: ["woodpecker"], artifactRefs: ["woodpecker-workload-bundle"], publicInputRefs: ["delivery-route", "forge-type", "forge-url"], secretInputRefs: ["agent-secret", "forge-client", "forge-secret"], planInputRefs: []},
		{id: "opentofu", target: "opentofu", rendererRef: "stackkit", contractHash: "sha256:52e50871398d3f1fc5bca11be237abce135bdb39157fa33bc23b6b3d18bd0e41", unitRefs: ["woodpecker"], artifactRefs: ["woodpecker-workload-bundle"], publicInputRefs: ["delivery-route", "forge-type", "forge-url"], secretInputRefs: ["agent-secret", "forge-client", "forge-secret"], planInputRefs: []},
		{id: "terramate", target: "terramate", rendererRef: "stackkit", contractHash: _architectureV2TerramateStackHashes.workload, unitRefs: ["woodpecker", "terramate-stack"], artifactRefs: ["woodpecker-workload-bundle", _architectureV2WoodpeckerStack.contract.id], publicInputRefs: ["delivery-route", "forge-type", "forge-url"], secretInputRefs: ["agent-secret", "forge-client", "forge-secret"], planInputRefs: []},
	]
	realizationSupport: _architectureV2WoodpeckerSupport
	health: [{id: "woodpecker-http", phase: "continuous", kind: "http", path: "/healthz", port: 8000, timeoutSeconds: 10, expectedStatuses: [200]}]
	evidence: ["woodpecker-selected-paas-runtime-contract"]
}, {
	metadata: {id: "stackkits-forgejo-runner-runtime", version: "1.0.0", description: "Forgejo Actions Runner executing inside a gVisor (`runsc`) sandbox with Docker disabled (`docker_host: \"-\"`) and zero host Docker socket exposure."}
	role:        "workload"
	providerRef: "stackkits-forgejo-runner"
	provides: []
	supportedSiteKinds: ["home"]
	nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
	computeProfiles: {
		standard: _architectureV2ForgejoRunnerComputeProfile & _architectureV2CoreHostFloor
		high:     _architectureV2ForgejoRunnerComputeProfile & _architectureV2CoreHostFloor
	}
	defaultComputeProfile: "standard"
	runtime: {
		kind:              "container"
		delivery:          "application-adapter"
		engine:            "docker"
		image:             _architectureV2ForgejoRunnerImage
		entryComponentRef: "forgejo-runner"
		components: [{
			id:             "forgejo-runner"
			role:           "application"
			lifecycle:      "daemon"
			image:          _architectureV2ForgejoRunnerImage
			dependsOn: []
			networkRefs: ["forgejo-runner-internal"]
			peerNetworks: [{workloadRef: "dev", networkRef: "forgejo-internal"}]
			egress:         true
			sandboxRuntime: "runsc"
			command: ["/bin/sh", "-ec", _architectureV2ForgejoRunnerStart]
			secretEnvironment: {
				FORGEJO_RUNNER_REGISTRATION_TOKEN: "registration-token"
			}
			volumes: [
				{id: "data", target: "/data", class: "persistent", backup: true},
				{id: "cache", target: "/data/cache", class: "cache", backup: false},
			]
			health: {kind: "http", path: "/", port: 8088}
			resources: {memoryLimit: "4g", memoryReservation: "512m", cpus: 2}
		}]
	}
	renderUnits: [{
		id: "forgejo-runner", kind: "native-config", rendererRef: "stackkit", compatibleTargets: ["compose", "opentofu"]
		templateRef: "builtin://workloads/forgejo-runner/bundle/v2.json", version: "2.0.0"
		contractHash: "sha256:27bc0094aaed35fe93bd0d1e232f5cf954b8f696837f23b98bf7d5b662586431"
		publicInputRefs: ["delivery-route"]
		inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
		secretInputRefs: ["registration-token"]
		outputs: ["workloads/forgejo-runner/bundle.json"]
		placement: {scope: "node-local", cardinality: "one-per-node"}
		serviceEndpoints: [{
			serviceRef: "dev-ci", upstreamProtocol: "http", targetPort: 8088
			requiredPrivilege: "admin", ingressAuth: "forward-auth"
			allowedIngressProtocols: ["https"]
			allowedExposures: ["local", "remote-private"]
			originSelector: "control-authority-site"
			healthRef:      "forgejo-runner-http"
			data: {bindingRef: "dev-ci", requiredClasses: ["personal"], locality: "primary-site"}
		}]
	}, _architectureV2ForgejoRunnerStack.unit]
	renderVariants: [
		{id: "compose", target: "compose", rendererRef: "stackkit", contractHash: "sha256:66aa1152e7d87b3292a2eefbcca398746546e6499c60b70000a0a7cb34704f02", unitRefs: ["forgejo-runner"], artifactRefs: ["forgejo-runner-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: ["registration-token"], planInputRefs: []},
		{id: "opentofu", target: "opentofu", rendererRef: "stackkit", contractHash: "sha256:52e50871398d3f1fc5bca11be237abce135bdb39157fa33bc23b6b3d18bd0e41", unitRefs: ["forgejo-runner"], artifactRefs: ["forgejo-runner-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: ["registration-token"], planInputRefs: []},
		{id: "terramate", target: "terramate", rendererRef: "stackkit", contractHash: _architectureV2TerramateStackHashes.workload, unitRefs: ["forgejo-runner", "terramate-stack"], artifactRefs: ["forgejo-runner-workload-bundle", _architectureV2ForgejoRunnerStack.contract.id], publicInputRefs: ["delivery-route"], secretInputRefs: ["registration-token"], planInputRefs: []},
	]
	realizationSupport: _architectureV2ForgejoRunnerSupport
	health: [{id: "forgejo-runner-http", phase: "continuous", kind: "http", path: "/", port: 8088, timeoutSeconds: 10, expectedStatuses: [200, 404]}]
	evidence: ["forgejo-runner-selected-paas-runtime-contract"]
}]
