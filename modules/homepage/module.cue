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
			tag:   "latest@sha256:65d652fe02e7372763dbb75cd0d2f537cdbf9c0e9faf2803b27111f0212f4b76"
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

				curation: {
					theme:       "dark"
					color:       "zinc"
					headerStyle: "clean"
					statusStyle: "dot"
					tabs: {
						Home: ["Smart Home", "Media", "Photos", "Files"]
						Platform: ["Monitoring", "Security", "Platform", "Applications"]
					}
					omitEmptyGeneratedGroups: true
					bookmarksGroups: ["kombify", "StackKits"]
				}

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
							note: "Generated catalog services are grouped by Use Case (Smart Home, Media, Photos, Files, Monitoring, Security, Platform) and enriched with curated icons. Overlay attributes are merged into the generated service and win per key; generated attributes the overlay does not name stay in place. Managed live widgets (Traefik) are applied last so an overlay cannot drop them. A tile only the overlay knows is added to its group."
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
							note: "Theme, color and title overrides belong here. `layout` is merged per group so a column change does not drop the generated Use-Case groups and tabs."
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
				// Homepage never receives application API keys through OpenTofu
				// variables or plaintext container environment variables
				// (HOMEPAGE_VAR_*), so credentials never enter OpenTofu state.
				// Only unauthenticated internal widgets (Traefik) are enabled
				// by default; all other services keep their Docker Socket Proxy
				// health badge until node-local HOMEPAGE_FILE_* secret mounts
				// are provisioned outside OpenTofu state.
				widgets: {
					secretFilePlaceholder: "{{HOMEPAGE_FILE_<NAME>}}"
					plaintextEnvAllowed:   false
					degradeTo:             "docker-health-tile"
					apps: {
						"Traefik": {
							type:       "traefik"
							credential: ""
							fields:     ["routers", "services", "middleware"]
						}
					}
					note: "Traefik needs no credential because the StackKits Traefik exposes its API on the internal network port. Authenticated per-app widgets (such as Immich or Jellyfin) are intentionally omitted from OpenTofu env variables and require node-local HOMEPAGE_FILE_* secret custody."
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
			tag:   "latest@sha256:db498882be4d6725fecebfe4654e69738ace919c783702d7116dd650aeeda57a"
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
