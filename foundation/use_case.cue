// Package foundation -- Use Case Package schema.
//
// A Use Case Package describes the product-facing application intent and the
// concrete runtime/API/MCP surfaces that can satisfy it. Tool modules remain
// atomic; packages compose those modules plus managed/control-plane handoffs.
package foundation

import (
	"list"
	"strings"
)

#UseCaseLayer: "application" | "platform" | "foundation"

#UseCaseLifecycle: "stable" | "beta" | "pilot" | "experimental" | "draft"

#UseCaseRole: "default" | "alternative" | "optional"

#UseCaseRuntimeRealization: "oss" | "control-plane" | "hybrid" | "external"

#UseCaseToolRole: "primary" | "supporting" | "connector" | "worker" | "database" | "bridge"

#UseCaseModuleSlug: =~"^[a-z][a-z0-9-]+$"

#UseCaseConnectorKind: "stackkit" | "home-assistant-native" | "product-api" | "external"

#UseCaseConnectorOwner: "stackkit" | "product" | "control-plane" | "external"

#UseCaseCapabilityMode: "read" | "plan" | "write" | "ops"

#UseCaseCapabilityAuthority: "read-only" | "gated-write" | "destructive"

#UseCaseLifecycleStageName: "install" | "manage" | "backup" | "upgrade" | "restore" | "drift" | "remove" | "setup"

#UseCaseLifecycleOperationID: "stackkit.init" | "stackkit.validate" | "stackkit.resolve" | "stackkit.generate" | "stackkit.plan" | "stackkit.apply" | "stackkit.verify" | "stackkit.status" | "stackkit.logs" | "stackkit.backup" | "stackkit.restore" | "stackkit.upgrade" | "stackkit.drift" | "stackkit.remove" | "stackkit.setup" | "stackkit.advanced.change-set.apply" | "stackkit.drift.reconcile.advanced"

#UseCaseLifecycleSurface: "installer" | "cli" | "mcp" | "state-console"

#UseCaseLifecycleEvidence: "resolved-plan" | "generation-receipt" | "apply-result" | "owner-observation" | "snapshot-anchor" | "restore-result" | "upgrade-result" | "drift-report" | "removal-result" | "setup-result"

#UseCaseLifecyclePhase: "resolve" | "generate" | "apply" | "verify" | "observe" | "inspect" | "snapshot" | "preflight" | "update" | "migrate" | "rollback" | "stage" | "safety-snapshot" | "activate" | "recover" | "compare" | "authorize" | "remove" | "configure"

