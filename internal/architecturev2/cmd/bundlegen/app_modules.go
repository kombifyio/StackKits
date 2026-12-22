package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/engine"
)

// productionAppModules names the modules/<slug> packages whose #AppModuleV3
// declaration renders the workload in production (ADR-0055 Stage 1). A curated
// application without an entry has no Compose project.
var productionAppModules = []string{
	"activepieces",
	"adguard-home",
	"anythingllm",
	"audiobookshelf",
	"browserless",
	"calagopus",
	"cloudreve",
	"comfyui",
	"dockur-windows",
	"docling",
	"dokuwiki",
	"emby",
	"ente-photos",
	"esphome",
	"euro-office",
	"forgejo",
	"forgejo-runner",
	"gitea",
	"guacamole",
	"hermes",
	"home-assistant",
	"immich",
	"immich#AppModuleV3Lite",
	"immich-kiosk",
	"immich-power-tools",
	"immich-public-proxy",
	"jellyfin",
	"litellm",
	"mosquitto",
	"n8n",
	"navidrome",
	"nextcloud",
	"ntfy-live",
	"ollama",
	"opencloud",
	"opencode",
	"openhab",
	"openhands",
	"paperclip",
	"paperless-ngx",
	"papra",
	"passbolt",
	"pelican",
	"pihole",
	"pterodactyl",
	"qdrant",
	"redroid",
	"roundcube",
	"searxng",
	"speechkit",
	"stalwart",
	"tika",
	"vaultwarden",
	"wiki",
	"woodpecker",
	"workbench-host",
	"zigbee2mqtt",
}

// writeAppModuleDeclarations exports each production declaration into the
// engine's embedded directory, so the installed CLI decodes JSON instead of
// evaluating CUE. A file no production module owns is removed.
func writeAppModuleDeclarations(repoFlag string) error {
	repoRoot, err := filepath.Abs(repoFlag)
	if err != nil {
		return err
	}
	directories := make([]string, len(productionAppModules))
	for index, slug := range productionAppModules {
		directories[index] = "modules/" + slug
	}
	exported, err := engine.ExportAppModulesV3(repoRoot, directories...)
	if err != nil {
		return err
	}
	owned := make(map[string]bool, len(exported))
	for index, raw := range exported {
		module, err := engine.DecodeAppModuleV3(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", directories[index], err)
		}
		var formatted bytes.Buffer
		if err := json.Indent(&formatted, raw, "", "  "); err != nil {
			return err
		}
		formatted.WriteByte('\n')
		name := module.ModuleRef + ".json"
		if err := writeProjectedSource(repoRoot, filepath.Join(engine.EmbeddedAppModuleV3Dir, name), formatted.Bytes()); err != nil {
			return err
		}
		owned[name] = true
	}
	entries, err := os.ReadDir(filepath.Join(repoRoot, filepath.FromSlash(engine.EmbeddedAppModuleV3Dir)))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if owned[entry.Name()] {
			continue
		}
		if err := removeProjectedSource(repoRoot, filepath.Join(engine.EmbeddedAppModuleV3Dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}
