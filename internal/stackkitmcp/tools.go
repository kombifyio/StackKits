package stackkitmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/internal/mcpagents"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/config"
	cuepkg "github.com/kombifyio/stackkits/internal/cue"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/logging"
	"github.com/kombifyio/stackkits/internal/stackspecadmission"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/internal/standaloneoperations"
	"github.com/kombifyio/stackkits/internal/usecasecatalog"
	"github.com/kombifyio/stackkits/pkg/models"
	"gopkg.in/yaml.v3"
)

const maxMCPActionDuration = 14*time.Minute + 30*time.Second

type queryInput struct {
	Query string `json:"query" jsonschema:"search query"`
}

type endpointInput struct {
	Path string `json:"path" jsonschema:"HTTP path such as /api/v1/status"`
}

type specPathInput struct {
	SpecPath string `json:"spec_path,omitempty" jsonschema:"path to stack-spec.yaml"`
	BaseDir  string `json:"base_dir,omitempty" jsonschema:"workspace or kit catalog root"`
}

type verifyInput struct {
	HTTP   bool `json:"http,omitempty"`
	Strict bool `json:"strict,omitempty"`
}

type runIDInput struct {
	RunID string `json:"run_id" jsonschema:"run ID such as 20260517-120000"`
}

type stackkitCommandInput struct {
	BaseDir        string            `json:"base_dir,omitempty" jsonschema:"workspace directory"`
	SpecPath       string            `json:"spec_path,omitempty" jsonschema:"stack spec path"`
	CorrelationID  string            `json:"correlation_id,omitempty" jsonschema:"validated caller correlation ID recorded in local evidence"`
	TimeoutSeconds int               `json:"timeout_seconds,omitempty" jsonschema:"command timeout capped at 870 seconds"`
	ExtraEnv       map[string]string `json:"extra_env,omitempty" jsonschema:"additional environment variables"`
}

// architectureV2CommandInput intentionally excludes environment injection and
// all legacy host/topology fields. Inventory and execution-channel selection
// are separate governed inputs, never MCP convenience flags.
type architectureV2CommandInput struct {
	BaseDir        string `json:"base_dir,omitempty" jsonschema:"workspace directory"`
	SpecPath       string `json:"spec_path,omitempty" jsonschema:"canonical StackSpec v2 path"`
	CorrelationID  string `json:"correlation_id,omitempty" jsonschema:"validated caller correlation ID recorded in local evidence"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" jsonschema:"command timeout capped at 870 seconds"`
}

type architectureV2VerifyInput struct {
	architectureV2CommandInput
	HTTP    bool `json:"http,omitempty" jsonschema:"probe verified Access routes from this verifier host"`
	Offline bool `json:"offline,omitempty" jsonschema:"verify cached release receipts and attestations without network access"`
}

type architectureV2StatusInput struct {
	architectureV2CommandInput
	HTTP bool `json:"http,omitempty" jsonschema:"probe verified Access routes from this verifier host"`
}

func (in architectureV2CommandInput) commandInput() stackkitCommandInput {
	return stackkitCommandInput{BaseDir: in.BaseDir, SpecPath: in.SpecPath, CorrelationID: in.CorrelationID, TimeoutSeconds: in.TimeoutSeconds}
}

type architectureV2InitInput struct {
	architectureV2CommandInput
	APIVersion            string                                          `json:"api_version" jsonschema:"stackkit/v2alpha2 for module-local intent; stackkit/v2alpha1 for explicit legacy compatibility"`
	KitProfile            string                                          `json:"kit_profile" jsonschema:"canonical StackKit profile"`
	Name                  string                                          `json:"name,omitempty" jsonschema:"deployment contract ID"`
	DomainBase            string                                          `json:"domain_base,omitempty" jsonschema:"CUE-governed network.domain.base override when required"`
	OperationConfirmation string                                          `json:"operation_confirmation" jsonschema:"exact registered operation ID stackkit.init"`
	OwnerApproved         bool                                            `json:"owner_approved" jsonschema:"explicit local Owner approval"`
	ModuleProfiles        map[string]architecturev2.ModuleProfileOverride `json:"module_profiles,omitempty" jsonschema:"explicit profiles keyed by selected module ID"`
	UseCases              []string                                        `json:"use_cases,omitempty" jsonschema:"selected optional use-case IDs"`
	DataCapacityDemands   map[string]architecturev2.DataCapacityIntent    `json:"data_capacity,omitempty" jsonschema:"explicit new-data budget inputs per selected data binding; CUE computes the requirement"`
	PlatformServices      map[string]string                               `json:"platform_services,omitempty" jsonschema:"service to installable option ID from stackkit_platform_catalog; reach and VPN require separate activation"`
	UseCaseAlternatives   map[string]string                               `json:"use_case_alternatives,omitempty" jsonschema:"explicit alternative for every selected and required use case"`
	Platform              string                                          `json:"platform,omitempty" jsonschema:"declared workload runtime adapter"`
	OwnerEmail            string                                          `json:"owner_email,omitempty" jsonschema:"email address of the person who becomes the first owner of the homelab; required on a fresh workspace, optional only when this workspace already has an established owner"`
	OwnerUsername         string                                          `json:"owner_username,omitempty" jsonschema:"login name for that first owner; derived from the email address when omitted"`
	OwnerDisplayName      string                                          `json:"owner_display_name,omitempty" jsonschema:"display name of that first owner; optional"`
}

type architectureV2ResolveInput struct {
	architectureV2CommandInput
	InventoryPath         string `json:"inventory_path" jsonschema:"path to observed Inventory owned outside StackSpec"`
	OperationConfirmation string `json:"operation_confirmation" jsonschema:"exact registered operation ID stackkit.resolve"`
	OwnerApproved         bool   `json:"owner_approved" jsonschema:"explicit local Owner approval"`
}

type architectureV2ApplyInput struct {
	architectureV2CommandInput
	AutoApprove           bool   `json:"auto_approve,omitempty"`
	OperationConfirmation string `json:"operation_confirmation" jsonschema:"exact registered operation ID stackkit.apply"`
	OwnerApproved         bool   `json:"owner_approved" jsonschema:"explicit local Owner approval"`
}

type architectureV2MutationInput struct {
	architectureV2CommandInput
	OperationConfirmation string `json:"operation_confirmation" jsonschema:"exact registered operation ID"`
	OwnerApproved         bool   `json:"owner_approved" jsonschema:"explicit local Owner approval"`
}

