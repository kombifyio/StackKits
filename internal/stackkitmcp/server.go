package stackkitmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kombifyio/stackkits/internal/standaloneoperations"
)

const stateConsoleResourceURI = "ui://stackkits/state-console.html"

// App owns the StackKits MCP registration shared by stackkit-mcp and stackkit-server.
type App struct {
	opts            Options
	docs            map[string]string
	docsLower       map[string]string
	httpClient      *http.Client
	cliBinding      *cliBinaryBinding
	cliBindingError error

	discoveryOnce      sync.Once
	discoveryTools     []map[string]any
	openMCPJSONOnce    sync.Once
	openMCPJSONBytes   []byte
	openMCPPublicOnce  sync.Once
	openMCPPublicBytes []byte
}

// New creates a configured StackKits MCP app.
func New(opts Options) *App {
	opts = opts.normalized()
	docs, docsLower := loadDocsCached()
	app := &App{
		opts:       opts,
		docs:       docs,
		docsLower:  docsLower,
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
	if opts.Modes["actions"] {
		app.cliBinding, app.cliBindingError = bindCLIBinary(opts)
	}
	return app
}

// NewHTTPServer creates a hardened Streamable HTTP server. WriteTimeout stays
// disabled because MCP Streamable HTTP may keep responses open.
func NewHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
}

// Server builds a Model Context Protocol server with the configured modes.
func (a *App) Server() *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "stackkit-mcp", Version: a.opts.Version}, &mcp.ServerOptions{
		// Every cacheable result (server/discover, the list methods and
		// resources/read) is served to an authenticated caller, so a shared
		// cache must never keep it; the SDK default is "public".
		SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) { c.CacheScope = "private" },
	})
	if a.opts.Modes["docs"] {
		a.addDocs(server)
	}
	if a.opts.Modes["local"] {
		a.addLocal(server)
	}
	if a.opts.Modes["server"] {
		a.addServerTools(server, a.opts.Modes["actions"] && a.cliBinding != nil)
	}
	if a.opts.Modes["actions"] {
		a.addReadOnlyActions(server)
		if a.opts.writeEnabled() {
			a.addActions(server)
		}
	}
	if a.opts.Modes["actions"] || a.opts.Modes["server"] {
		a.addWiki(server)
		a.addCoolify(server)
	}
	return server
}

// StreamableHTTPHandler returns the stateless MCP 2026-07-28 Streamable HTTP
// handler. Each POST is served from that request alone: the SDK issues no
// Mcp-Session-Id, ignores one a client sends, and answers GET and DELETE with
// 405. Clients on older protocol versions are still served, one request at a
// time, with SDK-synthesized initialization defaults.
func (a *App) StreamableHTTPHandler() http.Handler {
	server := a.Server()
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: a.opts.JSONResponse,
	})
}

// ProtectedStreamableHTTPHandler requires the dedicated MCP token on every
// request. Without a configured token it denies every request; it never falls
// back to an open endpoint or to another credential.
//
// A request the Access Gate admitted with a Gateway-signed agent envelope is
// admitted only through the envelope verifier (AgentEnvelopes), never through
// another credential.
func (a *App) ProtectedStreamableHTTPHandler() http.Handler {
	handler := a.StreamableHTTPHandler()
	return requireAgentEnvelopeOrCredential(a.opts.AgentEnvelopes, handler, RequireMCPCredential(a.opts.MCPToken, a.opts.Agents, handler))
}

