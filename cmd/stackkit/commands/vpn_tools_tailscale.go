package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/identity"
)

// ---- Tailscale --------------------------------------------------------------

const tailscaleAPIBase = "https://api.tailscale.com/api/v2"

type tailscaleVPNDriver struct {
	h      vpnHost
	api    string
	client *http.Client
	mu     sync.Mutex
	token  string
	expiry time.Time
}

func (d *tailscaleVPNDriver) guard(ctx context.Context) error {
	return applyVPNNodeGuard(ctx, d.h.root, identity.HomeVPNToolTailscale)
}

func (d *tailscaleVPNDriver) probeFrom(context.Context, netip.Addr) bool { return false }

type tailscaleOAuthClient struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
}

func (d *tailscaleVPNDriver) bearer(ctx context.Context) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.token != "" && time.Until(d.expiry) > time.Minute {
		return d.token, nil
	}
	raw, err := identity.ReadHomeVPNSecret(d.h.root, "tailscale-oauth-client.json")
	if err != nil {
		return "", errors.New("VPN add-on: Tailscale needs the Owner's OAuth client (stackkit vpn enable --tool tailscale --oauth-client-file)")
	}
	var client tailscaleOAuthClient
	if json.Unmarshal(raw, &client) != nil || client.ClientID == "" || client.ClientSecret == "" {
		return "", errors.New("VPN add-on: the Tailscale OAuth client file needs clientId and clientSecret")
	}
	form := url.Values{"client_id": {client.ClientID}, "client_secret": {client.ClientSecret}, "grant_type": {"client_credentials"}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, d.api+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := d.client.Do(request)
	if err != nil {
		return "", fmt.Errorf("VPN add-on: Tailscale's coordination server is unreachable: %w", err)
	}
	defer response.Body.Close()
	var token struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&token) != nil || token.AccessToken == "" {
		return "", fmt.Errorf("VPN add-on: Tailscale refused the OAuth client (HTTP %d); the tool stays unavailable", response.StatusCode)
	}
	d.token, d.expiry = token.AccessToken, time.Now().Add(time.Duration(token.ExpiresIn)*time.Second)
	return d.token, nil
}

func (d *tailscaleVPNDriver) call(ctx context.Context, method, path string, body, out any) (int, error) {
	token, err := d.bearer(ctx)
	if err != nil {
		return 0, err
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, d.api+path, reader)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := d.client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 {
		return response.StatusCode, fmt.Errorf("VPN add-on: Tailscale API %s %s: HTTP %d", method, path, response.StatusCode)
	}
	if out != nil {
		return response.StatusCode, json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(out)
	}
	return response.StatusCode, nil
}

func (d *tailscaleVPNDriver) tailnet() string {
	if d.h.selection.Tailscale == nil {
		return "-"
	}
	return url.PathEscape(d.h.selection.Tailscale.Tailnet)
}

type tailscaleKey struct {
	ID  string `json:"id"`
	Key string `json:"key"`
}

func (d *tailscaleVPNDriver) createKey(ctx context.Context, tag string) (tailscaleKey, error) {
	body := map[string]any{
		"capabilities":  map[string]any{"devices": map[string]any{"create": map[string]any{"reusable": false, "ephemeral": false, "preauthorized": true, "tags": []string{tag}}}},
		"expirySeconds": int(vpnJoinKeyLifetime / time.Second), "description": "stackkit vpn add-on",
	}
	var key tailscaleKey
	if _, err := d.call(ctx, http.MethodPost, "/tailnet/"+d.tailnet()+"/keys", body, &key); err != nil {
		return tailscaleKey{}, err
	}
	if key.ID == "" || key.Key == "" {
		return tailscaleKey{}, errors.New("VPN add-on: Tailscale returned no join key")
	}
	return key, nil
}

type tailscaleDevice struct {
	ID        string    `json:"id"`
	Addresses []string  `json:"addresses"`
	Tags      []string  `json:"tags"`
	Hostname  string    `json:"hostname"`
	Created   time.Time `json:"created"`
}

func (d *tailscaleVPNDriver) devices(ctx context.Context) ([]tailscaleDevice, error) {
	var listing struct {
		Devices []tailscaleDevice `json:"devices"`
	}
	if _, err := d.call(ctx, http.MethodGet, "/tailnet/"+d.tailnet()+"/devices?fields=all", nil, &listing); err != nil {
		return nil, err
	}
	return listing.Devices, nil
}

