// Package foundation -- Layer 1 / Layer 2 user-selectable platform catalog.
//
// D-2026-12-16-02: Infrastructure and platform capabilities (reverse proxy,
// remote access and tunnel/VPN providers, DNS filtering, Personal IT Wiki,
// identity, monitoring and backup) belong to Layer 1 / Layer 2 rather than
// Layer-3 application use cases, while remaining explicitly user-selectable
// across CLI, Homelab wizard and documentation projections.
package foundation

import "list"

#PlatformCapabilityLayer: "foundation" | "platform"

#PlatformCapabilityOption: {
	id:          =~"^[a-z][a-z0-9-]+$"
	name:        string & =~"^.+$"
	note?:       string & =~"^.+$"
	realization: "install" | "recorded"
	pending?:    string & =~"^.+$"
	if pending != _|_ {
		realization: "recorded"
	}

	// Reach and VPN are explicit host operations after apply.
	activation?:  "reach" | "vpn"
	workloadRef?: =~"^[a-z][a-z0-9-]+$"
	addonRef?:    =~"^[a-z][a-z0-9-]+$"
	moduleRef?:   =~"^[a-z][a-z0-9-]+$"
}

#PlatformCapabilityEntry: {
	id:               =~"^[a-z][a-z0-9-]+$"
	displayName:      string & =~"^.+$"
	description:      string & =~"^.+$"
	layer:            #PlatformCapabilityLayer
	required:         bool | *false
	enabledByDefault: bool | *false
	if required {
		enabledByDefault: true
	}
	kits:             [...("basement-kit" | "cloud-kit" | "modern-homelab")] & list.MinItems(1)
	default:          #PlatformCapabilityOption
	alternatives?:    [...#PlatformCapabilityOption] | *[]
	_optionIDsUnique: list.UniqueItems(list.Concat([[default.id], [for alt in alternatives {alt.id}]])) & true
	docs?:            =~"^/[a-z0-9/-]+$"
}

#PlatformCatalog: {
	apiVersion: "stackkits-platform-catalog/v1"
	entries: [ID= =~"^[a-z][a-z0-9-]+$"]: #PlatformCapabilityEntry & {id: ID}
}

