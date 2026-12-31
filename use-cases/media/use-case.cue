// Package media defines the Media Library use case package.
//
// Under D-2026-12-16-02, Media is one consolidated Layer-3 application use
// case with Jellyfin (default) and Emby as executable primary alternatives,
// plus independently selectable Navidrome (media-music) and Audiobookshelf
// (media-audiobooks) companion workloads. Each workload runs on its own
// standard or high module profile, independently of the Core profile. Only the
// retained v2alpha1 low graph omits Media. This package does not claim the
// retired add-on's unimplemented *arr services. Jellyfin has an owner-approved
// setup action with bundled Pocket ID SSO. Emby's first-run wizard is the
// owner's own step, after which StackKits verifies the existing administrator
// and read-only /media library binding without storing an owner session.
package media

import "github.com/kombifyio/stackkits/foundation"

Package: foundation.#UseCasePackage & {
	metadata: {
		name:        "media"
		useCaseRef:  "media"
		displayName: "Media Library"
		version:     "0.1.0"
		layer:       "application"
		category:    "media"
		lifecycle:   "beta"
		description: "Private household media library and streaming intent centered on Jellyfin (default) or Emby, with optional Navidrome music and Audiobookshelf audiobook companions."
	}

	selection: {
		role: "optional"
		defaultTool: {
			moduleSlug: "jellyfin"
			role:       "primary"
			required:   true
			rationale:  "Jellyfin owns open-source video playback with owner-approved setup and Pocket ID SSO. Separately selected Navidrome and Audiobookshelf add music and audiobook libraries."
			capabilities: ["media-server", "video-stream"]
		}
		// Architecture v2 ships Emby as the second native alternative of the
		// media workload. Its first-run wizard creates the administrator
		// behind the forward-auth gate. StackKits then verifies the existing
		// administrator and libraries on demand. The default stays Jellyfin,
		// and an existing installation keeps its selection.
		alternatives: [{
			moduleSlug: "emby"
			role:       "primary"
			required:   false
			rationale:  "Emby is the alternative media server with its own native TV and mobile apps, where some client features need an Emby Premiere licence. Its first administrator is created in Emby's own first-run wizard and then verified by StackKits."
			capabilities: ["media-server", "video-stream"]
		}]
	}

	defaultRuntimeProfile: "self-hosted-media"
	runtimeProfiles: "self-hosted-media": {
		displayName: "Self-hosted Media Library"
		description: "StackKits deploys the digest-pinned selected media server (Jellyfin by default, Emby as the alternative) through the explicitly selected runtime with its own standard or high module profile, independently of the Core profile. The retained v2alpha1 low graph omits Media."
		realization: "oss"
		placementModes: ["local-only", "standard"]
		managedServerlessEligible: false
		requiresControlPlane:      false
		requiresLocalBridge:       false
		notes: [
			"Media storage is Owner-custodied. This package does not claim the removed add-on's Sonarr, Radarr, Prowlarr or Bazarr services.",
			"For Jellyfin, StackKits prepares or verifies the administrator with the jellyfin-owner-bootstrap action, finishes startup onboarding when requested and configures the bundled Pocket ID SSO plugin. Libraries, household accounts and playback stay owner-managed.",
			"For Emby, StackKits verifies the administrator the owner created in Emby's first-run wizard and the owner-custodied read-only /media folder binding with the emby-owner-bootstrap action. Owner verification stores no session, never completes the wizard and never accepts a licence. Libraries, household accounts and playback stay owner-managed.",
		]
	}

	committed: [
		{kit: "basement-kit", alternative: "jellyfin", adapter: "standalone-compose", tier: "standard"},
		{kit: "cloud-kit", alternative: "jellyfin", adapter: "standalone-compose", tier: "standard"},
	]
	journey: {
		outcome: "Open Jellyfin and play an item from the owner-custodied library in a browser or client."
		invariantData: ["Jellyfin configuration and library metadata"]
	}
	recovery: sequence: ["jellyfin/config"]
	scenarios: [{id: "SK-S1", role: "optional"}]

	computeTiers: {
		low: {
			included: false
			reason:   "Jellyfin library and transcode are not on the Basement low graph. A lite substitution is needed before inclusion."
		}
		standard: {
			included:   true
			moduleSlug: "jellyfin"
			functions: ["media-server", "video-stream"]
			load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}
			notes: ["Library waits while playback and transcode drive bursts. Catalog alternative jellyfin runs on standard and high."]
		}
		high: {
			included:   true
			moduleSlug: "jellyfin"
			functions: ["media-server", "video-stream"]
			load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}
			notes: ["Same functions as standard until a high-graph media substitution exists."]
		}
	}

	tools: jellyfin: {
		moduleSlug: "jellyfin"
		role:       "primary"
		required:   true
		rationale:  "The opt-in Jellyfin module owns the primary video library while supporting workloads are selected independently."
		capabilities: ["media-server", "video-stream"]
	}
	tools: emby: {
		moduleSlug: "emby"
		role:       "primary"
		required:   false
		rationale:  "Pinned Emby ships with its backed-up configuration volume and owner-custodied read-only library mount as its own native media workload alternative."
		capabilities: ["media-server", "video-stream"]
	}
	tools: navidrome: {
		moduleSlug: "navidrome"
		role:       "supporting"
		required:   false
		rationale:  "The separately selected media-music workload streams the owner-custodied music directory through Navidrome."
		capabilities: ["music-stream"]
	}
	tools: audiobookshelf: {
		moduleSlug: "audiobookshelf"
		role:       "supporting"
		required:   false
		rationale:  "The separately selected media-audiobooks workload owns audiobook listening and progress over the owner-custodied library."
		capabilities: ["audiobook-stream", "podcast-library"]
	}

	connectors: stackkit: {
		kind:      "stackkit"
		name:      "stackkit"
		owner:     "stackkit"
		endpoint:  "/mcp"
		transport: "streamable-http"
		auth:      "stackkit-mcp-token"
		capabilities: ["lifecycle", "setup", "evidence"]
	}

	// Only Jellyfin exposes a setup API. Emby library access uses the
	// separate account declared in nodeAccess.
	productApis: jellyfin: {
		protocol: "rest"
		basePath: "/"
		auth:     "jellyfin-auth"
		purpose:  "HTTP health, administrator bootstrap, library scan, and Pocket ID SSO configuration for Jellyfin."
	}

	setup: {
		defaultPolicy: "on_demand"
		drops: [{
			name:        "jellyfin-owner-bootstrap"
			policy:      "on_demand"
			description: "Prepare or verify the native Jellyfin administrator using private owner credentials, finish startup onboarding when requested and configure the bundled Pocket ID SSO plugin. Library, household and playback choices remain owner-managed."
		}, {
			name:        "navidrome-owner-bootstrap"
			policy:      "on_demand"
			description: "Prepare or verify the exact Navidrome administrator and its admitted read-only /music library, then request the native scan."
		}, {
			name:        "audiobookshelf-owner-bootstrap"
			policy:      "on_demand"
			description: "Prepare or verify the exact Audiobookshelf administrator, configure Pocket ID OIDC, reuse or create the admitted read-only /audiobooks library, then request the native scan."
		}, {
			// The emby alternative's first-run wizard is the owner's own step.
			// This action only verifies the administrator the owner already
			// created and the private library readiness. It never creates a
			// user, completes the wizard or accepts a licence.
			name:        "emby-owner-bootstrap"
			policy:      "on_demand"
			description: "Verify the administrator the owner created in Emby's first-run wizard and the owner-custodied read-only /media library binding. Owner verification stores no session, never completes the wizard and never accepts a licence."
		}]
	}

	// Each alternative carries its own health reference in Architecture v2.
	// The package lists both so no reader assumes the default server.
	evidence: {
		healthChecks: ["jellyfin-http", "emby-http"]
		required: ["route", "auth", "backup", "owner-bootstrap", "runtime-owner", "removal"]
	}

	lifecycle: foundation.#StandardUseCaseLifecycle & {
		stages: setup: {}
	}

	// `productAlternatives` keeps Jellyfin-specific UI modules and config
	// baseline metadata off Emby and companion-only selections. Every skill,
	// API and CLI helper declares explicit `alternatives` so only selected
	// primary or companion workloads project into `.stackkit/agent-surface.json`.
	agentSurface: {
		productAlternatives: ["jellyfin"]
		equipPolicy:         "on-generate"
		lifecycleMcp:        {}
		productMcps: []
		skills: [{
			id:           "owner-setup"
			alternatives: ["jellyfin"]
			audience:     "product-user"
			source:       "stackkits"
			path:         "use-cases/media/agent/owner-setup/SKILL.md"
		}, {
			id:           "emby-setup"
			alternatives: ["emby"]
			audience:     "product-user"
			source:       "stackkits"
			path:         "use-cases/media/agent/emby-setup/SKILL.md"
		}, {
			id:           "music-library"
			alternatives: ["navidrome"]
			audience:     "stack-operator"
			source:       "stackkits"
			path:         "use-cases/media/agent/music-library/SKILL.md"
		}, {
			id:           "audiobook-library"
			alternatives: ["audiobookshelf"]
			audience:     "stack-operator"
			source:       "stackkits"
			path:         "use-cases/media/agent/audiobook-library/SKILL.md"
		}]
		// Each REST API entry applies only while its owning workload is
		// selected. Emby owner verification is a CLI helper only.
		apis: [{
			id:           "jellyfin"
			alternatives: ["jellyfin"]
			protocol:     "rest"
			purpose:      "HTTP health, administrator bootstrap, SSO setup and library access for the jellyfin alternative only. Jellyfin has no native product MCP."
			auth:         "jellyfin-auth"
		}, {
			id:           "navidrome"
			alternatives: ["navidrome"]
			protocol:     "rest"
			purpose:      "Native administrator and library setup plus Subsonic-compatible music playback when the media-music add-on is selected. Navidrome has no native product MCP."
			auth:         "navidrome-self-auth"
		}, {
			id:           "audiobookshelf"
			alternatives: ["audiobookshelf"]
			protocol:     "rest"
			purpose:      "Native administrator and library setup, Pocket ID OIDC configuration, audiobook streaming and listening progress when the media-audiobooks add-on is selected. Audiobookshelf has no native product MCP."
			auth:         "audiobookshelf-self-auth"
		}]
		cliHelpers: [{
			alternatives: ["jellyfin"]
			command:      "stackkit setup media --credentials-file .stackkit/setup/media-owner.json --owner-approve --complete-onboarding --json"
			purpose:      "Prepare or verify the Jellyfin administrator, complete startup onboarding and bind Pocket ID SSO. Add --media-file media-import/<file> only when using the named library volume."
		}, {
			alternatives: ["emby"]
			command:      "stackkit setup media --credentials-file .stackkit/setup/media-owner.json --owner-approve --json"
			purpose:      "After completing Emby's first-run wizard on the private Media route and binding /media or a subfolder, verify the administrator and read-only library without storing credentials. Omit --complete-onboarding and --media-file."
		}, {
			alternatives: ["navidrome"]
			command:      "stackkit setup media-music --credentials-file .stackkit/setup/media-music-owner.json --owner-approve --json"
			purpose:      "Prepare or verify the Navidrome administrator and read-only /music library, then request a native scan. Omit --complete-onboarding."
		}, {
			alternatives: ["audiobookshelf"]
			command:      "stackkit setup media-audiobooks --credentials-file .stackkit/setup/media-audiobooks-owner.json --owner-approve --json"
			purpose:      "Prepare or verify the Audiobookshelf administrator, configure Pocket ID OIDC, bind /audiobooks and request a native scan. Omit --complete-onboarding."
		}, {
			alternatives: ["jellyfin", "emby", "navidrome", "audiobookshelf"]
			command:      "stackkit agent mcp-config"
			purpose:      "Print the stackkit lifecycle MCP client connection."
		}]
		nodeAccess: {
			jellyfin: {
				auth: {kind: "header", headerName: "Authorization", prefix: ""}
				credential: "restricted-account"
				grants: [{allows: "media-read", permissions: ["EnableAllFolders"]}]
				limit:     "The separate account sees the libraries, not the owner's own watch progress."
				household: "owner-shared"
			}
			emby: {
				auth: {kind: "header", headerName: "x-emby-token", prefix: ""}
				credential: "restricted-account"
				grants: [{allows: "media-read", permissions: ["EnableAllFolders"]}]
				limit:     "The separate account sees the libraries, not the owner's own watch progress."
				household: "owner-shared"
			}
			audiobookshelf: {
				auth: {kind: "header", headerName: "Authorization", prefix: "Bearer"}
				credential: "restricted-account"
				grants: [{allows: "media-read", permissions: ["accessAllLibraries", "accessAllTags", "accessExplicitContent"]}]
				limit:     "The separate account sees the libraries, not the owner's own listening progress."
				household: "owner-shared"
			}
			navidrome: {
				auth: kind: "subsonic"
				credential: "restricted-account"
				grants: [{allows: "media-read", permissions: ["library.read"]}]
				limit:     "Navidrome issues no keys and has no read-only account: the separate account could also keep playlists, favourites and shares of its own. It sees the libraries and shared playlists, not the owner's favourites."
				household: "owner-shared"
			}
		}
		configBaseline: {
			status: "omitted"
			reason: "Jellyfin runtime is the digest-pinned selected-PaaS bundle. Library volume is owner-custodied. StackKits does not author a separate Jellyfin configuration file."
		}
		uiModules: [{
			id:              "media-stage"
			surface:         "dashboard"
			moduleType:      "media.stage"
			targetDashboard: "media"
			autoPlace:       "auto_with_undo"
			primary:         true
			titleKey:        "stackkit.media.stage.title"
			dataBinding: {
				mode:   "model_free"
				source: "media.space"
				slots: [{
					slot:      "now_playing"
					fieldPath: "playback.title"
					valueType: "string"
				}]
			}
			actions: [{
				actionType:  "media.play_pause"
				labelSource: "renderer_derived"
				targetId:    "media.player"
			}]
		}, {
			id:         "media-live-card"
			surface:    "a2ui_card"
			moduleType: "a2ui.media_card"
			autoPlace:  "picker_only"
			primary:    false
			titleKey:   "stackkit.media.card.title"
			dataBinding: {
				mode:   "model_free"
				source: "media.space"
				slots: [{
					slot:      "track"
					fieldPath: "playback.title"
					valueType: "string"
				}]
			}
		}]
	}
}
