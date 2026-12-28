// The module and its authoring catalog consume the same typed field list.
package foundation

import "list"

// #AppModuleV3Slug is a DNS-safe identifier for components, networks,
// volumes and workload references.
#AppModuleV3Slug: =~"^[a-z0-9][a-z0-9-]{0,62}$"

// #AppModuleV3Setting declares one typed owner setting owned by the module.
#AppModuleV3Setting: {
	id:           #AppModuleV3Slug
	type:         "boolean" | "string" | "enum" | "path" | "ipv4" | "url" | "object"
	required:     bool | *false
	default?:     bool | string
	enumValues?:  [...string] & list.MinItems(1)
	description?: string & !=""
}

// #AppModuleV3SettingSet projects the module fields into the authoring catalog.
// Only fields with a UI label are editable through the generic configurator.
// Device paths, endpoints and structured inputs keep their dedicated editors.
#AppModuleV3SettingSet: {
	fields: [...#AppModuleV3Setting]
	labels: {[string]: string & !=""}
	inputs: {
		allowedRefs:  [for s in fields {s.id}]
		requiredRefs: [for s in fields if s.required {s.id}]
		descriptors: [for s in fields if labels[s.id] != _|_ {
			key:   s.id
			label: labels[s.id]
			if s.type == "boolean" {type: "boolean"}
			if s.type != "boolean" {type: "string"}
			if s.type == "enum" {options: s.enumValues}
		}]
	}
}

EntePhotosAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "disable-registration", type: "boolean"},
	]
	labels: {
		"disable-registration": "Disable new account registration"
	}
}

OllamaAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "kombify-connector", type: "boolean"},
		{id: "model-pack-general", type: "boolean"},
		{id: "model-pack-coding", type: "boolean"},
		{id: "model-pack-vision", type: "boolean"},
		{id: "model-size", type: "enum", enumValues: ["small", "medium", "large"]},
		{id: "external-provider", type: "url"},
	]
	labels: {
		"kombify-connector":  "kombify connector"
		"model-pack-general": "General model pack"
		"model-pack-coding":  "Coding model pack"
		"model-pack-vision":  "Vision model pack"
		"model-size":         "Model size"
	}
}

ComfyUIAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "comfyui-api-nodes", type: "boolean"},
	]
	labels: {
		"comfyui-api-nodes": "ComfyUI API nodes"
	}
}

MosquittoAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "lan-listener", type: "boolean"},
		{id: "home-assistant-link", type: "boolean"},
	]
	labels: {
		"home-assistant-link": "Home Assistant link"
	}
}

Zigbee2MQTTAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "usb-device", type: "path", required: true},
		{id: "mqtt-server", type: "url", required: true},
		{id: "zigbee-adapter", type: "enum", enumValues: ["zstack", "ember", "deconz", "zigate", "zboss", "zoh"]},
	]
	labels: {}
}

HomeAssistantAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "kombify-notify", type: "boolean"},
		{id: "lan-discovery", type: "boolean"},
		{id: "matter-server", type: "boolean"},
		{id: "homekit-bridge-ip", type: "ipv4"},
	]
	labels: {
		"lan-discovery":     "Home LAN discovery"
		"matter-server":     "Matter Server"
		"homekit-bridge-ip": "Private IPv4 address for Apple Home"
	}
}

WoodpeckerAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "forge-type", type: "enum", enumValues: ["gitea", "forgejo"]},
		{id: "forge-url", type: "url"},
	]
	labels: {}
}

AdGuardHomeAppSettings: #AppModuleV3SettingSet & {
	fields: [
		{id: "dns-policy", type: "object", required: true},
		{id: "lan-listener", type: "boolean"},
	]
	labels: {}
}
