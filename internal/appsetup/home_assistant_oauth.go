package appsetup

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
)

// HomeAssistantIntegrationTarget comes from the verified applied workload.
// A fresh session may reach it on a different ephemeral loopback port.
type HomeAssistantIntegrationTarget struct {
	Workspace, InstanceRef, ArtifactDigest, AuthSource, ConnectorOperationID string
	ManagedBridge                                                            bool
	// HomeKitBridgeLANIP is the applied opt-in private RFC 1918 IPv4 address
	// of the governed homekit-bridge-lan companion (TCP 21064 only), or "".
	HomeKitBridgeLANIP string
}

// HA excludes user-started flows from config_entries/flow/progress. Even
// reading a flow by ID can finish a callback and create an entry. Authenticate
// its exact binding locally before any such request. No OAuth URL, provider
// state or session material is written to the workspace.
const homeAssistantConsentWindow = 30 * time.Minute

var homeAssistantArtifactDigest = regexp.MustCompile("^sha256:[0-9a-f]{64}$")
var homeAssistantFlowHandle = regexp.MustCompile("^ha1[.]([1-9][0-9]{9})[.]([A-Za-z0-9_-]{86})[.]([A-Za-z0-9][A-Za-z0-9._:-]{0,127})$")

func (t HomeAssistantIntegrationTarget) flowBinding(domain, origin, id, issued string) ([]byte, error) {
	if t.Workspace == "" || t.InstanceRef == "" || !homeAssistantArtifactDigest.MatchString(t.ArtifactDigest) ||
		!((t.AuthSource == "home-assistant-owner-file" && t.ConnectorOperationID == "") || (t.AuthSource == "home-assistant-connector" && t.ConnectorOperationID != "")) {
		return nil, errors.New("Home Assistant OAuth requires the verified local deployment")
	}
	root, err := filepath.Abs(t.Workspace)
	if err != nil {
		return nil, errors.New("cannot bind the Home Assistant workspace")
	}
	return json.Marshal([]string{root, t.InstanceRef, t.ArtifactDigest, t.AuthSource, t.ConnectorOperationID, domain, origin, id, issued})
}

func (t HomeAssistantIntegrationTarget) issueFlow(domain, origin, id string, now time.Time) (string, error) {
	issued := strconv.FormatInt(now.Unix(), 10)
	binding, err := t.flowBinding(domain, origin, id, issued)
	if err != nil {
		return "", err
	}
	sig, err := localevidence.SignHomeAssistantFlow(t.Workspace, binding)
	if err != nil {
		return "", errors.New("could not authorize a continuation for the local Home Assistant owner")
	}
	return "ha1." + issued + "." + sig + "." + id, nil
}

func (t HomeAssistantIntegrationTarget) pendingFlow(domain, origin, handle string, now time.Time) (string, error) {
	refused := errors.New("the requested OAuth flow is not pending for this Home Assistant owner, deployment and integration")
	parts := homeAssistantFlowHandle.FindStringSubmatch(handle)
	if parts == nil {
		return "", refused
	}
	seconds, err := strconv.ParseInt(parts[1], 10, 64)
	age := now.Sub(time.Unix(seconds, 0))
	if err != nil || age < 0 || age >= homeAssistantConsentWindow {
		return "", errors.New("Home Assistant OAuth continuation has expired or its issue time is invalid. Inspect the integration before restarting")
	}
	binding, err := t.flowBinding(domain, origin, parts[3], parts[1])
	if err != nil || localevidence.VerifyHomeAssistantFlow(t.Workspace, binding, parts[2]) != nil {
		return "", refused
	}
	return parts[3], nil
}

// The callback must be derived from Home Assistant's own configured origin,
// never from a node-local port used to reach its API.
func homeAssistantFrontendOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

type haFrontendTransport struct {
	http.RoundTripper
	origin string
}

func (t haFrontendTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("HA-Frontend-Base", t.origin)
	return t.RoundTripper.RoundTrip(req)
}

var (
	nestAuthorizationPath = regexp.MustCompile("^/partnerconnections/[A-Za-z0-9._-]+/auth$")
	nestTopicPath         = regexp.MustCompile("^projects/[A-Za-z0-9.-]+/topics/[A-Za-z][A-Za-z0-9._~+%-]{2,254}$")
	nestSubscriptionPath  = regexp.MustCompile("^projects/[A-Za-z0-9.-]+/subscriptions/[A-Za-z][A-Za-z0-9._~+%-]{2,254}$")
)

