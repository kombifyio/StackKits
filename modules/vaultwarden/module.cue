// Package vaultwarden -- Vaultwarden password manager module.
//
// Transitional module contract mirroring the currently deployed Base Kit app.
package vaultwarden

import "github.com/kombifyio/stackkits/foundation"

_runtimeImages: foundation.ArchitectureV2ModuleImages["stackkits-vaultwarden-runtime"]

Contract: foundation.#ModuleContract & {
	placementSupport: {
		managed_app_fit:        true
		max_memory_mb:          256
		requires_docker_socket: false
		storage_class:          "isolated-volume"
	}
	metadata: {
		name:        "vaultwarden"
		displayName: "Vaultwarden"
		version:     "1.0.0"
		layer:       "L3-application"
		description: "Bitwarden-compatible password vault for passwords, TOTP, and secure notes"
		maturity:    "default"
		testScenarios: ["SK-S1", "SK-S2", "SK-S3", "SK-S4"]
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
		}
	}

	provides: {
		capabilities: {
			"password-manager": true
			"vault":            true
		}
		endpoints: {
			ui: {
				url:         "https://vault.{{.domain}}"
				description: "Vaultwarden web UI"
			}
			admin: {
				url:         "https://vault.{{.domain}}/admin"
				description: "Vaultwarden admin UI"
			}
		}
	}

	settings: {
		flexible: {
			signupsAllowed: *false | bool
		}
	}

	contexts: {
		local: {}
		cloud: {}
		pi: {}
	}

	presentation: {
		guideUrl: "https://docs.kombify.io/stackkits/apps/vaultwarden"
		clients: [{
			platform: "android"
			kind:     "store"
			url:      "https://play.google.com/store/apps/details?id=com.x8bit.bitwarden"
		}, {
			platform: "ios"
			kind:     "store"
			url:      "https://apps.apple.com/app/bitwarden-free-password-manager/id1137397744"
		}, {
			platform: "windows"
			kind:     "download"
			url:      "https://bitwarden.com/download/?app=desktop&platform=windows&variant=exe"
		}, {
			platform: "macos"
			kind:     "download"
			url:      "https://bitwarden.com/download/?app=desktop&platform=macos&variant=dmg"
		}, {
			platform: "linux"
			kind:     "download"
			url:      "https://bitwarden.com/download/?app=desktop&platform=linux&variant=appimage"
		}]
		vendor: {
			name:    "Vaultwarden"
			website: "https://github.com/dani-garcia/vaultwarden"
			docs:    "https://github.com/dani-garcia/vaultwarden/wiki"
			license: "AGPL-3.0"
			support: [{
				kind: "sponsor"
				url:  "https://github.com/sponsors/dani-garcia"
			}]
		}
	}

	services: vaultwarden: foundation.#ServiceDefinition & {
		name:  "vaultwarden"
		type:  "application"
		image: _runtimeImages["vaultwarden"].image
		tag:   _runtimeImages["vaultwarden"].tag
		upstream: {
			github: {repo: "dani-garcia/vaultwarden"}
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
				rule:    "Host(`vault.{{.domain}}`)"
				port:    80
			}
			networks: ["base_net"]
		}

		accessPolicy: {
			outerAuth:      "tinyauth-pocketid"
			appAuth:        "self-auth"
			ownerBootstrap: "Native PocketID SSO admits owners/admins; the Owner invitation and verified admin token remain recovery paths. Each user chooses and unlocks a personal master password; StackKit never provisions vault decryption keys."
		}

		volumes: [{
			source:      "vaultwarden-data"
			target:      "/data"
			type:        "volume"
			backup:      true
			description: "Vaultwarden database and attachments"
		}]

		environment: {
			DOMAIN:          "https://vault.{{.domain}}"
			SIGNUPS_ALLOWED: "false"
			// Hardened admin-token contract: the container receives only the
			// base64-encoded Argon2id PHC hash and decodes it into ADMIN_TOKEN
			// at start. No plaintext ADMIN_TOKEN is persisted in environment
			// configuration (see generated runtime entrypoint).
			ADMIN_TOKEN_B64: "{{.vaultwarden_admin_token_phc_b64}}"
		}

		healthCheck: {
			enabled: true
			http: {
				path:   "/alive"
				port:   80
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

		security: {
			noNewPrivileges: true
			capDrop: ["ALL"]
		}

		labels: {
			"traefik.enable":                                             "true"
			"traefik.http.routers.vaultwarden.rule":                      "Host(`vault.{{.domain}}`)"
			"traefik.http.routers.vaultwarden.entrypoints":               "web"
			"traefik.http.services.vaultwarden.loadbalancer.server.port": "80"
			"stackkit.layer":                                             "3-application"
			"stackkit.managed-by":                                        "selected-paas"
		}

		subdomain: {key: "vault", nested: "vault", flat: "vault"}
		dashboard: {icon: "&#128272;", order: 30, section: "Applications", badge: "L3 \u00b7 Vault", enableVar: "enable_vaultwarden"}

		output: {
			url:         "https://vault.{{.domain}}"
			description: "Vaultwarden password manager"
		}
	}
}