// OpenMCP returns agent-native discovery metadata for the local MCP surface.
func (a *App) OpenMCP() map[string]any {
	return map[string]any{
		"schemaVersion": "2026-06-08",
		"name":          "stackkit",
		"version":       a.opts.Version,
		"title":         "StackKits Native MCP Connector",
		"description":   "One user-facing StackKits MCP connection for CUE-governed authoring, resolution guidance, and gated same-build StackKits operations.",
		"userModel": map[string]any{
			"connectionName":   "stackkit",
			"localEntrypoint":  "stackkit-mcp stdio or loopback adapter",
			"serverEntrypoint": "stackkit-server POST /mcp",
			"appAuthority":     "embedded CUE Definition metadata; not a second production connector",
		},
		"transport": map[string]any{
			"type":      "streamable-http",
			"endpoint":  "/mcp",
			"stateless": true,
		},
		"auth": map[string]any{
			"credential":      "dedicated MCP token as Authorization: Bearer or X-StackKit-MCP-Token; the stackkit-server API key is never accepted",
			"tokenSources":    []string{"--mcp-token", MCPTokenEnv, MCPTokenFileEnv},
			"serverEndpoint":  "stackkit-server POST /mcp denies every request until an MCP token is configured",
			"loopbackAdapter": "stackkit-mcp --transport http serves without a token only on a loopback listen address",
			"writeGate":       "STACKKIT_MCP_ALLOW_WRITE=true for the shared token; a per-agent credential (HTTP bearer, or STACKKIT_MCP_AGENT_CREDENTIAL[_FILE] for a stdio attachment) instead needs the owner to approve each mutating call (stackkit agent approval approve <id>)",
		},
		"policy": map[string]any{
			"websiteSurface":          "read-only discovery only",
			"localConnectorAuthority": "same-build sibling CLI required; mutating actions additionally require write mode",
			"managedServerless":       "out-of-scope",
			"providerLifecycle":       "out-of-scope; owned by Homelab or another external executor",
		},
		"modes":           enabledModes(a.opts.Modes),
		"allowWrite":      a.opts.AllowWrite,
		"perCallApproval": a.opts.Agents != nil,
		"serverURL":       a.opts.ServerURL,
		"tools":           a.registeredTools(),
		"resources":       a.openMCPResources(),
		"prompts":         stackkitPrompts(),
		"appResources": []map[string]any{{
			"uri":                  stateConsoleResourceURI,
			"mimeType":             "text/html;profile=mcp-app",
			"description":          "StackKits State Console for local state review, planning, operation approval, and evidence",
			"steps":                []string{"workspace", "explicit-kit-configuration", "resolution-inputs", "review-and-plan", "operation-approval-and-evidence"},
			"callsToolsFromWidget": true,
			"appsSdkMetadata":      stateConsoleResourceMeta(),
		}},
	}
}

// OpenMCPPublic is what an unauthenticated GET /openmcp.json may learn: the
// connector identity, transport and credential model, never the tool,
// resource or prompt inventory of an installation.
func (a *App) OpenMCPPublic() map[string]any {
	return map[string]any{
		"schemaVersion": "2026-06-08",
		"name":          "stackkit",
		"version":       a.opts.Version,
		"title":         "StackKits Native MCP Connector",
		"transport": map[string]any{
			"type":      "streamable-http",
			"endpoint":  "/mcp",
			"stateless": true,
		},
		"auth": map[string]any{
			"credential":      "dedicated MCP token as Authorization: Bearer or X-StackKit-MCP-Token; the stackkit-server API key is never accepted",
			"tokenSources":    []string{"--mcp-token", MCPTokenEnv, MCPTokenFileEnv},
			"serverEndpoint":  "stackkit-server POST /mcp denies every request until an MCP token is configured",
			"loopbackAdapter": "stackkit-mcp --transport http serves without a token only on a loopback listen address",
			"writeGate":       "STACKKIT_MCP_ALLOW_WRITE=true for the shared token; a per-agent credential (HTTP bearer, or STACKKIT_MCP_AGENT_CREDENTIAL[_FILE] for a stdio attachment) instead needs the owner to approve each mutating call (stackkit agent approval approve <id>)",
		},
		"detail": "Present the dedicated MCP token to read the tool, resource and prompt inventory, or call server/discover and tools/list on the endpoint.",
	}
}

// OpenMCPJSONFor serves the full discovery document only to a request that
// presents the configured MCP token; every other request gets OpenMCPPublic.
func (a *App) OpenMCPJSONFor(r *http.Request) []byte {
	if !a.credentialPresented(r) {
		a.openMCPPublicOnce.Do(func() {
			raw, err := json.MarshalIndent(a.OpenMCPPublic(), "", "  ")
			if err != nil {
				a.openMCPPublicBytes = []byte("{}")
				return
			}
			a.openMCPPublicBytes = append(raw, '\n')
		})
		return bytes.Clone(a.openMCPPublicBytes)
	}
	return a.OpenMCPJSON()
}

func (a *App) credentialPresented(r *http.Request) bool {
	presented := presentedMCPToken(r)
	if mcpTokenMatches(a.opts.MCPToken, presented) {
		return true
	}
	if a.opts.Agents != nil {
		_, ok := a.opts.Agents.Authenticate(presented)
		return ok
	}
	return false
}

