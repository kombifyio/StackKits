package appsetup

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	// SmartHomeIntegrationRequestSchema is the closed private workspace request
	// schema for approved Smart Home ecosystem configuration.
	SmartHomeIntegrationRequestSchema = "stackkit.smart-home-integration-request/v1"
	// SmartHomeIntegrationsResultSchema is the secret-free readback and
	// configuration result schema emitted by `stackkit setup smart-home-integrations`.
	SmartHomeIntegrationsResultSchema = "stackkit.smart-home-integrations-result/v1"
)

// Supported Smart Home ecosystem identifiers alongside Home Assistant.
const (
	EcosystemSmartThings  = "smartthings"
	EcosystemLoxone       = "loxone"
	EcosystemKNX          = "knx"
	EcosystemGoogleHome   = "google-home"
	EcosystemAppleHomeKit = "apple-homekit"
	EcosystemMatter       = "matter"
)

// Supported integration sub-path identifiers. They explicitly separate direct
// vs HA-mediated paths, HomeKit Bridge vs HomeKit Device, and Google Home
// exposure vs Assistant SDK vs Nest SDM ingestion.
const (
	PathSmartThings             = "smartthings"
	PathLoxoneDirectImport      = "loxone-direct-import"
	PathLoxoneHomeAssistantCore = "loxone-ha-core"
	PathKNX                     = "knx"
	PathGoogleAssistantExposure = "google-assistant-exposure"
	PathGoogleAssistantSDK      = "google-assistant-sdk"
	PathGoogleNest              = "google-nest"
	PathHomeKitBridge           = "homekit-bridge"
	PathHomeKitDevice           = "homekit-device"
	PathMatter                  = "matter"
)

// SupportedSmartHomeEcosystems returns the canonical deterministic order of
// Smart Home ecosystems managed alongside Home Assistant.
func SupportedSmartHomeEcosystems() []string {
	return []string{
		EcosystemSmartThings,
		EcosystemLoxone,
		EcosystemKNX,
		EcosystemGoogleHome,
		EcosystemAppleHomeKit,
		EcosystemMatter,
	}
}

var (
	knxIndividualAddressPattern = regexp.MustCompile(`^(?:[0-9]|1[0-5])\.(?:[0-9]|1[0-5])\.(?:[0-9]|[1-9][0-9]|1[0-9]{2}|2[0-4][0-9]|25[0-5])$`)
	knxBackboneKeyPattern       = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)
	homeKitPairingCodePattern   = regexp.MustCompile(`^[0-9]{3}-[0-9]{2}-[0-9]{3}$`)
	homeAssistantDomainPattern  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	// High-risk HomeKit Bridge domains are refused unless the owner explicitly
	// opts in via allowHighRiskDomains.
	homeKitHighRiskDomains = map[string]bool{
		"lock":                true,
		"alarm_control_panel": true,
	}
	// Exact HomeKit Bridge SUPPORTED_DOMAINS allowlist from Home Assistant Core 2026.9.4
	// (homeassistant/components/homekit/config_flow.py).
	homeKitSupportedDomains = map[string]bool{
		"alarm_control_panel": true,
		"automation":          true,
		"binary_sensor":       true,
		"button":              true,
		"camera":              true,
		"climate":             true,
		"cover":               true,
		"demo":                true,
		"device_tracker":      true,
		"fan":                 true,
		"humidifier":          true,
		"input_boolean":       true,
		"input_button":        true,
		"input_select":        true,
		"lawn_mower":          true,
		"light":               true,
		"lock":                true,
		"media_player":        true,
		"person":              true,
		"remote":              true,
		"scene":               true,
		"script":              true,
		"select":              true,
		"sensor":              true,
		"switch":              true,
		"vacuum":              true,
		"valve":               true,
		"water_heater":        true,
	}
	// NEVER_BRIDGED_DOMAINS stripped by Home Assistant Core 2026.9.4 after
	// spawning accessory-mode entries. If includeDomains becomes empty after
	// stripping these, entityfilter.py falls back to exposing every entity.
	homeKitNeverBridgedDomains = map[string]bool{
		"camera": true,
	}
	// DOMAINS_NEED_ACCESSORY_MODE from Home Assistant Core 2026.9.4, which
	// spawn extra accessory-mode entries on separate HAP ports (21065+).
	homeKitAccessoryModeDomains = map[string]bool{
		"camera":       true,
		"lock":         true,
		"media_player": true,
		"remote":       true,
	}
)

// HomeAssistantOwnerSessionSummary describes the verified Home Assistant
// instance observed during integration inspection or configuration.
type HomeAssistantOwnerSessionSummary struct {
	Version                      string `json:"version"`
	State                        string `json:"state"`
	ExternalURL                  string `json:"externalUrl,omitempty"`
	ExternalURLHTTPS             bool   `json:"externalUrlHttps"`
	CloudComponentLoaded         bool   `json:"cloudComponentLoaded"`
	ApplicationCredentialsLoaded bool   `json:"applicationCredentialsLoaded"`
	DefaultConfigLoaded          bool   `json:"defaultConfigLoaded"`
	ConfigEntryCount             int    `json:"configEntryCount"`
}

// LoxoneDirectObservation carries secret-free node-local status for the
// existing read-only Loxone Miniserver import (`stackkit setup loxone-import`).
type LoxoneDirectObservation struct {
	CredentialFilePath    string `json:"credentialFilePath"`
	CredentialFilePresent bool   `json:"credentialFilePresent"`
	CredentialFileValid   bool   `json:"credentialFileValid"`
	HTTPSBaseURL          bool   `json:"httpsBaseUrl,omitempty"`
	CAPinned              bool   `json:"caPinned,omitempty"`
	Probed                bool   `json:"probed"`
	ProbeSucceeded        bool   `json:"probeSucceeded,omitempty"`
	RoomsObserved         int    `json:"roomsObserved,omitempty"`
	ControlsObserved      int    `json:"controlsObserved,omitempty"`
	Diagnostic            string `json:"diagnostic,omitempty"`
}

// SmartHomeIntegrationEntry is one secret-free Home Assistant config entry
// observed from `/api/config/config_entries/entry`.
type SmartHomeIntegrationEntry struct {
	EntryID    string `json:"entryId"`
	Domain     string `json:"domain"`
	Title      string `json:"title"`
	State      string `json:"state"`
	DisabledBy string `json:"disabledBy,omitempty"`
}

// SmartHomeIntegrationFlowSummary is one in-progress or discovered Home
// Assistant discovery flow observed over the config_entries/flow/progress WebSocket command.
// Home Assistant excludes user and reconfiguration flows from this list.
type SmartHomeIntegrationFlowSummary struct {
	FlowID  string `json:"flowId"`
	Handler string `json:"handler"`
	StepID  string `json:"stepId,omitempty"`
	Source  string `json:"source,omitempty"`
	Title   string `json:"title,omitempty"`
}

