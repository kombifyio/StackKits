// Package foundation - Service Definitions
//
// Layer Architecture:
//   Layer 1 (Foundation): System, security, core identity (LLDAP, Step-CA from base)
//   Layer 2 (Platform): Traefik, PAAS (Coolify default, Komodo alternative, Dokploy draft), Platform Identity (TinyAuth, PocketID), Uptime Kuma, Whoami
//   Layer 3 (Applications): Vaultwarden, Immich, Jellyfin, and other user applications
//
// PaaS Strategy:
//   - Coolify (default): no-domain, local, pi, kombify.me, and own public/custom domain
//   - Komodo: beta-supported alternative, routed through StackKit Traefik
//   - Dokploy: draft adapter, not part of canonical E2E dispatch
//   - Dockge: lightweight compose manager only; not the standard PaaS
//
// Variants:
//   - default: Traefik + Coolify + Uptime Kuma
//   - coolify: Traefik + Coolify + Uptime Kuma
//   - beszel:  Traefik + Coolify + Beszel (server metrics focus)
//   - minimal: Coolify + optional Dockge/Portainer (constrained/experimental)
//   - secure:  Traefik + Dokploy + TinyAuth + Uptime Kuma (with auth)
//
// Monitoring Options:
//   - Uptime Kuma (default): Simple uptime monitoring
//   - Beszel (alternative): Lightweight server metrics
//
// Platform Identity Options (Layer 2):
//   - TinyAuth: Lightweight identity proxy (simple, fast)
//   - PocketID: Full OIDC provider (SSO, more features)
//
// This file defines all available services for the Base Kit.

package foundation

// =============================================================================
// CORE SERVICES (Always Required)
// =============================================================================

// #TraefikService - Reverse Proxy with auto-SSL
#TraefikService: #ServiceDefinition & {
	name:        "traefik"
	displayName: "Traefik"
	category:    "core"
	type:        "reverse-proxy"
	required:    true
	image:       "traefik"
	tag:         "v3.6.13"
	description: "Routes all traffic across services. View active routes, middlewares, and upstreams."

	subdomain: {key: "traefik", nested: "traefik", flat: "traefik"}
	dashboard: {icon: "&#9889;", order: 30, section: "Platform", badge: "L2 \u00b7 Reverse Proxy"}

	network: {
		ports: [
			{host: 80, container: 80, protocol: "tcp", description: "HTTP"},
			{host: 443, container: 443, protocol: "tcp", description: "HTTPS"},
			{host: 8080, container: 8080, protocol: "tcp", description: "Dashboard"},
		]
		mode: "bridge"
	}

	volumes: [
		{
			source:      "/var/run/docker.sock"
			target:      "/var/run/docker.sock"
			type:        "bind"
			readOnly:    true
			backup:      false
			description: "Docker socket for container discovery"
		},
		{
			source:      "traefik-certs"
			target:      "/certs"
			type:        "volume"
			backup:      true
			description: "SSL certificates storage"
		},
		{
			source:      "traefik-config"
			target:      "/etc/traefik"
			type:        "volume"
			backup:      true
			description: "Traefik configuration"
		},
	]

	healthCheck: {
		enabled: true
		http: {
			path:   "/ping"
			port:   8080
			scheme: "http"
		}
		interval:    "10s"
		timeout:     "5s"
		retries:     3
		startPeriod: "10s"
	}

	config: {
		dashboard:         bool | *true
		dashboardInsecure: bool | *false
		acme:              bool | *true
		acmeEmail:         string
		acmeProvider:      "letsencrypt" | "letsencrypt-staging" | *"letsencrypt"
		logLevel:          "DEBUG" | "INFO" | "WARN" | "ERROR" | *"INFO"
	}

	labels: {
		"traefik.enable":                            "true"
		"traefik.http.routers.api.entrypoints":      "websecure"
		"traefik.http.routers.api.rule":             "Host(`traefik.{{.domain}}`)"
		"traefik.http.routers.api.service":          "api@internal"
		"traefik.http.routers.api.tls.certresolver": "letsencrypt"
		// Layer classification
		"stackkit.layer":      "2-platform"
		"stackkit.managed-by": "terraform"
	}

	// Output URL for this service
	output: {
		url:         "https://traefik.{{.domain}}"
		description: "Traefik Dashboard"
		credentials: {
			note: "Protected by middleware or basic auth"
		}
	}

	restartPolicy: "unless-stopped"
}

// =============================================================================
// LAYER 2: PLATFORM IDENTITY SERVICES
// =============================================================================