type backupOperationInput struct {
	architectureV2MutationInput
	OperationID string `json:"operation_id,omitempty" jsonschema:"stable idempotency key for the snapshot"`
}

type setupOperationInput struct {
	architectureV2MutationInput
	WorkloadRef        string `json:"workload_ref" jsonschema:"exact applied workload ref with a Plan-declared native setup action, including photos and smart-home on standalone-compose"`
	CredentialsFile    string `json:"credentials_file,omitempty" jsonschema:"workspace-relative private credential JSON path; never pass credentials in MCP arguments"`
	OperationID        string `json:"operation_id,omitempty" jsonschema:"optional pending setup operation to resume"`
	CompleteOnboarding bool   `json:"complete_onboarding" jsonschema:"explicit approval to complete app user and administrator onboarding"`
}

type restoreOperationInput struct {
	architectureV2MutationInput
	SnapshotAnchorID string `json:"snapshot_anchor_id" jsonschema:"owner-signed snapshot anchor ID"`
	OperationID      string `json:"operation_id,omitempty" jsonschema:"stable idempotency key for the staged restore"`
}

type restoreAbandonOperationInput struct {
	architectureV2MutationInput
	OperationID string `json:"operation_id" jsonschema:"exact pending or staged restore operation ID"`
}

type upgradeOperationInput struct {
	architectureV2MutationInput
	Target string `json:"target,omitempty" jsonschema:"latest, vX.Y.Z, or channel:stable|beta|edge"`
}

type removeOperationInput struct {
	architectureV2MutationInput
	WorkloadRef     string `json:"workload_ref" jsonschema:"exact ResolvedPlan workload ref to remove"`
	DeleteData      bool   `json:"delete_data,omitempty" jsonschema:"explicitly delete the workload's owned data volumes; omitted or false retains data; requires local Owner approval"`
	DecisionReceipt string `json:"decision_receipt,omitempty" jsonschema:"compact decision receipt (JWS) that carries the Owner's confirmation of this exact removal; required with delete_data and refused without it"`
}

type configSetInput struct {
	BaseDir               string `json:"base_dir,omitempty" jsonschema:"workspace directory"`
	SpecPath              string `json:"spec_path,omitempty" jsonschema:"target stack spec path"`
	YAML                  string `json:"yaml" jsonschema:"complete StackSpec v2 content"`
	ExpectedSpecHash      string `json:"expected_spec_hash,omitempty" jsonschema:"exact current CUE-normalized sha256 spec hash required when replacing existing intent"`
	OperationConfirmation string `json:"operation_confirmation" jsonschema:"exact operation ID stackkit.config.set"`
	OwnerApproved         bool   `json:"owner_approved" jsonschema:"explicit local Owner approval"`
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
		{"command": "stackkit init basement-kit --api-version stackkit/v2alpha2 --use-case-alternative basement-core=standalone --module-compute-profile stackkits-basement-core-runtime=standard --non-interactive --owner-source=local --owner-email <owner-email>", "purpose": "materialize explicit module-local intent and local owner custody from embedded CUE authority; <owner-email> is the email address of the person who becomes the first owner of the homelab", "mutation": true, "requires_inputs": []string{"owner_email"}},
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

func (a *App) validateSpec(ctx context.Context, req *mcp.CallToolRequest, in specPathInput) (*mcp.CallToolResult, any, error) {
	baseDir, err := a.workspaceDir(in.BaseDir)
	if err != nil {
		out := map[string]any{"valid": false, "error": err.Error()}
		return JSONResult(out), out, nil
	}
	specPath := firstNonEmpty(in.SpecPath, config.GetDefaultSpecPath())
	loader := config.NewLoader(baseDir)
	loaded, err := loader.ReadStackSpecDocument(specPath)
	if err != nil {
		out := map[string]any{"valid": false, "error": err.Error()}
		return JSONResult(out), out, nil
	}
	if loaded.Document.Version.IsV2() {
		service, serviceErr := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(a.opts.Version))
		if serviceErr != nil {
			out := map[string]any{"valid": false, "error": serviceErr.Error()}
			return JSONResult(out), out, nil
		}
		validation, validationErr := service.ValidateStackSpec(loaded.Document.Raw)
		if validationErr != nil {
			out := map[string]any{"valid": false, "source_version": loaded.Document.Version, "error": validationErr.Error()}
			return JSONResult(out), out, nil
		}
		out := map[string]any{
			"valid": true, "source_version": loaded.Document.Version,
			"stackkit": validation.KitProfile, "spec_hash": validation.SpecHash,
			"spec_accepted": true, "validation_scope": "spec-only",
		}
		return JSONResult(out), out, nil
	}
	spec, err := loader.LoadLegacyStackSpec(specPath)
	if err != nil {
		out := map[string]any{"valid": false, "source_version": loaded.Document.Version, "error": err.Error()}
		return JSONResult(out), out, nil
	}
	result, err := cuepkg.NewValidator(baseDir).ValidateSpec(spec)
	if err != nil {
		out := map[string]any{"valid": false, "source_version": loaded.Document.Version, "error": err.Error(), "stackkit": spec.StackKit}
		return JSONResult(out), out, nil
	}
	out := map[string]any{
		"valid": result.Valid, "errors": result.Errors, "warnings": result.Warnings,
		"source_version": loaded.Document.Version, "stackkit": spec.StackKit,
		"operational":        !stackspecadmission.RejectOperationalV1(a.opts.Version),
		"migration_required": stackspecadmission.RejectOperationalV1(a.opts.Version),
		"validation_scope":   "legacy-read-only",
	}
	return JSONResult(out), out, nil
}

