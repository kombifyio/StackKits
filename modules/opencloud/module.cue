// Package opencloud -- OpenCloud files module.
//
// Transitional module contract for the BaseKit files use case.
package opencloud

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/kombifyio/stackkits/foundation"
)

_runtimeImages: foundation.ArchitectureV2ModuleImages["stackkits-opencloud-runtime"]

Contract: foundation.#ModuleContract & {
	metadata: {
		name:        "opencloud"
		displayName: "OpenCloud"
		version:     "9.3.0"
		layer:       "L3-application"
		description: "Native file management and sharing with OpenCloud"
		maturity:    "opt-in"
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
			persistentStorage: true
			network:           "shared"
			minMemory:         "1g"
		}
	}

	provides: {
		capabilities: {
			"files":            true
			"document-storage": true
			"file-sharing":     true
		}
		endpoints: {
			ui: {
				url:         "https://files.{{.domain}}"
				description: "OpenCloud web UI"
			}
		}
	}

	contexts: {
		local: {}
		cloud: {}
		pi: {}
	}

	presentation: {
		guideUrl: "https://docs.kombify.io/guides/stackkits/use-cases/documents-and-files"
		clients: [{
			platform: "android"
			kind:     "store"
			url:      "https://play.google.com/store/apps/details?id=eu.opencloud.android"
		}, {
			platform: "android"
			kind:     "store"
			url:      "https://f-droid.org/packages/eu.opencloud.android/"
		}, {
			platform: "ios"
			kind:     "store"
			url:      "https://apps.apple.com/app/id6743121005"
		}, {
			platform: "windows"
			kind:     "store"
			url:      "https://apps.microsoft.com/detail/9pbx43hcmldq"
		}, {
			platform: "macos"
			kind:     "download"
			url:      "https://github.com/opencloud-eu/desktop/releases/latest"
		}, {
			platform: "linux"
			kind:     "download"
			url:      "https://github.com/opencloud-eu/desktop/releases/latest"
		}]
		vendor: {
			name:    "OpenCloud"
			website: "https://opencloud.eu"
			docs:    "https://docs.opencloud.eu"
			license: "Apache-2.0"
		}
	}

	services: opencloud: foundation.#ServiceDefinition & {
		name:        "opencloud"
		displayName: "Files"
		description: "Files and sharing with native filesystem metadata; no SQL service"
		type:        "storage"
		image:       _runtimeImages["opencloud"].image
		tag:         _runtimeImages["opencloud"].tag
		upstream: {
			github: {repo: "opencloud-eu/opencloud"}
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
				rule:    "Host(`files.{{.domain}}`)"
				port:    9200
			}
			networks: ["base_net"]
		}

		accessPolicy: {
			outerAuth:      "tinyauth-pocketid"
			appAuth:        "self-auth"
			ownerBootstrap: "The guarded first-start initializer consumes the node-custodied bootstrap environment once; repeat start preserves the instance identity."
		}

		volumes: [{source: "opencloud-config", target: "/etc/opencloud", type: "volume", backup: true, description: "Initialized instance configuration and private signing state"}, {source: "opencloud-data", target: "/var/lib/opencloud", type: "volume", backup: true, description: "Native file content and filesystem metadata"}]

		healthCheck: {
			enabled: true
			http: {
				path:   "/"
				port:   9200
				scheme: "http"
			}
			interval: "30s"
			timeout:  "5s"
			retries:  5
		}

		config: {
			serviceGroup: "files"
			routeRole:    "files"
			replacementContract: {
				stableRouteKey:  "files"
				stableLocalSlug: "files"
				requiredCapabilities: ["files", "document-storage"]
				bootstrapRequirements: ["create-first-admin", "disable-demo-users"]
				note: "Any replacement files module must keep the files route role and document equivalent owner bootstrap steps."
			}
		}

		resources: {
			memory:    "1g"
			memoryMax: "2g"
			cpus:      1
		}

		security: {
			noNewPrivileges: true
			capDrop: ["ALL"]
		}

		labels: {
			"traefik.enable":                                           "true"
			"traefik.http.routers.opencloud.rule":                      "Host(`files.{{.domain}}`)"
			"traefik.http.routers.opencloud.entrypoints":               "web"
			"traefik.http.services.opencloud.loadbalancer.server.port": "9200"
			"stackkit.layer":                                           "3-application"
			"stackkit.managed-by":                                      "selected-paas"
		}

		subdomain: {key: "files", nested: "files", flat: "files"}
		dashboard: {icon: "&#128193;", order: 60, section: "Applications", badge: "L3 \u00b7 Files", enableVar: "enable_files"}

		output: {
			url:         "https://files.{{.domain}}"
			description: "OpenCloud file sharing"
		}
	}

}