// #TinyAuthService - Lightweight Identity Proxy (Layer 2)
#TinyAuthService: #ServiceDefinition & {
	name:        "tinyauth"
	displayName: "TinyAuth"
	category:    "platform-identity"
	type:        "auth"
	required:    false
	enabled:     true // Release default: generated with PocketID OIDC provider config (engine default EnableTinyauth=true)
	image:       "ghcr.io/steveiliop56/tinyauth"
	tag:         "v5.0.7"
	description: "ForwardAuth gateway. Protects all services via TinyAuth middleware backed by Pocket ID."
	needs: ["traefik"]

	subdomain: {key: "auth", nested: "auth", flat: "auth"}
	dashboard: {icon: "&#128274;", order: 20, section: "Platform", badge: "L1 \u00b7 ForwardAuth"}

	network: {
		ports: [
			{host: 4002, container: 3000, protocol: "tcp", description: "Web UI"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`auth.{{.domain}}`)"
			tls:     true
			port:    3000
		}
	}

	accessPolicy: {
		outerAuth: "self"
		appAuth:   "self-auth"
	}

	volumes: [
		{
			source:      "tinyauth-data"
			target:      "/data"
			type:        "volume"
			backup:      true
			description: "TinyAuth SQLite database and session data"
		},
		{
			source:      "/var/run/docker.sock"
			target:      "/var/run/docker.sock"
			type:        "bind"
			readOnly:    true
			backup:      false
			description: "Docker socket for label-based access control"
		},
	]

	environment: {
		"TZ":                                             "Europe/Berlin"
		"TINYAUTH_APPURL":                                "https://auth.{{.domain}}"
		"TINYAUTH_AUTH_USERS":                            "{{.tinyauth_users}}"
		"TINYAUTH_AUTH_SECURECOOKIE":                     "{{.tinyauth_secure_cookie}}"
		"TINYAUTH_AUTH_SESSIONEXPIRY":                    "{{.tinyauth_session_expiry}}"
		"TINYAUTH_DATABASE_PATH":                         "/data/tinyauth.db"
		"TINYAUTH_RESOURCES_PATH":                        "/data/resources"
		"TINYAUTH_SERVER_PORT":                           "3000"
		"TINYAUTH_OAUTH_AUTOREDIRECT":                    "pocketid"
		"TINYAUTH_OAUTH_WHITELIST":                       "{{.tinyauth_oauth_whitelist}}"
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_CLIENTID":     "{{.tinyauth_oidc_client_id}}"
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_CLIENTSECRET": "{{.tinyauth_oidc_client_secret}}"
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_AUTHURL":      "{{.tinyauth_oidc_issuer}}/authorize"
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_TOKENURL":     "http://pocketid:1411/api/oidc/token"
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_USERINFOURL":  "http://pocketid:1411/api/oidc/userinfo"
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_REDIRECTURL":  "https://auth.{{.domain}}/api/oauth/callback/pocketid"
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_SCOPES":       "openid,email,profile,groups"
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_NAME":         "Pocket ID"
		"TINYAUTH_OAUTH_PROVIDERS_POCKETID_INSECURE":     "false"
	}

	healthCheck: {
		enabled:     true
		command:     "tinyauth healthcheck"
		interval:    "30s"
		timeout:     "5s"
		retries:     3
		startPeriod: "15s"
	}

	resources: {
		memory:    "128m"
		memoryMax: "256m"
		cpus:      0.25
	}

	labels: {
		"traefik.enable":                                                    "true"
		"traefik.http.routers.tinyauth.entrypoints":                         "websecure"
		"traefik.http.routers.tinyauth.rule":                                "Host(`auth.{{.domain}}`)"
		"traefik.http.routers.tinyauth.tls.certresolver":                    "letsencrypt"
		"traefik.http.services.tinyauth.loadbalancer.server.port":           "3000"
		"traefik.http.middlewares.tinyauth.forwardauth.address":             "http://tinyauth:3000/api/auth/traefik"
		"traefik.http.middlewares.tinyauth.forwardauth.trustForwardHeader":  "true"
		"traefik.http.middlewares.tinyauth.forwardauth.authResponseHeaders": "X-User,X-Email,remote-user,remote-sub,remote-name,remote-email,remote-groups"
		// Layer classification
		"stackkit.layer":      "2-platform"
		"stackkit.managed-by": "terraform"
		"stackkit.category":   "platform-identity"
	}

	output: {
		url:         "https://auth.{{.domain}}"
		description: "TinyAuth - Authentication portal with passkeys and OAuth"
		credentials: {
			note: "Credentials set via USERS env var (bcrypt hashed)"
		}
	}

	restartPolicy: "unless-stopped"
}

// #PocketIDService - OIDC Provider (Layer 2)
#PocketIDService: #ServiceDefinition & {
	name:        "pocketid"
	displayName: "Pocket ID"
	category:    "platform-identity"
	type:        "auth"
	required:    false
	enabled:     true // Mandatory passkey identity default; the engine refuses to disable PocketID (internal/cue/bridge.go)
	image:       "ghcr.io/pocket-id/pocket-id"
	tag:         "v3.0.0@sha256:1245337d448f53626d7dad60babd8971360ffc1feef7950a49664b6ba69d7002"
	description: "OIDC identity provider with passkey authentication. Manage users and SSO clients."
	needs: ["traefik"]

	subdomain: {key: "id", nested: "id", flat: "id"}
	dashboard: {icon: "&#128100;", order: 10, section: "Platform", badge: "L1 \u00b7 IdP"}

	network: {
		ports: [
			{host: 4003, container: 1411, protocol: "tcp", description: "Web UI"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`id.{{.domain}}`)"
			tls:     true
			port:    1411
		}
	}

	accessPolicy: {
		outerAuth: "self"
		appAuth:   "self-auth"
	}

	volumes: [
		{
			source:      "pocketid-data"
			target:      "/app/data"
			type:        "volume"
			backup:      true
			description: "PocketID database and config"
		},
		{
			source:      "pocketid-cache"
			target:      "/app/cache"
			type:        "volume"
			backup:      false
			description: "Rebuildable Pocket ID cache"
		},
	]

	environment: {
		"TZ":          "Europe/Berlin"
		"APP_URL":     "https://id.{{.domain}}"
		"TRUST_PROXY": "true"
	}

	healthCheck: {
		enabled: true
		http: {
			path:   "/healthz"
			port:   1411
			scheme: "http"
		}
		interval:    "30s"
		timeout:     "5s"
		retries:     3
		startPeriod: "30s"
	}

	resources: {
		memory:    "256m"
		memoryMax: "512m"
		cpus:      0.5
	}

	labels: {
		"traefik.enable":                                          "true"
		"traefik.http.routers.pocketid.entrypoints":               "websecure"
		"traefik.http.routers.pocketid.rule":                      "Host(`id.{{.domain}}`)"
		"traefik.http.routers.pocketid.tls.certresolver":          "letsencrypt"
		"traefik.http.services.pocketid.loadbalancer.server.port": "1411"
		// Layer classification
		"stackkit.layer":      "2-platform"
		"stackkit.managed-by": "terraform"
		"stackkit.category":   "platform-identity"
	}

	output: {
		url:         "https://id.{{.domain}}"
		description: "PocketID - OIDC provider for SSO"
		credentials: {
			note: "Configure on first access"
		}
	}

	restartPolicy: "unless-stopped"
}

// =============================================================================
// SUPPORTED ALTERNATIVE PLATFORM: DOKPLOY (Layer 2 PAAS)
// =============================================================================

