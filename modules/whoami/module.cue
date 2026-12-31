// Package whoami -- Whoami HTTP echo module.
//
// Provides an HTTP echo service for network and routing diagnostics.
// Requires Traefik for reverse proxy routing.
//
// NOTE: traefik/whoami is scratch-based -- NO shell, NO wget, NO curl inside.
// Health checks using shell tools will fail. Test from outside the container only.
package whoami

import "github.com/kombifyio/stackkits/foundation"

// Contract declares what this module requires and provides.
Contract: foundation.#ModuleContract & {
	metadata: {
		name:        "whoami"
		displayName: "Whoami"
		version:     "1.0.0"
		layer:       "L2-platform-diagnostics"
		description: "HTTP echo service for network and routing diagnostics"
		maturity:    "default"
		testScenarios: ["SK-S1", "SK-S2", "SK-S3"]
	}

	requires: {
		services: {
			traefik: {
				minVersion: "3.0"
				provides: ["reverse-proxy"]
			}
		}
		infrastructure: {
			docker:  true
			network: "shared"
		}
	}

	provides: {
		capabilities: {
			"network-test": true
			"http-echo":    true
		}
		endpoints: {
			ui: {
				url:         "https://whoami.{{.domain}}"
				description: "Whoami echo service"
			}
		}
	}

	settings: {}

	contexts: {
		local: {}
		cloud: {}
		pi: {}
	}

	presentation: {
		guideUrl: "https://docs.kombify.io/stackkits/apps/whoami"
	}

	services: whoami: foundation.#ServiceDefinition & {
		name:  "whoami"
		type:  "test"
		image: "traefik/whoami"
		tag:   "latest@sha256:c4717a8d1f0134a7444e24f881160e033991f23027c6c5a9a3f8fd22e70d1d44"
		upstream: {
			github: {repo: "traefik/whoami"}
		}
		required: false
		status:   "implemented"
		needs: ["traefik"]

		placement: {
			nodeType: "all"
			strategy: "single"
		}

		network: {
			traefik: {
				enabled: true
				rule:    "Host(`whoami.{{.domain}}`)"
				port:    80
			}
			networks: ["base_net"]
		}

		accessPolicy: {
			outerAuth: "tinyauth-pocketid"
			appAuth:   "none"
			reason:    "Routing/auth diagnostic endpoint; only meaningful behind the gateway."
		}

		// NOTE: traefik/whoami is scratch-based -- NO shell, NO wget, NO curl inside.
		// Health checks using shell tools will fail. Use TCP check or skip.

		resources: {
			memory:    "16m"
			memoryMax: "32m"
			cpus:      0.1
		}

		security: {
			noNewPrivileges: true
			capDrop: ["ALL"]
			readOnly: true
		}

		labels: {
			"traefik.enable":                                        "true"
			"traefik.http.routers.whoami.rule":                      "Host(`whoami.{{.domain}}`)"
			"traefik.http.routers.whoami.entrypoints":               "web"
			"traefik.http.services.whoami.loadbalancer.server.port": "80"
		}

		subdomain: {key: "whoami", nested: "whoami", flat: "whoami"}
		dashboard: {icon: "&#129302;", order: 20, section: "Platform", badge: "L2 \u00b7 Routing test", enableVar: "enable_whoami"}

		output: {
			url:         "https://whoami.{{.domain}}"
			description: "Whoami network diagnostic service"
		}
	}
}
