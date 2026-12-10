package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/kombifyio/stackkits/api/openapi"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/config"
	cuepkg "github.com/kombifyio/stackkits/internal/cue"
	skerrors "github.com/kombifyio/stackkits/internal/errors"
	"github.com/kombifyio/stackkits/internal/productkits"
	"github.com/kombifyio/stackkits/internal/stackaction"
	"github.com/kombifyio/stackkits/internal/stackspecadmission"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/pkg/models"
)

// ── Health ────────────────────────────────────────────────────────

// stackKitNamePattern matches the OpenAPI StackKitName pattern: ^[a-z0-9][a-z0-9-]*[a-z0-9]$
var stackKitNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*[a-z0-9]$`)

// validateStackKitName checks a name against the OpenAPI StackKitName pattern.
// Returns a structured error if the name is invalid.
func validateStackKitName(name string) *skerrors.StackKitError {
	if name == "" {
		return skerrors.NewValidationError("name_required", "stackkit name is required",
			skerrors.WithSuggestion("Provide a StackKit name in the URL path"),
			skerrors.WithSuggestion("List available StackKits: GET /api/v1/stackkits"),
		)
	}
	if !stackKitNamePattern.MatchString(name) {
		return skerrors.NewValidationError("invalid_name_format",
			"invalid stackkit name: '"+name+"' — must match pattern ^[a-z0-9][a-z0-9-]*[a-z0-9]$",
			skerrors.WithField("name", name),
			skerrors.WithField("pattern", "^[a-z0-9][a-z0-9-]*[a-z0-9]$"),
			skerrors.WithSuggestion("Use lowercase letters, digits, and hyphens only (e.g., basement-kit)"),
			skerrors.WithSuggestion("Name must start and end with a letter or digit"),
		)
	}
	return nil
}

// stackKitNotFoundError creates a structured error for missing StackKits.
func stackKitNotFoundError(name string) *skerrors.StackKitError {
	return skerrors.NewValidationError("stackkit_not_found",
		"stackkit not found: "+name,
		skerrors.WithField("name", name),
		skerrors.WithSuggestion("List available StackKits: GET /api/v1/stackkits"),
		skerrors.WithSuggestion("Check the name for typos — names are case-sensitive"),
	)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeSuccess(w, r, http.StatusOK, map[string]interface{}{
		"status":  "healthy",
		"service": "stackkits",
		"version": s.config.Version,
	})
}

// ── Capabilities ──────────────────────────────────────────────────

func (s *Server) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	defaultsDescription := "Get default StackSpec values for a StackKit"
	partialValidationDescription := "Validate partial spec fields (wizard step)"
	if stackspecadmission.RejectOperationalV1(s.config.Version) {
		defaultsDescription = "Read governed Architecture v2 initial-spec authoring metadata and spec-only evidence when no user override is required"
		partialValidationDescription = "Materialize and CUE-validate Architecture v2 initial intent from explicitly governed authoring overrides"
	}
	writeSuccess(w, r, http.StatusOK, map[string]interface{}{
		"service":     "kombify-stackkits",
		"version":     s.config.Version,
		"description": "kombify StackKits — pre-packaged homelab infrastructure templates with CUE validation and OpenTofu generation",
		"openapi":     "/api/v1/openapi.yaml",
		"capabilities": s.versionedCapabilities([]map[string]interface{}{
			// Architecture v2
			{"name": "architecture.resolve", "description": "Resolve canonical Architecture v2 intent into a deterministic ResolvedPlan", "method": "POST", "path": "/api/v2/resolve"},
			// Catalog
			{"name": "stackkit.list", "description": "List all available StackKits", "method": "GET", "path": "/api/v1/stackkits"},
			{"name": "stackkit.get", "description": "Get StackKit details by name", "method": "GET", "path": "/api/v1/stackkits/{name}"},
			{"name": "stackkit.schema", "description": "Get raw CUE schema for a StackKit", "method": "GET", "path": "/api/v1/stackkits/{name}/schema"},
			{"name": "stackkit.defaults", "description": defaultsDescription, "method": "GET", "path": "/api/v1/stackkits/{name}/defaults"},
			// Validation
			{"name": "validate.spec", "description": "Validate a stack-spec against its StackKit schema", "method": "POST", "path": "/api/v1/validate"},
			{"name": "validate.partial", "description": partialValidationDescription, "method": "POST", "path": "/api/v1/validate/partial"},
			// Management
			{"name": "management.status", "description": "Read node-local StackKit rollout status", "method": "GET", "path": "/api/v1/status"},
			{"name": "management.verify", "description": "Run node-local StackKit verification", "method": "POST", "path": "/api/v1/verify"},
			{"name": "management.doctor", "description": "Run read-only node-local diagnostics", "method": "POST", "path": "/api/v1/doctor"},
			{"name": "management.plan", "description": "Preview management readiness without mutation", "method": "POST", "path": "/api/v1/plan"},
			{"name": "management.evidence", "description": "Read rollout evidence by run ID", "method": "GET", "path": "/api/v1/runs/{runID}/evidence"},
			// Logs
			{"name": "logs.list", "description": "List all deploy log runs", "method": "GET", "path": "/api/v1/logs"},
			{"name": "logs.latest", "description": "Get the latest deploy log", "method": "GET", "path": "/api/v1/logs/latest"},
			{"name": "logs.get", "description": "Get deploy log by run ID", "method": "GET", "path": "/api/v1/logs/{runID}"},
			{"name": "logs.stream", "description": "Stream live deploy log events (SSE)", "method": "GET", "path": "/api/v1/logs/{runID}/stream"},
			// Setup actions
			{"name": "setup.base_hub.protection.status", "description": "Read Base Hub protection state", "method": "GET", "path": "/api/v1/setup/base-hub/protection"},
			{"name": "setup.base_hub.protection.apply", "description": "Protect Base Hub and the node-local API with TinyAuth", "method": "POST", "path": "/api/v1/setup/base-hub/protection"},
			{"name": "setup.service.run", "description": "Run or request an on-demand first-run setup action for a service", "method": "POST", "path": "/api/v1/setup/services/{service}/run"},
			// CUE-governed StackActions
			{"name": "stackaction.stackkit_rollout", "description": "Run or dry-run StackKits rollout for a Homelab-managed stack", "method": "POST", "path": stackaction.PathStackKitRollout},
			{"name": "stackaction.verify_rollout", "description": "Verify StackKits rollout state for a Homelab-managed stack", "method": "POST", "path": stackaction.PathStackKitVerify},
			{"name": "stackaction.restore_drill", "description": "Run or dry-run a StackKits restore drill for a Homelab-managed stack", "method": "POST", "path": stackaction.PathRestoreDrill},
			{"name": "stackaction.backup_run", "description": "Start a node-local StackKits backup run", "method": "POST", "path": stackaction.PathBackupRun},
			{"name": "stackaction.backup_status", "description": "Inspect node-local StackKits backup state", "method": "POST", "path": stackaction.PathBackupStatus},
			{"name": "stackaction.backup_restore", "description": "Restore a StackKits backup snapshot", "method": "POST", "path": stackaction.PathBackupRestore},
			{"name": "stackaction.backup_wipe", "description": "Wipe the configured StackKits backup repository", "method": "POST", "path": stackaction.PathBackupWipe},
			{"name": "stackaction.service_start", "description": "Start one StackKits-managed service", "method": "POST", "path": stackaction.PathServiceStart},
			{"name": "stackaction.service_stop", "description": "Stop one non-critical StackKits-managed service", "method": "POST", "path": stackaction.PathServiceStop},
			{"name": "stackaction.service_restart", "description": "Restart one StackKits-managed service", "method": "POST", "path": stackaction.PathServiceRestart},
			{"name": "stackaction.service_logs", "description": "Read bounded redacted StackKits service logs", "method": "POST", "path": stackaction.PathServiceLogs},
			// Registry
			{"name": "registry.register", "description": "Register stackkit-server instance for Direct Connect", "method": "POST", "path": "/api/v1/registry/instances"},
			{"name": "registry.heartbeat", "description": "Send instance heartbeat", "method": "PUT", "path": "/api/v1/registry/instances/{instanceId}/heartbeat"},
			{"name": "registry.deregister", "description": "Remove instance from registry", "method": "DELETE", "path": "/api/v1/registry/instances/{instanceId}"},
			// Discovery
			{"name": "health", "description": "Service health check", "method": "GET", "path": "/api/v1/health"},
			{"name": "capabilities", "description": "List all API capabilities", "method": "GET", "path": "/api/v1/capabilities"},
			{"name": "openapi", "description": "OpenAPI 3.1 specification", "method": "GET", "path": "/api/v1/openapi.yaml"},
		}),
	})
}

var retiredV1Capabilities = map[string]bool{
	"management.verify":                true,
	"management.doctor":                true,
	"management.plan":                  true,
	"runtime.stackkit_rollout":         true,
	"runtime.verify_rollout":           true,
	"runtime.restore_drill":            true,
	"setup.base_hub.protection.status": true,
	"setup.base_hub.protection.apply":  true,
	"setup.service.run":                true,
	"registry.register":                true,
	"registry.heartbeat":               true,
	"registry.deregister":              true,
}

func (s *Server) versionedCapabilities(capabilities []map[string]interface{}) []map[string]interface{} {
	if !stackspecadmission.RejectOperationalV1(s.config.Version) {
		return capabilities
	}
	filtered := make([]map[string]interface{}, 0, len(capabilities))
	for _, capability := range capabilities {
		name, _ := capability["name"].(string)
		if retiredV1Capabilities[name] {
			continue
		}
		filtered = append(filtered, capability)
	}
	return filtered
}

// ── OpenAPI Spec ──────────────────────────────────────────────────

func (s *Server) handleOpenAPISpec(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(openapi.Spec)
}

// ── Catalog: List StackKits ───────────────────────────────────────

type stackKitSummary struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"displayName"`
	Description string   `json:"description"`
	Version     string   `json:"version"`
	Maturity    string   `json:"maturity"`
	Audience    string   `json:"audience"`
	Status      string   `json:"status,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

// stackKitAudience resolves the audience of a catalog request.
//
// The consumer/prosumer product line is the default everywhere. A business kit
// is only reachable when the business audience is requested explicitly, so the
// consumer catalog never resolves a business kit by name.
func stackKitAudience(r *http.Request) (string, error) {
	return productkits.NormalizeAudience(r.URL.Query().Get("audience"))
}

func (s *Server) handleListStackKits(w http.ResponseWriter, r *http.Request) {
	// The catalog lists the consumer/prosumer product line unless the caller
	// explicitly asks for another audience. A business kit therefore never
	// reaches consumer onboarding by default (D-2026-11-28-07).
	audience, err := stackKitAudience(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	loader := config.NewLoader(s.config.BaseDir)
	discovered, err := loader.DiscoverStackKitsForAudience(audience, s.config.BaseDir)
	if err != nil {
		slog.Warn("failed to discover stackkits", "error", err, "baseDir", s.config.BaseDir, "audience", audience)
	}

	kits := make([]stackKitSummary, 0, len(discovered))
	for _, sk := range discovered {
		kits = append(kits, stackKitSummary{
			Name:        sk.Metadata.Name,
			DisplayName: sk.Metadata.DisplayName,
			Description: sk.Metadata.Description,
			Version:     sk.Metadata.Version,
			Maturity:    sk.Metadata.Maturity,
			Audience:    sk.Metadata.AudienceOrDefault(),
			Status:      sk.Metadata.Status,
			Tags:        sk.Metadata.Tags,
		})
	}

	sort.Slice(kits, func(i, j int) bool { return kits[i].Name < kits[j].Name })

	// Pagination
	total := len(kits)
	limit, offset := parsePagination(r, total)
	end := offset + limit
	if end > total {
		end = total
	}
	paged := kits[offset:end]

	writeSuccess(w, r, http.StatusOK, map[string]interface{}{
		"items":  paged,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

// ── Catalog: Get StackKit ─────────────────────────────────────────

func (s *Server) handleGetStackKit(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := validateStackKitName(name); err != nil {
		writeStructuredError(w, r, http.StatusBadRequest, err)
		return
	}
	audience, err := stackKitAudience(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	loader := config.NewLoader(s.config.BaseDir)
	dir, err := loader.FindStackKitDirForAudience(name, audience)
	if err != nil {
		writeStructuredError(w, r, http.StatusNotFound, stackKitNotFoundError(name))
		return
	}

	sk, err := loader.LoadStackKit(filepath.Join(dir, "stackkit.yaml"))
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "failed to load stackkit")
		return
	}

	writeSuccess(w, r, http.StatusOK, sk)
}

// ── Catalog: Get Schema ───────────────────────────────────────────

func (s *Server) handleGetStackKitSchema(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := validateStackKitName(name); err != nil {
		writeStructuredError(w, r, http.StatusBadRequest, err)
		return
	}
	audience, err := stackKitAudience(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	loader := config.NewLoader(s.config.BaseDir)
	dir, err := loader.FindStackKitDirForAudience(name, audience)
	if err != nil {
		writeStructuredError(w, r, http.StatusNotFound, stackKitNotFoundError(name))
		return
	}

	schemaPath := filepath.Join(dir, "stackfile.cue")
	if _, err := os.Stat(schemaPath); err != nil {
		writeError(w, r, http.StatusNotFound, "no CUE schema found for stackkit: "+name)
		return
	}

	data, err := os.ReadFile(schemaPath) // #nosec G304 G703 -- schemaPath was just resolved against the candidate allow-list / .cue suffix filter above.
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "failed to read schema")
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// ── Catalog: Defaults ─────────────────────────────────────────────

func (s *Server) handleGetStackKitDefaults(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := validateStackKitName(name); err != nil {
		writeStructuredError(w, r, http.StatusBadRequest, err)
		return
	}
	if stackspecadmission.RejectOperationalV1(s.config.Version) {
		s.handleGetArchitectureV2AuthoringDefaults(w, r, name)
		return
	}
	audience, err := stackKitAudience(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	loader := config.NewLoader(s.config.BaseDir)
	dir, err := loader.FindStackKitDirForAudience(name, audience)
	if err != nil {
		writeStructuredError(w, r, http.StatusNotFound, stackKitNotFoundError(name))
		return
	}

	sk, err := loader.LoadStackKit(filepath.Join(dir, "stackkit.yaml"))
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "failed to load stackkit")
		return
	}

	// Build a default spec from the StackKit's own defaults
	defaultSpec := models.StackSpec{
		Name:     "",
		StackKit: sk.Metadata.Name,
		Mode:     models.InstallModeBootstrapped,
		Network:  models.NetworkSpec{Mode: "local", Subnet: "172.20.0.0/16"},
		Compute:  models.ComputeSpec{Tier: "standard"},
		SSH:      models.SSHSpec{Port: 22, User: "root"},
	}

	writeSuccess(w, r, http.StatusOK, defaultSpec)
}

const (
	architectureV2AuthoringKind = "InitialStackSpecAuthoring"
	overrideMetadataName        = "metadata.name"
	overrideNetworkDomainBase   = "network.domain.base"
)

type architectureV2AuthoringResponse struct {
	Valid                    bool                             `json:"valid,omitempty"`
	SourceVersion            stackspecmigration.SourceVersion `json:"source_version"`
	KitProfile               stackspecmigration.KitProfile    `json:"kit_profile"`
	AuthoringContractVersion string                           `json:"authoring_contract_version"`
	AuthoringStatus          string                           `json:"authoring_status"`
	RequiredOverrides        []string                         `json:"required_overrides"`
	StackSpec                json.RawMessage                  `json:"stack_spec,omitempty"`
	SpecHash                 string                           `json:"spec_hash,omitempty"`
	ValidationScope          string                           `json:"validation_scope,omitempty"`
}

type architectureV2AuthoringRequest struct {
	APIVersion          string                                          `json:"apiVersion"`
	Kind                string                                          `json:"kind"`
	KitProfile          stackspecmigration.KitProfile                   `json:"kitProfile"`
	Overrides           map[string]string                               `json:"overrides,omitempty"`
	UseCases            []string                                        `json:"useCases,omitempty"`
	UseCaseAlternatives map[string]string                               `json:"useCaseAlternatives,omitempty"`
	ModuleProfiles      map[string]architecturev2.ModuleProfileOverride `json:"moduleProfiles,omitempty"`
	Platform            string                                          `json:"platform,omitempty"`
}

func (s *Server) handleGetArchitectureV2AuthoringDefaults(w http.ResponseWriter, r *http.Request, name string) {
	profile, ok := canonicalArchitectureV2KitProfile(name)
	if !ok {
		writeStructuredError(w, r, http.StatusNotFound, stackKitNotFoundError(name))
		return
	}
	response, err := s.architectureV2AuthoringResponse(profile, architecturev2.AuthoringOverrides{APIVersion: stackspecmigration.APIVersionV2Alpha2, CatalogDefaults: true}, false)
	if err != nil {
		writeMappedArchitectureV2ResolveError(w, err)
		return
	}
	writeSuccess(w, r, http.StatusOK, response)
}

func canonicalArchitectureV2KitProfile(name string) (stackspecmigration.KitProfile, bool) {
	if !productkits.IsActive(name) {
		return "", false
	}
	return stackspecmigration.KitProfile(name), true
}

func (s *Server) architectureV2AuthoringResponse(profile stackspecmigration.KitProfile, overrides architecturev2.AuthoringOverrides, requireMaterialized bool) (architectureV2AuthoringResponse, error) {
	service, err := s.architectureV2ResolveService()
	if err != nil {
		return architectureV2AuthoringResponse{}, err
	}
	contract, err := service.InitialStackSpecAuthoringContract(profile)
	if err != nil {
		return architectureV2AuthoringResponse{}, err
	}
	response := architectureV2AuthoringResponse{
		SourceVersion:            stackspecmigration.SourceVersionV2Alpha1,
		KitProfile:               profile,
		AuthoringContractVersion: contract.ContractVersion,
		AuthoringStatus:          contract.Status,
		RequiredOverrides:        append(make([]string, 0, len(contract.RequiredOverrides)), contract.RequiredOverrides...),
	}
	if overrides.APIVersion == stackspecmigration.APIVersionV2Alpha2 {
		response.SourceVersion = stackspecmigration.SourceVersionV2Alpha2
	}
	if !requireMaterialized && len(contract.RequiredOverrides) != 0 {
		return response, nil
	}
	validation, err := service.MaterializeInitialStackSpec(profile, overrides)
	if err != nil {
		return architectureV2AuthoringResponse{}, err
	}
	response.Valid = requireMaterialized
	response.StackSpec = append(json.RawMessage(nil), validation.CanonicalStackSpec...)
	response.SpecHash = validation.SpecHash
	response.ValidationScope = "spec-only"
	return response, nil
}

// ── Validation ────────────────────────────────────────────────────

func (s *Server) handleValidateSpec(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "failed to read request body")
		return
	}
	defer r.Body.Close()
	if !json.Valid(body) {
		writeMappedArchitectureV2ResolveError(w, &architecturev2.ResolveError{
			Code: architecturev2.ErrInvalidStackSpec, Message: "invalid JSON format",
		})
		return
	}

	document, err := stackspecmigration.Read(body)
	if err != nil {
		writeMappedArchitectureV2ResolveError(w, &architecturev2.ResolveError{
			Code: architecturev2.ErrInvalidStackSpec, Message: err.Error(), Cause: err,
		})
		return
	}
	if document.Version.IsV2() {
		service, serviceErr := s.architectureV2ResolveService()
		if serviceErr != nil {
			writeMappedArchitectureV2ResolveError(w, serviceErr)
			return
		}
		result, resolveErr := service.ValidateStackSpec(document.Raw)
		if resolveErr != nil {
			writeMappedArchitectureV2ResolveError(w, resolveErr)
			return
		}
		writeSuccess(w, r, http.StatusOK, map[string]any{
			"valid":          true,
			"source_version": document.Version,
			"stackkit":       document.V2.KitProfile,
			"spec_hash":      result.SpecHash,
		})
		return
	}

	if document.Legacy == nil || document.Legacy.StackKit == "" {
		writeError(w, r, http.StatusBadRequest, "stackkit field is required")
		return
	}
	spec := document.Legacy

	validator := cuepkg.NewValidator(s.config.BaseDir)
	result, err := validator.ValidateSpec(spec)
	if err != nil {
		writeStructuredError(w, r, http.StatusUnprocessableEntity, skerrors.NewValidationError(
			"spec_validation_failed", "validation error: "+err.Error(),
			skerrors.WithCause(err),
			skerrors.WithSuggestion("Check your spec against the schema: GET /api/v1/stackkits/"+spec.StackKit+"/schema"),
			skerrors.WithSuggestion("Use partial validation to debug field-by-field: POST /api/v1/validate/partial"),
		))
		return
	}
	if stackspecadmission.RejectOperationalV1(s.config.Version) {
		for _, field := range document.UnknownV1Fields {
			result.Valid = false
			result.Errors = append(result.Errors, models.ValidationError{
				Path:    field,
				Message: "unknown StackSpec v1 field has no governed validation or v2 migration mapping",
				Code:    "UNKNOWN_V1_FIELD",
			})
		}
		_, migrationReport, _ := stackspecmigration.MigrateDocument(document, stackspecmigration.Options{})
		writeSuccess(w, r, http.StatusOK, map[string]any{
			"valid":              result.Valid,
			"errors":             result.Errors,
			"warnings":           result.Warnings,
			"source_version":     document.Version,
			"stackkit":           spec.StackKit,
			"operational":        false,
			"migration_required": true,
			"validation_scope":   "legacy-read-only",
			"migration_report":   migrationReport,
		})
		return
	}

	writeSuccess(w, r, http.StatusOK, result)
}

func (s *Server) handleValidatePartial(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "failed to read request body")
		return
	}
	defer r.Body.Close()
	if stackspecadmission.RejectOperationalV1(s.config.Version) {
		s.handleValidateArchitectureV2Authoring(w, r, body)
		return
	}

	// Partial validation accepts a JSON object with a subset of spec fields
	// and validates only those fields without requiring a full spec
	var partial map[string]interface{}
	if err := json.Unmarshal(body, &partial); err != nil {
		slog.Warn("JSON parse error in partial validate request", "error", err)
		writeError(w, r, http.StatusBadRequest, "invalid JSON format")
		return
	}

	var errors []models.ValidationError
	var warnings []models.ValidationError

	errors = append(errors, validatePartialStackKit(partial, s.config.BaseDir)...)
	errors = append(errors, validatePartialMode(partial)...)

	netErrors, netWarnings := validatePartialNetwork(partial)
	errors = append(errors, netErrors...)
	warnings = append(warnings, netWarnings...)

	errors = append(errors, validatePartialName(partial)...)
	errors = append(errors, validatePartialEmail(partial)...)
	errors = append(errors, validatePartialDomain(partial)...)
	errors = append(errors, validatePartialCompute(partial)...)
	errors = append(errors, validatePartialSSH(partial)...)
	errors = append(errors, validatePartialNodes(partial)...)

	result := models.ValidationResult{
		Valid:    len(errors) == 0,
		Errors:   errors,
		Warnings: warnings,
	}

	writeSuccess(w, r, http.StatusOK, result)
}

func (s *Server) handleValidateArchitectureV2Authoring(w http.ResponseWriter, r *http.Request, body []byte) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var request architectureV2AuthoringRequest
	if err := decoder.Decode(&request); err != nil {
		writeMappedArchitectureV2ResolveError(w, &architecturev2.ResolveError{
			Code: architecturev2.ErrInvalidStackSpec, Message: "invalid Architecture v2 authoring request: " + err.Error(), Cause: err,
		})
		return
	}
	if err := requireJSONEOF(decoder); err != nil {
		writeMappedArchitectureV2ResolveError(w, &architecturev2.ResolveError{
			Code: architecturev2.ErrInvalidStackSpec, Message: err.Error(), Cause: err,
		})
		return
	}
	if (request.APIVersion != stackspecmigration.APIVersionV2Alpha1 && request.APIVersion != stackspecmigration.APIVersionV2Alpha2) || request.Kind != architectureV2AuthoringKind {
		writeMappedArchitectureV2ResolveError(w, &architecturev2.ResolveError{
			Code:    architecturev2.ErrInvalidStackSpec,
			Message: fmt.Sprintf("Architecture v2 authoring requires a supported apiVersion and kind %q", architectureV2AuthoringKind),
		})
		return
	}
	profile, ok := canonicalArchitectureV2KitProfile(string(request.KitProfile))
	if !ok {
		writeMappedArchitectureV2ResolveError(w, &architecturev2.ResolveError{
			Code: architecturev2.ErrInvalidStackSpec, Message: fmt.Sprintf("kitProfile %q is not a canonical Architecture v2 product kit", request.KitProfile),
		})
		return
	}
	overrides, err := decodeArchitectureV2AuthoringOverrides(request.Overrides)
	if err != nil {
		writeMappedArchitectureV2ResolveError(w, err)
		return
	}
	overrides.APIVersion = request.APIVersion
	overrides.UseCases = request.UseCases
	overrides.UseCaseAlternatives = request.UseCaseAlternatives
	overrides.ModuleProfiles = request.ModuleProfiles
	overrides.Platform = request.Platform
	response, err := s.architectureV2AuthoringResponse(profile, overrides, true)
	if err != nil {
		writeMappedArchitectureV2ResolveError(w, err)
		return
	}
	writeSuccess(w, r, http.StatusOK, response)
}

func decodeArchitectureV2AuthoringOverrides(raw map[string]string) (architecturev2.AuthoringOverrides, error) {
	var overrides architecturev2.AuthoringOverrides
	for path, value := range raw {
		switch path {
		case overrideMetadataName:
			overrides.Name = value
		case overrideNetworkDomainBase:
			overrides.DomainBase = value
		default:
			return architecturev2.AuthoringOverrides{}, &architecturev2.ResolveError{
				Code: architecturev2.ErrInvalidStackSpec, Message: fmt.Sprintf("authoring override %q is not governed by the initial StackSpec contract", path),
			}
		}
	}
	return overrides, nil
}

func requireJSONEOF(decoder *json.Decoder) error {
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return fmt.Errorf("Architecture v2 authoring request must contain exactly one JSON object")
		}
		return fmt.Errorf("invalid trailing Architecture v2 authoring data: %w", err)
	}
	return nil
}

func validatePartialStackKit(partial map[string]interface{}, baseDir string) []models.ValidationError {
	name, ok := partial["stackkit"].(string)
	if !ok || name == "" {
		return nil
	}
	loader := config.NewLoader(baseDir)
	if _, err := loader.FindStackKitDir(name); err != nil {
		return []models.ValidationError{{
			Path:    "stackkit",
			Message: "stackkit not found: " + name,
			Code:    "STACKKIT_NOT_FOUND",
		}}
	}
	return nil
}

func validatePartialMode(partial map[string]interface{}) []models.ValidationError {
	mode, ok := partial["mode"].(string)
	if !ok || mode == "" {
		return nil
	}
	if !models.IsKnownInstallMode(mode) {
		return []models.ValidationError{{
			Path:    "mode",
			Message: "invalid mode '" + mode + "', expected bare, bootstrapped, or advanced",
			Code:    "INVALID_MODE",
		}}
	}
	return nil
}

func validatePartialNetwork(partial map[string]interface{}) (errors, warnings []models.ValidationError) {
	network, ok := partial["network"].(map[string]interface{})
	if !ok {
		return nil, nil
	}
	if netMode, ok := network["mode"].(string); ok {
		validNetModes := map[string]bool{"local": true, "public": true, "hybrid": true}
		if !validNetModes[netMode] {
			warnings = append(warnings, models.ValidationError{
				Path:    "network.mode",
				Message: "unusual network mode '" + netMode + "', expected local/public/hybrid",
				Code:    "UNUSUAL_NET_MODE",
			})
		}
	}
	if subnet, ok := network["subnet"].(string); ok && subnet != "" {
		if _, _, err := net.ParseCIDR(subnet); err != nil {
			errors = append(errors, models.ValidationError{
				Path:    "network.subnet",
				Message: "subnet must be in valid CIDR notation (e.g., 172.20.0.0/16)",
				Code:    "INVALID_SUBNET",
			})
		}
	}
	return errors, warnings
}

func validatePartialName(partial map[string]interface{}) []models.ValidationError {
	name, ok := partial["name"].(string)
	if !ok || name == "" {
		return nil
	}
	if !stackKitNamePattern.MatchString(name) {
		return []models.ValidationError{{
			Path:    "name",
			Message: "invalid name '" + name + "' — must match ^[a-z0-9][a-z0-9-]*[a-z0-9]$",
			Code:    "INVALID_NAME",
		}}
	}
	return nil
}

func validatePartialEmail(partial map[string]interface{}) []models.ValidationError {
	email, ok := partial["email"].(string)
	if !ok || email == "" {
		return nil
	}
	if _, err := mail.ParseAddress(email); err != nil {
		return []models.ValidationError{{
			Path:    "email",
			Message: "invalid email format: '" + email + "'",
			Code:    "INVALID_EMAIL",
		}}
	}
	return nil
}

// domainPattern matches valid domain names (RFC 1123)
var domainPattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)+$`)