// #DokployService - Self-hosted PaaS Platform (Layer 2)
#DokployService: #ServiceDefinition & {
	name:        "dokploy"
	displayName: "Dokploy"
	category:    "platform"
	type:        "paas"
	required:    false
	enabled:     false // Explicit alternative; Coolify is the default PaaS
	image:       "dokploy/dokploy"
	tag:         "latest"
	description: "Deploy and manage applications. Your self-hosted Heroku for services and compose stacks."
	needs: ["traefik"]

	subdomain: {key: "dokploy", nested: "dokploy", flat: "dokploy"}
	dashboard: {icon: "&#128640;", order: 40, section: "Platform", badge: "L2 \u00b7 PaaS", enableVar: "enable_dokploy"}

	network: {
		ports: [
			{host: 4000, container: 3000, protocol: "tcp", description: "Web UI"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`dokploy.{{.domain}}`)"
			tls:     true
			port:    3000
		}
	}

	accessPolicy: {
		outerAuth: "tinyauth-pocketid"
		appAuth:   "self-auth"
	}

	volumes: [
		{
			source:      "/var/run/docker.sock"
			target:      "/var/run/docker.sock"
			type:        "bind"
			readOnly:    false
			backup:      false
			description: "Docker socket for container management"
		},
		{
			source:      "dokploy-data"
			target:      "/app/data"
			type:        "volume"
			backup:      true
			description: "Dokploy application data"
		},
	]

	environment: {
		"NODE_ENV": "production"
	}

	healthCheck: {
		enabled: true
		http: {
			path:   "/api/health"
			port:   3000
			scheme: "http"
		}
		interval:    "30s"
		timeout:     "10s"
		retries:     3
		startPeriod: "60s"
	}

	resources: {
		memory:    "512m"
		memoryMax: "1g"
		cpus:      1.0
	}

	labels: {
		"traefik.enable":                                         "true"
		"traefik.http.routers.dokploy.entrypoints":               "websecure"
		"traefik.http.routers.dokploy.rule":                      "Host(`dokploy.{{.domain}}`)"
		"traefik.http.routers.dokploy.tls.certresolver":          "letsencrypt"
		"traefik.http.services.dokploy.loadbalancer.server.port": "3000"
		// Layer classification
		"stackkit.layer":      "2-platform"
		"stackkit.managed-by": "terraform"
	}

	output: {
		url:         "https://dokploy.{{.domain}}"
		description: "Dokploy Dashboard - Deploy and manage applications"
		credentials: {
			defaultUser: "admin"
			note:        "Set password during first login"
		}
	}

	restartPolicy: "unless-stopped"
}

// =============================================================================
// EXPLICIT ALTERNATIVE PLATFORM: KOMODO (Layer 2 PAAS)
// =============================================================================

// #KomodoService - Programmable self-hosted PaaS Platform (Layer 2)
#KomodoService: #ServiceDefinition & {
	name:        "komodo"
	displayName: "Komodo"
	category:    "platform"
	type:        "paas"
	required:    false
	enabled:     false // Explicit alternative; Coolify is the default PaaS
	image:       "ghcr.io/moghtech/komodo-core"
	tag:         "2.3.0"
	description: "Programmable self-hosted PaaS for Compose stack deployment through API keys."
	needs: ["traefik"]

	subdomain: {key: "komodo", nested: "komodo", flat: "komodo"}
	dashboard: {icon: "&#9881;", order: 41, section: "Platform", badge: "L2 \u00b7 PaaS", enableVar: "enable_komodo"}

	network: {
		ports: [
			{host: 9120, container: 9120, protocol: "tcp", description: "Web UI and API"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`komodo.{{.domain}}`)"
			tls:     true
			port:    9120
		}
	}

	accessPolicy: {
		outerAuth: "tinyauth-pocketid"
		appAuth:   "self-auth"
	}

	volumes: [
		{
			source:      "komodo-mongo-data"
			target:      "/data/db"
			type:        "volume"
			backup:      true
			description: "Komodo MongoDB data"
		},
		{
			source:      "komodo-keys"
			target:      "/keys"
			type:        "volume"
			backup:      true
			description: "Komodo core keys and runtime secrets"
		},
	]

	environment: {
		"KOMODO_LOCAL_AUTH":                "true"
		"KOMODO_DISABLE_USER_REGISTRATION": "true"
		"KOMODO_DISABLE_NON_ADMIN_CREATE":  "true"
		"KOMODO_FIRST_SERVER_NAME":         "stackkit-local"
	}

	healthCheck: {
		enabled: true
		http: {
			path:   "/"
			port:   9120
			scheme: "http"
		}
		interval:    "30s"
		timeout:     "10s"
		retries:     5
		startPeriod: "90s"
	}

	resources: {
		memory:    "512m"
		memoryMax: "1g"
		cpus:      1.0
	}

	labels: {
		"traefik.enable":                                        "true"
		"traefik.http.routers.komodo.entrypoints":               "websecure"
		"traefik.http.routers.komodo.rule":                      "Host(`komodo.{{.domain}}`)"
		"traefik.http.routers.komodo.tls.certresolver":          "letsencrypt"
		"traefik.http.services.komodo.loadbalancer.server.port": "9120"
		"stackkit.layer":                                        "2-platform"
		"stackkit.managed-by":                                   "terraform"
	}

	output: {
		url:         "https://komodo.{{.domain}}"
		description: "Komodo Dashboard - Deploy Compose stacks through API-backed resources"
		credentials: {
			defaultUser: "stackkits-admin"
			note:        "Admin and API credentials are generated during bootstrap"
		}
	}

	restartPolicy: "unless-stopped"
}

// =============================================================================
// DEFAULT PLATFORM: COOLIFY
// =============================================================================