// OpenMCPJSON returns pretty JSON discovery metadata.
func (a *App) OpenMCPJSON() []byte {
	a.openMCPJSONOnce.Do(func() {
		raw, err := json.MarshalIndent(a.OpenMCP(), "", "  ")
		if err != nil {
			a.openMCPJSONBytes = []byte("{}")
			return
		}
		a.openMCPJSONBytes = append(raw, '\n')
	})
	return bytes.Clone(a.openMCPJSONBytes)
}

func (a *App) addDocs(server *mcp.Server) {
	mcp.AddTool(server, mcpTool("stackkit_docs_search", "Use first when unsure how StackKits works. Search the embedded docs, prompts and API notes; returns short matching snippets.", true, false, true), a.docsSearch)
	mcp.AddTool(server, mcpTool("stackkit_api_overview", "Use to see which stackkit-server HTTP endpoints exist. Lists method and path only.", true, false, true), a.apiOverview)
	mcp.AddTool(server, mcpTool("stackkit_api_endpoint", "Use after stackkit_api_overview to read one endpoint: parameters, request and response shape.", true, false, true), a.apiEndpoint)
	mcp.AddTool(server, mcpTool("stackkit_get_openapi_spec", "Use only when you need the full OpenAPI document; it is large. Prefer stackkit_api_overview and stackkit_api_endpoint.", true, false, true), a.getOpenAPISpec)
	mcp.AddTool(server, mcpTool("stackkit_application_delivery_compatibility", "Use before adopting or delivering an existing application. Returns which apps work with Coolify and standalone Compose.", true, false, true), a.applicationDeliveryCompatibility)
	mcp.AddTool(server, mcpTool("stackkit_platform_catalog", "List Layer 1/2 services, defaults, alternatives and activation requirements from the embedded StackKits release.", true, false, true), a.platformCatalog)
	mcp.AddTool(server, mcpTool("stackkit_use_case_compute_tiers", "Legacy v2alpha1 facts only. For new work use stackkit_module_profiles; there is no kit-wide compute tier.", true, false, true), a.useCaseComputeTiers)
	mcp.AddTool(server, mcpTool("stackkit_module_profiles", "Use before choosing module resource profiles. Lists each module's compute, storage and accelerator profiles; unknown axes stay unknown and nothing is recommended.", true, false, true), a.moduleProfiles)
	mcp.AddTool(server, mcpTool("stackkit_install_plan", "Use first when the user wants a new homelab. Returns the ordered, safe BaseKit install steps. Ask the user for the email address of the person who becomes the first owner; the plan shows where it goes.", true, false, true), a.installPlan)
	mcp.AddTool(server, mcpTool("stackkit_self_check_plan", "Use to check that the StackKits binaries are installed and healthy, and for recovery guidance on known failures. Returns ordered probes; runs nothing.", true, false, true), a.selfCheckPlan)
	stateConsoleTool := mcpTool("stackkit_state_console", "Use to open the visual State Console for state review, planning and approvals. Returns its metadata.", true, false, true)
	stateConsoleTool.Meta["ui"] = map[string]any{"resourceUri": stateConsoleResourceURI}
	stateConsoleTool.Meta["openai/outputTemplate"] = stateConsoleResourceURI
	stateConsoleTool.Meta["openai/toolInvocation/invoking"] = "Opening StackKits State Console"
	stateConsoleTool.Meta["openai/toolInvocation/invoked"] = "StackKits State Console opened"
	mcp.AddTool(server, stateConsoleTool, a.stateConsole)

	for uri, body := range a.docs {
		uri := uri
		body := body
		server.AddResource(&mcp.Resource{
			Name:        uri,
			Title:       resourceTitle(uri),
			URI:         "stackkit://" + uri,
			MIMEType:    mimeTypeForResource(uri),
			Size:        int64(len(body)),
			Description: "Embedded StackKits agent documentation",
			Annotations: &mcp.Annotations{Audience: []mcp.Role{mcp.Role("assistant")}, Priority: resourcePriority(uri)},
		}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: mimeTypeForResource(uri), Text: body}}}, nil
		})
	}
	consoleHTML := stateConsoleHTML()
	server.AddResource(&mcp.Resource{
		Name:        "stackkits-state-console",
		Title:       "StackKits State Console",
		URI:         stateConsoleResourceURI,
		MIMEType:    "text/html;profile=mcp-app",
		Size:        int64(len(consoleHTML)),
		Description: "MCP App for local state review, plan inspection, operation approval, and Owner evidence.",
		Meta:        stateConsoleResourceMeta(),
		Annotations: &mcp.Annotations{Audience: []mcp.Role{mcp.Role("assistant")}, Priority: 1.0},
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
			URI:      req.Params.URI,
			MIMEType: "text/html;profile=mcp-app",
			Text:     consoleHTML,
			Meta:     stateConsoleResourceMeta(),
		}}}, nil
	})
	for _, prompt := range stackkitPrompts() {
		promptName, _ := prompt["name"].(string)
		if promptName == "" {
			continue
		}
		prompt := promptName
		server.AddPrompt(&mcp.Prompt{Name: prompt, Description: "StackKits agent prompt"}, func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			return &mcp.GetPromptResult{
				Description: prompt,
				Messages: []*mcp.PromptMessage{{
					Role:    "user",
					Content: &mcp.TextContent{Text: promptText(prompt)},
				}},
			}, nil
		})
	}
}

