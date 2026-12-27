package stackkitmcp

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/config"
	cuepkg "github.com/kombifyio/stackkits/internal/cue"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/kombifyio/stackkits/pkg/models"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gopkg.in/yaml.v3"
)

type specPathInput struct {
	SpecPath string `json:"spec_path,omitempty" jsonschema:"path to stack-spec.yaml"`
	BaseDir  string `json:"base_dir,omitempty" jsonschema:"workspace or kit catalog root"`
}

type validateSpecInput struct {
	specPathInput
	InventoryPath string `json:"inventory_path,omitempty" jsonschema:"optional path to an observed Inventory document"`
}

func (a *App) validateSpec(ctx context.Context, req *mcp.CallToolRequest, in validateSpecInput) (*mcp.CallToolResult, any, error) {
	baseDir, err := a.workspaceDir(in.BaseDir)
	if err != nil {
		out := map[string]any{"valid": false, "error": err.Error()}
		return JSONResult(out), out, nil
	}
	specPath := firstNonEmpty(in.SpecPath, config.GetDefaultSpecPath())
	resolvedPath, _, pathErr := resolveStackSpecReadPath(baseDir, specPath)
	if pathErr != nil {
		out := map[string]any{"valid": false, "error": pathErr.Error()}
		return JSONResult(out), out, nil
	}
	rawSpec, readErr := readWorkspaceFile(baseDir, resolvedPath)
	if readErr != nil {
		out := map[string]any{"valid": false, "error": readErr.Error()}
		return JSONResult(out), out, nil
	}
	classified, classifyErr := stackspecmigration.Read(rawSpec)
	if classifyErr == nil && classified.Version == stackspecmigration.SourceVersionV1 {
		loader := config.NewLoader(baseDir)
		spec, loadErr := loader.LoadLegacyStackSpec(specPath)
		if loadErr != nil {
			out := map[string]any{"valid": false, "source_version": classified.Version, "error": loadErr.Error()}
			return JSONResult(out), out, nil
		}
		result, valErr := cuepkg.NewValidator(baseDir).ValidateSpec(spec)
		if valErr != nil {
			out := map[string]any{"valid": false, "source_version": classified.Version, "error": valErr.Error(), "stackkit": spec.StackKit}
			return JSONResult(out), out, nil
		}
		out := map[string]any{
			"valid": result.Valid, "errors": result.Errors, "warnings": result.Warnings,
			"source_version": classified.Version, "stackkit": spec.StackKit,
			"operational":        false,
			"migration_required": true,
			"validation_scope":   "legacy-read-only",
		}
		return JSONResult(out), out, nil
	}

	service, serviceErr := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(a.opts.Version))
	if serviceErr != nil {
		out := map[string]any{"valid": false, "error": serviceErr.Error()}
		return JSONResult(out), out, nil
	}
	inventory, err := readValidationInventory(baseDir, in.InventoryPath)
	if err != nil {
		out := map[string]any{"valid": false, "error": err.Error()}
		return JSONResult(out), out, nil
	}
	scope := "candidate-intent"
	if len(inventory) > 0 {
		scope = "candidate-resolution"
	}
	validation, validationErr := service.ValidateCandidate(architecturev2.ResolveInput{StackSpec: rawSpec, Inventory: inventory})
	out := struct {
		architecturev2.CandidateValidation
		SourceVersion   string `json:"source_version,omitempty"`
		StackKit        string `json:"stackkit,omitempty"`
		SpecHash        string `json:"spec_hash,omitempty"`
		SpecAccepted    bool   `json:"spec_accepted,omitempty"`
		ValidationScope string `json:"validation_scope"`
		Error           string `json:"error,omitempty"`
	}{ValidationScope: scope}
	if classifyErr == nil {
		out.SourceVersion = string(classified.Version)
	}
	if validationErr != nil {
		out.Errors = architecturev2.CandidateIssues(validationErr)
		if len(out.Errors) == 0 {
			out.Error = "StackKits candidate resolution is unavailable"
		}
	} else {
		out.CandidateValidation = validation
		out.SpecHash = out.NormalizedIntentHash
		if classified.V2 != nil {
			out.StackKit = string(classified.V2.KitProfile)
		}
		out.SpecAccepted = true
	}
	return JSONResult(out), out, nil
}

func readWorkspaceFile(baseDir, target string) ([]byte, error) {
	base, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.ReadFile(rel)
}

func readValidationInventory(baseDir, inventoryPath string) ([]byte, error) {
	if strings.TrimSpace(inventoryPath) == "" {
		root, err := os.OpenRoot(baseDir)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		data, path, err := architecturev2.FindWorkspaceInventory(root.FS())
		if err == nil && path != "" && len(bytes.TrimSpace(data)) == 0 {
			return nil, fmt.Errorf("architecture v2 Inventory %s is empty", path)
		}
		return data, err
	}
	target, err := resolveWorkspacePath(baseDir, inventoryPath)
	if err != nil {
		return nil, err
	}
	return readWorkspaceFile(baseDir, target)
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
