package appsetup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

type haConfigDetail struct {
	State       string   `json:"state"`
	Version     string   `json:"version"`
	ExternalURL string   `json:"external_url"`
	Components  []string `json:"components"`
}

type haConfigEntryRaw struct {
	EntryID    string  `json:"entry_id"`
	Domain     string  `json:"domain"`
	Title      string  `json:"title"`
	State      string  `json:"state"`
	DisabledBy *string `json:"disabled_by"`
}

type haFlowProgressDecoded struct {
	FlowID  string `json:"flow_id"`
	Handler string `json:"handler"`
	StepID  string `json:"step_id"`
	Context struct {
		Source            string         `json:"source"`
		TitlePlaceholders map[string]any `json:"title_placeholders"`
	} `json:"context"`
}

type haFlowResponse struct {
	FlowID      string              `json:"flow_id"`
	Type        string              `json:"type"`
	Handler     string              `json:"handler"`
	StepID      string              `json:"step_id"`
	Reason      string              `json:"reason"`
	URL         string              `json:"url"`
	Errors      map[string]string   `json:"errors"`
	MenuOptions []string            `json:"menu_options"`
	Result      haConfigEntryRaw    `json:"result"`
	DataSchema  []haFlowSchemaField `json:"data_schema"`
}

type haFlowSchemaField struct {
	Name        string           `json:"name"`
	Type        string           `json:"type"`
	Options     json.RawMessage  `json:"options"`
	Selector    *haFieldSelector `json:"selector,omitempty"`
	Default     json.RawMessage  `json:"default"`
	Description struct {
		Suggested json.RawMessage `json:"suggested_value"`
	} `json:"description"`
}

// SelectSelector fields in Home Assistant use selector.select.options.
// Legacy Voluptuous fields publish their options directly on the field.
type haFieldSelector struct {
	Select struct {
		Options json.RawMessage `json:"options"`
	} `json:"select"`
}

type haNetworkPosture int

const (
	haNetworkUnknown haNetworkPosture = iota
	haNetworkDockerBridge
)

type haCloudGoogleStatus struct {
	Observed         bool
	LoggedIn         bool
	GoogleEnabled    bool
	GoogleRegistered bool
}

type haRuntimeFacts struct {
	networkPosture   haNetworkPosture
	cloudGoogle      haCloudGoogleStatus
	knxConnected     *bool
	knxTunnelCreated bool
}

type haSnapshot struct {
	summary            HomeAssistantOwnerSessionSummary
	components         map[string]bool
	entries            map[string][]SmartHomeIntegrationEntry
	flows              map[string][]SmartHomeIntegrationFlowSummary
	appCreds           haCredentialIndex
	facts              haRuntimeFacts
	homeKitBridgeLANIP string
}

func (s *haSnapshot) dockerBridgeIsolated() bool {
	return s != nil && s.facts.networkPosture == haNetworkDockerBridge
}

func (s *haSnapshot) homeKitBridgeCompanionActive() bool {
	return s != nil && strings.TrimSpace(s.homeKitBridgeLANIP) != ""
}

// ValidateSmartHomeEcosystemFilter validates "all" or one supported ecosystem.
func ValidateSmartHomeEcosystemFilter(ecosystem string) (string, error) {
	ecosystem = strings.TrimSpace(strings.ToLower(ecosystem))
	if ecosystem == "" || ecosystem == "all" {
		return "all", nil
	}
	if slices.Contains(SupportedSmartHomeEcosystems(), ecosystem) {
		return ecosystem, nil
	}
	return "", fmt.Errorf("unsupported smart-home ecosystem %q (expected all or one of: %s)", ecosystem, strings.Join(SupportedSmartHomeEcosystems(), ", "))
}

// InspectHomeAssistantIntegrations reads live per-ecosystem and per-path state
// from Home Assistant (and merges any node-local direct Loxone observation).
// It performs zero writes.
func InspectHomeAssistantIntegrations(
	ctx context.Context,
	client *http.Client,
	baseURL, token, expectedVersion string,
	target HomeAssistantIntegrationTarget,
	ecosystemFilter string,
	loxone *LoxoneDirectObservation,
) (SmartHomeIntegrationsInspectResult, error) {
	filter, err := ValidateSmartHomeEcosystemFilter(ecosystemFilter)
	if err != nil {
		return SmartHomeIntegrationsInspectResult{}, err
	}
	baseURL, err = normalizeHomeAssistantBaseURL(baseURL)
	if err != nil {
		return SmartHomeIntegrationsInspectResult{}, err
	}
	if strings.TrimSpace(token) == "" {
		return SmartHomeIntegrationsInspectResult{}, errors.New("Home Assistant integration inspection requires an authenticated session token")
	}
	if client == nil {
		client = NewImmichHTTPClient()
		defer client.CloseIdleConnections()
	}
	client = cloneHomeAssistantHTTPClient(client)
	snap, err := readHomeAssistantIntegrationSnapshot(ctx, client, baseURL, token, expectedVersion, target, filter)
	if err != nil {
		return SmartHomeIntegrationsInspectResult{}, err
	}
	targets := SupportedSmartHomeEcosystems()
	if filter != "all" {
		targets = []string{filter}
	}
	reports := make([]SmartHomeIntegrationReport, 0, len(targets))
	for _, ecosystem := range targets {
		reports = append(reports, buildEcosystemReport(ecosystem, &snap, loxone))
	}
	summary := snap.summary
	return SmartHomeIntegrationsInspectResult{
		SchemaVersion: SmartHomeIntegrationsResultSchema,
		Mode:          "inspect",
		HomeAssistant: &summary,
		Integrations:  reports,
	}, nil
}

