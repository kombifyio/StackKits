package appsetup

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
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
