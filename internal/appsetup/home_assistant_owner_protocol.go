package appsetup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

const (
	// HomeAssistantPinnedVersion is the Home Assistant release used by the
	// native Architecture v2 workload. Callers must bind setup to the version
	// admitted by their applied workload.
	HomeAssistantPinnedVersion = architecturev2renderer.HomeAssistantRelease

	homeAssistantClientID         = "http://stackkit"
	homeAssistantRedirectURI      = "http://stackkit"
	homeAssistantBodyLimit        = 1 << 20
	homeAssistantWSLimit          = 64 << 10
	homeAssistantSetupTimeout     = 3 * time.Minute
	homeAssistantWebSocketTimeout = 20 * time.Second
	homeAssistantCleanupTimeout   = 5 * time.Second
)

// HomeAssistantOwnerRequest contains the credentials used for the local
// Home Assistant owner setup. Passwords and tokens are used only in memory.
type HomeAssistantOwnerRequest struct {
	// Connector is explicit local Owner authorization, never inferred from setup.
	Connector *HomeAssistantConnectorRequest
	// RecordConnectorDispatch durably records the first possible effect
	// of a reviewed change after the installed owner has been authenticated.
	RecordConnectorDispatch func() error `json:"-"`
	// OIDC is supplied only from verified StackKits owner custody.
	CompleteOnboarding bool
	OIDC               *HomeAssistantOIDCBinding
	MQTT               *HomeAssistantMQTTRequest
	Username           string
	Password           string
	DisplayName        string
	Language           string
	ExpectedVersion    string
}

// HomeAssistantOwnerResult is the typed, post-login readback of the owner
// setup. A successful return proves the current authenticated user is both an
// owner and an administrator; onboarding completion is reported separately.
type HomeAssistantOwnerResult struct {
	MCPSetup           string                          `json:"mcpSetup,omitempty"`
	MQTT               *HomeAssistantMQTTEvidence      `json:"mqtt,omitempty"`
	Connector          *HomeAssistantConnectorEvidence `json:"connector,omitempty"`
	UserID             string                          `json:"userId"`
	UserIsOwner        bool                            `json:"userIsOwner"`
	UserIsAdmin        bool                            `json:"userIsAdmin"`
	ServerInitialized  bool                            `json:"serverInitialized"`
	OnboardingComplete bool                            `json:"onboardingComplete"`
	Version            string                          `json:"version"`
}

func containsHomeAssistantComponent(components []string, wanted string) bool {
	for _, component := range components {
		if strings.TrimSpace(component) == wanted {
			return true
		}
	}
	return false
}

type homeAssistantHTTPError struct {
	method string
	path   string
	status int
}

func (e *homeAssistantHTTPError) Error() string {
	return fmt.Sprintf("Home Assistant %s %s returned HTTP %d", e.method, e.path, e.status)
}

type homeAssistantOnboarding struct {
	steps     []homeAssistantOnboardingStep
	available bool
	userDone  bool
	complete  bool
	notFound  bool
}

type homeAssistantOnboardingStep struct {
	Step string `json:"step"`
	Done bool   `json:"done"`
}

type homeAssistantOnboardingCreate struct {
	AuthCode string `json:"auth_code"`
}

type homeAssistantLoginFlow struct {
	Type       string                     `json:"type"`
	FlowID     string                     `json:"flow_id"`
	StepID     string                     `json:"step_id"`
	Result     string                     `json:"result"`
	Errors     map[string]string          `json:"errors"`
	DataSchema []homeAssistantSchemaField `json:"data_schema"`
}

type homeAssistantSchemaField struct {
	Name string `json:"name"`
}

type homeAssistantTokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
}

func revokeHomeAssistantRefreshToken(ctx context.Context, client *http.Client, baseURL, refreshToken string) error {
	values := url.Values{"token": {refreshToken}}
	return homeAssistantFormRequest(ctx, client, baseURL, "/auth/revoke", values, nil)
}

func rememberHomeAssistantRefreshToken(tokens []string, token string) []string {
	token = strings.TrimSpace(token)
	if token == "" {
		return tokens
	}
	for _, existing := range tokens {
		if existing == token {
			return tokens
		}
	}
	return append(tokens, token)
}

func revokeHomeAssistantRefreshTokens(client *http.Client, baseURL string, tokens []string) error {
	var cleanupErr error
	for _, token := range tokens {
		if token == "" {
			continue
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), homeAssistantCleanupTimeout)
		err := revokeHomeAssistantRefreshToken(cleanupCtx, client, baseURL, token)
		cancel()
		if err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
		}
	}
	return cleanupErr
}

type homeAssistantConfig struct {
	State      string   `json:"state"`
	Version    string   `json:"version"`
	Components []string `json:"components"`
}

type homeAssistantWSGreeting struct {
	Type      string `json:"type"`
	HAVersion string `json:"ha_version"`
}

type homeAssistantCurrentUser struct {
	ID      string `json:"id"`
	IsOwner *bool  `json:"is_owner"`
	IsAdmin *bool  `json:"is_admin"`
}

type homeAssistantWSAuthResult struct {
	Type      string `json:"type"`
	HAVersion string `json:"ha_version"`
}

type homeAssistantWSResult struct {
	ID      int64           `json:"id"`
	Type    string          `json:"type"`
	Success bool            `json:"success"`
	Result  json.RawMessage `json:"result"`
}

func homeAssistantWebSocketError(ctx context.Context, phase string, err error) error {
	failure := errors.New(phase)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return errors.Join(failure, ctxErr)
	}
	if errors.Is(err, context.Canceled) {
		return errors.Join(failure, context.Canceled)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.Join(failure, context.DeadlineExceeded)
	}
	return failure
}

func homeAssistantWebSocketURL(baseURL string) (string, error) {
	endpoint, err := homeAssistantEndpointURL(baseURL, "/api/websocket")
	if err != nil {
		return "", err
	}
	return endpoint, nil
}