// BuildDirectLoxoneInspectResult returns a read-only Loxone report without
// requiring an active Home Assistant session, proving direct vs HA-mediated
// separation when inspecting Loxone directly.
func BuildDirectLoxoneInspectResult(loxone *LoxoneDirectObservation) SmartHomeIntegrationsInspectResult {
	return SmartHomeIntegrationsInspectResult{
		SchemaVersion: SmartHomeIntegrationsResultSchema,
		Mode:          "inspect",
		AuthSource:    "direct-loxone-only",
		Integrations:  []SmartHomeIntegrationReport{buildEcosystemReport(EcosystemLoxone, nil, loxone)},
	}
}

func readHomeAssistantIntegrationSnapshot(
	ctx context.Context,
	client *http.Client,
	baseURL, token, expectedVersion string,
	target HomeAssistantIntegrationTarget,
	ecosystem string,
) (haSnapshot, error) {
	var cfg haConfigDetail
	if err := homeAssistantJSONRequest(ctx, client, baseURL, http.MethodGet, "/api/config", nil, token, &cfg); err != nil {
		return haSnapshot{}, fmt.Errorf("Home Assistant config readback failed: %w", err)
	}
	version := strings.TrimSpace(cfg.Version)
	if expectedVersion != "" && version != expectedVersion {
		return haSnapshot{}, fmt.Errorf("Home Assistant version %q did not match admitted version %q", version, expectedVersion)
	}
	if !strings.EqualFold(strings.TrimSpace(cfg.State), "RUNNING") {
		return haSnapshot{}, errors.New("Home Assistant is not in RUNNING state")
	}
	var rawEntries []haConfigEntryRaw
	if err := homeAssistantJSONRequest(ctx, client, baseURL, http.MethodGet, "/api/config/config_entries/entry", nil, token, &rawEntries); err != nil {
		return haSnapshot{}, fmt.Errorf("Home Assistant config entries readback failed: %w", err)
	}
	components := make(map[string]bool, len(cfg.Components))
	for _, c := range cfg.Components {
		components[strings.TrimSpace(c)] = true
	}
	entries := map[string][]SmartHomeIntegrationEntry{}
	for _, e := range rawEntries {
		item := SmartHomeIntegrationEntry{
			EntryID: e.EntryID,
			Domain:  e.Domain,
			Title:   e.Title,
			State:   e.State,
		}
		if e.DisabledBy != nil {
			item.DisabledBy = *e.DisabledBy
		}
		entries[e.Domain] = append(entries[e.Domain], item)
	}
	rawFlows, appCreds, facts, err := homeAssistantDiscovery(ctx, client, baseURL, token, haDiscoveryScope{
		managedBridge: target.ManagedBridge,
		credentials:   components["application_credentials"] && (ecosystem == "all" || ecosystem == EcosystemSmartThings || ecosystem == EcosystemGoogleHome),
		network:       ecosystem == "all" || ecosystem == EcosystemAppleHomeKit || ecosystem == EcosystemKNX,
		google:        components["cloud"] && (ecosystem == "all" || ecosystem == EcosystemGoogleHome),
		knx:           hasLoadedEntry(entries["knx"]) && (ecosystem == "all" || ecosystem == EcosystemKNX),
	})
	if err != nil {
		return haSnapshot{}, err
	}
	flows := map[string][]SmartHomeIntegrationFlowSummary{}
	for _, f := range rawFlows {
		title, _ := f.Context.TitlePlaceholders["name"].(string)
		if title == "" {
			title, _ = f.Context.TitlePlaceholders["title"].(string)
		}
		flows[f.Handler] = append(flows[f.Handler], SmartHomeIntegrationFlowSummary{
			FlowID:  f.FlowID,
			Handler: f.Handler,
			StepID:  f.StepID,
			Source:  f.Context.Source,
			Title:   title,
		})
	}
	extURL := homeAssistantFrontendOrigin(cfg.ExternalURL)
	return haSnapshot{
		summary: HomeAssistantOwnerSessionSummary{
			Version:                      version,
			State:                        strings.TrimSpace(cfg.State),
			ExternalURL:                  extURL,
			ExternalURLHTTPS:             strings.HasPrefix(extURL, "https://"),
			CloudComponentLoaded:         components["cloud"],
			ApplicationCredentialsLoaded: components["application_credentials"],
			DefaultConfigLoaded:          components["default_config"],
			ConfigEntryCount:             len(rawEntries),
		},
		components:         components,
		entries:            entries,
		flows:              flows,
		appCreds:           appCreds,
		facts:              facts,
		homeKitBridgeLANIP: strings.TrimSpace(target.HomeKitBridgeLANIP),
	}, nil
}
