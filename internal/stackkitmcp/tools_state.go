package stackkitmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/logging"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/internal/standaloneoperations"
	"github.com/kombifyio/stackkits/pkg/models"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type runIDInput struct {
	RunID string `json:"run_id" jsonschema:"run ID such as 20260517-120000"`
}

func (a *App) status(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	return a.serverRequest(ctx, http.MethodGet, "/api/v1/status", nil)
}

func (a *App) logsList(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	return a.serverRequest(ctx, http.MethodGet, "/api/v1/logs", nil)
}

func (a *App) logGet(ctx context.Context, req *mcp.CallToolRequest, in runIDInput) (*mcp.CallToolResult, any, error) {
	runID := strings.TrimSpace(in.RunID)
	if runID == "" {
		return TextResult("run_id is required"), nil, nil
	}
	// The run ID becomes a path segment of an authenticated request; anything
	// but a well-formed run ID could reach other stackkit-server routes.
	if !logging.IsValidRunID(runID) {
		out := errorOutput("stackkit_log_get", fmt.Errorf("run_id is not a valid run ID"))
		return errorJSONResult(out), out, nil
	}
	return a.serverRequest(ctx, http.MethodGet, "/api/v1/logs/"+url.PathEscape(runID), nil)
}

func (a *App) stateConsole(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	out := map[string]any{
		"resource": stateConsoleResourceURI,
		"steps": []string{
			"workspace-and-local-state",
			"explicit-kit-configuration",
			"inventory-and-resolution",
			"review-and-plan",
			"operation-approval-and-evidence",
		},
		"defaults": map[string]any{
			"workspace":       ".",
			"spec_path":       "stack-spec.yaml",
			"stackkit":        "basement-kit",
			"mode":            "bootstrapped",
			"context":         "local",
			"domain_strategy": "local",
			"domain":          models.DomainHomeLab,
			"compute_tier":    "standard",
		},
		"domain_options": []map[string]string{
			{"id": "local", "domain": models.DomainHomeLab},
			{"id": "managed", "domain": models.DomainKombifyMe},
			{"id": "custom", "domain": "<custom-domain>"},
		},
		"stackkits": []map[string]string{
			{"id": "basement-kit", "status": "beta"},
			{"id": "cloud-kit", "status": "beta"},
		},
		"operations":           standaloneoperations.All(),
		"config_write_enabled": a.opts.writeEnabled(),
		"cli_actions_enabled":  a.cliBinding != nil,
		"cli_binding_error": func() string {
			if a.cliBindingError != nil {
				return a.cliBindingError.Error()
			}
			return ""
		}(),
		"server_url": a.opts.ServerURL,
	}
	if a.opts.OwnerStepUpOrigin != "" {
		out["device_enrollment_url"] = a.opts.OwnerStepUpOrigin + "/api/v1/identity/home/enroll/start"
	}
	service, serviceErr := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(a.opts.Version))
	if serviceErr != nil {
		failure := errorOutput("stackkit_state_console", fmt.Errorf("load embedded Architecture v2 configuration authority: %w", serviceErr))
		return errorJSONResult(failure), failure, nil
	}
	profiles := []stackspecmigration.KitProfile{
		stackspecmigration.KitProfileBasement,
		stackspecmigration.KitProfileCloud,
		stackspecmigration.KitProfileModern,
	}
	kitContracts := make([]map[string]any, 0, len(profiles))
	for _, profile := range profiles {
		contract, contractErr := service.InitialStackSpecAuthoringContract(profile)
		if contractErr != nil {
			failure := errorOutput("stackkit_state_console", fmt.Errorf("load %s configuration contract: %w", profile, contractErr))
			return errorJSONResult(failure), failure, nil
		}
		kitContracts = append(kitContracts, map[string]any{
			"id": profile, "authoring_status": contract.Status,
			"authoring_contract_version": contract.ContractVersion,
			"required_overrides":         append([]string(nil), contract.RequiredOverrides...),
		})
	}
	out["source_version"] = stackspecmigration.SourceVersionV2Alpha1
	out["native_source_version"] = stackspecmigration.SourceVersionV2Alpha2
	out["module_profile_catalog_tool"] = "stackkit_module_profiles"
	out["planner_url"] = "https://stackkit.cc/planner"
	out["authoring_mode"] = "cue-initial-spec"
	out["steps"] = []string{
		"workspace-and-kit-profile",
		"cue-governed-configuration",
		"spec-only-validation",
		"inventory-and-resolve",
		"authorized-generation",
		"operation-approval-and-evidence",
	}
	out["defaults"] = map[string]any{
		"workspace":   ".",
		"spec_path":   "stack-spec.yaml",
		"kit_profile": string(stackspecmigration.KitProfileBasement),
		"domain_base": "",
	}
	out["domain_options"] = []map[string]string{}
	out["stackkits"] = kitContracts
	out["legacy_fields_forbidden"] = []string{"admin_email", "mode", "context", "compute_tier", "service_profile", "local_dns", "local_name"}

	result := JSONResult(out)
	result.StructuredContent = out
	result.Meta = mcp.Meta{"openai/outputTemplate": stateConsoleResourceURI}
	return result, out, nil
}

func (a *App) serverRequest(ctx context.Context, method, path string, payload any) (*mcp.CallToolResult, any, error) {
	base := strings.TrimRight(firstNonEmpty(a.opts.ServerURL, DefaultLocalServerURL), "/")
	var body io.Reader
	if payload != nil {
		raw, _ := json.Marshal(payload)
		body = bytes.NewReader(raw)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return nil, nil, err
	}
	if payload != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	if strings.TrimSpace(a.opts.APIKey) != "" {
		httpReq.Header.Set("X-API-Key", strings.TrimSpace(a.opts.APIKey))
	}
	client := a.httpClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode >= 400 {
		out := errorOutput("stackkit_server_request", fmt.Errorf("stackkit-server returned HTTP %d: %s", resp.StatusCode, logging.RedactText(strings.TrimSpace(string(raw)))))
		result := JSONResult(out)
		result.IsError = true
		return result, out, nil
	}
	var structured any
	if err := json.Unmarshal(raw, &structured); err == nil {
		structured = logging.RedactValue(structured)
		return JSONResult(structured), structured, nil
	}
	redacted := logging.RedactText(string(raw))
	return TextResult(redacted), redacted, nil
}
