package immich

import "github.com/kombifyio/stackkits/foundation"

// AppModuleV3Lite is the #AppModuleV3 declaration of Immich Lite (ADR-0055):
// Immich without its machine-learning service, for hosts of the low compute
// tier. It shares this package's module contract.
AppModuleV3Lite: foundation.#AppModuleV3 & {
	let _images = foundation.AppModuleV3CatalogImages["stackkits-immich-lite-runtime"]
	apiVersion:     "stackkit.app-module/v3"
	moduleRef:      "stackkits-immich-lite-runtime"
	workloadRef:    "photos"
	alternativeRef: "immich"
	release:        foundation.ArchitectureV2ModuleImages[moduleRef][entryComponent].release
	entryComponent: "immich-server"
	delivery: {contract: "opentofu-stage1", resourcePrefix: "workload"}
	lifecycle: {
		minFunctionalLevel:  "clean"
		requiredSafetyInit:  ["immich-postgres-init"]
		optionalAppsetupRef: "setup/immich-owner-bootstrap"
		setupMode:           "on-demand"
		setupActionRefs: ["immich-owner-bootstrap"]
		tailoring: _tailoring
	}
	settings: foundation.ImmichLiteAppSettings.fields
	capabilities: {
		required: ["service-catalog", "storage-data-policy", "backup-core"]
		provided: []
	}
	catalog: foundation.AppModuleV3CatalogTemplates[moduleRef]["immich-server"] & {
		displayName:           "Immich Lite"
		bundleKind:            "ImmichWorkloadBundle"
		artifactRef:           "immich-lite-workload-bundle"
		admitsEarlierContract: true
		healthPin:             {port: 2283, path: "/api/server/ping", blocking: false}
		maxBundleBytes:        524288
		routeProtocols:        ["http", "https"]
		dataBinding:           "workload"
		dataClasses:           ["personal"]
		allowAnyResources:     true
		schemaBoundary:        "machine-learning:omitted-and-disabled"
	}
	route: {
		serviceRef:        "photos"
		targetPort:        2283
		upstreamProtocol:  "http"
		ingressAuth:       "forward-auth"
		healthRef:         "immich-http"
		requiredPrivilege: "user"
		allowedExposures: ["local", "remote-private", "public"]
	}
	secrets: {
		"database-password": purpose: "Immich PostgreSQL password shared by the server, the database and its init job"
	}
	backup: {
		hookRef:  "hook/quiesce-stop"
		probeRef: "probe/http-status"
	}
	networks: "immich-internal": {}
	components: [
		{
			id:        "immich-postgres"
			role:      "database"
			lifecycle: "daemon"
			image:     _images["immich-postgres"]
			// The database entrypoint reads credentials with file_env.
			nativeSecretReader: "file-suffix"
			environment: {
				POSTGRES_DB:          "immich"
				POSTGRES_INITDB_ARGS: "--data-checksums"
				POSTGRES_USER:        "immich"
			}
			secretEnvironment: {
				POSTGRES_PASSWORD: "database-password"
			}
			volumes: [
				{id: "database", target: "/var/lib/postgresql/data", class: "persistent", backup: true},
			]
			networks: ["immich-internal"]
			health: {kind: "command", command: ["pg_isready", "-U", "immich", "-d", "postgres"], startInterval: "5s"}
			resources: {memoryLimit: "2g", memoryReservation: "256m"}
			labels: {}
			traits: {}
		},
		{
			id:        "immich-postgres-init"
			role:      "database-init"
			lifecycle: "one-shot"
			image:     _images["immich-postgres-init"]
			command: ["sh", "-c", "until pg_isready -h immich-postgres -U immich -d postgres; do sleep 1; done; psql -h immich-postgres -U immich -d postgres -tAc \"SELECT 1 FROM pg_database WHERE datname = 'immich'\" | grep -q 1 || createdb -h immich-postgres -U immich immich"]
			dependsOn: ["immich-postgres"]
			environment: {
				PGUSER: "immich"
			}
			secretEnvironment: {
				PGPASSWORD: "database-password"
			}
			networks: ["immich-internal"]
			health: {kind: "completion"}
			resources: {memoryLimit: "256m"}
			labels: {}
			traits: {}
		},
		{
			id:        "immich-server"
			role:      "application"
			lifecycle: "daemon"
			image:     _images["immich-server"]
			// The pinned Immich start script exports the file-backed database credential.
			nativeSecretReader: "file-suffix"
			dependsOn: ["immich-postgres-init", "immich-valkey"]
			environment: {
				DB_DATABASE_NAME:                "immich"
				DB_HOSTNAME:                     "immich-postgres"
				DB_PORT:                         "5432"
				DB_USERNAME:                     "immich"
				IMMICH_MACHINE_LEARNING_ENABLED: "false"
				REDIS_HOSTNAME:                  "immich-valkey"
				REDIS_PORT:                      "6379"
			}
			settingVariants: [
				// Immich takes these from its settings file alone while it has one.
				{settingRef: "stack-identity", template: foundation.AppIdentityLooks.immich, signInConfiguration: path: ["theme", "customCss"]},
				{settingRef: "stack-identity", template: foundation.AppIdentityLooks.homeName, signInConfiguration: path: ["server", "loginPageMessage"]},
				{settingRef: "process-damaged-images", valueEnvironment: "IMMICH_PROCESS_INVALID_IMAGES"},
				{settingRef: "time-zone", valueEnvironment: "TZ"},
				{settingRef: "log-level", value: "error", environment: {IMMICH_LOG_LEVEL: "error"}},
				{settingRef: "log-level", value: "warning", environment: {IMMICH_LOG_LEVEL: "warn"}},
				{settingRef: "log-level", value: "info", environment: {IMMICH_LOG_LEVEL: "log"}},
				{settingRef: "log-level", value: "debug", environment: {IMMICH_LOG_LEVEL: "debug"}},
			]
			secretEnvironment: {
				DB_PASSWORD: "database-password"
			}
			volumes: [
				{id: "library", target: "/data", class: "persistent", backup: true},
			]
			networks: ["immich-internal"]
			health: {kind: "http", path: "/api/server/ping", port: 2283}
			resources: {memoryLimit: "3g", memoryReservation: "512m"}
			labels: {}
			traits: {
				homeIdentityAccess: {caBundleTarget: "/etc/stackkit/ca-bundle.pem", caBundleEnvironment: ["NODE_EXTRA_CA_CERTS"]}
				pocketIDClient: {
					callbackURLs: ["{{origin}}/auth/login", "{{origin}}/user-settings", "app.immich:///oauth-callback", "https://kombify.io/app/immich-oauth"]
					environment: IMMICH_CONFIG_FILE: "/etc/stackkit/immich.json"
					configuration: {
						target: "/etc/stackkit/immich.json"
						body:   "{\"newVersionCheck\":{\"enabled\":false},\"oauth\":{\"autoLaunch\":true,\"autoRegister\":true,\"buttonText\":\"Continue with Pocket ID\",\"clientId\":\"{{clientId}}\",\"clientSecret\":\"{{clientSecret}}\",\"enabled\":true,\"issuerUrl\":\"{{issuer}}\",\"mobileOverrideEnabled\":false,\"mobileRedirectUri\":\"\",\"profileSigningAlgorithm\":\"none\",\"roleClaim\":\"immich_role\",\"scope\":\"openid email profile\",\"signingAlgorithm\":\"RS256\",\"tokenEndpointAuthMethod\":\"client_secret_post\"}}"
					}
				}
			}
		},
		{
			id:        "immich-valkey"
			role:      "cache"
			lifecycle: "daemon"
			image:     _images["immich-valkey"]
			command: ["valkey-server"]
			environment: {}
			secretEnvironment: {}
			networks: ["immich-internal"]
			health: {kind: "command", command: ["redis-cli", "ping"]}
			resources: {memoryLimit: "512m", memoryReservation: "64m"}
			labels: {}
			traits: {}
		},
	]
}
