package stackkitmcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/config"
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
	defer root.Close()
	data, err := stackblueprint.ExportFile(root.FS(), filepath.ToSlash(path), a.opts.Version)
	if err != nil {
		return nil, nil, err
	}
	result := TextResult(string(data))
	result.StructuredContent = json.RawMessage(data)
	return result, nil, nil
}
