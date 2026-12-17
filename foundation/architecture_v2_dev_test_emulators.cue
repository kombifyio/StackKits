// Ephemeral Dev test emulators and headless browser grid (D-2026-12-16-02):
//   - `dev-test-devices`:
//       * `redroid` (default): ephemeral Android 16 container requiring Linux
//         /dev/kvm + Android binder/ashmem kernel support; non-backed-up disk,
//         private ADB access (no Guacamole).
//       * `dockur-windows` (alternative): ephemeral KVM Windows test VM with
//         built-in Web-VNC on port 8006 behind private forward-auth; requires
//         Linux /dev/kvm; non-backed-up disk.
//   - `dev-browser-testing`:
//       * `browserless` (default): standard headless Chromium/Playwright grid
//         (NO /dev/kvm required), stateless/ephemeral, custody TOKEN auth,
//         private-by-default HTTPS/WebSocket route.
package foundation

_architectureV2RedroidImage:       {ref: "docker.io/redroid/redroid:16.0.0-250627", digest: "sha256:d89f520484bd16aac244e9832a150f72a8b9296f0b4439f3667c8181d1f3b77f"}
_architectureV2DockurWindowsImage: {ref: "ghcr.io/dockur/windows:6.06", digest: "sha256:16fd7c39a3e48bb946d29c59dc6015942e5b900a1fa5d7e5552053bfc48ee2ea"}
_architectureV2BrowserlessImage:   {ref: "ghcr.io/browserless/chromium:v2.66.0", digest: "sha256:8682b53d1709109055daa0a9f55e3d9253210c902749d696469ed90fcf357429"}

