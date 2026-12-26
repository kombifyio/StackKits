package appsetup

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"net/http"
	"strings"
)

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