func (a *App) generatePreview(ctx context.Context, req *mcp.CallToolRequest, in specPathInput) (*mcp.CallToolResult, any, error) {
	baseDir, err := a.workspaceDir(in.BaseDir)
	if err != nil {
		out := map[string]any{"dry_run": true, "writes": false, "ready": false, "error": err.Error()}
		return JSONResult(out), out, nil
	}
	specPath := firstNonEmpty(in.SpecPath, config.GetDefaultSpecPath())
	loader := config.NewLoader(baseDir)
	out := map[string]any{
		"dry_run": true,
		"writes":  false,
	}
	loaded, err := loader.ReadStackSpecDocument(specPath)
	if err != nil {
		out["ready"] = false
		out["error"] = err.Error()
		return JSONResult(out), out, nil
	}
	if loaded.Document.Version.IsV2() {
		service, serviceErr := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(a.opts.Version))
		if serviceErr != nil {
			out["ready"], out["error"] = false, serviceErr.Error()
			return JSONResult(out), out, nil
		}
		validation, validationErr := service.ValidateStackSpec(loaded.Document.Raw)
		if validationErr != nil {
			out["ready"], out["error"] = false, validationErr.Error()
			return JSONResult(out), out, nil
		}
		out["ready"] = false
		out["spec_valid"] = true
		out["source_version"] = loaded.Document.Version
		out["stackkit"] = validation.KitProfile
		out["spec_hash"] = validation.SpecHash
		out["generation_status"] = "resolve-required"
		out["reason"] = "generation readiness requires a canonical ResolvedPlan bound to observed Inventory; spec-only validation cannot claim readiness"
		out["commands"] = []string{"stackkit validate", "stackkit resolve --inventory <inventory-file>", "stackkit generate"}
		return JSONResult(out), out, nil
	}
	out["ready"] = false
	out["source_version"] = loaded.Document.Version
	out["migration_required"] = true
	out["error"] = "StackSpec v1 is read-only migration input on the native v2 line"
	out["commands"] = []string{"stackkit migrate --complete-with <explicit-v2> --spec-output <stack-spec-v2.json>"}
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

func (a *App) status(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	return a.serverRequest(ctx, http.MethodGet, "/api/v1/status", nil)
}

func (a *App) verify(ctx context.Context, req *mcp.CallToolRequest, in verifyInput) (*mcp.CallToolResult, any, error) {
	return a.serverRequest(ctx, http.MethodPost, "/api/v1/verify", in)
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

func (a *App) doctor(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	return a.serverRequest(ctx, http.MethodPost, "/api/v1/doctor", map[string]any{})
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
	if stackspecadmission.RejectOperationalV1(a.opts.Version) {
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
	}
	result := JSONResult(out)
	result.StructuredContent = out
	result.Meta = mcp.Meta{"openai/outputTemplate": stateConsoleResourceURI}
	return result, out, nil
}

func (a *App) configGet(ctx context.Context, req *mcp.CallToolRequest, in specPathInput) (*mcp.CallToolResult, any, error) {
	baseDir, err := a.workspaceDir(in.BaseDir)
	if err != nil {
		out := errorOutput("stackkit_config_get", err)
		return errorJSONResult(out), out, nil
	}
	specPath := firstNonEmpty(in.SpecPath, config.GetDefaultSpecPath())
	fullPath, displayPath, err := resolveStackSpecReadPath(baseDir, specPath)
	if err != nil {
		out := errorOutput("stackkit_config_get", err)
		return errorJSONResult(out), out, nil
	}
	raw, err := os.ReadFile(fullPath)
	if err != nil {
		out := errorOutput("stackkit_config_get", err)
		return errorJSONResult(out), out, nil
	}
	document, err := stackspecmigration.Read(raw)
	if err != nil {
		out := errorOutput("stackkit_config_get", fmt.Errorf("classify StackSpec: %w", err))
		return errorJSONResult(out), out, nil
	}
	if document.Version == stackspecmigration.SourceVersionV1 && stackspecadmission.RejectOperationalV1(a.opts.Version) {
		_, report, _ := stackspecmigration.MigrateDocument(document, stackspecmigration.Options{})
		out := map[string]any{
			"base_dir":           baseDir,
			"path":               displayPath,
			"source_version":     document.Version,
			"operational":        false,
			"migration_required": true,
			"validation_scope":   "legacy-read-only",
			"migration_input":    string(raw),
			"migration_report":   report,
		}
		return JSONResult(out), out, nil
	}
	var parsed any
	specHash := ""
	if document.Version.IsV2() {
		validation, canonical, validationErr := validateCanonicalStackSpecV2(string(raw), a.opts.Version)
		if validationErr != nil {
			out := errorOutput("stackkit_config_get", validationErr)
			out["validation"] = validation
			return errorJSONResult(out), out, nil
		}
		if err := json.Unmarshal(canonical, &parsed); err != nil {
			out := errorOutput("stackkit_config_get", fmt.Errorf("decode canonical StackSpec v2: %w", err))
			return errorJSONResult(out), out, nil
		}
		raw = canonical
		specHash, _ = validation["spec_hash"].(string)
	} else if err := yaml.Unmarshal(raw, &parsed); err != nil {
		out := errorOutput("stackkit_config_get", fmt.Errorf("decode StackSpec v1: %w", err))
		return errorJSONResult(out), out, nil
	}
	out := map[string]any{
		"base_dir":       baseDir,
		"path":           displayPath,
		"yaml":           string(raw),
		"parsed":         parsed,
		"source_version": document.Version,
	}
	if specHash != "" {
		out["spec_hash"] = specHash
		out["validation_scope"] = "spec-only"
	}
	return JSONResult(out), out, nil
}

func (a *App) configSet(ctx context.Context, req *mcp.CallToolRequest, in configSetInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.YAML) == "" {
		out := errorOutput("stackkit_config_set", fmt.Errorf("yaml is required"))
		return errorJSONResult(out), out, nil
	}
	if _, denial := a.admitMutation(ctx, "stackkit_config_set", "stackkit.config.set", in.OperationConfirmation, in.OwnerApproved,
		"config set "+in.SpecPath, in.BaseDir, in.SpecPath, in.ExpectedSpecHash, in.YAML); denial != nil {
		return errorJSONResult(denial), denial, nil
	}
	baseDir, err := a.workspaceDir(in.BaseDir)
	if err != nil {
		out := errorOutput("stackkit_config_set", err)
		return errorJSONResult(out), out, nil
	}
	validation, canonical, err := validateCanonicalStackSpecV2(in.YAML, a.opts.Version)
	if err != nil {
		out := errorOutput("stackkit_config_set", err)
		out["validation"] = validation
		return errorJSONResult(out), out, nil
	}
	specPath := firstNonEmpty(in.SpecPath, config.GetDefaultSpecPath())
	fullPath, err := resolveWorkspacePath(baseDir, specPath)
	if err != nil {
		out := errorOutput("stackkit_config_set", err)
		return errorJSONResult(out), out, nil
	}
	result, err := stackspecintent.Persist(stackspecintent.Request{
		WorkspaceRoot: baseDir, SpecPath: fullPath, Candidate: canonical,
		ExpectedSpecHash: in.ExpectedSpecHash, BuildVersion: a.opts.Version,
	})
	if err != nil {
		out := errorOutput("stackkit_config_set", err)
		out["validation"] = validation
		var storeErr *stackspecintent.Error
		if errors.As(err, &storeErr) {
			out["reason"] = string(storeErr.Code)
			if storeErr.CurrentSpecHash != "" {
				out["current_spec_hash"] = storeErr.CurrentSpecHash
			}
			if storeErr.CandidateSpecHash != "" {
				out["spec_hash"] = storeErr.CandidateSpecHash
			}
		}
		return errorJSONResult(out), out, nil
	}
	out := map[string]any{
		"tool":       "stackkit_config_set",
		"success":    true,
		"base_dir":   baseDir,
		"path":       specPath,
		"validation": validation,
		"spec_hash":  result.SpecHash,
		"outcome":    string(result.Outcome),
	}
	if result.PreviousSpecHash != "" {
		out["previous_spec_hash"] = result.PreviousSpecHash
	}
	return JSONResult(out), out, nil
}