_architectureV2RedroidStack:       _architectureV2WorkloadTerramateStack & {_slug: "redroid", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2DockurWindowsStack: _architectureV2WorkloadTerramateStack & {_slug: "dockur-windows", _placement: {scope: "node-local", cardinality: "one-per-node"}}
_architectureV2BrowserlessStack:   _architectureV2WorkloadTerramateStack & {_slug: "browserless", _placement: {scope: "node-local", cardinality: "one-per-node"}}

_architectureV2DevTestEmulatorProviders: [{
	metadata: {id: "stackkits-redroid", version: "1.0.0"}
	provides: []
	workloadRefs: ["dev-test-devices"]
	requires: [{id: "runtime-paas"}, {id: "service-catalog"}]
	supportedSiteKinds: ["home", "cloud"]
	realization: {kind: "modules", moduleRefs: {required: [], optional: ["stackkits-redroid-runtime"]}}
	evidence: ["redroid-selected-paas-runtime-contract"]
}, {
	metadata: {id: "stackkits-dockur-windows", version: "1.0.0"}
	provides: []
	workloadRefs: ["dev-test-devices"]
	requires: [{id: "runtime-paas"}, {id: "service-catalog"}]
	supportedSiteKinds: ["home", "cloud"]
	realization: {kind: "modules", moduleRefs: {required: [], optional: ["stackkits-dockur-windows-runtime"]}}
	evidence: ["dockur-windows-selected-paas-runtime-contract"]
}, {
	metadata: {id: "stackkits-browserless", version: "1.0.0"}
	provides: []
	workloadRefs: ["dev-browser-testing"]
	requires: [{id: "runtime-paas"}, {id: "service-catalog"}]
	supportedSiteKinds: ["home", "cloud"]
	realization: {kind: "modules", moduleRefs: {required: [], optional: ["stackkits-browserless-runtime"]}}
	evidence: ["browserless-selected-paas-runtime-contract"]
}]

_architectureV2DevTestEmulatorWorkloads: [#WorkloadContractV2 & {
	metadata: {
		id:          "dev-test-devices"
		version:     "1.0.0"
		description: "Ephemeral Linux KVM-gated test emulators for automated UI and integration verification: Redroid (Android 16, requires /dev/kvm + Android binder) or dockur/windows (Windows test VM with built-in Web-VNC, requires /dev/kvm). Ephemeral non-backed-up disks and private-by-default access."
	}
	kind:       "application"
	useCaseRef: "dev"
	functionalCapabilities: ["android-emulator", "windows-test-vm", "ephemeral-test-devices"]
	supportedSiteKinds: ["home", "cloud"]
	dataClasses: []
	defaultAlternative: "redroid"
	computeTiers: {
		low: {included: false, reason: "KVM-accelerated OS and device emulators require at least the standard host floor."}
		standard: {included: true, alternativeID: "redroid"}
		high: {included: true, alternativeID: "redroid"}
	}
	alternatives: [{
		id:          "redroid"
		providerRef: "stackkits-redroid"
		moduleRef:   "stackkits-redroid-runtime"
		route: {serviceRef: "dev-test-devices", healthRef: "redroid-adb"}
		runtime: {
			allowedKinds: ["container"]
			allowedDeliveries: ["application-adapter"]
			allowedAdapterRefs: ["standalone-compose"]
			defaultAdapterRef: "standalone-compose"
			defaultFallbackAdapterRefs: []
			compatibility: [{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: false}}]
		}
		setup: {mode: "manual", owner: "operator", actionRefs: []}
		inputs: {settings: {allowedRefs: [], requiredRefs: []}, secretInputs: {allowedRefs: [], requiredRefs: []}}
	}, {
		id:          "dockur-windows"
		providerRef: "stackkits-dockur-windows"
		moduleRef:   "stackkits-dockur-windows-runtime"
		route: {serviceRef: "dev-test-devices", healthRef: "dockur-windows-http"}
		runtime: {
			allowedKinds: ["container"]
			allowedDeliveries: ["application-adapter"]
			allowedAdapterRefs: ["standalone-compose"]
			defaultAdapterRef: "standalone-compose"
			defaultFallbackAdapterRefs: []
			compatibility: [{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: false}}]
		}
		setup: {mode: "manual", owner: "operator", actionRefs: []}
		inputs: {settings: {allowedRefs: [], requiredRefs: []}, secretInputs: {allowedRefs: [], requiredRefs: []}}
	}]
}, #WorkloadContractV2 & {
	metadata: {
		id:          "dev-browser-testing"
		version:     "1.0.0"
		description: "Isolated headless Chromium/Playwright browser test grid (Browserless) reachable over private HTTPS/WebSocket with custody token authentication. Runs as a standard container with no /dev/kvm requirement and no persistent backup data."
	}
	kind:       "application"
	useCaseRef: "dev"
	functionalCapabilities: ["headless-browser-grid", "playwright-testing"]
	supportedSiteKinds: ["home", "cloud"]
	dataClasses: []
	defaultAlternative: "browserless"
	computeTiers: {
		low: {included: false, reason: "Headless Chromium browser pools require the standard host floor."}
		standard: {included: true, alternativeID: "browserless"}
		high: {included: true, alternativeID: "browserless"}
	}
	alternatives: [{
		id:          "browserless"
		providerRef: "stackkits-browserless"
		moduleRef:   "stackkits-browserless-runtime"
		route: {serviceRef: "dev-browser-testing", healthRef: "browserless-http"}
		runtime: {
			allowedKinds: ["container"]
			allowedDeliveries: ["application-adapter"]
			allowedAdapterRefs: ["standalone-compose"]
			defaultAdapterRef: "standalone-compose"
			defaultFallbackAdapterRefs: []
			compatibility: [{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: false}}]
		}
		setup: {mode: "manual", owner: "operator", actionRefs: []}
		inputs: {
			settings: {allowedRefs: [], requiredRefs: []}
			secretInputs: {allowedRefs: ["token"], requiredRefs: ["token"]}
		}
	}]
}]

_architectureV2DevTestEmulatorLifecycles: [#ApplicationLifecycleContractV1 & {
	metadata: {id: "dev-test-devices", version: "1.0.0", description: "Ephemeral KVM-gated test emulators (Redroid Android or dockur/windows) with non-backed-up disks."}
	workloadRef: "dev-test-devices", useCaseRef: "dev", packageRef: "dev", lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}
}, #ApplicationLifecycleContractV1 & {
	metadata: {id: "dev-browser-testing", version: "1.0.0", description: "Stateless headless Chromium/Playwright test grid (Browserless) with no /dev/kvm requirement."}
	workloadRef: "dev-browser-testing", useCaseRef: "dev", packageRef: "dev", lifecycle: #StandardUseCaseLifecycle & {stages: setup: {}}
}]