// #CoolifyService - Self-hosted PaaS Platform (default)
#CoolifyService: #ServiceDefinition & {
	name:        "coolify"
	displayName: "Coolify"
	category:    "platform"
	type:        "paas"
	required:    false
	enabled:     true
	image:       "ghcr.io/coollabsio/coolify"
	tag:         "4.1.2"
	description: "Self-hosted Heroku/Vercel alternative with Git deployment and auto-HTTPS."
	needs: ["traefik"]

	subdomain: {key: "coolify", nested: "coolify", flat: "coolify"}
	dashboard: {icon: "&#128171;", order: 42, section: "Platform", badge: "L2 \u00b7 PaaS", enableVar: "enable_coolify"}

	network: {
		ports: [
			{host: 8000, container: 8000, protocol: "tcp", description: "Web UI"},
			{host: 6001, container: 6001, protocol: "tcp", description: "Websockets"},
			{host: 6002, container: 6002, protocol: "tcp", description: "Terminal"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`coolify.{{.domain}}`)"
			tls:     true
			port:    8000
		}
	}

	accessPolicy: {
		outerAuth: "tinyauth-pocketid"
		appAuth:   "self-auth"
	}

	volumes: [
		{
			source:      "/var/run/docker.sock"
			target:      "/var/run/docker.sock"
			type:        "bind"
			readOnly:    false
			backup:      false
			description: "Docker socket for container management"
		},
		{
			source:      "/data/coolify"
			target:      "/data/coolify"
			type:        "bind"
			backup:      true
			description: "Coolify application data and SSH keys"
		},
	]

	environment: {
		"APP_ID":        "{{.coolify_app_id}}"
		"APP_KEY":       "{{.coolify_app_key}}"
		"APP_URL":       "https://coolify.{{.domain}}"
		"DB_CONNECTION": "sqlite"
	}

	healthCheck: {
		enabled: true
		http: {
			path:   "/"
			port:   8000
			scheme: "http"
		}
		interval:    "30s"
		timeout:     "10s"
		retries:     3
		startPeriod: "90s" // Coolify takes longer to start
	}

	resources: {
		memory:    "1g"
		memoryMax: "2g"
		cpus:      2.0
	}

	labels: {
		"traefik.enable":                                         "true"
		"traefik.http.routers.coolify.entrypoints":               "websecure"
		"traefik.http.routers.coolify.rule":                      "Host(`coolify.{{.domain}}`)"
		"traefik.http.routers.coolify.tls.certresolver":          "letsencrypt"
		"traefik.http.services.coolify.loadbalancer.server.port": "8000"
		// Layer classification
		"stackkit.layer":      "2-platform"
		"stackkit.managed-by": "terraform"
	}

	output: {
		url:         "https://coolify.{{.domain}}"
		description: "Coolify Dashboard - Deploy applications from Git"
		credentials: {
			defaultUser: "admin@example.com"
			note:        "Set email and password during first setup"
		}
	}

	restartPolicy: "unless-stopped"
}

// =============================================================================
// MONITORING OPTIONS (Choose One)
// =============================================================================

// #UptimeKumaService - Uptime Monitoring (Default)
#UptimeKumaService: #ServiceDefinition & {
	name:        "uptime-kuma"
	displayName: "Uptime Kuma"
	category:    "monitoring"
	type:        "uptime"
	required:    false
	enabled:     true // Default monitoring choice
	image:       "ghcr.io/louislam/uptime-kuma"
	tag:         "2.0.2"
	description: "Service uptime monitoring and status pages for all homelab services."
	needs: ["traefik"]

	subdomain: {key: "kuma", nested: "kuma", flat: "kuma"}
	dashboard: {icon: "&#128202;", order: 10, section: "Platform", badge: "L2 \u00b7 Monitoring", enableVar: "enable_uptime_kuma"}

	network: {
		ports: [
			{host: 4001, container: 3001, protocol: "tcp", description: "Web UI"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`kuma.{{.domain}}`)"
			tls:     true
			port:    3001
		}
	}

	accessPolicy: {
		outerAuth: "tinyauth-pocketid"
		appAuth:   "disabled-after-bootstrap"
		reason:    "BaseKit protects kuma.<domain> with TinyAuth/PocketID, then init-kuma disables the Kuma app login to avoid a second login prompt."
	}

	volumes: [
		{
			source:      "uptime-kuma-data"
			target:      "/app/data"
			type:        "volume"
			backup:      true
			description: "Uptime Kuma database and configuration"
		},
	]

	environment: {
		"UPTIME_KUMA_DB_TYPE": "sqlite"
	}

	healthCheck: {
		enabled: true
		http: {
			path:   "/"
			port:   3001
			scheme: "http"
		}
		interval:    "30s"
		timeout:     "10s"
		retries:     3
		startPeriod: "30s"
	}

	resources: {
		memory:    "256m"
		memoryMax: "512m"
		cpus:      0.5
	}

	labels: {
		"traefik.enable":                                             "true"
		"traefik.http.routers.uptime-kuma.entrypoints":               "websecure"
		"traefik.http.routers.uptime-kuma.rule":                      "Host(`kuma.{{.domain}}`)"
		"traefik.http.routers.uptime-kuma.tls.certresolver":          "letsencrypt"
		"traefik.http.services.uptime-kuma.loadbalancer.server.port": "3001"
		// Layer classification - platform observability, deployed by the selected PaaS adapter.
		"stackkit.layer":      "2-platform"
		"stackkit.managed-by": "platform"
	}

	output: {
		url:         "https://kuma.{{.domain}}"
		description: "Uptime Kuma - Service status and monitoring"
		credentials: {
			defaultUser: "admin"
			note:        "Bootstrap creates the admin account and disables Kuma app auth behind TinyAuth/PocketID"
		}
	}

	restartPolicy: "unless-stopped"
}