// Accept only the authorization endpoints used by the pinned HA implementations.
// The resulting link (including OAuth state) belongs to the interactive owner.
func validHomeAssistantAuthorizationURL(domain, raw, origin string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.RawPath != "" || u.Opaque != "" {
		return false
	}
	values, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(values["state"]) != 1 || values.Get("state") == "" || len(values["client_id"]) != 1 || values.Get("client_id") == "" || len(values["redirect_uri"]) != 1 {
		return false
	}
	for key := range values {
		switch strings.ToLower(key) {
		case "access_token", "client_secret", "id_token", "refresh_token", "code", "password":
			return false
		}
	}
	callback := values.Get("redirect_uri")
	if callback != "https://my.home-assistant.io/redirect/oauth" && (!strings.HasPrefix(origin, "https://") || callback != origin+"/auth/external/callback") {
		return false
	}
	switch domain {
	case "smartthings":
		return u.Host == "api.smartthings.com" && u.Path == "/oauth/authorize"
	case "google_assistant_sdk":
		return u.Host == "accounts.google.com" && u.Path == "/o/oauth2/v2/auth"
	case "nest":
		return u.Host == "nestservices.google.com" && nestAuthorizationPath.MatchString(u.Path)
	}
	return false
}

// A browser redirect marks the external step done. HA advances to creation
// only when the original client reopens that same flow. Nest additionally
// needs a topic and subscription. Never create or grant cloud resources here.
func resumeHomeAssistantOAuth(ctx context.Context, client *http.Client, baseURL, token, ecosystem, path, domain, origin, id string, cfg OAuthIntegrationConfig) (SmartHomeIntegrationConfigureEvidence, error) {
	var flow haFlowResponse
	evidence := SmartHomeIntegrationConfigureEvidence{Ecosystem: ecosystem, Path: path, HADomain: domain, Status: "consent_required", ConsentRequired: true, FlowID: cfg.ResumeFlowID}
	if err := homeAssistantJSONRequest(ctx, client, baseURL, http.MethodGet, "/api/config/config_entries/flow/"+url.PathEscape(id), nil, token, &flow); err != nil {
		return evidence, errors.New("Home Assistant OAuth flow is unavailable or expired; inspect the integration before restarting")
	}
	for range 4 {
		if flow.FlowID != id || flow.Handler != domain {
			return evidence, errors.New("Home Assistant OAuth response does not match the requested flow and integration")
		}
		switch flow.Type {
		case "create_entry":
			if flow.Result.EntryID == "" || flow.Result.Domain != domain {
				return evidence, errors.New("Home Assistant returned an unrelated OAuth entry")
			}
			evidence.Status, evidence.Created, evidence.ConsentRequired, evidence.EntryID = "configured", true, false, flow.Result.EntryID
			return evidence, nil
		case "external":
			if !validHomeAssistantAuthorizationURL(domain, flow.URL, origin) {
				return evidence, errors.New("Home Assistant returned an unexpected authorization URL")
			}
			evidence.AuthorizeURL = flow.URL
			evidence.NextSteps = []string{"Complete the provider consent in your browser and retry this same resumeFlowId."}
			return evidence, nil
		case "form":
			if domain != "nest" || len(flow.Errors) != 0 {
				return evidence, formatHAFlowErrors("OAuth continuation", flow)
			}
		default:
			return evidence, formatHAFlowErrors("OAuth continuation", flow)
		}
		data := map[string]any{}
		switch flow.StepID {
		case "pubsub_topic":
			if cfg.TopicName == "" {
				evidence.NextSteps = []string{"Supply oauth.topicName with the existing projects/PROJECT/topics/TOPIC selected in Google Device Access."}
				return evidence, nil
			}
			allowed, ok := haSchemaFieldOptions(flow.DataSchema, "topic_name")
			if !ok || !slices.Contains(allowed, cfg.TopicName) {
				return evidence, errors.New("select an existing Nest topic offered by Home Assistant for this flow")
			}
			data["topic_name"] = cfg.TopicName
		case "pubsub_topic_confirm":
			if !cfg.TopicConfirmed {
				evidence.NextSteps = []string{"Verify the selected topic in Google Device Access and set oauth.topicConfirmed to true."}
				return evidence, nil
			}
		case "pubsub_subscription":
			if cfg.SubscriptionName == "" {
				evidence.NextSteps = []string{"Supply oauth.subscriptionName with an existing projects/PROJECT/subscriptions/SUBSCRIPTION for the selected topic."}
				return evidence, nil
			}
			allowed, ok := haSchemaFieldOptions(flow.DataSchema, "subscription_name")
			if !ok || !slices.Contains(allowed, cfg.SubscriptionName) {
				return evidence, errors.New("select an existing Nest subscription offered by Home Assistant for this flow")
			}
			data["subscription_name"] = cfg.SubscriptionName
		default:
			return evidence, formatHAFlowErrors("Nest Pub/Sub", flow)
		}
		var err error
		flow, err = stepHAFlow(ctx, client, baseURL, token, flow, data)
		if err != nil {
			return evidence, errors.New("Home Assistant rejected the selected Nest Pub/Sub configuration")
		}
	}
	return evidence, errors.New("Nest setup did not finish within the expected steps")
}