// AppModuleV3 is the #AppModuleV3 declaration of vaultwarden (ADR-0055 Phase 2A).
AppModuleV3: foundation.#AppModuleV3 & {
	let _images = foundation.AppModuleV3CatalogImages["stackkits-vaultwarden-runtime"]
	apiVersion:     "stackkit.app-module/v3"
	moduleRef:      "stackkits-vaultwarden-runtime"
	workloadRef:    "vault"
	alternativeRef: "vaultwarden"
	release:        foundation.ArchitectureV2ModuleImages[moduleRef][entryComponent].release
	entryComponent: "vaultwarden"
	delivery: {contract: "opentofu-stage1", resourcePrefix: "workload"}
	lifecycle: {
		minFunctionalLevel: "clean"
		setupMode:          "on-demand"
		setupActionRefs: ["vault-owner-invite"]
	}
	settings: foundation.VaultwardenAppSettings.fields
	capabilities: {
		required: ["runtime-paas", "service-catalog", "storage-data-policy", "backup-core"]
		provided: []
	}
	catalog: {
		displayName:           "Vaultwarden"
		bundleKind:            "VaultwardenWorkloadBundle"
		admitsEarlierContract: true
		healthPin:             {port: 80, path: "/alive", blocking: true}
		routeProtocols:        ["http", "https"]
		dataBinding:           "workload"
		dataClasses:           ["secret"]
		allowAnyResources:     true
	}
	route: {
		serviceRef:        "vault"
		targetPort:        80
		upstreamProtocol:  "http"
		ingressAuth:       "forward-auth"
		healthRef:         "vaultwarden-http"
		requiredPrivilege: "vault"
		allowedExposures: ["local", "remote-private", "public"]
	}
	secrets: {
		"admin-token": {purpose: "Custody secret slot admin-token for vaultwarden", person: {use: "administration"}}
	}
	backup: {
		hookRef:  "hook/quiesce-stop"
		probeRef: "probe/http-status"
	}
	networks: {
		"vaultwarden-internal": {}
	}
	components: [
		{
			id:        "vaultwarden"
			role:      "application"
			lifecycle: "daemon"
			image:     _images["vaultwarden"]
			// Vaultwarden loads dotenv via ENV_FILE. Real environment values would win.
			nativeSecretReader: "env-file"
			environment: {
				SIGNUPS_ALLOWED: "false"
			}
			settingVariants: [
				{settingRef: "open-signups", valueEnvironment: "SIGNUPS_ALLOWED"},
				{settingRef: "member-invitations", valueEnvironment: "INVITATIONS_ALLOWED"},
				{settingRef: "vault-trash-days", valueEnvironment: "TRASH_AUTO_DELETE_DAYS"},
				{settingRef: "send-links", valueEnvironment: "SENDS_ALLOWED"},
				{settingRef: "emergency-access", valueEnvironment: "EMERGENCY_ACCESS_ALLOWED"},
				{settingRef: "log-level", value: "error", environment: {LOG_LEVEL: "error"}},
				{settingRef: "log-level", value: "warning", environment: {LOG_LEVEL: "warn"}},
				{settingRef: "log-level", value: "info", environment: {LOG_LEVEL: "info"}},
				{settingRef: "log-level", value: "debug", environment: {LOG_LEVEL: "debug"}},
			]
			secretEnvironment: {
				ADMIN_TOKEN: "admin-token"
			}
			volumes: [
				{id: "data", target: "/data", class: "persistent", backup: true},
			]
			networks: ["vaultwarden-internal"]
			health: {kind: "http", path: "/alive", port: 80, startPeriod: "1m"}
			resources: {memoryLimit: "512m", memoryReservation: "64m"}
			labels: {}
			traits: {
				homeIdentityAccess: {caBundleTarget: "/etc/stackkit/ca-bundle.pem", caBundleEnvironment: ["SSL_CERT_FILE"]}
				pocketIDClient: {
					callbackURLs: ["{{origin}}/identity/connect/oidc-signin"]
					environment: {
						DOMAIN: "{{origin}}"
						SSO_ALLOW_UNKNOWN_EMAIL_VERIFICATION: "false"
						SSO_AUTHORITY: "{{issuer}}"
						SSO_AUTH_ONLY_NOT_SESSION: "true"
						SSO_CLIENT_ID: "{{clientId}}"
						SSO_CLIENT_SECRET: "{{clientSecret}}"
						SSO_ENABLED: "true"
						SSO_ONLY: "false"
						SSO_PKCE: "true"
						SSO_SCOPES: "email profile"
						SSO_SIGNUPS_MATCH_EMAIL: "true"
					}
				}
			}
		},
	]
}
