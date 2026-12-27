package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

type headscaleNode struct {
	ID          uint64   `json:"id"`
	IPAddresses []string `json:"ip_addresses"`
	Tags        []string `json:"tags"`
	Online      bool     `json:"online"`
	PreAuthKey  *struct {
		ID uint64 `json:"id"`
	} `json:"pre_auth_key"`
	CreatedAt *struct {
		Seconds int64 `json:"seconds"`
	} `json:"created_at"`
	ApprovedRoutes []string `json:"approved_routes"`
}

func (d *headscaleVPNDriver) ensureUser(ctx context.Context) error {
	find := func() bool {
		raw, err := d.headscale(ctx, "users", "list")
		if err != nil {
			return false
		}
		var users []struct {
			ID   uint64 `json:"id"`
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &users) != nil {
			return false
		}
		for _, user := range users {
			if user.Name == vpnHeadscaleUser {
				d.mu.Lock()
				d.user = user.ID
				d.mu.Unlock()
				return true
			}
		}
		return false
	}
	if find() {
		return nil
	}
	if _, err := d.headscale(ctx, "users", "create", vpnHeadscaleUser); err != nil {
		return fmt.Errorf("VPN add-on: create the Headscale tag owner: %w", err)
	}
	if !find() {
		return errors.New("VPN add-on: the Headscale tag owner was not created")
	}
	return nil
}

type headscaleKey struct {
	ID  uint64 `json:"id"`
	Key string `json:"key"`
}

func (d *headscaleVPNDriver) createKey(ctx context.Context, tag string) (headscaleKey, error) {
	d.mu.Lock()
	user := d.user
	d.mu.Unlock()
	if user == 0 {
		if err := d.ensureUser(ctx); err != nil {
			return headscaleKey{}, err
		}
		d.mu.Lock()
		user = d.user
		d.mu.Unlock()
	}
	raw, err := d.headscale(ctx, "preauthkeys", "create", "--user", strconv.FormatUint(user, 10), "--tags", tag,
		"--expiration", strconv.Itoa(int(vpnJoinKeyLifetime/time.Minute))+"m")
	if err != nil {
		return headscaleKey{}, fmt.Errorf("VPN add-on: create a Headscale join key: %w", err)
	}
	var key headscaleKey
	if json.Unmarshal(raw, &key) != nil || key.ID == 0 || key.Key == "" {
		return headscaleKey{}, errors.New("VPN add-on: Headscale returned no join key")
	}
	return key, nil
}

func (d *headscaleVPNDriver) nodes(ctx context.Context) ([]headscaleNode, error) {
	raw, err := d.headscale(ctx, "nodes", "list")
	if err != nil {
		return nil, err
	}
	var nodes []headscaleNode
	if strings.TrimSpace(string(raw)) == "null" {
		return nil, nil
	}
	if err := json.Unmarshal(raw, &nodes); err != nil {
		return nil, fmt.Errorf("VPN add-on: unreadable Headscale node list: %w", err)
	}
	return nodes, nil
}

func (d *headscaleVPNDriver) issue(ctx context.Context, _ string) (identity.HomeVPNPeer, map[string]any, error) {
	key, err := d.createKey(ctx, vpnDeviceTag)
	if err != nil {
		return identity.HomeVPNPeer{}, nil, err
	}
	root, err := localevidence.HomeVPNCARootPEM(d.h.root)
	if err != nil {
		return identity.HomeVPNPeer{}, nil, err
	}
	answer := map[string]any{
		"loginServer": d.h.publicPeerService(), "authKey": key.Key, "authKeyExpiresIn": int(vpnJoinKeyLifetime / time.Second),
		"caRootPem": root, "routes": []string{d.h.site.String() + "/32"}, "acceptRoutes": true,
		"join": "tailscale up --login-server=" + d.h.publicPeerService() + " --auth-key=<authKey> --accept-routes",
	}
	return identity.HomeVPNPeer{KeyRef: strconv.FormatUint(key.ID, 10)}, answer, nil
}

func (d *headscaleVPNDriver) live(ctx context.Context) ([]identity.HomeVPNLiveNode, error) {
	nodes, err := d.nodes(ctx)
	if err != nil {
		return nil, err
	}
	var live []identity.HomeVPNLiveNode
	for _, node := range nodes {
		if !slices.Contains(node.Tags, vpnDeviceTag) {
			continue
		}
		entry := identity.HomeVPNLiveNode{Ref: strconv.FormatUint(node.ID, 10), Addresses: node.IPAddresses}
		if node.PreAuthKey != nil && node.PreAuthKey.ID != 0 {
			entry.KeyRef = strconv.FormatUint(node.PreAuthKey.ID, 10)
		}
		if node.CreatedAt != nil {
			entry.CreatedAt = time.Unix(node.CreatedAt.Seconds, 0).UTC()
		}
		live = append(live, entry)
	}
	return live, nil
}

func (d *headscaleVPNDriver) remove(ctx context.Context, removals identity.HomeVPNRemovals) error {
	var failures []string
	nodeFailed := false
	for _, node := range removals.Nodes {
		if _, err := d.headscale(ctx, "nodes", "delete", "-i", node.Ref, "--force"); err != nil {
			nodeFailed = true
		}
	}
	for _, key := range removals.Keys {
		if _, err := d.headscale(ctx, "preauthkeys", "delete", "--id", key); err != nil && !vpnNotFound(err) {
			failures = append(failures, "key "+key+": "+err.Error())
		}
	}
	if nodeFailed {
		// A node that is gone by now (or never existed) is removed; any
		// other is not.
		live, err := d.live(ctx)
		if err != nil {
			failures = append(failures, "node list: "+err.Error())
		} else {
			for _, node := range removals.Nodes {
				for _, current := range live {
					if current.Ref == node.Ref {
						failures = append(failures, "node "+node.Ref+" is still present")
					}
				}
			}
		}
	}
	if len(failures) > 0 {
		return errors.New(strings.Join(failures, "; "))
	}
	return nil
}

func vpnNotFound(err error) bool {
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "not found") || strings.Contains(text, "record not found")
}
