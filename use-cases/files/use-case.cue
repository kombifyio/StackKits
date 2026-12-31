// Package files defines the File Storage / Document Management use case package.
//
// Files is a default BaseKit use case. The release path stays self-hosted and
// defaults to Cloudreve. Nextcloud supports Euro-Office on the same node.
// OpenCloud offers file-native storage. Each storage choice can add one archive.
// Paperwork binds the hosted instance until its self-hostable image is published
// (D-2026-11-13-20). The catalog marks installed choices.
package files

import "github.com/kombifyio/stackkits/foundation"

Package: foundation.#UseCasePackage & {
	metadata: {
		name:        "files"
		useCaseRef:  "files"
		displayName: "File Storage and Documents"
		version:     "0.14.0"
		layer:       "application"
		category:    "files"
		lifecycle:   "beta"
		description: "File storage, sharing, document collaboration, and document-management workflows with local, managed, and bring-your-own profiles."
	}

	selection: {
		role: "default"
		defaultTool: {
			moduleSlug: "cloudreve"
			role:       "primary"
			required:   true
			rationale:  "Cloudreve is the lightweight BaseKit default for file storage and sharing."
			capabilities: ["files", "document-storage", "file-sharing"]
		}
		alternatives: [{
			moduleSlug: "nextcloud"
			role:       "primary"
			rationale:  "Full collaboration suite with calendars, contacts and office integration."
			capabilities: ["files", "document-storage", "file-sharing", "collaboration"]
		}, {
			moduleSlug: "opencloud"
			role:       "primary"
			rationale:  "OpenCloud provides native filesystem storage, sharing and WebDAV. Choose Nextcloud for Euro-Office."
			capabilities: ["files", "document-storage", "file-sharing", "collaboration"]
		}]
	}

	defaultRuntimeProfile: "self-hosted-lightweight"
	runtimeProfiles: {
		"self-hosted-lightweight": {
			displayName: "Self-hosted Lightweight Files"
			description: "StackKit deploys Cloudreve as the default file storage and sharing app on the user's node."
			realization: "oss"
			placementModes: ["local-only", "standard"]
			managedServerlessEligible: false
			requiresControlPlane:      false
			requiresLocalBridge:       false
		}
		"kombify-managed-files": {
			displayName: "Kombify Managed Files"
			description: "Kombify operates storage, route, auth handoff, backup, sharing policy, and API wiring for the Files use case."
			realization: "control-plane"
			placementModes: ["managed-serverless"]
			managedServerlessEligible: true
			requiresControlPlane:      true
			requiresLocalBridge:       false
		}
		"kombify-managed-dms": {
			displayName: "Kombify Managed Document Management"
			description: "Kombify operates document ingestion, OCR/indexing, retention policy, search, sharing, backup, and RIL evidence for document-management workflows."
			realization: "control-plane"
			placementModes: ["managed-serverless"]
			managedServerlessEligible: true
			requiresControlPlane:      true
			requiresLocalBridge:       false
			notes: ["DMS realization may combine storage, OCR/indexing workers, and document metadata services behind the Control Plane catalog."]
		}
		"bring-your-own-storage": {
			displayName: "Bring Your Own Storage"
			description: "An existing WebDAV, S3-compatible bucket, or file service is connected as the package backend."
			realization: "external"
			placementModes: ["local-only", "standard", "managed-serverless"]
			managedServerlessEligible: true
			requiresControlPlane:      false
			requiresLocalBridge:       false
		}
	}

	committed: [
		{kit: "basement-kit", alternative: "cloudreve", adapter: "standalone-compose", tier: "standard"},
		{kit: "cloud-kit", alternative: "cloudreve", adapter: "standalone-compose", tier: "standard"},
	]
	journey: {
		outcome: "Upload, download and share a file through Cloudreve."
		invariantData: ["file bytes", "Cloudreve database with users and share links"]
	}
	recovery: sequence: ["cloudreve/data"]
	scenarios: [{id: "SK-S1", role: "optional"}]
	computeTiers: {
		low: {
			included:   true
			moduleSlug: "cloudreve"
			functions: ["files", "document-storage", "file-sharing"]
			load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}
			notes: ["Lightweight sharing. Nextcloud and OpenCloud have separate native alternatives; selecting a larger profile never changes the application."]
		}
		standard: {
			included:   true
			moduleSlug: "cloudreve"
			functions: ["files", "document-storage", "file-sharing"]
			load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}
			notes: ["Cloudreve remains the default. Choose Nextcloud and Euro-Office for collaborative editing, OpenCloud for file-native storage, or add an independent archive."]
		}
		high: {
			included:   true
			moduleSlug: "cloudreve"
			functions: ["files", "document-storage", "file-sharing"]
			load: {residency: "always-on", baseline: "idle-resident", burst: "interactive"}
			notes: ["A high profile does not add collaboration or DMS. Those need their own admitted workload and lifecycle contracts."]
		}
	}

	tools: {
		cloudreve: {
			moduleSlug: "cloudreve"
			role:       "primary"
			required:   true
			rationale:  "Lightweight default file storage and sharing implementation."
			capabilities: ["files", "document-storage", "file-sharing", "rest-api"]
		}
		nextcloud: {
			moduleSlug: "nextcloud"
			role:       "primary"
			rationale:  "Collaboration-suite alternative to Cloudreve for the same files route."
			capabilities: ["files", "document-storage", "file-sharing", "collaboration"]
		}
		opencloud: {moduleSlug: "opencloud", role: "primary", rationale: "OpenCloud provides filesystem storage, sharing and WebDAV. Euro-Office requires Nextcloud.", capabilities: ["files", "document-storage", "file-sharing", "collaboration"]}
		"euro-office": {
			moduleSlug: "euro-office"
			role:       "supporting"
			rationale:  "Browser office editing; integrates with Nextcloud through the eurooffice-nextcloud app."
			capabilities: ["office-editing"]
		}
		"paperless-ngx": {
			moduleSlug: "paperless-ngx"
			role:       "supporting"
			rationale:  "Optional document archive with OCR and full-text search."
			capabilities: ["document-ingestion", "ocr", "document-search"]
		}
		papra: {
			moduleSlug: "papra"
			role: "supporting"
			rationale: "Optional single-container archive with local storage and SQLite full-text search."
			capabilities: ["document-ingestion", "document-search"]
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
		files: {
			kind:      "product-api"
			name:      "files"
			owner:     "product"
			transport: "http"
			auth:      "product-auth"
			capabilities: ["file-list", "download", "upload", "share", "metadata"]
		}
	}

	productApis: {
		cloudreve: {
			protocol: "rest"
			basePath: "/api/v4"
			auth:     "cloudreve-auth"
			purpose:  "Owner bootstrap, health, file metadata, upload/download, and sharing policy checks."
		}
		nextcloud: {
			protocol: "rest"
			basePath: "/ocs/v2.php"
			auth:     "custodied-owner-login"
			purpose:  "Read-only owner administrator verification through Nextcloud OCS API; Euro-Office connector wiring runs through plan-bound occ setup."
		}
		"managed-dms": {
			protocol: "rest"
			basePath: "/api/documents"
			auth:     "control-plane-auth"
			purpose:  "Managed document ingestion, OCR/index evidence, search, metadata, retention, and sharing workflows."
		}
	}

	ril: capabilities: {
		inventory: {
			mode:      "read"
			authority: "read-only"
			source:    "product-api"
			evidence:  "Folder, file, document, share, and storage-quota inventory."
		}
		"document-search": {
			mode:      "read"
			authority: "read-only"
			source:    "product-api"
			evidence:  "Searchable document index results and metadata provenance."
		}
		"classification-plan": {
			mode:      "plan"
			authority: "read-only"
			source:    "product-api"
			evidence:  "Draft folder, retention, tag, or document-classification plan without applying changes."
		}
		"share-update": {
			mode:             "write"
			authority:        "gated-write"
			source:           "product-api"
			requiresApproval: true
			evidence:         "Audited share, permission, or retention-policy update."
		}
		"ingest-document": {
			mode:             "write"
			authority:        "gated-write"
			source:           "product-api"
			requiresApproval: true
			evidence:         "Audited document upload/import with OCR/index evidence when DMS is enabled."
		}
	}

	setup: {
		defaultPolicy: "on_demand"
		drops: [
			{
				name:        "cloudreve-owner-bootstrap"
				policy:      "on_demand"
				description: "Create or verify the app-local Files administrator through the pinned Cloudreve API and revoke temporary setup sessions. Storage and sharing choices remain in the application."
			},
			{
				name:        "nextcloud-owner-login"
				policy:      "on_demand"
				description: "Verify the local owner before and after configuring Pocket ID with the oidc_login connector, then verify its PKCE login redirect."
			},
			{
				name:        "nextcloud-euro-office-setup"
				policy:      "on_demand"
				description: "Install or preserve the pinned upstream eurooffice Nextcloud connector app, configure DocumentServerUrl, internal peer URLs and custodied JWT secret via stdin (never in arguments or receipts), read back non-secret settings, and run occ eurooffice:documentserver --check."
			},
			{
				name:        "document-index-bootstrap"
				policy:      "on_demand"
				description: "Verify OCR/index/search wiring for managed DMS profiles."
			},
			{
				name:        "paperless-owner-login"
				policy:      "on_demand"
				description: "Verify the existing custodied Paperless-ngx administrator through the exact applied documents add-on workload and record the plan-bound setup result."
			},
			{
				name: "papra-owner-bootstrap"
				policy: "on_demand"
				description: "Verify the Papra administrator, database and organization list. Creating the first owner requires explicit approval."
			},
		]
	}

	evidence: {
		healthChecks: ["files-route", "files-api", "files-owner", "files-backup"]
		required: ["route", "auth", "backup", "owner-bootstrap", "runtime-owner", "removal"]
	}

	lifecycle: foundation.#StandardUseCaseLifecycle & {
		stages: setup: {}
	}

	agentSurface: {
		equipPolicy: "on-generate"
		lifecycleMcp: {}
		productMcps: []
		skills: [{
			id:       "owner-setup"
			alternatives: ["cloudreve"]
			audience: "product-user"
			source:   "stackkits"
			path:     "use-cases/files/agent/owner-setup/SKILL.md"
		}, {
			id: "nextcloud-office"
			alternatives: ["nextcloud"]
			audience: "stack-operator"
			source: "stackkits"
			path: "use-cases/files/agent/nextcloud-office/SKILL.md"
		}, {
			id: "opencloud"
			alternatives: ["opencloud"]
			audience: "stack-operator"
			source: "stackkits"
			path: "use-cases/files/agent/opencloud/SKILL.md"
		}, {
			id: "paperless-setup"
			alternatives: ["paperless-ngx"]
			audience: "stack-operator"
			source: "stackkits"
			path: "use-cases/files/agent/paperless-setup/SKILL.md"
		}, {
			id: "papra-archive"
			alternatives: ["papra"]
			audience: "stack-operator"
			source: "stackkits"
			path: "use-cases/files/agent/papra-archive/SKILL.md"
		}]
		apis: [{
			id:       "cloudreve"
			alternatives: ["cloudreve"]
			protocol: "rest"
			purpose:  "Owner bootstrap, health, file metadata, upload/download, and sharing. Cloudreve has no native product MCP."
			auth:     "cloudreve-auth"
		}, {
			id: "nextcloud"
			alternatives: ["nextcloud"]
			protocol: "rest"
			purpose: "Check owner access via OCS. Verify Pocket ID sign-in and the selected editor through the applied Nextcloud container."
			auth: "custodied-owner-login"
		}, {
			id: "paperless"
			alternatives: ["paperless-ngx"]
			protocol: "rest"
			purpose: "Verify the existing Paperless-ngx administrator when its archive is selected."
			auth: "custodied-owner-login"
		}, {
			id: "papra"
			alternatives: ["papra"]
			protocol: "rest"
			purpose: "Check Papra database health, administrator access and organization visibility."
			auth: "product-auth"
		}]
		cliHelpers: [{
			command: "stackkit setup files --credentials-file .stackkit/setup/files-owner.json --owner-approve --json"
			alternatives: ["cloudreve"]
			purpose: "Set up or verify the Cloudreve owner using the private owner file."
		}, {
			command: "stackkit setup files --owner-approve --json"
			alternatives: ["nextcloud"]
			purpose: "Verify the Nextcloud administrator and Pocket ID sign-in."
		}, {
			command: "stackkit setup files-office --owner-approve --json"
			alternatives: ["euro-office"]
			requires: {files: "nextcloud"}
			purpose: "Configure the Nextcloud connector and check the connection to Euro-Office."
		}, {
			command: "stackkit setup documents --owner-approve --json"
			alternatives: ["paperless-ngx"]
			purpose: "Verify the existing Paperless-ngx administrator after apply."
		}, {
			command: "stackkit setup documents --credentials-file .stackkit/setup/documents-owner.json --owner-approve --json"
			alternatives: ["papra"]
			purpose: "Verify the Papra administrator. First registration requires explicit permission."
		}, {
			command: "stackkit agent mcp-config"
			purpose: "Print the stackkit lifecycle MCP client connection."
		}]
		nodeAccess: {
			nextcloud: {
				auth: kind: "basic"
				credential: "app-password"
				grants: [{allows: "files-change", permissions: []}]
				limit:     "Nextcloud cannot narrow an app password: it reads and changes everything the account may. It cannot confirm an administrator action."
				household: "closed"
			}
			"paperless-ngx": {
				auth: {kind: "header", headerName: "Authorization", prefix: "Token"}
				credential: "restricted-account"
				grants: [{allows: "documents-read", permissions: ["view_correspondent", "view_customfield", "view_document", "view_documenttype", "view_note", "view_storagepath", "view_tag"]}]
				limit:     "The separate account reads documents without an owner and those of the server's owners. It sees no document of another household member and not the names of tags or correspondents that belong to a person."
				household: "closed"
			}
			papra: {
				auth: {kind: "header", headerName: "Authorization", prefix: "Bearer"}
				credential: "scoped-key"
				grants: [{allows: "documents-read", permissions: ["documents:read", "organizations:read", "tags:read"]}]
				limit:     "Papra cannot narrow a key to one organization: it reads the documents and tags of every organization the owner belongs to, including ones shared with household members. It changes nothing and cannot manage members, keys or the administration."
				household: "closed"
			}
			opencloud: {
				auth: kind: "basic"
				credential: "restricted-account"
				grants: [{allows: "files-change", permissions: ["User"]}]
				limit:     "The separate account holds only OpenCloud's regular User role and no password. It reads and changes its own space and what is shared with it, not the owner's files until the owner shares them. It cannot administer users, roles or spaces."
				household: "closed"
			}
		}
		configBaseline: {
			status: "omitted"
			reason: "StackKits configures the selected file service and archive through their respective workload bundles."
		}
		uiModuleRequires: {documents: "paperless-ngx"}
		uiModules: [{
			id:              "documents-household-inbox"
			surface:         "dashboard"
			moduleType:      "paperwork.household"
			targetDashboard: "household"
			autoPlace:       "auto_with_undo"
			primary:         true
			titleKey:        "stackkit.documents.household.title"
			dataBinding: {
				mode:   "model_free"
				source: "paperwork.household"
			}
		}, {
			id:         "documents-archive-artifact"
			surface:    "a2ui_card"
			moduleType: "a2ui.artifact"
			autoPlace:  "picker_only"
			primary:    false
			titleKey:   "stackkit.documents.archive_artifact.title"
			dataBinding: {
				mode:           "model_free"
				source:         "connector.resource"
				mcpResourceUri: "mcp://paperless/documents"
				slots: [{
					slot:      "document_title"
					fieldPath: "document.title"
					valueType: "string"
				}]
			}
		}]
	}
}
