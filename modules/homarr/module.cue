package homarr

import (
	"encoding/json"

	"github.com/kombifyio/stackkits/foundation"
)

_domain:     "home.{{.domain}}"
_route:      "Host(`\(_domain)`)"
_url:        "https://\(_domain)"
_middleware: "tinyauth@docker"
_proxy:      "homarr-socket-proxy"
_proxyNet:   "homarr-discovery"
_runtimeID:  1000

Contract: foundation.#ModuleContract & {
	metadata: {
		name:        "homarr"
		displayName: "Homarr"
		version:     "1.0.0"
		layer:       "L3-application"
		description: "Opt-in drag-and-drop homelab startpage; IaC-managed Homepage remains the default"
		maturity:    "opt-in"
	}

	delivery: {type: "paas", managedBy: "selected-paas"}

	requires: {
		services: {
			traefik: {minVersion: "3.0", provides: ["reverse-proxy"]}
			tinyauth: {provides: ["forwardauth"]}
			pocketid: {provides: ["oidc"]}
		}
		infrastructure: {docker: true, dockerSocket: true, network: "shared", persistentStorage: true}
	}

	provides: {
		capabilities: {
			"dashboard":         true
			"homelab-startpage": true
			"service-overview":  true
			"docker-discovery":  true
		}
		endpoints: ui: {url: _url, description: "Visually editable homelab startpage"}
	}

	presentation: vendor: {
		name:    "Homarr"
		website: "https://homarr.dev/"
		docs:    "https://homarr.dev/docs/"
		license: "Apache-2.0"
	}

	services: {
		homarr: {
			name:  "homarr"
			type:  "dashboard"
			image: "ghcr.io/homarr-labs/homarr"
			tag:   "v2.17.1@sha256:b0b3ce2b5c025331b78c899938eefc56e073bfe973cb387a0d44957cf60ef33a"
			upstream: github: {repo: "homarr-labs/homarr"}
			required: false
			status:   "beta"
			needs: ["traefik", "tinyauth", _proxy]
			placement: {nodeType: "main", strategy: "single"}

			network: {
				traefik: {enabled: true, rule: _route, port: 7575, tls: true, middlewares: [_middleware]}
				networks: ["base_net", _proxyNet]
			}
			accessPolicy: {
				outerAuth: "tinyauth-pocketid"
				appAuth:   "self-auth"
			}
			healthCheck: {
				enabled: true
				http: {path: "/api/health/live", port: 7575, scheme: "http"}
			}
			environment: {
				PUID:           "\(_runtimeID)"
				PGID:           "\(_runtimeID)"
				AUTH_PROVIDERS: "credentials"
				DOCKER_ENDPOINTS: json.Marshal([{
					id:   "stackkit"
					name: "StackKit inventory"
					kind: "docker"
					transport: {type: "tcp", host: _proxy, port: 2375, allowInsecure: true}
					capabilities: ["inventory"]
				}])
			}
			environmentSecrets: SECRET_ENCRYPTION_KEY: "secret://workloads/homarr/encryption-key"
			volumes: [{source: "homarr-appdata", target: "/appdata", type: "volume", backup: true}]
			securityContext: {
				runAsNonRoot:    false
				noNewPrivileges: true
				capabilitiesDrop: ["ALL"]
				capabilitiesAdd: ["CHOWN", "DAC_OVERRIDE", "SETGID", "SETUID"]
			}
			labels: {
				"traefik.enable":                                        "true"
				"traefik.docker.network":                                "base_net"
				"traefik.http.routers.homarr.rule":                      _route
				"traefik.http.routers.homarr.tls":                       "true"
				"traefik.http.routers.homarr.middlewares":               _middleware
				"traefik.http.services.homarr.loadbalancer.server.port": "7575"
				"stackkit.layer":                                        "3-application"
				"stackkit.managed-by":                                   "selected-paas"
			}
			subdomain: {key: "home", nested: "home", flat: "home"}
		}

		(_proxy): {
			name:     _proxy
			type:     "infrastructure"
			image:    "tecnativa/docker-socket-proxy"
			tag:      "v0.5.0@sha256:1f5038b54f06c3e18422902cf00ba21803d1c97805aae032e5e6673d532d3459"
			required: false
			status:   "beta"
			placement: {nodeType: "main", strategy: "single"}
			network: {mode: "bridge", networks: [_proxyNet]}
			environment: {
				CONTAINERS:     "1"
				PING:           "1"
				VERSION:        "1"
				EVENTS:         "0"
				POST:           "0"
				ALLOW_START:    "0"
				ALLOW_STOP:     "0"
				ALLOW_RESTARTS: "0"
				ALLOW_PAUSE:    "0"
				ALLOW_UNPAUSE:  "0"
			}
			volumes: [{source: "/var/run/docker.sock", target: "/var/run/docker.sock", type: "bind", readOnly: true, backup: false}]
			securityContext: {
				runAsNonRoot:    false
				noNewPrivileges: true
				capabilitiesDrop: ["ALL"]
			}
			labels: {"traefik.enable": "false", "stackkit.layer": "3-application", "stackkit.managed-by": "selected-paas"}
		}
	}
}
