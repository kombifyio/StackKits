// Optional platform workloads use the shared private service contract.
package foundation

SingleServiceApplications: {
	dokuwiki: {
		workload:    "wiki"
		title:       "DokuWiki"
		description: "File-based wiki with revision history and search. No kombify Wiki replication or native MCP."
		repository:  "docker.io/dokuwiki/dokuwiki"
		upstream:    "dokuwiki/dokuwiki"
		tag:         "2026-07-14d"
		digest:      "sha256:d040067307f5f672c8f1ae0bc141775ee7538210d1c05bfe3b14ec6e696b9168"
		port:        8080
		probe:       "/health.php"
		persist:     [{id: "storage", target: "/storage"}]
		environment: {}
		setupSpec:   {mode: "on-demand", owner: "module", actionRefs: ["dokuwiki-owner-bootstrap"]}
		cloudSite:   true
	}
	pihole: {
		workload:    "network"
		title:       "Pi-hole"
		description: "Opt-in filtered DNS on port 53535 for a trusted home LAN. No router, DHCP, NTP or host DNS changes."
		repository:  "docker.io/pihole/pihole"
		upstream:    "pi-hole/docker-pi-hole"
		tag:         "2026.11.0"
		digest:      "sha256:66c798d79a95c2691f280329c3611dba1746117c61c9f331907ca35a06a52778"
		port:        8080
		probe:       "/admin/login"
		persist:     [{id: "config", target: "/etc/pihole"}]
		sites:       ["home"]
		privilege:   "admin"
		settings:    ["lan-listener"]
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
	}
}