func validateCanonicalStackSpecV2(raw, buildVersion string) (map[string]any, []byte, error) {
	document, err := stackspecmigration.Read([]byte(raw))
	if err != nil {
		return map[string]any{"valid": false}, nil, fmt.Errorf("classify StackSpec: %w", err)
	}
	if !document.Version.IsV2() || document.V2 == nil {
		return map[string]any{
			"valid":          false,
			"source_version": document.Version,
		}, nil, fmt.Errorf("stackkit_config_set accepts canonical StackSpec v2 only; migrate v1 explicitly first")
	}
	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(buildVersion))
	if err != nil {
		return map[string]any{"valid": false}, nil, err
	}
	result, err := service.ValidateStackSpec(document.Raw)
	if err != nil {
		return map[string]any{"valid": false, "stackkit": document.V2.KitProfile}, nil, err
	}
	return map[string]any{
		"valid":            true,
		"source_version":   document.Version,
		"stackkit":         result.KitProfile,
		"spec_hash":        result.SpecHash,
		"validation_scope": "spec-only",
	}, append([]byte(nil), result.CanonicalStackSpec...), nil
}

func (a *App) stackkitInitV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2InitInput) (*mcp.CallToolResult, any, error) {
	if in.APIVersion != stackspecmigration.APIVersionV2Alpha1 && in.APIVersion != stackspecmigration.APIVersionV2Alpha2 {
		out := errorOutput("stackkit_init", fmt.Errorf("an explicit supported api_version is required"))
		return errorJSONResult(out), out, nil
	}
	kit := strings.TrimSpace(in.KitProfile)
	if kit == "" {
		out := errorOutput("stackkit_init", fmt.Errorf("kit_profile is required for native Architecture v2 authoring"))
		return errorJSONResult(out), out, nil
	}
	// A fresh workspace has no owner to resume from. Name the missing input
	// before the command starts, using the command's own owner resolution.
	baseDir, err := a.workspaceDir(in.BaseDir)
	if err != nil {
		out := errorOutput("stackkit_init", err)
		return errorJSONResult(out), out, nil
	}
	ownerEmail, _, _ := localevidence.ResumeOwnerIdentity(baseDir, in.OwnerEmail, in.OwnerUsername, in.OwnerDisplayName)
	if ownerEmail == "" || localevidence.IsPlaceholderOwnerEmail(ownerEmail) {
		out := errorOutput("stackkit_init", fmt.Errorf("owner_email is required: this workspace has no established owner, so give the email address of the person who becomes the first owner of the homelab; a placeholder address is refused"))
		out["missing_input"] = "owner_email"
		return errorJSONResult(out), out, nil
	}
	args := []string{"init", kit, "--api-version", in.APIVersion, "--non-interactive", "--owner-source=local"}
	args = appendOptionalValueFlag(args, "--owner-email", in.OwnerEmail)
	args = appendOptionalValueFlag(args, "--owner-username", in.OwnerUsername)
	args = appendOptionalValueFlag(args, "--owner-display-name", in.OwnerDisplayName)
	args = appendOptionalFlag(args, "--name", in.Name)
	args = appendOptionalFlag(args, "--domain", in.DomainBase)
	args = appendOptionalFlag(args, "--platform", in.Platform)
	for _, id := range in.UseCases {
		args = append(args, "--use-case", id)
	}
	for _, id := range sortedProfileKeys(in.PlatformServices) {
		args = append(args, "--platform-service", id+"="+in.PlatformServices[id])
	}
	for _, id := range sortedProfileKeys(in.UseCaseAlternatives) {
		args = append(args, "--use-case-alternative", id+"="+in.UseCaseAlternatives[id])
	}
	for _, id := range sortedProfileKeys(in.DataCapacityDemands) {
		budget, err := json.Marshal(in.DataCapacityDemands[id])
		if err != nil {
			out := errorOutput("stackkit_init", err)
			return errorJSONResult(out), out, nil
		}
		args = append(args, "--data-capacity", id+"="+string(budget))
	}
	for _, id := range sortedProfileKeys(in.ModuleProfiles) {
		profile := in.ModuleProfiles[id]
		args = appendOptionalFlag(args, "--module-compute-profile", profileFlagValue(id, profile.ComputeProfile))
		args = appendOptionalFlag(args, "--module-storage-profile", profileFlagValue(id, profile.StorageProfile))
		args = appendOptionalFlag(args, "--module-accelerator-profile", profileFlagValue(id, profile.AcceleratorProfile))
	}
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Init, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func sortedProfileKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func profileFlagValue(moduleID, profile string) string {
	if strings.TrimSpace(profile) == "" {
		return ""
	}
	return moduleID + "=" + profile
}

func (a *App) stackkitGenerateV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2MutationInput) (*mcp.CallToolResult, any, error) {
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Generate, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), []string{"generate"}, nil)
}

func (a *App) stackkitResolveV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2ResolveInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.InventoryPath) == "" {
		out := errorOutput("stackkit_resolve", fmt.Errorf("inventory_path is required; native resolution never invents observed host facts"))
		return errorJSONResult(out), out, nil
	}
	args := []string{"resolve"}
	args = appendOptionalFlag(args, "--inventory", in.InventoryPath)
	args = append(args, "--output", "deploy/.stackkit/resolved-plan.json")
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Resolve, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitPlanV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2CommandInput) (*mcp.CallToolResult, any, error) {
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.Plan, in.commandInput(), nil, nil)
}

