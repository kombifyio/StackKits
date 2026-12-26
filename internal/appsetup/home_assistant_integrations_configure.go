package appsetup

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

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
