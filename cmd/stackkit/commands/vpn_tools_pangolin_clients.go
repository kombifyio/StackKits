package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/identity"
)

func (d *pangolinVPNDriver) call(ctx context.Context, method, path string, body, out any) (int, error) {
	key, err := identity.ReadHomeVPNSecret(d.h.root, "pangolin-api-key")
	if err != nil {
		return 0, errors.New("VPN add-on: Pangolin needs the Owner's organization API key (stackkit vpn enable --tool pangolin --api-key-file)")
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(d.h.selection.Pangolin.API, "/")+path, reader)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(key)))
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := d.pangolinClient().Do(request)
	if err != nil {
		return 0, fmt.Errorf("VPN add-on: the Pangolin server is unreachable: %w", err)
	}
	defer response.Body.Close()
	var envelope struct {
		Data    json.RawMessage `json:"data"`
		Success bool            `json:"success"`
		Message string          `json:"message"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&envelope)
	if response.StatusCode >= 300 || decodeErr != nil || !envelope.Success {
		return response.StatusCode, fmt.Errorf("VPN add-on: Pangolin API %s %s: HTTP %d %s", method, path, response.StatusCode, envelope.Message)
	}
	if out != nil && len(envelope.Data) > 0 {
		return response.StatusCode, json.Unmarshal(envelope.Data, out)
	}
	return response.StatusCode, nil
}

// pangolinClient trusts the Owner's Pangolin CA when one was given (a
// self-hosted server with a private CA), otherwise the system roots. It is
// built once per driver, so the reconciler reuses its connections.
func (d *pangolinVPNDriver) pangolinClient() *http.Client {
	d.once.Do(func() {
		raw, err := identity.ReadHomeVPNSecret(d.h.root, "pangolin-ca.pem")
		if err != nil {
			return
		}
		if pool, poolErr := x509SystemPoolWith(raw); poolErr == nil {
			d.client = &http.Client{Timeout: d.client.Timeout, Transport: &http.Transport{TLSClientConfig: tlsConfigWithRoots(pool)}}
		}
	})
	return d.client
}

func (d *pangolinVPNDriver) org() string { return url.PathEscape(d.h.selection.Pangolin.OrgID) }

func (d *pangolinVPNDriver) issue(ctx context.Context, deviceID string) (identity.HomeVPNPeer, map[string]any, error) {
	if d.h.selection.Pangolin.ResourceID <= 0 {
		return identity.HomeVPNPeer{}, nil, errors.New("VPN add-on: Pangolin has no site address resource yet; run stackkit vpn enable again")
	}
	var defaults struct {
		OlmID     string `json:"olmId"`
		OlmSecret string `json:"olmSecret"`
		Subnet    string `json:"subnet"`
	}
	if _, err := d.call(ctx, http.MethodGet, "/org/"+d.org()+"/pick-client-defaults", nil, &defaults); err != nil {
		return identity.HomeVPNPeer{}, nil, err
	}
	if defaults.OlmID == "" || defaults.OlmSecret == "" {
		return identity.HomeVPNPeer{}, nil, errors.New("VPN add-on: Pangolin returned no client credentials")
	}
	var client struct {
		ClientID int `json:"clientId"`
	}
	body := map[string]any{"name": vpnPangolinClientPrefix + deviceID[:16], "olmId": defaults.OlmID, "secret": defaults.OlmSecret, "subnet": defaults.Subnet, "type": "olm"}
	if _, err := d.call(ctx, http.MethodPut, "/org/"+d.org()+"/client", body, &client); err != nil {
		return identity.HomeVPNPeer{}, nil, err
	}
	if client.ClientID <= 0 {
		return identity.HomeVPNPeer{}, nil, errors.New("VPN add-on: Pangolin returned no client")
	}
	ref := strconv.Itoa(client.ClientID)
	if _, err := d.call(ctx, http.MethodPost, "/site-resource/"+strconv.Itoa(d.h.selection.Pangolin.ResourceID)+"/clients/add", map[string]any{"clientId": client.ClientID}, nil); err != nil {
		_, _ = d.call(ctx, http.MethodDelete, "/client/"+ref, nil, nil)
		return identity.HomeVPNPeer{}, nil, err
	}
	answer := map[string]any{
		"endpoint": d.h.selection.Pangolin.Endpoint, "olmId": defaults.OlmID, "secret": defaults.OlmSecret, "resource": d.h.site.String(),
		"join": "olm --id <olmId> --secret <secret> --endpoint " + d.h.selection.Pangolin.Endpoint,
	}
	if ca, err := identity.ReadHomeVPNSecret(d.h.root, "pangolin-ca.pem"); err == nil {
		answer["caPem"] = string(ca)
	}
	return identity.HomeVPNPeer{KeyRef: defaults.OlmID, NodeRef: ref, State: identity.HomeVPNPeerBound}, answer, nil
}

type pangolinClient struct {
	ClientID int    `json:"clientId"`
	Name     string `json:"name"`
	OlmID    string `json:"olmId"`
}

func (d *pangolinVPNDriver) clients(ctx context.Context) ([]pangolinClient, error) {
	var listing struct {
		Clients []pangolinClient `json:"clients"`
	}
	if _, err := d.call(ctx, http.MethodGet, "/org/"+d.org()+"/clients?pageSize=1000", nil, &listing); err != nil {
		return nil, err
	}
	return listing.Clients, nil
}

func (d *pangolinVPNDriver) live(ctx context.Context) ([]identity.HomeVPNLiveNode, error) {
	clients, err := d.clients(ctx)
	if err != nil {
		return nil, err
	}
	var live []identity.HomeVPNLiveNode
	for _, client := range clients {
		if strings.HasPrefix(client.Name, vpnPangolinClientPrefix) {
			// A client is created for one device and bound at once, so one
			// the ledger does not keep goes at once (KeyRef set).
			keyRef := client.OlmID
			if keyRef == "" {
				keyRef = "client-" + strconv.Itoa(client.ClientID)
			}
			live = append(live, identity.HomeVPNLiveNode{Ref: strconv.Itoa(client.ClientID), KeyRef: keyRef})
		}
	}
	return live, nil
}

func (d *pangolinVPNDriver) remove(ctx context.Context, removals identity.HomeVPNRemovals) error {
	var failures []string
	nodes := slices.Clone(removals.Nodes)
	for _, settled := range removals.Settled {
		if settled.NodeRef != "" {
			nodes = append(nodes, identity.HomeVPNLiveNode{Ref: settled.NodeRef})
		}
	}
	seen := map[string]bool{}
	for _, node := range nodes {
		if seen[node.Ref] {
			continue
		}
		seen[node.Ref] = true
		if status, err := d.call(ctx, http.MethodDelete, "/client/"+url.PathEscape(node.Ref), nil, nil); err != nil && status != http.StatusNotFound {
			failures = append(failures, err.Error())
		}
	}
	if len(failures) > 0 {
		return errors.New(strings.Join(failures, "; "))
	}
	return nil
}

func (d *pangolinVPNDriver) endpointHost() string {
	parsed, err := url.Parse(d.h.selection.Pangolin.Endpoint)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}