func (a *App) addLocal(server *mcp.Server) {
	mcp.AddTool(server, mcpTool("stackkit_blueprint_profile", "List released profiles or return a portable StackBlueprint for a profile, optional workloads and setup level. Read-only.", true, false, true), a.blueprintProfile)
	mcp.AddTool(server, mcpTool("stackkit_blueprint_export", "Export portable application choices and setup preferences from the desired StackSpec as a StackBlueprint. Read-only.", true, false, true), a.blueprintExport)
	mcp.AddTool(server, mcpTool("stackkit_blueprint_gallery", "Read the local curator-signed configuration index, its age and any warning for this home's accepted choices. Listing trust does not establish local compatibility. Writes nothing.", true, false, true), a.blueprintGallery)
	mcp.AddTool(server, mcpTool("stackkit_blueprint_preview", "Use to see what a StackBlueprint and a local DeploymentBinding would change here: status and repairs per choice, the comparison with the accepted version and local changes, access effects, exact StackSpec changes, plan hash and approval digest. Writes nothing.", true, false, true), a.blueprintPreview)
	mcp.AddTool(server, mcpTool("stackkit_validate_spec", "Use to check a stack-spec.yaml for errors before planning. Changes nothing.", true, false, true), a.validateSpec)
	mcp.AddTool(server, mcpTool("stackkit_generate_preview", "Use to see whether generation would work, before generating. Writes no files.", true, false, true), a.generatePreview)
	mcp.AddTool(server, mcpTool("stackkit_compat_check", "Use to get the commands that check whether this host can run a kit. Returns the plan; runs nothing.", true, false, true), a.compatCheck)
	mcp.AddTool(server, mcpTool("stackkit_config_get", "Use to read the workspace's current stack-spec.yaml or kombination.yaml. Read-only.", true, false, true), a.configGet)
}

func (a *App) addServerTools(server *mcp.Server, nativeActions bool) {
	if nativeActions {
		return
	}
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Capacity), a.assessCapacity)
	mcp.AddTool(server, mcpTool("stackkit_status", "Use to read the node-local StackKit rollout status from stackkit-server. It is not proof the services are healthy; verify it separately. Read-only.", true, false, true), a.status)
	mcp.AddTool(server, mcpTool("stackkit_logs_list", "Use to list recent rollout runs and their outcome. Read-only.", true, false, true), a.logsList)
	mcp.AddTool(server, mcpTool("stackkit_log_get", "Use after stackkit_logs_list to read one run's log by run ID. Read-only.", true, false, true), a.logGet)

}

func (a *App) addActions(server *mcp.Server) {

	mcp.AddTool(server, mcpTool("stackkit_config_set", "Use to create the StackSpec, or to change it when you pass the current expected_spec_hash. Writes the StackSpec only; a stale hash is refused.", false, true, true), a.configSet)
	if a.cliBinding == nil {
		return
	}
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Init), a.stackkitInitV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Resolve), a.stackkitResolveV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Generate), a.stackkitGenerateV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Apply), a.stackkitApplyV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Setup), a.stackkitSetupV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Backup), a.stackkitBackupV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.BackupScheduleEnable), a.stackkitBackupScheduleEnableV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.BackupScheduleDisable), a.stackkitBackupScheduleDisableV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Restore), a.stackkitRestoreV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.RestoreAbandon), a.stackkitRestoreAbandonV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Upgrade), a.stackkitUpgradeV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Remove), a.stackkitRemoveV2)
	a.addCatalogOperationTools(server, true)
}

