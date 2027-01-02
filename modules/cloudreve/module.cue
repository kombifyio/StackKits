// Package cloudreve -- Cloudreve files module.
//
// Transitional module contract for the BaseKit files use case.
package cloudreve

import "github.com/kombifyio/stackkits/foundation"

_runtimeImages: foundation.ArchitectureV2ModuleImages["stackkits-cloudreve-runtime"]

Contract: foundation.#ModuleContract & {
	placementSupport: {
		managed_app_fit:        false
		rejection_reason:       "Cloudreve requires 768 MB RAM (768m) and a local volume until kombify-StackKits-fusz delivers an R2 object-storage profile capped at 512 MB or less."
		admission_prerequisite: "kombify-StackKits-fusz"
	}
	metadata: {
		name:        "cloudreve"
		displayName: "Cloudreve"
		version:     "1.0.0"
		layer:       "L3-application"
		description: "Lightweight document management and file sharing"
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
			persistentStorage: true
			network:           "shared"
			minMemory:         "256m"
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
				description: "Cloudreve web UI"
			}
		}
	}

	settings: {
		flexible: {
			registrationOpen: *false | bool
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
			platform: "windows"
			kind:     "store"
			url:      "https://apps.microsoft.com/store/detail/9p3gh5rnnzfd"
		}]
		vendor: {
			name:    "Cloudreve"
			website: "https://cloudreve.org"
			docs:    "https://docs.cloudreve.org"
			license: "GPL-3.0"
			support: [{
				kind: "purchase"
				url:  "https://cloudreve.org/pricing"
			}]
		}
	}

	services: cloudreve: foundation.#ServiceDefinition & {
		name:        "cloudreve"
		displayName: "Files"
		description: "Document management and file sharing backed by Cloudreve"
		type:        "storage"
		image:       _runtimeImages["cloudreve"].image
		tag:         _runtimeImages["cloudreve"].tag
		upstream: {
			github: {repo: "cloudreve/Cloudreve"}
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
				port:    5212
			}
			networks: ["base_net"]
		}

		accessPolicy: {
			outerAuth:      "tinyauth-pocketid"
			appAuth:        "self-auth"
			ownerBootstrap: "init-cloudreve creates the first admin from StackKit admin credentials."
		}

		volumes: [{
			source:      "cloudreve-data"
			target:      "/cloudreve/data"
			type:        "volume"
			backup:      true
			description: "Cloudreve configuration, SQLite database, and local file data"
		}]

		healthCheck: {
			enabled: true
			http: {
				path:   "/"
				port:   5212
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
				bootstrapRequirements: ["create-first-admin", "close-public-registration"]
				note: "Any replacement files module must keep the files route role and document equivalent owner bootstrap steps."
			}
		}

		resources: {
			memory:    "256m"
			memoryMax: "768m"
			cpus:      0.5
		}

		security: {
			noNewPrivileges: true
			capDrop: ["ALL"]
		}

		labels: {
			"traefik.enable":                                           "true"
			"traefik.http.routers.cloudreve.rule":                      "Host(`files.{{.domain}}`)"
			"traefik.http.routers.cloudreve.entrypoints":               "web"
			"traefik.http.services.cloudreve.loadbalancer.server.port": "5212"
			"stackkit.layer":                                           "3-application"
			"stackkit.managed-by":                                      "selected-paas"
		}

		subdomain: {key: "files", nested: "files", flat: "files"}
		dashboard: {icon: "&#128193;", order: 60, section: "Applications", badge: "L3 \u00b7 Files", enableVar: "enable_files"}

		output: {
			url:         "https://files.{{.domain}}"
			description: "Cloudreve file sharing"
		}
	}

	provisioners: "init-cloudreve": foundation.#ProvisionerService & {
		image:     "python:3.11-alpine"
		dependsOn: "cloudreve"
		networks: ["base_net"]
		environment: {
			CLOUDREVE_URL:  "http://cloudreve:5212"
			CLOUDREVE_USER: "{{.adminEmail}}"
			CLOUDREVE_PASS: "{{.adminPassword}}"
		}
		command: """
			python3 - <<'PYEOF'
			import json, os, time, urllib.error, urllib.request

			base = os.environ["CLOUDREVE_URL"].rstrip("/")
			user = os.environ["CLOUDREVE_USER"]
			password = os.environ["CLOUDREVE_PASS"]

			def request(path, method="GET", payload=None):
			    data = json.dumps(payload).encode("utf-8") if payload is not None else None
			    req = urllib.request.Request(f"{base}/api/v4{path}", data=data, headers={"Content-Type": "application/json"}, method=method)
			    with urllib.request.urlopen(req, timeout=10) as resp:
			        text = resp.read().decode("utf-8")
			        return json.loads(text) if text else {}

			for _ in range(30):
			    try:
			        request("/site/config")
			        break
			    except Exception:
			        time.sleep(2)

			try:
			    request("/user", "POST", {"email": user, "password": password, "language": "en-US"})
			    print("Cloudreve first admin created")
			except urllib.error.HTTPError as exc:
			    body = exc.read().decode("utf-8", "ignore")
			    if "409" in body or "exist" in body.lower():
			        print("Cloudreve admin already exists")
			    else:
			        raise
			except Exception as exc:
			    print(f"Cloudreve admin bootstrap skipped: {exc}")

			PYEOF
			"""
	}
}

