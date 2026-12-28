package stackkitmcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"github.com/kombifyio/stackkits/internal/stackblueprint"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (a *App) blueprintExport(_ context.Context, _ *mcp.CallToolRequest, in specPathInput) (*mcp.CallToolResult, any, error) {
	baseDir, err := a.workspaceDir(in.BaseDir)
	if err != nil {
		return nil, nil, err
	}
	target, _, err := resolveStackSpecReadPath(baseDir, firstNonEmpty(in.SpecPath, config.GetDefaultSpecPath()))
	if err != nil {
		return nil, nil, err
	}
	path, err := filepath.Rel(baseDir, target)
	if err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(baseDir)
	if err != nil {
		return nil, nil, err
	}
	data, err := stackblueprint.ExportFile(root.FS(), filepath.ToSlash(path), a.opts.Version)
	if err = errors.Join(err, root.Close()); err != nil {
		return nil, nil, err
	}
	result := TextResult(string(data))
	result.StructuredContent = json.RawMessage(data)
	return result, nil, nil
}

type blueprintProfileInput struct {
	Profile    string   `json:"profile,omitempty" jsonschema:"Released profile ID. Leave empty to list the profiles."`
	SetupLevel string   `json:"setup_level,omitempty" jsonschema:"Requested setup level: clean or identity or tailored."`
	With       []string `json:"with,omitempty" jsonschema:"Optional workload IDs offered by this profile."`
}

func (a *App) blueprintProfile(_ context.Context, _ *mcp.CallToolRequest, in blueprintProfileInput) (*mcp.CallToolResult, any, error) {
	if in.Profile == "" && in.SetupLevel != "" {
		return nil, nil, errors.New("choose a profile before setting its setup level")
	}
	data, err := stackblueprint.Profile(in.Profile, firstNonEmpty(in.SetupLevel, "identity"), in.With)
	if err != nil {
		return nil, nil, err
	}
	result := TextResult(string(data))
	result.StructuredContent = json.RawMessage(data)
	return result, nil, nil
}

func (a *App) blueprintGallery(_ context.Context, _ *mcp.CallToolRequest, in specPathInput) (*mcp.CallToolResult, any, error) {
	baseDir, err := a.workspaceDir(in.BaseDir)
	if err != nil {
		return nil, nil, err
	}
	if in.SpecPath != "" {
		if _, err := resolveWorkspacePath(baseDir, in.SpecPath); err != nil {
			return nil, nil, err
		}
	}
	gallery, err := stackblueprint.Gallery()
	if err != nil {
		return nil, nil, err
	}
	report := gallery.Inspect(baseDir, in.SpecPath, a.opts.Version)
	return JSONResult(report), report, nil
}

type blueprintPreviewInput struct {
	specPathInput
	PublicationDigest *string `json:"publication_digest,omitempty" jsonschema:"Exact public gallery digest. Requires a fresh locally pinned index. Omit for a private file."`
	BlueprintPath     string  `json:"blueprint_path" jsonschema:"path to the StackBlueprint JSON"`
	BindingPath       string  `json:"binding_path" jsonschema:"path to the local DeploymentBinding JSON"`
	InventoryPath     string  `json:"inventory_path,omitempty" jsonschema:"optional path to an observed Inventory document"`
}

func (a *App) blueprintPreview(_ context.Context, _ *mcp.CallToolRequest, in blueprintPreviewInput) (*mcp.CallToolResult, any, error) {
	baseDir, err := a.workspaceDir(in.BaseDir)
	if err != nil {
		return nil, nil, err
	}
	read := func(path string) ([]byte, error) {
		target, err := resolveWorkspacePath(baseDir, path)
		if err != nil {
			return nil, err
		}
		return readWorkspaceFile(baseDir, target)
	}
	var documents [2][]byte
	for index, path := range []string{in.BlueprintPath, in.BindingPath} {
		if documents[index], err = read(path); err != nil {
			return nil, nil, err
		}
	}
	blueprint, err := stackblueprint.Parse(documents[0])
	if err != nil {
		return nil, nil, err
	}
	binding, err := stackblueprint.ParseBinding(documents[1])
	if err != nil {
		return nil, nil, err
	}
	inventory, err := readValidationInventory(baseDir, in.InventoryPath)
	if err != nil {
		return nil, nil, err
	}
	specPath := firstNonEmpty(in.SpecPath, config.GetDefaultSpecPath())
	target, err := resolveWorkspacePath(baseDir, specPath)
	if err != nil {
		return nil, nil, err
	}
	if in.SpecPath == "" {
		loader := config.NewLoader(baseDir)
		target, _, _, err = loader.ResolveStackSpecPathForRead(loader.DefaultStackSpecPath())
		if err != nil {
			return nil, nil, err
		}
	}
	profile, err := runtimeprofile.FromBootEnv()
	if err != nil {
		return nil, nil, err
	}
	previewer, err := stackblueprint.NewPreviewer(a.opts.Version)
	if err != nil {
		return nil, nil, err
	}
	input := stackblueprint.PreviewInput{Blueprint: blueprint, Binding: binding, Inventory: inventory, DataProfile: profile}
	if in.PublicationDigest != nil {
		if *in.PublicationDigest == "" {
			return nil, nil, errors.New("a public preview requires the publication digest")
		}
		input.PublicationDigest = *in.PublicationDigest
	}
	if err := previewer.ReadWorkspace(baseDir, target, &input); err != nil {
		return nil, nil, err
	}
	if in.SpecPath != "" && input.Current == nil {
		return nil, nil, &os.PathError{Op: "read StackSpec", Path: in.SpecPath, Err: os.ErrNotExist}
	}
	preview, err := previewer.Preview(input)
	if err != nil {
		return nil, nil, err
	}
	return JSONResult(preview), preview, nil
}