func (a *App) addReadOnlyActions(server *mcp.Server) {
	if a.cliBinding == nil {
		return
	}
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Validate), a.stackkitValidateV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Plan), a.stackkitPlanV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Verify), a.stackkitVerifyV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Status), a.stackkitStatusV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.BackupScheduleStatus), a.stackkitBackupScheduleStatusV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.BackupStatus), a.stackkitBackupStatusV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Logs), a.stackkitLogsV2)
	mcp.AddTool(server, operationMCPTool(standaloneoperations.Drift), a.stackkitDriftV2)
	a.addCatalogOperationTools(server, false)
}

func operationMCPTool(id standaloneoperations.ID) *mcp.Tool {
	operation, ok := standaloneoperations.Lookup(id)
	if !ok {
		panic("missing standalone operation: " + string(id))
	}
	tool := mcpTool(operation.ToolName, operation.Description, !operation.Mutation, operation.Destructive, operation.Idempotent)
	tool.Annotations.OpenWorldHint = boolPtr(operation.OpenWorld)
	return tool
}

// registeredTools lists exactly the tools Server() registers, read back over an
// in-memory MCP connection, so /openmcp.json cannot drift from registration.
// The result is computed once because the options are fixed after New.
func (a *App) registeredTools() []map[string]any {
	a.discoveryOnce.Do(func() {
		tools, err := a.listRegisteredTools()
		if err != nil {
			slog.Error("StackKits MCP discovery could not list registered tools", "error", err)
			tools = []map[string]any{}
		}
		a.discoveryTools = tools
	})
	return a.discoveryTools
}

func (a *App) listRegisteredTools() ([]map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := a.Server().Connect(ctx, serverTransport, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = serverSession.Close() }()
	client := mcp.NewClient(&mcp.Implementation{Name: "stackkit-openmcp", Version: a.opts.Version}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = clientSession.Close() }()

	// Contract metadata applies only when the native operations are registered.
	operations := map[string]standaloneoperations.Contract{}
	if a.opts.Modes["actions"] && a.cliBinding != nil {
		for _, operation := range standaloneoperations.All() {
			operations[operation.ToolName] = operation
		}
	}
	tools := []map[string]any{}
	for tool, err := range clientSession.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		definition := registeredToolDefinition(tool)
		if operation, ok := operations[tool.Name]; ok {
			definition["operation"] = operation.ID
			definition["command"] = operation.Command
			definition["ownerApproval"] = operation.OwnerApproval
		}
		tools = append(tools, definition)
	}
	return tools, nil
}

func registeredToolDefinition(tool *mcp.Tool) map[string]any {
	annotations := tool.Annotations
	if annotations == nil {
		annotations = &mcp.ToolAnnotations{}
	}
	return map[string]any{
		"name":             tool.Name,
		"widgetAccessible": tool.Meta["openai/widgetAccessible"] == true,
		"annotations": map[string]any{
			"readOnly":    annotations.ReadOnlyHint,
			"destructive": hintValue(annotations.DestructiveHint, true),
			"idempotent":  annotations.IdempotentHint,
			"openWorld":   hintValue(annotations.OpenWorldHint, true),
		},
	}
}

// hintValue applies the MCP default for an absent optional annotation hint.
func hintValue(hint *bool, absent bool) bool {
	if hint == nil {
		return absent
	}
	return *hint
}

func mcpTool(name, description string, readOnly, destructive, idempotent bool) *mcp.Tool {
	return &mcp.Tool{
		Meta:        toolMeta(name),
		Name:        name,
		Title:       strings.TrimPrefix(strings.ReplaceAll(name, "_", " "), "stackkit "),
		Description: description,
		Annotations: &mcp.ToolAnnotations{
			Title:           strings.TrimPrefix(strings.ReplaceAll(name, "_", " "), "stackkit "),
			ReadOnlyHint:    readOnly,
			DestructiveHint: boolPtr(destructive),
			IdempotentHint:  idempotent,
			OpenWorldHint:   boolPtr(false),
		},
	}
}

