package stackkitmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gopkg.in/yaml.v3"
)

type configSetInput struct {
	BaseDir               string `json:"base_dir,omitempty" jsonschema:"workspace directory"`
	SpecPath              string `json:"spec_path,omitempty" jsonschema:"target stack spec path"`
	YAML                  string `json:"yaml" jsonschema:"complete StackSpec v2 content"`
	ExpectedSpecHash      string `json:"expected_spec_hash,omitempty" jsonschema:"exact current CUE-normalized sha256 spec hash required when replacing existing intent"`
	OperationConfirmation string `json:"operation_confirmation" jsonschema:"exact operation ID stackkit.config.set"`
	OwnerApproved         bool   `json:"owner_approved" jsonschema:"explicit local Owner approval"`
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
	if document.Version == stackspecmigration.SourceVersionV1 {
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
