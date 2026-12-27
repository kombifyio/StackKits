package stackkitmcp

import (
	"context"
	"os"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/internal/standaloneoperations"
	"github.com/kombifyio/stackkits/internal/usecasecatalog"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type queryInput struct {
	Query string `json:"query" jsonschema:"search query"`
}

type endpointInput struct {
	Path string `json:"path" jsonschema:"HTTP path such as /api/v1/status"`
}

func (a *App) docsSearch(ctx context.Context, req *mcp.CallToolRequest, in queryInput) (*mcp.CallToolResult, any, error) {
	query := strings.ToLower(strings.TrimSpace(in.Query))
	if query == "" {
		return TextResult("query is required"), nil, nil
	}
	type hit struct {
		Path    string `json:"path"`
		Snippet string `json:"snippet"`
	}
	var hits []hit
	for path, body := range a.docs {
		lower, ok := a.docsLower[path]
		if !ok {
			lower = strings.ToLower(body)
		}
		if idx := strings.Index(lower, query); idx >= 0 {
			start := max(0, idx-120)
			end := min(len(body), idx+240)
			hits = append(hits, hit{Path: path, Snippet: strings.TrimSpace(body[start:end])})
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Path < hits[j].Path })
	return JSONResult(hits), hits, nil
}

func (a *App) apiOverview(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	endpoints := cachedOpenAPIEndpoints()
	return JSONResult(endpoints), endpoints, nil
}

func (a *App) apiEndpoint(ctx context.Context, req *mcp.CallToolRequest, in endpointInput) (*mcp.CallToolResult, any, error) {
	snippet := endpointSnippet(openAPISpec(), in.Path)
	if snippet == "" {
		return TextResult("endpoint not found in OpenAPI spec"), nil, nil
	}
	return TextResult(snippet), map[string]string{"path": in.Path, "snippet": snippet}, nil
}

func (a *App) getOpenAPISpec(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	return TextResult(openAPISpec()), nil, nil
}

func (a *App) platformCatalog(_ context.Context, _ *mcp.CallToolRequest, in struct {
	Kit string `json:"kit,omitempty"`
}) (*mcp.CallToolResult, any, error) {
	catalog, err := architecturev2.EmbeddedPlatformCatalog(in.Kit)
	if err != nil {
		return nil, nil, err
	}
	return JSONResult(catalog), catalog, nil
}

func (a *App) useCaseComputeTiers(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	wd, err := os.Getwd()
	if err != nil {
		return TextResult(err.Error()), nil, nil
	}
	root, err := usecasecatalog.DiscoverRepoRoot(wd)
	if err != nil {
		return TextResult(err.Error()), nil, nil
	}
	useCases, err := usecasecatalog.LoadUseCaseComputeTiers(root)
	if err != nil {
		return TextResult(err.Error()), nil, nil
	}
	return JSONResult(useCases), useCases, nil
}

func (a *App) moduleProfiles(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(a.opts.Version))
	if err != nil {
		return TextResult(err.Error()), nil, nil
	}
	entries, err := service.ListModuleProfileContracts()
	if err != nil {
		return TextResult(err.Error()), nil, nil
	}
	return JSONResult(entries), entries, nil
}

func (a *App) applicationDeliveryCompatibility(
	ctx context.Context,
	req *mcp.CallToolRequest,
	_ struct{},
) (*mcp.CallToolResult, any, error) {
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(a.opts.Version))
	if err != nil {
		return TextResult(err.Error()), nil, nil
	}
	entries, err := service.ListApplicationDeliveryCompatibility()
	if err != nil {
		return TextResult(err.Error()), nil, nil
	}
	return JSONResult(entries), entries, nil
}