var stateConsoleToolNames = map[string]bool{
	"stackkit_state_console":           true,
	"stackkit_self_check_plan":         true,
	"stackkit_status":                  true,
	"stackkit_config_get":              true,
	"stackkit_init":                    true,
	"stackkit_config_set":              true,
	"stackkit_validate_spec":           true,
	"stackkit_validate":                true,
	"stackkit_generate_preview":        true,
	"stackkit_resolve":                 true,
	"stackkit_generate":                true,
	"stackkit_plan":                    true,
	"stackkit_verify":                  true,
	"stackkit_verify_plan":             true,
	"stackkit_backup":                  true,
	"stackkit_backup_status":           true,
	"stackkit_backup_schedule_enable":  true,
	"stackkit_backup_schedule_disable": true,
	"stackkit_backup_schedule_status":  true,
	"stackkit_restore":                 true,
	"stackkit_restore_abandon":         true,
	"stackkit_upgrade":                 true,
	"stackkit_remove":                  true,
	"stackkit_drift":                   true,
	"stackkit_logs":                    true,
	"stackkit_logs_list":               true,
	"stackkit_doctor":                  true,
}

func toolMeta(name string) mcp.Meta {
	if !isWidgetAccessibleTool(name) {
		return mcp.Meta{}
	}
	return mcp.Meta{"openai/widgetAccessible": true}
}

func isWidgetAccessibleTool(name string) bool {
	return stateConsoleToolNames[name]
}

func stateConsoleResourceMeta() mcp.Meta {
	return mcp.Meta{
		"ui": map[string]any{
			"prefersBorder": true,
			"csp": map[string]any{
				"connectDomains":  []string{DefaultLocalServerURL},
				"resourceDomains": []string{"https://stackkit.cc"},
			},
		},
		"openai/widgetDescription":      "Local StackKits state review, Inventory-bound planning, operation approval, and Owner evidence.",
		"openai/widgetPrefersBorder":    true,
		"openai/widgetAccessible":       true,
		"openai/resultCanProduceWidget": true,
		"openai/widgetCSP": map[string]any{
			"connect_domains":  []string{DefaultLocalServerURL},
			"resource_domains": []string{"https://stackkit.cc"},
		},
		"openai/outputTemplate": stateConsoleResourceURI,
	}
}

func boolPtr(v bool) *bool {
	return &v
}

// IsLoopbackListenAddr reports whether an HTTP listen address is loopback-only.
func IsLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = strings.TrimSpace(strings.Split(addr, ":")[0])
	}
	if host == "" {
		return false
	}
	ip := net.ParseIP(host)
	if ip != nil {
		return ip.IsLoopback()
	}
	return strings.EqualFold(host, "localhost")
}

func (a *App) openMCPResources() []map[string]any {
	resources := []map[string]any{
		{"uri": "api/openapi.v1.yaml", "mimeType": "application/yaml"},
		{"uri": "docs/agent/stackkit-mcp.md", "mimeType": "text/markdown"},
		{"uri": stateConsoleResourceURI, "mimeType": "text/html"},
	}
	for uri := range a.docs {
		if uri == "api/openapi.v1.yaml" || uri == "docs/agent/stackkit-mcp.md" {
			continue
		}
		if strings.HasSuffix(uri, ".md") && strings.Contains(uri, "agent/") {
			resources = append(resources, map[string]any{"uri": "stackkit://" + uri, "mimeType": mimeTypeForResource(uri)})
		}
	}
	return resources
}

func enabledModes(modes map[string]bool) []string {
	order := []string{"docs", "local", "server", "actions"}
	out := make([]string, 0, len(order))
	for _, mode := range order {
		if modes[mode] {
			out = append(out, mode)
		}
	}
	return out
}

func stackkitPrompts() []map[string]any {
	return []map[string]any{
		{"name": "stackkit_homelab_agent"},
		{"name": "stackkit_basekit_autonomous_rollout"},
		{"name": "stackkit_inspect_existing_rollout"},
		{"name": "stackkit_diagnose_failed_rollout"},
		{"name": "stackkit_enable_monitoring_addon"},
		{"name": "stackkit_ssh_rollout"},
	}
}
