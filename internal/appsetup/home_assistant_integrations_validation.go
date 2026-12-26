package appsetup

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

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