// SmartHomeIntegrationPrerequisite reports one explicit local network, cloud,
// consent, external service or credential prerequisite.
type SmartHomeIntegrationPrerequisite struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`      // local_network | cloud | guided_consent | external_service | credentials
	Satisfied string `json:"satisfied"` // yes | no | unknown
	Summary   string `json:"summary"`
}

// SmartHomeIntegrationPathStatus reports live state for one concrete path
// within an ecosystem (for example HomeKit Bridge vs HomeKit Device, or Google
// exposure vs Google Assistant SDK vs Google Nest).
type SmartHomeIntegrationPathStatus struct {
	ID                            string                            `json:"id"`
	DisplayName                   string                            `json:"displayName"`
	HADomain                      string                            `json:"haDomain,omitempty"`
	Mediation                     string                            `json:"mediation"` // ha-mediated | direct-read-only | unavailable-in-ha-core
	Direction                     string                            `json:"direction"` // ingestion | exposure | bidirectional | read-only-import
	Status                        string                            `json:"status"`
	Entries                       []SmartHomeIntegrationEntry       `json:"entries"`
	InProgressFlows               []SmartHomeIntegrationFlowSummary `json:"inProgressFlows"`
	ApplicationCredentialsPresent bool                              `json:"applicationCredentialsPresent"`
	GuidedConsentRequired         bool                              `json:"guidedConsentRequired"`
	LocalNetworkDependency        bool                              `json:"localNetworkDependency"`
	CloudDependency               bool                              `json:"cloudDependency"`
	Notes                         []string                          `json:"notes,omitempty"`
}

// SmartHomeIntegrationReport is the verified per-ecosystem readback.
type SmartHomeIntegrationReport struct {
	Ecosystem           string                             `json:"ecosystem"`
	DisplayName         string                             `json:"displayName"`
	Mediation           string                             `json:"mediation"` // ha-mediated | direct-read-only
	Direction           string                             `json:"direction"` // ingestion | exposure | bidirectional | dual-direction | read-only-import
	ReadOnly            bool                               `json:"readOnly"`
	Status              string                             `json:"status"`
	Prerequisites       []SmartHomeIntegrationPrerequisite `json:"prerequisites"`
	Paths               []SmartHomeIntegrationPathStatus   `json:"paths"`
	LoxoneDirect        *LoxoneDirectObservation           `json:"loxoneDirect,omitempty"`
	ExternalLimitations []string                           `json:"externalLimitations"`
	NextSteps           []string                           `json:"nextSteps,omitempty"`
}

// SmartHomeIntegrationsInspectResult is the top-level secret-free document
// returned by inspect and configure.
type SmartHomeIntegrationsInspectResult struct {
	SchemaVersion string                                 `json:"schemaVersion"`
	Mode          string                                 `json:"mode"`       // inspect | configure
	AuthSource    string                                 `json:"authSource"` // home-assistant-connector | home-assistant-owner-file | direct-loxone-only
	HomeAssistant *HomeAssistantOwnerSessionSummary      `json:"homeAssistant,omitempty"`
	Integrations  []SmartHomeIntegrationReport           `json:"integrations"`
	Configured    *SmartHomeIntegrationConfigureEvidence `json:"configured,omitempty"`
}

// SmartHomeIntegrationConfigureEvidence reports the exact outcome of an
// owner-approved configure operation. Secrets are never included.
type SmartHomeIntegrationConfigureEvidence struct {
	Ecosystem                     string   `json:"ecosystem"`
	Path                          string   `json:"path"`
	HADomain                      string   `json:"haDomain,omitempty"`
	Status                        string   `json:"status"` // configured | preserved | consent_required
	EntryID                       string   `json:"entryId,omitempty"`
	EntryState                    string   `json:"entryState,omitempty"`
	Created                       bool     `json:"created"`
	ExistingPreserved             bool     `json:"existingPreserved"`
	ApplicationCredentialsCreated bool     `json:"applicationCredentialsCreated,omitempty"`
	ConsentRequired               bool     `json:"consentRequired"`
	FlowID                        string   `json:"flowId,omitempty"`
	AuthorizeURL                  string   `json:"authorizeUrl,omitempty"`
	NextSteps                     []string `json:"nextSteps,omitempty"`
}

// SmartHomeIntegrationConfigureRequest is decoded strictly from a private
// workspace JSON file (mode 0600). Secret fields are cleared in memory after use.
type SmartHomeIntegrationConfigureRequest struct {
	SchemaVersion string `json:"schemaVersion"`
	Ecosystem     string `json:"ecosystem"`
	Path          string `json:"path"`

	KNX           *KNXIntegrationConfig           `json:"knx,omitempty"`
	Matter        *MatterIntegrationConfig        `json:"matter,omitempty"`
	HomeKitBridge *HomeKitBridgeIntegrationConfig `json:"homekitBridge,omitempty"`
	HomeKitDevice *HomeKitDeviceIntegrationConfig `json:"homekitDevice,omitempty"`
	OAuth         *OAuthIntegrationConfig         `json:"oauth,omitempty"`
}

// Zero clears sensitive fields in memory after configuration completes or fails.
func (r *SmartHomeIntegrationConfigureRequest) Zero() {
	if r == nil {
		return
	}
	if r.KNX != nil {
		r.KNX.UserPassword = ""
		r.KNX.DeviceAuthentication = ""
		r.KNX.BackboneKey = ""
	}
	if r.HomeKitDevice != nil {
		r.HomeKitDevice.PairingCode = ""
	}
	if r.OAuth != nil {
		r.OAuth.ClientSecret = ""
	}
}

// KNXIntegrationConfig drives HA Core 2026.9.4 `knx` config_flow.py.
type KNXIntegrationConfig struct {
	ConnectionType       string `json:"connectionType"` // automatic | tunneling | tunneling_tcp | tunneling_tcp_secure | routing | routing_secure
	Host                 string `json:"host,omitempty"`
	Port                 int    `json:"port,omitempty"`
	RouteBack            *bool  `json:"routeBack,omitempty"`
	LocalIP              string `json:"localIp,omitempty"`
	IndividualAddress    string `json:"individualAddress,omitempty"`
	MulticastGroup       string `json:"multicastGroup,omitempty"`
	MulticastPort        int    `json:"multicastPort,omitempty"`
	UserID               int    `json:"userId,omitempty"`
	UserPassword         string `json:"userPassword,omitempty"`
	DeviceAuthentication string `json:"deviceAuthentication,omitempty"`
	BackboneKey          string `json:"backboneKey,omitempty"`
	SyncLatencyTolerance int    `json:"syncLatencyTolerance,omitempty"`
}

// MatterIntegrationConfig drives HA Core 2026.9.4 `matter` config_flow.py.
type MatterIntegrationConfig struct {
	ServerURL string `json:"serverUrl"`
}

// HomeKitBridgeIntegrationConfig drives HA Core 2026.9.4 `homekit` config_flow.py.
type HomeKitBridgeIntegrationConfig struct {
	IncludeDomains       []string `json:"includeDomains"`
	AllowHighRiskDomains bool     `json:"allowHighRiskDomains,omitempty"`
}

// HomeKitDeviceIntegrationConfig pairs one already-discovered `homekit_controller` flow.
type HomeKitDeviceIntegrationConfig struct {
	FlowID       string `json:"flowId"`
	PairingCode  string `json:"pairingCode,omitempty"`
	StartPairing bool   `json:"startPairing,omitempty"`
}

// OAuthIntegrationConfig configures HA `application_credentials` and/or starts
// a guided OAuth config flow for `smartthings`, `google_assistant_sdk`, or `nest`.
type OAuthIntegrationConfig struct {
	CredentialName        string `json:"credentialName,omitempty"`
	ClientID              string `json:"clientId,omitempty"`
	ClientSecret          string `json:"clientSecret,omitempty"`
	StartOAuthFlow        bool   `json:"startOAuthFlow,omitempty"`
	ResumeFlowID          string `json:"resumeFlowId,omitempty"`
	TopicName             string `json:"topicName,omitempty"`
	TopicConfirmed        bool   `json:"topicConfirmed,omitempty"`
	SubscriptionName      string `json:"subscriptionName,omitempty"`
	Implementation        string `json:"implementation,omitempty"`
	CloudProjectID        string `json:"cloudProjectId,omitempty"`
	DeviceAccessProjectID string `json:"deviceAccessProjectId,omitempty"`
}

// WithHomeAssistantOwnerSession authenticates one standalone owner credentials
// session against Home Assistant, verifies owner+admin+version, invokes use
// with the transient access token, and revokes the refresh token before return.
func WithHomeAssistantOwnerSession(
	ctx context.Context,
	client *http.Client,
	baseURL, username, password, expectedVersion string,
	use func(accessToken, observedVersion string) error,
) (returnErr error) {
	username = strings.TrimSpace(username)
	expectedVersion = strings.TrimSpace(expectedVersion)
	if username == "" || strings.TrimSpace(password) == "" || expectedVersion == "" || use == nil {
		return errors.New("Home Assistant owner session requires username, password and expected version")
	}
	baseURL, err := normalizeHomeAssistantBaseURL(baseURL)
	if err != nil {
		return err
	}
	if client == nil {
		client = NewImmichHTTPClient()
		defer client.CloseIdleConnections()
	}
	client = cloneHomeAssistantHTTPClient(client)
	if err := verifyHomeAssistantWebSocketVersion(ctx, client, baseURL, expectedVersion); err != nil {
		return err
	}
	var refreshTokens []string
	var accessToken string
	defer func() {
		if cleanupErr := revokeHomeAssistantRefreshTokens(client, baseURL, refreshTokens); cleanupErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("Home Assistant session cleanup failed: %w", cleanupErr))
		}
		accessToken = ""
		password = ""
		for i := range refreshTokens {
			refreshTokens[i] = ""
		}
	}()
	authCode, err := homeAssistantCredentialLogin(ctx, client, baseURL, username, password)
	if err != nil {
		return err
	}
	tokens, err := exchangeHomeAssistantAuthCode(ctx, client, baseURL, strings.TrimSpace(authCode))
	if err != nil {
		return err
	}
	accessToken = strings.TrimSpace(tokens.AccessToken)
	refreshToken := strings.TrimSpace(tokens.RefreshToken)
	refreshTokens = rememberHomeAssistantRefreshToken(refreshTokens, refreshToken)
	if accessToken == "" || refreshToken == "" || !strings.EqualFold(strings.TrimSpace(tokens.TokenType), "bearer") {
		return errors.New("Home Assistant token exchange returned incomplete session credentials")
	}
	user, observedVersion, err := readHomeAssistantCurrentUser(ctx, client, baseURL, accessToken, expectedVersion)
	if err != nil {
		return err
	}
	if strings.TrimSpace(user.ID) == "" || user.IsOwner == nil || user.IsAdmin == nil || !*user.IsOwner || !*user.IsAdmin {
		return errors.New("Home Assistant login did not resolve to an owner administrator")
	}
	return use(accessToken, observedVersion)
}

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

// Only compare a per-service fingerprint for idempotent application registration.
// Neither the account identifier nor the client secret belongs in an observation.
type haCredentialIndex map[string]map[[sha256.Size]byte]bool

func (idx haCredentialIndex) contains(domain, id string) bool {
	return idx[domain][sha256.Sum256([]byte(strings.TrimSpace(id)))]
}

type haDiscoveryScope struct {
	managedBridge, credentials, network, google, knx bool
}

type haDiscoveryRead func(id int64, command string, shape byte, result any) error

// Home Assistant exposes discovery progress through WebSocket only. A GET at
// /flow/progress would ask for a single flow whose ID is literally "progress".
func homeAssistantDiscovery(ctx context.Context, client *http.Client, baseURL, token string, scope haDiscoveryScope) ([]haFlowProgressDecoded, haCredentialIndex, haRuntimeFacts, error) {
	wsCtx, cancel := context.WithTimeout(ctx, homeAssistantWebSocketTimeout)
	defer cancel()
	endpoint, err := homeAssistantWebSocketURL(baseURL)
	if err != nil {
		return nil, nil, haRuntimeFacts{}, err
	}
	conn, _, err := websocket.Dial(wsCtx, endpoint, &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return nil, nil, haRuntimeFacts{}, homeAssistantWebSocketError(wsCtx, "Home Assistant discovery connection failed", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "discovery complete")
	conn.SetReadLimit(homeAssistantBodyLimit)
	if err := authenticateHomeAssistantWS(wsCtx, conn, token); err != nil {
		return nil, nil, haRuntimeFacts{}, err
	}
	read := func(id int64, command string, shape byte, result any) error {
		if err := wsjson.Write(wsCtx, conn, map[string]any{"id": id, "type": command}); err != nil {
			return homeAssistantWebSocketError(wsCtx, "Home Assistant "+command+" request failed", err)
		}
		var response homeAssistantWSResult
		if err := wsjson.Read(wsCtx, conn, &response); err != nil {
			return homeAssistantWebSocketError(wsCtx, "Home Assistant "+command+" readback failed", err)
		}
		defer clear(response.Result)
		if response.ID != id || response.Type != "result" || !response.Success {
			return fmt.Errorf("Home Assistant %s command did not succeed", command)
		}
		if len(response.Result) == 0 || response.Result[0] != shape || json.Unmarshal(response.Result, result) != nil {
			return fmt.Errorf("Home Assistant %s returned an invalid result", command)
		}
		return nil
	}
	var flows []haFlowProgressDecoded
	if err := read(1, "config_entries/flow/progress", '[', &flows); err != nil {
		return nil, nil, haRuntimeFacts{}, err
	}
	credentials := make(haCredentialIndex)
	if scope.credentials {
		var items []struct {
			Domain   string `json:"domain"`
			ClientID string `json:"client_id"`
		}
		if err := read(2, "application_credentials/list", '[', &items); err != nil {
			return nil, nil, haRuntimeFacts{}, err
		}
		for _, item := range items {
			if item.ClientID == "" || item.Domain == "" {
				return nil, nil, haRuntimeFacts{}, errors.New("Home Assistant application credentials list lacks a domain or client ID")
			}
			if credentials[item.Domain] == nil {
				credentials[item.Domain] = make(map[[sha256.Size]byte]bool)
			}
			credentials[item.Domain][sha256.Sum256([]byte(strings.TrimSpace(item.ClientID)))] = true
		}
	}
	return flows, credentials, readHomeAssistantRuntimeFacts(read, scope), nil
}

// These optional observations share the authenticated discovery connection.
// Read only the booleans needed for this ecosystem, then discard raw replies.
// Missing commands, fields or permissions leave prerequisites unknown.
func readHomeAssistantRuntimeFacts(read haDiscoveryRead, scope haDiscoveryScope) haRuntimeFacts {
	var facts haRuntimeFacts
	if scope.managedBridge {
		facts.networkPosture = haNetworkDockerBridge
	}
	var repairs struct {
		Issues []struct {
			Domain  string `json:"domain"`
			IssueID string `json:"issue_id"`
		} `json:"issues"`
	}
	if scope.network && !scope.managedBridge && read(3, "repairs/list_issues", '{', &repairs) == nil {
		for _, issue := range repairs.Issues {
			if issue.Domain == "network" && issue.IssueID == "docker_host_network" {
				facts.networkPosture = haNetworkDockerBridge
				break
			}
		}
	}
	if scope.google {
		var cloudStatus struct {
			LoggedIn         bool `json:"logged_in"`
			GoogleRegistered bool `json:"google_registered"`
			Prefs            *struct {
				GoogleEnabled bool `json:"google_enabled"`
			} `json:"prefs"`
		}
		if read(4, "cloud/status", '{', &cloudStatus) == nil {
			facts.cloudGoogle = haCloudGoogleStatus{
				Observed:         true,
				LoggedIn:         cloudStatus.LoggedIn,
				GoogleEnabled:    cloudStatus.LoggedIn && cloudStatus.Prefs != nil && cloudStatus.Prefs.GoogleEnabled,
				GoogleRegistered: cloudStatus.LoggedIn && cloudStatus.GoogleRegistered,
			}
		}
	}
	if scope.knx {
		var data struct {
			ConnectionInfo struct {
				Connected *bool `json:"connected"`
			} `json:"connection_info"`
		}
		if read(5, "knx/get_base_data", '{', &data) == nil {
			facts.knxConnected = data.ConnectionInfo.Connected
		}
	}
	return facts
}

func haSchemaFieldOptions(schema []haFlowSchemaField, fieldName string) ([]string, bool) {
	for _, f := range schema {
		if f.Name != fieldName {
			continue
		}
		raw := f.Options
		if f.Selector != nil {
			raw = f.Selector.Select.Options
		}
		if len(raw) == 0 {
			return nil, false
		}
		var pairs [][]string
		if json.Unmarshal(raw, &pairs) == nil && len(pairs) > 0 {
			out := make([]string, 0, len(pairs))
			for _, pair := range pairs {
				if len(pair) > 0 && pair[0] != "" {
					out = append(out, pair[0])
				}
			}
			if len(out) > 0 {
				return out, true
			}
		}
		var plain []string
		if json.Unmarshal(raw, &plain) == nil && len(plain) > 0 {
			return plain, true
		}
		var objects []struct {
			Value string `json:"value"`
		}
		if json.Unmarshal(raw, &objects) == nil && len(objects) > 0 {
			out := make([]string, 0, len(objects))
			for _, obj := range objects {
				if obj.Value != "" {
					out = append(out, obj.Value)
				}
			}
			if len(out) > 0 {
				return out, true
			}
		}
		var mapped map[string]string
		if json.Unmarshal(raw, &mapped) == nil && len(mapped) > 0 {
			out := make([]string, 0, len(mapped))
			for k := range mapped {
				out = append(out, k)
			}
			return out, true
		}
	}
	return nil, false
}

func createHomeAssistantApplicationCredential(
	ctx context.Context,
	client *http.Client,
	baseURL, token, domain, name, clientID, clientSecret string,
) error {
	if domain == "" || clientID == "" || clientSecret == "" {
		return errors.New("application_credentials creation requires domain, clientId and clientSecret")
	}
	if strings.TrimSpace(name) == "" {
		name = "StackKits " + domain
	}
	wsCtx, cancel := context.WithTimeout(ctx, homeAssistantWebSocketTimeout)
	defer cancel()
	endpoint, err := homeAssistantWebSocketURL(baseURL)
	if err != nil {
		return err
	}
	conn, _, err := websocket.Dial(wsCtx, endpoint, &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return homeAssistantWebSocketError(wsCtx, "Home Assistant application_credentials create connection failed", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "application_credentials create complete")
	conn.SetReadLimit(homeAssistantWSLimit)
	if err := authenticateHomeAssistantWS(wsCtx, conn, token); err != nil {
		return err
	}
	payload := map[string]any{
		"id":            1,
		"type":          "application_credentials/create",
		"domain":        domain,
		"name":          strings.TrimSpace(name),
		"client_id":     clientID,
		"client_secret": clientSecret,
	}
	if err := wsjson.Write(wsCtx, conn, payload); err != nil {
		return homeAssistantWebSocketError(wsCtx, "Home Assistant application_credentials/create request failed", err)
	}
	var resp homeAssistantWSResult
	if err := wsjson.Read(wsCtx, conn, &resp); err != nil {
		return homeAssistantWebSocketError(wsCtx, "Home Assistant application_credentials/create readback failed", err)
	}
	defer clear(resp.Result)
	if resp.ID != 1 || resp.Type != "result" || !resp.Success {
		return fmt.Errorf("Home Assistant rejected application_credentials/create for domain %q", domain)
	}
	return nil
}

func authenticateHomeAssistantWS(ctx context.Context, conn *websocket.Conn, token string) error {
	var greeting homeAssistantWSGreeting
	if err := wsjson.Read(ctx, conn, &greeting); err != nil || greeting.Type != "auth_required" {
		return errors.New("Home Assistant WebSocket greeting failed")
	}
	if err := wsjson.Write(ctx, conn, map[string]string{"type": "auth", "access_token": token}); err != nil {
		return errors.New("Home Assistant WebSocket authentication write failed")
	}
	var auth homeAssistantWSAuthResult
	if err := wsjson.Read(ctx, conn, &auth); err != nil || auth.Type != "auth_ok" {
		return errors.New("Home Assistant WebSocket authentication was rejected")
	}
	return nil
}

func hasLoadedEntry(entries []SmartHomeIntegrationEntry) bool {
	for _, e := range entries {
		if e.State == "loaded" && e.DisabledBy == "" {
			return true
		}
	}
	return false
}

func entriesSlice(entries []SmartHomeIntegrationEntry) []SmartHomeIntegrationEntry {
	if entries == nil {
		return []SmartHomeIntegrationEntry{}
	}
	return entries
}

func flowsSlice(flows []SmartHomeIntegrationFlowSummary) []SmartHomeIntegrationFlowSummary {
	if flows == nil {
		return []SmartHomeIntegrationFlowSummary{}
	}
	return flows
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func buildEcosystemReport(ecosystem string, snap *haSnapshot, loxone *LoxoneDirectObservation) SmartHomeIntegrationReport {
	switch ecosystem {
	case EcosystemSmartThings:
		entries := entriesSlice(snap.entries["smartthings"])
		flows := flowsSlice(snap.flows["smartthings"])
		hasCreds := len(snap.appCreds["smartthings"]) > 0
		loaded := hasLoadedEntry(entries)
		status := "not_configured"
		switch {
		case loaded:
			status = "configured"
		case !snap.summary.CloudComponentLoaded:
			status = "prerequisite_missing"
		case len(entries) > 0:
			status = "error"
		case len(flows) > 0:
			status = "consent_required"
		}
		pathStatus := SmartHomeIntegrationPathStatus{
			ID:                            PathSmartThings,
			DisplayName:                   "Home Assistant SmartThings (OAuth2 Cloud Push)",
			HADomain:                      "smartthings",
			Mediation:                     "ha-mediated",
			Direction:                     "ingestion",
			Status:                        status,
			Entries:                       entries,
			InProgressFlows:               flows,
			ApplicationCredentialsPresent: hasCreds,
			GuidedConsentRequired:         true,
			LocalNetworkDependency:        false,
			CloudDependency:               true,
			Notes: []string{
				"Home Assistant Core 2026.9.4 SmartThings uses OAuth2 (`application_credentials` + `cloud` component) rather than legacy PATs.",
				"kombify Gateway also maintains a separate direct cloud status-only SmartThings adapter outside StackKits.",
			},
		}
		nextSteps := []string{}
		if !loaded {
			if !snap.summary.CloudComponentLoaded {
				nextSteps = append(nextSteps, "Ensure Home Assistant loads `cloud` (included in `default_config:`) before starting the SmartThings OAuth config flow.")
			}
			nextSteps = append(nextSteps, "Use the same owner file or verified connector for `stackkit setup smart-home-integrations configure --integration-file <file> --owner-approve --json` with ecosystem `smartthings` to register OAuth application credentials (if custom) and open the guided Samsung OAuth consent URL.")
		}
		return SmartHomeIntegrationReport{
			Ecosystem:   EcosystemSmartThings,
			DisplayName: "Samsung SmartThings",
			Mediation:   "ha-mediated",
			Direction:   "ingestion",
			ReadOnly:    false,
			Status:      status,
			Prerequisites: []SmartHomeIntegrationPrerequisite{
				{ID: "ha-cloud-component", Kind: "cloud", Satisfied: yesNo(snap.summary.CloudComponentLoaded), Summary: "Home Assistant `cloud` component loaded (checked by smartthings config_flow.py)."},
				{ID: "ha-external-https", Kind: "cloud", Satisfied: yesNo(snap.summary.ExternalURLHTTPS), Summary: "Publicly trusted HTTPS external URL (or Nabu Casa Cloud); self-signed certificates are rejected by Samsung SmartThings Cloud API."},
				{ID: "samsung-oauth-consent", Kind: "guided_consent", Satisfied: yesNo(loaded), Summary: "Owner interactive Samsung account OAuth consent in browser (never automated)."},
				{ID: "smartthings-api-plan", Kind: "external_service", Satisfied: "unknown", Summary: "Active Samsung SmartThings Developer/Business API plan (legacy free PATs deprecated by Samsung)."},
			},
			Paths: []SmartHomeIntegrationPathStatus{pathStatus},
			ExternalLimitations: []string{
				"Requires Samsung SmartThings Cloud API connectivity and an active Samsung API plan; no local-only SmartThings Hub API exists.",
				"Interactive Samsung account OAuth consent must be completed by the owner in a browser.",
				"Self-signed TLS certificates are not accepted for SmartThings OAuth callbacks.",
			},
			NextSteps: nextSteps,
		}

	case EcosystemLoxone:
		directStatus := "direct_unconfigured"
		if loxone != nil && loxone.CredentialFilePresent && loxone.CredentialFileValid {
			directStatus = "direct_ready"
			if loxone.Probed && !loxone.ProbeSucceeded {
				directStatus = "error"
			}
		}
		haEntries := []SmartHomeIntegrationEntry{}
		haFlows := []SmartHomeIntegrationFlowSummary{}
		haNote := "Home Assistant Core 2026.9.4 ships no built-in `loxone` integration; StackKits preserves the direct read-only Miniserver `LoxAPP3.json` import and never installs unverified HACS/custom integrations."
		haPathStatus := "unavailable_in_ha_core"
		if snap != nil {
			haEntries = entriesSlice(snap.entries["loxone"])
			haFlows = flowsSlice(snap.flows["loxone"])
			if hasLoadedEntry(haEntries) {
				haPathStatus = "custom_entry_observed"
				haNote = "A user-installed custom `loxone` integration entry was observed in Home Assistant and is left untouched."
			}
		} else {
			haNote = "Home Assistant was not queried (direct Loxone inspection only); Home Assistant Core ships no built-in `loxone` integration."
		}
		prereqs := []SmartHomeIntegrationPrerequisite{
			{ID: "loxone-lan-https", Kind: "local_network", Satisfied: func() string {
				if loxone != nil && loxone.Probed {
					return yesNo(loxone.ProbeSucceeded)
				}
				if loxone != nil && loxone.HTTPSBaseURL {
					return "unknown"
				}
				return "no"
			}(), Summary: "Local HTTPS reachability from the StackKits node to the Loxone Miniserver (`/data/LoxAPP3.json`), with optional pinned `caPem`."},
			{ID: "loxone-node-credential", Kind: "credentials", Satisfied: yesNo(loxone != nil && loxone.CredentialFilePresent && loxone.CredentialFileValid), Summary: "Node-local private `.stackkit/loxone-credential.json` (`stackkit.loxone-credential/v1`) with a least-privilege read-only Loxone user."},
		}
		nextSteps := []string{}
		if directStatus != "direct_ready" {
			nextSteps = append(nextSteps, "Place the private Miniserver access document at `.stackkit/loxone-credential.json` (mode 0600) with HTTPS `baseUrl`, read-only `user`, `password`, and optional `caPem`.")
		}
		nextSteps = append(nextSteps, "Import rooms and controls read-only into the household Home Graph with `stackkit setup loxone-import --credential-file .stackkit/loxone-credential.json --graph-file <home-graph.json> --json`.")
		return SmartHomeIntegrationReport{
			Ecosystem:     EcosystemLoxone,
			DisplayName:   "Loxone Miniserver",
			Mediation:     "direct-read-only",
			Direction:     "read-only-import",
			ReadOnly:      true,
			Status:        directStatus,
			Prerequisites: prereqs,
			Paths: []SmartHomeIntegrationPathStatus{
				{
					ID:                     PathLoxoneDirectImport,
					DisplayName:            "Direct Loxone Miniserver Structure Import (LoxAPP3.json, read-only)",
					Mediation:              "direct-read-only",
					Direction:              "read-only-import",
					Status:                 directStatus,
					Entries:                []SmartHomeIntegrationEntry{},
					InProgressFlows:        []SmartHomeIntegrationFlowSummary{},
					GuidedConsentRequired:  false,
					LocalNetworkDependency: true,
					CloudDependency:        false,
					Notes: []string{
						"Preserves existing `stackkit setup loxone-import` direct read-only HTTPS import of `/data/LoxAPP3.json`.",
						"Miniserver configuration stays owned by Loxone Config; StackKits never writes to a Miniserver.",
					},
				},
				{
					ID:                     PathLoxoneHomeAssistantCore,
					DisplayName:            "Home Assistant Core Built-in Loxone Integration",
					HADomain:               "loxone",
					Mediation:              "unavailable-in-ha-core",
					Direction:              "bidirectional",
					Status:                 haPathStatus,
					Entries:                haEntries,
					InProgressFlows:        haFlows,
					GuidedConsentRequired:  false,
					LocalNetworkDependency: true,
					CloudDependency:        false,
					Notes:                  []string{haNote},
				},
			},
			LoxoneDirect: loxone,
			ExternalLimitations: []string{
				"Home Assistant Core includes no official built-in Loxone integration; community integrations (such as PyLoxone/HACS) are not bundled or auto-installed by StackKits.",
				"Loxone Miniserver structure import (`LoxAPP3.json`) is strictly read-only; configuration changes belong to Loxone Config.",
				"Loxone has no floor model; floors remain managed in kombify.",
			},
			NextSteps: nextSteps,
		}

	case EcosystemKNX:
		entries := entriesSlice(snap.entries["knx"])
		flows := flowsSlice(snap.flows["knx"])
		loaded := hasLoadedEntry(entries)
		bridged := snap.dockerBridgeIsolated()
		// KNX entry titles are editable. A loaded entry or an open multicast
		// socket does not establish that the gateway can be reached.
		disconnected := loaded && snap.facts.knxConnected != nil && !*snap.facts.knxConnected
		status := "not_configured"
		switch {
		case disconnected:
			status = "prerequisite_missing"
		case loaded:
			status = "configured"
		case len(entries) > 0:
			status = "error"
		case len(flows) > 0:
			status = "consent_required"
		}
		gatewaySatisfied := "unknown"
		if disconnected {
			gatewaySatisfied = "no"
		} else if loaded && snap.facts.knxTunnelCreated && snap.facts.knxConnected != nil && *snap.facts.knxConnected {
			gatewaySatisfied = "yes"
		}
		multicastSatisfied := "unknown"
		if bridged {
			multicastSatisfied = "no"
		}
		notes := []string{
			"Backed by Home Assistant Core `knx` config flow (`tunneling`, `tunneling_tcp`, `tunneling_tcp_secure`, `routing`, `routing_secure` and `automatic`).",
			"Group addresses and KNX device definitions remain authored in ETS and mapped inside Home Assistant.",
		}
		if bridged {
			notes = append(notes, "Home Assistant is running on an isolated Docker bridge network without L2 multicast (`224.0.23.12:3671`). Use unicast tunneling (`tunneling_tcp`, `tunneling_tcp_secure` or UDP `tunneling` with `routeBack` enabled) and omit `localIp`.")
		}
		nextSteps := []string{}
		if loaded && gatewaySatisfied == "unknown" {
			notes = append(notes, "A loaded KNX entry does not prove a live unicast tunnel. Confirm the connection type in Home Assistant and check a known group address before relying on device control.")
		}
		if disconnected {
			nextSteps = append(nextSteps, "Home Assistant reports a disconnected KNX interface. Check its gateway settings and network reachability before retrying setup.")
		} else if !loaded {
			if bridged {
				nextSteps = append(nextSteps, "Run `stackkit setup smart-home-integrations configure --integration-file <file> --owner-approve --json` with ecosystem `knx` and unicast `tunneling_tcp`, `tunneling_tcp_secure` or UDP `tunneling` (with `routeBack` enabled) pointing to the KNX/IP gateway host, leaving `localIp` omitted.")
			} else {
				nextSteps = append(nextSteps, "Use the same owner file or verified connector for `stackkit setup smart-home-integrations configure --integration-file <file> --owner-approve --json` with ecosystem `knx` and an explicit `connectionType` (`tunneling_tcp`, `tunneling_tcp_secure` or `tunneling` for unicast, or `routing`, `routing_secure` or `automatic` only where L2 multicast is verified).")
			}
		}
		return SmartHomeIntegrationReport{
			Ecosystem:   EcosystemKNX,
			DisplayName: "KNX Building Automation",
			Mediation:   "ha-mediated",
			Direction:   "bidirectional",
			ReadOnly:    false,
			Status:      status,
			Prerequisites: []SmartHomeIntegrationPrerequisite{
				{ID: "knx-ip-gateway", Kind: "local_network", Satisfied: gatewaySatisfied, Summary: "Reachable KNX/IP unicast tunneling interface (TCP/UDP port 3671) or KNX/IP multicast router (224.0.23.12:3671) on the LAN."},
				{ID: "knx-multicast-host-network", Kind: "local_network", Satisfied: multicastSatisfied, Summary: "Unicast tunneling (`tunneling_tcp`, `tunneling_tcp_secure` or UDP `tunneling` with `routeBack` enabled) works across Docker bridge networks. `automatic`, `routing` and `routing_secure` require L2 multicast reachability."},
				{ID: "knx-secure-credentials", Kind: "credentials", Satisfied: "unknown", Summary: "KNX IP Secure requires ETS manual secure credentials (`userId`, `userPassword`, `deviceAuthentication` or `backboneKey`) in a private node file, or uploading `.knxkeys` in Home Assistant UI."},
			},
			Paths: []SmartHomeIntegrationPathStatus{{
				ID:                     PathKNX,
				DisplayName:            "Home Assistant KNX Integration (Tunneling / Routing / IP Secure)",
				HADomain:               "knx",
				Mediation:              "ha-mediated",
				Direction:              "bidirectional",
				Status:                 status,
				Entries:                entries,
				InProgressFlows:        flows,
				GuidedConsentRequired:  false,
				LocalNetworkDependency: true,
				CloudDependency:        false,
				Notes:                  notes,
			}},
			ExternalLimitations: []string{
				"KNX IP multicast routing and automatic gateway discovery require L2 multicast reachability (standard Docker bridge networking blocks multicast and separate host-networking work is outside this slice).",
				"ETS `.knxkeys` file upload uses Home Assistant's UI file uploader. Manual KNX Secure credentials can be configured via private workspace JSON.",
			},
			NextSteps: nextSteps,
		}

	case EcosystemGoogleHome:
		manualExposureLoaded := snap.components["google_assistant"]
		cloudGoogleConfigured := snap.facts.cloudGoogle.Observed && snap.facts.cloudGoogle.LoggedIn && snap.facts.cloudGoogle.GoogleEnabled && snap.facts.cloudGoogle.GoogleRegistered
		cloudGooglePendingLink := snap.facts.cloudGoogle.Observed && snap.facts.cloudGoogle.LoggedIn && snap.facts.cloudGoogle.GoogleEnabled && !snap.facts.cloudGoogle.GoogleRegistered
		exposureLoaded := manualExposureLoaded || cloudGoogleConfigured

		sdkEntries := entriesSlice(snap.entries["google_assistant_sdk"])
		sdkFlows := flowsSlice(snap.flows["google_assistant_sdk"])
		sdkCreds := len(snap.appCreds["google_assistant_sdk"]) > 0
		sdkLoaded := hasLoadedEntry(sdkEntries)

		nestEntries := entriesSlice(snap.entries["nest"])
		nestFlows := flowsSlice(snap.flows["nest"])
		nestCreds := len(snap.appCreds["nest"]) > 0
		nestLoaded := hasLoadedEntry(nestEntries)

		exposureStatus := "not_configured"
		switch {
		case exposureLoaded:
			exposureStatus = "configured"
		case cloudGooglePendingLink:
			exposureStatus = "consent_required"
		}
		sdkStatus := "not_configured"
		switch {
		case sdkLoaded:
			sdkStatus = "configured"
		case len(sdkEntries) > 0:
			sdkStatus = "error"
		case len(sdkFlows) > 0:
			sdkStatus = "consent_required"
		}
		nestStatus := "not_configured"
		switch {
		case nestLoaded:
			nestStatus = "configured"
		case len(nestEntries) > 0:
			nestStatus = "error"
		case len(nestFlows) > 0:
			nestStatus = "consent_required"
		}

		overall := "not_configured"
		configuredCount := 0
		if exposureLoaded {
			configuredCount++
		}
		if sdkLoaded {
			configuredCount++
		}
		if nestLoaded {
			configuredCount++
		}
		switch {
		case configuredCount == 3:
			overall = "configured"
		case configuredCount > 0:
			overall = "partially_configured"
		case cloudGooglePendingLink || len(sdkFlows) > 0 || len(nestFlows) > 0:
			overall = "consent_required"
		}

		exposureReachSatisfied := "unknown"
		switch {
		case cloudGoogleConfigured || cloudGooglePendingLink:
			exposureReachSatisfied = "yes"
		case !snap.summary.ExternalURLHTTPS && (!snap.summary.CloudComponentLoaded || snap.facts.cloudGoogle.Observed):
			exposureReachSatisfied = "no"
		}

		exposureNotes := []string{
			"Home Assistant Core 2026.9.4 `google_assistant` has no UI config flow. On the managed StackKits Home Assistant Container, `/config/configuration.yaml` is read-only and Traefik forward-auth guards `/api/google_assistant`, so Home Assistant Cloud (Nabu Casa) or Matter multi-admin are the operable Google Home exposure paths, while manual `google_assistant` YAML belongs on an external or HAOS Home Assistant instance.",
			"Exposure only pushes selected HA entities to Google Home and does not ingest third-party Google Home devices into HA.",
		}
		switch {
		case cloudGoogleConfigured:
			exposureNotes = append(exposureNotes, "Home Assistant Cloud (Nabu Casa) Google Assistant exposure is enabled and linked via `cloud/status`.")
		case cloudGooglePendingLink:
			exposureNotes = append(exposureNotes, "Home Assistant Cloud (Nabu Casa) Google Assistant exposure is enabled via `cloud/status` and awaits linking in the Google Home app.")
		case snap.summary.CloudComponentLoaded && !snap.facts.cloudGoogle.Observed:
			exposureNotes = append(exposureNotes, "Home Assistant `cloud` is loaded, but `cloud/status` evidence was unavailable, so Nabu Casa Google Assistant exposure remains unknown.")
		}

		nextSteps := []string{}
		if cloudGooglePendingLink {
			nextSteps = append(nextSteps, "Complete Google Home exposure by linking Home Assistant Cloud in the Google Home app.")
		} else if !exposureLoaded {
			nextSteps = append(nextSteps, "To expose HA entities to Google Home on the managed container, sign in to Home Assistant Cloud (Nabu Casa) and enable Google Assistant or use Matter multi-admin. Manual `google_assistant` YAML requires an external or HAOS Home Assistant instance.")
		}
		if !sdkLoaded {
			nextSteps = append(nextSteps, "SDK commands/broadcasts (HA -> Google Assistant): run `configure` with path `google-assistant-sdk` to register OAuth application credentials and obtain the browser consent URL.")
		}
		if !nestLoaded {
			nextSteps = append(nextSteps, "Nest hardware ingestion (Google Nest -> HA): run `configure` with path `google-nest` after enabling the Google Device Access (SDM) project to obtain the browser consent URL.")
		}

		return SmartHomeIntegrationReport{
			Ecosystem:   EcosystemGoogleHome,
			DisplayName: "Google Home / Google Assistant / Google Nest",
			Mediation:   "ha-mediated",
			Direction:   "dual-direction",
			ReadOnly:    false,
			Status:      overall,
			Prerequisites: []SmartHomeIntegrationPrerequisite{
				{ID: "google-owner-consent", Kind: "guided_consent", Satisfied: yesNo(exposureLoaded || sdkLoaded || nestLoaded), Summary: "Owner interactive Google linking or OAuth consent in browser. Automated personal Google sign-in is strictly prohibited."},
				{ID: "google-exposure-https", Kind: "cloud", Satisfied: exposureReachSatisfied, Summary: "Exposing HA entities to Google Home requires Home Assistant Cloud (Nabu Casa) on the managed container, or a publicly trusted unauthenticated HTTPS fulfillment endpoint and manual `google_assistant` YAML on an external or HAOS instance. A LAN private-CA HTTPS URL alone does not satisfy this check."},
				{ID: "google-nest-sdm", Kind: "external_service", Satisfied: yesNo(nestLoaded), Summary: "Google Nest ingestion (`nest`) requires a Google Cloud Project, Google Device Access (SDM) registration ($5 one-time Google fee) and Cloud Pub/Sub."},
			},
			Paths: []SmartHomeIntegrationPathStatus{
				{
					ID:                     PathGoogleAssistantExposure,
					DisplayName:            "Google Home Exposure (`google_assistant`, HA to Google Home)",
					HADomain:               "google_assistant",
					Mediation:              "ha-mediated",
					Direction:              "exposure",
					Status:                 exposureStatus,
					Entries:                entriesSlice(snap.entries["google_assistant"]),
					InProgressFlows:        []SmartHomeIntegrationFlowSummary{},
					GuidedConsentRequired:  true,
					LocalNetworkDependency: false,
					CloudDependency:        true,
					Notes:                  exposureNotes,
				},
				{
					ID:                            PathGoogleAssistantSDK,
					DisplayName:                   "Google Assistant SDK (`google_assistant_sdk`: HA -> Google Assistant commands/broadcasts)",
					HADomain:                      "google_assistant_sdk",
					Mediation:                     "ha-mediated",
					Direction:                     "exposure",
					Status:                        sdkStatus,
					Entries:                       sdkEntries,
					InProgressFlows:               sdkFlows,
					ApplicationCredentialsPresent: sdkCreds,
					GuidedConsentRequired:         true,
					LocalNetworkDependency:        false,
					CloudDependency:               true,
					Notes: []string{
						"Sends text commands and speaker broadcasts from Home Assistant to Google Assistant via OAuth2 (`application_credentials`).",
						"Does not import Google Home device state back into Home Assistant.",
					},
				},
				{
					ID:                            PathGoogleNest,
					DisplayName:                   "Google Nest SDM (`nest`: Google Nest hardware -> HA ingestion)",
					HADomain:                      "nest",
					Mediation:                     "ha-mediated",
					Direction:                     "ingestion",
					Status:                        nestStatus,
					Entries:                       nestEntries,
					InProgressFlows:               nestFlows,
					ApplicationCredentialsPresent: nestCreds,
					GuidedConsentRequired:         true,
					LocalNetworkDependency:        false,
					CloudDependency:               true,
					Notes: []string{
						"Ingests supported Google Nest thermostats, cameras and doorbells into Home Assistant via Google Smart Device Management (SDM) OAuth2 + Pub/Sub.",
						"For Matter-compatible devices managed in Google Home, pair via Matter multi-admin instead of Google Cloud.",
					},
				},
			},
			ExternalLimitations: []string{
				"Personal Google account sign-in is never automated. OAuth consent and Google Home linking must be completed interactively by the owner.",
				"On the managed StackKits Home Assistant Container, `/config/configuration.yaml` is read-only and Traefik forward-auth guards `/api/google_assistant`, so manual `google_assistant` YAML is inoperable there. Use Home Assistant Cloud (Nabu Casa) or Matter multi-admin instead, or use an external or HAOS Home Assistant instance.",
				"Home Assistant cannot ingest arbitrary third-party Google Home cloud devices directly. Use `nest` for Nest SDM hardware, `google_assistant_sdk` for outbound commands and broadcasts, or Matter multi-admin for Matter devices.",
				"On-device Android Google Home APIs belong to the mobile Companion app, outside StackKits.",
			},
			NextSteps: nextSteps,
		}

	case EcosystemAppleHomeKit:
		bridgeEntries := entriesSlice(snap.entries["homekit"])
		bridgeFlows := flowsSlice(snap.flows["homekit"])
		bridgeLoaded := hasLoadedEntry(bridgeEntries)

		deviceEntries := entriesSlice(snap.entries["homekit_controller"])
		deviceFlows := flowsSlice(snap.flows["homekit_controller"])
		deviceLoaded := hasLoadedEntry(deviceEntries)

		bridged := snap.dockerBridgeIsolated()
		homeKitCompanion := snap.homeKitBridgeCompanionActive()
		bridgeBlocked := bridged && !homeKitCompanion
		bridgeReachable := bridgeLoaded && !bridgeBlocked

		bridgeStatus := "not_configured"
		switch {
		case bridgeBlocked:
			bridgeStatus = "prerequisite_missing"
		case bridgeLoaded:
			bridgeStatus = "configured"
		case len(bridgeEntries) > 0:
			bridgeStatus = "error"
		case len(bridgeFlows) > 0:
			bridgeStatus = "consent_required"
		}
		deviceStatus := "not_configured"
		switch {
		case deviceLoaded:
			deviceStatus = "configured"
		case len(deviceFlows) > 0:
			deviceStatus = "discovered_unpaired"
		case len(deviceEntries) > 0:
			deviceStatus = "error"
		case bridged:
			deviceStatus = "prerequisite_missing"
		}

		overall := "not_configured"
		switch {
		case bridgeReachable && deviceLoaded:
			overall = "configured"
		case bridgeReachable || deviceLoaded:
			overall = "partially_configured"
		case len(deviceFlows) > 0:
			overall = "discovered_unpaired"
		case len(bridgeFlows) > 0 && !bridgeBlocked:
			overall = "consent_required"
		case bridgeStatus == "prerequisite_missing" && deviceStatus == "prerequisite_missing":
			overall = "prerequisite_missing"
		case bridgeStatus == "error" || deviceStatus == "error":
			overall = "error"
		case bridgeStatus == "prerequisite_missing" || deviceStatus == "prerequisite_missing":
			overall = "prerequisite_missing"
		}

		lanMdnsSatisfied := "unknown"
		if homeKitCompanion {
			lanMdnsSatisfied = "yes"
		} else if bridged {
			lanMdnsSatisfied = "no"
		}
		pairingConsentSatisfied := "no"
		if deviceLoaded {
			pairingConsentSatisfied = "yes"
		} else if bridgeReachable {
			pairingConsentSatisfied = "unknown"
		}

		bridgeNotes := []string{
			"Exposes explicitly chosen Home Assistant domains from Home Assistant 2026.9.4's 28 supported HomeKit domains to the Apple Home app and Siri.",
			"StackKits refuses exposing `lock` or `alarm_control_panel` unless `allowHighRiskDomains` is set to true, and refuses `camera` alone because Home Assistant strips `camera` from `include_domains` and an empty filter would expose every entity.",
		}
		if homeKitCompanion {
			bridgeNotes = append(bridgeNotes, "Opt-in private HomeKit Bridge LAN companion (`homekit-bridge-lan`) is active on this node, announcing the single HomeKit Bridge on TCP 21064 over the owner-selected private IPv4 address while Home Assistant stays bridge-isolated. Accessory-mode domains requiring extra HAP ports (`21065+`, such as `camera`, `lock`, `media_player`, `remote`) remain unavailable through the single-bridge companion.")
		} else if bridged {
			bridgeNotes = append(bridgeNotes, "Home Assistant is running on an isolated Docker bridge network without host networking, blocking LAN mDNS and leaving HAP TCP ports (`21064+`) unpublished. Enable the opt-in private HomeKit Bridge companion (`lan-discovery=true` and `homekit-bridge-ip=<private IPv4>`) on a private home node, use Matter multi-admin (`lan-discovery` and `matter-server`), or use an external or HAOS Home Assistant instance (`home-assistant-haos` or `home-assistant-existing`).")
		}
		deviceNotes := []string{
			"Pairs Works with Apple HomeKit accessories directly into Home Assistant over local HAP without requiring an Apple TV or HomePod.",
			"Accessories already paired to Apple Home must be removed or reset before pairing with Home Assistant.",
		}
		if bridged && len(deviceFlows) == 0 && !deviceLoaded {
			deviceNotes = append(deviceNotes, "HomeKit Device discovery requires LAN mDNS (`_hap._tcp` and `_hap._udp`) or Bluetooth and has no manual IP flow, so it is unavailable on the managed bridged container.")
		}

		nextSteps := []string{}
		if bridgeBlocked {
			nextSteps = append(nextSteps, "For Apple Home exposure on a private managed home node, enable `lan-discovery=true` and `homekit-bridge-ip=<private IPv4>` (or Matter multi-admin with `lan-discovery` and `matter-server`), or use an external or HAOS Home Assistant instance (`home-assistant-haos` or `home-assistant-existing`).")
		} else if !bridgeLoaded {
			nextSteps = append(nextSteps, "For HomeKit Bridge from HA to Apple Home, run `configure` with path `homekit-bridge` and explicit allowlisted `includeDomains`, then scan the Home Assistant notification QR or PIN in the Apple Home app.")
		}
		if len(deviceFlows) > 0 {
			nextSteps = append(nextSteps, "For HomeKit Device from accessory to HA, pair a discovered accessory by running `configure` with path `homekit-device`, its observed `flowId` and the 8-digit setup `pairingCode` in a private file.")
		} else if !deviceLoaded {
			if bridged {
				nextSteps = append(nextSteps, "HomeKit Device discovery is unavailable on the managed bridged container because LAN mDNS and Bluetooth are isolated. Use Matter multi-admin or an external or HAOS Home Assistant instance.")
			} else {
				nextSteps = append(nextSteps, "For HomeKit Device from accessory to HA, place an unpaired HomeKit accessory on the same LAN mDNS segment so Home Assistant discovers it under `homekit_controller`.")
			}
		}

		return SmartHomeIntegrationReport{
			Ecosystem:   EcosystemAppleHomeKit,
			DisplayName: "Apple HomeKit",
			Mediation:   "ha-mediated",
			Direction:   "dual-direction",
			ReadOnly:    false,
			Status:      overall,
			Prerequisites: []SmartHomeIntegrationPrerequisite{
				{ID: "homekit-lan-mdns", Kind: "local_network", Satisfied: lanMdnsSatisfied, Summary: "Local LAN mDNS/Bonjour multicast and published HAP TCP ports (`21064+`). Isolated Docker bridge networking blocks mDNS and leaves HAP ports unreachable."},
				{ID: "homekit-pairing-consent", Kind: "guided_consent", Satisfied: pairingConsentSatisfied, Summary: "Bridge pairing requires scanning the HA QR or PIN in Apple Home. Device pairing requires the physical 8-digit accessory PIN."},
			},
			Paths: []SmartHomeIntegrationPathStatus{
				{
					ID:                     PathHomeKitBridge,
					DisplayName:            "HomeKit Bridge (`homekit`, HA to Apple Home and Siri)",
					HADomain:               "homekit",
					Mediation:              "ha-mediated",
					Direction:              "exposure",
					Status:                 bridgeStatus,
					Entries:                bridgeEntries,
					InProgressFlows:        bridgeFlows,
					GuidedConsentRequired:  true,
					LocalNetworkDependency: true,
					CloudDependency:        false,
					Notes:                  bridgeNotes,
				},
				{
					ID:                     PathHomeKitDevice,
					DisplayName:            "HomeKit Device (`homekit_controller`, HomeKit accessories to HA)",
					HADomain:               "homekit_controller",
					Mediation:              "ha-mediated",
					Direction:              "ingestion",
					Status:                 deviceStatus,
					Entries:                deviceEntries,
					InProgressFlows:        deviceFlows,
					GuidedConsentRequired:  true,
					LocalNetworkDependency: true,
					CloudDependency:        false,
					Notes:                  deviceNotes,
				},
			},
			ExternalLimitations: []string{
				"HomeKit Bridge and HomeKit Device rely on LAN mDNS/Bonjour and direct HAP reachability. Standard Docker bridge networking isolates mDNS and leaves HAP TCP ports (`21064+`) unpublished.",
				"Away-from-home Apple Home access to a HomeKit Bridge requires an Apple Home Hub (Apple TV or HomePod).",
				"On-device iOS HomeKit integration belongs to the mobile Companion app, outside StackKits.",
			},
			NextSteps: nextSteps,
		}

	case EcosystemMatter:
		entries := entriesSlice(snap.entries["matter"])
		flows := flowsSlice(snap.flows["matter"])
		loaded := hasLoadedEntry(entries)
		status := "not_configured"
		switch {
		case loaded:
			status = "configured"
		case len(entries) > 0:
			status = "error"
		case len(flows) > 0:
			status = "consent_required"
		}
		nextSteps := []string{}
		if !loaded {
			nextSteps = append(nextSteps, "With lan-discovery and matter-server enabled on a home node, use ws://127.0.0.1:5580/ws inside Home Assistant. For an existing Matter Server, use its owner-supplied WebSocket URL.")
		} else {
			nextSteps = append(nextSteps, "Commission new Matter devices using the Home Assistant Companion App (BLE) or multi-admin setup codes.")
		}
		return SmartHomeIntegrationReport{
			Ecosystem:   EcosystemMatter,
			DisplayName: "Matter",
			Mediation:   "ha-mediated",
			Direction:   "bidirectional",
			ReadOnly:    false,
			Status:      status,
			Prerequisites: []SmartHomeIntegrationPrerequisite{
				{ID: "matter-server-ws", Kind: "external_service", Satisfied: yesNo(loaded), Summary: "A compatible Matter Server WebSocket endpoint. The local companion uses ws://127.0.0.1:5580/ws inside Home Assistant."},
				{ID: "matter-lan-ipv6-mdns", Kind: "local_network", Satisfied: "unknown", Summary: "Host IPv6 link-local addressing and mDNS on the Matter Server host (plus a Thread Border Router for Matter-over-Thread devices)."},
				{ID: "matter-commissioning", Kind: "guided_consent", Satisfied: "unknown", Summary: "Physical Matter QR/pairing code commissioning via Home Assistant Companion App or multi-admin code."},
			},
			Paths: []SmartHomeIntegrationPathStatus{{
				ID:                     PathMatter,
				DisplayName:            "Home Assistant Matter integration",
				HADomain:               "matter",
				Mediation:              "ha-mediated",
				Direction:              "bidirectional",
				Status:                 status,
				Entries:                entries,
				InProgressFlows:        flows,
				GuidedConsentRequired:  true,
				LocalNetworkDependency: true,
				CloudDependency:        false,
				Notes: []string{
					"The optional local Matter.js Server listens on a private Unix socket. Home Assistant uses a container-local WebSocket adapter.",
					"Home Assistant validates WebSocket connectivity and server schema compatibility before creating the config entry.",
				},
			}},
			ExternalLimitations: []string{
				"Home Assistant Container has no Supervisor. Select the local Matter Server explicitly or provide a compatible server.",
				"Matter requires IPv6 link-local and mDNS on the Matter Server network; Matter-over-Thread devices additionally require a Thread Border Router.",
			},
			NextSteps: nextSteps,
		}
	}
	return SmartHomeIntegrationReport{Ecosystem: ecosystem, Status: "error"}
}

// ValidateSmartHomeIntegrationConfigureRequest checks closed schema fields,
// explicit path selection, and least-privilege constraints before touching HA.
func ValidateSmartHomeIntegrationConfigureRequest(req SmartHomeIntegrationConfigureRequest) error {
	if req.SchemaVersion != SmartHomeIntegrationRequestSchema {
		return fmt.Errorf("integration request schemaVersion must be %q", SmartHomeIntegrationRequestSchema)
	}
	count := 0
	for _, present := range []bool{req.KNX != nil, req.Matter != nil, req.HomeKitBridge != nil, req.HomeKitDevice != nil, req.OAuth != nil} {
		if present {
			count++
		}
	}
	if count > 1 {
		return errors.New("provide only the configuration object for the selected integration path")
	}
	switch req.Ecosystem {
	case EcosystemKNX:
		if req.Path != "" && req.Path != PathKNX {
			return fmt.Errorf("knx supports only path %q", PathKNX)
		}
		if req.KNX == nil {
			return errors.New("knx configuration requires the knx object")
		}
		return validateKNXConfig(*req.KNX)
	case EcosystemMatter:
		if req.Path != "" && req.Path != PathMatter {
			return fmt.Errorf("matter supports only path %q", PathMatter)
		}
		if req.Matter == nil {
			return errors.New("matter configuration requires the matter object")
		}
		return validateMatterConfig(*req.Matter)
	case EcosystemAppleHomeKit:
		switch req.Path {
		case PathHomeKitBridge:
			if req.HomeKitBridge == nil || req.HomeKitDevice != nil {
				return errors.New("homekit-bridge requires only the homekitBridge object")
			}
			return validateHomeKitBridgeConfig(*req.HomeKitBridge)
		case PathHomeKitDevice:
			if req.HomeKitDevice == nil || req.HomeKitBridge != nil {
				return errors.New("homekit-device requires only the homekitDevice object")
			}
			return validateHomeKitDeviceConfig(*req.HomeKitDevice)
		default:
			return fmt.Errorf("apple-homekit requires explicit path %q or %q to distinguish exposure from device ingestion", PathHomeKitBridge, PathHomeKitDevice)
		}
	case EcosystemSmartThings:
		if req.Path != "" && req.Path != PathSmartThings {
			return fmt.Errorf("smartthings supports only path %q", PathSmartThings)
		}
		if req.OAuth == nil {
			return errors.New("smartthings configuration requires the oauth object (with application credentials and/or startOAuthFlow: true)")
		}
		return validateOAuthConfig(*req.OAuth, false)
	case EcosystemGoogleHome:
		switch req.Path {
		case PathGoogleAssistantExposure:
			return errors.New("google-assistant-exposure has no Home Assistant UI config flow. On the managed container use Home Assistant Cloud (Nabu Casa) or Matter multi-admin, and reserve manual google_assistant YAML for an external or HAOS Home Assistant instance")
		case PathGoogleAssistantSDK:
			if req.OAuth == nil {
				return errors.New("google-assistant-sdk configuration requires the oauth object")
			}
			return validateOAuthConfig(*req.OAuth, false)
		case PathGoogleNest:
			if req.OAuth == nil {
				return errors.New("google-nest configuration requires the oauth object")
			}
			return validateOAuthConfig(*req.OAuth, true)
		default:
			return fmt.Errorf("google-home requires explicit path %q, %q, or %q to distinguish exposure from SDK and Nest ingestion", PathGoogleAssistantExposure, PathGoogleAssistantSDK, PathGoogleNest)
		}
	case EcosystemLoxone:
		return errors.New("loxone is direct read-only import; use `stackkit setup loxone-import --credential-file .stackkit/loxone-credential.json --graph-file <home-graph.json> --json` (StackKits never writes to a Loxone Miniserver or installs unverified HACS custom integrations)")
	default:
		return errors.New("unsupported smart-home ecosystem in integration request")
	}
}

// xknx resolves the gateway name on the HA node, then checks the IPv4
// destination. Reject malformed addresses before opening a setup flow.
func validKNXUnicast(raw string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	return err == nil && addr.Is4() && addr.IsGlobalUnicast()
}

func validKNXGateway(raw string) bool {
	host := strings.TrimSpace(raw)
	if validKNXUnicast(host) {
		return true
	}
	if len(host) > 253 || host == "" || strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") || !strings.ContainsAny(host, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func validateKNXConfig(cfg KNXIntegrationConfig) error {
	isTunneling := cfg.ConnectionType == "tunneling" || cfg.ConnectionType == "tunneling_tcp" || cfg.ConnectionType == "tunneling_tcp_secure"
	isRouting := cfg.ConnectionType == "routing" || cfg.ConnectionType == "routing_secure"
	if cfg.LocalIP != "" && !validKNXUnicast(cfg.LocalIP) {
		return errors.New("knx localIp must be a unicast IPv4 address inside the Home Assistant network namespace (omit on a bridged container)")
	}
	if cfg.ConnectionType == "automatic" && cfg.LocalIP != "" {
		return errors.New("knx localIp is not used with automatic discovery")
	}
	if !isTunneling && (cfg.Host != "" || cfg.Port != 0 || cfg.RouteBack != nil) {
		return errors.New("knx host, port and routeBack apply only to tunneling connection types")
	}
	if !isRouting && (cfg.IndividualAddress != "" || cfg.MulticastGroup != "" || cfg.MulticastPort != 0) {
		return errors.New("knx individualAddress, multicastGroup and multicastPort apply only to routing connection types")
	}
	if cfg.ConnectionType != "tunneling_tcp_secure" && (cfg.UserID != 0 || cfg.UserPassword != "" || cfg.DeviceAuthentication != "") {
		return errors.New("KNX secure tunnel values require tunneling_tcp_secure")
	}
	if cfg.ConnectionType != "routing_secure" && (cfg.BackboneKey != "" || cfg.SyncLatencyTolerance != 0) {
		return errors.New("KNX secure routing values require routing_secure")
	}
	switch cfg.ConnectionType {
	case "automatic":
		return nil
	case "tunneling", "tunneling_tcp", "tunneling_tcp_secure":
		if !validKNXGateway(cfg.Host) {
			return errors.New("knx tunneling requires a gateway hostname or unicast IPv4 address")
		}
		if cfg.Port < 0 || cfg.Port > 65535 {
			return errors.New("knx port must be between 1 and 65535")
		}
		if cfg.ConnectionType == "tunneling_tcp_secure" {
			if cfg.UserID < 1 || cfg.UserID > 127 || strings.TrimSpace(cfg.UserPassword) == "" || strings.TrimSpace(cfg.DeviceAuthentication) == "" {
				return errors.New("knx tunneling_tcp_secure requires userId (1..127), userPassword and deviceAuthentication (for ETS .knxkeys upload, use the Home Assistant UI)")
			}
		}
		return nil
	case "routing", "routing_secure":
		ia := strings.TrimSpace(cfg.IndividualAddress)
		if ia != "" && !knxIndividualAddressPattern.MatchString(ia) {
			return errors.New("knx individualAddress must match area.line.device (for example 0.0.240)")
		}
		if mg := strings.TrimSpace(cfg.MulticastGroup); mg != "" {
			ip := net.ParseIP(mg)
			if ip == nil || ip.To4() == nil || !ip.IsMulticast() {
				return errors.New("knx multicastGroup must be an IPv4 multicast address (default 224.0.23.12)")
			}
		}
		if cfg.MulticastPort < 0 || cfg.MulticastPort > 65535 {
			return errors.New("knx multicastPort must be between 1 and 65535")
		}
		if cfg.ConnectionType == "routing_secure" {
			if !knxBackboneKeyPattern.MatchString(strings.TrimSpace(cfg.BackboneKey)) {
				return errors.New("knx routing_secure requires a 32-character hexadecimal backboneKey")
			}
			if cfg.SyncLatencyTolerance != 0 && (cfg.SyncLatencyTolerance < 400 || cfg.SyncLatencyTolerance > 4000) {
				return errors.New("knx syncLatencyTolerance must be between 400 and 4000 ms")
			}
		}
		return nil
	default:
		return errors.New("unsupported knx connectionType")
	}
}

func validateMatterConfig(cfg MatterIntegrationConfig) error {
	raw := strings.TrimSpace(cfg.ServerURL)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || u.ForceQuery || strings.Contains(raw, "#") {
		return errors.New("matter serverUrl must be an absolute ws:// or wss:// WebSocket URL pointing to a compatible Matter Server")
	}
	if rawPort := u.Port(); rawPort != "" {
		port, err := strconv.ParseUint(rawPort, 10, 16)
		if err != nil || port == 0 {
			return errors.New("matter serverUrl requires a valid WebSocket port")
		}
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("matter serverUrl must not contain credentials, query parameters or fragments")
	}
	return nil
}

func validateHomeKitBridgeConfig(cfg HomeKitBridgeIntegrationConfig) error {
	if len(cfg.IncludeDomains) == 0 || len(cfg.IncludeDomains) > len(homeKitSupportedDomains) {
		return errors.New("homekit-bridge requires an explicit non-empty includeDomains list (least privilege)")
	}
	seen := map[string]bool{}
	bridgedCount := 0
	for _, domain := range cfg.IncludeDomains {
		d := strings.TrimSpace(domain)
		if seen[d] {
			return errors.New("homekit-bridge requires unique includeDomains")
		}
		seen[d] = true
		if !homeAssistantDomainPattern.MatchString(d) {
			return errors.New("invalid Home Assistant domain in homekitBridge.includeDomains")
		}
		if !homeKitSupportedDomains[d] {
			return fmt.Errorf("homekit-bridge domain %q is not in Home Assistant 2026.9.4 supported HomeKit domains", d)
		}
		if homeKitHighRiskDomains[d] && !cfg.AllowHighRiskDomains {
			return fmt.Errorf("homekit-bridge refuses exposing high-risk security domain %q without allowHighRiskDomains set to true", d)
		}
		if !homeKitNeverBridgedDomains[d] {
			bridgedCount++
		}
	}
	if bridgedCount == 0 {
		return errors.New("homekit-bridge includeDomains must include at least one bridged domain besides camera so Home Assistant does not clear the bridge filter and expose all entities")
	}
	return nil
}

func validateHomeKitDeviceConfig(cfg HomeKitDeviceIntegrationConfig) error {
	if !haConnectorID.MatchString(strings.TrimSpace(cfg.FlowID)) {
		return errors.New("homekit-device requires the exact discovered flowId from inspect")
	}
	if cfg.StartPairing {
		if cfg.PairingCode != "" {
			return errors.New("use either startPairing or a pairingCode for a HomeKit device")
		}
		return nil
	}
	if !homeKitPairingCodePattern.MatchString(strings.TrimSpace(cfg.PairingCode)) {
		return errors.New("homekit-device requires pairingCode in XXX-XX-XXX format")
	}
	return nil
}

func validateOAuthConfig(cfg OAuthIntegrationConfig, allowNestProjects bool) error {
	hasID := strings.TrimSpace(cfg.ClientID) != ""
	hasSecret := strings.TrimSpace(cfg.ClientSecret) != ""
	if hasID != hasSecret {
		return errors.New("oauth application credentials require both clientId and clientSecret")
	}
	resume := strings.TrimSpace(cfg.ResumeFlowID)
	if cfg.ResumeFlowID != "" {
		if !homeAssistantFlowHandle.MatchString(cfg.ResumeFlowID) || cfg.StartOAuthFlow || hasID || cfg.Implementation != "" || cfg.CloudProjectID != "" || cfg.DeviceAccessProjectID != "" || cfg.CredentialName != "" {
			return errors.New("resumeFlowId requires only the signed flowId returned by this workspace and, for Nest, the selected Pub/Sub settings")
		}
	}
	if cfg.TopicName != "" || cfg.SubscriptionName != "" || cfg.TopicConfirmed {
		if !allowNestProjects || resume == "" {
			return errors.New("Pub/Sub settings require a pending google-nest resumeFlowId")
		}
		if (cfg.TopicName != "" && !nestTopicPath.MatchString(cfg.TopicName)) || (cfg.SubscriptionName != "" && !nestSubscriptionPath.MatchString(cfg.SubscriptionName)) {
			return errors.New("use full existing Google Pub/Sub topic or subscription names")
		}
	}
	if !hasID && !cfg.StartOAuthFlow && resume == "" {
		return errors.New("oauth configuration requires application credentials, startOAuthFlow or a signed resumeFlowId")
	}
	if !allowNestProjects && (strings.TrimSpace(cfg.CloudProjectID) != "" || strings.TrimSpace(cfg.DeviceAccessProjectID) != "") {
		return errors.New("cloudProjectId and deviceAccessProjectId apply only to google-nest")
	}
	return nil
}

// ConfigureHomeAssistantIntegration executes one owner-approved native Home
// Assistant integration setup step and immediately reads back verified live
// per-ecosystem state. Existing loaded entries are preserved without overwrite.
func ConfigureHomeAssistantIntegration(
	ctx context.Context,
	client *http.Client,
	baseURL, token, expectedVersion string,
	target HomeAssistantIntegrationTarget,
	req SmartHomeIntegrationConfigureRequest,
) (SmartHomeIntegrationsInspectResult, error) {
	if err := ValidateSmartHomeIntegrationConfigureRequest(req); err != nil {
		return SmartHomeIntegrationsInspectResult{}, err
	}
	baseURL, err := normalizeHomeAssistantBaseURL(baseURL)
	if err != nil {
		return SmartHomeIntegrationsInspectResult{}, err
	}
	if strings.TrimSpace(token) == "" {
		return SmartHomeIntegrationsInspectResult{}, errors.New("Home Assistant integration configuration requires an authenticated session token")
	}
	if client == nil {
		client = NewImmichHTTPClient()
		defer client.CloseIdleConnections()
	}
	client = cloneHomeAssistantHTTPClient(client)
	before, err := readHomeAssistantIntegrationSnapshot(ctx, client, baseURL, token, expectedVersion, target, req.Ecosystem)
	if err != nil {
		return SmartHomeIntegrationsInspectResult{}, err
	}
	var evidence SmartHomeIntegrationConfigureEvidence
	switch req.Ecosystem {
	case EcosystemKNX:
		evidence, err = configureKNX(ctx, client, baseURL, token, before, *req.KNX)
	case EcosystemMatter:
		evidence, err = configureMatter(ctx, client, baseURL, token, before, *req.Matter)
	case EcosystemAppleHomeKit:
		if req.Path == PathHomeKitBridge {
			evidence, err = configureHomeKitBridge(ctx, client, baseURL, token, before, *req.HomeKitBridge)
		} else {
			evidence, err = configureHomeKitDevice(ctx, client, baseURL, token, before, *req.HomeKitDevice)
		}
	case EcosystemSmartThings:
		evidence, err = configureOAuthEcosystem(ctx, client, baseURL, token, before, target, EcosystemSmartThings, PathSmartThings, "smartthings", true, *req.OAuth)
	case EcosystemGoogleHome:
		if req.Path == PathGoogleAssistantSDK {
			evidence, err = configureOAuthEcosystem(ctx, client, baseURL, token, before, target, EcosystemGoogleHome, PathGoogleAssistantSDK, "google_assistant_sdk", false, *req.OAuth)
		} else {
			evidence, err = configureOAuthEcosystem(ctx, client, baseURL, token, before, target, EcosystemGoogleHome, PathGoogleNest, "nest", false, *req.OAuth)
		}
	default:
		return SmartHomeIntegrationsInspectResult{}, fmt.Errorf("unsupported ecosystem %q", req.Ecosystem)
	}
	if err != nil {
		return SmartHomeIntegrationsInspectResult{}, err
	}
	after, err := readHomeAssistantIntegrationSnapshot(ctx, client, baseURL, token, expectedVersion, target, req.Ecosystem)
	if err != nil {
		return SmartHomeIntegrationsInspectResult{}, fmt.Errorf("post-configure Home Assistant readback failed: %w", err)
	}
	if evidence.ApplicationCredentialsCreated && (req.OAuth == nil || !after.appCreds.contains(evidence.HADomain, req.OAuth.ClientID)) {
		return SmartHomeIntegrationsInspectResult{}, errors.New("Home Assistant did not return the registered application credential on readback")
	}
	if evidence.EntryID != "" {
		entries := after.entries[evidence.HADomain]
		index := slices.IndexFunc(entries, func(e SmartHomeIntegrationEntry) bool { return e.EntryID == evidence.EntryID })
		if index < 0 {
			return SmartHomeIntegrationsInspectResult{}, fmt.Errorf("Home Assistant did not return the %s entry on readback", evidence.HADomain)
		}
		entry := entries[index]
		if entry.State != "loaded" || entry.DisabledBy != "" {
			return SmartHomeIntegrationsInspectResult{}, fmt.Errorf("Home Assistant %s entry exists but is not enabled and loaded. Inspect the entry before retrying", evidence.HADomain)
		}
		evidence.EntryState = entry.State
		if evidence.Created && evidence.HADomain == "knx" && req.KNX != nil {
			switch req.KNX.ConnectionType {
			case "tunneling", "tunneling_tcp", "tunneling_tcp_secure":
				after.facts.knxTunnelCreated = true
			}
		}
	}
	summary := after.summary
	return SmartHomeIntegrationsInspectResult{
		SchemaVersion: SmartHomeIntegrationsResultSchema,
		Mode:          "configure",
		HomeAssistant: &summary,
		Integrations:  []SmartHomeIntegrationReport{buildEcosystemReport(req.Ecosystem, &after, nil)},
		Configured:    &evidence,
	}, nil
}

func startAndCleanupHAFlow(
	ctx context.Context,
	client *http.Client,
	baseURL, token, handler string,
) (haFlowResponse, func(keepOpen bool) error, error) {
	var flow haFlowResponse
	if err := homeAssistantJSONRequest(ctx, client, baseURL, http.MethodPost, "/api/config/config_entries/flow", map[string]string{"handler": handler}, token, &flow); err != nil {
		return haFlowResponse{}, nil, fmt.Errorf("Home Assistant %s config flow could not start: %w", handler, err)
	}
	flowID := flow.FlowID
	if !haConnectorID.MatchString(flowID) || flow.Handler != handler {
		return haFlowResponse{}, nil, errors.New("Home Assistant returned an unrelated configuration flow")
	}
	cleanup := func(keepOpen bool) error {
		if keepOpen || flowID == "" {
			return nil
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), homeAssistantCleanupTimeout)
		defer cancel()
		err := homeAssistantJSONRequest(cleanupCtx, client, baseURL, http.MethodDelete, "/api/config/config_entries/flow/"+url.PathEscape(flowID), nil, token, nil)
		var statusErr *homeAssistantHTTPError
		if err != nil && !(errors.As(err, &statusErr) && statusErr.status == http.StatusNotFound) {
			return fmt.Errorf("Home Assistant %s unfinished config flow cleanup failed", handler)
		}
		return nil
	}
	return flow, cleanup, nil
}

func stepHAFlow(ctx context.Context, client *http.Client, baseURL, token string, current haFlowResponse, payload map[string]any) (haFlowResponse, error) {
	if !haConnectorID.MatchString(current.FlowID) || current.Handler == "" {
		return haFlowResponse{}, errors.New("Home Assistant configuration step has no admitted flow")
	}
	flowID := current.FlowID
	var next haFlowResponse
	if err := homeAssistantJSONRequest(ctx, client, baseURL, http.MethodPost, "/api/config/config_entries/flow/"+url.PathEscape(flowID), payload, token, &next); err != nil {
		return haFlowResponse{}, err
	}
	if next.FlowID != flowID || next.Handler != current.Handler || (next.Type == "create_entry" && next.Result.Domain != current.Handler) {
		return haFlowResponse{}, errors.New("Home Assistant returned an unrelated configuration step or entry")
	}
	return next, nil
}

// Flow errors can contain submitted values. Expose only fixed upstream
// reason codes, never arbitrary server text, labels or pairing material.
func formatHAFlowErrors(prefix string, flow haFlowResponse) error {
	for _, code := range []string{
		"cannot_connect",
		"invalid_server_version",
		"unknown",
		"invalid_auth",
		"already_configured",
		"already_in_progress",
		"cloud_not_enabled",
		"invalid_ip_address",
		"invalid_individual_address",
		"invalid_backbone_key",
		"unsupported_tunnel_type",
		"no_tunnel_discovered",
		"no_router_discovered",
		"authentication_error",
		"insecure_setup_code",
		"max_peers_error",
		"unknown_error",
		"pairing_failed",
		"accessory_not_found_error",
		"accessory_disconnected_error",
		"already_paired",
		"no_devices",
		"not_supported",
		"missing_credentials",
		"missing_configuration",
		"missing_scopes",
		"no_url_available",
		"oauth_error",
		"oauth_failed",
		"oauth_unauthorized",
		"oauth_timeout",
		"user_rejected_authorize",
		"oauth_implementation_unavailable",
		"wrong_project_id",
		"pubsub_api_error",
	} {
		if flow.Reason == code {
			return fmt.Errorf("%s refused by Home Assistant (%s)", prefix, code)
		}
		for _, reason := range flow.Errors {
			if reason == code {
				return fmt.Errorf("%s refused by Home Assistant (%s)", prefix, code)
			}
		}
	}
	return fmt.Errorf("%s could not finish. Inspect the active configuration flow in Home Assistant", prefix)
}

func configureKNX(
	ctx context.Context,
	client *http.Client,
	baseURL, token string,
	before haSnapshot,
	cfg KNXIntegrationConfig,
) (evidence SmartHomeIntegrationConfigureEvidence, returnErr error) {
	if before.dockerBridgeIsolated() && (cfg.ConnectionType == "automatic" || cfg.ConnectionType == "routing" || cfg.ConnectionType == "routing_secure") {
		return evidence, fmt.Errorf("KNX %s requires L2 multicast (224.0.23.12:3671), which is unavailable on an isolated Docker bridge network. Use unicast tunneling_tcp, tunneling_tcp_secure or UDP tunneling with routeBack enabled instead", cfg.ConnectionType)
	}
	if existing := before.entries["knx"]; len(existing) > 0 {
		return SmartHomeIntegrationConfigureEvidence{
			Ecosystem: EcosystemKNX, Path: PathKNX, HADomain: "knx",
			Status: "preserved", EntryID: existing[0].EntryID, EntryState: existing[0].State,
			ExistingPreserved: true,
			NextSteps:         []string{"Existing KNX integration entry was preserved without modification."},
		}, nil
	}
	flow, cleanup, err := startAndCleanupHAFlow(ctx, client, baseURL, token, "knx")
	if err != nil {
		return evidence, err
	}
	completed := false
	defer func() {
		if cleanupErr := cleanup(completed); cleanupErr != nil {
			returnErr = errors.Join(returnErr, cleanupErr)
		}
	}()
	if flow.Type != "form" || flow.StepID != "connection_type" {
		return evidence, formatHAFlowErrors("KNX setup", flow)
	}
	var topType string
	switch cfg.ConnectionType {
	case "automatic":
		topType = "automatic"
		if options, hasOptions := haSchemaFieldOptions(flow.DataSchema, "connection_type"); hasOptions && !slices.Contains(options, "automatic") {
			return evidence, errors.New("KNX automatic discovery is unavailable because Home Assistant found no KNX gateway over multicast. Use unicast tunneling_tcp, tunneling_tcp_secure or UDP tunneling with routeBack enabled instead")
		}
	case "tunneling", "tunneling_tcp", "tunneling_tcp_secure":
		topType = "tunneling"
	case "routing", "routing_secure":
		topType = "routing"
	}
	flow, err = stepHAFlow(ctx, client, baseURL, token, flow, map[string]any{"connection_type": topType})
	if err != nil {
		return evidence, fmt.Errorf("KNX connection_type submission failed: %w", err)
	}
	if topType == "tunneling" && flow.Type == "form" && flow.StepID == "tunnel" {
		flow, err = stepHAFlow(ctx, client, baseURL, token, flow, map[string]any{"gateway": "Manual"})
		if err != nil {
			return evidence, fmt.Errorf("KNX manual tunnel selection failed: %w", err)
		}
	}
	switch cfg.ConnectionType {
	case "automatic":
		// Automatic completes immediately if a gateway was discovered.
	case "tunneling", "tunneling_tcp", "tunneling_tcp_secure":
		if flow.Type != "form" || flow.StepID != "manual_tunnel" {
			return evidence, formatHAFlowErrors("KNX manual tunnel", flow)
		}
		port := cfg.Port
		if port == 0 {
			port = 3671
		}
		routeBack := cfg.ConnectionType == "tunneling" || before.dockerBridgeIsolated()
		if cfg.RouteBack != nil {
			routeBack = *cfg.RouteBack
		}
		body := map[string]any{
			"tunneling_type": cfg.ConnectionType,
			"host":           strings.TrimSpace(cfg.Host),
			"port":           port,
			"route_back":     routeBack,
		}
		if local := strings.TrimSpace(cfg.LocalIP); local != "" {
			body["local_ip"] = local
		}
		flow, err = stepHAFlow(ctx, client, baseURL, token, flow, body)
		if err != nil {
			return evidence, fmt.Errorf("KNX manual tunnel submission failed: %w", err)
		}
		if cfg.ConnectionType == "tunneling_tcp_secure" {
			if flow.Type == "menu" && flow.StepID == "secure_key_source_menu_tunnel" {
				flow, err = stepHAFlow(ctx, client, baseURL, token, flow, map[string]any{"next_step_id": "secure_tunnel_manual"})
				if err != nil {
					return evidence, fmt.Errorf("KNX secure tunnel menu selection failed: %w", err)
				}
			}
			if flow.Type != "form" || flow.StepID != "secure_tunnel_manual" {
				return evidence, formatHAFlowErrors("KNX secure tunnel credentials", flow)
			}
			flow, err = stepHAFlow(ctx, client, baseURL, token, flow, map[string]any{
				"user_id":               cfg.UserID,
				"user_password":         cfg.UserPassword,
				"device_authentication": cfg.DeviceAuthentication,
			})
			if err != nil {
				return evidence, errors.New("KNX secure tunnel credentials submission failed")
			}
		}
	case "routing", "routing_secure":
		if flow.Type != "form" || flow.StepID != "routing" {
			return evidence, formatHAFlowErrors("KNX routing", flow)
		}
		if flow.Errors["base"] == "no_router_discovered" {
			return evidence, formatHAFlowErrors("KNX routing", flow)
		}
		ia := strings.TrimSpace(cfg.IndividualAddress)
		if ia == "" {
			ia = "0.0.240"
		}
		mcast := strings.TrimSpace(cfg.MulticastGroup)
		if mcast == "" {
			mcast = "224.0.23.12"
		}
		mport := cfg.MulticastPort
		if mport == 0 {
			mport = 3671
		}
		body := map[string]any{
			"individual_address": ia,
			"routing_secure":     cfg.ConnectionType == "routing_secure",
			"multicast_group":    mcast,
			"multicast_port":     mport,
		}
		if local := strings.TrimSpace(cfg.LocalIP); local != "" {
			body["local_ip"] = local
		}
		flow, err = stepHAFlow(ctx, client, baseURL, token, flow, body)
		if err != nil {
			return evidence, fmt.Errorf("KNX routing submission failed: %w", err)
		}
		if cfg.ConnectionType == "routing_secure" {
			if flow.Type == "menu" && flow.StepID == "secure_key_source_menu_routing" {
				flow, err = stepHAFlow(ctx, client, baseURL, token, flow, map[string]any{"next_step_id": "secure_routing_manual"})
				if err != nil {
					return evidence, fmt.Errorf("KNX secure routing menu selection failed: %w", err)
				}
			}
			if flow.Type != "form" || flow.StepID != "secure_routing_manual" {
				return evidence, formatHAFlowErrors("KNX secure routing credentials", flow)
			}
			tolerance := cfg.SyncLatencyTolerance
			if tolerance == 0 {
				tolerance = 1000
			}
			flow, err = stepHAFlow(ctx, client, baseURL, token, flow, map[string]any{
				"backbone_key":           strings.TrimSpace(cfg.BackboneKey),
				"sync_latency_tolerance": tolerance,
			})
			if err != nil {
				return evidence, errors.New("KNX secure routing credentials submission failed")
			}
		}
	}
	if flow.Type != "create_entry" || flow.Result.EntryID == "" {
		return evidence, formatHAFlowErrors("KNX setup", flow)
	}
	completed = true
	return SmartHomeIntegrationConfigureEvidence{
		Ecosystem: EcosystemKNX, Path: PathKNX, HADomain: "knx",
		Status: "configured", EntryID: flow.Result.EntryID, EntryState: flow.Result.State, Created: true,
		NextSteps: []string{"Configure KNX group addresses and entities in Home Assistant (Settings -> Devices & Services -> KNX)."},
	}, nil
}

func configureMatter(
	ctx context.Context,
	client *http.Client,
	baseURL, token string,
	before haSnapshot,
	cfg MatterIntegrationConfig,
) (evidence SmartHomeIntegrationConfigureEvidence, returnErr error) {
	if existing := before.entries["matter"]; len(existing) > 0 {
		return SmartHomeIntegrationConfigureEvidence{
			Ecosystem: EcosystemMatter, Path: PathMatter, HADomain: "matter",
			Status: "preserved", EntryID: existing[0].EntryID, EntryState: existing[0].State,
			ExistingPreserved: true,
			NextSteps:         []string{"Existing Matter integration entry was preserved without modification."},
		}, nil
	}
	flow, cleanup, err := startAndCleanupHAFlow(ctx, client, baseURL, token, "matter")
	if err != nil {
		return evidence, err
	}
	completed := false
	defer func() {
		if cleanupErr := cleanup(completed); cleanupErr != nil {
			returnErr = errors.Join(returnErr, cleanupErr)
		}
	}()
	if flow.Type == "form" && flow.StepID == "on_supervisor" {
		flow, err = stepHAFlow(ctx, client, baseURL, token, flow, map[string]any{"use_addon": false})
		if err != nil {
			return evidence, fmt.Errorf("Matter manual server selection failed: %w", err)
		}
	}
	if flow.Type != "form" || flow.StepID != "manual" {
		return evidence, formatHAFlowErrors("Matter setup", flow)
	}
	flow, err = stepHAFlow(ctx, client, baseURL, token, flow, map[string]any{"url": strings.TrimSpace(cfg.ServerURL)})
	if err != nil {
		return evidence, fmt.Errorf("Matter server URL submission failed: %w", err)
	}
	if flow.Type != "create_entry" || flow.Result.EntryID == "" {
		return evidence, formatHAFlowErrors("Matter setup", flow)
	}
	completed = true
	return SmartHomeIntegrationConfigureEvidence{
		Ecosystem: EcosystemMatter, Path: PathMatter, HADomain: "matter",
		Status: "configured", EntryID: flow.Result.EntryID, EntryState: flow.Result.State, Created: true,
		NextSteps: []string{"Commission Matter devices via the Home Assistant Companion App or a Matter multi-admin pairing code."},
	}, nil
}

func configureHomeKitBridge(
	ctx context.Context,
	client *http.Client,
	baseURL, token string,
	before haSnapshot,
	cfg HomeKitBridgeIntegrationConfig,
) (evidence SmartHomeIntegrationConfigureEvidence, returnErr error) {
	if before.dockerBridgeIsolated() && !before.homeKitBridgeCompanionActive() {
		return evidence, errors.New("HomeKit Bridge cannot be reached from Apple Home on an isolated Docker bridge container without LAN mDNS and published HAP ports (21064+). Enable the opt-in private HomeKit Bridge companion (lan-discovery=true and homekit-bridge-ip=<private IPv4>) on a private home node, use Matter multi-admin with lan-discovery and matter-server, or use an external or HAOS Home Assistant instance (home-assistant-haos or home-assistant-existing)")
	}
	if before.dockerBridgeIsolated() && before.homeKitBridgeCompanionActive() {
		var blockedAccessory []string
		for _, d := range cfg.IncludeDomains {
			trimmed := strings.TrimSpace(d)
			if homeKitAccessoryModeDomains[trimmed] {
				blockedAccessory = append(blockedAccessory, trimmed)
			}
		}
		if len(blockedAccessory) > 0 {
			return evidence, fmt.Errorf("the opt-in private HomeKit Bridge companion forwards only the single bridge port (TCP 21064); accessory-mode domains (%s) spawn extra HAP ports (21065+) that are unreachable through this companion", strings.Join(blockedAccessory, ", "))
		}
	}
	if existing := before.entries["homekit"]; len(existing) > 0 {
		return SmartHomeIntegrationConfigureEvidence{
			Ecosystem: EcosystemAppleHomeKit, Path: PathHomeKitBridge, HADomain: "homekit",
			Status: "preserved", EntryID: existing[0].EntryID, EntryState: existing[0].State,
			ExistingPreserved: true, ConsentRequired: true,
			NextSteps: []string{"Existing HomeKit Bridge entry was preserved. Open Home Assistant Notifications to view its Apple Home pairing QR or PIN if not yet paired."},
		}, nil
	}
	flow, cleanup, err := startAndCleanupHAFlow(ctx, client, baseURL, token, "homekit")
	if err != nil {
		return evidence, err
	}
	completed := false
	defer func() {
		if cleanupErr := cleanup(completed); cleanupErr != nil {
			returnErr = errors.Join(returnErr, cleanupErr)
		}
	}()
	if flow.Type != "form" || flow.StepID != "user" {
		return evidence, formatHAFlowErrors("HomeKit Bridge setup", flow)
	}
	domains := make([]string, 0, len(cfg.IncludeDomains))
	accessoryModeSelected := []string{}
	for _, d := range cfg.IncludeDomains {
		trimmed := strings.TrimSpace(d)
		domains = append(domains, trimmed)
		if homeKitAccessoryModeDomains[trimmed] {
			accessoryModeSelected = append(accessoryModeSelected, trimmed)
		}
	}
	flow, err = stepHAFlow(ctx, client, baseURL, token, flow, map[string]any{"include_domains": domains})
	if err != nil {
		return evidence, fmt.Errorf("HomeKit Bridge domain selection failed: %w", err)
	}
	if flow.Type == "form" && flow.StepID == "pairing" {
		flow, err = stepHAFlow(ctx, client, baseURL, token, flow, map[string]any{})
		if err != nil {
			return evidence, fmt.Errorf("HomeKit Bridge pairing confirmation failed: %w", err)
		}
	}
	if flow.Type != "create_entry" || flow.Result.EntryID == "" {
		return evidence, formatHAFlowErrors("HomeKit Bridge setup", flow)
	}
	completed = true
	nextSteps := []string{
		"Open Home Assistant -> Notifications and scan the HomeKit Bridge QR code (or enter its PIN) in the Apple Home app on the same LAN.",
	}
	if len(accessoryModeSelected) > 0 {
		nextSteps = append(nextSteps, fmt.Sprintf("Included accessory-mode domains (%s) spawn separate HomeKit accessory entries on extra HAP ports (21065+) that must be paired individually in Apple Home.", strings.Join(accessoryModeSelected, ", ")))
	}
	return SmartHomeIntegrationConfigureEvidence{
		Ecosystem: EcosystemAppleHomeKit, Path: PathHomeKitBridge, HADomain: "homekit",
		Status: "configured", EntryID: flow.Result.EntryID, EntryState: flow.Result.State,
		Created: true, ConsentRequired: true,
		NextSteps: nextSteps,
	}, nil
}

func configureHomeKitDevice(
	ctx context.Context,
	client *http.Client,
	baseURL, token string,
	before haSnapshot,
	cfg HomeKitDeviceIntegrationConfig,
) (SmartHomeIntegrationConfigureEvidence, error) {
	flowID := strings.TrimSpace(cfg.FlowID)
	found := false
	for _, f := range before.flows["homekit_controller"] {
		if f.FlowID == flowID && f.StepID == "pair" {
			found = true
			break
		}
	}
	if !found {
		if before.dockerBridgeIsolated() {
			return SmartHomeIntegrationConfigureEvidence{}, errors.New("homekit-device flowId was not found in Home Assistant's discovered homekit_controller flows. Isolated Docker bridge networking blocks LAN mDNS and Bluetooth discovery, so use Matter multi-admin or an external or HAOS Home Assistant instance")
		}
		return SmartHomeIntegrationConfigureEvidence{}, errors.New("homekit-device flowId was not found in Home Assistant's discovered homekit_controller flows. Run inspect first")
	}
	// The GET advances HomeKit M1. Posting the PIN directly to a newly discovered
	// flow only starts pairing and silently discards that first PIN on HA Core.
	var pairing haFlowResponse
	if err := homeAssistantJSONRequest(ctx, client, baseURL, http.MethodGet, "/api/config/config_entries/flow/"+url.PathEscape(flowID), nil, token, &pairing); err != nil {
		return SmartHomeIntegrationConfigureEvidence{}, errors.New("HomeKit Device pairing could not start")
	}
	if pairing.Handler != "homekit_controller" || pairing.FlowID != flowID {
		return SmartHomeIntegrationConfigureEvidence{}, errors.New("HomeKit accessory returned an unrelated pairing flow")
	}
	if pairing.Type == "abort" {
		return SmartHomeIntegrationConfigureEvidence{}, formatHAFlowErrors("HomeKit Device pairing", pairing)
	}
	if pairing.Type == "form" && (pairing.StepID == "busy_error" || pairing.StepID == "max_tries_error" || pairing.StepID == "protocol_error") {
		return SmartHomeIntegrationConfigureEvidence{}, fmt.Errorf("HomeKit Device pairing refused by Home Assistant (%s)", pairing.StepID)
	}
	if pairing.Type != "form" || pairing.StepID != "pair" || len(pairing.Errors) != 0 {
		if len(pairing.Errors) != 0 {
			return SmartHomeIntegrationConfigureEvidence{}, formatHAFlowErrors("HomeKit Device pairing", pairing)
		}
		return SmartHomeIntegrationConfigureEvidence{}, errors.New("HomeKit accessory is not ready to accept the pairing code")
	}
	if cfg.StartPairing {
		return SmartHomeIntegrationConfigureEvidence{
			Ecosystem: EcosystemAppleHomeKit, Path: PathHomeKitDevice, HADomain: "homekit_controller",
			Status: "consent_required", ConsentRequired: true, FlowID: flowID,
			NextSteps: []string{"Read the PIN on the accessory, then submit the same flowId with pairingCode instead of startPairing."},
		}, nil
	}
	flow, err := stepHAFlow(ctx, client, baseURL, token, pairing, map[string]any{"pairing_code": strings.TrimSpace(cfg.PairingCode)})
	if err != nil {
		return SmartHomeIntegrationConfigureEvidence{}, errors.New("HomeKit Device pairing submission failed")
	}
	if flow.Type != "create_entry" || flow.Result.EntryID == "" || flow.FlowID != flowID || flow.Handler != "homekit_controller" {
		return SmartHomeIntegrationConfigureEvidence{}, formatHAFlowErrors("HomeKit Device pairing", flow)
	}
	return SmartHomeIntegrationConfigureEvidence{
		Ecosystem: EcosystemAppleHomeKit, Path: PathHomeKitDevice, HADomain: "homekit_controller",
		Status: "configured", EntryID: flow.Result.EntryID, EntryState: flow.Result.State, Created: true,
		NextSteps: []string{"Verify the paired HomeKit accessory entities in Home Assistant."},
	}, nil
}

func configureOAuthEcosystem(
	ctx context.Context,
	client *http.Client,
	baseURL, token string,
	before haSnapshot,
	target HomeAssistantIntegrationTarget,
	ecosystem, pathID, haDomain string,
	requireCloudComponent bool,
	cfg OAuthIntegrationConfig,
) (evidence SmartHomeIntegrationConfigureEvidence, returnErr error) {
	var pendingID string
	if cfg.ResumeFlowID != "" {
		var err error
		pendingID, err = target.pendingFlow(haDomain, before.summary.ExternalURL, cfg.ResumeFlowID, time.Now())
		if err != nil {
			return evidence, err
		}
	}
	if existing := before.entries[haDomain]; len(existing) > 0 {
		idx := slices.IndexFunc(existing, func(entry SmartHomeIntegrationEntry) bool { return entry.State == "loaded" && entry.DisabledBy == "" })
		if idx < 0 {
			return evidence, fmt.Errorf("existing %s entry is not enabled and loaded; repair it in Home Assistant before retrying", haDomain)
		}
		return SmartHomeIntegrationConfigureEvidence{
			Ecosystem: ecosystem, Path: pathID, HADomain: haDomain,
			Status: "preserved", EntryID: existing[idx].EntryID, EntryState: existing[idx].State,
			ExistingPreserved: true,
			NextSteps:         []string{"Existing " + haDomain + " integration entry was preserved without modification."},
		}, nil
	}
	if requireCloudComponent && !before.summary.CloudComponentLoaded {
		return evidence, fmt.Errorf("%s requires Home Assistant's `cloud` component (included in `default_config:`) before starting OAuth setup", haDomain)
	}
	if cfg.StartOAuthFlow || cfg.ResumeFlowID != "" {
		if !before.components["my"] && !before.summary.ExternalURLHTTPS {
			return evidence, errors.New("OAuth requires the My Home Assistant redirect or Home Assistant's HTTPS external URL")
		}
		if before.summary.ExternalURLHTTPS {
			httpClient := *client
			httpClient.Transport = haFrontendTransport{RoundTripper: client.Transport, origin: before.summary.ExternalURL}
			client = &httpClient
		}
	}
	if cfg.ResumeFlowID != "" {
		return resumeHomeAssistantOAuth(ctx, client, baseURL, token, ecosystem, pathID, haDomain, before.summary.ExternalURL, pendingID, cfg)
	}
	credCreated := false
	if strings.TrimSpace(cfg.ClientID) != "" && !before.appCreds.contains(haDomain, cfg.ClientID) {
		if !before.summary.ApplicationCredentialsLoaded {
			return evidence, fmt.Errorf("%s application credentials require Home Assistant's `application_credentials` component", haDomain)
		}
		if err := createHomeAssistantApplicationCredential(ctx, client, baseURL, token, haDomain, cfg.CredentialName, strings.TrimSpace(cfg.ClientID), cfg.ClientSecret); err != nil {
			return evidence, err
		}
		credCreated = true
	}
	if !cfg.StartOAuthFlow {
		return SmartHomeIntegrationConfigureEvidence{
			Ecosystem: ecosystem, Path: pathID, HADomain: haDomain,
			Status: "consent_required", ApplicationCredentialsCreated: credCreated, ConsentRequired: true,
			NextSteps: []string{
				"Application credentials are stored in Home Assistant. Re-run with `startOAuthFlow: true` (or add the integration in Home Assistant UI) to complete owner browser OAuth consent.",
			},
		}, nil
	}
	flow, cleanup, err := startAndCleanupHAFlow(ctx, client, baseURL, token, haDomain)
	if err != nil {
		return evidence, err
	}
	keepOpen := false
	defer func() {
		if cleanupErr := cleanup(keepOpen); cleanupErr != nil {
			returnErr = errors.Join(returnErr, cleanupErr)
		}
	}()
	// Walk known non-secret setup forms (implementation picker, Nest project IDs)
	// until Home Assistant emits the interactive OAuth external step URL.
	for range 4 {
		switch flow.Type {
		case "external":
			if flow.Handler != haDomain || !haConnectorID.MatchString(flow.FlowID) || !validHomeAssistantAuthorizationURL(haDomain, flow.URL, before.summary.ExternalURL) {
				return evidence, fmt.Errorf("%s OAuth flow did not return a trusted authorization URL", haDomain)
			}
			handle, signErr := target.issueFlow(haDomain, before.summary.ExternalURL, flow.FlowID, time.Now())
			if signErr != nil {
				return evidence, signErr
			}
			keepOpen = true
			return SmartHomeIntegrationConfigureEvidence{
				Ecosystem: ecosystem, Path: pathID, HADomain: haDomain,
				Status: "consent_required", ApplicationCredentialsCreated: credCreated,
				ConsentRequired: true, FlowID: handle, AuthorizeURL: flow.URL,
				NextSteps: []string{
					"Open the private authorizeUrl in the owner browser. For a My Home Assistant redirect, select this Home Assistant instance and sign in there first.",
					"After consent, repeat configure in this workspace within 30 minutes. Use the same access method and set oauth.resumeFlowId to this signed flowId. Nest also needs existing Pub/Sub settings.",
				},
			}, nil
		case "form":
			if len(flow.Errors) != 0 {
				return evidence, formatHAFlowErrors(haDomain+" OAuth setup", flow)
			}
			switch flow.StepID {
			case "create_cloud_project":
				return evidence, errors.New("register Google Nest application credentials in Home Assistant before starting Device Access consent")
			case "pick_implementation":
				impl := strings.TrimSpace(cfg.Implementation)
				if impl == "" {
					impl = singleSelectOption(flow.DataSchema, "implementation")
				}
				if impl == "" {
					return evidence, fmt.Errorf("%s has multiple OAuth implementations; set oauth.implementation explicitly", haDomain)
				}
				flow, err = stepHAFlow(ctx, client, baseURL, token, flow, map[string]any{"implementation": impl})
			case "cloud_project":
				if strings.TrimSpace(cfg.CloudProjectID) == "" {
					return evidence, errors.New("google-nest requires oauth.cloudProjectId to advance past the cloud_project step")
				}
				flow, err = stepHAFlow(ctx, client, baseURL, token, flow, map[string]any{"cloud_project_id": strings.TrimSpace(cfg.CloudProjectID)})
			case "device_project":
				if strings.TrimSpace(cfg.DeviceAccessProjectID) == "" {
					return evidence, errors.New("google-nest requires oauth.deviceAccessProjectId to advance past the device_project step")
				}
				flow, err = stepHAFlow(ctx, client, baseURL, token, flow, map[string]any{"project_id": strings.TrimSpace(cfg.DeviceAccessProjectID)})
			default:
				return evidence, formatHAFlowErrors(haDomain+" OAuth setup", flow)
			}
			if err != nil {
				return evidence, fmt.Errorf("%s OAuth config step %q failed: %w", haDomain, flow.StepID, err)
			}
		default:
			return evidence, formatHAFlowErrors(haDomain+" OAuth setup", flow)
		}
	}
	return evidence, formatHAFlowErrors(haDomain+" OAuth setup", flow)
}

func singleSelectOption(schema []haFlowSchemaField, fieldName string) string {
	options, ok := haSchemaFieldOptions(schema, fieldName)
	if ok && len(options) == 1 {
		return options[0]
	}
	return ""
}
