package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/agentsurface"
)

func main() {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentsurface gen: %v\n", err)
		os.Exit(1)
	}
	root, err := findRepoRoot(wd)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentsurface gen: %v\n", err)
		os.Exit(1)
	}
	surfaces, err := agentsurface.LoadPackageSurfaces(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentsurface gen: %v\n", err)
		os.Exit(1)
	}
	data, err := agentsurface.CatalogBytes(surfaces)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentsurface gen: %v\n", err)
		os.Exit(1)
	}
	path := filepath.Join(root, "internal", "agentsurface", "surfaces.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "agentsurface gen: %v\n", err)
		os.Exit(1)
	}
}

// findRepoRoot returns the nearest parent directory that holds go.mod.
func findRepoRoot(start string) (string, error) {
	dir := start
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found from %s", start)
		}
		dir = parent
	}
}