func (a *App) stackkitApplyV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2ApplyInput) (*mcp.CallToolResult, any, error) {
	args := []string{"apply", "--json"}
	if in.AutoApprove {
		args = append(args, "--auto-approve")
	}
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Apply, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitVerifyV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2VerifyInput) (*mcp.CallToolResult, any, error) {
	args := []string{"verify", "--json"}
	if in.HTTP {
		args = append(args, "--http")
	}
	if in.Offline {
		args = append(args, "--offline")
	}
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.Verify, in.commandInput(), args, nil)
}

func (a *App) stackkitValidateV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2CommandInput) (*mcp.CallToolResult, any, error) {
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.Validate, in.commandInput(), nil, nil)
}

func (a *App) stackkitStatusV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2StatusInput) (*mcp.CallToolResult, any, error) {
	args := []string{"status", "--json"}
	if in.HTTP {
		args = append(args, "--http")
	}
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.Status, in.commandInput(), args, nil)
}

func (a *App) stackkitLogsV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2CommandInput) (*mcp.CallToolResult, any, error) {
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.Logs, in.commandInput(), nil, nil)
}

func (a *App) stackkitBackupV2(ctx context.Context, req *mcp.CallToolRequest, in backupOperationInput) (*mcp.CallToolResult, any, error) {
	args := []string{"backup", "run", "--json"}
	args = appendOptionalFlag(args, "--operation-id", in.OperationID)
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Backup, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitBackupScheduleEnableV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2MutationInput) (*mcp.CallToolResult, any, error) {
	return a.runApprovedStackkitTool(ctx, standaloneoperations.BackupScheduleEnable, in.OperationConfirmation, in.OwnerApproved,
		in.commandInput(), []string{"backup", "schedule", "enable", "--json", "--owner-approve"}, nil)
}

func (a *App) stackkitBackupScheduleDisableV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2MutationInput) (*mcp.CallToolResult, any, error) {
	return a.runApprovedStackkitTool(ctx, standaloneoperations.BackupScheduleDisable, in.OperationConfirmation, in.OwnerApproved,
		in.commandInput(), []string{"backup", "schedule", "disable", "--json", "--owner-approve"}, nil)
}

func (a *App) stackkitBackupScheduleStatusV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2CommandInput) (*mcp.CallToolResult, any, error) {
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.BackupScheduleStatus, in.commandInput(), nil, nil)
}

func (a *App) stackkitBackupStatusV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2CommandInput) (*mcp.CallToolResult, any, error) {
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.BackupStatus, in.commandInput(), nil, nil)
}

