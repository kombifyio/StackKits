// Package nextcloud -- Nextcloud files module alternative.
package nextcloud

import (
	"regexp"

	"github.com/kombifyio/stackkits/foundation"
)

_runtimeImages: foundation.ArchitectureV2ModuleImages["stackkits-nextcloud-runtime"]

Contract: foundation.#ModuleContract & {
	placementSupport: {
		managed_app_fit:  false
		rejection_reason: "Nextcloud requires a dedicated server for its stateful service stack."
	}
	metadata: {
		name:        "nextcloud"
		displayName: "Nextcloud"
		version:     "1.0.0"
		layer:       "L3-application"
		description: "Document management and collaboration with PostgreSQL 18 and Valkey 9"
		// Opt-in: curated Files alternative for standard/high tiers; Cloudreve
		// is the release default for the files route.
		maturity:      "opt-in"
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
				provides:   ["reverse-proxy"]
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
			"collaboration":    true
		}
		endpoints: {
			ui: {
				url:         "https://files.{{.domain}}"
				description: "Nextcloud web UI"
			}
		}
	}

	contexts: {
		local: {}
		cloud: {}
	}

	presentation: {
		guideUrl: "https://docs.kombify.io/guides/stackkits/use-cases/documents-and-files"
		clients: [{
			platform: "android"
			kind:     "store"
			url:      "https://play.google.com/store/apps/details?id=com.nextcloud.client"
		}, {
			platform: "android"
			kind:     "store"
			url:      "https://f-droid.org/packages/com.nextcloud.client/"
		}, {
			platform: "ios"
			kind:     "store"
			url:      "https://apps.apple.com/app/id1125420102"
		}, {
			platform: "windows"
			kind:     "download"
			url:      "https://nextcloud.com/install/#install-clients"
		}, {
			platform: "macos"
			kind:     "download"
			url:      "https://nextcloud.com/install/#install-clients"
		}, {
			platform: "linux"
			kind:     "download"
			url:      "https://nextcloud.com/install/#install-clients"
		}]
		vendor: {
			name:    "Nextcloud"
			website: "https://nextcloud.com"
			docs:    "https://docs.nextcloud.com"
			license: "AGPL-3.0"
		}
	}

	services: {
		nextcloud: foundation.#ServiceDefinition & {
			name:        "nextcloud"
			displayName: "Files"
			description: "Document management and file sharing backed by Nextcloud"
			type:        "storage"
			image:       _runtimeImages["nextcloud"].image
			tag:         _runtimeImages["nextcloud"].tag
			required:    false
			status:      "implemented"
			needs:       ["nextcloud-postgres", "nextcloud-valkey"]

			placement: {
				nodeType: "all"
				strategy: "single"
			}

			network: {
				traefik: {
					enabled: true
					rule:    "Host(`files.{{.domain}}`)"
					port:    80
				}
				networks: ["nextcloud-internal"]
			}

			accessPolicy: {
				outerAuth:      "self"
				appAuth:        "oidc-sso"
				ownerBootstrap: "Nextcloud image auto-configures the first admin from StackKit admin credentials; the oidc_login app registers Pocket ID (https://id.{{.domain}}) as the OIDC provider."
			}

			upstream: {
				// Upgrades follow the pinned Apache image's major and variant.
				let line = regexp.FindSubmatch("^([0-9]+)[.][0-9]+[.][0-9]+(-apache)$", _runtimeImages["nextcloud"].release)
				github: repo:    "nextcloud/server"
				registry: image: "docker.io/library/nextcloud"
				track:   "minor"
				pinLine: line[1] + line[2]
			}

			volumes: [
				{
					source:      "nextcloud-html"
					target:      "/var/www/html"
					type:        "volume"
					backup:      true
					description: "Nextcloud app, config, and user data"
				},
			]

			environment: {
				NEXTCLOUD_ADMIN_USER: "owner"
				OVERWRITEPROTOCOL:    "https"
				POSTGRES_DB:          "nextcloud"
				POSTGRES_HOST:        "nextcloud-postgres"
				POSTGRES_USER:        "nextcloud"
				REDIS_HOST:           "nextcloud-valkey"
				TRUSTED_PROXIES:      "10.0.0.0/8 172.16.0.0/12 192.168.0.0/16"
			}

			healthCheck: {
				enabled: true
				http: {
					path:   "/status.php"
					port:   80
					scheme: "http"
				}
				interval: "30s"
				timeout:  "10s"
				retries:  5
			}

			config: {
				serviceGroup: "files"
				routeRole:    "files"
				replacementContract: {
					stableRouteKey:        "files"
					stableLocalSlug:       "files"
					requiredCapabilities:  ["files", "document-storage"]
					bootstrapRequirements: ["create-first-admin", "trusted-domain-config"]
					note:                  "Nextcloud is an alternative implementation for the same files route."
				}
			}

			resources: {
				memory:    "512m"
				memoryMax: "3g"
			}

			security: {
				noNewPrivileges: true
				capDrop:         ["ALL"]
			}

			labels: {
				"traefik.enable":                                           "true"
				"traefik.http.routers.nextcloud.rule":                      "Host(`files.{{.domain}}`)"
				"traefik.http.routers.nextcloud.entrypoints":               "web"
				"traefik.http.services.nextcloud.loadbalancer.server.port": "80"
				"stackkit.layer":                                           "3-application"
				"stackkit.managed-by":                                      "selected-paas"
			}

			subdomain: {key: "files", nested: "files", flat: "files"}

			dashboard: {icon: "&#128193;", order: 60, section: "Applications", badge: "L3 \u00b7 Files", enableVar: "enable_files"}
			output:    {url: "https://files.{{.domain}}", description: "Nextcloud file management"}
		}
		"nextcloud-postgres": foundation.#ServiceDefinition & {
			name:     "nextcloud-postgres"
			type:     "database"
			image:    _runtimeImages["nextcloud-postgres"].image
			tag:      _runtimeImages["nextcloud-postgres"].tag
			required: false
			status:   "implemented"

			network: networks: ["nextcloud-internal"]

			upstream: {
				github: repo:    "postgres/postgres"
				registry: image: "docker.io/library/postgres"
				track: "minor"
			}

			volumes: [
				{
					source:      "nextcloud-postgres-database"
					target:      "/var/lib/postgresql"
					type:        "volume"
					backup:      true
					description: "Nextcloud PostgreSQL 18 data"
				},
			]

			environment: {
				POSTGRES_DB:   "nextcloud"
				POSTGRES_USER: "nextcloud"
			}

			healthCheck: {
				enabled:  true
				command:  "pg_isready -h 127.0.0.1 -U nextcloud -d nextcloud"
				interval: "30s"
				timeout:  "10s"
				retries:  3
			}

			resources: {
				memory:    "256m"
				memoryMax: "1g"
			}

			security: {
				noNewPrivileges: true
				capDrop:         ["ALL"]
			}

			output: description: "Nextcloud database (internal)"
		}
		"nextcloud-valkey": foundation.#ServiceDefinition & {
			name:     "nextcloud-valkey"
			type:     "cache"
			image:    _runtimeImages["nextcloud-valkey"].image
			tag:      _runtimeImages["nextcloud-valkey"].tag
			required: false
			status:   "implemented"

			network: networks: ["nextcloud-internal"]

			upstream: {
				github: repo:    "valkey-io/valkey"
				registry: image: "docker.io/valkey/valkey"
				track: "minor"
			}

			volumes: [
				{
					source:      "nextcloud-valkey-cache"
					target:      "/data"
					type:        "volume"
					backup:      false
					description: "Nextcloud Valkey cache data"
				},
			]

			healthCheck: {
				enabled:  true
				command:  "valkey-cli ping"
				interval: "30s"
				timeout:  "10s"
				retries:  3
			}

			resources: {
				memory:    "64m"
				memoryMax: "256m"
			}

			security: {
				noNewPrivileges: true
				capDrop:         ["ALL"]
			}

			output: description: "Nextcloud cache (internal)"
		}
	}
}