// #BeszelService - Lightweight Server Monitoring (Alternative to Uptime Kuma)
#BeszelService: #ServiceDefinition & {
	name:        "beszel"
	displayName: "Beszel"
	category:    "monitoring"
	type:        "metrics"
	required:    false
	enabled:     false // Alternative, not default
	image:       "henrygd/beszel"
	tag:         "latest"
	description: "Lightweight server monitoring with historical data and alerts"
	needs: ["traefik"]

	subdomain: {key: "monitor", nested: "monitor", flat: "monitor"}

	network: {
		ports: [
			{host: 8090, container: 8090, protocol: "tcp", description: "Web UI"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`monitor.{{.domain}}`)"
			tls:     true
			port:    8090
		}
	}

	accessPolicy: {
		outerAuth: "tinyauth-pocketid"
		appAuth:   "self-auth"
	}

	volumes: [
		{
			source:      "beszel-data"
			target:      "/beszel_data"
			type:        "volume"
			backup:      true
			description: "Beszel database and metrics"
		},
	]

	healthCheck: {
		enabled: true
		http: {
			path:   "/api/health"
			port:   8090
			scheme: "http"
		}
		interval:    "30s"
		timeout:     "10s"
		retries:     3
		startPeriod: "30s"
	}

	resources: {
		memory:    "128m"
		memoryMax: "256m"
		cpus:      0.25
	}

	labels: {
		"traefik.enable":                                        "true"
		"traefik.http.routers.beszel.entrypoints":               "websecure"
		"traefik.http.routers.beszel.rule":                      "Host(`monitor.{{.domain}}`)"
		"traefik.http.routers.beszel.tls.certresolver":          "letsencrypt"
		"traefik.http.services.beszel.loadbalancer.server.port": "8090"
		// Layer classification - deployed via the selected PaaS adapter.
		"stackkit.layer":      "3-application"
		"stackkit.managed-by": "selected-paas"
	}

	output: {
		url:         "https://monitor.{{.domain}}"
		description: "Beszel - Server metrics and monitoring"
		credentials: {
			note: "Create admin account on first access"
		}
	}

	restartPolicy: "unless-stopped"
}

// =============================================================================
// LOG VIEWER (Always Included)
// =============================================================================

// #DozzleService - Real-time Docker Log Viewer
#DozzleService: #ServiceDefinition & {
	name:        "dozzle"
	displayName: "Dozzle"
	category:    "observability"
	type:        "logs"
	required:    true
	enabled:     true
	image:       "amir20/dozzle"
	tag:         "latest"
	description: "Real-time Docker container log viewer"
	needs: ["traefik"]

	subdomain: {key: "logs", nested: "logs", flat: "logs"}

	network: {
		ports: [
			{host: 8081, container: 8080, protocol: "tcp", description: "Web UI"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`logs.{{.domain}}`)"
			tls:     true
			port:    8080
		}
	}

	accessPolicy: {
		outerAuth: "tinyauth-pocketid"
		appAuth:   "none"
		reason:    "Log viewer with no own authentication; relies on the gateway."
	}

	volumes: [
		{
			source:      "/var/run/docker.sock"
			target:      "/var/run/docker.sock"
			type:        "bind"
			readOnly:    true
			backup:      false
			description: "Docker socket for log access"
		},
	]

	healthCheck: {
		enabled: true
		http: {
			path:   "/healthcheck"
			port:   8080
			scheme: "http"
		}
		interval:    "30s"
		timeout:     "5s"
		retries:     3
		startPeriod: "10s"
	}

	resources: {
		memory:    "128m"
		memoryMax: "256m"
		cpus:      0.25
	}

	labels: {
		"traefik.enable":                                        "true"
		"traefik.http.routers.dozzle.entrypoints":               "websecure"
		"traefik.http.routers.dozzle.rule":                      "Host(`logs.{{.domain}}`)"
		"traefik.http.routers.dozzle.tls.certresolver":          "letsencrypt"
		"traefik.http.services.dozzle.loadbalancer.server.port": "8080"
		// Layer classification - Platform observability, deployed via Terraform
		"stackkit.layer":      "2-platform"
		"stackkit.managed-by": "terraform"
	}

	output: {
		url:         "https://logs.{{.domain}}"
		description: "Dozzle - Real-time container logs"
		credentials: {
			note: "No own app login; route is protected by the TinyAuth/PocketID gateway (see accessPolicy)"
		}
	}

	restartPolicy: "unless-stopped"
}

// =============================================================================
// SAMPLE APPLICATION: Lightweight Test Service
// =============================================================================

// #WhoamiService - Simple test container for verification
#WhoamiService: #ServiceDefinition & {
	name:        "whoami"
	displayName: "Whoami"
	category:    "test"
	type:        "application"
	required:    false
	enabled:     true // Included for testing proxy configuration
	image:       "traefik/whoami"
	tag:         "latest"
	description: "TinyAuth-protected HTTP echo service for verifying routing, login middleware, and headers."
	needs: ["traefik"]

	subdomain: {key: "whoami", nested: "whoami", flat: "whoami"}
	dashboard: {icon: "&#129302;", order: 20, section: "Platform", badge: "L2 \u00b7 Routing test", enableVar: "enable_whoami"}

	network: {
		ports: [
			{container: 80, protocol: "tcp", description: "HTTP"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`whoami.{{.domain}}`)"
			tls:     true
			port:    80
		}
	}

	accessPolicy: {
		outerAuth: "tinyauth-pocketid"
		appAuth:   "none"
		reason:    "Routing/auth diagnostic endpoint; only meaningful behind the gateway."
	}

	healthCheck: {
		enabled: true
		http: {
			path:   "/health"
			port:   80
			scheme: "http"
		}
		interval:    "30s"
		timeout:     "5s"
		retries:     3
		startPeriod: "5s"
	}

	resources: {
		memory:    "32m"
		memoryMax: "64m"
		cpus:      0.1
	}

	labels: {
		"traefik.enable":                                        "true"
		"traefik.http.routers.whoami.entrypoints":               "websecure"
		"traefik.http.routers.whoami.rule":                      "Host(`whoami.{{.domain}}`)"
		"traefik.http.routers.whoami.tls.certresolver":          "letsencrypt"
		"traefik.http.services.whoami.loadbalancer.server.port": "80"
		// Layer classification - platform routing diagnostic, deployed by the selected PaaS adapter.
		"stackkit.layer":      "2-platform"
		"stackkit.managed-by": "platform"
	}

	output: {
		url:         "https://whoami.{{.domain}}"
		description: "Whoami - TinyAuth-protected routing test"
		credentials: {
			note: "Protected by TinyAuth"
		}
	}

	restartPolicy: "unless-stopped"
}

// =============================================================================
// LAYER 3: APPLICATION USE CASES
// =============================================================================