func (a *App) stackkitSetupV2(ctx context.Context, _ *mcp.CallToolRequest, in setupOperationInput) (*mcp.CallToolResult, any, error) {
	workload := strings.TrimSpace(in.WorkloadRef)
	if workload == "" || strings.HasPrefix(workload, "-") {
		out := errorOutput("stackkit_setup", fmt.Errorf("an exact applied workload ref is required"))
		return errorJSONResult(out), out, nil
	}
	args := []string{"setup", workload, "--json", "--owner-approve"}
	args = appendOptionalFlag(args, "--credentials-file", in.CredentialsFile)
	args = appendOptionalFlag(args, "--operation-id", in.OperationID)
	if in.CompleteOnboarding {
		args = append(args, "--complete-onboarding")
	}
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Setup, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitRestoreV2(ctx context.Context, req *mcp.CallToolRequest, in restoreOperationInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.SnapshotAnchorID) == "" {
		out := errorOutput("stackkit_restore", fmt.Errorf("snapshot_anchor_id is required"))
		return errorJSONResult(out), out, nil
	}
	args := []string{"backup", "restore", strings.TrimSpace(in.SnapshotAnchorID), "--json", "--owner-approve"}
	args = appendOptionalFlag(args, "--operation-id", in.OperationID)
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Restore, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitRestoreAbandonV2(ctx context.Context, req *mcp.CallToolRequest, in restoreAbandonOperationInput) (*mcp.CallToolResult, any, error) {
	operationID := strings.TrimSpace(in.OperationID)
	if operationID == "" || strings.HasPrefix(operationID, "-") {
		out := errorOutput("stackkit_restore_abandon", fmt.Errorf("operation_id is required"))
		return errorJSONResult(out), out, nil
	}
	args := []string{"backup", "restore", "abandon", operationID, "--json", "--owner-approve"}
	return a.runApprovedStackkitTool(ctx, standaloneoperations.RestoreAbandon, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitUpgradeV2(ctx context.Context, req *mcp.CallToolRequest, in upgradeOperationInput) (*mcp.CallToolResult, any, error) {
	args := []string{"upgrade", "--json", "--owner-approve"}
	args = appendOptionalFlag(args, "--to", firstNonEmpty(in.Target, "latest"))
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Upgrade, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitRemoveV2(ctx context.Context, req *mcp.CallToolRequest, in removeOperationInput) (*mcp.CallToolResult, any, error) {
	workloadRef := strings.TrimSpace(in.WorkloadRef)
	if workloadRef == "" {
		out := errorOutput("stackkit_remove", fmt.Errorf("workload_ref is required"))
		return errorJSONResult(out), out, nil
	}
	args := []string{"remove", "--json", "--auto-approve", "--workload", workloadRef}
	if in.DeleteData {
		args = append(args, "--delete-data")
	}
	// Removing a workload with its data is a first-slice operation: the
	// command verifies and spends the receipt before the removal. A removal
	// that keeps its data is not, and refuses a receipt instead of ignoring it.
	receiptArgs, denial := a.decisionReceiptArgs(ctx, "stackkit_remove", string(standaloneoperations.Remove), in.BaseDir, in.DecisionReceipt, in.DeleteData)
	if denial != nil {
		return errorJSONResult(denial), denial, nil
	}
	args = append(args, receiptArgs...)
	return a.runApprovedStackkitTool(ctx, standaloneoperations.Remove, in.OperationConfirmation, in.OwnerApproved, in.commandInput(), args, nil)
}

func (a *App) stackkitDriftV2(ctx context.Context, req *mcp.CallToolRequest, in architectureV2CommandInput) (*mcp.CallToolResult, any, error) {
	return a.runRegisteredReadOnlyTool(ctx, standaloneoperations.Drift, in.commandInput(), nil, nil)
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

func (a *App) runApprovedStackkitTool(
	ctx context.Context,
	id standaloneoperations.ID,
	confirmation string,
	ownerApproved bool,
	in stackkitCommandInput,
	args []string,
	env map[string]string,
) (*mcp.CallToolResult, any, error) {
	operation, ok := standaloneoperations.Lookup(id)
	if !ok {
		out := errorOutput(string(id), fmt.Errorf("registered standalone operation is unavailable"))
		return errorJSONResult(out), out, nil
	}
	if len(args) == 0 {
		args = operation.Command
	}
	approved, denial := a.admitMutation(ctx, operation.ToolName, string(operation.ID), confirmation, ownerApproved,
		strings.Join(args, " "), in.BaseDir, in.SpecPath, strings.Join(args, "\x00"))
	if denial != nil {
		denial["operation"] = operation.ID
		return errorJSONResult(denial), denial, nil
	}
	if err := standaloneoperations.ConfirmMutation(id, confirmation, approved); err != nil {
		out := errorOutput(operation.ToolName, err)
		out["operation"] = operation.ID
		out["approval_required"] = true
		return errorJSONResult(out), out, nil
	}
	return a.runStackkitBoundTool(ctx, operation.ToolName, in, args, env, true)
}

func (a *App) runRegisteredReadOnlyTool(
	ctx context.Context,
	id standaloneoperations.ID,
	in stackkitCommandInput,
	args []string,
	env map[string]string,
) (*mcp.CallToolResult, any, error) {
	operation, ok := standaloneoperations.Lookup(id)
	if !ok {
		out := errorOutput(string(id), fmt.Errorf("registered standalone operation is unavailable"))
		return errorJSONResult(out), out, nil
	}
	if denial := envelopeOperationDenial(ctx, operation.ToolName, string(operation.ID), false); denial != nil {
		return errorJSONResult(denial), denial, nil
	}
	if operation.Mutation {
		out := errorOutput(operation.ToolName, fmt.Errorf("registered operation is not read-only"))
		return errorJSONResult(out), out, nil
	}
	if len(args) == 0 {
		args = operation.Command
	}
	return a.runStackkitReadOnlyTool(ctx, operation.ToolName, in, args, env)
}

func (a *App) runStackkitReadOnlyTool(ctx context.Context, tool string, in stackkitCommandInput, args []string, env map[string]string) (*mcp.CallToolResult, any, error) {
	return a.runStackkitBoundTool(ctx, tool, in, args, env, false)
}

func (a *App) runStackkitBoundTool(ctx context.Context, tool string, in stackkitCommandInput, args []string, env map[string]string, createWorkspace bool) (*mcp.CallToolResult, any, error) {
	runCtx, cancel := context.WithTimeout(ctx, commandTimeout(in))
	defer cancel()
	out := a.runStackkitCommand(runCtx, tool, in, args, env, createWorkspace)
	result := JSONResult(out)
	if success, _ := out["success"].(bool); !success {
		result.IsError = true
	}
	return result, out, nil
}

func (a *App) runStackkitCommand(ctx context.Context, tool string, in stackkitCommandInput, args []string, env map[string]string, createWorkspace bool) map[string]any {
	if err := a.verifyCLIBinding(); err != nil {
		return errorOutput(tool, err)
	}
	baseDir, err := a.workspaceDir(in.BaseDir)
	if err != nil {
		return errorOutput(tool, err)
	}
	if createWorkspace {
		if err := os.MkdirAll(baseDir, 0750); err != nil {
			return errorOutput(tool, err)
		}
	} else {
		info, err := os.Stat(baseDir)
		if err != nil {
			return errorOutput(tool, fmt.Errorf("read-only workspace must already exist: %w", err))
		}
		if !info.IsDir() {
			return errorOutput(tool, fmt.Errorf("read-only workspace is not a directory: %s", baseDir))
		}
	}
	args, err = appendCorrelationFlag(args, in.CorrelationID)
	if err != nil {
		return errorOutput(tool, err)
	}
	args = appendSpecFlag(args, in.SpecPath)
	start := time.Now()
	cmd := exec.CommandContext(ctx, a.cliBinding.Path(), args...) // #nosec G204 -- executable is the identity-bound packaged CLI and args are assembled from typed MCP inputs.
	configureMCPCLIProcess(cmd)
	cmd.Dir = baseDir
	cmd.Env = commandEnv(in.ExtraEnv, env)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	duration := time.Since(start)
	exitCode := 0
	if err != nil {
		exitCode = 1
		var exitErr *exec.ExitError
		if ok := errorAs(err, &exitErr); ok {
			exitCode = exitErr.ExitCode()
		}
	}
	out := map[string]any{
		"tool":        tool,
		"success":     err == nil,
		"exit_code":   exitCode,
		"command":     append([]string{a.cliBinding.Path()}, args...),
		"cwd":         baseDir,
		"duration_ms": duration.Milliseconds(),
		"stdout":      truncateOutput(stdout.String()),
		"stderr":      truncateOutput(stderr.String()),
		"timed_out":   ctx.Err() == context.DeadlineExceeded,
	}
	structured, structuredOK := decodeStructuredCLIOutput(stdout.String())
	if structuredOK {
		out["structured_output"] = logging.RedactValue(structured)
	}
	observed, diagnosed := cliActionableError(structured)
	if diagnosed {
		out["success"] = false
		out["error_details"] = actionableErrorMap(observed)
	}
	if err != nil {
		out["error"] = logging.RedactText(err.Error())
		detail := actionableerror.New(
			"stackkit_cli_command_failed", "cli_exit_nonzero", logging.RedactText(err.Error()),
			[]string{"Inspect structured_output and stderr for the stable reason code.", "Run `stackkit logs latest --json` for the newest local evidence."},
			ctx.Err() == context.DeadlineExceeded,
		)
		if diagnosed {
			detail = observed
		}
		out["error_details"] = actionableErrorMap(detail)
	}
	return out
}

// Consume only a complete CLI envelope and a validated recovery contract. A
// failed Apply may have a successful command envelope; its inner outcome owns
// runtime success. Degraded completion remains successful.
func cliActionableError(structured any) (actionableerror.Contract, bool) {
	envelope, ok := structured.(map[string]any)
	if !ok || envelope["schemaVersion"] != "stackkit.command-result/v1" {
		return actionableerror.Contract{}, false
	}
	data, ok := envelope["data"].(map[string]any)
	if !ok {
		return actionableerror.Contract{}, false
	}
	if envelope["status"] == "failed" || envelope["status"] == "denied" {
		raw, err := json.Marshal(data)
		var detail actionableerror.Contract
		if err == nil && json.Unmarshal(raw, &detail) == nil && detail.Validate() == nil {
			return detail, true
		}
	}
	if data["schemaVersion"] != "stackkit.apply-result/v2" || data["status"] != "failed" {
		return actionableerror.Contract{}, false
	}
	outcomes, _ := data["outcomes"].(map[string]any)
	units, _ := outcomes["units"].([]any)
	for _, rawUnit := range units {
		unit, _ := rawUnit.(map[string]any)
		failure, _ := unit["failure"].(map[string]any)
		reason, _ := failure["class"].(string)
		detail, known := actionableerror.Diagnostic(reason)
		if !known {
			continue
		}
		if retryAfter, ok := failure["retryAfter"].(string); ok {
			detail.RetryAfter = retryAfter
		}
		if detail.Validate() == nil {
			return detail, true
		}
	}
	return actionableerror.Diagnostic("unknown_failure")
}

func (a *App) workspaceDir(raw string) (string, error) {
	base := firstNonEmpty(raw, a.opts.BaseDir, ".")
	abs, err := filepath.Abs(base)
	if err != nil {
		return "", fmt.Errorf("resolve workspace: %w", err)
	}
	abs = filepath.Clean(abs)
	if a.opts.PinBaseDir {
		pinned, err := filepath.Abs(firstNonEmpty(a.opts.BaseDir, "."))
		if err != nil || abs != filepath.Clean(pinned) {
			return "", errors.New("this StackKits MCP endpoint serves only its configured workspace; omit base_dir")
		}
	}
	return abs, nil
}

func commandTimeout(in stackkitCommandInput) time.Duration {
	if in.TimeoutSeconds <= 0 {
		return maxMCPActionDuration
	}
	timeout := time.Duration(in.TimeoutSeconds) * time.Second
	if timeout > maxMCPActionDuration {
		return maxMCPActionDuration
	}
	if timeout < time.Second {
		return time.Second
	}
	return timeout
}

func commandEnv(extra, forced map[string]string) []string {
	env := os.Environ()
	merged := map[string]string{
		"STACKKIT_MCP_ALLOW_WRITE": "true",
	}
	for key, value := range extra {
		key = strings.TrimSpace(key)
		if key != "" {
			merged[key] = value
		}
	}
	for key, value := range forced {
		key = strings.TrimSpace(key)
		if key != "" {
			merged[key] = value
		}
	}
	for key, value := range merged {
		env = append(env, key+"="+value)
	}
	return env
}

// appendOptionalValueFlag joins the value to its flag, so free text such as a
// display name can never be read as another flag.
func appendOptionalValueFlag(args []string, flagName, value string) []string {
	if strings.TrimSpace(value) == "" {
		return args
	}
	return append(args, flagName+"="+strings.TrimSpace(value))
}

func appendOptionalFlag(args []string, flagName, value string) []string {
	if strings.TrimSpace(value) == "" {
		return args
	}
	return append(args, flagName, strings.TrimSpace(value))
}

func appendSpecFlag(args []string, specPath string) []string {
	specPath = strings.TrimSpace(specPath)
	if specPath == "" || containsArg(args, "--spec") || containsArg(args, "-s") {
		return args
	}
	return append(args, "--spec", specPath)
}

func appendCorrelationFlag(args []string, correlationID string) ([]string, error) {
	correlationID = strings.TrimSpace(correlationID)
	if correlationID == "" || containsArg(args, "--correlation-id") {
		return args, nil
	}
	if err := logging.ValidateCorrelationID(correlationID); err != nil {
		return nil, fmt.Errorf("invalid correlation_id: %w", err)
	}
	return append(args, "--correlation-id", correlationID), nil
}

func containsArg(args []string, needle string) bool {
	for _, arg := range args {
		if arg == needle {
			return true
		}
	}
	return false
}

func truncateOutput(value string) string {
	const limit = 12000
	value = strings.TrimSpace(logging.RedactText(value))
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "\n...(truncated)"
}

// admitMutation decides whether one mutating call may run. A request that
// authenticated with a per-agent credential never approves itself: the
// server runs the call only after the owner approved that exact call out of
// band (stackkit agent approval approve <id>), once. Every other caller keeps
// the write switch plus the caller-supplied owner approval. It returns the
// effective owner approval, or a denial output.
func (a *App) admitMutation(ctx context.Context, tool, operation, confirmation string, ownerApproved bool, summary string, digestParts ...string) (bool, map[string]any) {
	// A kombify agent's lease is its ceiling (agent_ceiling.go): its
	// capability names the operations it reaches, never identity, secrets,
	// vault or recovery; within it every call still needs the owner's
	// approval of that exact call below (the passkey step-up page).
	if denial := envelopeOperationDenial(ctx, tool, operation, true); denial != nil {
		return false, denial
	}
	if _, ok := EnvelopeAgentFromContext(ctx); ok && a.opts.Agents == nil {
		return false, errorOutput(tool, errors.New("no approval store is available for agent calls"))
	}
	agent, isAgent := AgentFromContext(ctx)
	if !isAgent && a.opts.AgentToken != "" {
		// A directly attached agent never falls back to the write switch: an
		// unknown, rotated-out or revoked credential denies the call.
		if a.opts.Agents == nil {
			return false, errorOutput(tool, errors.New("an agent credential is configured but no credential store is available"))
		}
		if agent, isAgent = a.opts.Agents.Authenticate(a.opts.AgentToken); !isAgent {
			out := errorOutput(tool, errors.New("the attached agent credential is unknown, rotated or revoked; ask the owner to mint a new one (stackkit agent credential mint)"))
			out["credential_denied"] = true
			return false, out
		}
	}
	if !isAgent || a.opts.Agents == nil {
		if !a.opts.AllowWrite {
			return false, writeDisabledOutput(tool)
		}
		if strings.TrimSpace(confirmation) != operation {
			out := errorOutput(tool, fmt.Errorf("operation confirmation must exactly equal %q", operation))
			out["approval_required"] = true
			return false, out
		}
		if !ownerApproved {
			out := errorOutput(tool, fmt.Errorf("local Owner approval is required for %q", operation))
			out["approval_required"] = true
			return false, out
		}
		return true, nil
	}
	if strings.TrimSpace(confirmation) != operation {
		out := errorOutput(tool, fmt.Errorf("operation confirmation must exactly equal %q", operation))
		out["approval_required"] = true
		return false, out
	}
	digest := mcpagents.CallDigest(operation, digestParts...)
	granted, err := a.opts.Agents.Consume(agent.ID, operation, digest)
	if err != nil {
		return false, errorOutput(tool, err)
	}
	if granted {
		return true, nil
	}
	request, err := a.opts.Agents.Request(agent.ID, operation, digest, tool+": "+summary)
	if err != nil {
		return false, errorOutput(tool, err)
	}
	out := errorOutput(tool, fmt.Errorf("the owner has not approved this call yet; ask the owner to run: stackkit agent approval approve %s", request.ID))
	out["approval_required"] = true
	out["approval_request_id"] = request.ID
	if a.opts.OwnerStepUpOrigin != "" {
		// The Owner answers on the server's step-up page with a passkey; the
		// link carries only the request id, never a capability.
		out["approval_url"] = a.opts.OwnerStepUpOrigin + "/api/v1/identity/step-up/agent-approval?id=" + url.QueryEscape(request.ID)
	}
	out["approval_expires_at"] = request.ExpiresAt
	out["approval_retry"] = "repeat the identical call after the owner approves; an approval covers one exact call once"
	return false, out
}

func writeDisabledOutput(tool string) map[string]any {
	out := map[string]any{
		"tool":     tool,
		"success":  false,
		"enabled":  false,
		"executes": false,
		"error":    "write tools are disabled; set STACKKIT_MCP_ALLOW_WRITE=true or the equivalent server flag",
	}
	out["error_details"] = actionableErrorMap(actionableerror.New(
		"stackkit_mcp_write_disabled", "write_mode_disabled", fmt.Sprint(out["error"]),
		[]string{"Enable the explicit MCP write gate, then repeat the exact operation confirmation and local Owner approval."}, false,
	))
	return out
}

func errorOutput(tool string, err error) map[string]any {
	msg := ""
	if err != nil {
		msg = logging.RedactText(err.Error())
	}
	out := map[string]any{
		"tool":    tool,
		"success": false,
		"error":   msg,
	}
	out["error_details"] = actionableErrorMap(actionableerror.New(
		"stackkit_mcp_request_failed", "request_rejected", msg,
		[]string{"Correct the reported input or workspace condition, then retry the same bounded operation."}, false,
	))
	return out
}

func decodeStructuredCLIOutput(value string) (any, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, false
	}
	var structured any
	if err := json.Unmarshal([]byte(value), &structured); err != nil {
		return nil, false
	}
	return structured, true
}

func actionableErrorMap(value actionableerror.Contract) map[string]any {
	result := map[string]any{
		"schemaVersion": value.SchemaVersion,
		"code":          value.Code,
		"reasonCode":    value.ReasonCode,
		"message":       value.Message,
		"userGuidance":  append([]string(nil), value.UserGuidance...),
		"retryable":     value.Retryable,
	}
	if value.RetryAfter != "" {
		result["retryAfter"] = value.RetryAfter
	}
	return result
}

func errorJSONResult(out map[string]any) *mcp.CallToolResult {
	result := JSONResult(out)
	result.IsError = true
	return result
}

func resolveWorkspacePath(baseDir, relPath string) (string, error) {
	relPath = firstNonEmpty(relPath, config.GetDefaultSpecPath())
	if strings.Contains(relPath, "\x00") {
		return "", fmt.Errorf("path contains invalid null byte")
	}
	baseAbs, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	var target string
	if filepath.IsAbs(relPath) {
		target = filepath.Clean(relPath)
	} else {
		target = filepath.Clean(filepath.Join(baseAbs, relPath))
	}
	if !pathWithin(baseAbs, target) {
		return "", fmt.Errorf("path %s escapes workspace %s", target, baseAbs)
	}
	return target, nil
}

func resolveStackSpecReadPath(baseDir, specPath string) (string, string, error) {
	target, err := resolveWorkspacePath(baseDir, specPath)
	if err != nil {
		return "", "", err
	}
	display := firstNonEmpty(specPath, config.GetDefaultSpecPath())
	if _, err := os.Stat(target); err == nil {
		return target, display, nil
	} else if !os.IsNotExist(err) {
		return "", "", err
	}
	if display == config.GetDefaultSpecPath() {
		alias, aliasErr := resolveWorkspacePath(baseDir, config.GetSpecAliasPath())
		if aliasErr != nil {
			return "", "", aliasErr
		}
		if _, err := os.Stat(alias); err == nil {
			return alias, config.GetSpecAliasPath(), nil
		}
	}
	return "", "", fmt.Errorf("stack spec not found: %s", display)
}

func pathWithin(base, target string) bool {
	base = filepath.Clean(base)
	target = filepath.Clean(target)
	if target == base {
		return true
	}
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func validateStackSpecYAML(baseDir, raw string) (map[string]any, error) {
	var spec models.StackSpec
	if err := yaml.Unmarshal([]byte(raw), &spec); err != nil {
		return map[string]any{"valid": false}, fmt.Errorf("parse stack spec yaml: %w", err)
	}
	if strings.TrimSpace(spec.StackKit) == "" {
		return map[string]any{"valid": false}, fmt.Errorf("stackkit is required")
	}
	result, err := cuepkg.NewValidator(baseDir).ValidateSpec(&spec)
	if err != nil {
		return map[string]any{"valid": false, "stackkit": spec.StackKit}, err
	}
	out := map[string]any{
		"valid":    result.Valid,
		"stackkit": spec.StackKit,
		"mode":     spec.Mode,
		"errors":   result.Errors,
		"warnings": result.Warnings,
	}
	if !result.Valid {
		return out, fmt.Errorf("stack spec validation failed")
	}
	return out, nil
}

func errorAs(err error, target any) bool {
	switch t := target.(type) {
	case **exec.ExitError:
		if exitErr, ok := err.(*exec.ExitError); ok {
			*t = exitErr
			return true
		}
	}
	return false
}