// AppModuleV3 is the #AppModuleV3 declaration of nextcloud (ADR-0055 Phase 2A).
AppModuleV3: foundation.#AppModuleV3 & {
	let _images = foundation.AppModuleV3CatalogImages["stackkits-nextcloud-runtime"]
	let _companions = foundation.AppModuleV3CatalogCompanions["stackkits-nextcloud-runtime"]
	apiVersion:     "stackkit.app-module/v3"
	moduleRef:      "stackkits-nextcloud-runtime"
	workloadRef:    "files"
	alternativeRef: "nextcloud"
	release:        foundation.ArchitectureV2ModuleImages[moduleRef][entryComponent].release
	entryComponent: "nextcloud"
	catalog: foundation.AppModuleV3CatalogTemplates[moduleRef][entryComponent] & {
		displayName:       "Nextcloud"
		schemaFormat:      "workload-bundle/v2"
		schemaBoundary:    "companions:workload-companion-list-v1|overwrite-cli-url:route-origin|provider-lifecycle:not-owned|components:nextcloud,postgres,valkey|health:http-status-80|secret-material:not-included|upstream-cron:5m|identity:pocketid-oidc-native|ingress-auth:native|oidc-login:3.4.0+pkce-s256|php:home-ca-curl|startup:healthy-postgres-tcp-valkey"
		dataBinding:       "workload"
		dataClasses:       ["personal"]
		routeProtocols:    ["https"]
		routeRequired:     true
		routeNativeOnly:   true
		routeAuthRequired: true
		allowAnyResources: true
	}
	delivery:       {contract: "opentofu-stage1", resourcePrefix: "workload"}
	settings: foundation.NextcloudAppSettings.fields
	capabilities: {required: ["runtime-paas", "service-catalog", "storage-data-policy", "backup-core"], provided: []}
	lifecycle: {
		setupMode: "on-demand"
		setupActionRefs: ["nextcloud-owner-login"]
	}
	route: {
		serviceRef:        "files"
		targetPort:        80
		upstreamProtocol:  "http"
		ingressAuth:       "native"
		healthRef:         "nextcloud-http"
		requiredPrivilege: "user"
		allowedExposures: ["local", "remote-private", "public"]
	}
	secrets: {
		"database-password": purpose: "Custody secret slot database-password for nextcloud"
		"owner-password": {purpose: "Custody secret slot owner-password for nextcloud", person: {use: "sign-in", account: "owner"}}
	}
	backup: {
		hookRef:  "hook/quiesce-stop"
		probeRef: "probe/http-status"
	}
	networks: {
		"nextcloud-internal": {}
	}
	components: [
		{
			id:                  "nextcloud"
			role:                "application"
			lifecycle:           "daemon"
			image:               _images["nextcloud"]
			// The Nextcloud entrypoint uses file_env for its credentials.
			nativeSecretReader: "file-suffix"
			// app-address.php lets the answers to Nextcloud's own apps carry the
			// personal server address they came in with (docs/IDENTITY-STACKKITS.md,
			// "Phone and desktop apps"); links to share stay without it.
			entrypoint:          ["/bin/sh", "-ec", "echo '<?php $a=$_SERVER[\"HTTP_X_FORWARDED_PREFIX\"]??\"\"; $u=strtok($_SERVER[\"REQUEST_URI\"]??\"\",\"?\"); if(preg_match(\"~^/stackkit-app/[A-Za-z0-9_-]+$~D\",$a)&&!str_contains($u,\"/files_sharing/\")){putenv(\"NC_overwritewebroot=$a\"); if(str_ends_with($u,\"/login/v2/poll\")){unset($_SERVER[\"HTTP_ACCEPT_ENCODING\"]); ob_start(function($o)use($a){$d=json_decode($o); if(!isset($d->server))return $o; header_remove(\"Content-Length\"); $d->server.=$a; return json_encode($d);});}}' > /usr/local/etc/php/app-address.php; echo auto_prepend_file=/usr/local/etc/php/app-address.php > /usr/local/etc/php/conf.d/zz-stackkit.ini; if test -s /etc/stackkit/ca-bundle.pem; then echo curl.cainfo=/etc/stackkit/ca-bundle.pem >> /usr/local/etc/php/conf.d/zz-stackkit.ini || exit 1; fi; if test -s /etc/stackkit/identity/nextcloud.sh; then install -m 0755 /etc/stackkit/identity/nextcloud.sh /docker-entrypoint-hooks.d/before-starting/stackkit-look.sh; fi; busybox crond -L /dev/stdout && exec /entrypoint.sh apache2-foreground"]
			dependsOn:           ["nextcloud-postgres", "nextcloud-valkey"]
			// Nextcloud installs its schema on first boot, so it waits for the final
			// PostgreSQL TCP listener and the Valkey ping.
			dependsOnConditions: {"nextcloud-postgres": "service_healthy", "nextcloud-valkey": "service_healthy"}
			environmentFromRoute: {
				NEXTCLOUD_TRUSTED_DOMAINS: "https-trusted-authorities"
				OVERWRITEHOST: "https-authority"
			}
			environment: {
				NEXTCLOUD_ADMIN_USER: "owner"
				OVERWRITEPROTOCOL:    "https"
				POSTGRES_DB:          "nextcloud"
				POSTGRES_HOST:        "nextcloud-postgres"
				POSTGRES_USER:        "nextcloud"
				REDIS_HOST:           "nextcloud-valkey"
				TRUSTED_PROXIES:      "10.0.0.0/8 172.16.0.0/12 192.168.0.0/16"
			}
			settingVariants: [
				{settingRef: "stack-identity", template: foundation.AppIdentityLooks.nextcloud, file: "/etc/stackkit/identity/nextcloud.sh"},
				{settingRef: "stack-identity", template: foundation.AppIdentityLooks.nameFile, file: "/etc/stackkit/identity/home-name"},
				{settingRef: "language", valueEnvironment: "NC_default_language"},
				{settingRef: "phone-region", valueEnvironment: "NC_default_phone_region"},
				{settingRef: "time-zone", valueEnvironment: "NC_default_timezone"},
				{settingRef: "trash-days", environment: {NC_trashbin_retention_obligation: "auto, {value}"}},
				{settingRef: "max-upload-size", environment: {PHP_UPLOAD_LIMIT: "{value}M"}},
				{settingRef: "max-upload-size", valueEnvironment: "APACHE_BODY_LIMIT", factor: 1048576},
				{settingRef: "session-days", valueEnvironment: "NC_remember_login_cookie_lifetime", factor: 86400},
				{settingRef: "script-memory", environment: {PHP_MEMORY_LIMIT: "{value}M"}},
				{settingRef: "log-level", value: "error", environment: {NC_loglevel: "3"}},
				{settingRef: "log-level", value: "warning", environment: {NC_loglevel: "2"}},
				{settingRef: "log-level", value: "info", environment: {NC_loglevel: "1"}},
				{settingRef: "log-level", value: "debug", environment: {NC_loglevel: "0"}},
			]
			secretEnvironment: {
				NEXTCLOUD_ADMIN_PASSWORD: "owner-password"
				POSTGRES_PASSWORD:        "database-password"
			}
			volumes: [
				{id: "html", target: "/var/www/html", class: "persistent", backup: true},
			]
			companions: [for wiring in _companions["nextcloud"] {wiring & {trustedAuthorities: ["nextcloud"]}}]
			networks:  ["nextcloud-internal"]
			health:    {kind: "http", path: "/status.php", port: 80}
			resources: {memoryLimit: "3g", memoryReservation: "512m"}
			labels:    {}
			traits: {
				homeIdentityAccess: {caBundleTarget: "/etc/stackkit/ca-bundle.pem", caBundleEnvironment: ["SSL_CERT_FILE", "CURL_CA_BUNDLE"]}
				pocketIDClient: {
					callbackURLs: ["{{origin}}/apps/oidc_login/oidc", "{{origin}}/index.php/apps/oidc_login/oidc"]
					environment: {
						OVERWRITECLIURL: "{{origin}}"
					}
				}
			}
		},
		{
			id:        "nextcloud-postgres"
			role:      "database"
			lifecycle: "daemon"
			image:     _images["nextcloud-postgres"]
			// The database entrypoint reads credentials with file_env.
			nativeSecretReader: "file-suffix"
			environment: {
				POSTGRES_DB:   "nextcloud"
				POSTGRES_USER: "nextcloud"
			}
			secretEnvironment: {
				POSTGRES_PASSWORD: "database-password"
			}
			volumes: [
				{id: "database", target: "/var/lib/postgresql", class: "persistent", backup: true},
			]
			networks:  ["nextcloud-internal"]
			health:    {kind: "command", command: ["pg_isready", "-h", "127.0.0.1", "-U", "nextcloud", "-d", "nextcloud"]}
			resources: {memoryLimit: "1g", memoryReservation: "256m"}
			labels:    {}
			traits:    {}
		},
		{
			id:                "nextcloud-valkey"
			role:              "cache"
			lifecycle:         "daemon"
			image:             _images["nextcloud-valkey"]
			command:           ["valkey-server"]
			environment:       {}
			secretEnvironment: {}
			volumes: [
				{id: "cache", target: "/data", class: "cache"},
			]
			networks:  ["nextcloud-internal"]
			health:    {kind: "command", command: ["valkey-cli", "ping"]}
			resources: {memoryLimit: "256m", memoryReservation: "64m"}
			labels:    {}
			traits:    {}
		},
	]
}
