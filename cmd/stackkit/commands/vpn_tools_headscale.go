package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"sync"

	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// ---- Headscale --------------------------------------------------------------

type headscaleVPNDriver struct {
	h    vpnHost
	mu   sync.Mutex
	user uint64
}

func (d *headscaleVPNDriver) headscale(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, vpnToolTimeout)
	defer cancel()
	return homeOverlayRun(ctx, "docker", append([]string{"exec", vpnHeadscaleContainer, "headscale", "-o", "json"}, args...)...)
}

func (d *headscaleVPNDriver) config() string {
	host := d.h.endpointHost()
	derpIPv4 := ""
	if address, err := netip.ParseAddr(host); err == nil && address.Is4() {
		derpIPv4 = "    ipv4: " + address.String() + "\n"
	}
	split := "    split: {}\n"
	if d.h.localOnly() {
		split = "    split:\n      " + d.h.domain + ": [" + d.h.site.String() + "]\n"
	}
	return "# Rendered by stackkit for the VPN add-on (Headscale). Upstream reference: config-example.yaml of the pinned release.\n" +
		"server_url: " + d.h.publicPeerService() + "\n" +
		"listen_addr: 0.0.0.0:8080\nmetrics_listen_addr: 127.0.0.1:9090\ngrpc_listen_addr: 127.0.0.1:50443\ngrpc_allow_insecure: false\n" +
		"noise:\n  private_key_path: /var/lib/headscale/noise_private.key\n" +
		"prefixes:\n  v4: 100.64.0.0/10\n  v6: fd7a:115c:a1e0::/48\n  allocation: sequential\n" +
		"derp:\n  server:\n    enabled: true\n    region_id: 999\n    region_code: stackkit\n    region_name: StackKits Authority\n" +
		"    verify_clients: true\n    stun_listen_addr: 0.0.0.0:3478\n    private_key_path: /var/lib/headscale/derp_server_private.key\n" +
		"    automatically_add_embedded_derp_region: true\n" + derpIPv4 +
		"  urls: []\n  paths: []\n  auto_update_enabled: false\n  update_frequency: 24h\n" +
		"disable_check_updates: true\n" +
		"node:\n  expiry: 0\n  ephemeral:\n    inactivity_timeout: 30m\n" +
		"database:\n  type: sqlite\n  sqlite:\n    path: /var/lib/headscale/db.sqlite\n    write_ahead_log: true\n" +
		"log:\n  level: info\n  format: text\n" +
		"policy:\n  mode: file\n  path: /etc/headscale/policy.hujson\n" +
		"dns:\n  magic_dns: false\n  base_domain: stackkit-vpn.internal\n  override_local_dns: false\n  nameservers:\n    global: []\n" + split +
		"  search_domains: []\n  extra_records: []\n" +
		"unix_socket: /var/run/headscale/headscale.sock\nunix_socket_permission: \"0770\"\n" +
		"logtail:\n  enabled: false\ntaildrop:\n  enabled: false\n"
}

// policy lets devices reach only the node site address. Tags come from the
// join key alone (Headscale ignores advertised tags of a tagged key), and no
// route is approved automatically: up() approves the Authority node's single
// host route by its node ID, so no device can become a router.
func (d *headscaleVPNDriver) policy() string {
	site := d.h.site.String() + "/32"
	return "{\n  \"tagOwners\": {\"" + vpnNodeTag + "\": [\"" + vpnHeadscaleUser + "@\"], \"" + vpnDeviceTag + "\": [\"" + vpnHeadscaleUser + "@\"]},\n" +
		"  \"acls\": [{\"action\": \"accept\", \"src\": [\"" + vpnDeviceTag + "\"], \"dst\": [\"" + site + ":*\"]}]\n}\n"
}

func (d *headscaleVPNDriver) guard(ctx context.Context) error {
	return applyVPNNodeGuard(ctx, d.h.root, identity.HomeVPNToolHeadscale)
}

func (d *headscaleVPNDriver) probeFrom(context.Context, netip.Addr) bool { return false }

