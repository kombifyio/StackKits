// Optional platform workloads use the shared private service contract.
package foundation

SingleServiceApplications: {
	dokuwiki: {
		ownAccount: "first-opening"
		workload:    "wiki"
		title:       "DokuWiki"
		description: "File-based wiki with revision history and search. No kombify Wiki replication or native MCP."
		repository:  "docker.io/dokuwiki/dokuwiki"
		upstream:    "dokuwiki/dokuwiki"
		tag:         "2026-07-14d"
		digest:      "sha256:389df2d0a6337411aec7e597906ce087f0a41243251e039b31a63982f1a84d97"
		port:        8080
		probe:       "/health.php"
		persist:     [{id: "storage", target: "/storage"}]
		environment: {}
		setupSpec:   {mode: "on-demand", owner: "module", actionRefs: ["dokuwiki-owner-bootstrap"]}
		cloudSite:   true
		settings: DokuWikiAppSettings.fields
		settingVariants: [
			{settingRef: "time-zone", valueEnvironment: "PHP_TIMEZONE"},
			{settingRef: "max-upload-size", environment: {PHP_UPLOADLIMIT: "{value}M"}},
			{settingRef: "script-memory", environment: {PHP_MEMORYLIMIT: "{value}M"}},
		]
	}
	pihole: {
		workload:    "network"
		title:       "Pi-hole"
		description: "Opt-in filtered DNS on port 53535 for a trusted home LAN. No router, DHCP, NTP or host DNS changes."
		repository:  "docker.io/pihole/pihole"
		upstream:    "pi-hole/docker-pi-hole"
		tag:         "2026.12.0"
		digest:      "sha256:dfc42061ef48df869b8ac128ff7a5d4af021d113419ac1458995f100f870d026"
		port:        8080
		probe:       "/admin/login"
		persist:     [{id: "config", target: "/etc/pihole"}]
		sites:       ["home"]
		privilege:   "admin"
		slots:       ["owner-password"]
		setupSpec:   {mode: "on-demand", owner: "module", actionRefs: ["pihole-filter-lists-check"]}
		environment: {
			FTLCONF_dns_port:           "53535"
			FTLCONF_dns_listeningMode:  "LOCAL"
			FTLCONF_dns_queryLogging:   "false"
			FTLCONF_database_maxDBdays: "0"
			FTLCONF_dhcp_active:        "false"
			FTLCONF_ntp_ipv4_active:    "false"
			FTLCONF_ntp_ipv6_active:    "false"
			FTLCONF_ntp_sync_active:    "false"
			FTLCONF_webserver_port:     "8080"
		}
		settings: PiHoleAppSettings.fields
		settingVariants: [
			{settingRef: "query-log", valueEnvironment: "FTLCONF_dns_queryLogging"},
			{settingRef: "query-history-days", valueEnvironment: "FTLCONF_database_maxDBdays"},
			{settingRef: "default-theme", value: "auto", environment: {FTLCONF_webserver_interface_theme: "default-auto"}},
			{settingRef: "default-theme", value: "light", environment: {FTLCONF_webserver_interface_theme: "default-light"}},
			{settingRef: "default-theme", value: "dark", environment: {FTLCONF_webserver_interface_theme: "default-dark"}},
			{settingRef: "default-theme", value: "high-contrast", environment: {FTLCONF_webserver_interface_theme: "high-contrast"}},
			{settingRef: "session-minutes", valueEnvironment: "FTLCONF_webserver_session_timeout", factor: 60},
		]
	}
}