PlatformCatalog: #PlatformCatalog & {
	entries: {
		"reverse-proxy": {
			id:               "reverse-proxy"
			displayName:      "Reverse Proxy & Ingress"
			description:      "Owns host ports 80/443, TLS termination and Access Gate forward-auth routing for every installed service."
			layer:            "platform"
			required:         true
			enabledByDefault: true
			kits:             ["basement-kit", "cloud-kit", "modern-homelab"]
			default: {
				id:          "traefik"
				name:        "Traefik"
				note:        "Default Kit reverse proxy with automatic step-ca/ACME TLS and Access Gate integration."
				realization: "install"
				moduleRef:   "traefik"
			}
			alternatives: [
				{
					id:          "caddy"
					name:        "Caddy"
					note:        "Lightweight automatic-TLS reverse proxy alternative."
					realization: "recorded"
					pending:     "waiting for Layer-2 Caddy ingress module and Access Gate forward-auth parity"
				},
				{
					id:          "nginx-proxy-manager"
					name:        "Nginx Proxy Manager"
					note:        "UI-driven reverse proxy alternative."
					realization: "recorded"
					pending:     "waiting for Layer-2 Nginx Proxy Manager ingress module and Access Gate forward-auth parity"
				},
			]
		}
		"remote-access": {
			id:               "remote-access"
			displayName:      "Remote Access, Tunnels & VPN"
			description:      "Default remote-private access across Basement Kit, Cloud Kit and Modern Homelab: publicly trusted TLS certificates, Pocket ID passkey sign-in and enrolled-device verification via kombify.me or an own domain with zero VPN app. Explicit local-only mode (lab.home) and VPN add-ons remain optional special modes; unauthenticated public access is never default."
			layer:            "platform"
			required:         false
			enabledByDefault: true
			kits:             ["basement-kit", "cloud-kit", "modern-homelab"]
			default: {
				activation:  "reach"
				id:          "kombify-me"
				name:        "kombify.me"
				note:        "Default remote-private reachability across all kits with publicly trusted TLS certificates, Pocket ID passkeys and enrolled-device verification — zero VPN app and no home router ports opened. Opt out only for explicit local-only mode."
				realization: "install"
			}
			alternatives: [
				{
					activation:  "reach"
					id:          "cloudflare-tunnel"
					name:        "Cloudflare Tunnel"
					note:        "Outbound-only tunnel using the owner's own Cloudflare account and domain."
					realization: "install"
				},
				{
					id:          "pangolin"
					name:        "Pangolin"
					note:        "Outbound Newt connector to an external Pangolin server via addons/vpn. Kit ingress stays on Traefik."
					realization: "install"
					activation:  "vpn"
					addonRef:    "vpn"
				},
				{
					id:          "wireguard"
					name:        "WireGuard"
					note:        "Direct host WireGuard peer network for enrolled devices via addons/vpn."
					realization: "install"
					activation:  "vpn"
					addonRef:    "vpn"
				},
				{
					id:          "headscale"
					name:        "Headscale"
					note:        "Self-hosted Tailscale-compatible coordination mesh via addons/vpn."
					realization: "install"
					activation:  "vpn"
					addonRef:    "vpn"
				},
				{
					id:          "tailscale"
					name:        "Tailscale"
					note:        "Managed WireGuard mesh integration via addons/vpn."
					realization: "install"
					activation:  "vpn"
					addonRef:    "vpn"
				},
			]
		}
		"dns-filter": {
			id:               "dns-filter"
			displayName:      "DNS Filtering"
			description:      "Filter DNS for selected clients without changing the existing LAN resolver or DHCP."
			layer:            "platform"
			required:         false
			enabledByDefault: false
			kits:             ["basement-kit"]
			default: {
				id:          "adguard-home"
				name:        "AdGuard Home"
				note:        "Set a DNS policy with selected clients, a local resolver and blocked domains before generation. Query logs stay off."
				realization: "install"
				workloadRef: "network"
				moduleRef:   "adguard-home"
			}
			alternatives: [{
				id:          "pihole"
				name:        "Pi-hole"
				note:        "Manage filter lists in the private admin interface. LAN DNS on port 53535 requires explicit opt-in."
				realization: "install"
				workloadRef: "network"
				moduleRef:   "pihole"
			}]
			docs: "/guides/stackkits/use-cases/network"
		}
		"it-wiki": {
			id:               "it-wiki"
			displayName:      "Personal IT Wiki"
			description:      "Keep personal IT documentation on this server with a private reader."
			layer:            "platform"
			required:         false
			enabledByDefault: false
			kits:             ["basement-kit", "modern-homelab"]
			default: {
				id:          "wiki"
				name:        "kombify Wiki"
				note:        "Local SQLite IT Wiki (`kombify.wiki.v1`) with private HTTPS reader and native `/mcp`."
				realization: "install"
				workloadRef: "wiki"
			}
			alternatives: [{
				id:          "dokuwiki"
				name:        "DokuWiki"
				note:        "Edit pages and restore file revisions in a browser. Native kombify Wiki MCP and replication are unavailable."
				realization: "install"
				workloadRef: "wiki"
				moduleRef:   "dokuwiki"
			}]
			docs: "/guides/stackkits/use-cases/wiki"
		}
		identity: {
			id:               "identity"
			displayName:      "Identity & Access Gate"
			description:      "Passkey-first Pocket ID OIDC provider, StackKits Access Gate and TinyAuth LAN forward-auth."
			layer:            "platform"
			required:         true
			enabledByDefault: true
			kits:             ["basement-kit", "cloud-kit", "modern-homelab"]
			default: {
				id:          "pocketid"
				name:        "Pocket ID & Access Gate"
				note:        "Default passkey OIDC provider with device-enrolled Access Gate enforcement."
				realization: "install"
				moduleRef:   "pocketid"
			}
			alternatives: []
		}
		monitoring: {
			id:               "monitoring"
			displayName:      "Health & Resource Monitoring"
			description:      "Continuous service health checks and lightweight host/container metrics."
			layer:            "platform"
			required:         true
			enabledByDefault: true
			kits:             ["basement-kit", "cloud-kit", "modern-homelab"]
			default: {
				id:          "uptime-kuma"
				name:        "Uptime Kuma"
				note:        "Default health monitor wired to every installed workload health probe."
				realization: "install"
				moduleRef:   "uptime-kuma"
			}
			alternatives: [
				{
					id:          "beszel"
					name:        "Beszel"
					note:        "Lightweight host and container resource monitoring alternative."
					realization: "recorded"
					pending:     "waiting for Layer-2 Beszel platform module admission"
				},
			]
		}
		backup: {
			id:               "backup"
			displayName:      "Backup & Recovery Engine"
			description:      "Node-custodied Kopia encrypted snapshots, staged restore and 3-2-1 off-site targets."
			layer:            "foundation"
			required:         true
			enabledByDefault: true
			kits:             ["basement-kit", "cloud-kit", "modern-homelab"]
			default: {
				id:          "kopia"
				name:        "Kopia"
				note:        "Encrypted deduplicated backup engine under StackKits node custody (`addons/backup`)."
				realization: "install"
				addonRef:    "backup"
			}
			alternatives: []
		}
	}
}