#UseCasePackage: {
	metadata: {
		name: =~"^[a-z][a-z0-9-]+$"
		// useCaseRef joins this package to the CUE-owned product catalog. A
		// package remains product/docs input; it does not make a workload
		// executable or replace Architecture v2 runtime authority.
		useCaseRef:  category
		displayName: string
		version:     =~"^[0-9]+\\.[0-9]+\\.[0-9]+(-[a-z0-9.]+)?$"
		layer:       #UseCaseLayer
		category:    #UseCaseSlug
		lifecycle:   #UseCaseLifecycle
		description: string
	}

	selection: {
		role: #UseCaseRole
		// Draft packages may leave the default unresolved when the committed
		// catalog intentionally has no selected implementation yet.
		defaultTool?: #UseCaseToolRef
		alternatives?: [...#UseCaseToolRef] | *[]
	}
	if metadata.lifecycle != "draft" {
		selection: defaultTool: #UseCaseToolRef
	}

	defaultRuntimeProfile: =~"^[a-z][a-z0-9-]+$"
	runtimeProfiles: {
		[=~"^[a-z][a-z0-9-]+$"]: #UseCaseRuntimeProfile
		(defaultRuntimeProfile): #UseCaseRuntimeProfile
	}

	tools: [ModuleSlug=#UseCaseModuleSlug]: #UseCaseToolRef & {
		moduleSlug: ModuleSlug
	}

	_selectionIntegrity: {
		if selection.defaultTool != _|_ {
			defaultTool: [for moduleSlug, _ in tools if moduleSlug == selection.defaultTool.moduleSlug {moduleSlug}] & list.MinItems(1) & list.MaxItems(1)
		}
		alternatives: [for alternative in selection.alternatives {
			moduleSlug: alternative.moduleSlug
			matches: [for moduleSlug, _ in tools if moduleSlug == alternative.moduleSlug {moduleSlug}] & list.MinItems(1) & list.MaxItems(1)
		}]
	}

	connectors?: [=~"^[a-z][a-z0-9-]+$"]: #UseCaseConnector

	productApis?: [=~"^[a-z][a-z0-9-]+$"]: #UseCaseProductAPI

	// agentSurface is the closed handoff generate writes to
	// `.stackkit/agent-surface.json`. It does not install workloads, invent a
	// product MCP, or replace Architecture v2 delivery.
	agentSurface?: #UseCaseAgentSurfaceV2 & {
		knowledge?: domain: "usecase-\(metadata.useCaseRef)"
	}

	if agentSurface.nodeAccess != _|_ {
		_nodeAccessTools: [for alternative, _ in agentSurface.nodeAccess {
			matches: [for moduleSlug, _ in tools if moduleSlug == alternative {moduleSlug}] & list.MinItems(1) & list.MaxItems(1)
		}]
	}

	if agentSurface != _|_ && connectors != _|_ {
		_nativeConnectorsHaveProductMcps: [
			for _, connector in connectors if connector.nativeProduct {
				matches: [for mcp in agentSurface.productMcps if mcp.id == connector.name {mcp.id}] & list.MinItems(1) & list.MaxItems(1)
			},
		]
	}

	ril?: {
		capabilities: [=~"^[a-z][a-z0-9-]+$"]: #UseCaseCapability
	}

	setup?: {
		defaultPolicy: "manual" | "on_demand" | "automatic"
		drops?: [...#UseCaseSetupDrop] | *[]
	}

	evidence?: {
		healthChecks?: [...string] | *[]
		required?: [...string] | *[]
	}

	// committed names the kit × alternative × adapter × tier cells this use
	// case promises at its lifecycle (docs/USE_CASE_STANDARD.md D5). Only a
	// committed cell may ever be shown as supported; every other declared
	// combination stays unverified.
	committed?: [...#UseCaseCommittedCell]
	_committedTools: [for cell in committed {
		matches: [for slug, _ in tools if slug == cell.alternative {slug}] & list.MinItems(1) & list.MaxItems(1)
	}]

	// journey is the user outcome the acceptance run proves, and the data
	// that must be byte-identical after an isolated restore.
	journey?: #UseCaseJourney

	// recovery.sequence orders the "component/volume" restore steps so a
	// restore ends at a usable application, not at restored files.
	recovery?: sequence: [string & =~"^[a-z][a-z0-9-]*/[a-z][a-z0-9-]*$", ...string & =~"^[a-z][a-z0-9-]*/[a-z][a-z0-9-]*$"]

	// scenarios maps the use case onto canonical scenarios
	// (the private StackKit scenario catalog) with the role it plays there.
	scenarios?: [...#UseCaseScenarioRef]

	if metadata.lifecycle == "pilot" || metadata.lifecycle == "beta" || metadata.lifecycle == "stable" {
		committed: [#UseCaseCommittedCell, ...#UseCaseCommittedCell]
		journey: #UseCaseJourney
	}
	if metadata.lifecycle == "beta" || metadata.lifecycle == "stable" {
		recovery: sequence: [_, ...]
		scenarios: [#UseCaseScenarioRef, ...#UseCaseScenarioRef]
	}

	// computeTiers declares what this use case is on each kit graph.
	// It does not select the stack graph: install.computeTier does.
	// Kit computeTierGraphs remain the execution substitutions.
	// Hardware floors stay on the graph and module runtimeRequirements.
	computeTiers: {
		low:      #UseCaseComputeTierFitV2
		standard: #UseCaseComputeTierFitV2
		high:     #UseCaseComputeTierFitV2
	}

	_computeTierTools: [
		for name, fit in computeTiers
		if fit.included && fit.moduleSlug != _|_ {
			tier: name
			matches: [for slug, _ in tools if slug == fit.moduleSlug {slug}] & list.MinItems(1) & list.MaxItems(1)
		},
	]

	// lifecycle is product intent only. The referenced operation IDs remain
	// implemented by the standalone operation registry; use-case packages do
	// not implement commands, MCP handlers, or State Console behavior.
	lifecycle?: {
		referenceVertical: bool | *false
		stages: {
			install: #UseCaseLifecycleStage & {name: "install"}
			manage: #UseCaseLifecycleStage & {name: "manage"}
			backup: #UseCaseLifecycleStage & {name: "backup"}
			upgrade: #UseCaseLifecycleStage & {name: "upgrade"}
			restore: #UseCaseLifecycleStage & {name: "restore"}
			drift: #UseCaseLifecycleStage & {name: "drift"}
			remove: #UseCaseLifecycleStage & {name: "remove"}
			setup?: #UseCaseLifecycleStage & {name: "setup"}
		}
	}
}

#UseCaseLifecycleStage: {
	name: #UseCaseLifecycleStageName

	// operations are stable registry identities, never shell fragments.
	operations: [#UseCaseLifecycleOperationID, ...#UseCaseLifecycleOperationID]
	surfaces: [#UseCaseLifecycleSurface, ...#UseCaseLifecycleSurface]
	evidence: [#UseCaseLifecycleEvidence, ...#UseCaseLifecycleEvidence]
	phases: [#UseCaseLifecyclePhase, ...#UseCaseLifecyclePhase]

	mutation:      bool
	destructive:   bool
	ownerApproval: bool

	if mutation {
		ownerApproval: true
	}
	if destructive {
		mutation:      true
		ownerApproval: true
	}
}

#UseCaseRuntimeProfile: {
	displayName: string
	description: string
	realization: #UseCaseRuntimeRealization

	placementModes: [...#PlacementMode]

	managedServerlessEligible: bool | *false
	requiresControlPlane:      bool | *false
	requiresLocalBridge:       bool | *false

	notes?: [...string] | *[]
}

// #UseCaseLoadResidency is when the workload occupies the node.
// always-on contributes to base load; on-demand is ad-hoc query/session
// performance; scheduled is a bounded batch window.
#UseCaseLoadResidency: "always-on" | "on-demand" | "scheduled"

// #UseCaseLoadBaseline is the idle cost while the use case is enabled.
// none: not resident. idle-resident: process up, mostly waiting.
// active-resident: continuously working (indexers, ML, radio loops).
#UseCaseLoadBaseline: "none" | "idle-resident" | "active-resident"

// #UseCaseLoadBurst is the spike shape when someone actually uses it.
#UseCaseLoadBurst: "none" | "interactive" | "ingest" | "batch"

// #UseCaseComputeTierFitV2 is the declared product surface of this use case
// on one install.computeTier graph. Unifier reads it. Apply does not.
#UseCaseComputeTierFitV2: {
	included: bool
	if included {
		functions: [...string] & list.MinItems(1)
		load: {
			residency: #UseCaseLoadResidency
			baseline:  #UseCaseLoadBaseline
			burst:     #UseCaseLoadBurst
		}
		moduleSlug?: #UseCaseModuleSlug
		notes?: [...string] | *[]
	}
	if !included {
		reason: string
	}
}

#UseCaseToolRef: {
	moduleSlug: #UseCaseModuleSlug
	role:       #UseCaseToolRole
	required:   bool | *false
	rationale:  string
	capabilities?: [...string] | *[]
}

#UseCaseConnector: {
	kind:          #UseCaseConnectorKind
	name:          =~"^[a-z][a-z0-9-]+$"
	owner:         #UseCaseConnectorOwner
	endpoint?:     string
	transport:     string
	auth:          string
	nativeProduct: bool | *false
	capabilities?: [...string] | *[]
}

#UseCaseProductAPI: {
	protocol:  "rest" | "websocket" | "webdav" | "s3-compatible"
	basePath?: string
	auth:      string
	purpose:   string
}

#UseCaseCapability: {
	mode:             #UseCaseCapabilityMode
	authority:        #UseCaseCapabilityAuthority
	source:           "stackkit-mcp" | "product-mcp" | "product-api" | "bridge"
	requiresApproval: bool | *false
	evidence:         string
}

#UseCaseSetupDrop: {
	name:        =~"^[a-z][a-z0-9-]+$"
	policy:      "manual" | "on_demand" | "automatic"
	description: string
}

// #UseCaseAgentSurfaceV2 describes the local agent handoff and the references
// for a release-owned hosted pack. It grants no app operations or access.
#UseCaseAgentSurfaceV2: {
	// Product clients, APIs, setup helpers and UI bindings may belong to a
	// specific implementation. Skills use their own per-alternative selectors.
	productAlternatives?: [...#UseCaseModuleSlug] & list.MinItems(1) & list.UniqueItems
	version?:     =~"^(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\\.[0-9A-Za-z-]+)*)?(\\+[0-9A-Za-z-]+(\\.[0-9A-Za-z-]+)*)?$"
	equipPolicy:  "on-generate" | "on-apply" | "manual"
	lifecycleMcp: #UseCaseLifecycleMCP
	productMcps: [...#UseCaseProductMCP] | *[]
	apis: [...#UseCaseAgentAPI] | *[]
	skills: [...#UseCaseAgentSkill] | *[]
	operations: [...#UseCaseAgentOperation] | *[]
	knowledge?: #UseCaseAgentKnowledge
	clientPlugins: [...#UseCaseClientPlugin] | *[]
	cliHelpers: [...#UseCaseCLIHelper] | *[]
	configBaseline: #UseCaseConfigBaseline
	// nodeAccess is what `stackkit identity agent-link app-access` gives the
	// paired host for one installed alternative. An alternative without an
	// entry is refused as not supported.
	nodeAccess?: {[#UseCaseModuleSlug]: #UseCaseNodeAccess}
	// uiModules is additive: a use case without it keeps the same surface.
	// Each entry binds a first-party kombify UI module that is unlocked with
	// the agent surface; it grants no app operations or access.
	// Workload prerequisites apply to this package's UI set only. The
	// first-party UI module schema stays independent of installation choices.
	uiModuleRequires?: {[#UseCaseModuleSlug]: #UseCaseModuleSlug}
	uiModules?: [...#UseCaseUiModuleV1] | *[]
	_uiModuleIDsUnique: list.UniqueItems([for module in uiModules {module.id}]) & true

	if len(operations) > 0 || knowledge != _|_ || len([for skill in skills if skill.surface == "hosted" {skill.id}]) > 0 {
		version!: string
	}
	_operationIDsUnique: list.UniqueItems([for operation in operations {operation.id}]) & true
	_skillOperationRefs: [for skill in skills for operationID in skill.operations {
		[for operation in operations if operation.id == operationID {operation.id}] & list.MinItems(1)
	}]
}

// #UseCaseNodeAccess declares how the paired host signs in to one application
// on this node and what its dedicated credential may do. The credential is
// never the owner's or an administrator's password.
#UseCaseNodeAccess: {
	// subsonic: username and credential sign each request as the Subsonic
	// interface asks for it, with a salted token.
	auth: close({kind: "none"}) | close({kind: "basic"}) | close({kind: "subsonic"}) | close({
		kind:       "header"
		headerName: =~"^[A-Za-z][A-Za-z0-9-]*$"
		prefix:     "" | "Bearer" | "Token" | "ApiKey"
	})
	// credential names what StackKits issues: a key with the listed
	// permissions, a token of a separate account that has only those, or an
	// application password, which acts as the whole account.
	credential: "scoped-key" | "restricted-account" | "app-password"
	// grants are the credential's rights in the words of the question the Owner
	// confirms in the Hub: allows names one of them, permissions carry the
	// application's own names of it, exactly as requested. A right that an
	// earlier release did not have stays closed until the Owner confirms again.
	grants: [#UseCaseNodeGrant, ...#UseCaseNodeGrant]
	permissions: list.UniqueItems & [for grant in grants for permission in grant.permissions {permission}]
	if credential != "app-password" {
		permissions: list.MinItems(1)
	}
	// limit states what the application cannot narrow.
	limit?: string
	if credential == "app-password" {
		limit: string
	}
	// closed: no household member ever gets this access. owner-shared: members
	// get it for playing only while the owner shares this installation with them;
	// without that decision it is closed too.
	household: "closed" | "owner-shared"
}

#UseCaseNodeGrant: {
	// The Hub carries the sentence of each one in every language
	// (approvalFor.may in internal/identity/hub/app.js).
	allows: "photos-overview" | "files-change" | "documents-read" | "media-read" | "code-read" | "hosting-read"
	permissions: [...string & =~"^[A-Za-z][A-Za-z0-9_.:-]*$"]
}

#UseCaseLifecycleMCP: {
	ref:                  "stackkit"
	owner:                "stackkit"
	endpoint:             "/mcp"
	transport:            "streamable-http"
	auth:                 "stackkit-mcp-token"
	generateClientConfig: bool | *true
}

#UseCaseProductMCP: {
	id:                   =~"^[a-z][a-z0-9-]+$"
	owner:                "product"
	endpoint:             string
	transport:            "streamable-http" | "stdio"
	auth:                 string
	generateClientConfig: bool
	if generateClientConfig {
		reason?: string
	}
	if !generateClientConfig {
		reason: string
	}
}

#UseCaseAgentAPI: {
	alternatives?: [...#UseCaseModuleSlug] & list.MinItems(1) & list.UniqueItems
	id:       =~"^[a-z][a-z0-9-]+$"
	protocol: "rest" | "websocket" | "webdav" | "s3-compatible"
	purpose:  string
	auth:     string
}

#UseCaseAgentSkill: {
	id:       =~"^[a-z][a-z0-9-]+$"
	audience: "stack-operator" | "product-user"
	source:   "stackkits" | "product"
	path:     string
	surface:  *"local" | "hosted"
	alternatives: [...#UseCaseModuleSlug] | *[]
	operations: [...#UseCaseAgentOperationID] | *[]
	_selectorsUnique:    list.UniqueItems(alternatives) & true
	_operationIDsUnique: list.UniqueItems(operations) & true
	if surface == "hosted" {
		source:       "stackkits"
		path:         =~"^use-cases/[a-z][a-z0-9-]+/agent/[^/]+/SKILL\\.md$"
		alternatives: list.MinItems(1)
	}
}

#UseCaseAgentOperationID: =~"^[a-z][a-z0-9_-]*(\\.[a-z][a-z0-9_-]*)+$"

#UseCaseAgentOperation: {
	id: #UseCaseAgentOperationID
	alternatives: [...#UseCaseModuleSlug] & list.MinItems(1)
	_selectorsUnique: list.UniqueItems(alternatives) & true
	inputSchema: {
		type:                 "object"
		additionalProperties: false
		...
	}
	effect: "read" | "reversible_write" | "external_write" | "destructive" | "cost_bearing"
	via: {kind: "adapter"} | {
		kind:         "product-mcp"
		tool:         string & =~"^.+$"
		schemaDigest: =~"^sha256:[a-f0-9]{64}$"
	}
}

#UseCaseAgentKnowledge: {
	domain: =~"^usecase-[a-z][a-z0-9-]+$"
	articles: [...string & =~"^.+$"] | *[]
	securityNotes: [#UseCaseModuleSlug]: string & =~"^.+$"
}

#UseCaseClientPlugin: {
	client: "claude" | "codex" | "cursor" | "generic"
	kind:   "mcp-fragment" | "skill-directory"
}

#UseCaseCLIHelper: {
	// Cross-use-case helpers need the explicitly selected companion workload.
	requires?: {[#UseCaseModuleSlug]: #UseCaseModuleSlug}
	alternatives?: [...#UseCaseModuleSlug] & list.MinItems(1) & list.UniqueItems
	command: string
	purpose: string
}

#UseCaseConfigBaseline: {
	status: "declared" | "omitted"
	if status == "declared" {
		moduleInputRef: string
	}
	if status == "omitted" {
		reason: string
	}
}

// #UseCaseUiModuleV1 is the StackKit profile of kombify.capability-ui-modules.v1
// (public StackKits standards/capability-ui-modules.v1.md). Every module is a first-party
// kombify declarative UI module: plugins never ship executable UI.
#UseCaseUiModuleSurface: "dashboard" | "a2ui_card"

#UseCaseUiModuleDashboardType: "smart_home.room" | "media.stage" | "feed.alerts" | "monitoring.status" | "paperwork.household" | "ai.budgets" | "companion.omnibar" | "primitive.value" | "primitive.list" | "primitive.toggle_group" | "primitive.note" | "primitive.app_link"

#UseCaseUiModuleA2UIType: "a2ui.summary" | "a2ui.artifact" | "a2ui.status_card" | "a2ui.metric_card" | "a2ui.list_card" | "a2ui.action_card" | "a2ui.media_card" | "a2ui.device_card"

#UseCaseUiModuleType: #UseCaseUiModuleDashboardType | #UseCaseUiModuleA2UIType

#UseCaseUiModuleDashboard: "household" | "media" | "monitoring"

#UseCaseUiModuleAutoPlace: "auto_with_undo" | "picker_only"

#UseCaseUiModuleChatSurface: "companion_studio" | "floating_panel" | "mobile_companion"

#UseCaseUiModuleStatusOnlyActuator: "lock" | "alarm_control_panel" | "gate" | "garage" | "siren" | "security_panel"

#UseCaseUiModuleDefaultSize: "S" | "M" | "L" | "compact" | "wide" | "large"

#UseCaseUiModuleDataSource: "home.state" | "media.space" | "notifications.feed" | "monitoring.fleet" | "paperwork.household" | "paperwork.lists" | "ai.budgets" | "static.note" | "internal.route" | "connector.resource" | "connector.tool_read"

#UseCaseUiModuleValueType: "string" | "number" | "boolean" | "enum" | "timestamp" | "duration" | "list_item" | "status_badge"

#UseCaseUiModuleActionType: "light.toggle" | "light.brightness" | "switch.toggle" | "scene.activate" | "climate.set_temperature" | "media.play_pause" | "media.volume" | "media.announce" | "toggle.set"

// #UseCaseUiModuleReadOnlyTypes accept no actions[]: the renderer has nothing
// reversible to bind, and high-risk actuators stay status-only.
#UseCaseUiModuleReadOnlyTypes: ["primitive.value", "primitive.list", "primitive.note", "primitive.app_link", "monitoring.status", "feed.alerts", "paperwork.household", "ai.budgets", "a2ui.summary", "a2ui.artifact", "a2ui.status_card", "a2ui.metric_card", "a2ui.list_card"]

#UseCaseUiModuleID: =~"^[a-z0-9][a-z0-9._:-]{0,127}$"

#UseCaseUiModuleMessageKey: =~"^[a-z][a-z0-9._-]{1,127}$"

#UseCaseUiModuleOperationID: =~"^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$"

// Internal kombify routes only; a protocol-relative path is never internal.
#UseCaseUiModuleInternalPath: =~"^/[a-zA-Z0-9/_-]{1,200}$" & !~"^//"

#UseCaseUiModuleFieldPath: =~"^[a-zA-Z_][a-zA-Z0-9_]*(\\.[a-zA-Z_][a-zA-Z0-9_]*){0,7}$"

#UseCaseUiModuleResourceID: string & =~"^[^\\s]{1,160}$" & !="*" & !="**" & !="all" & !="ALL"

// mcpResourceUri never targets javascript:, data:, file:, or a Render/Cloud
// media-proxy path (D-2026-10-25-03).
#UseCaseUiModuleMCPResourceURI: =~"^[a-z][a-z0-9+.-]{1,31}://[^\\s<>\"{}|\\\\^`]{1,256}$" & !~"^(javascript|data|file):" & !~"(onrender\\.com|/api/media/proxy|media[-_]proxy)"

// High-risk actuators (lock, alarm, gate, garage, siren, disarm, security
// panel, door lock) are strictly status-only and never an action target.
#UseCaseUiModuleTargetID: strings.MinRunes(1) & strings.MaxRunes(160) & !~"^(lock|alarm_control_panel|alarm|cover\\.gate|gate|garage|siren|disarm|security_panel|door_lock)(\\.|:|_|-|$)"

#UseCaseUiModuleDataBinding: {
	mode:   "model_free"
	source: #UseCaseUiModuleDataSource

	// Empty binds zero resources and is never a wildcard.
	resourceIds?: [...#UseCaseUiModuleResourceID] | *[]
	resourceIds:  list.MaxItems(64)
	_resourceIDsUnique: list.UniqueItems(resourceIds) & true

	internalPath?:  #UseCaseUiModuleInternalPath
	mediaDelivery?: "none" | "direct_origin_or_signed_edge"
	mcpResourceUri?: #UseCaseUiModuleMCPResourceURI
	readOperationId?: #UseCaseUiModuleOperationID
	refreshIntervalSeconds?: int & >=15 & <=86400

	// Typed read-only mappings from the model-free payload into module slots.
	slots?: [...#UseCaseUiModuleSlotMapping] | *[]
	slots:  list.MaxItems(32)

	if source == "internal.route" {
		internalPath!: #UseCaseUiModuleInternalPath
	}
	if source == "connector.resource" || source == "connector.tool_read" {
		// A connector binding is meaningless without at least one slot.
		slots: list.MinItems(1)
	}
	if source == "connector.resource" {
		mcpResourceUri!: #UseCaseUiModuleMCPResourceURI
	}
	if source == "connector.tool_read" {
		readOperationId!: #UseCaseUiModuleOperationID
	}
}

#UseCaseUiModuleSlotMapping: {
	slot:      =~"^[a-z][a-z0-9_.-]{0,63}$"
	fieldPath: #UseCaseUiModuleFieldPath
	valueType: #UseCaseUiModuleValueType
	unit?:     =~"^[A-Za-z0-9%°/._-]{1,24}$"
	labelKey?: #UseCaseUiModuleMessageKey
	emptyBehavior?: "hide" | "dash" | "zero"
}

// Exactly one of targetId or targetFieldPath binds the reversible target.
#UseCaseUiModuleAction: {
	actionType:  #UseCaseUiModuleActionType
	labelSource: "renderer_derived"
	operationId?: #UseCaseUiModuleOperationID
} & ({
	targetId: #UseCaseUiModuleTargetID
	targetFieldPath?: _|_
} | {
	targetFieldPath: #UseCaseUiModuleFieldPath
	targetId?: _|_
})

#UseCaseUiModuleV1: {
	id:              #UseCaseUiModuleID
	surface:         #UseCaseUiModuleSurface
	moduleType:      #UseCaseUiModuleType
	targetDashboard?: #UseCaseUiModuleDashboard
	autoPlace:       #UseCaseUiModuleAutoPlace
	primary:         bool | *false
	defaultSize?:    #UseCaseUiModuleDefaultSize
	titleKey?:       #UseCaseUiModuleMessageKey
	dataBinding:     #UseCaseUiModuleDataBinding

	// Chat surfaces apply only to A2UI live cards; Dashboard modules are
	// placed on an operational dashboard instead.
	surfaces?: [...#UseCaseUiModuleChatSurface] & list.MinItems(1) & list.MaxItems(3)
	_duplicateSurfaces: [for i, chatSurface in surfaces if list.Contains(surfaces[:i], chatSurface) {chatSurface}] & list.MaxItems(0)

	// High-risk actuator classes declared status-only on this module.
	statusOnlyActuators?: [...#UseCaseUiModuleStatusOnlyActuator] & list.MaxItems(6)
	_duplicateActuators: [for i, actuator in statusOnlyActuators if list.Contains(statusOnlyActuators[:i], actuator) {actuator}] & list.MaxItems(0)

	actions?: [...#UseCaseUiModuleAction] | *[]
	actions:  list.MaxItems(16)

	if surface == "dashboard" {
		targetDashboard!: #UseCaseUiModuleDashboard
		moduleType:       #UseCaseUiModuleDashboardType
		surfaces?: _|_
	}
	if surface == "a2ui_card" {
		// A2UI live cards never own a dashboard slot.
		targetDashboard?: _|_
		moduleType:       #UseCaseUiModuleA2UIType
		autoPlace:        "picker_only"
		primary:          false
	}
	if primary {
		surface:   "dashboard"
		autoPlace: "auto_with_undo"
	}
	if moduleType == "primitive.app_link" {
		dataBinding: {
			source:       "internal.route"
			internalPath: #UseCaseUiModuleInternalPath
		}
	}
	if len([for readOnly in #UseCaseUiModuleReadOnlyTypes if readOnly == moduleType {readOnly}]) > 0 {
		actions: list.MaxItems(0)
	}
	_noWildcardResourceIDs: [for resourceID in dataBinding.resourceIds if resourceID == "*" || resourceID == "**" || resourceID == "all" || resourceID == "ALL" {resourceID}] & list.MaxItems(0)
}

#UseCaseCommittedCell: {
	kit:         "basement-kit" | "cloud-kit" | "modern-homelab"
	alternative: #UseCaseModuleSlug
	adapter:     "standalone-compose" | "coolify"
	tier:        "low" | "standard" | "high"
}

#UseCaseJourney: {
	outcome: string & =~"^.+$"
	invariantData: [string & =~"^.+$", ...string & =~"^.+$"]
}

#UseCaseScenarioRef: {
	id:   =~"^SK-S[0-9]+A?$"
	role: "default" | "optional"
}
