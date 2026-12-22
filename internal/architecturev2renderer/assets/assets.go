// Package assets holds the governed configuration files a workload mounts
// read-only. None carries a secret.
package assets

import "embed"

//go:embed calagopus comfyui game hermes pelican pterodactyl roundcube speechkit
var files embed.FS

// Read returns one governed file by its path below this directory. A missing
// file is a build defect.
func Read(name string) string {
	body, err := files.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return string(body)
}

// ComfyUIWorkflows are the reviewed workflow templates in path order.
func ComfyUIWorkflows() []string {
	entries, err := files.ReadDir("comfyui/workflows")
	if err != nil {
		panic(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, "comfyui/workflows/"+entry.Name())
	}
	return names
}
