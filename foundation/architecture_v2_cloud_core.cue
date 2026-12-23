package foundation

import "list"

// The standalone and the joined Cloud core are separate module identities that
// reuse these pinned core components.
_architectureV2CloudCoreBaseComponents: [
	{
		id: "router", role: "application", lifecycle: "daemon"
		image: {
			ref:    "ghcr.io/traefik/traefik:v3"
			digest: "sha256:652929a140a32d7cafafb13c6cdfab5376cfeff800f51397b87b524501ed02a8"
		}
		dependsOn: ["socket-proxy"], networkRefs: ["cloud-core", "cloud-control"]
		health: {kind: "http", path: "/ping", port: 8080}
		resources: {memoryLimit: "256m"}
	},
	{
		id: "socket-proxy", role: "application", lifecycle: "daemon"
		image: {
			ref:    "ghcr.io/tecnativa/docker-socket-proxy:v0.4.2"
			digest: "sha256:1f3a6f303320723d199d2316a3e82b2e2685d86c275d5e3deeaf182573b47476"
		}
		dependsOn: [], networkRefs: ["cloud-control"]
		health: {kind: "image"}
		resources: {memoryLimit: "128m"}
	},
	{
		id: "pocketid", role: "application", lifecycle: "daemon"
		image: {
			ref:    "ghcr.io/pocket-id/pocket-id:v3.0.0"
			digest: "sha256:1245337d448f53626d7dad60babd8971360ffc1feef7950a49664b6ba69d7002"
		}
		dependsOn: [], networkRefs: ["cloud-core"]
		volumes: [
			{id: "pocketid-data", target: "/app/data", class: "persistent", backup: true},
			{id: "pocketid-cache", target: "/app/cache", class: "cache", backup: false},
		]
		health: {kind: "command", command: ["/app/pocket-id", "healthcheck"]}
		resources: {memoryLimit: "512m"}
	},
	{
		id: "tinyauth", role: "application", lifecycle: "daemon"
		image: {
			ref:    "ghcr.io/tinyauthapp/tinyauth:v5.1.2"
			digest: "sha256:910f84801dc9597398458d45f8d305eb232dc583d6927c87cc29626527947d35"
		}
		dependsOn: ["pocketid"], networkRefs: ["cloud-core"]
		volumes: [{id: "tinyauth-data", target: "/data", class: "persistent", backup: true}]
		health: {kind: "command", command: ["tinyauth", "healthcheck"]}
		resources: {memoryLimit: "256m"}
	},
]

_architectureV2CloudCoreHubComponent: {
	id: "hub", role: "application", lifecycle: "daemon"
	image: {
		ref:    "docker.io/library/nginx:alpine"
		digest: "sha256:4a73073bd557c65b759505da037898b61f1be6cbcc3c2c3aeac22d2a470c1752"
	}
	dependsOn: ["tinyauth"], networkRefs: ["cloud-core"]
	health: {kind: "http", path: "/healthz", port: 80}
	resources: {memoryLimit: "256m"}
}

// Every Core runs the StackKits server so the installation's own router can
// publish its MCP endpoint (ADR-0044). The image is only a pinned runtime
// base; the executable is the stackkit-server binary of the release that
// applies, staged next to the Compose project and mounted read-only.
_architectureV2StackKitServerComponent: {
	_networkRef: string | *"cloud-core"
	id:          "stackkit-server", role: "application", lifecycle: "daemon"
	image: {
		ref:    "docker.io/library/alpine:3.24"
		digest: "sha256:294b683cb724975bec92580e1e685676bd4b50bda910ddb8c51d4cabeaec77e6"
	}
	dependsOn: [], networkRefs: [_networkRef]
	health: {kind: "http", path: "/health", port: 8082}
	resources: {memoryLimit: "256m"}
}

_architectureV2CloudCoreStandaloneComponents: list.Concat([_architectureV2CloudCoreBaseComponents, [_architectureV2CloudCoreHubComponent, _architectureV2StackKitServerComponent, _architectureV2LocalKopiaComponent & {_networkRef: "cloud-backup"}]])