_architectureV2RedroidSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0", scope: "concrete", level: "apply-ready", compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["redroid-workload-bundle", _architectureV2RedroidStack.contract.id]
		outputBindings: [{artifactRef: "redroid-workload-bundle", unitRef: "redroid", outputRef: "workloads/redroid/bundle.json"}, _architectureV2RedroidStack.binding]
		contracts: [{
			id: "redroid-workload-bundle", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"], unitRef: "redroid", outputRef: "workloads/redroid/bundle.json"
		}, _architectureV2RedroidStack.contract]
	}
	evidence: requiredRefs: ["redroid-selected-paas-runtime-contract"]
}

_architectureV2DockurWindowsSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0", scope: "concrete", level: "apply-ready", compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: []}
	artifacts: {
		requiredRefs: ["dockur-windows-workload-bundle", _architectureV2DockurWindowsStack.contract.id]
		outputBindings: [{artifactRef: "dockur-windows-workload-bundle", unitRef: "dockur-windows", outputRef: "workloads/dockur-windows/bundle.json"}, _architectureV2DockurWindowsStack.binding]
		contracts: [{
			id: "dockur-windows-workload-bundle", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"], unitRef: "dockur-windows", outputRef: "workloads/dockur-windows/bundle.json"
		}, _architectureV2DockurWindowsStack.contract]
	}
	evidence: requiredRefs: ["dockur-windows-selected-paas-runtime-contract"]
}

_architectureV2BrowserlessSupport: #ModuleRealizationSupportV2 & {
	contractVersion: "1.0.0", scope: "concrete", level: "apply-ready", compatibleRendererRefs: ["stackkit"]
	inputs: {contractComplete: true, requiredRefs: ["token"]}
	artifacts: {
		requiredRefs: ["browserless-workload-bundle", _architectureV2BrowserlessStack.contract.id]
		outputBindings: [{artifactRef: "browserless-workload-bundle", unitRef: "browserless", outputRef: "workloads/browserless/bundle.json"}, _architectureV2BrowserlessStack.binding]
		contracts: [{
			id: "browserless-workload-bundle", kind: "native-config", format: "json", mode: "0640", required: true
			compatibleTargets: ["compose", "opentofu"], unitRef: "browserless", outputRef: "workloads/browserless/bundle.json"
		}, _architectureV2BrowserlessStack.contract]
	}
	evidence: requiredRefs: ["browserless-selected-paas-runtime-contract"]
}

_architectureV2RedroidComputeProfile: #ModuleComputeProfileV2 & {
	description: "Ephemeral Redroid Android 16 test container requiring Linux /dev/kvm and Android binder kernel support. Non-backed-up disk; private ADB access."
	maturity:    "experimental", executable: true, realization: "apply-ready"
	reservation: ramGB: 2.0
	components: ["redroid"]
	provenance: reservation: _architectureV2PolicyReservationProvenance
}

_architectureV2DockurWindowsComputeProfile: #ModuleComputeProfileV2 & {
	description: "Ephemeral dockur/windows KVM test VM with built-in Web-VNC (port 8006) behind private forward-auth. Requires Linux /dev/kvm; disk is non-backed-up."
	maturity:    "experimental", executable: true, realization: "apply-ready"
	reservation: ramGB: 4.0
	components: ["dockur-windows"]
	provenance: reservation: _architectureV2PolicyReservationProvenance
}

_architectureV2BrowserlessComputeProfile: #ModuleComputeProfileV2 & {
	description: "Stateless headless Chromium/Playwright browser test grid (Browserless) with custody token authentication. Standard container; requires no /dev/kvm."
	maturity:    "experimental", executable: true, realization: "apply-ready"
	reservation: ramGB: 1.0
	components: ["browserless"]
	provenance: reservation: _architectureV2PolicyReservationProvenance
}

