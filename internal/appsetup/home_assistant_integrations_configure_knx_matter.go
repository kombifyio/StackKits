package appsetup

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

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
