package appsetup

import (
	"context"
	"net/http"
	"time"
)

const (
	assistSetupRequired = "setup_required"
	assistEntryPresent  = "present"
	assistEntryCreated  = "created"
	assistEntryPath     = "/api/config/config_entries/entry"
	assistFlowPath      = "/api/config/config_entries/flow"
	assistOptionsPath   = "/api/config/config_entries/options/flow"
)

type assistConfigEntry struct {
	ID         string  `json:"entry_id"`
	Domain     string  `json:"domain"`
	DisabledBy *string `json:"disabled_by"`
	State      string  `json:"state"`
}

type assistConfigFlow struct {
	ID      string            `json:"flow_id"`
	Kind    string            `json:"type"`
	Handler string            `json:"handler"`
	Step    string            `json:"step_id"`
	Schema  []assistFlowField `json:"data_schema"`
	Result  assistConfigEntry `json:"result"`
}

type assistFlowField struct {
	Name     string `json:"name"`
	Selector struct {
		Select *struct {
			Multiple bool `json:"multiple"`
			Options  []struct {
				Value string `json:"value"`
			} `json:"options"`
		} `json:"select"`
	} `json:"selector"`
}

// offersAssist reports the options form that can narrow the connection to
// Assist, and to nothing this review does not know.
func (f assistConfigFlow) offersAssist() bool {
	if f.Kind != "form" || f.Step != "init" || !haConnectorID.MatchString(f.ID) || len(f.Schema) != 4 {
		return false
	}
	fields := map[string]assistFlowField{}
	for _, field := range f.Schema {
		fields[field.Name] = field
	}
	for _, name := range []string{"all_llm_apis", "require_admin", "read_only"} {
		if _, ok := fields[name]; !ok {
			return false
		}
	}
	selection := fields["llm_hass_api"].Selector.Select
	if selection == nil || !selection.Multiple {
		return false
	}
	for _, option := range selection.Options {
		if option.Value == "assist" {
			return true
		}
	}
	return false
}

// setupHomeAssistantAssist runs only for an explicitly reviewed enrollment.
// The MCP configuration is independent of the local key. A missing or
// ambiguous result leaves setup for the owner, never a repeated submission.
// The host still checks the actual MCP tools before offering agent access.
//
// Home Assistant creates the connection with every tool interface it knows and
// lets the owner narrow it afterwards. This setup narrows it to Assist at once
// and removes the connection it made when that is not confirmed.
func setupHomeAssistantAssist(ctx context.Context, client *http.Client, origin, access, version string, allowCreate bool) string {
	// A supported application update can retain local owner access even
	// when its MCP configuration protocol has not yet been reviewed.
	if version != HomeAssistantPinnedVersion {
		return assistSetupRequired
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	read := func() (assistConfigEntry, bool) {
		var entries []assistConfigEntry
		var found assistConfigEntry
		if err := homeAssistantJSONRequest(ctx, client, origin, http.MethodGet, assistEntryPath, nil, access, &entries); err != nil || entries == nil {
			return found, false
		}
		for _, entry := range entries {
			if entry.Domain == "" || entry.ID == "" {
				return found, false
			}
			if entry.Domain != "mcp_server" {
				continue
			}
			if found.ID != "" || entry.DisabledBy != nil || entry.State != "loaded" {
				return found, false
			}
			found = entry
		}
		return found, true
	}
	if existing, ok := read(); !ok {
		return assistSetupRequired
	} else if existing.ID != "" {
		return assistEntryPresent
	}
	if !allowCreate {
		return assistSetupRequired
	}
	remove := func(path string) {
		// Also on timeout.
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer stop()
		_ = homeAssistantJSONRequest(cleanup, client, origin, http.MethodDelete, path, nil, access, nil)
	}
	var start assistConfigFlow
	if err := homeAssistantJSONRequest(ctx, client, origin, http.MethodPost, assistFlowPath, map[string]string{"handler": "mcp_server"}, access, &start); err != nil ||
		start.Kind != "form" || start.Handler != "mcp_server" || !haConnectorID.MatchString(start.ID) {
		return assistSetupRequired
	}
	ownFlow := assistFlowPath + "/" + start.ID
	if start.Step != "user" || len(start.Schema) != 0 {
		remove(ownFlow)
		return assistSetupRequired
	}
	if entry, ok := read(); !ok || entry.ID != "" {
		remove(ownFlow)
		return assistSetupRequired
	}
	var created assistConfigFlow
	if err := homeAssistantJSONRequest(ctx, client, origin, http.MethodPost, ownFlow, map[string]any{}, access, &created); err != nil || created.Kind != "create_entry" {
		remove(ownFlow)
		return assistSetupRequired
	}
	if created.Result.Domain != "mcp_server" || !haConnectorID.MatchString(created.Result.ID) {
		return assistSetupRequired
	}
	if !narrowToAssist(ctx, client, origin, access, created.Result.ID) {
		remove(assistEntryPath + "/" + created.Result.ID)
		return assistSetupRequired
	}
	if entry, ok := read(); !ok || entry.ID != created.Result.ID {
		return assistSetupRequired
	}
	return assistEntryCreated
}

func narrowToAssist(ctx context.Context, client *http.Client, origin, access, entryID string) bool {
	var options, saved assistConfigFlow
	if err := homeAssistantJSONRequest(ctx, client, origin, http.MethodPost, assistOptionsPath, map[string]string{"handler": entryID}, access, &options); err != nil || !options.offersAssist() {
		return false
	}
	err := homeAssistantJSONRequest(ctx, client, origin, http.MethodPost, assistOptionsPath+"/"+options.ID, map[string]any{
		"all_llm_apis": false, "llm_hass_api": []string{"assist"}, "require_admin": true, "read_only": false,
	}, access, &saved)
	return err == nil && saved.Kind == "create_entry"
}