// AppModuleV3 is the complete #AppModuleV3 declaration of the Files workload
// (ADR-0055 Stage 1 pilot). internal/engine renders it into the same Compose
// project the standalone Compose owner emits today for
// stackkits-cloudreve-runtime; modules/cloudreve/golden/compose.yaml pins that
// output. The legacy Contract above stays until Phase 2.
AppModuleV3: foundation.#AppModuleV3 & {
	apiVersion:     "stackkit.app-module/v3"
	moduleRef:      "stackkits-cloudreve-runtime"
	workloadRef:    "files"
	alternativeRef: "cloudreve"
	ownAccount:     "prepared"
	release:        foundation.ArchitectureV2ModuleImages[moduleRef][entryComponent].release
	entryComponent: "cloudreve"
	delivery: {contract: "opentofu-stage1", resourcePrefix: "workload"}
	lifecycle: {
		minFunctionalLevel:  "clean"
		optionalAppsetupRef: "setup/cloudreve-owner-bootstrap"
		setupMode:           "on-demand"
		setupActionRefs: ["cloudreve-owner-bootstrap"]
		// The name of the site is the owner setting instance-name.
		tailoring: {
			installation: {path: "/api/v4/site/config/basic", field: "instance_id"}
			answer: {codeField: "code", dataField: "data"}
			signIn: {
				path: "/api/v4/session/token"
				body: {email: "{email}", password: "{password}"}
				tokenField:        "token.access_token"
				refreshTokenField: "token.refresh_token"
				sessionHeaders: Authorization: "Bearer {token}"
				signOutPath:   "/api/v4/session/token"
				signOutMethod: "DELETE"
				signOutBody: refresh_token: "{refreshToken}"
			}
			starter: "cloudreve-files"
			documents: [{
				path:        "/api/v4/admin/settings"
				writeMethod: "PATCH"
				writeBody:   "fields"
				writeField:  "settings"
				readBody: keys: ["defaultTheme", "theme_options", "site_logo", "site_logo_light", "pwa_small_icon", "headless_footer_html"]
				settings: [
					{id: "accent", title: "Main colour", field: "defaultTheme", fact: "identity", defaults: ["#1976d2"], template: foundation.AppIdentityLooks.accent},
					{id: "colours", title: "Colours to choose from", field: "theme_options", fact: "identity", defaults: ["{\"#1976d2\":{\"light\":{\"palette\":{\"primary\":{\"main\":\"#1976d2\",\"light\":\"#42a5f5\",\"dark\":\"#1565c0\"},\"secondary\":{\"main\":\"#9c27b0\",\"light\":\"#ba68c8\",\"dark\":\"#7b1fa2\"}}},\"dark\":{\"palette\":{\"primary\":{\"main\":\"#90caf9\",\"light\":\"#e3f2fd\",\"dark\":\"#42a5f5\"},\"secondary\":{\"main\":\"#ce93d8\",\"light\":\"#f3e5f5\",\"dark\":\"#ab47bc\"}}}},\"#3f51b5\":{\"light\":{\"palette\":{\"primary\":{\"main\":\"#3f51b5\"},\"secondary\":{\"main\":\"#f50057\"}}},\"dark\":{\"palette\":{\"primary\":{\"main\":\"#9fa8da\"},\"secondary\":{\"main\":\"#ff4081\"}}}}}"], template: foundation.AppIdentityLooks.cloudreveTheme},
					{id: "logo", title: "Logo", field: "site_logo", fact: "identity", defaults: ["/static/img/logo.svg"], template: foundation.AppIdentityLooks.logo},
					{id: "logo-on-dark", title: "Logo on a dark ground", field: "site_logo_light", fact: "identity", defaults: ["/static/img/logo_light.svg"], template: foundation.AppIdentityLooks.logo},
					{id: "tab-icon", title: "Icon in the browser tab", field: "pwa_small_icon", fact: "identity", defaults: ["/static/img/favicon.ico"], template: foundation.AppIdentityLooks.logo},
					{id: "sign-in-background", title: "Background of the sign-in page", field: "headless_footer_html", fact: "identity", defaults: [""], template: foundation.AppIdentityLooks.cloudreveSignIn},
				]
			}]
		}
	}
	settings: foundation.CloudreveAppSettings.fields
	capabilities: {
		required: ["runtime-paas", "service-catalog", "storage-data-policy", "backup-core"]
		provided: []
	}
	catalog: {
		displayName:           "Cloudreve"
		bundleKind:            "CloudreveWorkloadBundle"
		admitsEarlierContract: true
		healthPin:             {port: 5212, path: "/", blocking: true}
		routeProtocols:        ["http", "https"]
		routeAuthRequired: true
		dataBinding:           "workload"
		dataClasses:           ["personal"]
		originOptional:        true
		originUnsetAdmitted:   true
		allowAnyResources:     true
	}
	route: {
		serviceRef:        "files"
		targetPort:        5212
		upstreamProtocol:  "http"
		ingressAuth:       "forward-auth"
		healthRef:         "cloudreve-http"
		requiredPrivilege: "user"
		allowedExposures: ["local", "remote-private", "public"]
	}
	secrets: {}
	backup: {
		hookRef:  "hook/quiesce-stop"
		probeRef: "probe/http-status"
	}
	networks: "cloudreve-internal": {}
	components: [{
		id:        "cloudreve"
		role:      "application"
		lifecycle: "daemon"
		image:     foundation.AppModuleV3CatalogImages["stackkits-cloudreve-runtime"]["cloudreve"]
		environment: {}
		settingVariants: [
			{settingRef: "instance-name", valueEnvironment: "CR_SETTING_siteName"},
			{settingRef: "disable-registration", value: "true", environment: {CR_SETTING_register_enabled: "0"}},
			// Off leaves it to Cloudreve's admin page: the variable would win over it.
			{settingRef: "disable-registration", value: "false"},
			{settingRef: "session-days", valueEnvironment: "CR_SETTING_refresh_token_ttl", factor: 86400},
			{settingRef: "login-captcha", value: "true", environment: {CR_SETTING_login_captcha: "1"}},
			{settingRef: "login-captcha", value: "false", environment: {CR_SETTING_login_captcha: "0"}},
			{settingRef: "max-edit-size", valueEnvironment: "CR_SETTING_maxEditSize", factor: 1048576},
			{settingRef: "parallel-transfers", valueEnvironment: "CR_SETTING_max_parallel_transfer"},
		]
		secretEnvironment: {}
		// Cloudreve links shares to its own HTTPS root URL.
		environmentFromRoute: CR_SETTING_siteURL: "https-root-url"
		volumes: [{id: "data", target: "/cloudreve/data", class: "persistent", backup: true}]
		networks: ["cloudreve-internal"]
		health: {kind: "http", path: "/", port: 5212}
		resources: {memoryLimit: "1g", memoryReservation: "128m"}
		labels: {}
	}]
}
