package architecturev2

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

// FindWorkspaceInventory discovers the single conventional workspace Inventory.
// The caller supplies the filesystem boundary, so MCP can confine symlinks to
// its workspace while CLI Apply retains its local filesystem behavior.
func FindWorkspaceInventory(workspace fs.FS) ([]byte, string, error) {
	candidates := []string{
		".stackkit/inventory.yaml",
		".stackkit/inventory.json",
		"inventory.yaml",
		"inventory.json",
	}
	var selected []string
	for _, path := range candidates {
		info, err := fs.Stat(workspace, path)
		switch {
		case err == nil && info.Mode().IsRegular():
			selected = append(selected, path)
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return nil, "", fmt.Errorf("inspect architecture v2 Inventory candidate %s: %w", path, err)
		}
	}
	if len(selected) > 1 {
		return nil, "", fmt.Errorf("architecture v2 Inventory is ambiguous; choose exactly one explicitly: %s", strings.Join(selected, ", "))
	}
	if len(selected) == 0 {
		return nil, "", nil
	}
	path := selected[0]
	data, err := fs.ReadFile(workspace, path)
	if err != nil {
		return nil, "", fmt.Errorf("read architecture v2 Inventory %s: %w", path, err)
	}
	return data, path, nil
}