func validatePartialDomain(partial map[string]interface{}) []models.ValidationError {
	domain, ok := partial["domain"].(string)
	if !ok || domain == "" {
		return nil
	}
	if !domainPattern.MatchString(domain) {
		return []models.ValidationError{{
			Path:    "domain",
			Message: "invalid domain format: '" + domain + "' — must be a valid hostname (e.g., example.com)",
			Code:    "INVALID_DOMAIN",
		}}
	}
	return nil
}

func validatePartialCompute(partial map[string]interface{}) []models.ValidationError {
	compute, ok := partial["compute"].(map[string]interface{})
	if !ok {
		return nil
	}
	if tier, ok := compute["tier"].(string); ok {
		validTiers := map[string]bool{"low": true, "standard": true, "high": true}
		if !validTiers[tier] {
			return []models.ValidationError{{
				Path:    "compute.tier",
				Message: "invalid compute tier '" + tier + "', expected low/standard/high",
				Code:    "INVALID_COMPUTE_TIER",
			}}
		}
	}
	return nil
}

func validatePartialSSH(partial map[string]interface{}) []models.ValidationError {
	ssh, ok := partial["ssh"].(map[string]interface{})
	if !ok {
		return nil
	}
	var errs []models.ValidationError
	if port, ok := ssh["port"].(float64); ok {
		if port < 1 || port > 65535 {
			errs = append(errs, models.ValidationError{
				Path:    "ssh.port",
				Message: "SSH port must be between 1 and 65535",
				Code:    "INVALID_SSH_PORT",
			})
		}
	}
	if user, ok := ssh["user"].(string); ok && user != "" {
		if strings.ContainsAny(user, " \t/\\") {
			errs = append(errs, models.ValidationError{
				Path:    "ssh.user",
				Message: "SSH user contains invalid characters",
				Code:    "INVALID_SSH_USER",
			})
		}
	}
	return errs
}

func validatePartialNodes(partial map[string]interface{}) []models.ValidationError {
	nodes, ok := partial["nodes"].([]interface{})
	if !ok {
		return nil
	}
	var errs []models.ValidationError
	namesSeen := make(map[string]bool)
	for i, n := range nodes {
		node, ok := n.(map[string]interface{})
		if !ok {
			continue
		}
		prefix := "nodes[" + strings.Repeat("", 0) + fmt.Sprintf("%d", i) + "]"
		if nodeName, ok := node["name"].(string); ok {
			if namesSeen[nodeName] {
				errs = append(errs, models.ValidationError{
					Path:    prefix + ".name",
					Message: "duplicate node name: '" + nodeName + "'",
					Code:    "DUPLICATE_NODE_NAME",
				})
			}
			namesSeen[nodeName] = true
		}
		if role, ok := node["role"].(string); ok {
			if !models.IsKnownNodeRole(role) {
				errs = append(errs, models.ValidationError{
					Path:    prefix + ".role",
					Message: "invalid node role '" + role + "', expected main/worker/storage/control-plane/standalone",
					Code:    "INVALID_NODE_ROLE",
				})
			}
		}
	}
	return errs
}