func (a *App) installPlan(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	steps := []map[string]any{
		{"command": "stackkit version", "purpose": "require the exact candidate bundle and its packaged definitions", "mutation": false},
		{"command": "stackkit init basement-kit --api-version stackkit/v2alpha2 --catalog-defaults --non-interactive --owner-source=local --owner-email <owner-email>", "purpose": "materialize the default intent and local owner custody from embedded CUE authority; <owner-email> is the email address of the person who becomes the first owner of the homelab", "mutation": true, "requires_inputs": []string{"owner_email"}},
		{"command": "stackkit validate", "purpose": "validate desired StackSpec v2 intent only", "mutation": false},
		{"command": "stackkit generate", "purpose": "resolve, persist, and render the exact authorized ResolvedPlan", "mutation": true},
		{"command": "stackkit plan", "purpose": "preview the exact persisted plan", "mutation": false},
		{"command": "stackkit apply", "purpose": "apply only when the ResolvedPlan reports readiness", "mutation": true},
		{"command": "stackkit verify --json", "purpose": "verify the exact v2 intent, plan, manifest, receipt, owner binding, and outputs", "mutation": false},
	}
	out := map[string]any{
		"scenario": "architecture-v2-basement-rollout", "kit": "basement-kit", "source_version": stackspecmigration.SourceVersionV2Alpha2,
		"steps": steps,
		"required_inputs": []map[string]any{
			{"name": "owner_email", "placeholder": "<owner-email>", "required": true, "description": "The email address of the person who becomes the first owner of the homelab. Ask for it; a placeholder address is refused. Not needed only when the workspace already has an established owner."},
			{"name": "owner_username", "flag": "--owner-username", "required": false, "description": "Login name for that first owner; derived from the email address when omitted."},
			{"name": "owner_display_name", "flag": "--owner-display-name", "required": false, "description": "Display name of that first owner."},
		},
		"reference_vertical": map[string]any{
			"id": "family-photo-vault", "kit": "modern-homelab",
			"source_version": stackspecmigration.SourceVersionV2Alpha1,
			"init_command":   "stackkit init modern-homelab --api-version stackkit/v2alpha1 --domain <domain-base> --non-interactive --owner-source=local --owner-email <owner-email>",
			"operations":     standaloneoperations.All(),
		},
		"notes": []string{
			"Creating the homelab needs the email address of the person who becomes its first owner (owner_email, <owner-email> in the init command). Without it init stops with an error and writes no StackSpec, on every standalone init including stackkit_init.",
			"Native v2alpha2 selects every module profile and workload alternative explicitly. The older Family Photo Vault example is labeled v2alpha1 compatibility; use https://stackkit.cc/planner for native authoring.",
			"StackSpec never contains provider lifecycle, credentials, management addresses, or observed host facts.",
			"Spec validation is not generation or apply readiness; the Inventory-bound ResolvedPlan is authoritative.",
			"Do not hand-edit generated rollout artifacts.",
		},
	}
	return JSONResult(out), out, nil
}

func (a *App) selfCheckPlan(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	serverURL := firstNonEmpty(a.opts.ServerURL, DefaultLocalServerURL)
	out := map[string]any{
		"server_url":               serverURL,
		"status_purpose":           "spec-only status; resolve-required must not be treated as operational readiness",
		"troubleshooting_document": "TROUBLESHOOTING.md",
		"diagnostic_purpose":       "Shared recovery guidance, not an observed failure; preserve actual outcome status and external retryAfter.",
		"diagnostics":              actionableerror.Diagnostics(),
		"recorded_failures":        actionableerror.RecordedFailures(),
		"probes": []map[string]string{
			{"name": "cli", "command": "stackkit version"},
			{"name": "server", "command": "stackkit-server --help"},
			{"name": "mcp", "command": "stackkit-mcp --mode docs"},
			{"name": "api-health", "command": "curl -fsS " + serverURL + "/api/v1/health"},
			{"name": "api-status", "command": "curl -fsS " + serverURL + "/api/v1/status"},
			{"name": "verify", "command": "stackkit verify --json"},
		},
	}
	return JSONResult(out), out, nil
}

func (a *App) compatCheck(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	out := map[string]any{
		"command": "stackkit compat",
		"notes": []string{
			"Run on the target host before apply.",
			"Use the resulting virtualization, Docker, and disk checks as host-prerequisite evidence.",
		},
	}
	return JSONResult(out), out, nil
}
