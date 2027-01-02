// The per-tool module and Stage 1 view use the same pins, health endpoint,
// volumes and authentication boundary as the Architecture v2 selection.
package foundation

SingleServiceModules: {
	for slug, app in SingleServiceApplications {
		(slug): {
			contract: #ModuleContract & {
				metadata: {
					name:        slug
					displayName: app.title
					version:     "0.1.0"
					layer:       "L3-application"
					description: app.description
					core:        false
					maturity:    "draft"
				}
				requires: infrastructure: {docker: true, dockerSocket: false, persistentStorage: true, minMemory: app.limits.memoryReservation}
				placementSupport: {local_only: true, standard: true, managed_serverless: false}
				services: (slug): #ServiceDefinition & {
					name:     slug
					type:     "application"
					image:    app.repository
					tag:      "\(app.tag)@\(app.digest)"
					upstream: {github: repo: app.upstream, registry: image: app.repository, track: "minor"}
					required: false
					status:   "implemented"
					network: {
						traefik:  {enabled: true, rule: "Host(`\(app.workload).{{.domain}}`)", port: app.port}
						networks: ["\(slug)-internal"]
					}
					accessPolicy: {
						outerAuth:      "tinyauth-pocketid"
						appAuth:        "self-auth"
						ownerBootstrap: "Complete the upstream setup through the protected route before sharing access."
					}
					volumes:     [for v in app.persist {source: "\(slug)-\(v.id)", target: v.target, type: "volume", backup: true}]
					healthCheck: {enabled: true, http: {path: app.probe, port: app.port, scheme: "http"}, interval: "30s", timeout: "10s", retries: 5}
				}
			}
			deployment: #AppModuleV3 & {
				apiVersion:     "stackkit.app-module/v3"
				moduleRef:      app.moduleID
				workloadRef:    app.workload
				alternativeRef: slug
				if app.ownAccount != _|_ {
					ownAccount: app.ownAccount
				}
				release:        app.tag
				entryComponent: slug
				delivery:       {contract: "opentofu-stage1", resourcePrefix: "workload"}
				lifecycle: {
					minFunctionalLevel: "clean"
					setupMode:          app.setupSpec.mode
					if len(app.setupSpec.actionRefs) > 0 {
						setupActionRefs: app.setupSpec.actionRefs
					}
				}
				settings: app.settings
				capabilities: {
					required: ["runtime-paas", "service-catalog", "storage-data-policy", "backup-core"]
					provided: []
				}
				catalog: {
					displayName:       app.title
					description:       app.description
					bundleKind:        "PrivateServiceWorkloadBundle"
					routeProtocols:    ["https"]
					originSelector:    [if app.cloudSite {"single-site"}, "control-authority-site"][0]
					dataBinding:       "workload"
					dataClasses:       ["personal"]
					routePrivateOnly:  !app.cloudSite
					routeAuthRequired: true
					originOptional:    true
					supportedSiteKinds: app.sites
					if app.cloudSite {
						schemaBoundary: "cloud-site"
					}
				}
				route:          app.endpoint
				secrets: {
					for slot in app.slots {
						if slot == "session-key" {
							(slot): {purpose: "Application session signing secret"}
						}
						if slot != "session-key" {
							(slot): {purpose: "Application administrator access"}
							if slot == "owner-password" {
								(slot): person: use: "sign-in"
							}
						}
					}
				}
				backup: {
					hookRef:  "hook/quiesce-stop"
					probeRef: "probe/http-status"
				}
				networks: {"\(slug)-internal": {}}
				components: [{
					id:                slug
					role:              "application"
					lifecycle:         "daemon"
					image:             app.image
					environment: app.environment
					if len(app.settingVariants) > 0 {
						settingVariants: app.settingVariants
					}
					if len(app.routeEnvironment) > 0 {
						environmentFromRoute: app.routeEnvironment
					}
					secretEnvironment: app.secretEnvironment
					volumes:           app.volumes
					networks:          ["\(slug)-internal"]
					egress:            true
					health:            app.health
					if slug == "dokuwiki" || slug == "pihole" {
						health: startPeriod: "1m"
					}
					resources:         app.limits
					labels:            {}
					traits:            {}
					if slug == "pihole" {
						let dns = [for m in _architectureV2SingleServiceModules if m.metadata.id == app.moduleID {m.runtime.components[0]}][0]
						entrypoint:  dns.entrypoint
						secretFiles: dns.secretFiles
						traits: lanListeners: dns.lanListeners
					}
				}]
			}
		}
	}
}
