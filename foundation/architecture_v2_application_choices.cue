// Single-container alternatives share the same private HTTPS, data and
// delivery contracts. An explicit selection replaces only the application
// inside its workload. It never imports or converts the previous volume.
package foundation

import (
	"crypto/sha256"
	"encoding/hex"
	"list"
)

SingleServiceApplications: {
	openhab: {
		ownAccount: "first-opening"
		workload:    "smart-home"
		title:       "openHAB"
		description: "An independent home automation hub for rules and bindings. Bridged networking needs explicit device addresses."
		repository:  "docker.io/openhab/openhab"
		upstream:    "openhab/openhab-distro"
		tag:         "5.3.0"
		digest:      "sha256:143fea51ea25de03e852645c01b67439c2a73e1327ac95404ef4552e78e4a5b5"
		port:        8080
		probe:       "/"
		persist:     [{id: "conf", target: "/openhab/conf"}, {id: "userdata", target: "/openhab/userdata"}, {id: "addons", target: "/openhab/addons"}]
		environment: {OPENHAB_HTTP_PORT: "8080"}
		setupSpec:   {mode: "on-demand", owner: "module", actionRefs: ["openhab-owner-bootstrap"]}
		limits:      {memoryLimit: "2g", memoryReservation: "512m"}
		ramGB:       0.5
		settings: OpenHABAppSettings.fields
		settingVariants: [
			{settingRef: "time-zone", valueEnvironment: "TZ"},
		]
	}
	// SnappyMail is the second webmail client for an existing external
	// mailbox. Its unconfigured wildcard domain points at the container's own
	// localhost, so every login fails until the owner-approved setup stores
	// the owner's IMAP and SMTP servers for the mailbox domain.
	snappymail: {
		ownAccount: "mailbox"
		workload:    "mail"
		title:       "SnappyMail"
		description: "Lightweight webmail client with PGP and a mobile-friendly interface for an existing external IMAP/SMTP mailbox. No mail server is included."
		repository:  "docker.io/djmaze/snappymail"
		upstream:    "the-djmaze/snappymail"
		tag:         "v3.3.3.1"
		digest:      "sha256:fde20b42f6f9fcfdba0b7304abd6d341cb4461943e657e6c5110ca3ef6e3e28f"
		port:        8888
		probe:       "/"
		persist:     [{id: "data", target: "/var/lib/snappymail"}]
		environment: {SECURE_COOKIES: "true", UPLOAD_MAX_SIZE: "25M", MEMORY_LIMIT: "128M"}
		setupSpec:   {mode: "on-demand", owner: "module", actionRefs: ["snappymail-mailbox-login"]}
		settings: SnappyMailAppSettings.fields
		settingVariants: [
			{settingRef: "max-upload-size", environment: {UPLOAD_MAX_SIZE: "{value}M"}},
			{settingRef: "script-memory", environment: {MEMORY_LIMIT: "{value}M"}},
		]
	}
	papra: {
		ownAccount: "first-opening"
		workload:          "documents"
		title:             "Papra"
		description:       "Single-container document archive with local disk storage, SQLite full-text search and built-in OCR. Private use only; no Paperless-ngx data import."
		repository:        "ghcr.io/papra-hq/papra"
		upstream:          "papra-hq/papra"
		tag:               "26.8.0-rootless"
		digest:            "sha256:05f71d94948fb63b3db76154e292cf5a81521ee15f9f0289a39633b6f2f5e678"
		port:              1221
		probe:             "/api/health"
		persist:           [{id: "data", target: "/app/app-data"}]
		slots:             ["session-key"]
		secretEnvironment: {AUTH_SECRET: "session-key"}
		routeEnvironment:  {APP_BASE_URL: "https-base-url"}
		setupSpec:         {mode: "on-demand", owner: "module", actionRefs: ["papra-owner-bootstrap"]}
		limits:            {memoryLimit: "1g", memoryReservation: "256m"}
		ramGB:             0.25
		environment: {
			AUTH_FIRST_USER_AS_ADMIN:            "true"
			AUTH_IS_EMAIL_VERIFICATION_REQUIRED: "false"
			AUTH_SHOW_LEGAL_LINKS:               "false"
			BETTER_AUTH_TELEMETRY:               "0"
			DATABASE_URL:                        "file:./app-data/db/db.sqlite"
			DOCUMENT_SEARCH_DRIVER:              "database-fts5"
			DOCUMENT_STORAGE_FILESYSTEM_ROOT:    "./app-data/documents"
			EMAILS_DRY_RUN:                      "true"
			INGESTION_FOLDER_IS_ENABLED:         "false"
			PAPRA_CONFIG_DIR:                    "./app-data"
		}
		settings: PapraAppSettings.fields
		settingVariants: [
			{settingRef: "disable-registration", value: "true", environment: {AUTH_IS_REGISTRATION_ENABLED: "false"}},
			{settingRef: "disable-registration", value: "false", environment: {AUTH_IS_REGISTRATION_ENABLED: "true"}},
			{settingRef: "max-upload-size", valueEnvironment: "DOCUMENT_STORAGE_MAX_UPLOAD_SIZE", factor: 1048576},
			{settingRef: "trash-days", valueEnvironment: "DOCUMENTS_DELETED_DOCUMENTS_RETENTION_DAYS"},
			{settingRef: "read-text", valueEnvironment: "DOCUMENTS_CONTENT_EXTRACTION_ENABLED"},
			{settingRef: "ocr-languages", value: "eng", environment: {DOCUMENTS_OCR_LANGUAGES: "eng"}},
			{settingRef: "ocr-languages", value: "deu", environment: {DOCUMENTS_OCR_LANGUAGES: "deu"}},
			{settingRef: "ocr-languages", value: "fra", environment: {DOCUMENTS_OCR_LANGUAGES: "fra"}},
			{settingRef: "ocr-languages", value: "spa", environment: {DOCUMENTS_OCR_LANGUAGES: "spa"}},
			{settingRef: "ocr-languages", value: "ita", environment: {DOCUMENTS_OCR_LANGUAGES: "ita"}},
			{settingRef: "ocr-languages", value: "deu+eng", environment: {DOCUMENTS_OCR_LANGUAGES: "deu,eng"}},
			{settingRef: "ocr-languages", value: "fra+eng", environment: {DOCUMENTS_OCR_LANGUAGES: "fra,eng"}},
			{settingRef: "ocr-languages", value: "spa+eng", environment: {DOCUMENTS_OCR_LANGUAGES: "spa,eng"}},
			{settingRef: "ocr-languages", value: "ita+eng", environment: {DOCUMENTS_OCR_LANGUAGES: "ita,eng"}},
			{settingRef: "invitation-days", valueEnvironment: "ORGANIZATION_INVITATION_EXPIRATION_DELAY_DAYS"},
		]
	}
	[slug=string]: {
		workload:    #ContractID
		title:       string
		description: string
		repository:  string
		upstream:    string
		tag:         string
		digest:      string
		port:        int
		probe:       string
		persist:     [{id: #ContractID, target: string}, ...{id: #ContractID, target: string}]
		environment: [string]: string
		secretEnvironment: *{} | {[string]: string}
		routeEnvironment:  *{} | {[string]: "https-root-url" | "https-base-url" | "https-origin" | "route-host"}
		setupSpec: {
			mode:       *"manual" | "automatic" | "on-demand"
			owner:      *"operator" | "module"
			actionRefs: *[] | [...#ContractID]
		}
		sites:     *["home", "cloud"] | [...string]
		// cloudSite admits the application on the Cloud site of a Modern
		// Homelab: any authority site, its one placed site as origin and a
		// public route. Only an explicitly admitted recipe sets it (the Go
		// recipe in private_services.go carries the same switch).
		cloudSite: *false | true
		privilege: *"user" | "admin"
		// settings are the owner's settings and settingVariants their effect on
		// the one container (#AppModuleV3Component.settingVariants).
		settings: *[] | [...#AppModuleV3Setting]
		settingVariants: *[] | [...#AppModuleV3SettingVariant]
		slots:     *[] | [...string]
		// ownAccount is #AppModuleV3.ownAccount.
		ownAccount?: string
		limits:    *{memoryLimit: "512m", memoryReservation: "128m"} | {memoryLimit: string, memoryReservation: string}
		ramGB:     *0.125 | number
		image:     {ref: "\(repository):\(tag)", digest: parentDigest}
		let parentDigest = digest
		providerID:       "stackkits-\(slug)"
		moduleID:         "\(providerID)-runtime"
		artifactID:       "\(slug)-workload-bundle"
		outputPath:       "workloads/\(slug)/bundle.json"
		requiredEvidence: ["\(slug)-selected-paas-runtime-contract"]
		publicInputs: list.Concat([["delivery-route"], [for s in settings if s.planInput != _|_ {s.id}]])
		volumes:          [for v in persist {id: v.id, target: v.target, class: "persistent", backup: true}]
		health:           {kind: "http", path: probe, port: healthPort}
		let healthPort = port
		endpoint: {
			serviceRef:        workload
			targetPort:        port
			upstreamProtocol:  "http"
			ingressAuth:       "forward-auth"
			healthRef:         "\(slug)-http"
			requiredPrivilege: privilege
			allowedExposures:  [if cloudSite {["local", "remote-private", "public"]}, ["local", "remote-private"]][0]
		}
		alternative: #WorkloadAlternativeV2 & {
			id:          slug
			providerRef: providerID
			moduleRef:   moduleID
			route:       {serviceRef: workload, healthRef: endpoint.healthRef}
			runtime: {
				allowedKinds:               ["container"]
				allowedDeliveries:          ["application-adapter"]
				allowedAdapterRefs:         ["standalone-compose"]
				defaultAdapterRef:          "standalone-compose"
				defaultFallbackAdapterRefs: []
				compatibility:              [{adapterRef: "standalone-compose", maturity: "beta", capabilities: {deployment: true, routeTLS: true, statusEvidence: true, backupRestore: true}}]
			}
			setup: setupSpec
			inputs: {
				settings: (#AppModuleV3SettingSet & {fields: ownerSettings}).inputs
				secretInputs: {allowedRefs: slots, requiredRefs: slots}
			}
			infrastructure: {
				dataBinding: {moduleRef: "stackkits-workload-data-binding", bindingRef: workload, classes: ["personal"], locality: "primary-site"}
				storageAllocation: {moduleRef: "stackkits-storage-allocation", allocations: [for v in persist {
					componentRef: slug, volumeRef: v.id, target: v.target, class: "persistent", backup: true, dataClasses: ["personal"], dataBindingRef: workload
				}]}
				backupSource: {moduleRef: "stackkits-backup-source", allocations: [for v in persist {
					componentRef: slug, volumeRef: v.id, dataClasses: ["personal"]
				}]}
				snapshot: moduleRef: "stackkits-snapshot"
				restore: moduleRef:  "stackkits-restore"
				recovery: moduleRef: "stackkits-recovery"
			}
		}
		let ownerSettings = settings
	}
}

_architectureV2SingleServiceProviders: [for slug, app in SingleServiceApplications {
	metadata:           {id: app.providerID, version: "1.0.0"}
	provides:           []
	workloadRefs:       [app.workload]
	requires:           [{id: "runtime-paas"}, {id: "service-catalog"}, {id: "storage-data-policy"}, {id: "backup-core"}]
	supportedSiteKinds: app.sites
	realization:        {kind: "modules", moduleRefs: {required: [], optional: [app.moduleID]}}
	evidence:           app.requiredEvidence
}]

_architectureV2SingleServiceModules: [for slug, app in SingleServiceApplications {
	let stack = _architectureV2WorkloadTerramateStack & {_slug: slug, _placement: {scope: "node-local", cardinality: "one-per-node"}}
	let schema = "stackkit.app-module/v3|\(app.moduleID)|\(app.workload)|\(slug)|\(app.tag)|\(app.digest)\([if app.cloudSite {"|cloud-site"}, ""][0])"
	metadata:           {id: app.moduleID, version: "1.0.0", description: app.description}
	role:               "workload"
	providerRef:        app.providerID
	provides:           []
	supportedSiteKinds: app.sites
	nodeSelection:      {authority: [if app.cloudSite {"any"}, "control-authority-site"][0], requiredRoles: ["worker"]}
	computeProfiles: standard: #ModuleComputeProfileV2 & {
		description: app.description
		maturity:    "experimental"
		executable:  true
		realization: "apply-ready"
		hostFloor:   _architectureV2CoreComputeProfile.hostFloor
		reservation: ramGB: app.ramGB
		components: [slug]
		provenance: {hostFloor: _architectureV2PolicyFloorProvenance, reservation: _architectureV2PolicyReservationProvenance}
	}
	defaultComputeProfile: "standard"
	runtime: {
		kind:              "container"
		delivery:          "application-adapter"
		engine:            "docker"
		image:             app.image
		entryComponentRef: slug
		components: [{
			id:                slug
			role:              "application"
			lifecycle:         "daemon"
			image:             app.image
			dependsOn:         []
			networkRefs:       ["\(slug)-internal"]
			egress:            true
			environment:       app.environment
			secretEnvironment: app.secretEnvironment
			volumes:           app.volumes
			health:            app.health
			resources:         app.limits
			if slug == "pihole" {
				lanListeners: [{port: 53535, protocol: "udp", settingRef: "lan-listener"}, {port: 53535, protocol: "tcp", settingRef: "lan-listener"}]
				secretFiles:  [{slot: "owner-password", target: "/run/secrets/owner-password", pathEnvironment: "STACKKITS_DNS_PASSWORD_FILE", uid: 0, gid: 0}]
				entrypoint:   ["/bin/sh", "-ec", "test -s /run/secrets/owner-password && export WEBPASSWORD_FILE=owner-password && exec /usr/bin/start.sh"]
			}
		}]
	}
	renderUnits: [{
		id:                slug
		kind:              "native-config"
		rendererRef:       "stackkit"
		compatibleTargets: ["compose", "opentofu"]
		templateRef:       "builtin://workloads/\(slug)/bundle/v2.json"
		version:           "2.0.0"
		contractHash:      "sha256:\(hex.Encode(sha256.Sum256(schema)))"
		publicInputRefs:   app.publicInputs
		secretInputRefs:   app.slots
		outputs:           [app.outputPath]
		inputBindings:     [{targetRef: "delivery-route", sourceRef: "network.moduleRoute", valueType: "authority-bound-module-route-v1", cardinality: "single", required: false, defaultValue: null}]
		placement:         {scope: "node-local", cardinality: "one-per-node"}
		serviceEndpoints: [app.endpoint & {
			allowedIngressProtocols: ["https"]
			originSelector:          [if app.cloudSite {"single-site"}, "control-authority-site"][0]
			data:                    {bindingRef: app.workload, requiredClasses: ["personal"], locality: "primary-site"}
		}]
	}, stack.unit]
	renderVariants: [
		for targetName in ["compose", "opentofu", "terramate"] {
			id:              targetName
			target:          targetName
			rendererRef:     "stackkit"
			publicInputRefs: app.publicInputs
			secretInputRefs: app.slots
			planInputRefs:   []
			if targetName != "terramate" {
				contractHash: "sha256:\(hex.Encode(sha256.Sum256(schema+"|"+targetName)))"
				unitRefs:     [slug]
				artifactRefs: [app.artifactID]
			}
			if targetName == "terramate" {
				contractHash: _architectureV2TerramateStackHashes.workload
				unitRefs:     [slug, "terramate-stack"]
				artifactRefs: [app.artifactID, stack.contract.id]
			}
		},
	]
	realizationSupport: {
		contractVersion:        "1.0.0"
		scope:                  "concrete"
		level:                  "apply-ready"
		compatibleRendererRefs: ["stackkit"]
		inputs:                 {contractComplete: true, requiredRefs: app.slots}
		artifacts: {
			requiredRefs:   [app.artifactID, stack.contract.id]
			outputBindings: [{artifactRef: app.artifactID, unitRef: slug, outputRef: app.outputPath}, stack.binding]
			contracts:      [{id: app.artifactID, kind: "native-config", format: "json", mode: "0640", required: true, compatibleTargets: ["compose", "opentofu"], unitRef: slug, outputRef: app.outputPath}, stack.contract]
		}
		evidence: requiredRefs: app.requiredEvidence
	}
	health:   [{id: app.endpoint.healthRef, phase: "continuous", kind: "http", path: app.probe, port: app.port, timeoutSeconds: 10, expectedStatuses: [200]}]
	evidence: app.requiredEvidence
}]
