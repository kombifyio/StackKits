// Package dozzle -- Dozzle container log viewer module.
//
// Provides real-time Docker container log viewing via web UI.
// Uses socket-proxy for Docker API access (never mounts docker.sock directly).
package dozzle

import "github.com/kombifyio/stackkits/foundation"

// Contract declares what this module requires and provides.
Contract: foundation.#ModuleContract & {
	metadata: {
		name:        "dozzle"
		displayName: "Dozzle"
		version:     "1.1.0"
		layer:       "L3-application"
		description: "Real-time Docker container log viewer"
		maturity:    "opt-in"
		testScenarios: ["SK-S2", "SK-S3"]
	}

	delivery: {
		type:      "paas"
		managedBy: "selected-paas"
	}

	requires: {
		services: {
			traefik: {
				minVersion: "3.0"
				provides: ["reverse-proxy"]
			}
			"socket-proxy": {
				provides: ["docker-api-proxy"]
			}
		}
		infrastructure: {
			docker:  true
			network: "shared"
		}
	}

	provides: {
		capabilities: {
			"log-viewer":     true
			"container-logs": true
		}
		endpoints: {
			ui: {
				url:         "https://logs.{{.domain}}"
				description: "Dozzle log viewer"
			}
		}
	}

	settings: {
		flexible: {
			logLevel: *"info" | "debug"
		}
	}

	contexts: {
		local: {}
		cloud: {}
		pi: {}
	}

	services: dozzle: foundation.#ServiceDefinition & {
		name:     "dozzle"
		type:     "logging"
		image:    "amir20/dozzle"
		tag:      "latest@sha256:2bfe2e4a8616969a5a6e640a9c56919b11ac10257537d05ce4d250fede45a4b9"
		upstream: {
			github: {repo: "amir20/dozzle"}
		}
		required: false
		status:   "implemented"
		needs: ["traefik", "socket-proxy"]

		placement: {
			nodeType: "all"
			strategy: "single"
		}

		network: {
			traefik: {
				enabled: true
				rule:    "Host(`logs.{{.domain}}`)"
				port:    8080
			}
			networks: ["frontend", "socket-proxy-net"]
		}

		accessPolicy: {
			outerAuth: "tinyauth-pocketid"
			appAuth:   "none"
			reason:    "Log viewer with no own authentication; relies on the gateway."
		}

		// No docker.sock — uses DOCKER_HOST=tcp://socket-proxy:2375
		environment: {
			DOCKER_HOST: "tcp://socket-proxy:2375"
		}

		healthCheck: {
			enabled: true
			http: {
				path:   "/"
				port:   8080
				scheme: "http"
			}
			interval: "30s"
			timeout:  "5s"
			retries:  3
		}

		resources: {
			memory:    "64m"
			memoryMax: "128m"
			cpus:      0.25
		}

		security: {
			noNewPrivileges: true
			capDrop: ["ALL"]
			readOnly: true
			tmpfs: ["/tmp"]
		}

		labels: {
			"traefik.enable":                                        "true"
			"traefik.http.routers.dozzle.rule":                      "Host(`logs.{{.domain}}`)"
			"traefik.http.routers.dozzle.entrypoints":               "web"
			"traefik.http.services.dozzle.loadbalancer.server.port": "8080"
			"stackkit.layer":                                        "3-application"
			"stackkit.managed-by":                                   "selected-paas"
		}

		subdomain: {key: "logs", nested: "logs", flat: "logs"}

		output: {
			url:         "https://logs.{{.domain}}"
			description: "Dozzle container log viewer"
		}
	}
}
