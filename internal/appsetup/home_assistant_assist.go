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
)

type assistConfigEntry struct {
	ID         string  `json:"entry_id"`
	Domain     string  `json:"domain"`
	DisabledBy *string `json:"disabled_by"`
	State      string  `json:"state"`
}

type assistConfigFlow struct {
	ID      string `json:"flow_id"`
	Kind    string `json:"type"`
	Handler string `json:"handler"`
	Step    string `json:"step_id"`
	Schema  []struct {
		Name     string `json:"name"`
		Selector struct {
			Select struct {
				Multiple bool `json:"multiple"`
				Options  []struct {
					Value string `json:"value"`
				} `json:"options"`
			} `json:"select"`
		} `json:"selector"`
	} `json:"data_schema"`
	Result assistConfigEntry `json:"result"`
}

func (f assistConfigFlow) offersAssist() bool {
	if f.Step != "user" || len(f.Schema) != 1 || f.Schema[0].Name != "llm_hass_api" ||
		!f.Schema[0].Selector.Select.Multiple {
		return false
	}
	for _, option := range f.Schema[0].Selector.Select.Options {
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
	var start assistConfigFlow
	if err := homeAssistantJSONRequest(ctx, client, origin, http.MethodPost, assistFlowPath, map[string]string{"handler": "mcp_server"}, access, &start); err != nil ||
		start.Kind != "form" || start.Handler != "mcp_server" || !haConnectorID.MatchString(start.ID) {
		return assistSetupRequired
	}
	ownFlow := assistFlowPath + "/" + start.ID
	var finish assistConfigFlow
	defer func() {
		if finish.Kind == "create_entry" {
			return
		}
		// Abort just this unfinished form, including on timeout.
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer stop()
		_ = homeAssistantJSONRequest(cleanup, client, origin, http.MethodDelete, ownFlow, nil, access, nil)
	}()
	if !start.offersAssist() {
		return assistSetupRequired
	}
	if entry, ok := read(); !ok || entry.ID != "" {
		return assistSetupRequired
	}
	selection := map[string][]string{"llm_hass_api": {"assist"}}
	if err := homeAssistantJSONRequest(ctx, client, origin, http.MethodPost, ownFlow, selection, access, &finish); err != nil || finish.Kind != "create_entry" ||
		finish.Result.Domain != "mcp_server" || finish.Result.ID == "" {
		return assistSetupRequired
	}
	if entry, ok := read(); !ok || entry.ID != finish.Result.ID {
		return assistSetupRequired
	}
	return assistEntryCreated
}
