// Package foundation - service definition shared with modules/tinyauth.

package foundation

// #TinyAuthService - Lightweight Identity Proxy (Layer 2)
#TinyAuthService: #ServiceDefinition & {
	name:        "tinyauth"
	displayName: "TinyAuth"
	category:    "platform-identity"
	type:        "auth"
	required:    false
	enabled:     true // Release default: generated with PocketID OIDC provider config (engine default EnableTinyauth=true)
	image:       ArchitectureV2ModuleImages["stackkits-basement-core-lite-runtime"]["tinyauth"].image
	tag:         ArchitectureV2ModuleImages["stackkits-basement-core-lite-runtime"]["tinyauth"].tag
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