// #VaultwardenService - Self-hosted password manager (Layer 3)
#VaultwardenService: #ServiceDefinition & {
	name:        "vaultwarden"
	displayName: "Vaultwarden"
	category:    "application"
	type:        "vault"
	required:    false
	enabled:     true // All tiers (~128MB RAM)
	image:       "vaultwarden/server"
	tag:         "latest"
	description: "Self-hosted password manager with its own app login. Bitwarden-compatible vault for passwords, TOTP, and secure notes."
	needs: ["traefik"]

	subdomain: {key: "vault", nested: "vault", flat: "vault"}
	dashboard: {icon: "&#128272;", order: 30, section: "Applications", badge: "L3 \u00b7 App login", enableVar: "enable_vaultwarden"}

	network: {
		ports: [
			{host: 8092, container: 80, protocol: "tcp", description: "Web UI"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`vault.{{.domain}}`)"
			tls:     true
			port:    80
		}
	}

	accessPolicy: {
		outerAuth: "tinyauth-pocketid"
		appAuth:   "self-auth"
	}

	volumes: [
		{
			source:      "vaultwarden-data"
			target:      "/data"
			type:        "volume"
			backup:      true
			description: "Vaultwarden database and attachments"
		},
	]

	environment: {
		"DOMAIN":          "https://vault.{{.domain}}"
		"SIGNUPS_ALLOWED": "false"
		// Hardened contract: only the base64-encoded Argon2id PHC hash is
		// persisted; the runtime decodes it into ADMIN_TOKEN at start.
		"ADMIN_TOKEN_B64": "{{.vaultwarden_admin_token_phc_b64}}"
	}

	healthCheck: {
		enabled: true
		http: {
			path:   "/alive"
			port:   80
			scheme: "http"
		}
		interval:    "30s"
		timeout:     "5s"
		retries:     3
		startPeriod: "15s"
	}

	resources: {
		memory:    "128m"
		memoryMax: "256m"
		cpus:      0.25
	}

	labels: {
		"traefik.enable":                                             "true"
		"traefik.http.routers.vaultwarden.entrypoints":               "websecure"
		"traefik.http.routers.vaultwarden.rule":                      "Host(`vault.{{.domain}}`)"
		"traefik.http.routers.vaultwarden.tls.certresolver":          "letsencrypt"
		"traefik.http.services.vaultwarden.loadbalancer.server.port": "80"
		"stackkit.layer":                                             "3-application"
		"stackkit.managed-by":                                        "selected-paas"
	}

	output: {
		url:         "https://vault.{{.domain}}"
		description: "Vaultwarden - Password Manager"
		credentials: {
			note: "Has its own authentication. Admin panel via /admin with generated token."
		}
	}

	restartPolicy: "unless-stopped"
}

// #JellyfinService - Media server (Layer 3, standard+ tiers)
#JellyfinService: #ServiceDefinition & {
	name:        "jellyfin"
	displayName: "Jellyfin"
	category:    "application"
	type:        "media"
	required:    false
	enabled:     false // Standard+ tiers only
	image:       "jellyfin/jellyfin"
	tag:         "latest"
	description: "Free media server with its own app login for movies, TV, music, and photos."
	needs: ["traefik"]

	subdomain: {key: "media", nested: "media", flat: "media"}
	dashboard: {icon: "&#127916;", order: 40, section: "Applications", badge: "L3 \u00b7 App login", enableVar: "enable_jellyfin"}

	network: {
		ports: [
			{host: 8096, container: 8096, protocol: "tcp", description: "Web UI"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`media.{{.domain}}`)"
			tls:     true
			port:    8096
		}
	}

	accessPolicy: {
		outerAuth: "tinyauth-pocketid"
		appAuth:   "self-auth"
	}

	volumes: [
		{
			source:      "jellyfin-config"
			target:      "/config"
			type:        "volume"
			backup:      true
			description: "Jellyfin configuration and metadata"
		},
		{
			source:      "jellyfin-cache"
			target:      "/cache"
			type:        "volume"
			backup:      false
			description: "Jellyfin transcoding cache"
		},
		{
			source:      "/opt/media"
			target:      "/media"
			type:        "bind"
			readOnly:    true
			backup:      false
			description: "Host media directory (user content)"
		},
	]

	healthCheck: {
		enabled: true
		http: {
			path:   "/health"
			port:   8096
			scheme: "http"
		}
		interval:    "30s"
		timeout:     "5s"
		retries:     3
		startPeriod: "30s"
	}

	resources: {
		memory:    "512m"
		memoryMax: "2g"
		cpus:      2.0
	}

	labels: {
		"traefik.enable":                                          "true"
		"traefik.http.routers.jellyfin.entrypoints":               "websecure"
		"traefik.http.routers.jellyfin.rule":                      "Host(`media.{{.domain}}`)"
		"traefik.http.routers.jellyfin.tls.certresolver":          "letsencrypt"
		"traefik.http.services.jellyfin.loadbalancer.server.port": "8096"
		"stackkit.layer":                                          "3-application"
		"stackkit.managed-by":                                     "selected-paas"
	}

	output: {
		url:         "https://media.{{.domain}}"
		description: "Jellyfin - Media Server"
		credentials: {
			note: "Has its own authentication. Create account on first access."
		}
	}

	restartPolicy: "unless-stopped"
}