_architectureV2DevTestEmulatorModules: [{
	metadata: {id: "stackkits-redroid-runtime", version: "1.0.0", description: "Ephemeral Redroid Android 16 container requiring verified Linux /dev/kvm and Android binder/ashmem kernel support; ephemeral non-backed-up /data volume and private ADB access."}
	role:        "workload"
	providerRef: "stackkits-redroid"
	provides: []
	supportedSiteKinds: ["home", "cloud"]
	nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
	computeProfiles: {
		standard: _architectureV2RedroidComputeProfile & _architectureV2CoreHostFloor
		high:     _architectureV2RedroidComputeProfile & _architectureV2CoreHostFloor
	}
	defaultComputeProfile: "standard"
	runtime: {
		kind:              "container"
		delivery:          "application-adapter"
		engine:            "docker"
		image:             _architectureV2RedroidImage
		entryComponentRef: "redroid"
		components: [{
			id:        "redroid"
			role:      "application"
			lifecycle: "daemon"
			image:     _architectureV2RedroidImage
			dependsOn: []
			networkRefs: ["redroid-internal"]
			egress: true
			hostKernelCapabilities: ["kvm", "android-binder"]
			command: [
				"androidboot.redroid_gpu_mode=guest",
				"androidboot.use_memfd=true",
			]
			volumes: [{id: "data", target: "/data", class: "cache", backup: false}]
			health: {kind: "command", command: ["/system/bin/sh", "-ec", "[ \"$(/system/bin/getprop sys.boot_completed)\" = \"1\" ]"]}
			resources: {memoryLimit: "4g", memoryReservation: "2g", cpus: 2}
		}]
	}
	renderUnits: [{
		id: "redroid", kind: "native-config", rendererRef: "stackkit", compatibleTargets: ["compose", "opentofu"]
		templateRef: "builtin://workloads/redroid/bundle/v2.json", version: "2.0.0"
		contractHash: "sha256:30bcbc3c61e2a2aaef201f42086b67be064a92c2f787a0c9dfe08c4fda8a4d3c"
		publicInputRefs: ["delivery-route"]
		inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
		secretInputRefs: []
		outputs: ["workloads/redroid/bundle.json"]
		placement: {scope: "node-local", cardinality: "one-per-node"}
		serviceEndpoints: [{
			serviceRef: "dev-test-devices", upstreamProtocol: "tcp", targetPort: 5555
			requiredPrivilege: "admin", ingressAuth: "forward-auth"
			allowedIngressProtocols: ["tcp"]
			allowedExposures: ["local", "remote-private"]
			originSelector: "control-authority-site"
			healthRef:      "redroid-adb"
		}]
	}, _architectureV2RedroidStack.unit]
	renderVariants: [
		{id: "compose", target: "compose", rendererRef: "stackkit", contractHash: "sha256:66aa1152e7d87b3292a2eefbcca398746546e6499c60b70000a0a7cb34704f02", unitRefs: ["redroid"], artifactRefs: ["redroid-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []},
		{id: "opentofu", target: "opentofu", rendererRef: "stackkit", contractHash: "sha256:52e50871398d3f1fc5bca11be237abce135bdb39157fa33bc23b6b3d18bd0e41", unitRefs: ["redroid"], artifactRefs: ["redroid-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []},
		{id: "terramate", target: "terramate", rendererRef: "stackkit", contractHash: _architectureV2TerramateStackHashes.workload, unitRefs: ["redroid", "terramate-stack"], artifactRefs: ["redroid-workload-bundle", _architectureV2RedroidStack.contract.id], publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []},
	]
	realizationSupport: _architectureV2RedroidSupport
	health: [{id: "redroid-adb", phase: "continuous", kind: "tcp", port: 5555, timeoutSeconds: 10}]
	evidence: ["redroid-selected-paas-runtime-contract"]
}, {
	metadata: {id: "stackkits-dockur-windows-runtime", version: "1.0.0", description: "Ephemeral dockur/windows KVM test VM requiring verified Linux /dev/kvm; exposes built-in Web-VNC on port 8006 behind private forward-auth with an ephemeral non-backed-up /storage disk."}
	role:        "workload"
	providerRef: "stackkits-dockur-windows"
	provides: []
	supportedSiteKinds: ["home", "cloud"]
	nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
	computeProfiles: {
		standard: _architectureV2DockurWindowsComputeProfile & _architectureV2CoreHostFloor
		high:     _architectureV2DockurWindowsComputeProfile & _architectureV2CoreHostFloor
	}
	defaultComputeProfile: "standard"
	runtime: {
		kind:              "container"
		delivery:          "application-adapter"
		engine:            "docker"
		image:             _architectureV2DockurWindowsImage
		entryComponentRef: "dockur-windows"
		components: [{
			id:        "dockur-windows"
			role:      "application"
			lifecycle: "daemon"
			image:     _architectureV2DockurWindowsImage
			dependsOn: []
			networkRefs: ["dockur-windows-internal"]
			egress: true
			hostKernelCapabilities: ["kvm", "tun"]
			environment: {
				VERSION:   "11"
				RAM_SIZE:  "4G"
				CPU_CORES: "2"
				DISK_SIZE: "32G"
			}
			volumes: [{id: "storage", target: "/storage", class: "cache", backup: false}]
			health: {kind: "http", path: "/", port: 8006}
			resources: {memoryLimit: "6g", memoryReservation: "4g", cpus: 2}
		}]
	}
	renderUnits: [{
		id: "dockur-windows", kind: "native-config", rendererRef: "stackkit", compatibleTargets: ["compose", "opentofu"]
		templateRef: "builtin://workloads/dockur-windows/bundle/v2.json", version: "2.0.0"
		contractHash: "sha256:0abacc2ef9089e9479062234c03a525121bf3394907269eb899d093841ccbeb8"
		publicInputRefs: ["delivery-route"]
		inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
		secretInputRefs: []
		outputs: ["workloads/dockur-windows/bundle.json"]
		placement: {scope: "node-local", cardinality: "one-per-node"}
		serviceEndpoints: [{
			serviceRef: "dev-test-devices", upstreamProtocol: "http", targetPort: 8006
			requiredPrivilege: "admin", ingressAuth: "forward-auth"
			allowedIngressProtocols: ["https"]
			allowedExposures: ["local", "remote-private"]
			originSelector: "control-authority-site"
			healthRef:      "dockur-windows-http"
		}]
	}, _architectureV2DockurWindowsStack.unit]
	renderVariants: [
		{id: "compose", target: "compose", rendererRef: "stackkit", contractHash: "sha256:66aa1152e7d87b3292a2eefbcca398746546e6499c60b70000a0a7cb34704f02", unitRefs: ["dockur-windows"], artifactRefs: ["dockur-windows-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []},
		{id: "opentofu", target: "opentofu", rendererRef: "stackkit", contractHash: "sha256:52e50871398d3f1fc5bca11be237abce135bdb39157fa33bc23b6b3d18bd0e41", unitRefs: ["dockur-windows"], artifactRefs: ["dockur-windows-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []},
		{id: "terramate", target: "terramate", rendererRef: "stackkit", contractHash: _architectureV2TerramateStackHashes.workload, unitRefs: ["dockur-windows", "terramate-stack"], artifactRefs: ["dockur-windows-workload-bundle", _architectureV2DockurWindowsStack.contract.id], publicInputRefs: ["delivery-route"], secretInputRefs: [], planInputRefs: []},
	]
	realizationSupport: _architectureV2DockurWindowsSupport
	health: [{id: "dockur-windows-http", phase: "continuous", kind: "http", path: "/", port: 8006, timeoutSeconds: 10, expectedStatuses: [200]}]
	evidence: ["dockur-windows-selected-paas-runtime-contract"]
}, {
	metadata: {id: "stackkits-browserless-runtime", version: "1.0.0", description: "Stateless headless Chromium/Playwright grid (Browserless) running as a standard container with no /dev/kvm requirement, custody TOKEN authentication, and private-by-default routing."}
	role:        "workload"
	providerRef: "stackkits-browserless"
	provides: []
	supportedSiteKinds: ["home", "cloud"]
	nodeSelection: {authority: "control-authority-site", requiredRoles: ["worker"]}
	computeProfiles: {
		standard: _architectureV2BrowserlessComputeProfile & _architectureV2CoreHostFloor
		high:     _architectureV2BrowserlessComputeProfile & _architectureV2CoreHostFloor
	}
	defaultComputeProfile: "standard"
	runtime: {
		kind:              "container"
		delivery:          "application-adapter"
		engine:            "docker"
		image:             _architectureV2BrowserlessImage
		entryComponentRef: "browserless"
		components: [{
			id:        "browserless"
			role:      "application"
			lifecycle: "daemon"
			image:     _architectureV2BrowserlessImage
			dependsOn: []
			networkRefs: ["browserless-internal"]
			egress: true
			environment: {
				HOST:       "0.0.0.0"
				PORT:       "3000"
				CONCURRENT: "4"
				TIMEOUT:    "60000"
			}
			secretEnvironment: {
				TOKEN: "token"
			}
			health: {kind: "http", path: "/.well-known/appspecific/com.chrome.devtools.json", port: 3000}
			resources: {memoryLimit: "2g", memoryReservation: "1g", cpus: 2}
		}]
	}
	renderUnits: [{
		id: "browserless", kind: "native-config", rendererRef: "stackkit", compatibleTargets: ["compose", "opentofu"]
		templateRef: "builtin://workloads/browserless/bundle/v2.json", version: "2.0.0"
		contractHash: "sha256:ecb75b24c0445883ea0be803a7d267e15933bf564c1a8e3ab0a01005db260d00"
		publicInputRefs: ["delivery-route"]
		inputBindings: [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
		secretInputRefs: ["token"]
		outputs: ["workloads/browserless/bundle.json"]
		placement: {scope: "node-local", cardinality: "one-per-node"}
		serviceEndpoints: [{
			serviceRef: "dev-browser-testing", upstreamProtocol: "http", targetPort: 3000
			requiredPrivilege: "user", ingressAuth: "native"
			allowedIngressProtocols: ["https"]
			allowedExposures: ["local", "remote-private"]
			originSelector: "control-authority-site"
			healthRef:      "browserless-http"
		}]
	}, _architectureV2BrowserlessStack.unit]
	renderVariants: [
		{id: "compose", target: "compose", rendererRef: "stackkit", contractHash: "sha256:66aa1152e7d87b3292a2eefbcca398746546e6499c60b70000a0a7cb34704f02", unitRefs: ["browserless"], artifactRefs: ["browserless-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: ["token"], planInputRefs: []},
		{id: "opentofu", target: "opentofu", rendererRef: "stackkit", contractHash: "sha256:52e50871398d3f1fc5bca11be237abce135bdb39157fa33bc23b6b3d18bd0e41", unitRefs: ["browserless"], artifactRefs: ["browserless-workload-bundle"], publicInputRefs: ["delivery-route"], secretInputRefs: ["token"], planInputRefs: []},
		{id: "terramate", target: "terramate", rendererRef: "stackkit", contractHash: _architectureV2TerramateStackHashes.workload, unitRefs: ["browserless", "terramate-stack"], artifactRefs: ["browserless-workload-bundle", _architectureV2BrowserlessStack.contract.id], publicInputRefs: ["delivery-route"], secretInputRefs: ["token"], planInputRefs: []},
	]
	realizationSupport: _architectureV2BrowserlessSupport
	health: [{id: "browserless-http", phase: "continuous", kind: "http", path: "/.well-known/appspecific/com.chrome.devtools.json", port: 3000, timeoutSeconds: 10, expectedStatuses: [200]}]
	evidence: ["browserless-selected-paas-runtime-contract"]
}]