func (d *headscaleVPNDriver) up(ctx context.Context) error {
	if d.h.publicPeerService() == "" {
		return errors.New("VPN add-on: Headscale needs --endpoint host:port, the public address of the peer service that carries its control endpoint")
	}
	headscaleImage, err := vpnToolImage(identity.HomeVPNToolHeadscale, "headscale")
	if err != nil {
		return err
	}
	nodeImage, err := vpnToolImage(identity.HomeVPNToolHeadscale, "tailscale-node")
	if err != nil {
		return err
	}
	root, err := localevidence.HomeVPNCARootPEM(d.h.root)
	if err != nil {
		return err
	}
	for path, content := range map[string]string{
		d.h.dir("headscale", "config", "config.yaml"):   d.config(),
		d.h.dir("headscale", "config", "policy.hujson"): d.policy(),
		d.h.dir("ca.pem"): root,
	} {
		if err := writeVPNPrivateFile(path, []byte(content)); err != nil {
			return err
		}
	}
	for _, dir := range []string{d.h.dir("headscale", "data"), d.h.dir("headscale", "run")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	if _, err := os.Stat(d.h.dir("node.env")); errors.Is(err, os.ErrNotExist) {
		if err := writeVPNPrivateFile(d.h.dir("node.env"), []byte{}); err != nil {
			return err
		}
	}
	compose := "name: " + vpnComposeProject + "\nservices:\n" +
		"  headscale:\n    image: " + headscaleImage + "\n    container_name: " + vpnHeadscaleContainer + "\n    command: [\"serve\"]\n    restart: unless-stopped\n" +
		"    ports: [\"" + vpnHeadscaleLocal + ":8080\", \"3478:3478/udp\"]\n    volumes:\n" +
		"      - " + d.h.dir("headscale", "config") + ":/etc/headscale:ro\n" +
		"      - " + d.h.dir("headscale", "data") + ":/var/lib/headscale\n" +
		"      - " + d.h.dir("headscale", "run") + ":/var/run/headscale\n" +
		vpnNodeService(d.h, nodeImage, "--login-server=http://"+vpnHeadscaleLocal, true)
	if err := writeVPNPrivateFile(d.h.composeFile(), []byte(compose)); err != nil {
		return err
	}
	if err := vpnCompose(ctx, d.h, "up", "-d", "--remove-orphans", "headscale"); err != nil {
		return fmt.Errorf("VPN add-on: start Headscale: %w", err)
	}
	if err := waitVPN(ctx, "Headscale", func() bool {
		response, err := http.Get("http://" + vpnHeadscaleLocal + "/health") //nolint:noctx // bounded by waitVPN
		if err != nil {
			return false
		}
		_ = response.Body.Close()
		return response.StatusCode == http.StatusOK
	}); err != nil {
		return err
	}
	// The policy is read at start; a changed site address restarts it.
	if _, err := homeOverlayRun(ctx, "docker", "restart", vpnHeadscaleContainer); err != nil {
		return err
	}
	if err := waitVPN(ctx, "Headscale", func() bool {
		_, err := d.headscale(ctx, "users", "list")
		return err == nil
	}); err != nil {
		return err
	}
	if err := d.ensureUser(ctx); err != nil {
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
	if err := vpnCompose(ctx, d.h, "up", "-d", "--remove-orphans"); err != nil {
		return fmt.Errorf("VPN add-on: start the Authority's node: %w", err)
	}
	var node headscaleNode
	if err := waitVPN(ctx, "the Authority's node", func() bool {
		nodes, err := d.nodes(ctx)
		if err != nil {
			return false
		}
		for _, candidate := range nodes {
			if slices.Contains(candidate.Tags, vpnNodeTag) && candidate.Online {
				node = candidate
				return true
			}
		}
		return false
	}); err != nil {
		return err
	}
	if !slices.Contains(node.ApprovedRoutes, d.h.site.String()+"/32") {
		if _, err := d.headscale(ctx, "nodes", "approve-routes", "-i", strconv.FormatUint(node.ID, 10), "-r", d.h.site.String()+"/32"); err != nil {
			return fmt.Errorf("VPN add-on: approve the site address route: %w", err)
		}
	}
	if err := writeVPNPrivateFile(d.h.dir("node.env"), []byte{}); err != nil {
		return err
	}
	return d.guard(ctx)
}

// down stops Headscale and the node: the coordination server and every
// device node in it go with its state.
func (d *headscaleVPNDriver) down(ctx context.Context) error {
	if errs := vpnStopRuntime(ctx, d.h); len(errs) > 0 {
		return errors.Join(errs...)
	}
	return os.RemoveAll(d.h.dir())
}

// control carries Headscale's client endpoints only: the Noise upgrade, its
// key, health and the embedded DERP relay. Its admin API, web registration
// and every other route stay unreachable.
func (d *headscaleVPNDriver) control() http.Handler {
	target, _ := url.Parse("http://" + vpnHeadscaleLocal)
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.FlushInterval = -1
	allowed := []string{"/ts2021", "/key", "/health", "/derp", "/derp/probe", "/derp/latency-check", "/bootstrap-dns"}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !slices.Contains(allowed, r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		r.Header.Del("X-Forwarded-For")
		proxy.ServeHTTP(w, r)
	})
}
