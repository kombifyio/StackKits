// Package smart_home defines the Smart Home use case package.
//
// Home Assistant owns the product MCP surface via its native /api/mcp server.
// StackKits owns configuration and admitted lifecycle/evidence, not device or
// automation features. Managed profiles describe Cloud-only commercial intent;
// optional local connectivity reuses existing upstream services.
package smart_home

import "github.com/kombifyio/stackkits/foundation"

Package: foundation.#UseCasePackage & {
	metadata: {
		name:        "smart-home"
		useCaseRef:  "smart-home"
		displayName: "Smart Home"
		version:     "0.1.1"
		layer:       "application"
		category:    "smart-home"
		lifecycle:   "pilot"
		description: "Use Home Assistant for ecosystem setup, native MCP and optional device services, or openHAB for its own bindings and rules."
	}

	tools: openhab: {moduleSlug: "openhab", role: "primary", required: false, rationale: "Choose openHAB to use its bindings, items and rules with manually addressed LAN devices.", capabilities: ["smart-home-hub", "automation", "rest-api"]}
	selection: {
		role: "optional"
		defaultTool: {
			moduleSlug:   "home-assistant"
			role:         "primary"
			required:     true
			rationale:    "Home Assistant is the canonical open smart-home control plane and provides the native product MCP server for agents."
			capabilities: ["smart-home-hub", "native-product-mcp", "assist-api", "automation"]
		}
		alternatives: [tools.openhab]
	}

	defaultRuntimeProfile: "self-hosted-container"
	runtimeProfiles: {
		"provisioned-ha-os": {
			displayName:               "New Home Assistant OS appliance"
			description:               "An authorized runtime owner provisions HAOS and applies the fresh-instance baseline. Select the home-assistant-haos workload alternative explicitly."
			realization:               "external"
			placementModes:            ["local-only", "standard"]
			managedServerlessEligible: false
			requiresControlPlane:      false
			requiresLocalBridge:       false
			notes:                     ["Executable through an admitted external API owner. VM resources, images, endpoints and credentials remain in provider custody. Imported data uses home-assistant-imported instead and never receives the fresh baseline."]
		}
		"kombify-managed": {
			displayName:               "Kombify Managed Home Assistant"
			description:               "Kombify operates the Home Assistant runtime, state, routing, auth handoff, backup, and MCP/API wiring without requiring user-owned HA OS hardware."
			realization:               "control-plane"
			placementModes:            ["managed-serverless"]
			managedServerlessEligible: true
			requiresControlPlane:      true
			requiresLocalBridge:       false
			notes:                     ["Cloud-only Managed product intent, outside StackKits and Homelab Core/Standard. Existing Homelab commercial orchestration operates upstream Home Assistant; this is not an admitted native workload alternative."]
		}
		"kombify-managed-hybrid": {
			displayName:               "Kombify Managed Home Assistant with local integrations"
			description:               "Cloud-managed Home Assistant connected to explicitly selected existing local services for LAN and device access. Device and protocol behavior remains upstream-owned."
			realization:               "hybrid"
			placementModes:            ["managed-serverless", "standard"]
			managedServerlessEligible: true
			requiresControlPlane:      true
			requiresLocalBridge:       true
			notes:                     ["Cloud-only Managed intent, outside Homelab Core/Standard. Reuse Home Assistant integrations, an existing MQTT broker and optional Zigbee2MQTT; no Kombify device bridge is implied. Native Mosquitto and Zigbee2MQTT are individually selected optional workloads; they do not grant Managed provisioning or LAN/device access."]
		}
		"self-hosted-container": {
			displayName:               "Self-hosted Home Assistant Container"
			description:               "StackKits deploys Home Assistant Container through the explicitly selected standalone Compose or PaaS adapter."
			realization:               "oss"
			placementModes:            ["local-only", "standard"]
			managedServerlessEligible: false
			requiresControlPlane:      false
			requiresLocalBridge:       false
			notes:                     ["Container mode does not imply Home Assistant OS, Supervisor, add-on store, MQTT, or radio/device integration parity. Cloud placement does not grant access to Home LAN devices."]
		}
		"self-hosted-ha-os": {
			displayName:               "Self-hosted Home Assistant OS"
			description:               "The user brings a Home Assistant OS device or VM; StackKits records and connects to it."
			realization:               "external"
			placementModes:            ["local-only", "standard"]
			managedServerlessEligible: false
			requiresControlPlane:      false
			requiresLocalBridge:       false
			notes:                     ["External integration intent. Native StackKits does not install Home Assistant OS or admit this profile as a workload alternative."]
		}
		"bring-your-own-ha": {
			displayName:               "Bring Your Own Home Assistant"
			description:               "An existing Home Assistant instance is connected through its native MCP/API surfaces."
			realization:               "external"
			placementModes:            ["local-only", "standard", "managed-serverless"]
			managedServerlessEligible: true
			requiresControlPlane:      false
			requiresLocalBridge:       false
			notes:                     ["External integration intent. Connecting an existing instance is not provided by the native Home Assistant Container rollout."]
		}
	}

	committed: [
		{kit: "basement-kit", alternative: "home-assistant", adapter: "standalone-compose", tier: "standard"},
	]
	journey: {
		outcome:       "Change an entity's state from the Home Assistant UI and see it persist across a restart."
		invariantData: ["Home Assistant configuration and entity registry"]
	}
	recovery: sequence: ["home-assistant/config"]
	scenarios: [{id: "SK-S1", role: "optional"}]
	computeTiers: {
		low: {
			included:   true
			moduleSlug: "home-assistant"
			functions:  ["smart-home-hub", "automation"]
			load:       {residency: "always-on", baseline: "active-resident", burst: "interactive"}
			notes:      ["24/7 radio/state loop is the base load. Classic constrained-device resident. Native MCP and extra bridges stay optional."]
		}
		standard: {
			included:   true
			moduleSlug: "home-assistant"
			functions:  ["smart-home-hub", "native-product-mcp", "assist-api", "automation"]
			load:       {residency: "always-on", baseline: "active-resident", burst: "interactive"}
		}
		high: {
			included:   true
			moduleSlug: "home-assistant"
			functions:  ["smart-home-hub", "native-product-mcp", "assist-api", "automation"]
			load:       {residency: "always-on", baseline: "active-resident", burst: "interactive"}
			notes:      ["Same OSS functions as standard. Managed/hybrid profiles are realization, not a kit graph."]
		}
	}

	tools: {
		"home-assistant": {
			moduleSlug:   "home-assistant"
			role:         "primary"
			required:     true
			rationale:    "Primary smart-home product and native MCP/API owner."
			capabilities: ["native-product-mcp", "rest-api", "websocket-api", "assist-api"]
		}
		mosquitto: {
			moduleSlug:   "mosquitto"
			role:         "supporting"
			required:     false
			rationale:    "Optional native smart-home-mqtt workload. Explicit home-assistant-link joins its private network; the verified Home Assistant owner setup configures MQTT from the applied broker and node custody while preserving existing integrations. A LAN listener remains a separate choice."
			capabilities: ["mqtt"]
		}
		zigbee2mqtt: {
			moduleSlug:   "zigbee2mqtt"
			role:         "supporting"
			required:     false
			rationale:    "Optional native smart-home-zigbee workload with explicit MQTT server, credential custody and serial device intent. Home Assistant discovery is upstream-owned; device support needs its own receipt."
			capabilities: ["zigbee", "mqtt-bridge"]
		}
		esphome: {
			moduleSlug: "esphome"
			role:       "supporting"
			required:   false
			rationale:  "Optional native smart-home-esphome workload to build and update firmware for owner-managed ESPHome devices."
			capabilities: ["esphome"]
		}
	}

	connectors: {
		stackkit: {
			kind:         "stackkit"
			name:         "stackkit"
			owner:        "stackkit"
			endpoint:     "/mcp"
			transport:    "streamable-http"
			auth:         "stackkit-mcp-token"
			capabilities: ["lifecycle", "setup", "evidence", "handoff"]
		}
		"home-assistant": {
			kind:          "home-assistant-native"
			name:          "home-assistant"
			owner:         "product"
			endpoint:      "/api/mcp"
			transport:     "streamable-http"
			auth:          "home-assistant-auth"
			nativeProduct: true
			capabilities:  ["assist", "exposed-entities", "tools", "resources"]
		}
	}

	productApis: {
		rest: {
			protocol: "rest"
			basePath: "/api"
			auth:     "home-assistant-auth"
			purpose:  "Health checks, state snapshots, service calls, and setup verification."
		}
		websocket: {
			protocol: "websocket"
			basePath: "/api/websocket"
			auth:     "home-assistant-auth"
			purpose:  "Live events, state changes, device/entity/area context, and RIL observation."
		}
	}

	ril: capabilities: {
		inventory: {
			mode:      "read"
			authority: "read-only"
			source:    "product-mcp"
			evidence:  "Entity/device/area inventory from Home Assistant exposed entities."
		}
		status: {
			mode:      "read"
			authority: "read-only"
			source:    "product-api"
			evidence:  "REST/WebSocket health, integration, and state summary."
		}
		"automation-plan": {
			mode:      "plan"
			authority: "read-only"
			source:    "product-mcp"
			evidence:  "Draft automation or scene plan without applying changes."
		}
		"service-call": {
			mode:             "write"
			authority:        "gated-write"
			source:           "product-mcp"
			requiresApproval: true
			evidence:         "Audited Home Assistant service call through exposed MCP tools."
		}
		"bridge-diagnostics": {
			mode:      "ops"
			authority: "read-only"
			source:    "bridge"
			evidence:  "Bridge, MQTT, Zigbee, Z-Wave, Matter/Thread, and local-network diagnostics."
		}
		"ecosystem-integration-inspect": {
			mode:      "read"
			authority: "read-only"
			source:    "stackkit-mcp"
			evidence:  "Verified per-ecosystem readback for SmartThings, Loxone direct read-only, KNX, Google Home (exposure, Assistant SDK, Nest), Apple HomeKit (Bridge vs Device) and Matter via existing connector custody."
		}
		"ecosystem-integration-configure": {
			mode:             "write"
			authority:        "gated-write"
			source:           "stackkit-mcp"
			requiresApproval: true
			evidence:         "Owner-approved native Home Assistant config-flow and application_credentials setup with post-action readback; never automates personal logins or writes to Loxone."
		}
		"loxone-structure-import": {
			mode:      "read"
			authority: "read-only"
			source:    "stackkit-mcp"
			evidence:  "Direct read-only Loxone Miniserver LoxAPP3.json import into the household home graph via node-local custody."
		}
	}

	setup: {
		defaultPolicy: "on_demand"
		drops: [
			{
				name:        "home-assistant-owner-bootstrap"
				policy:      "on_demand"
				description: "Create the Homelab owner through Home Assistant onboarding (/api/onboarding/users) using StackKit admin credentials. Password never appears in generate artifacts."
			},
			{
				name:        "openhab-owner-bootstrap"
				policy:      "on_demand"
				description: "Create (when explicitly gated via allowFirstOwnerRegistration) or verify the first openHAB administrator through openHAB's OAuth2 PKCE flow (/auth and /rest/auth/token) with verified administrator REST readback and Main UI wizard status."
			},
		]
	}

	evidence: {
		healthChecks: ["home-assistant-route", "home-assistant-api", "home-assistant-native-mcp"]
		required:     ["route", "auth", "backup", "owner-bootstrap", "native-product-mcp", "runtime-owner", "removal"]
	}

	agentSurface: {
		// HAOS and imported or observed instances have no StackKits-managed route.
		productAlternatives: ["home-assistant"]
		equipPolicy:         "on-generate"
		lifecycleMcp:        {}
		productMcps: [{
			id:                   "home-assistant"
			owner:                "product"
			endpoint:             "/api/mcp"
			transport:            "streamable-http"
			auth:                 "home-assistant-auth"
			generateClientConfig: true
		}]
		apis: [{
			alternatives: ["home-assistant"]
			id:           "rest"
			protocol:     "rest"
			purpose:      "Health, state snapshots, service calls, and setup verification."
			auth:         "home-assistant-auth"
		}, {
			alternatives: ["home-assistant"]
			id:           "websocket"
			protocol:     "websocket"
			purpose:      "Live events, state changes, and device/entity/area context."
			auth:         "home-assistant-auth"
		}, {
			alternatives: ["openhab"]
			id:           "openhab"
			protocol:     "rest"
			purpose:      "Verify openHAB pinned release, first administrator account, administrator REST privileges and Main UI setup wizard status through the admitted local HTTP interface. Use Main UI for Things, items, bindings and rules."
			auth:         "oauth2-pkce"
		}]
		skills: [{id: "openhab-bindings", audience: "stack-operator", source: "stackkits", path: "use-cases/smart-home/agent/openhab-bindings/SKILL.md", alternatives: ["openhab"]}, {
			id:           "homelab-mcp"
			audience:     "product-user"
			source:       "stackkits"
			alternatives: ["home-assistant", "home-assistant-haos", "home-assistant-imported", "home-assistant-existing"]
			path:         "use-cases/smart-home/agent/homelab-mcp/SKILL.md"
		}, {
			id:           "mqtt-discovery"
			audience:     "stack-operator"
			source:       "stackkits"
			alternatives: ["mosquitto"]
			path:         "use-cases/smart-home/agent/mqtt-discovery/SKILL.md"
		}, {
			id:           "ecosystem-integrations"
			audience:     "stack-operator"
			source:       "stackkits"
			alternatives: ["home-assistant"]
			path:         "use-cases/smart-home/agent/ecosystem-integrations/SKILL.md"
		}]
		cliHelpers: [{
			alternatives: ["home-assistant", "home-assistant-existing", "home-assistant-imported", "home-assistant-haos", "openhab"]
			command:      "stackkit agent mcp-config"
			purpose:      "Print the StackKit lifecycle MCP connection for the selected hub. A managed Home Assistant container can also provide its product MCP."
		}, {
			alternatives: ["home-assistant"]
			command:      "stackkit setup smart-home-integrations inspect --credentials-file .stackkit/setup/home-assistant-owner.json --json"
			purpose:      "Inspect live per-ecosystem state, prerequisites and active flows for SmartThings, Loxone, KNX, Google Home, Apple HomeKit and Matter."
		}, {
			alternatives: ["home-assistant"]
			command:      "stackkit setup smart-home-integrations configure --credentials-file .stackkit/setup/home-assistant-owner.json --integration-file <file> --owner-approve --json"
			purpose:      "Run an owner-approved native Home Assistant integration setup step (KNX, Matter, HomeKit Bridge/Device, SmartThings/Google OAuth preparation) with verified readback."
		}, {
			alternatives: ["home-assistant"]
			command:      "stackkit setup loxone-import --credential-file .stackkit/loxone-credential.json --graph-file <file> --json"
			purpose:      "Read the Loxone Miniserver structure file (LoxAPP3.json) read-only and merge its rooms and controls into the household home graph."
		}, {
			alternatives: ["openhab"]
			command:      "stackkit setup smart-home --credentials-file .stackkit/setup/openhab-owner.json --owner-approve --json"
			purpose:      "Create (when explicitly gated) or verify the first openHAB administrator after apply, check administrator REST access and Main UI wizard status, and record the plan-bound setup result."
		}]
		configBaseline: {
			status:         "declared"
			moduleInputRef: "stackkits-home-assistant-runtime"
		}
		uiModules: [{
			id:              "smart-home-household-room"
			surface:         "dashboard"
			moduleType:      "smart_home.room"
			targetDashboard: "household"
			autoPlace:       "auto_with_undo"
			primary:         true
			titleKey:        "stackkit.smart_home.room.title"
			dataBinding: {
				mode:   "model_free"
				source: "home.state"
				slots: [{
					slot:      "temperature"
					fieldPath: "climate.temperature_c"
					valueType: "number"
				}, {
					slot:      "front_door_lock_state"
					fieldPath: "security.front_door_locked"
					valueType: "status_badge"
				}]
			}
			actions: [{
				actionType:  "light.toggle"
				labelSource: "renderer_derived"
				targetId:    "light.living_room_main"
			}, {
				actionType:  "scene.activate"
				labelSource: "renderer_derived"
				targetId:    "scene.evening_relax"
			}]
		}, {
			id:         "smart-home-device-card"
			surface:    "a2ui_card"
			moduleType: "a2ui.device_card"
			autoPlace:  "picker_only"
			primary:    false
			titleKey:   "stackkit.smart_home.device_card.title"
			dataBinding: {
				mode:   "model_free"
				source: "home.state"
				slots: [{
					slot:      "device_state"
					fieldPath: "device.state"
					valueType: "status_badge"
				}]
			}
			actions: [{
				actionType:  "light.brightness"
				labelSource: "renderer_derived"
				targetId:    "light.living_room_main"
			}]
		}]
	}

	lifecycle: foundation.#StandardUseCaseLifecycle & {
		stages: setup: {}
	}
}