func (d *tailscaleVPNDriver) up(ctx context.Context) error {
	if _, err := d.bearer(ctx); err != nil {
		return err
	}
	image, err := vpnToolImage(identity.HomeVPNToolTailscale, "tailscale-node")
	if err != nil {
		return err
	}
	if err := requireVPNNodeInterfaceFree(ctx); err != nil {
		return err
	}
	if err := ensureVPNNodeKey(d.h, func() (string, error) {
		key, err := d.createKey(ctx, vpnNodeTag)
		return key.Key, err
	}); err != nil {
		return err
	}
	compose := "name: " + vpnComposeProject + "\nservices:\n" + vpnNodeService(d.h, image, "", false)
	if err := writeVPNPrivateFile(d.h.composeFile(), []byte(compose)); err != nil {
		return err
	}
	if err := vpnCompose(ctx, d.h, "up", "-d", "--remove-orphans"); err != nil {
		return fmt.Errorf("VPN add-on: start the Authority's node: %w", err)
	}
	var node tailscaleDevice
	if err := waitVPN(ctx, "the Authority's node", func() bool {
		devices, err := d.devices(ctx)
		if err != nil {
			return false
		}
		for _, device := range devices {
			if slices.Contains(device.Tags, vpnNodeTag) && device.Hostname == "stackkit-authority" {
				node = device
				return true
			}
		}
		return false
	}); err != nil {
		return err
	}
	if _, err := d.call(ctx, http.MethodPost, "/device/"+url.PathEscape(node.ID)+"/routes", map[string]any{"routes": []string{d.h.site.String() + "/32"}}, nil); err != nil {
		return fmt.Errorf("VPN add-on: approve the site address route in the tailnet: %w", err)
	}
	if err := writeVPNPrivateFile(d.h.dir("node.env"), []byte{}); err != nil {
		return err
	}
	return d.guard(ctx)
}

func (d *tailscaleVPNDriver) issue(ctx context.Context, _ string) (identity.HomeVPNPeer, map[string]any, error) {
	key, err := d.createKey(ctx, vpnDeviceTag)
	if err != nil {
		return identity.HomeVPNPeer{}, nil, err
	}
	answer := map[string]any{
		"authKey": key.Key, "authKeyExpiresIn": int(vpnJoinKeyLifetime / time.Second), "routes": []string{d.h.site.String() + "/32"}, "acceptRoutes": true,
		"join": "tailscale up --auth-key=<authKey> --accept-routes",
	}
	return identity.HomeVPNPeer{KeyRef: key.ID}, answer, nil
}

func (d *tailscaleVPNDriver) live(ctx context.Context) ([]identity.HomeVPNLiveNode, error) {
	devices, err := d.devices(ctx)
	if err != nil {
		return nil, err
	}
	var live []identity.HomeVPNLiveNode
	for _, device := range devices {
		if slices.Contains(device.Tags, vpnDeviceTag) {
			live = append(live, identity.HomeVPNLiveNode{Ref: device.ID, Addresses: device.Addresses, CreatedAt: device.Created})
		}
	}
	return live, nil
}

func (d *tailscaleVPNDriver) remove(ctx context.Context, removals identity.HomeVPNRemovals) error {
	var failures []string
	for _, node := range removals.Nodes {
		if status, err := d.call(ctx, http.MethodDelete, "/device/"+url.PathEscape(node.Ref), nil, nil); err != nil && status != http.StatusNotFound {
			failures = append(failures, err.Error())
		}
	}
	for _, key := range removals.Keys {
		if status, err := d.call(ctx, http.MethodDelete, "/tailnet/"+d.tailnet()+"/keys/"+url.PathEscape(key), nil, nil); err != nil && status != http.StatusNotFound {
			failures = append(failures, err.Error())
		}
	}
	if len(failures) > 0 {
		return errors.New(strings.Join(failures, "; "))
	}
	return nil
}

// down stops the node first, whatever the tailnet answers, so no route to
// the site address outlives the opt-in; then it deletes the device nodes and
// the Authority's node in the tailnet. A tailnet that cannot be cleaned (a
// refused or revoked OAuth client) leaves entries that can no longer reach
// the homelab: they are reported for the Owner to delete, and the add-on still
// switches off.
func (d *tailscaleVPNDriver) down(ctx context.Context) error {
	if errs := vpnStopRuntime(ctx, d.h); len(errs) > 0 {
		return errors.Join(errs...)
	}
	var remote []error
	if live, err := d.live(ctx); err != nil {
		remote = append(remote, err)
	} else if err := d.remove(ctx, identity.HomeVPNRemovals{Nodes: live}); err != nil {
		remote = append(remote, err)
	}
	if devices, err := d.devices(ctx); err == nil {
		for _, device := range devices {
			if slices.Contains(device.Tags, vpnNodeTag) && device.Hostname == "stackkit-authority" {
				if status, err := d.call(ctx, http.MethodDelete, "/device/"+url.PathEscape(device.ID), nil, nil); err != nil && status != http.StatusNotFound {
					remote = append(remote, err)
				}
			}
		}
	}
	if len(remote) > 0 {
		return errors.Join(vpnLeftoversError{errors.Join(remote...)}, os.RemoveAll(d.h.dir()))
	}
	return os.RemoveAll(d.h.dir())
}

func (d *tailscaleVPNDriver) control() http.Handler { return nil }
