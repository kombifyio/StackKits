// Package homepage -- IaC-managed homelab start dashboard.
//
// Homepage/gethomepage is the default user-facing start page for a homelab.
// It is configured from generated YAML and reads Docker metadata through a
// Docker Socket Proxy, not by mounting the Docker socket into Homepage.
package homepage

import "github.com/kombifyio/stackkits/foundation"

Contract: foundation.#ModuleContract & {
	metadata: {
		name:        "homepage"
		displayName: "Homepage"
		version:     "1.0.0"
		layer:       "L3-application"
		description: "IaC-managed homelab start dashboard generated from the StackKits service catalog"
		maturity:    "default"
		testScenarios: ["SK-S1", "SK-S2", "SK-S3"]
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
		}
		infrastructure: {
			docker:            true
			network:           "shared"
			persistentStorage: false
		}
	}

	provides: {
		capabilities: {
			"dashboard":         true
			"homelab-startpage": true
			"service-overview":  true
			"docker-discovery":  true
		}
		endpoints: {
			ui: {
				url:         "https://home.{{.domain}}"
				description: "Homelab start dashboard"
			}
		}
	}

	settings: {
		flexible: {
			title: *"My Homelab" | string
		}
	}

	contexts: {
		local: {}
		cloud: {}
		pi: {}
	}

	presentation: {
		guideUrl: "https://docs.kombify.io/stackkits/apps/homepage"
	}

	services: {
		homepage: foundation.#ServiceDefinition & {
			name:  "homepage"
			type:  "dashboard"
			image: "ghcr.io/gethomepage/homepage"
			tag:   "latest"
			upstream: {
				github: {repo: "gethomepage/homepage"}
			}
			required: false
			status:   "implemented"
			needs: ["traefik", "homepage-socket-proxy"]

			placement: {
				nodeType: "main"
				strategy: "single"
			}

			network: {
				traefik: {
					enabled: true
					rule:    "Host(`home.{{.domain}}`)"
					port:    3000
				}
				networks: ["base_net"]
			}

			accessPolicy: {
				outerAuth: "tinyauth-pocketid"
				appAuth:   "none"
				reason:    "Static start dashboard without an own login; the gateway protects the route."
			}

			healthCheck: {
				enabled: true
				http: {
					path:   "/"
					port:   3000
					scheme: "http"
				}
				interval: "30s"
				timeout:  "5s"
				retries:  3
			}

			resources: {
				memory:    "128m"
				memoryMax: "256m"
				cpus:      0.25
			}

			securityContext: {
				noNewPrivileges: true
				capabilitiesDrop: ["ALL"]
			}

			config: {
				dockerDiscovery: {
					mode:                *"socket-proxy" | "tls-remote"
					writableSocketMount: false
				}
				healthStatus: {
					source:              "docker-socket-proxy"
					serverName:          "stackkit"
					containerNameSource: "service-catalog-module-map"
					note:                "Homepage health badges must use Docker container status. Browser-facing .localhost hostnames are not resolvable from inside the Homepage container."
				}
				generatedFiles: ["settings.yaml", "services.yaml", "widgets.yaml", "bookmarks.yaml", "docker.yaml"]

				// Generated + user/agent-owned merge layer.
				//
				// The generatedFiles above are owned by the StackKit and are
				// rewritten from the service catalog on every apply. The
				// overlay files below are owned by the person or the agent
				// operating the stack, live outside the StackKit's write set,
				// and are merged into the generated configuration at apply
				// time. They therefore survive every `stackkit apply`,
				// every template regeneration and every service change
				// without drift and without being overwritten.
				overlay: {
					dir:        "/etc/stackkit/homepage/custom"
					owner:      "user-or-agent"
					preserved:  true
					mergeOrder: "generated-then-overlay"
					precedence: "overlay-wins"
					files: {
						services: {
							file:  "services.yaml"
							shape: "map[group]map[service]attributes"
							merge: "per-group, per-service"
							note: "The overlay attributes are merged into the generated service and win per key; the generated attributes the overlay does not name stay in place. The live widget of a service the catalog enables (Immich, Jellyfin, Traefik) is applied last, so the managed live widget definition wins over an overlay widget of the same service. A tile only the overlay knows is added to its group."
						}
						bookmarks: {
							file:  "bookmarks.yaml"
							shape: "map[group]map[bookmark]attributes"
							merge: "per-group, per-bookmark"
							note: "Bookmarks are merged into the group of the same name; a group only the overlay knows is added as a new group."
						}
						settings: {
							file:  "settings.yaml"
							shape: "map[setting]value"
							merge: "per-setting; `layout` merges per layout group"
							note: "Theme, color and title overrides belong here. `layout` is merged per group so a column change does not drop the generated groups."
						}
						widgets: {
							file:  "widgets.yaml"
							shape: "list[widget]"
							merge: "per-widget-type"
							note: "The overlay replaces a generated widget of the same type and adds every widget type the generated configuration does not have."
						}
					}
					notes: [
						"An overlay file that does not exist is not an error: the generated configuration is used unchanged.",
						"An overlay file that is not valid YAML fails the apply closed, so a broken customization never silently disappears from the start page.",
						"The overlay directory is never written by the StackKit. IaC only creates the empty directory.",
					]
				}

				// Live per-app widgets.
				//
				// A widget credential is never part of the generated YAML.
				// The generated configuration references Homepage's native
				// placeholder and the container receives the value through
				// the container environment (HOMEPAGE_VAR_*) or through a
				// secret file (HOMEPAGE_FILE_*). A widget whose credential
				// is not populated is not rendered at all, so the service
				// keeps its Docker health tile instead of showing a broken
				// widget.
				widgets: {
					credentialPlaceholder: "{{HOMEPAGE_VAR_<NAME>}}"
					secretFilePlaceholder:  "{{HOMEPAGE_FILE_<NAME>}}"
					envPrefix:              "HOMEPAGE_VAR_"
					degradeTo:              "docker-health-tile"
					apps: {
						"Immich": {
							type:       "immich"
							credential: "IMMICH_API_KEY"
							fields:     ["photos", "videos", "storage"]
						}
						"Jellyfin": {
							type:       "jellyfin"
							credential: "JELLYFIN_API_KEY"
							fields:     []
						}
						"Traefik": {
							type:       "traefik"
							credential: ""
							fields:     ["routers", "services", "middleware"]
						}
					}
					note: "Traefik needs no credential because the StackKits Traefik exposes its API insecurely on the internal port. Immich and Jellyfin need an API key with read access."
				}
			}

			labels: {
				"traefik.enable":                                          "true"
				"traefik.http.routers.homepage.rule":                      "Host(`home.{{.domain}}`)"
				"traefik.http.routers.homepage.entrypoints":               "web"
				"traefik.http.services.homepage.loadbalancer.server.port": "3000"
				"stackkit.layer":                                          "3-application"
				"stackkit.managed-by":                                     "selected-paas"
			}

			subdomain: {key: "home", nested: "home", flat: "home"}

			dashboard: {
				icon:      "&#8962;"
				order:     0
				section:   "Platform"
				badge:     "L3 \u00b7 Start"
				enableVar: "enable_homepage"
			}

			output: {
				url:         "https://home.{{.domain}}"
				description: "Homepage homelab start dashboard"
			}
		}

		"homepage-socket-proxy": foundation.#ServiceDefinition & {
			name:  "homepage-socket-proxy"
			type:  "infrastructure"
			image: "tecnativa/docker-socket-proxy"
			tag:   "latest"
			upstream: {
				github: {repo: "Tecnativa/docker-socket-proxy"}
			}
			required: false
			status:   "implemented"
			needs: []

			placement: {
				nodeType: "main"
				strategy: "single"
			}

			network: {
				mode: "bridge"
				networks: ["base_net"]
			}

			environment: {
				LOG_LEVEL:  "warning"
				CONTAINERS: "1"
				INFO:       "1"
				NETWORKS:   "1"
				SERVICES:   "1"
				TASKS:      "1"
				VERSION:    "1"
				POST:       "0"
			}

			volumes: [{
				source:   "/var/run/docker.sock"
				target:   "/var/run/docker.sock"
				type:     "bind"
				readOnly: true
				backup:   false
			}]

			labels: {
				"stackkit.layer":      "3-application"
				"stackkit.managed-by": "selected-paas"
			}

			resources: {
				memory:    "64m"
				memoryMax: "128m"
				cpus:      0.1
			}

			securityContext: {
				noNewPrivileges: true
			}
		}
	}
}