// AppModuleV3 is the #AppModuleV3 declaration of opencloud (ADR-0055 Phase 2A).
AppModuleV3: foundation.#AppModuleV3 & {
	let _images = foundation.AppModuleV3CatalogImages["stackkits-opencloud-runtime"]
	apiVersion:     "stackkit.app-module/v3"
	moduleRef:      "stackkits-opencloud-runtime"
	workloadRef:    "files"
	alternativeRef: "opencloud"
	release:        foundation.ArchitectureV2ModuleImages[moduleRef][entryComponent].release
	entryComponent: "opencloud"
	// Keep the plan free of startup commands. Bind the released v1 template
	// to the same entrypoint that the node runs on first start and restart.
	let _startup = [for c in components if c.id == entryComponent {c.entrypoint}][0]
	catalog: foundation.AppModuleV3CatalogTemplates[moduleRef][entryComponent] & {
		displayName:       Contract.metadata.displayName
		schemaFormat:      "workload-bundle/v2"
		schemaBoundary:    "provider-lifecycle:not-owned|components:opencloud|bootstrap:node-owned-private-env|startup:sha256:\(hex.Encode(sha256.Sum256(_startup[2])))|secret-material:not-included"
		renderEntrypoint:  true
		originOptional:    true
		routeProtocols:    ["https"]
		routePrivateOnly:  true
		routeAuthRequired: true
		dataBinding:       "workload"
		forbidAccelerator: true
	}
	delivery: {contract: "opentofu-stage1", resourcePrefix: "workload"}
	settings: foundation.OpenCloudAppSettings.fields
	capabilities: {required: ["runtime-paas", "service-catalog", "storage-data-policy", "backup-core"], provided: []}
	lifecycle: {
		setupMode: "manual"
	}
	route: {
		serviceRef:        "files"
		targetPort:        9200
		upstreamProtocol:  "http"
		ingressAuth:       "forward-auth"
		healthRef:         "opencloud-http"
		requiredPrivilege: "user"
		allowedExposures: ["local", "remote-private"]
	}
	secrets: {
		"owner-password": {purpose: "Custody secret slot owner-password for opencloud", person: {use: "sign-in", account: "admin"}}
	}
	backup: {
		hookRef:  "hook/quiesce-stop"
		probeRef: "probe/http-status"
	}
	networks: {
		"opencloud-internal": {}
	}
	components: [
		{
			id:        "opencloud"
			role:      "application"
			lifecycle: "daemon"
			image:     _images["opencloud"]
			// The first start creates the configuration with the owner password, which
			// then leaves the environment before the server runs.
			entrypoint: ["/bin/sh", "-ec", #"""
				#!/bin/sh
				set -eu
				config_dir=${OC_CONFIG_DIR:-/etc/opencloud}
				if [ ! -f "$config_dir/opencloud.yaml" ]; then
				  if [ -z "${IDM_ADMIN_PASSWORD:-}" ]; then
				    printf '%s\n' 'OpenCloud bootstrap material is absent from node custody.' >&2
				    exit 1
				  fi
				  if ! opencloud init >/dev/null 2>&1; then
				    unset IDM_ADMIN_PASSWORD
				    printf '%s\n' 'OpenCloud initial configuration failed; the server was not started.' >&2
				    exit 1
				  fi
				fi
				unset IDM_ADMIN_PASSWORD
				exec opencloud server

				"""#]
			environmentFromRoute: {
				OC_URL: "https-root-url"
			}
			environment: {
				IDM_CREATE_DEMO_USERS: "false"
				OC_BASE_DATA_PATH: "/var/lib/opencloud"
				OC_CONFIG_DIR: "/etc/opencloud"
				OC_INSECURE: "false"
				PROXY_ENABLE_BASIC_AUTH: "false"
				PROXY_TLS: "false"
			}
			settingVariants: [
				{settingRef: "language", valueEnvironment: "OC_DEFAULT_LANGUAGE"},
				{settingRef: "archive-size", valueEnvironment: "FRONTEND_ARCHIVER_MAX_SIZE", factor: 1073741824},
				{settingRef: "share-link-min-length", valueEnvironment: "OC_PASSWORD_POLICY_MIN_CHARACTERS"},
				{settingRef: "space-quota", valueEnvironment: "OC_SPACES_MAX_QUOTA", factor: 1073741824},
				{settingRef: "unfinished-upload-hours", valueEnvironment: "STORAGE_USERS_UPLOAD_EXPIRATION", factor: 3600},
				{settingRef: "log-level", value: "error", environment: {OC_LOG_LEVEL: "error"}},
				{settingRef: "log-level", value: "warning", environment: {OC_LOG_LEVEL: "warn"}},
				{settingRef: "log-level", value: "info", environment: {OC_LOG_LEVEL: "info"}},
				{settingRef: "log-level", value: "debug", environment: {OC_LOG_LEVEL: "debug"}},
			]
			secretEnvironment: {
				IDM_ADMIN_PASSWORD: "owner-password"
			}
			volumes: [
				{id: "config", target: "/etc/opencloud", class: "persistent", backup: true},
				{id: "data", target: "/var/lib/opencloud", class: "persistent", backup: true},
			]
			networks: ["opencloud-internal"]
			health: {kind: "http", path: "/", port: 9200}
			resources: {memoryLimit: "2g", memoryReservation: "1g", cpus: 1}
			labels: {}
			traits: {}
		},
	]
}