// #ImmichService - Photo management (Layer 3, standard+ tiers)
// Multi-container: server + ML + PostgreSQL (VectorChord) + Valkey
#ImmichService: #ServiceDefinition & {
	name:        "immich"
	displayName: "Immich"
	category:    "application"
	type:        "photos"
	required:    false
	enabled:     true // Release default for standard+ compute tiers; the engine disables it on low tier (EnableImmich = isStandardPlus)
	image:       "ghcr.io/immich-app/immich-server"
	tag:         "v3.3.4@sha256:f6475c58b07a8d89ec845aa8782731d36656c3c17d943e0a101dc6ed99a2e53f"
	description: "Self-hosted photo and video management with its own app login, AI-powered search, facial recognition, and mobile backup."
	needs: ["traefik"]

	subdomain: {key: "photos", nested: "photos", flat: "photos"}
	dashboard: {icon: "&#128247;", order: 50, section: "Applications", badge: "L3 \u00b7 App login", enableVar: "enable_immich"}

	network: {
		ports: [
			{host: 2283, container: 2283, protocol: "tcp", description: "Web UI"},
			{host: 3003, container: 3003, protocol: "tcp", description: "ML worker"},
			{host: 5433, container: 5432, protocol: "tcp", description: "PostgreSQL (VectorChord)"},
			{host: 6380, container: 6379, protocol: "tcp", description: "Redis"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`photos.{{.domain}}`)"
			tls:     true
			port:    2283
		}
	}

	accessPolicy: {
		outerAuth: "tinyauth-pocketid"
		appAuth:   "self-auth"
	}

	volumes: [
		{
			source:      "immich-upload"
			target:      "/usr/src/app/upload"
			type:        "volume"
			backup:      true
			description: "Immich photo/video uploads"
		},
		{
			source:      "immich-postgres-data"
			target:      "/var/lib/postgresql/data"
			type:        "volume"
			backup:      true
			description: "Immich PostgreSQL with VectorChord (vector search)"
		},
		{
			source:      "immich-model-cache"
			target:      "/cache"
			type:        "volume"
			backup:      false
			description: "Immich ML model cache"
		},
	]

	healthCheck: {
		enabled: true
		http: {
			path:   "/api/server/ping"
			port:   2283
			scheme: "http"
		}
		interval:    "30s"
		timeout:     "10s"
		retries:     5
		startPeriod: "60s"
	}

	resources: {
		memory:    "1g"
		memoryMax: "4g"
		cpus:      2.0
	}

	labels: {
		"traefik.enable":                                        "true"
		"traefik.http.routers.immich.entrypoints":               "websecure"
		"traefik.http.routers.immich.rule":                      "Host(`photos.{{.domain}}`)"
		"traefik.http.routers.immich.tls.certresolver":          "letsencrypt"
		"traefik.http.services.immich.loadbalancer.server.port": "2283"
		"stackkit.layer":                                        "3-application"
		"stackkit.managed-by":                                   "selected-paas"
	}

	output: {
		url:         "https://photos.{{.domain}}"
		description: "Immich - Photo Management"
		credentials: {
			note: "Has its own authentication. Create account on first access."
		}
	}

	restartPolicy: "unless-stopped"
}

// =============================================================================
// MINIMAL VARIANT SERVICES (Alternative Stack)
// =============================================================================

// #DockgeService - Docker Compose Management (Minimal Variant)
#DockgeService: #ServiceDefinition & {
	name:        "dockge"
	displayName: "Dockge"
	category:    "management"
	type:        "compose-manager"
	required:    false
	enabled:     false // Opt-in via explicit service toggle
	image:       "louislam/dockge"
	tag:         "1"
	description: "Lightweight Docker Compose manager. Create and manage compose stacks with a simple UI."
	needs: ["traefik"]

	subdomain: {key: "dockge", nested: "dockge", flat: "dockge"}
	dashboard: {icon: "&#128230;", order: 43, section: "Platform", badge: "L2 \u00b7 Compose Manager", enableVar: "enable_dockge"}

	network: {
		ports: [
			{host: 5001, container: 5001, protocol: "tcp", description: "Web UI"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`dockge.{{.domain}}`)"
			tls:     true
			port:    5001
		}
	}

	accessPolicy: {
		outerAuth: "tinyauth-pocketid"
		appAuth:   "self-auth"
	}

	volumes: [
		{
			source:      "/var/run/docker.sock"
			target:      "/var/run/docker.sock"
			type:        "bind"
			readOnly:    false
			backup:      false
			description: "Docker socket for container management"
		},
		{
			source:      "dockge-data"
			target:      "/app/data"
			type:        "volume"
			backup:      true
			description: "Dockge application data"
		},
		{
			source:      "/opt/stacks"
			target:      "/opt/stacks"
			type:        "bind"
			backup:      true
			description: "Docker Compose stacks directory"
		},
	]

	environment: {
		"DOCKGE_STACKS_DIR": "/opt/stacks"
	}

	healthCheck: {
		enabled: true
		http: {
			path:   "/"
			port:   5001
			scheme: "http"
		}
		interval:    "30s"
		timeout:     "10s"
		retries:     3
		startPeriod: "10s"
	}

	resources: {
		memory:    "256m"
		memoryMax: "512m"
		cpus:      0.5
	}

	labels: {
		"traefik.enable":                                        "true"
		"traefik.http.routers.dockge.entrypoints":               "websecure"
		"traefik.http.routers.dockge.rule":                      "Host(`dockge.{{.domain}}`)"
		"traefik.http.routers.dockge.tls.certresolver":          "letsencrypt"
		"traefik.http.services.dockge.loadbalancer.server.port": "5001"
		// Layer classification - Platform management, deployed via Terraform
		"stackkit.layer":      "2-platform"
		"stackkit.managed-by": "terraform"
	}

	output: {
		url:         "https://dockge.{{.domain}}"
		description: "Dockge - Docker Compose Manager"
		credentials: {
			note: "Create admin account on first access"
		}
	}

	restartPolicy: "unless-stopped"
}

// #PortainerService - Container Management (Minimal Variant)
#PortainerService: #ServiceDefinition & {
	name:        "portainer"
	displayName: "Portainer CE"
	category:    "management"
	type:        "container-manager"
	required:    false
	enabled:     false // Opt-in via explicit service toggle
	image:       "portainer/portainer-ce"
	tag:         "latest"
	description: "Full-featured Docker management UI"
	needs: ["traefik"]

	subdomain: {key: "portainer", nested: "portainer", flat: "portainer"}

	network: {
		ports: [
			{host: 9000, container: 9000, protocol: "tcp", description: "Web UI"},
			{host: 9443, container: 9443, protocol: "tcp", description: "HTTPS UI"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`portainer.{{.domain}}`)"
			tls:     true
			port:    9000
		}
	}

	accessPolicy: {
		outerAuth: "tinyauth-pocketid"
		appAuth:   "self-auth"
	}

	volumes: [
		{
			source:      "/var/run/docker.sock"
			target:      "/var/run/docker.sock"
			type:        "bind"
			readOnly:    false
			backup:      false
			description: "Docker socket for container management"
		},
		{
			source:      "portainer-data"
			target:      "/data"
			type:        "volume"
			backup:      true
			description: "Portainer data and settings"
		},
	]

	healthCheck: {
		enabled: true
		http: {
			path:   "/api/status"
			port:   9000
			scheme: "http"
		}
		interval:    "30s"
		timeout:     "10s"
		retries:     3
		startPeriod: "30s"
	}

	resources: {
		memory:    "256m"
		memoryMax: "512m"
		cpus:      0.5
	}

	labels: {
		"traefik.enable":                                           "true"
		"traefik.http.routers.portainer.entrypoints":               "websecure"
		"traefik.http.routers.portainer.rule":                      "Host(`portainer.{{.domain}}`)"
		"traefik.http.routers.portainer.tls.certresolver":          "letsencrypt"
		"traefik.http.services.portainer.loadbalancer.server.port": "9000"
		// Layer classification - Platform management, deployed via Terraform
		"stackkit.layer":      "2-platform"
		"stackkit.managed-by": "terraform"
	}

	output: {
		url:         "https://portainer.{{.domain}}"
		description: "Portainer - Container Management"
		credentials: {
			note: "Create admin account on first access (password min 12 chars)"
		}
	}

	restartPolicy: "unless-stopped"
}

