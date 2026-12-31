// Package photos defines the Photos / Family Photo Vault use case package.
//
// Photos is a default kit use case (Basement and Cloud). The release path stays
// self-hosted and OSS-realized through Immich. Ente Photos is a Photos alternative
// and Immich add-ons are optional (owner direction 2026-09-25). There is intentionally no
// control-plane runtime profile: per STACKKITS-PRODUCT-BOUNDARY-STANDARD.md §12 heavy stateful
// media apps such as Immich are local-only/standard and never
// managed-serverless. Managed value for this use case is realized as lease,
// routing, backup, and recovery-of-intent entitlements — not as a
// Control-Plane-hosted Immich.
package photos

import "github.com/kombifyio/stackkits/foundation"

// Shared parameter schemas of the Photos pack's import and first-step
// operations (see agentSurface.operations).
_photosUUIDv4: "^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$"
_photosTotalBytes: {type: "integer", minimum: 1, maximum: 9007199254740991}
_photosNoParameters: {
	type:                 "object"
	additionalProperties: false
	properties: {}
}

Package: foundation.#UseCasePackage & {
	metadata: {
		name:        "photos"
		useCaseRef:  "photos"
		displayName: "Photos and Memories"
		version:     "0.15.0"
		layer:       "application"
		category:    "photos"
		lifecycle:   "beta"
		description: "Family photo and video vault centered on Immich with mobile backup, ML search, shared albums, and self-hosted or bring-your-own profiles."
	}

	selection: {
		role: "default"
		defaultTool: {
			moduleSlug: "immich"
			role:       "primary"
			required:   true
			rationale:  "Immich is the Google-Photos-class default with mobile backup, ML search, and multi-user family sharing."
			capabilities: ["photos", "photo-management", "media-backup", "ai-search"]
		}
		alternatives: [{
			moduleSlug: "ente-photos"
			role:       "primary"
			rationale:  "End-to-end encrypted photo library with its own mobile and desktop apps."
			capabilities: ["photos", "photo-management", "media-backup"]
		}]
	}

	defaultRuntimeProfile: "self-hosted-photos"
	runtimeProfiles: {
		"self-hosted-photos": {
			displayName: "Self-hosted Photo Vault"
			description: "StackKits deploys the selected digest-pinned photo application through the graph-selected runtime: Immich on standard and high, Immich Lite on low, or Ente Photos when it is explicitly selected on standalone Compose."
			realization: "oss"
			placementModes: ["local-only", "standard"]
			managedServerlessEligible: false
			requiresControlPlane:      false
			requiresLocalBridge:       false
			notes: ["Managed-serverless is intentionally absent; provider lifecycle, leases, credentials, and endpoints are outside StackKits Standard Mode authority."]
		}
		"bring-your-own-photos": {
			displayName: "Bring Your Own Photo Service"
			description: "An existing Immich (or API-compatible) instance the user already operates is connected as the package backend."
			realization: "external"
			placementModes: ["local-only", "standard"]
			managedServerlessEligible: false
			requiresControlPlane:      false
			requiresLocalBridge:       false
		}
	}

	committed: [
		{kit: "basement-kit", alternative: "immich", adapter: "standalone-compose", tier: "standard"},
		{kit: "cloud-kit", alternative: "immich", adapter: "standalone-compose", tier: "standard"},
	]
	// The journey is the committed Immich cell's outcome; the Ente alternative's
	// first result is documented in docs/use-cases/photos/ente.md.
	journey: {
		outcome: "Upload a photo from the Immich mobile app and find it with its metadata in the web library."
		invariantData: ["original media files", "Immich database with albums, metadata and users"]
	}
	// The sequence belongs to the committed Immich cell. Ente is not a committed
	// cell; its operator restore order is in docs/use-cases/photos/ente.md and
	// must not be presented as tested recovery.
	recovery: sequence: ["immich-postgres/database", "immich-server/library"]
	scenarios: [{id: "SK-S1", role: "optional"}]
	computeTiers: {
		low: {
			included:   true
			moduleSlug: "immich-lite"
			functions: ["photos", "photo-management", "media-backup"]
			load: {residency: "always-on", baseline: "idle-resident", burst: "ingest"}
			notes: ["No ML search. Catalog alternative immich-lite on standalone-compose. Kit graph also substitutes stackkits-immich-lite-runtime. Mobile backup is the spike; the library otherwise waits."]
		}
		standard: {
			included:   true
			moduleSlug: "immich"
			functions: ["photos", "photo-management", "media-backup", "ai-search"]
			load: {residency: "always-on", baseline: "active-resident", burst: "ingest"}
			notes: ["ML worker is resident base load. Ingest and interactive search are bursts on top."]
		}
		high: {
			included:   true
			moduleSlug: "immich"
			functions: ["photos", "photo-management", "media-backup", "ai-search"]
			load: {residency: "always-on", baseline: "active-resident", burst: "ingest"}
			notes: ["Same photo functions as standard until a high-graph substitution exists. Extra headroom is kit high, not extra Immich features."]
		}
	}

	tools: {
		immich: {
			moduleSlug: "immich"
			role:       "primary"
			required:   true
			rationale:  "Default photo vault implementation: server, ML, VectorChord PostgreSQL, and Valkey companions."
			capabilities: ["photos", "photo-management", "media-backup", "ai-search", "rest-api"]
		}
		"immich-lite": {
			moduleSlug: "immich-lite"
			role:       "primary"
			required:   false
			rationale:  "Low-graph Immich without ML, delivered through standalone Compose."
			capabilities: ["photos", "photo-management", "media-backup"]
		}
		"ente-photos": {
			moduleSlug: "ente-photos"
			role:       "primary"
			required:   false
			rationale:  "Encrypted alternative: Ente museum server, web apps and PostgreSQL with S3-compatible object storage."
			capabilities: ["photos", "photo-management", "media-backup", "end-to-end-encryption"]
		}
		"immich-public-proxy": {
			moduleSlug: "immich-public-proxy"
			role:       "supporting"
			rationale:  "Public share links without exposing Immich."
			capabilities: ["public-sharing"]
		}
		"immich-kiosk": {
			moduleSlug: "immich-kiosk"
			role:       "supporting"
			rationale:  "Slideshow for photo frames and TVs."
			capabilities: ["slideshow"]
		}
		"immich-power-tools": {
			moduleSlug: "immich-power-tools"
			role:       "supporting"
			rationale:  "Bulk library maintenance through the Immich API."
			capabilities: ["library-maintenance"]
		}
		"content-bridge": {
			moduleSlug: "content-bridge"
			role:       "supporting"
			required:   false
			rationale:  "Opt-in, read-only photo counts for kombify Cloud and the Companion. Off until the owner consents per use case; separate from kombify Guard."
			capabilities: ["homelab-content"]
		}
	}

	connectors: {
		stackkit: {
			kind:      "stackkit"
			name:      "stackkit"
			owner:     "stackkit"
			endpoint:  "/mcp"
			transport: "streamable-http"
			auth:      "stackkit-mcp-token"
			capabilities: ["lifecycle", "setup", "evidence", "handoff"]
		}
		photos: {
			kind:      "product-api"
			name:      "photos"
			owner:     "product"
			transport: "http"
			auth:      "product-auth"
			capabilities: ["asset-metadata", "album", "share", "user-management", "jobs"]
		}
	}

	productApis: {
		immich: {
			protocol: "rest"
			basePath: "/api"
			auth:     "immich-auth"
			purpose:  "Owner bootstrap (admin sign-up, server/user onboarding), health ping, user and album management, shared links, asset upload/download, and job status."
		}
	}

	ril: capabilities: {
		inventory: {
			mode:      "read"
			authority: "read-only"
			source:    "product-api"
			evidence:  "Album, user, shared-link, and storage-usage inventory."
		}
		status: {
			mode:      "read"
			authority: "read-only"
			source:    "product-api"
			evidence:  "Server ping, job queues, and ML pipeline health."
		}
		"album-plan": {
			mode:      "plan"
			authority: "read-only"
			source:    "product-api"
			evidence:  "Draft album or share organization plan without applying changes."
		}
		"user-invite": {
			mode:             "write"
			authority:        "gated-write"
			source:           "product-api"
			requiresApproval: true
			evidence:         "Audited family-member account creation."
		}
		"share-update": {
			mode:             "write"
			authority:        "gated-write"
			source:           "product-api"
			requiresApproval: true
			evidence:         "Audited shared-link or album-permission update."
		}
	}

	setup: {
		defaultPolicy: "on_demand"
		drops: [
			{
				name:        "immich-owner-bootstrap"
				policy:      "on_demand"
				description: "Create or verify the Immich owner from StackKit admin credentials and complete server/user onboarding (realized today by the immich-owner-bootstrap setup drop)."
			},
			{
				name:        "photos-family-onboarding"
				policy:      "on_demand"
				description: "Create family member accounts and initial shared albums; record invite evidence."
			},
			{
				name:        "ente-owner-signup"
				policy:      "manual"
				description: "Open the Ente web app on the private Photos route from an enrolled device and create the first account after first start; it becomes the instance administrator. No SMTP is configured, so the owner reads one-time verification codes directly from the museum container log and saves the client recovery key. After enrollment, lock registration with stackkit use-cases configure photos --setting disable-registration=true, then generate, plan and apply. Ente keeps its end-to-end encryption keys in the client; StackKits keeps the museum database, encryption, hash, JWT and S3 credentials in local custody and offers no setup action for Ente."
			},
		]
	}

	evidence: {
		healthChecks: ["photos-route", "photos-api", "photos-owner", "photos-backup"]
		required: ["route", "auth", "backup", "owner-bootstrap", "runtime-owner", "removal"]
	}

	lifecycle: foundation.#StandardUseCaseLifecycle & {
		referenceVertical: true
		stages: setup: {
			name: "setup"
			operations: ["stackkit.setup"]
			phases: ["authorize", "configure", "verify"]
			surfaces: ["cli", "mcp", "state-console"]
			evidence: ["setup-result"]
			mutation:      true
			destructive:   false
			ownerApproval: true
		}
	}

	// The Photos pack (ADR-0056). It declares and grants nothing: the Gateway
	// admits each operation as its own catalogue row, and a server carries the
	// pack only while its applied state names this version and `immich`.
	// `productAlternatives` keeps the Immich product API, album card and
	// operations off an Ente selection; Ente has only the local `ente-vault`
	// skill. Immich Lite keeps the local Immich skill and API but not the
	// hosted album pack.
	agentSurface: {
		productAlternatives: ["immich", "immich-lite"]
		version:     "0.3.0"
		equipPolicy: "on-generate"
		lifecycleMcp: {}
		productMcps: []
		apis: [{
			id:       "immich"
			protocol: "rest"
			purpose:  "Owner bootstrap, health, albums, shares, assets, and jobs. Immich has no native product MCP."
			auth:     "immich-auth"
		}]
		skills: [{
			// The local Owner job: owner credentials and direct REST on the
			// installed kit. It is never part of the hosted pack.
			id:       "family-vault"
			audience: "product-user"
			source:   "stackkits"
			path:     "use-cases/photos/agent/family-vault/SKILL.md"
		}, {
			id:       "ente-vault"
			audience: "stack-operator"
			source:   "stackkits"
			path:     "use-cases/photos/agent/ente-vault/SKILL.md"
			alternatives: ["ente-photos"]
		}, {
			id:       "photo-albums"
			audience: "product-user"
			source:   "stackkits"
			path:     "use-cases/photos/agent/photo-albums/SKILL.md"
			surface:  "hosted"
			alternatives: ["immich"]
			operations: ["photos.albums.list", "photos.album.create"]
		}]
		// Ids, parameters and bounds are the typed app contract's, which the
		// agent adapter, the Gateway relay and the host executor each enforce.
		// Where the three bound a text differently, the schema carries the
		// tightest one. The host returns only id, albumName and assetCount
		// for albums. A list defaults to 25 rows and has no paging cursor.
		operations: [{
			id: "photos.albums.list"
			alternatives: ["immich"]
			inputSchema: {
				type:                 "object"
				additionalProperties: false
				properties: limit: {type: "integer", minimum: 1, maximum: 100}
			}
			effect: "read"
			via: kind: "adapter"
		}, {
			// Declared with the contract and referenced by no skill. It stays
			// unadmitted until its own proof.
			id: "photos.search"
			alternatives: ["immich"]
			inputSchema: {
				type:                 "object"
				additionalProperties: false
				required: ["query"]
				properties: {
					query: {type: "string", minLength: 1, maxLength: 200, pattern: "^[^\\x00-\\x1F\\x7F]*[^\\s\\x00-\\x1F\\x7F][^\\x00-\\x1F\\x7F]*$"}
					limit: {type: "integer", minimum: 1, maximum: 100}
				}
			}
			effect: "read"
			via: kind: "adapter"
		}, {
			// The Gateway files the owner's approval of the exact request as an
			// `external_write` before it dispatches.
			id: "photos.album.create"
			alternatives: ["immich"]
			inputSchema: {
				type:                 "object"
				additionalProperties: false
				required: ["name"]
				properties: name: {type: "string", minLength: 1, maxLength: 120, pattern: "^[^\\x00-\\x1F\\x7F]*[^\\s\\x00-\\x1F\\x7F][^\\x00-\\x1F\\x7F]*$"}
			}
			effect: "external_write"
			via: kind: "adapter"
		}, {
			// First steps and the Google Photos import (concept
			// "Anwendungsfall-Onboarding"). Ids, effects and parameter schemas
			// are the host contract of kombify-connect (AI Platform
			// kombify-connect README, "Google Photos import and first steps")
			// and the Gateway catalogue rows (PHOTOS_OPERATIONS); a schema
			// changed on one side alone changes its digest and the Gateway
			// refuses the call. The parameterless operations share one schema.
			id: "photos.steps"
			alternatives: ["immich"]
			inputSchema: _photosNoParameters
			effect: "read"
			via: kind: "adapter"
		}, {
			id: "photos.import.plan"
			alternatives: ["immich"]
			inputSchema: {
				type:                 "object"
				additionalProperties: false
				properties: {
					totalBytes: _photosTotalBytes
					challenge: {type: "string", pattern: _photosUUIDv4}
				}
			}
			effect: "read"
			via: kind: "adapter"
		}, {
			// The Google access never travels as a parameter: accessRef names
			// the Wallet reservation the Gateway relays.
			id: "photos.import.start"
			alternatives: ["immich"]
			inputSchema: {
				type:                 "object"
				additionalProperties: false
				required: ["fileIds", "accessRef"]
				properties: {
					fileIds: {
						type:        "array"
						minItems:    1
						maxItems:    100
						uniqueItems: true
						items: {type: "string", pattern: "^[A-Za-z0-9_-]{10,200}$"}
					}
					accessRef: {type: "string", pattern: _photosUUIDv4}
					totalBytes: _photosTotalBytes
				}
			}
			effect: "external_write"
			via: kind: "adapter"
		}, {
			id: "photos.import.status"
			alternatives: ["immich"]
			inputSchema: _photosNoParameters
			effect: "read"
			via: kind: "adapter"
		}, {
			id: "photos.import.pause"
			alternatives: ["immich"]
			inputSchema: _photosNoParameters
			effect: "external_write"
			via: kind: "adapter"
		}, {
			id: "photos.import.resume"
			alternatives: ["immich"]
			inputSchema: {
				type:                 "object"
				additionalProperties: false
				properties: accessRef: {type: "string", pattern: _photosUUIDv4}
			}
			effect: "external_write"
			via: kind: "adapter"
		}, {
			id: "photos.import.cancel"
			alternatives: ["immich"]
			inputSchema: _photosNoParameters
			effect: "external_write"
			via: kind: "adapter"
		}]
		knowledge: {
			domain: "usecase-photos"
			articles: ["immich-albums-and-api-keys"]
			securityNotes: immich: "immich-library-text-reaches-the-agent"
		}
		cliHelpers: [{
			command: "stackkit agent mcp-config"
			purpose: "Print the stackkit lifecycle MCP client connection."
		}]
		// Who uses the library, how many photos each person has, which phones
		// talk to it and which albums exist. The key opens no photo and changes
		// nothing.
		nodeAccess: {
			for edition in ["immich", "immich-lite"] {
				(edition): {
					auth: {kind: "header", headerName: "x-api-key", prefix: ""}
					credential: "scoped-key"
					grants: [{allows: "photos-overview", permissions: ["user.read", "server.statistics", "adminSession.read", "session.read", "asset.statistics", "album.read"]}]
					household: "closed"
				}
			}
		}
		configBaseline: {
			status: "omitted"
			reason: "Immich runtime is the digest-pinned selected-PaaS bundle. StackKits does not author a separate Immich configuration file."
		}
		uiModules: [{
			id:              "photos-album-artifact"
			surface:         "a2ui_card"
			moduleType:      "a2ui.artifact"
			autoPlace:       "picker_only"
			primary:         false
			titleKey: "stackkit.photos.album_artifact.title"
			dataBinding: {
				mode:           "model_free"
				source:         "connector.resource"
				mcpResourceUri: "mcp://immich/albums"
				slots: [{
					slot:      "album_name"
					fieldPath: "album.name"
					valueType: "string"
				}]
			}
		}]
	}
}
