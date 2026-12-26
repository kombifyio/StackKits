package appsetup

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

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