_architectureV2CloudCoreHealthContracts: [
	{id: "cloud-router-http", kind: "http", path: "/ping", port: 8080, expectedStatuses: [200]},
	{id: "cloud-pocketid-http", kind: "http", path: "/", port: 1411, expectedStatuses: [200, 302]},
	{id: "cloud-tinyauth-http", kind: "http", path: "/", port: 3000, expectedStatuses: [200, 302]},
	{id: "cloud-hub-http", kind: "http", path: "/healthz", port: 80, expectedStatuses: [200]},
	{id: "cloud-stackkit-server-http", kind: "http", path: "/health", port: 8082, expectedStatuses: [200]},
	// The router admin API answers 200 only while Traefik serves the MCP
	// router, so a missing or unrouted /mcp fails Verify.
	{id: "cloud-stackkit-mcp-route", kind: "http", path: "/api/http/routers/stackkit-mcp@docker", port: 8080, expectedStatuses: [200]},
]

_architectureV2CloudStandaloneServiceControls: [
	for control in _cloudCoreServiceControls {
		key:            control.key
		serviceRef:     control.serviceRef
		adapter:        control.adapter
		runtimeRef:     "cloud-core-standalone"
		componentRefs:  control.componentRefs
		allowedActions: control.allowedActions
		critical:       control.critical
	},
]

// The joined Cloud core of a Modern Homelab runs on the Cloud member only:
// Traefik, the socket proxy, stackkit-server with the remote Access Gate and,
// since B1, the Cloud server's own Kopia for the applications placed on it.
// Identity, the hub and PaaS management stay with Home, so none of their
// components, endpoints, listeners or controls exist here.
_architectureV2CloudCoreJoinedComponents: list.Concat([[
	for component in _architectureV2CloudCoreBaseComponents
	if component.id == "router" || component.id == "socket-proxy" {component},
], [_architectureV2StackKitServerComponent, _architectureV2LocalKopiaComponent & {_networkRef: "cloud-backup"}]])

// #WorkloadAlternativeV2 requires a route endpoint. The gate endpoint names the
// Access Gate listener, admits only remote-private, which a Modern Homelab
// grants only to Home origins, and no renderer serves a route to it.
_architectureV2CloudJoinedServiceEndpoints: [{
	serviceRef:        "gate", upstreamProtocol: "http", targetPort: 8083
	requiredPrivilege: "sign-in"
	ingressAuth:       "none"
	allowedIngressProtocols: ["https"]
	allowedExposures: ["remote-private"]
	originSelector: "single-site"
	healthRef:      "cloud-stackkit-server-http"
}]

_architectureV2CloudJoinedRuntimeListeners: [
	for listener in _cloudCoreRuntimeListeners
	if list.Contains(["web-http", "web-https", "router-admin", "stackkit-server-direct"], listener.id) {listener},
]

_architectureV2CloudJoinedHealthContracts: [
	for health in _architectureV2CloudCoreHealthContracts
	if health.id == "cloud-router-http" || health.id == "cloud-stackkit-server-http" {health},
]

// The same projection as the standalone controls, limited to controls whose
// components all run on the joined core. Every Cloud core control includes a
// component the joined core omits (the base control includes the hub), so
// the list is empty.
_architectureV2CloudJoinedServiceControls: [
	for control in _cloudCoreServiceControls
	if len([for componentRef in control.componentRefs if !list.Contains(["router", "socket-proxy", "stackkit-server"], componentRef) {componentRef}]) == 0 {
		key:            control.key
		serviceRef:     control.serviceRef
		adapter:        control.adapter
		runtimeRef:     "cloud-core-joined"
		componentRefs:  control.componentRefs
		allowedActions: control.allowedActions
		critical:       control.critical
	},
]

// The joined core reads the compiler-owned route list (the input keeps its
// catalog name) and the compiler-owned Kopia source of its own node; it has
// no TinyAuth.
_architectureV2CloudJoinedCoreRenderInputs: _architectureV2CoreComposeRenderInputs
