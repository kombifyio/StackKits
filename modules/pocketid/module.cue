// Package pocketid — PocketID OIDC identity provider module.
//
// Self-hosted OpenID Connect provider for SSO.
// Requires Traefik for ingress routing.
package pocketid

import "github.com/kombifyio/stackkits/foundation"

Contract: foundation.#ModuleContract & {
	metadata: {
		name:        "pocketid"
		displayName: "PocketID"
		version:     "1.0.0"
		layer:       "L2-platform-identity"
		description: "Self-hosted OIDC provider for single sign-on with passkeys"
		maturity:    "default"
		testScenarios: ["SK-S1", "SK-S2", "SK-S3", "SK-S5"]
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
			"oidc":              true
			"oidc-provider":     true
			"identity-provider": true
			"sso":               true
			"passkeys":          true
		}
		endpoints: {
			ui: {
				url:         "https://id.{{.domain}}"
				description: "PocketID admin and login UI"
			}
			wellknown: {
				url:         "http://pocketid:1411/.well-known/openid-configuration"
				internal:    true
				description: "OIDC discovery endpoint"
			}
		}
	}

	settings: {
		perma: {
			encryptionKey: string
		}
		flexible: {
			trustProxy: *true | bool
			logLevel:   *"info" | "debug" | "warn" | "error"
		}
	}

	contexts: {
		local: {
			_trustProxy: true
		}
		cloud: {
			_trustProxy: true
		}
		pi: {
			_trustProxy: true
		}
	}

	presentation: {
		guideUrl: "https://docs.kombify.io/stackkits/apps/pocketid"
	}

	services: pocketid: foundation.#ServiceDefinition & {
		name:  "pocketid"
		type:  "auth"
		image: "ghcr.io/pocket-id/pocket-id"
		// Pocket ID v3.0.0 (released 2026-12-10). The tag carries the `v`
		// prefix from v3 on: the registry serves `v3.0.0` and `v3`, and
		// `3.0.0` does not exist. The digest is the exact multi-arch OCI
		// image index (linux/amd64, linux/arm64, linux/arm/v7 plus the
		// attestation manifests) read from GHCR itself, so amd64 and arm64
		// hosts resolve the same admitted index.
		//
		// v3 breaking changes that this module carries (upstream upgrade
		// guide, pocket-id.org/docs/setup/upgrade-to-v3):
		//   - The default image is distroless and runs as 65532:65532, and it
		//     no longer changes owners for you. PUID/PGID are gone.
		//   - Data lives at /app/data (SQLite default `data/pocket-id.db`
		//     from WORKDIR /app) and v3 adds a second writable folder,
		//     /app/cache, for the GeoLite database and the bundled default
		//     profile picture. Both must be writable by 65532:65532.
		//   - Admin API paths moved under /api/admin/ and "OIDC clients" are
		//     "Clients" (/api/admin/clients); see internal/pocketid.
		//   - ENCRYPTION_KEY must keep its existing value: it now also
		//     encrypts the stored SMTP and LDAP passwords, and rotating it
		//     makes that data unreadable. There is no way back to v2 except a
		//     restore from backup.
		tag: "v3.0.0@sha256:1245337d448f53626d7dad60babd8971360ffc1feef7950a49664b6ba69d7002"
		upstream: {
			github: {repo: "pocket-id/pocket-id"}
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
				rule:    "Host(`id.{{.domain}}`)"
				port:    1411
			}
			networks: ["base_net"]
		}

		accessPolicy: {
			outerAuth:      "self"
			appAuth:        "self-auth"
			ownerBootstrap: "StackKits creates the Owner user record plus a one-time passkey setup URL; PocketID is passkey-only."
		}

		// v3 keeps its SQLite database and uploads at /app/data (the image's
		// WORKDIR is /app and the default connection string is
		// `data/pocket-id.db`) and adds /app/cache for the GeoLite database
		// and the bundled default profile picture. Both paths exist in the
		// image owned by 65532:65532, so a fresh named volume is seeded with
		// that ownership and a rootless start can write. A bind mount must be
		// chowned to 65532:65532 first: v3's image is distroless and has no
		// entrypoint that changes owners for you.
		//
		// An existing `pocketid-data` volume from a v2 install holds files owned
		// by the PUID:PGID account it ran as (1000:1000 unless changed), and v3
		// stops with "isn't writable by user 65532:65532" until they are handed
		// over. Hand both folders to 65532:65532 before the first v3 start
		// (`chown -R 65532:65532 /app/data /app/cache`), which changes ownership
		// only: the database and the ENCRYPTION_KEY material must stay as they
		// are, because v3 encrypts the stored SMTP and LDAP passwords with that
		// key. The foundation template performs this as a guarded one-shot that
		// is a no-op once every entry already belongs to 65532:65532.
		volumes: [{
			source:      "pocketid-data"
			target:      "/app/data"
			type:        "volume"
			backup:      true
			description: "PocketID database, encryption-key ciphertext and uploads"
		}, {
			source:      "pocketid-cache"
			target:      "/app/cache"
			type:        "volume"
			backup:      false
			description: "PocketID GeoLite database and default profile picture; rebuilt when absent"
		}]

		environment: {
			TZ: "{{.timezone}}"
			// APP_URL is the issuer v3 signs tokens for and the only origin it
			// accepts for redirects, and an https value also makes v3 send
			// Strict-Transport-Security to browsers. The v1 PUBLIC_APP_URL was
			// removed in v2.
			APP_URL:     "https://id.{{.domain}}"
			TRUST_PROXY: "true"
			// STATIC_API_KEY (v2.0.0+, PR #1229) lets a fixed admin token boot
			// the instance, bypassing the in-browser setup wizard. v3 still
			// accepts it on the `X-API-Key` header and it still holds every
			// admin scope, none that act on an account. The CLI persists this
			// value in <homelab>/.stackkit/pocketid-static-api-key (see
			// internal/identity/static_api_key.go) and renders the same value
			// into the apply-time owner-bootstrap call so the container env and
			// the orchestrator agree on the credential.
			STATIC_API_KEY: "{{.pocketid_static_api_key}}"
			// v3 refuses to start without ENCRYPTION_KEY (>=16 raw bytes): it
			// exits with "ENCRYPTION_KEY must be at least 16 bytes long". From
			// v3 on the key also encrypts the stored SMTP and LDAP passwords,
			// so a v2 -> v3 upgrade must read the existing value and rotating
			// it later makes that data unreadable. Persisted at
			// <homelab>/.stackkit/pocketid-encryption-key
			// (24 raw bytes -> ~32 chars base64) and re-used across
			// destroy → re-apply round-trips.
			ENCRYPTION_KEY: "{{.pocketid_encryption_key}}"
		}

		healthCheck: {
			enabled: true
			http: {
				path:   "/healthz"
				port:   1411
				scheme: "http"
			}
			interval: "30s"
			timeout:  "5s"
			retries:  3
		}

		resources: {
			memory:    "256m"
			memoryMax: "512m"
			cpus:      0.5
		}

		security: {
			noNewPrivileges: true
			capDrop: ["ALL"]
		}

		// v3's default image is distroless and is built to run as 65532:65532
		// with no shell and no privileged entrypoint, so the runtime user is
		// declared here rather than left to the image's default.
		securityContext: {
			runAsNonRoot:     true
			runAsUser:        65532
			runAsGroup:       65532
			capabilitiesDrop: ["ALL"]
			noNewPrivileges:  true
		}

		labels: {
			"traefik.enable":                                          "true"
			"traefik.http.routers.pocketid.rule":                      "Host(`id.{{.domain}}`)"
			"traefik.http.routers.pocketid.entrypoints":               "web"
			"traefik.http.services.pocketid.loadbalancer.server.port": "1411"
		}

		subdomain: {key: "id", nested: "id", flat: "id"}
		dashboard: {icon: "&#128100;", order: 10, section: "Platform", badge: "L1 \u00b7 IdP"}

		output: {
			url:         "https://id.{{.domain}}"
			description: "PocketID OIDC provider"
		}
	}

	// The stable Base Kit template registers TinyAuth as a public PKCE OIDC
	// client during apply using PocketID's STATIC_API_KEY bootstrap path.
}