// #NetdataService - System Monitoring (Minimal Variant)
#NetdataService: #ServiceDefinition & {
	name:        "netdata"
	displayName: "Netdata"
	category:    "monitoring"
	type:        "metrics"
	required:    false
	enabled:     false // Opt-in via explicit service toggle
	image:       "netdata/netdata"
	tag:         "stable"
	description: "Real-time system monitoring with detailed metrics"
	needs: ["traefik"]

	subdomain: {key: "netdata", nested: "netdata", flat: "netdata"}

	network: {
		ports: [
			{host: 19999, container: 19999, protocol: "tcp", description: "Web UI"},
		]
		traefik: {
			enabled: true
			rule:    "Host(`netdata.{{.domain}}`)"
			tls:     true
			port:    19999
		}
	}

	accessPolicy: {
		outerAuth: "tinyauth-pocketid"
		appAuth:   "none"
		reason:    "Netdata ships without an own login; the TinyAuth/PocketID gateway protects the route."
	}

	volumes: [
		{
			source:   "/proc"
			target:   "/host/proc"
			type:     "bind"
			readOnly: true
			backup:   false
		},
		{
			source:   "/sys"
			target:   "/host/sys"
			type:     "bind"
			readOnly: true
			backup:   false
		},
		{
			source:   "/var/run/docker.sock"
			target:   "/var/run/docker.sock"
			type:     "bind"
			readOnly: true
			backup:   false
		},
		{
			source: "netdata-config"
			target: "/etc/netdata"
			type:   "volume"
			backup: true
		},
		{
			source: "netdata-lib"
			target: "/var/lib/netdata"
			type:   "volume"
			backup: true
		},
		{
			source: "netdata-cache"
			target: "/var/cache/netdata"
			type:   "volume"
			backup: false
		},
	]

	securityContext: {
		capabilitiesAdd: ["SYS_PTRACE"]
	}

	healthCheck: {
		enabled: true
		http: {
			path:   "/api/v1/info"
			port:   19999
			scheme: "http"
		}
		interval:    "30s"
		timeout:     "10s"
		retries:     3
		startPeriod: "30s"
	}

	resources: {
		memory:    "512m"
		memoryMax: "1g"
		cpus:      1.0
	}

	labels: {
		"traefik.enable":                                         "true"
		"traefik.http.routers.netdata.entrypoints":               "websecure"
		"traefik.http.routers.netdata.rule":                      "Host(`netdata.{{.domain}}`)"
		"traefik.http.routers.netdata.tls.certresolver":          "letsencrypt"
		"traefik.http.services.netdata.loadbalancer.server.port": "19999"
		// Layer classification - deployed via the selected PaaS adapter.
		"stackkit.layer":      "3-application"
		"stackkit.managed-by": "selected-paas"
	}

	output: {
		url:         "https://netdata.{{.domain}}"
		description: "Netdata - System Monitoring"
		credentials: {
			note: "No own app login; route is protected by the TinyAuth/PocketID gateway (see accessPolicy)"
		}
	}

	restartPolicy: "unless-stopped"
}

// =============================================================================
// SERVICE COLLECTIONS (Pre-defined Service Sets)
// =============================================================================

// #DefaultServices - Standard deployment (Coolify-based, with identity)
// Service enablement is controlled by tfvars at deployment time.
#DefaultServices: {
	traefik:     #TraefikService
	tinyauth:    #TinyAuthService
	pocketid:    #PocketIDService
	coolify:     #CoolifyService
	komodo:      #KomodoService
	dokploy:     #DokployService
	uptimeKuma:  #UptimeKumaService
	dozzle:      #DozzleService
	whoami:      #WhoamiService
	vaultwarden: #VaultwardenService
	immich:      #ImmichService
}

// #DefaultServicesWithBeszel - Alternative monitoring (with identity)
#DefaultServicesWithBeszel: {
	traefik:  #TraefikService
	tinyauth: #TinyAuthService
	pocketid: #PocketIDService
	coolify:  #CoolifyService
	beszel:   #BeszelService
	dozzle:   #DozzleService
	whoami:   #WhoamiService
}

// #DefaultServicesWithAuth - With platform identity (TinyAuth)
#DefaultServicesWithAuth: {
	traefik:    #TraefikService
	tinyauth:   #TinyAuthService
	coolify:    #CoolifyService
	uptimeKuma: #UptimeKumaService
	dozzle:     #DozzleService
	whoami:     #WhoamiService
}

// #MinimalServices - Lightweight compose-manager service set (opt-in)
#MinimalServices: {
	traefik:   #TraefikService
	dockge:    #DockgeService
	portainer: #PortainerService
	netdata:   #NetdataService
	dozzle:    #DozzleService
}

// #SecureServices - With TinyAuth authentication
#SecureServices: {
	traefik:    #TraefikService
	tinyauth:   #TinyAuthService
	coolify:    #CoolifyService
	uptimeKuma: #UptimeKumaService
	dozzle:     #DozzleService
	whoami:     #WhoamiService
}
